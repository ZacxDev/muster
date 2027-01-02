package plugins

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/fence"
)

// POST METRICS: ENGAGEMENT SNAPSHOTS OF SENT POSTS, READ BY THE PLUGIN THAT
// SENT THEM (migrations 0247/0248, docs/plugins.md "Post metrics: engagement
// snapshots of sent posts").
//
//	a post draft reported sent WITH A post_id (the venue's numeric id of the
//	    post, beside its unchanged external_ref), by a plugin holding
//	    CapPostMetrics ──▶ schedulePostMetricsTx files one plugin_post_metrics
//	    row per PostMetricOffsets entry (pending, due at finished_at + offset)
//	POST /plugin/v1/post-metrics/claim ──▶ due rows leased to the plugin
//	POST /plugin/v1/post-metrics/{id}/answer ──▶ answered (counters) or
//	    unavailable (none), once
//	nobody answers by due + PostMetricMissingAfter ──▶ missing, by muster
//
// MUSTER OWNS THE SCHEDULE AND THE COVERAGE; THE PLUGIN ONLY READS. The rows
// exist before anyone reads them, so a read that never happens is a row in
// state missing — countable — and never an absent row a metric could not tell
// from "no post". The schedule runs on the attention timer (internal/api
// sweepPostMetrics) and on every claim.
//
// 🔴 NULL IS NOT ZERO. Counters are a closed key set (PostMetricCounterKeys),
// every key stored, each a non-negative integer or null — null being "the
// venue did not report it". A row that is not answered carries no counters at
// all (0248's CHECK), and an unavailable answer with counters is refused: a
// plugin that cannot find the post must say so, never report zeros.
//
// 🔴 A METRIC READ IS A READ. Nothing here files, claims or retries a draft.
//
// 🔴 ONLY THE OWNER'S PLUGIN. A plugin routes read and answer only rows whose
// plugin_id is its own, under the owner's row-level security besides; an
// officer reads only rows of its own drafts (ListPostMetrics).

// Post-metric row states.
const (
	PostMetricPending     = "pending"
	PostMetricClaimed     = "claimed"
	PostMetricAnswered    = "answered"
	PostMetricUnavailable = "unavailable"
	PostMetricMissing     = "missing"
)

// Answer statuses a plugin may send.
const (
	PostMetricMeasured = "measured"
	// PostMetricStatusUnavailable is the answer that settles a row unavailable.
	PostMetricStatusUnavailable = "unavailable"
)

// PostMetricCounterKeys is the CLOSED key set of a snapshot's counters, in
// their stored order (0248's muster_post_metric_counters_ok names the same).
var PostMetricCounterKeys = []string{"likes", "comments", "shares", "saves", "reach", "views", "interactions", "replies"}

// Bounds of post metrics.
const (
	// PostMetricLease is how long a claimed read is the plugin's before it is
	// handed out again.
	PostMetricLease = 15 * time.Minute
	// PostMetricMissingAfter: a read nobody answered this long after its due
	// time (and not under a live lease) is settled missing by muster.
	PostMetricMissingAfter = 24 * time.Hour
	// MaxPostMetricClaim bounds one claim.
	MaxPostMetricClaim = 20
	// MaxPostMetricDetailBytes bounds the plugin's detail (0248's CHECK).
	MaxPostMetricDetailBytes = 1000
	// PostMetricObservedMaxAge and PostMetricObservedSkew bound an answer's
	// observed_at around the time muster receives it: a read is reported
	// within its lease, and a plugin's clock may run slightly ahead.
	PostMetricObservedMaxAge = PostMetricLease + 5*time.Minute
	PostMetricObservedSkew   = 2 * time.Minute
	// MaxPostMetricsList bounds what one officer read returns.
	MaxPostMetricsList = 200
)

// PostMetricOffset is one scheduled read: its label and how long after the
// send it is due.
type PostMetricOffset struct {
	Label string
	After time.Duration
}

// postMetricOffsets: every post with a post_id is read three times. (A story
// is never read: its send reports no post_id, so nothing schedules it.)
var postMetricOffsets = []PostMetricOffset{{"24h", 24 * time.Hour}, {"72h", 72 * time.Hour}, {"7d", 7 * 24 * time.Hour}}

