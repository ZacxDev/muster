package plugins

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/prroute"
)

// PULL-REQUEST → SESSION ROUTING's store and sender allowlist:
// docs/plugins.md#a-pull-request-review-mail.

// RouteViaPR is RouteOrigin.Via for a route muster made because the message is
// a review of a pull request the target session authored.
const RouteViaPR = "pr"

// SenderList is a list of exact "<owner>/<handle>" senders whose VERIFIED
// thread mail muster reads itself: MUSTER_PR_MAIL_SENDERS (a pull-request
// review, PRMailSenders) and MUSTER_FLEET_REPORT_SENDERS (a fleet-report
// request, internal/api/fleet_report.go). One type, one parser and one Allows,
// so the two lists cannot disagree about who matches.
//
// 🔴 CONFIGURATION, AND ONLY A VERIFIED SENDER OF A TRUSTED-SENDERS PLUGIN
// MATCHES (Allows). The body of a matching mail decides what muster does with
// the owner's data, so who may write such a mail is a deploy's decision, and
// only a sender the plugin proved (Message.SenderVerified) is believed — never
// a name written in the body, nor a sender the plugin could not prove. As with
// the relay allowlist, a verified "<owner>/<handle>" proves its OWNER: the
// handle is the owner's gateway's assertion.
type SenderList map[string]bool

// PRMailSenders is the senders whose mail is read as a pull-request review
// (MUSTER_PR_MAIL_SENDERS).
type PRMailSenders = SenderList

// ParseSenderList reads "<owner>/<handle>,…" (handle addresses,
// isHandleAddress, never case-folded); "" is the empty list, which is the
// feature off.
func ParseSenderList(raw string) (SenderList, error) {
	out := SenderList{}
	for _, e := range strings.Split(raw, ",") {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		if !isHandleAddress(e) {
			return nil, fmt.Errorf("%q: want an <owner>/<handle> (lower-case letters, digits and hyphens)", e)
		}
		out[e] = true
	}
	return out, nil
}

// ParsePRMailSenders is ParseSenderList for MUSTER_PR_MAIL_SENDERS.
func ParsePRMailSenders(raw string) (PRMailSenders, error) { return ParseSenderList(raw) }

// Allows reports whether a message from sender, delivered by plugin p with the
// sender verified or not, is one this list reads: only through a plugin with
// CapTrustedSenders, only verified, only a listed address exactly.
//
// 🔴 TRUSTED SENDERS ONLY, NOT EVERY THREADS PLUGIN. A threads plugin whose
// handles are claimed on a hub anyone can register with proves nothing about
// who an "<owner>/…" there is to this deployment; widening this to CapThreads
// would let whoever claims a listed owner's name on such a hub write
// PR-review or fleet-report mail. The plugin's NAME is never read: a plugin
// named like a trusted one, without the capability, matches nothing.
func (s SenderList) Allows(p Plugin, sender string, verified bool) bool {
	return verified && p.Has(CapTrustedSenders) && s[strings.TrimSpace(sender)]
}

// PRSession is one session's authorship of a pull request, as stored.
type PRSession struct {
	ClaudeSession string
	// Host is the mirror host whose window showed the session when it was
	// reported ("" when no online window did).
	Host     string
	Kind     prroute.Kind
	Repo     string
	PR       int64
	HeadRef  string
	LastSeen time.Time
	// FirstSeen is when the row was first reported. Only ListPRSessions
	// reads it; the other reads leave it zero.
	FirstSeen time.Time
}

// PRSessionRetention is how long a row nobody re-reports is kept: each report
// deletes the reporting owner's rows older than this (RecordPRSession).
const PRSessionRetention = 30 * 24 * time.Hour