// PostMetricOffsets is THE schedule of a sent post (a copy).
func PostMetricOffsets() []PostMetricOffset { return slices.Clone(postMetricOffsets) }

// PostMetricClaim is one due read as the claim hands it to the plugin.
type PostMetricClaim struct {
	ReadID     int64     `json:"read_id"`
	DraftID    int64     `json:"draft_id"`
	Venue      string    `json:"venue"`
	// PostID is the venue's id of the post, as the plugin reported it on
	// send: what it reads by. PostRef is the draft's external_ref (a URL,
	// for a person), unchanged.
	PostID     string    `json:"post_id"`
	PostRef    string    `json:"post_ref"`
	Offset     string    `json:"offset"`
	SentAt     time.Time `json:"sent_at"`
	DueAt      time.Time `json:"due_at"`
	Attempts   int       `json:"attempts"`
	LeaseUntil time.Time `json:"lease_until"`
}

// PostMetricAnswer is a plugin's answer, as POSTed. Counters' values are kept
// raw so a null, a fraction and a string can each be told apart and refused
// or kept as they are.
type PostMetricAnswer struct {
	Status     string                     `json:"status"`
	ObservedAt *time.Time                 `json:"observed_at"`
	Counters   map[string]json.RawMessage `json:"counters"`
	Source     string                     `json:"source"`
	Detail     string                     `json:"detail"`
}

// PostMetricCounters is a validated snapshot: every key of
// PostMetricCounterKeys, nil where the venue did not report it.
type PostMetricCounters map[string]*int64

// postMetricAnswer is a validated answer, ready to store.
type postMetricAnswer struct {
	state      string
	observedAt *time.Time
	counters   []byte // nil unless answered
	source     *string
	detail     string
}

// postMetricSourceRE is an answer's source: a short lower-case word naming
// how the plugin read it (0248's CHECK).
var postMetricSourceRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,63}$`)

// ValidatePostMetricAnswer checks a plugin's answer against now (muster's
// clock) and returns it ready to store. The rules, each said to the plugin:
// status is measured or unavailable; counters name only PostMetricCounterKeys,
// each a non-negative JSON integer or null; measured reports at least one
// number; unavailable reports NO counters (never zeros); observed_at, when
// given, is within PostMetricObservedMaxAge before now and
// PostMetricObservedSkew after (default now, measured only); source is a short
// lower-case word; detail is at most MaxPostMetricDetailBytes of UTF-8.
func ValidatePostMetricAnswer(a PostMetricAnswer, now time.Time) (postMetricAnswer, error) {
	var out postMetricAnswer
	switch {
	case a.Status != PostMetricMeasured && a.Status != PostMetricStatusUnavailable:
		return out, invalid("status is measured or unavailable")
	case len(a.Detail) > MaxPostMetricDetailBytes:
		return out, invalid("detail is at most %d bytes", MaxPostMetricDetailBytes)
	case !utf8.ValidString(a.Detail):
		return out, invalid("detail is not valid UTF-8")
	case a.Source != "" && !postMetricSourceRE.MatchString(a.Source):
		return out, invalid("source is 1-64 lower-case letters, digits, '.', '_' and '-', starting with a letter or digit")
	}
	out.detail = fence.Sanitize(a.Detail)
	if a.Source != "" {
		s := a.Source
		out.source = &s
	}
	counters := PostMetricCounters{}
	for _, k := range PostMetricCounterKeys {
		counters[k] = nil
	}
	numbers := 0
	for k, raw := range a.Counters {
		if !slices.Contains(PostMetricCounterKeys, k) {
			return out, invalid("counters has %q; the counters are %s", k, strings.Join(PostMetricCounterKeys, ", "))
		}
		v, ok, err := counterValue(raw)
		if err != nil {
			return out, invalid("counters.%s is a non-negative integer, or null when the venue did not report it", k)
		}
		if ok {
			counters[k] = &v
			numbers++
		}
	}
	if a.Status == PostMetricStatusUnavailable {
		if numbers > 0 {
			// 🔴 The negative control's guard: a plugin that cannot read the
			// post must not report zeros (or anything) for it.
			return out, invalid("an unavailable answer carries no counters: say why in detail")
		}
		if a.ObservedAt != nil {
			return out, invalid("observed_at comes only with status measured")
		}
		out.state = PostMetricUnavailable
		return out, nil
	}
	if numbers == 0 {
		return out, invalid("a measured answer reports at least one counter; a read that found nothing is status unavailable")
	}
	obs := now
	if a.ObservedAt != nil {
		obs = *a.ObservedAt
		if obs.Before(now.Add(-PostMetricObservedMaxAge)) || obs.After(now.Add(PostMetricObservedSkew)) {
			return out, invalid("observed_at is when you read the counters: within the last %s", PostMetricObservedMaxAge)
		}
	}
	raw, err := json.Marshal(counters)
	if err != nil {
		return out, err
	}
	out.state, out.observedAt, out.counters = PostMetricAnswered, &obs, raw
	return out, nil
}

// counterValue reads one counter: (v, true) for a non-negative JSON integer,
// (0, false) for null, an error for anything else (a fraction, an exponent,
// a negative, a string, an object: ParseInt takes only decimal digits).
func counterValue(raw json.RawMessage) (int64, bool, error) {
	t := bytes.TrimSpace(raw)
	if len(t) == 0 || string(t) == "null" {
		return 0, false, nil
	}
	v, err := strconv.ParseInt(string(t), 10, 64)
	if err != nil || v < 0 {
		return 0, false, errors.New("not a non-negative integer")
	}
	return v, true, nil
}

// Errors of post metrics.
var (
	// ErrPostMetricNotClaimed: the plugin answered a read it has not claimed
	// (POST /plugin/v1/post-metrics/claim hands it out first).
	ErrPostMetricNotClaimed = errors.New("plugins: the post-metric read is not claimed by this plugin")
	// ErrPostMetricGivenUp: muster already settled the read missing.
	ErrPostMetricGivenUp = errors.New("plugins: the post-metric read was settled missing")
)

// PostMetricMissingDetail is muster's detail on a read it settled missing.
const PostMetricMissingDetail = "no answer from the plugin within 24h of the read's due time: missing, not zero"

// postMetricOverdue is THE ONE predicate of a read muster settles missing
// (rows aliased m; after is the placeholder binding PostMetricMissingAfter in
// seconds): unanswered, NOT under a live lease (the plugin reading it may
// still answer), and due at least PostMetricMissingAfter ago.
func postMetricOverdue(after string) string {
	return `m.state IN ('pending', 'claimed')
	   AND NOT (m.state = 'claimed' AND m.lease_until > now())
	   AND m.due_at <= now() - make_interval(secs => ` + after + `)`
}

// schedulePostMetricsTx files every read not yet filed of plugin pluginID's
// (every plugin the principal reads when 0) sent post drafts: a live plugin
// with CapPostMetrics, a draft of target_kind post, status sent, WITH A
// post_id (a post sent before its plugin reported one, or one it reports none
// for — a story — is never read); one row per PostMetricOffsets entry WHOSE
// DUE TIME IS STILL AHEAD when it is filed. So a post whose read is filed at
// once (the timer, every claim) gets all three, while a post that became
// readable late — its plugin turned post_metrics on after the send — gets
// only the offsets still to come, never a read that is already past due
// (it could only be answered late, or missing, for a reason that is not the
// plugin's). Only the principal's OWN plugins (ownedByPrincipal): a team's,
// which a member's principal also reads (0127), is filed by the team's own
// sweep. Idempotent (one row per draft and offset). It returns how many rows
// it filed.
func schedulePostMetricsTx(ctx context.Context, tx pgx.Tx, pluginID int64) (int64, error) {
	var labels []string
	var secs []float64
	for _, o := range postMetricOffsets {
		labels, secs = append(labels, o.Label), append(secs, o.After.Seconds())
	}
	tag, err := tx.Exec(ctx, `INSERT INTO plugin_post_metrics (owner_id, plugin_id, draft_id, officer, venue, post_id, post_ref, sent_at, offset_label, due_at)
		SELECT d.owner_id, d.plugin_id, d.id, d.officer, d.venue, d.post_id, d.external_ref, d.finished_at, o.label,
		       d.finished_at + make_interval(secs => o.secs)
		  FROM plugin_reply_drafts d
		  JOIN plugins p ON p.id = d.plugin_id
		  CROSS JOIN unnest($2::text[], $3::float8[]) AS o(label, secs)
		 WHERE ($1 = 0 OR d.plugin_id = $1)
		   AND p.`+ownedByPrincipal+`
		   AND p.revoked_at IS NULL AND $4 = ANY (p.capabilities)
		   AND d.status = 'sent' AND d.target_kind = 'post'
		   AND d.post_id IS NOT NULL AND d.venue IS NOT NULL AND d.finished_at IS NOT NULL
		   AND d.finished_at + make_interval(secs => o.secs) > now()
		ON CONFLICT (draft_id, offset_label) DO NOTHING`,
		pluginID, labels, secs, string(CapPostMetrics))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// settleOverduePostMetricsTx settles missing every overdue read
// (postMetricOverdue) of plugin pluginID, or of every plugin the principal
// reads when 0, and returns how many.
func settleOverduePostMetricsTx(ctx context.Context, tx pgx.Tx, pluginID int64) (int64, error) {
	tag, err := tx.Exec(ctx, `UPDATE plugin_post_metrics m SET state = 'missing', lease_until = NULL, settled_at = now(), detail = $3
		 WHERE ($1 = 0 OR m.plugin_id = $1) AND `+postMetricOverdue("$2"),
		pluginID, PostMetricMissingAfter.Seconds(), PostMetricMissingDetail)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// SweepPostMetrics is the timer's pass for the principal's owner: it files the
// reads due to be filed and settles the overdue ones missing, for every plugin
// the principal reads.
func (s *PGStore) SweepPostMetrics(ctx context.Context) (filed, missing int64, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if filed, err = schedulePostMetricsTx(ctx, tx, 0); err != nil {
			return err
		}
		missing, err = settleOverduePostMetricsTx(ctx, tx, 0)
		return err
	})
	return filed, missing, err
}

// PostMetricOwners lists the owners the timer sweeps: those with a live
// plugin holding CapPostMetrics, and those with an overdue read (a plugin
// whose capability was turned off still has its open reads settled). It reads
// every owner's rows only under a principal that sees them all (authz.System);
// it hands on ids only.
func (s *PGStore) PostMetricOwners(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT owner_id FROM plugins
		 WHERE revoked_at IS NULL AND owner_id IS NOT NULL AND $1 = ANY (capabilities)
		UNION
		SELECT m.owner_id FROM plugin_post_metrics m WHERE `+postMetricOverdue("$2")+`
		ORDER BY 1 LIMIT 500`, string(CapPostMetrics), PostMetricMissingAfter.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// ClaimPostMetrics leases up to limit of plugin p's due reads (pending, or