// PRSessionStore is session_prs (migration 0055). Every method runs under the
// caller's principal: the table is under FORCE row-level security, so an owner
// reads and writes only its own rows.
type PRSessionStore interface {
	// RecordPRSession records sig as claudeSession's, seen on host ("" for
	// none), for the principal, last seen now: a known row is moved to now, so
	// the most recent report wins. created says whether the row is new. It
	// also deletes the principal's rows older than PRSessionRetention. A sig
	// that is not sig.Valid() is ErrInvalid.
	RecordPRSession(ctx context.Context, claudeSession, host string, sig prroute.Signal) (created bool, err error)
	// ResolvePRSession is the principal's session that most recently authored
	// ref: its pull request created (repo and number), or its head branch
	// created or pushed (repo and head_ref, when the mail names one).
	ResolvePRSession(ctx context.Context, ref prroute.Ref) (PRSession, bool, error)
	// SessionPRs is, for each of claudeSessions, the principal's pull requests
	// it created, or whose head branch it pushed, reported at or after since:
	// "<owner>/<repo>#<n>", sorted and distinct (internal/api's fleet_report).
	SessionPRs(ctx context.Context, claudeSessions []string, since time.Time) (map[string][]string, error)
	// SessionRefs is the principal's authorship rows of claudeSessions still
	// inside PRSessionRetention that a text CAN name — a row with its own pull
	// request number one of mentions names (prroute.Mention.Names' rule), or a
	// row whose head branch is one of branches — most recently seen first, at
	// most MaxSessionRefs. Each has its repo, its head branch ("" for none) and
	// its own number (0 for a push, which names none): nothing is inherited
	// from another row. No mention and no branch is no rows, and no query. The
	// session hint and focus_search match against them (internal/api's
	// prHints).
	//
	// 🔴 NARROWED IN SQL, BEFORE THE BOUND. Taking the newest rows of every
	// online session and matching afterwards cut the IDLE author first — its
	// rows are the oldest — once the busy sessions had MaxSessionRefs newer
	// ones between them.
	SessionRefs(ctx context.Context, claudeSessions []string, mentions []prroute.Mention, branches []string) ([]PRSession, error)
	// ListPRSessions is every one of the principal's rows that records a
	// session CREATING pull request pr of repo (that repo, that number), newest
	// first by first_seen (the id breaks a tie), at most MaxListedPRSessions. A
	// push row names no number (session_prs_kind_shape), so it is never one of
	// them, and only a gh-pr-create row has one. Rows are listed while they are still stored, past
	// PRSessionRetention included: this is the read path over what was
	// recorded (GET /api/pr-sessions), not a routing decision.
	ListPRSessions(ctx context.Context, repo string, pr int64) ([]PRSession, error)
}

// MaxSessionRefs bounds SessionRefs: the hint reads it on every delivery.
const MaxSessionRefs = 500

// MaxListedPRSessions bounds ListPRSessions. One pull request is created by
// one session, rarely re-created by a second; the bound only stops a
// pathological table from becoming an unbounded response.
const MaxListedPRSessions = 100

// ListPRSessions: see PRSessionStore.
func (s *PGStore) ListPRSessions(ctx context.Context, repo string, pr int64) ([]PRSession, error) {
	rows, err := s.pool.Query(ctx, `SELECT claude_session, coalesce(host, ''), kind, repo, pr, coalesce(head_ref, ''),
			first_seen, last_seen
		FROM session_prs
		WHERE repo = $1 AND pr = $2
		ORDER BY first_seen DESC, id DESC LIMIT $3`, strings.ToLower(repo), pr, MaxListedPRSessions)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PRSession{}
	for rows.Next() {
		var p PRSession
		var kind string
		if err := rows.Scan(&p.ClaudeSession, &p.Host, &kind, &p.Repo, &p.PR, &p.HeadRef, &p.FirstSeen, &p.LastSeen); err != nil {
			return nil, err
		}
		p.Kind = prroute.Kind(kind)
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecentPRs is the principal's pull requests that its sessions CREATED
// (gh-pr-create rows with a number) last reported at or after since, inside
// PRSessionRetention: each repository and number once, the most recently seen
// first, at most limit — the principal's own rows by its SQL as well as by
// row-level security. The morning report reads GitHub's state for each to
// find the ones that merged overnight (internal/api morning_report.go).
func (s *PGStore) RecentPRs(ctx context.Context, since time.Time, limit int) ([]PRSession, error) {
	if limit <= 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT repo, pr, max(last_seen) AS last FROM session_prs
		WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint
			AND kind = 'gh-pr-create' AND pr IS NOT NULL AND last_seen >= $1 AND last_seen > now() - make_interval(secs => $2)
		GROUP BY repo, pr ORDER BY last DESC, repo, pr DESC LIMIT $3`, since, PRSessionRetention.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRSession
	for rows.Next() {
		p := PRSession{Kind: prroute.KindPRCreate}
		if err := rows.Scan(&p.Repo, &p.PR, &p.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RecordPRSession: see PRSessionStore.
func (s *PGStore) RecordPRSession(ctx context.Context, claudeSession, host string, sig prroute.Signal) (bool, error) {
	if !sig.Valid() {
		return false, invalid("not a well-formed pull-request authorship report")
	}
	var pr *int64
	var ref, hostCol *string
	if sig.PR > 0 {
		pr = &sig.PR
	}
	if sig.HeadRef != "" {
		ref = &sig.HeadRef
	}
	if host != "" {
		hostCol = &host
	}
	created := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM session_prs WHERE last_seen < now() - make_interval(secs => $1)`,
			PRSessionRetention.Seconds()); err != nil {
			return err
		}
		// xmax = 0 only on a freshly inserted row: the conflict arm updates.
		return tx.QueryRow(ctx, `INSERT INTO session_prs (kind, repo, pr, head_ref, claude_session, host)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (owner_id, claude_session, kind, repo, (coalesce(pr, 0)), (coalesce(head_ref, '')))
			DO UPDATE SET last_seen = now(), host = coalesce(EXCLUDED.host, session_prs.host)
			RETURNING xmax = 0`,
			string(sig.Kind), strings.ToLower(sig.Repo), pr, ref, claudeSession, hostCol).Scan(&created)
	})
	return created, err
}