// claimed with a lapsed lease; due now or before, and not yet overdue) for
// PostMetricLease, earliest due first. It first files the plugin's reads due
// to be filed and settles its overdue ones missing, so a plugin claiming
// often needs no timer. ErrNotFound for a plugin without CapPostMetrics (the
// route's door refuses it first).
func (s *PGStore) ClaimPostMetrics(ctx context.Context, p Plugin, limit int) ([]PostMetricClaim, error) {
	if !p.Has(CapPostMetrics) {
		return nil, ErrNotFound
	}
	limit = min(max(limit, 1), MaxPostMetricClaim)
	var out []PostMetricClaim
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := schedulePostMetricsTx(ctx, tx, p.ID); err != nil {
			return err
		}
		if _, err := settleOverduePostMetricsTx(ctx, tx, p.ID); err != nil {
			return err
		}
		// Picked ONCE, in a CTE, as ClaimReadbacks does: `id IN (SELECT …
		// LIMIT … FOR UPDATE SKIP LOCKED)` does not honour the limit.
		rows, err := tx.Query(ctx, `WITH pick AS MATERIALIZED (
				SELECT id FROM plugin_post_metrics
				 WHERE plugin_id = $1 AND due_at <= now()
				   AND due_at > now() - make_interval(secs => $4)
				   AND (state = 'pending' OR (state = 'claimed' AND lease_until <= now()))
				 ORDER BY due_at, id LIMIT $2 FOR UPDATE SKIP LOCKED)
			UPDATE plugin_post_metrics m SET state = 'claimed', attempts = m.attempts + 1,
				lease_until = now() + make_interval(secs => $3)
			  FROM pick WHERE m.id = pick.id
			RETURNING m.id, m.draft_id, m.venue, m.post_id, m.post_ref, m.offset_label, m.sent_at, m.due_at, m.attempts, m.lease_until`,
			p.ID, limit, PostMetricLease.Seconds(), PostMetricMissingAfter.Seconds())
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (PostMetricClaim, error) {
			var c PostMetricClaim
			err := r.Scan(&c.ReadID, &c.DraftID, &c.Venue, &c.PostID, &c.PostRef, &c.Offset, &c.SentAt, &c.DueAt, &c.Attempts, &c.LeaseUntil)
			return c, err
		})
		return err
	})
	// UPDATE … RETURNING keeps no order: earliest due first, as picked.
	slices.SortFunc(out, func(a, b PostMetricClaim) int {
		if c := a.DueAt.Compare(b.DueAt); c != 0 {
			return c
		}
		return cmp.Compare(a.ReadID, b.ReadID)
	})
	return out, err
}