// ResolvePRSession: see PRSessionStore. The most recent row by last_seen wins
// (the id breaks a tie: the later insert); a row past PRSessionRetention never
// does, even before a report prunes it.
func (s *PGStore) ResolvePRSession(ctx context.Context, ref prroute.Ref) (PRSession, bool, error) {
	var p PRSession
	var kind string
	var pr *int64
	var head, host *string
	err := s.pool.QueryRow(ctx, `SELECT claude_session, host, kind, repo, pr, head_ref, last_seen FROM session_prs
		WHERE repo = $1 AND ((kind = 'gh-pr-create' AND pr = $2) OR ($3 <> '' AND head_ref = $3))
			AND last_seen > now() - make_interval(secs => $4)
		ORDER BY last_seen DESC, id DESC LIMIT 1`, strings.ToLower(ref.Repo), ref.PR, ref.HeadRef, PRSessionRetention.Seconds()).
		Scan(&p.ClaudeSession, &host, &kind, &p.Repo, &pr, &head, &p.LastSeen)
	if errors.Is(err, pgx.ErrNoRows) {
		return PRSession{}, false, nil
	}
	if err != nil {
		return PRSession{}, false, err
	}
	p.Kind = prroute.Kind(kind)
	if pr != nil {
		p.PR = *pr
	}
	if head != nil {
		p.HeadRef = *head
	}
	if host != nil {
		p.Host = *host
	}
	return p, true, nil
}

// SessionPRs: see PRSessionStore. A push names no number, so it counts only
// when the principal has a create row for the same repo and head branch (any
// of its sessions': who opened the pull request does not change which one it
// is). Rows past PRSessionRetention never count, even before a report prunes
// them.
func (s *PGStore) SessionPRs(ctx context.Context, claudeSessions []string, since time.Time) (map[string][]string, error) {
	out := map[string][]string{}
	if len(claudeSessions) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT p.claude_session, p.repo, coalesce(p.pr, c.pr) AS n FROM session_prs p
		LEFT JOIN LATERAL (SELECT c.pr FROM session_prs c
			WHERE p.pr IS NULL AND c.kind = 'gh-pr-create' AND c.repo = p.repo AND c.head_ref = p.head_ref AND c.pr IS NOT NULL
				AND c.last_seen > now() - make_interval(secs => $3)
			ORDER BY c.last_seen DESC, c.id DESC LIMIT 1) c ON true
		WHERE p.claude_session = ANY($1::text[]) AND p.last_seen >= $2 AND p.last_seen > now() - make_interval(secs => $3)
			AND coalesce(p.pr, c.pr) IS NOT NULL
		ORDER BY p.claude_session, p.repo, n`, claudeSessions, since, PRSessionRetention.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sess, repo string
		var n int64
		if err := rows.Scan(&sess, &repo, &n); err != nil {
			return nil, err
		}
		out[sess] = append(out[sess], repo+"#"+strconv.FormatInt(n, 10))
	}
	return out, rows.Err()
}

// SessionPRReposNewest is SessionPRs' pull requests (the same rows, the same
// window, a push counted the same way) as their repositories, one entry per
// pull request, MOST RECENTLY SEEN FIRST (the newest row breaks a tie): what
// the repository rule weighs (focus.RepoOf's prRepos), whose tie goes to the
// repository of the most recent pull request. SessionPRs' own order is by
// name, which says nothing about time.
func (s *PGStore) SessionPRReposNewest(ctx context.Context, claudeSessions []string, since time.Time) (map[string][]string, error) {
	out := map[string][]string{}
	if len(claudeSessions) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT claude_session, repo FROM (
			SELECT p.claude_session, p.repo, coalesce(p.pr, c.pr) AS n, max(p.last_seen) AS last, max(p.id) AS id
			FROM session_prs p
			LEFT JOIN LATERAL (SELECT c.pr FROM session_prs c
				WHERE p.pr IS NULL AND c.kind = 'gh-pr-create' AND c.repo = p.repo AND c.head_ref = p.head_ref AND c.pr IS NOT NULL
					AND c.last_seen > now() - make_interval(secs => $3)
				ORDER BY c.last_seen DESC, c.id DESC LIMIT 1) c ON true
			WHERE p.claude_session = ANY($1::text[]) AND p.last_seen >= $2 AND p.last_seen > now() - make_interval(secs => $3)
				AND coalesce(p.pr, c.pr) IS NOT NULL
			GROUP BY p.claude_session, p.repo, coalesce(p.pr, c.pr)) x
		ORDER BY claude_session, last DESC, id DESC`, claudeSessions, since, PRSessionRetention.Seconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var sess, repo string
		if err := rows.Scan(&sess, &repo); err != nil {
			return nil, err
		}
		out[sess] = append(out[sess], repo)
	}
	return out, rows.Err()
}