// AnswerPostMetric records plugin p's answer to its read id. The first answer
// wins: a repeat returns the stored row (created false). ErrNotFound for a
// read that is not p's; ErrPostMetricNotClaimed for one of p's still pending;
// ErrPostMetricGivenUp for one muster settled missing; ErrInvalid for a bad
// answer (ValidatePostMetricAnswer).
func (s *PGStore) AnswerPostMetric(ctx context.Context, p Plugin, id int64, a PostMetricAnswer) (pm PostMetric, created bool, err error) {
	v, err := ValidatePostMetricAnswer(a, time.Now())
	if err != nil {
		return PostMetric{}, false, err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		pm, err = scanPostMetric(tx.QueryRow(ctx, `SELECT `+postMetricCols+` FROM plugin_post_metrics m
			JOIN plugins p ON p.id = m.plugin_id WHERE m.id = $1 AND m.plugin_id = $2 FOR UPDATE OF m`, id, p.ID))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			return ErrNotFound
		case err != nil:
			return err
		case pm.State == PostMetricAnswered || pm.State == PostMetricUnavailable:
			return nil
		case pm.State == PostMetricMissing:
			return ErrPostMetricGivenUp
		case pm.State != PostMetricClaimed:
			return ErrPostMetricNotClaimed
		}
		pm, err = scanPostMetric(tx.QueryRow(ctx, `WITH u AS (
				UPDATE plugin_post_metrics SET state = $2, observed_at = $3, counters = $4, source = $5, detail = $6,
					settled_at = now(), lease_until = NULL
				 WHERE id = $1 RETURNING *)
			SELECT `+postMetricCols+` FROM u m JOIN plugins p ON p.id = m.plugin_id`,
			id, v.state, v.observedAt, v.counters, v.source, v.detail))
		if err != nil {
			return err
		}
		created = true
		return audit(ctx, tx, "plugin.post_metric.answered", "post_metric:"+strconv.FormatInt(id, 10), map[string]any{
			"plugin_id": p.ID, "draft_id": pm.DraftID, "offset": pm.Offset, "state": pm.State})
	})
	return pm, created, err
}

// PostMetric is one row as an officer (and the answer route) reads it.
type PostMetric struct {
	ReadID         int64              `json:"read_id"`
	Plugin         string             `json:"plugin"`
	DraftID        int64              `json:"draft_id"`
	ContentEntryID *int64             `json:"content_entry_id"`
	Officer        *string            `json:"-"`
	Venue          string             `json:"venue"`
	PostID         string             `json:"post_id"`
	PostRef        string             `json:"post_ref"`
	Offset         string             `json:"offset"`
	SentAt         time.Time          `json:"sent_at"`
	DueAt          time.Time          `json:"due_at"`
	State          string             `json:"state"`
	Attempts       int                `json:"attempts"`
	ObservedAt     *time.Time         `json:"observed_at"`
	Counters       PostMetricCounters `json:"counters"`
	Source         *string            `json:"source"`
	Detail         string             `json:"detail,omitempty"`
}

// postMetricCols reads a row aliased m, its plugin aliased p, and the content
// entry its draft consumed (NULL for a draft filed by hand).
const postMetricCols = `m.id, p.name, m.draft_id,
	(SELECT e.id FROM plugin_content_entries e WHERE e.consumed_draft_id = m.draft_id),
	m.officer, m.venue, m.post_id, m.post_ref, m.offset_label, m.sent_at, m.due_at, m.state, m.attempts,
	m.observed_at, m.counters, m.source, m.detail`

func scanPostMetric(row pgx.Row) (PostMetric, error) {
	var pm PostMetric
	var counters []byte
	if err := row.Scan(&pm.ReadID, &pm.Plugin, &pm.DraftID, &pm.ContentEntryID, &pm.Officer, &pm.Venue, &pm.PostID, &pm.PostRef,
		&pm.Offset, &pm.SentAt, &pm.DueAt, &pm.State, &pm.Attempts, &pm.ObservedAt, &counters, &pm.Source, &pm.Detail); err != nil {
		return PostMetric{}, err
	}
	if len(counters) > 0 {
		if err := json.Unmarshal(counters, &pm.Counters); err != nil {
			return PostMetric{}, err
		}
	}
	return pm, nil
}

// PostMetricsQuery is what an officer (or its owner) asks of the reads.
type PostMetricsQuery struct {
	// Officer narrows the reads to that officer's drafts. Empty is refused
	// unless AllOfficers is set, so an officer's read can never widen to
	// its owner's other officers by leaving it out.
	Officer string
	// AllOfficers is the OWNER's read (GET /api/post-metrics): every
	// officer's reads of owner's, narrowed by Officer when it is set too.
	AllOfficers bool
	// Since bounds the posts by when they were sent (zero: the last 30 days).
	Since time.Time
	// Until is an EXCLUSIVE upper bound on when they were sent (zero: none):
	// the owner pages back past the cap with until = the oldest sent_at read.
	Until   time.Time
	Venue   string
	DraftID int64
	// Limit is at most MaxPostMetricsList (zero: that), or exactly one more:
	// a caller asks MaxPostMetricsList+1 to learn whether the cap cut rows.
	Limit int
}

// ListPostMetrics is officer q.Officer's reads of owner's: those of its own
// drafts (with q.AllOfficers and no q.Officer, every officer's), newest post
// first and each post's reads in due order, at most q.Limit (sent at or after
// q.Since, before q.Until when set). A read not answered has no counters
// (null), never 0. Only owner's rows, ever.
func (s *PGStore) ListPostMetrics(ctx context.Context, owner int64, q PostMetricsQuery) ([]PostMetric, error) {
	if owner <= 0 || (q.Officer == "" && !q.AllOfficers) {
		return nil, invalid("the agent has no owner")
	}
	if q.Venue != "" && !ValidVenue(q.Venue) {
		return nil, invalid("venue is 1-64 lower-case letters, digits, '.', '_' and '-', starting with a letter or digit")
	}
	if q.Since.IsZero() {
		q.Since = time.Now().Add(-30 * 24 * time.Hour)
	}
	if q.Limit <= 0 || q.Limit > MaxPostMetricsList+1 {
		q.Limit = MaxPostMetricsList
	}
	var until *time.Time
	if !q.Until.IsZero() {
		until = &q.Until
	}
	rows, err := s.pool.Query(ctx, `SELECT `+postMetricCols+`
		  FROM plugin_post_metrics m JOIN plugins p ON p.id = m.plugin_id
		 WHERE m.owner_id = $1 AND ($2 = '' OR m.officer = $2) AND m.sent_at >= $3
		   AND ($4 = '' OR m.venue = $4) AND ($5 = 0 OR m.draft_id = $5)
		   AND ($7::timestamptz IS NULL OR m.sent_at < $7)
		 ORDER BY m.sent_at DESC, m.draft_id DESC, m.due_at, m.id
		 LIMIT $6`, owner, q.Officer, q.Since, q.Venue, q.DraftID, q.Limit, until)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PostMetric, error) { return scanPostMetric(r) })
}