// LatestSessionPRs is, for each of claudeSessions, the principal's pull
// requests it created or whose head branch it pushed (a push counts as
// SessionPRs counts it: by the create row for its repo and branch), MOST
// RECENTLY SEEN FIRST, at most per of them, inside PRSessionRetention. Each
// row has its repo, its number and when it was last seen. The fleet reader's
// prs (internal/api fleet_read.go): its first is the session's LATEST pull
// request, which decides its digest group.
func (s *PGStore) LatestSessionPRs(ctx context.Context, claudeSessions []string, per int) (map[string][]PRSession, error) {
	out := map[string][]PRSession{}
	if len(claudeSessions) == 0 || per <= 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT claude_session, repo, n, last FROM (
			SELECT p.claude_session, p.repo, coalesce(p.pr, c.pr) AS n, max(p.last_seen) AS last,
				row_number() OVER (PARTITION BY p.claude_session ORDER BY max(p.last_seen) DESC, p.repo, coalesce(p.pr, c.pr) DESC) AS rn
			FROM session_prs p
			LEFT JOIN LATERAL (SELECT c.pr FROM session_prs c
				WHERE p.pr IS NULL AND c.kind = 'gh-pr-create' AND c.repo = p.repo AND c.head_ref = p.head_ref AND c.pr IS NOT NULL
					AND c.last_seen > now() - make_interval(secs => $2)
				ORDER BY c.last_seen DESC, c.id DESC LIMIT 1) c ON true
			WHERE p.claude_session = ANY($1::text[]) AND p.last_seen > now() - make_interval(secs => $2)
				AND coalesce(p.pr, c.pr) IS NOT NULL
			GROUP BY p.claude_session, p.repo, coalesce(p.pr, c.pr)) x
		WHERE rn <= $3 ORDER BY claude_session, rn`, claudeSessions, PRSessionRetention.Seconds(), per)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var p PRSession
		if err := rows.Scan(&p.ClaudeSession, &p.Repo, &p.PR, &p.LastSeen); err != nil {
			return nil, err
		}
		out[p.ClaudeSession] = append(out[p.ClaudeSession], p)
	}
	return out, rows.Err()
}

// SessionRefs: see PRSessionStore.
func (s *PGStore) SessionRefs(ctx context.Context, claudeSessions []string, mentions []prroute.Mention, branches []string) ([]PRSession, error) {
	if len(claudeSessions) == 0 || (len(mentions) == 0 && len(branches) == 0) {
		return nil, nil
	}
	owners, names, prs := make([]string, len(mentions)), make([]string, len(mentions)), make([]int64, len(mentions))
	for i, m := range mentions {
		owners[i], names[i], prs[i] = m.Owner, m.Repo, m.PR
	}
	if branches == nil {
		branches = []string{}
	}
	// The mention arm is Mention.Names in SQL (repo is stored lower-cased,
	// "<owner>/<name>"); internal/api's matching checks every row again.
	rows, err := s.pool.Query(ctx, `SELECT p.claude_session, p.kind, p.repo, coalesce(p.pr, 0), coalesce(p.head_ref, ''), p.last_seen
		FROM session_prs p
		WHERE p.claude_session = ANY($1::text[]) AND p.last_seen > now() - make_interval(secs => $2)
			AND ((p.pr IS NOT NULL AND EXISTS (SELECT 1 FROM unnest($4::text[], $5::text[], $6::bigint[]) AS m(owner, name, pr)
					WHERE m.pr = p.pr AND split_part(p.repo, '/', 2) = m.name AND (m.owner = '' OR split_part(p.repo, '/', 1) = m.owner)))
				OR p.head_ref = ANY($7::text[]))
		ORDER BY p.last_seen DESC, p.id DESC LIMIT $3`, claudeSessions, PRSessionRetention.Seconds(), MaxSessionRefs,
		owners, names, prs, branches)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PRSession
	for rows.Next() {
		var p PRSession
		var kind string
		if err := rows.Scan(&p.ClaudeSession, &kind, &p.Repo, &p.PR, &p.HeadRef, &p.LastSeen); err != nil {
			return nil, err
		}
		p.Kind = prroute.Kind(kind)
		out = append(out, p)
	}
	return out, rows.Err()
}
