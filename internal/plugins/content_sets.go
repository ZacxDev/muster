package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/uploads"
)

// APPROVED CONTENT SETS (migration 0199, docs/plugins.md "Approved content
// sets"): an owner approves a set of scheduled posts ONCE, and the officer
// bound to the set's plugin then posts each one on its day with no click per
// post.
//
//   - The owner creates a set (CreateContentSet): for one plugin and one
//     officer, a list of entries, each an exact body, a venue, the day it may
//     go out (post_on, in its time zone) and its media — their SHA-256s, or
//     "later". The owner then decides it (DecideContentSet), naming the set's
//     SHA-256 (ContentSetSHA256): a set that changed since it was shown is
//     refused.
//   - Media named "later" are bound to an entry when they exist
//     (BindContentMedia), by the owner (never by a plugin). Each binding
//     starts the entry's VETO WINDOW (veto_hours): the owner sees the images
//     and may veto the entry (VetoContentEntry) before it can go out.
//   - On an entry's day the officer files an ordinary outbound draft naming
//     it (NewOutbound.ContentEntry). It goes through the plugin's check and
//     media upload like any other. When the plugin says it is sendable
//     (CheckDraft), and ONLY THEN — the uploaded bytes exist from that moment
//     — muster approves it with no click if every rule of
//     ContentAutoApprovalRefusal holds, and consumes the entry in the same
//     transaction (consumed_draft_id is UNIQUE and set once), so an entry is
//     approved for one draft at most.
//
// 🔴 A DRAFT THAT FAILS ANY RULE IS AN ORDINARY PENDING DRAFT: nothing is
// approved, and the owner decides it on the Asks page as ever. The rules
// never REFUSE a filing; they only decline to approve one.
//
// 🔴 THE SET IS THE STANDING APPROVAL. It is decided by the owner's own door
// (the Asks page under the 12-hour sign-in rule, or plugin_content_set_decide
// relaying the owner's words from their mirrored session), never by an
// officer (internal/api refuses that first) and, on a team, never by whoever
// requested it (the content_set_guard trigger, and internal/api first).

// Content set statuses (0199's CHECK).
const (
	ContentSetPending   = "pending"
	ContentSetApproved  = "approved"
	ContentSetRejected  = "rejected"
	ContentSetSuspended = "suspended"
)

// Bounds of a content set.
const (
	// MaxContentSetDays is the longest a set may live, as absolute time
	// (MaxContentSetDays*24 hours: 0199's CHECK says 4320 hours, never
	// calendar days, which a DST change makes an hour short).
	MaxContentSetDays = 180
	// DefaultVetoHours and MaxVetoHours bound an entry's veto window.
	DefaultVetoHours = 72
	MaxVetoHours     = 720
	// MinVetoHoursMediaLater is the shortest veto window a set with any
	// entry whose media are bound later may have.
	MinVetoHoursMediaLater = 24
	// DefaultMaxPerDayPerVenue and MaxPerDayPerVenueCap bound the daily cap.
	DefaultMaxPerDayPerVenue = 1
	MaxPerDayPerVenueCap     = 10
	// MaxContentEntries bounds one set's entries.
	MaxContentEntries = 1000
	// MaxContentMedia bounds one entry's media (the widest any venue takes).
	MaxContentMedia = 10
	// MaxContentTitleRunes bounds a set's title.
	MaxContentTitleRunes = 200
	// ContentMediaKeyPrefix begins every NEWLY bound medium's object key:
	// uploads.ContentMediaPrefix, OUTSIDE the "uploads/" prefix the bucket's
	// lifecycle rule expires. 🔴 It used to be "uploads/plugin-content/", and
	// that rule (8 days) deleted every medium of a set bound longer ago
	// before its posts went out (the plugin's read was then a 502 and
	// nothing posted). A set lives up to MaxContentSetDays, so NO fixed
	// expiry is right for its media: muster deletes them itself
	// (ContentMediaToPurge), and a boot that finds a lifecycle rule expiring
	// this prefix is refused.
	ContentMediaKeyPrefix = uploads.ContentMediaPrefix
	// LegacyContentMediaKeyPrefix is where media bound before the move were
	// written. Rows naming such keys still validate, serve and are deleted;
	// nothing new is written there and nothing is moved.
	LegacyContentMediaKeyPrefix = uploads.LegacyContentMediaPrefix
)

// IsContentMediaKey reports whether key is one of muster's content-set media
// keys: under ContentMediaKeyPrefix, or the legacy prefix rows may still name.
func IsContentMediaKey(key string) bool {
	for _, p := range []string{ContentMediaKeyPrefix, LegacyContentMediaKeyPrefix} {
		if strings.HasPrefix(key, p) && len(key) > len(p) {
			return true
		}
	}
	return false
}

// Errors of content sets.
var (
	// ErrContentSetChanged: the decision named a set_sha256 that is not the
	// set's now.
	ErrContentSetChanged = errors.New("plugins: the content set is not the one the decision names")
	// ErrContentState: the set or entry is not in a state that allows this.
	ErrContentState = errors.New("plugins: the content set or entry is not in a state that allows this")
)

var contentKeyRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// NewContentEntry is one entry as a set is created with it.
type NewContentEntry struct {
	Key        string   `json:"key"`
	Venue      string   `json:"venue"`
	TargetKind string   `json:"target_kind"`
	Body       string   `json:"body"`
	PostOn     string   `json:"post_on"` // YYYY-MM-DD
	TZ         string   `json:"tz"`
	Media      []string `json:"media_sha256"` // nil: media later
}

// NewContentSet is what CreateContentSet stores.
type NewContentSet struct {
	Plugin, Officer, Title string
	// ExpiresAt is when the set stops; zero is MaxContentSetDays from now.
	ExpiresAt time.Time
	// VetoHours and MaxPerDayPerVenue: nil for the defaults.
	VetoHours, MaxPerDayPerVenue *int
	Entries                      []NewContentEntry
	// Templates are the set's opening DM templates (content_templates.go).
	Templates []NewContentTemplate
	// PublicLinks are the officer's public links, as for an outbound draft
	// (NewOutbound.PublicLinks): set by internal/api, never by the caller.
	PublicLinks []string
	// Author is the hand-off chain of a set filed through the agent door
	// (content_policies.go): set by internal/api from the calling agent's
	// own row, never from a request body; nil for the owner's own token.
	// With it, the chain is re-read here and the owner's content policy is
	// applied in the same transaction.
	Author *ContentAuthor
}

// ContentMedia is one bound medium of an entry.
type ContentMedia struct {
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
	Key         string `json:"key"`
	// Width, Height and Duration are a video's, as the binding read them (0
	// when they could not be read): what CheckVenueMedia checks of a video
	// when it is bound. Not stored.
	Width    int           `json:"-"`
	Height   int           `json:"-"`
	Duration time.Duration `json:"-"`
}

// ContentEntry is one row of plugin_content_entries.
type ContentEntry struct {
	ID              int64          `json:"id"`
	OwnerID         int64          `json:"-"`
	SetID           int64          `json:"set_id"`
	Key             string         `json:"key"`
	Venue           string         `json:"venue"`
	TargetKind      string         `json:"target_kind"`
	Body            string         `json:"body"`
	BodySHA256      string         `json:"body_sha256"`
	PostOn          time.Time      `json:"-"`
	TZ              string         `json:"tz"`
	MediaSHA256     []string       `json:"media_sha256"`
	MediaPinned     bool           `json:"media_pinned"`
	Media           []ContentMedia `json:"-"`
	MediaBoundAt    *time.Time     `json:"media_bound_at,omitempty"`
	MediaBoundBy    *int64         `json:"-"`
	VetoedAt        *time.Time     `json:"vetoed_at,omitempty"`
	VetoReason      *string        `json:"veto_reason,omitempty"`
	ConsumedDraftID *int64         `json:"consumed_draft_id,omitempty"`
	ConsumedAt      *time.Time     `json:"consumed_at,omitempty"`
	ExternalRef     *string        `json:"external_ref,omitempty"`
	// MediaPurgedAt is when muster deleted the entry's media objects
	// (MarkContentMediaPurged, 0233): Media still names them, as the record
	// of what was bound, but their bytes are gone.
	MediaPurgedAt *time.Time `json:"media_purged_at,omitempty"`
	// ConsumedDraftStatus is the status of the latest attempt of the draft
	// that consumed it (contentEntriesOf); "" when not consumed or not read.
	ConsumedDraftStatus DraftStatus `json:"consumed_draft_status,omitempty"`
}

// PostOnText is e's day, YYYY-MM-DD.
func (e ContentEntry) PostOnText() string { return e.PostOn.Format(time.DateOnly) }

// ContentSet is one row of plugin_content_sets, with its entries in key order.
type ContentSet struct {
	ID                int64          `json:"id"`
	OwnerID           int64          `json:"-"`
	PluginID          int64          `json:"plugin_id"`
	Officer           string         `json:"officer"`
	Title             string         `json:"title"`
	SetSHA256         string         `json:"set_sha256"`
	Status            string         `json:"status"`
	RequestedByUser   *int64         `json:"-"`
	DecidedByUser     *int64         `json:"-"`
	DecidedAt         *time.Time     `json:"decided_at,omitempty"`
	DecidedVia        *string        `json:"decided_via,omitempty"`
	DecisionReason    *string        `json:"decision_reason,omitempty"`
	SuspendedAt       *time.Time     `json:"suspended_at,omitempty"`
	CreatedAt         time.Time      `json:"created_at"`
	ExpiresAt         time.Time      `json:"expires_at"`
	VetoHours         int            `json:"veto_hours"`
	MaxPerDayPerVenue int            `json:"max_per_day_per_venue"`
	Entries           []ContentEntry `json:"entries"`
	// Templates are its opening DM templates in key order
	// (content_templates.go); none for a set of posts only.
	Templates []ContentTemplate `json:"templates,omitempty"`
	// AuthorOfficer, AuthorAgentID and AuthorTaskID are the hand-off chain
	// it was filed through (migration 0246); nil for a set the owner's own
	// token filed. PolicyID is the content policy that approved it; nil for
	// a set the owner decided.
	AuthorOfficer *string `json:"author_officer,omitempty"`
	AuthorAgentID *int64  `json:"author_agent_id,omitempty"`
	// AuthorDispatchID is the host dispatch whose launch token filed it (the
	// pod agent's AuthorAgentID otherwise).
	AuthorDispatchID *int64 `json:"author_dispatch_id,omitempty"`
	AuthorTaskID  *int64  `json:"author_task_id,omitempty"`
	PolicyID      *int64  `json:"policy_id,omitempty"`
	// PolicyRefusal is, on the answer to a filing through the agent door
	// only, why the owner's content policy did not approve it (not stored).
	PolicyRefusal string `json:"policy_refusal,omitempty"`
}

// ContentObject is the audit_log `object` naming a content set.
func ContentObject(id int64) string { return "plugin_content_set:" + strconv.FormatInt(id, 10) }

// ContentEntryObject is the audit_log `object` naming a content entry.
func ContentEntryObject(id int64) string { return "plugin_content_entry:" + strconv.FormatInt(id, 10) }

// ContentVia is the approval source an auto-approved draft's audit row names.
func ContentVia(setID int64, key string) string {
	return "content_set " + strconv.FormatInt(setID, 10) + " entry " + key
}

// ContentSetSHA256 is THE binding of set cs as the owner is shown it: the
// lowercase hex SHA-256 of these lines, joined by "\n" —
//
//	muster content set v1
//	officer <officer>
//	plugin <plugin id>
//	expires <expires_at, RFC 3339 UTC to the second>
//	veto_hours <n>
//	max_per_day_per_venue <n>
//
// then one line per entry in key order, its fields joined by a tab:
//
//	<key> <venue> <kind> <body_sha256> <post_on> <tz> <media>
//
// where <media> is the media SHA-256s joined by "," or "later"; then, for a
// set with templates, the line "templates" and one line per template
// (templateLines: key, venue, kind, body_sha256, slots_sha256). A set with
// none has exactly the lines it had before templates existed. Keys,
// venues, kinds, days and zones hold no tab or newline (validated), and a
// body enters by its hash, so no two sets share a binding.
func ContentSetSHA256(cs ContentSet) string {
	lines := []string{"muster content set v1", "officer " + cs.Officer, "plugin " + strconv.FormatInt(cs.PluginID, 10),
		"expires " + cs.ExpiresAt.UTC().Truncate(time.Second).Format(time.RFC3339),
		"veto_hours " + strconv.Itoa(cs.VetoHours), "max_per_day_per_venue " + strconv.Itoa(cs.MaxPerDayPerVenue)}
	es := append([]ContentEntry(nil), cs.Entries...)
	sort.Slice(es, func(i, j int) bool { return es[i].Key < es[j].Key })
	for _, e := range es {
		media := "later"
		if e.MediaSHA256 != nil {
			media = strings.Join(e.MediaSHA256, ",")
		}
		lines = append(lines, strings.Join([]string{e.Key, e.Venue, e.TargetKind, e.BodySHA256, e.PostOnText(), e.TZ, media}, "\t"))
	}
	lines = append(lines, templateLines(cs.Templates)...)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// ContentToday is the day it is at now in zone tz (an unknown zone is UTC,
// but every stored zone was loaded when its set was created).
func ContentToday(now time.Time, tz string) time.Time {
	loc, err := time.LoadLocation(tz)
	if err != nil {
		loc = time.UTC
	}
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// VetoEndsAt is when e's veto window ends under set cs (nil while no media
// are bound).
func VetoEndsAt(cs ContentSet, e ContentEntry) *time.Time {
	if e.MediaBoundAt == nil {
		return nil
	}
	t := e.MediaBoundAt.Add(time.Duration(cs.VetoHours) * time.Hour)
	return &t
}

// ContentAutoApprovalRefusal is why outbound draft d, filed for entry e of
// set cs, may NOT be approved with no click at now — "" when every rule
// holds. consumedToday is how many of cs's entries on e's venue were already
// approved this way today (in e's zone). THE RULES, in the order they are
// checked:
//
//  1. its plugin checked it sendable, and it is still pending;
//  2. the set is approved (not pending, rejected or suspended) and
//     not expired;
//  3. the draft's officer, plugin, venue, kind and body hash are the
//     entry's, and the draft names no project (an entry names none, and
//     docs/plugins.md binds every automatic approval to the project: a
//     draft naming one is the owner's to approve);
//  4. today, in the entry's zone, is on or after its post_on;
//  5. its media are bound, the veto window since the binding has passed,
//     and it is not vetoed;
//  6. the draft's uploaded media hash, in order, to the entry's;
//  7. the entry is not consumed;
//  8. the set's per-venue daily cap is not reached.
func ContentAutoApprovalRefusal(cs ContentSet, e ContentEntry, d Draft, now time.Time, consumedToday int) string {
	switch {
	case d.Status != DraftPending || d.CheckState != CheckSendable:
		return "the draft is not pending with its plugin's check passed"
	case cs.Status != ContentSetApproved:
		return "content set " + strconv.FormatInt(cs.ID, 10) + " is " + cs.Status + ", not approved"
	case !now.Before(cs.ExpiresAt):
		return "content set " + strconv.FormatInt(cs.ID, 10) + " expired " + cs.ExpiresAt.UTC().Format(time.RFC3339)
	case e.SetID != cs.ID || d.ContentEntryID == nil || *d.ContentEntryID != e.ID:
		return "the draft is not filed for this entry"
	case d.Officer == nil || *d.Officer != cs.Officer:
		return "the draft's officer is not the set's"
	case d.PluginID == nil || *d.PluginID != cs.PluginID:
		return "the draft's plugin is not the set's"
	case d.Project != nil && *d.Project != "":
		return "the draft names project " + *d.Project + "; a content entry names none"
	case d.VenueText() != e.Venue:
		return "the draft's venue " + d.VenueText() + " is not the entry's " + e.Venue
	case d.Target().Kind != e.TargetKind:
		return "the draft is a " + d.Target().Kind + ", the entry a " + e.TargetKind
	case DraftBodySHA256(d.Body) != e.BodySHA256:
		return "the draft's body is not the entry's approved text"
	case ContentToday(now, e.TZ).Before(e.PostOn):
		return "entry " + e.Key + " is for " + e.PostOnText() + " (" + e.TZ + "), not yet"
	case e.MediaBoundAt == nil:
		return "entry " + e.Key + "'s media are not bound yet"
	case now.Before(*VetoEndsAt(cs, e)):
		return "entry " + e.Key + " is in its veto window until " + VetoEndsAt(cs, e).UTC().Format(time.RFC3339)
	case e.VetoedAt != nil:
		return "entry " + e.Key + " was vetoed"
	case len(d.MissingMedia()) > 0 || !slices.Equal(d.MediaSHA256(), e.MediaSHA256):
		return "the draft's media are not the entry's bound media"
	case e.ConsumedDraftID != nil:
		return "entry " + e.Key + " was already approved for draft " + strconv.FormatInt(*e.ConsumedDraftID, 10)
	case consumedToday >= cs.MaxPerDayPerVenue:
		return fmt.Sprintf("the set's cap of %d a day on %s is reached", cs.MaxPerDayPerVenue, e.Venue)
	}
	return ""
}

// validEntry checks one new entry's shape (the body is screened apart).
func (e NewContentEntry) validate() error {
	switch {
	case !contentKeyRE.MatchString(e.Key):
		return invalid("entry key %q is 1-64 lower-case letters, digits, '.', '_' and '-', starting with a letter or digit", e.Key)
	case !ValidVenue(e.Venue):
		return invalid("entry %s: venue is 1-64 lower-case letters, digits, '.', '_' and '-'", e.Key)
	case e.TargetKind != TargetPost:
		return invalid("entry %s: target_kind is post (the only kind a content set carries)", e.Key)
	case e.Media != nil && (len(e.Media) == 0 || len(e.Media) > MaxContentMedia):
		return invalid("entry %s: media_sha256 is 1-%d hashes, or left out for media later", e.Key, MaxContentMedia)
	case strings.TrimSpace(e.TZ) == "" || len(e.TZ) > 64 || strings.ContainsAny(e.TZ, "\t\n"):
		return invalid("entry %s: tz is an IANA time zone name", e.Key)
	}
	if _, err := time.LoadLocation(e.TZ); err != nil || e.TZ == "Local" {
		return invalid("entry %s: tz %q is not an IANA time zone name", e.Key, e.TZ)
	}
	if _, err := time.Parse(time.DateOnly, e.PostOn); err != nil {
		return invalid("entry %s: post_on is YYYY-MM-DD", e.Key)
	}
	seen := map[string]bool{}
	for _, h := range e.Media {
		if !sha256RE.MatchString(h) {
			return invalid("entry %s: a media hash is 64 lower-case hex digits", e.Key)
		}
		if seen[h] {
			return invalid("entry %s: media hash %s is named twice", e.Key, h)
		}
		seen[h] = true
	}
	return nil
}

const contentSetCols = `id, owner_id, plugin_id, officer, title, set_sha256, status, requested_by_user, decided_by_user, decided_at,
	decided_via, decision_reason, suspended_at, created_at, expires_at, veto_hours, max_per_day_per_venue,
	author_officer, author_agent_id, author_task_id, policy_id, author_dispatch_id`

func scanContentSet(row pgx.Row) (ContentSet, error) {
	var cs ContentSet
	err := row.Scan(&cs.ID, &cs.OwnerID, &cs.PluginID, &cs.Officer, &cs.Title, &cs.SetSHA256, &cs.Status, &cs.RequestedByUser,
		&cs.DecidedByUser, &cs.DecidedAt, &cs.DecidedVia, &cs.DecisionReason, &cs.SuspendedAt, &cs.CreatedAt, &cs.ExpiresAt,
		&cs.VetoHours, &cs.MaxPerDayPerVenue, &cs.AuthorOfficer, &cs.AuthorAgentID, &cs.AuthorTaskID, &cs.PolicyID, &cs.AuthorDispatchID)
	return cs, err
}

const contentEntryCols = `id, owner_id, set_id, key, venue, target_kind, body, body_sha256, post_on, tz, media_sha256, media_pinned, media,
	media_bound_at, media_bound_by, vetoed_at, veto_reason, consumed_draft_id, consumed_at, external_ref, media_purged_at`

func scanContentEntry(row pgx.Row) (ContentEntry, error) { return scanContentEntryWith(row) }

// scanContentEntryWith is scanContentEntry with extra columns after
// contentEntryCols.
func scanContentEntryWith(row pgx.Row, extra ...any) (ContentEntry, error) {
	var e ContentEntry
	var media []byte
	err := row.Scan(append([]any{&e.ID, &e.OwnerID, &e.SetID, &e.Key, &e.Venue, &e.TargetKind, &e.Body, &e.BodySHA256, &e.PostOn, &e.TZ,
		&e.MediaSHA256, &e.MediaPinned, &media, &e.MediaBoundAt, &e.MediaBoundBy, &e.VetoedAt, &e.VetoReason,
		&e.ConsumedDraftID, &e.ConsumedAt, &e.ExternalRef, &e.MediaPurgedAt}, extra...)...)
	if err == nil && len(media) > 0 {
		err = json.Unmarshal(media, &e.Media)
	}
	return e, err
}

// rowQuery is a pool or a transaction.
type rowQuery interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// contentEntriesOf is set id's entries in key order.
//
// Each consumed entry carries ConsumedDraftStatus: the status of the LATEST
// attempt of its draft's retry chain (the draft it consumed, or the newest
// retry of it), read in the same query.
func contentEntriesOf(ctx context.Context, q rowQuery, id int64) ([]ContentEntry, error) {
	rows, err := q.Query(ctx, `SELECT `+contentEntryCols+`,
		coalesce((SELECT d.status FROM plugin_reply_drafts d
		           WHERE d.id = plugin_content_entries.consumed_draft_id OR d.retry_of = plugin_content_entries.consumed_draft_id
		           ORDER BY d.id DESC LIMIT 1), '')
		FROM plugin_content_entries WHERE set_id = $1 ORDER BY key`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ContentEntry, error) {
		var st string
		e, err := scanContentEntryWith(r, &st)
		e.ConsumedDraftStatus = DraftStatus(st)
		return e, err
	})
}

// CreateContentSet stores a new PENDING content set of the principal's plugin
// in.Plugin, bound to officer in.Officer, with its entries. Each body is
// screened as an outbound draft's is (ScreenOutbound) and stored in the form
// it will be filed in, and held to its venue's rules (CheckVenueRules): an
// entry that could never be filed is refused now, naming its key.
func (s *PGStore) CreateContentSet(ctx context.Context, in NewContentSet) (ContentSet, error) {
	title := strings.TrimSpace(in.Title)
	switch {
	case ValidName(in.Plugin) != nil:
		return ContentSet{}, invalid("plugin is the name of one of your plugins")
	case title == "" || utf8.RuneCountInString(title) > MaxContentTitleRunes || !utf8.ValidString(title):
		return ContentSet{}, invalid("title is 1-%d characters", MaxContentTitleRunes)
	case len(in.Entries) == 0 && len(in.Templates) == 0:
		return ContentSet{}, invalid("a content set has 1-%d entries, or 1-%d templates, or both", MaxContentEntries, MaxContentTemplates)
	case len(in.Entries) > MaxContentEntries:
		return ContentSet{}, invalid("a content set has at most %d entries", MaxContentEntries)
	}
	veto, perDay := DefaultVetoHours, DefaultMaxPerDayPerVenue
	if in.VetoHours != nil {
		veto = *in.VetoHours
	}
	if in.MaxPerDayPerVenue != nil {
		perDay = *in.MaxPerDayPerVenue
	}
	if veto < 0 || veto > MaxVetoHours {
		return ContentSet{}, invalid("veto_hours is 0-%d", MaxVetoHours)
	}
	for _, ne := range in.Entries {
		if ne.Media == nil && veto < MinVetoHoursMediaLater {
			// media bound later are seen by the owner only in the veto
			// window: it must leave them time to look (round 1)
			return ContentSet{}, invalid("entry %s has media later, so veto_hours is at least %d (the owner sees media bound later only in that window)",
				ne.Key, MinVetoHoursMediaLater)
		}
	}
	if perDay < 1 || perDay > MaxPerDayPerVenueCap {
		return ContentSet{}, invalid("max_per_day_per_venue is 1-%d", MaxPerDayPerVenueCap)
	}
	now := time.Now().UTC().Truncate(time.Second)
	expires := in.ExpiresAt.UTC().Truncate(time.Second)
	if in.ExpiresAt.IsZero() {
		expires = now.Add(MaxContentSetDays * 24 * time.Hour)
	}
	// a margin under the CHECK's bound: created_at is the insert's now()
	if !expires.After(now) || expires.After(now.Add(MaxContentSetDays*24*time.Hour)) {
		return ContentSet{}, invalid("expires_at is after now and at most %d days from now", MaxContentSetDays)
	}
	entries := make([]ContentEntry, 0, len(in.Entries))
	keys := map[string]bool{}
	for _, ne := range in.Entries {
		if err := ne.validate(); err != nil {
			return ContentSet{}, err
		}
		if keys[ne.Key] {
			return ContentSet{}, invalid("entry key %s is used twice", ne.Key)
		}
		keys[ne.Key] = true
		body, err := ScreenOutbound(ne.Body, s.denyWords, in.PublicLinks)
		if err != nil {
			return ContentSet{}, fmt.Errorf("entry %s: %w", ne.Key, err)
		}
		media := 1 // media later: at least one is assumed; the filing re-checks the real count
		if ne.Media != nil {
			media = len(ne.Media)
		}
		if err := CheckVenueRules(ne.Venue, ne.TargetKind, body, media); err != nil {
			return ContentSet{}, fmt.Errorf("entry %s: %w", ne.Key, err)
		}
		day, _ := time.Parse(time.DateOnly, ne.PostOn)
		entries = append(entries, ContentEntry{Key: ne.Key, Venue: ne.Venue, TargetKind: ne.TargetKind, Body: body,
			BodySHA256: DraftBodySHA256(body), PostOn: day, TZ: ne.TZ, MediaSHA256: ne.Media, MediaPinned: ne.Media != nil})
	}
	templates, err := s.prepareTemplates(in.Templates, in.PublicLinks, keys)
	if err != nil {
		return ContentSet{}, err
	}
	var cs ContentSet
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		p, err := scanPlugin(tx.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE name = $1 AND revoked_at IS NULL AND `+ownedByPrincipal+` FOR SHARE`, in.Plugin))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if p.DeliverTo == nil || *p.DeliverTo != DeliverToOfficerPrefix+in.Officer {
			return invalid("plugin %s is not bound to officer %s (deliver_to)", p.Name, in.Officer)
		}
		if !p.Has(CapDraftChecks) {
			return invalid("plugin %s does not check drafts (draft_checks): a content set's posts go through its check", p.Name)
		}
		owner, ok := p.PersonalOwner()
		if !ok {
			return invalid("a server app takes no content set")
		}
		if err := s.officerDefined(ctx, owner, in.Officer); err != nil {
			return err
		}
		probe := ContentSet{PluginID: p.ID, Officer: in.Officer, ExpiresAt: expires, VetoHours: veto, MaxPerDayPerVenue: perDay, Entries: entries,
			Templates: templates}
		// 🔴 THE CHAIN IS RE-READ HERE, in the filing's transaction: the
		// agent, its bound task and that task's hand-off by the officer.
		var authorOfficer *string
		var authorAgent, authorDispatch, authorTask *int64
		if in.Author != nil {
			if err := contentAuthorChainTx(ctx, tx, owner, *in.Author); err != nil {
				return err
			}
			authorOfficer, authorTask = &in.Author.Officer, &in.Author.TaskID
			if in.Author.DispatchID > 0 {
				authorDispatch = &in.Author.DispatchID
			} else {
				authorAgent = &in.Author.AgentID
			}
		}
		if cs, err = scanContentSet(tx.QueryRow(ctx, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256,
				created_at, expires_at, veto_hours, max_per_day_per_venue, author_officer, author_agent_id, author_task_id, author_dispatch_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13) RETURNING `+contentSetCols,
			owner, p.ID, in.Officer, title, ContentSetSHA256(probe), now, expires, veto, perDay, authorOfficer, authorAgent, authorTask, authorDispatch)); err != nil {
			return err
		}
		for _, e := range entries {
			got, err := scanContentEntry(tx.QueryRow(ctx, `INSERT INTO plugin_content_entries (owner_id, set_id, key, venue, target_kind, body,
					body_sha256, post_on, tz, media_sha256, media_pinned)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING `+contentEntryCols,
				owner, cs.ID, e.Key, e.Venue, e.TargetKind, e.Body, e.BodySHA256, e.PostOn, e.TZ, e.MediaSHA256, e.MediaPinned))
			if err != nil {
				return err
			}
			cs.Entries = append(cs.Entries, got)
		}
		sort.Slice(cs.Entries, func(i, j int) bool { return cs.Entries[i].Key < cs.Entries[j].Key })
		if err := insertTemplatesTx(ctx, tx, owner, &cs, templates); err != nil {
			return err
		}
		detail := map[string]any{
			"plugin_id": p.ID, "officer": in.Officer, "entries": len(entries), "templates": len(templates), "set_sha256": cs.SetSHA256,
			"expires_at": expires.Format(time.RFC3339), "veto_hours": veto, "max_per_day_per_venue": perDay}
		if in.Author != nil {
			detail["author_officer"], detail["author_agent_id"], detail["author_task_id"] = in.Author.Officer, in.Author.AgentID, in.Author.TaskID
			if in.Author.DispatchID > 0 {
				detail["author_dispatch_id"], detail["author_host"] = in.Author.DispatchID, in.Author.Host
			}
		}
		if err := audit(ctx, tx, "plugin.content_set.created", ContentObject(cs.ID), detail); err != nil {
			return err
		}
		if in.Author == nil {
			return nil
		}
		cs, _, err = policyApproveTx(ctx, tx, owner, cs, *in.Author)
		return err
	})
	if err != nil {
		return ContentSet{}, err
	}
	return cs, nil
}

// ContentSet is one of the principal's content sets with its entries
// (row-level security: another owner's reads as ErrNotFound).
func (s *PGStore) ContentSet(ctx context.Context, id int64) (ContentSet, error) {
	cs, err := scanContentSet(s.pool.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ContentSet{}, ErrNotFound
	}
	if err != nil {
		return ContentSet{}, err
	}
	err = setChildrenOf(ctx, s.pool, &cs)
	return cs, err
}

// ContentSets is the principal's content sets in statuses (all when none
// named), newest first, at most limit, each with its entries; with officer
// set, that officer's only.
func (s *PGStore) ContentSets(ctx context.Context, officer string, statuses []string, limit int) ([]ContentSet, error) {
	return s.contentSets(ctx, 0, officer, statuses, limit)
}

// contentSets is ContentSets, and only owner's sets when owner > 0 — an
// explicit owner predicate, so a set row-level security admits for another
// reason (a team of the reader's, team_read) is not read as owner's.
func (s *PGStore) contentSets(ctx context.Context, owner int64, officer string, statuses []string, limit int) ([]ContentSet, error) {
	if limit <= 0 || limit > 200 {
		limit = 200
	}
	if statuses == nil {
		statuses = []string{}
	}
	rows, err := s.pool.Query(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets
		WHERE (cardinality($1::text[]) = 0 OR status = ANY ($1)) AND ($2 = '' OR officer = $2) AND ($4::bigint = 0 OR owner_id = $4)
		ORDER BY id DESC LIMIT $3`, statuses, officer, limit, owner)
	if err != nil {
		return nil, err
	}
	sets, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ContentSet, error) { return scanContentSet(r) })
	if err != nil {
		return nil, err
	}
	for i := range sets {
		if err := setChildrenOf(ctx, s.pool, &sets[i]); err != nil {
			return nil, err
		}
	}
	return sets, nil
}

// ContentSetDecision is the owner's decision on a pending set.
type ContentSetDecision struct {
	Approve bool
	// SetSHA256 must be ContentSetSHA256 of the set as it is now.
	SetSHA256 string
	// Reason goes with a rejection only.
	Reason string
	Via    DraftDecisionSource
}

// DecideContentSet approves or rejects one of the principal's PENDING,
// unexpired content sets, refusing a SetSHA256 that is not the set's binding
// now (ErrContentSetChanged: an entry's media were bound since it was shown).
// An approval records that binding as the set's set_sha256.
func (s *PGStore) DecideContentSet(ctx context.Context, id int64, dec ContentSetDecision) (ContentSet, error) {
	reason, err := ScreenDecisionReason(dec.Reason)
	if err != nil {
		return ContentSet{}, err
	}
	switch {
	case dec.Approve && reason != "":
		return ContentSet{}, invalid("a reason goes with a rejection, not an approval")
	case !sha256RE.MatchString(dec.SetSHA256):
		return ContentSet{}, invalid("set_sha256 is the set's SHA-256 as it was shown, 64 lower-case hex digits")
	case dec.Via.Via == DraftViaMCP && (dec.Via.Host == "" || dec.Via.Session == ""):
		return ContentSet{}, invalid("an MCP decision names its host and session")
	}
	var reasonArg *string
	if reason != "" {
		reasonArg = &reason
	}
	var cs ContentSet
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentSet(tx.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := setChildrenOf(ctx, tx, &cur); err != nil {
			return err
		}
		cs = cur
		if cur.Status != ContentSetPending {
			return ErrContentState
		}
		if dec.Approve && !time.Now().Before(cur.ExpiresAt) {
			return invalid("content set %d expired %s: create it again", id, cur.ExpiresAt.UTC().Format(time.RFC3339))
		}
		binding := ContentSetSHA256(cur)
		if dec.SetSHA256 != binding {
			return ErrContentSetChanged
		}
		status, action := ContentSetRejected, "plugin.content_set.rejected"
		if dec.Approve {
			status, action = ContentSetApproved, "plugin.content_set.approved"
		}
		via := dec.Via.String()
		if cs, err = scanContentSet(tx.QueryRow(ctx, `UPDATE plugin_content_sets
			SET status = $2, decided_at = now(), decided_via = nullif($3, ''), decision_reason = $4, set_sha256 = $5
			WHERE id = $1 RETURNING `+contentSetCols, id, status, via, reasonArg, binding)); err != nil {
			return err
		}
		cs.Entries, cs.Templates = cur.Entries, cur.Templates
		detail := map[string]any{"set_sha256": binding, "entries": len(cur.Entries), "templates": len(cur.Templates)}
		if via != "" {
			detail["decided_via"] = via
		}
		if reasonArg != nil {
			detail["reason"] = *reasonArg
		}
		return audit(ctx, tx, action, ContentObject(id), detail)
	})
	return cs, err
}

// SuspendContentSet is the owner's stop switch: approved set id is
// suspended, and none of its entries is approved again. Suspending is final
// (a new set replaces it).
func (s *PGStore) SuspendContentSet(ctx context.Context, id int64) (ContentSet, error) {
	var cs ContentSet
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentSet(tx.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		cs = cur
		if cur.Status != ContentSetApproved {
			return ErrContentState
		}
		if cs, err = scanContentSet(tx.QueryRow(ctx, `UPDATE plugin_content_sets SET status = 'suspended', suspended_at = now()
			WHERE id = $1 RETURNING `+contentSetCols, id)); err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.content_set.suspended", ContentObject(id), map[string]any{})
	})
	if err == nil {
		err = setChildrenOf(ctx, s.pool, &cs)
	}
	return cs, err
}

// ContentEntry is one of the principal's content entries with its set.
func (s *PGStore) ContentEntry(ctx context.Context, id int64) (ContentEntry, ContentSet, error) {
	e, err := scanContentEntry(s.pool.QueryRow(ctx, `SELECT `+contentEntryCols+` FROM plugin_content_entries WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ContentEntry{}, ContentSet{}, ErrNotFound
	}
	if err != nil {
		return ContentEntry{}, ContentSet{}, err
	}
	cs, err := scanContentSet(s.pool.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1`, e.SetID))
	return e, cs, err
}

// VetoContentEntry is the owner's veto of one entry: it is never approved.
// A consumed entry (its draft already approved) is ErrContentState: reject
// or withdraw that draft on the Asks page instead.
func (s *PGStore) VetoContentEntry(ctx context.Context, id int64, reason string) (ContentEntry, error) {
	why, err := ScreenDecisionReason(reason)
	if err != nil {
		return ContentEntry{}, err
	}
	var whyArg *string
	if why != "" {
		if utf8.RuneCountInString(why) > 500 {
			return ContentEntry{}, invalid("a veto's reason is at most 500 characters")
		}
		whyArg = &why
	}
	var e ContentEntry
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentEntry(tx.QueryRow(ctx, `SELECT `+contentEntryCols+` FROM plugin_content_entries WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		e = cur
		if cur.VetoedAt != nil {
			return nil // vetoed already: the same answer
		}
		if cur.ConsumedDraftID != nil {
			return ErrContentState
		}
		if e, err = scanContentEntry(tx.QueryRow(ctx, `UPDATE plugin_content_entries SET vetoed_at = now(), veto_reason = $2
			WHERE id = $1 RETURNING `+contentEntryCols, id, whyArg)); err != nil {
			return err
		}
		detail := map[string]any{"set_id": e.SetID, "key": e.Key}
		if whyArg != nil {
			detail["reason"] = *whyArg
		}
		return audit(ctx, tx, "plugin.content_entry.vetoed", ContentEntryObject(id), detail)
	})
	return e, err
}

// BindContentMedia is the OWNER's binding of media (already in the object
// store, each under ContentMediaKeyPrefix) to entry id, in order (nothing
// else binds an entry's media: a plugin never does). The entry must be neither vetoed nor consumed, its set pending or approved; an
// entry whose set named its hashes (pinned) takes exactly those bytes. A
// binding replaces the previous one (old is what it replaced: the caller
// deletes those objects) and starts the entry's veto window again.
func (s *PGStore) BindContentMedia(ctx context.Context, id int64, media []ContentMedia) (e ContentEntry, old []ContentMedia, err error) {
	if len(media) == 0 || len(media) > MaxContentMedia {
		return ContentEntry{}, nil, invalid("an entry's media are 1-%d files", MaxContentMedia)
	}
	hashes := make([]string, 0, len(media))
	for _, m := range media {
		if !sha256RE.MatchString(m.SHA256) {
			return ContentEntry{}, nil, invalid("sha256 is 64 lower-case hex digits")
		}
		if max, ok := MediaTypes[m.ContentType]; !ok || m.Size <= 0 || m.Size > max {
			return ContentEntry{}, nil, invalid("a medium is PNG, JPEG or WebP up to 5 MiB, or MP4 up to 100 MiB")
		}
		if !IsContentMediaKey(m.Key) {
			return ContentEntry{}, nil, invalid("a medium's object key is muster's")
		}
		if slices.Contains(hashes, m.SHA256) {
			return ContentEntry{}, nil, invalid("medium %s is named twice", m.SHA256)
		}
		hashes = append(hashes, m.SHA256)
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentEntry(tx.QueryRow(ctx, `SELECT `+contentEntryCols+` FROM plugin_content_entries WHERE id = $1 FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		cs, err := scanContentSet(tx.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1`, cur.SetID))
		if err != nil {
			return err
		}
		e = cur
		switch {
		case cur.VetoedAt != nil || cur.ConsumedDraftID != nil || cur.MediaPurgedAt != nil:
			return ErrContentState
		case cs.Status != ContentSetPending && cs.Status != ContentSetApproved:
			return ErrContentState
		case cur.MediaPinned && !slices.Equal(cur.MediaSHA256, hashes):
			return invalid("entry %s's set named its media's hashes: bind exactly those bytes, in order", cur.Key)
		}
		// A video is held to its venue's rules now, when the owner binds it,
		// not first on its day (an image's are checked at the draft's upload,
		// as before): its size, a reel's shape, and a reel alone.
		for _, m := range media {
			if !strings.HasPrefix(m.ContentType, "video/") {
				continue
			}
			if err := CheckVenueMedia(cur.Venue, m.ContentType, m.Size, m.Width, m.Height, m.Duration); err != nil {
				return err
			}
			if err := CheckVenueVideoAlone(cur.Venue, m.ContentType, len(media)); err != nil {
				return err
			}
		}
		if cur.MediaBoundAt != nil && slices.Equal(cur.MediaSHA256, hashes) {
			return nil // the same media again: the stored binding is the answer
		}
		blob, err := json.Marshal(media)
		if err != nil {
			return err
		}
		if e, err = scanContentEntry(tx.QueryRow(ctx, `UPDATE plugin_content_entries
			SET media_sha256 = $2, media = $3::jsonb, media_bound_at = now()
			WHERE id = $1 RETURNING `+contentEntryCols, id, hashes, string(blob))); err != nil {
			return err
		}
		old = cur.Media
		return audit(ctx, tx, "plugin.content_entry.media_bound", ContentEntryObject(id), map[string]any{
			"set_id": cs.ID, "key": cur.Key, "media_sha256": hashes, "rebound": cur.MediaBoundAt != nil})
	})
	return e, old, err
}

// ContentEntryState is where an entry stands, as the officer's Content tab
// and officer_content_due name it.
const (
	ContentStateScheduled    = "scheduled"         // its day has not come
	ContentStateWaitingMedia = "waiting_for_media" // its media are not bound
	ContentStateInVeto       = "in_veto"           // in its veto window
	ContentStateDue          = "due"               // may be filed now
	ContentStateApproved     = "approved"          // its draft was approved, not yet sent
	ContentStatePosted       = "posted"            // sent (external_ref)
	ContentStateVetoed       = "vetoed"
	ContentStateMissed       = "missed" // never approved, and its set no longer can
	// its draft was approved, then did not go out (the latest attempt of
	// its retry chain): failed, withdrawn or rejected by the owner, expired
	// unsent, or claimed with no result (it MAY have been posted)
	ContentStateFailed      = "failed"
	ContentStateWithdrawn   = "withdrawn"
	ContentStateExpired     = "expired"
	ContentStateUnconfirmed = "unconfirmed"
	ContentStatePending     = "set_pending"
)

// EntryState is entry e of set cs's state at now.
func EntryState(cs ContentSet, e ContentEntry, now time.Time) string {
	switch {
	case e.ExternalRef != nil, e.ConsumedDraftStatus == DraftSent:
		return ContentStatePosted
	case e.ConsumedDraftID != nil:
		switch e.ConsumedDraftStatus {
		case DraftFailed:
			return ContentStateFailed
		case DraftRejected, DraftSuperseded:
			return ContentStateWithdrawn
		case DraftExpired:
			return ContentStateExpired
		case DraftUnconfirmed:
			return ContentStateUnconfirmed
		}
		return ContentStateApproved
	case e.VetoedAt != nil:
		return ContentStateVetoed
	case cs.Status == ContentSetPending:
		return ContentStatePending
	case cs.Status != ContentSetApproved || !now.Before(cs.ExpiresAt):
		return ContentStateMissed
	case ContentToday(now, e.TZ).Before(e.PostOn):
		if e.MediaBoundAt == nil {
			return ContentStateWaitingMedia
		}
		return ContentStateScheduled
	case e.MediaBoundAt == nil:
		return ContentStateWaitingMedia
	case now.Before(*VetoEndsAt(cs, e)):
		return ContentStateInVeto
	}
	return ContentStateDue
}

// DueContentEntry is one entry officer_content_due lists.
type DueContentEntry struct {
	EntryID int64  `json:"content_entry"`
	SetID   int64  `json:"set_id"`
	Key     string `json:"key"`
	Plugin  string `json:"plugin"`
	Venue   string `json:"venue"`
	Kind    string `json:"target_kind"`
	Body    string `json:"body"`
	PostOn  string `json:"post_on"`
	TZ      string `json:"tz"`
	State   string `json:"state"`
	MediaN  int    `json:"media_count"`
	// Media are the entry's bound media, in order (a carousel's, the cover
	// first): the ref to file each under in officer_post_draft, its SHA-256,
	// and the plugin route its bytes are read from. Empty until bound.
	Media     []DueContentMedia `json:"media"`
	VetoEnds  *time.Time        `json:"veto_ends_at,omitempty"`
	DraftID   *int64            `json:"draft_id,omitempty"`
	DraftNote string            `json:"draft,omitempty"`
	// SetDayLeft is how many more entries of this entry's set on this
	// entry's venue muster would still approve with no click today: the
	// set's max_per_day_per_venue less the ones already consumed on today's
	// date in THIS entry's zone (contentConsumedToday, the cap rule's own
	// count), never below 0. At 0 a draft filed for it waits for the owner.
	SetDayLeft int `json:"set_day_left"`
	// SetTitle is the title of the content set the entry belongs to, as its
	// owner approved it.
	SetTitle string `json:"set_title"`
}

// DueContentMedia is one bound medium as officer_content_due lists it.
type DueContentMedia struct {
	Ref         string `json:"ref"`
	SHA256      string `json:"sha256"`
	ContentType string `json:"content_type"`
	Path        string `json:"path"`
}

// ContentMediaRef is the media ref medium n (1-based) of entry key is filed
// under: "<key>/<n>" (a valid media ref: a key is one ref segment).
func ContentMediaRef(key string, n int) string { return key + "/" + strconv.Itoa(n) }

// ContentMediaPath is the plugin route medium n (1-based) of entry id is
// read from (internal/api registers it).
func ContentMediaPath(id int64, n int) string {
	return "/plugin/v1/content-entries/" + strconv.FormatInt(id, 10) + "/media/" + strconv.Itoa(n)
}

// dueMediaOf is e's bound media as officer_content_due lists them ([] when
// none are bound).
func dueMediaOf(e ContentEntry) []DueContentMedia {
	out := []DueContentMedia{}
	for i, m := range e.Media {
		out = append(out, DueContentMedia{Ref: ContentMediaRef(e.Key, i+1), SHA256: m.SHA256, ContentType: m.ContentType, Path: ContentMediaPath(e.ID, i+1)})
	}
	return out
}

// ContentMediaForPlugin is medium n (1-based) of entry id, for the set's OWN
// plugin pluginID to read its bytes and upload them to the entry's draft
// (read-only: it never binds or replaces anything). Another plugin's entry,
// or one past the entry's media, is ErrNotFound. why is set (and no medium
// returned) when the entry may not be read now: its set is not approved or
// has expired, the entry is vetoed, or its media are not bound.
func (s *PGStore) ContentMediaForPlugin(ctx context.Context, pluginID, id int64, n int) (m ContentMedia, why string, err error) {
	e, cs, err := s.ContentEntry(ctx, id)
	if err != nil {
		return ContentMedia{}, "", err
	}
	switch {
	case cs.PluginID != pluginID:
		return ContentMedia{}, "", ErrNotFound
	case cs.Status != ContentSetApproved:
		return ContentMedia{}, "its content set is " + cs.Status + ", not approved", nil
	case !time.Now().Before(cs.ExpiresAt):
		return ContentMedia{}, "its content set expired", nil
	case e.VetoedAt != nil:
		return ContentMedia{}, "the entry was vetoed", nil
	case e.MediaBoundAt == nil:
		return ContentMedia{}, "the entry's media are not bound yet", nil
	case e.MediaPurgedAt != nil:
		return ContentMedia{}, "the entry's media were deleted: it can no longer be posted", nil
	case n < 1 || n > len(e.Media):
		return ContentMedia{}, "", ErrNotFound
	}
	return e.Media[n-1], "", nil
}

// ContentDue is officer's entries whose day has come (in their zones) and
// that may still go out, across its owner's approved, unexpired sets: each
// with its state (due, waiting_for_media or in_veto), the live draft
// already filed for it, if any, and how many more its set may still approve
// today on its venue (SetDayLeft). Read as ctx's principal (the officer's
// owner).
func (s *PGStore) ContentDue(ctx context.Context, officer string, now time.Time) ([]DueContentEntry, error) {
	sets, err := s.ContentSets(ctx, officer, []string{ContentSetApproved}, 200)
	if err != nil {
		return nil, err
	}
	names := map[int64]string{}
	type dayKey struct {
		set       int64
		venue, tz string
	}
	consumed := map[dayKey]int{}
	var out []DueContentEntry
	for _, cs := range sets {
		if !now.Before(cs.ExpiresAt) {
			continue
		}
		name, ok := names[cs.PluginID]
		if !ok {
			if err := s.pool.QueryRow(ctx, `SELECT name FROM plugins WHERE id = $1`, cs.PluginID).Scan(&name); err != nil {
				return nil, err
			}
			names[cs.PluginID] = name
		}
		for _, e := range cs.Entries {
			st := EntryState(cs, e, now)
			if st != ContentStateDue && st != ContentStateInVeto && !(st == ContentStateWaitingMedia && !ContentToday(now, e.TZ).Before(e.PostOn)) {
				continue
			}
			d := DueContentEntry{EntryID: e.ID, SetID: cs.ID, SetTitle: cs.Title, Key: e.Key, Plugin: name, Venue: e.Venue, Kind: e.TargetKind, Body: e.Body,
				PostOn: e.PostOnText(), TZ: e.TZ, State: st, MediaN: len(e.MediaSHA256), Media: dueMediaOf(e), VetoEnds: VetoEndsAt(cs, e)}
			k := dayKey{cs.ID, e.Venue, e.TZ}
			n, ok := consumed[k]
			if !ok {
				if n, err = contentConsumedToday(ctx, s.pool, cs.ID, e.Venue, e.TZ); err != nil {
					return nil, err
				}
				consumed[k] = n
			}
			d.SetDayLeft = max(cs.MaxPerDayPerVenue-n, 0)
			var draft int64
			var status string
			err := s.pool.QueryRow(ctx, `SELECT id, status FROM plugin_reply_drafts WHERE content_entry_id = $1 AND status IN ('pending', 'approved')
				ORDER BY id DESC LIMIT 1`, e.ID).Scan(&draft, &status)
			switch {
			case err == nil:
				d.DraftID, d.DraftNote = &draft, "draft "+strconv.FormatInt(draft, 10)+" is already filed for it ("+status+"): do not file another"
			case !errors.Is(err, pgx.ErrNoRows):
				return nil, err
			}
			out = append(out, d)
		}
	}
	return out, nil
}

// contentEntryForFiling is the entry an outbound draft names, read in the
// filing's transaction: it must be an entry of a set of plugin pluginID and
// officer, owned by owner (ErrInvalid otherwise). Whether it will be approved
// is not decided here.
func contentEntryForFiling(ctx context.Context, tx pgx.Tx, owner, pluginID int64, officer string, id int64) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_content_entries e JOIN plugin_content_sets s ON s.id = e.set_id
		WHERE e.id = $1 AND s.owner_id = $2 AND s.plugin_id = $3 AND s.officer = $4)`, id, owner, pluginID, officer).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return invalid("content_entry %d is not an entry of a content set of this plugin and officer", id)
	}
	return nil
}

// autoApproveContentTx, inside CheckDraft's transaction (after the sendable
// verdict is written), approves outbound draft d with no click when it was
// filed for a content entry and EVERY rule of ContentAutoApprovalRefusal
// holds, consuming the entry in the same transaction. It answers the draft as
// it now is and, when it was not approved, why ("" when it was).
//
// 🔴 THE SET'S ROW IS LOCKED FIRST, then the entry's: two drafts racing for
// one entry (or two entries for one day's cap) are serialised on the set, so
// exactly one wins; consumed_draft_id's UNIQUE and the conditional update are
// the second and third guards.
func (s *PGStore) autoApproveContentTx(ctx context.Context, tx pgx.Tx, d Draft) (Draft, string, error) {
	// 🔴 NEVER FOR AN OFFICER IN SHADOW MODE (read now, in this
	// transaction): its draft waits for its owner, and its claim holds it.
	if d.Officer != nil && s.officers == nil {
		// 🔴 FAIL CLOSED: the mode cannot be read, so nothing is approved.
		return d, "", ErrOfficerUnavailable
	}
	if d.Officer != nil {
		shadow, err := s.officers.ShadowTx(ctx, tx, d.OwnerID, *d.Officer)
		if err != nil {
			return d, "", err
		}
		if shadow {
			return d, "its officer is in shadow mode: a content set approves nothing for it", nil
		}
	}
	if d.ContentTemplateID != nil {
		return s.autoApproveTemplateTx(ctx, tx, d)
	}
	if d.ContentEntryID == nil {
		return d, "", nil
	}
	var setID int64
	if err := tx.QueryRow(ctx, `SELECT set_id FROM plugin_content_entries WHERE id = $1`, *d.ContentEntryID).Scan(&setID); err != nil {
		return d, "", err
	}
	cs, err := scanContentSet(tx.QueryRow(ctx, `SELECT `+contentSetCols+` FROM plugin_content_sets WHERE id = $1 FOR UPDATE`, setID))
	if err != nil {
		return d, "", err
	}
	e, err := scanContentEntry(tx.QueryRow(ctx, `SELECT `+contentEntryCols+` FROM plugin_content_entries WHERE id = $1 FOR UPDATE`, *d.ContentEntryID))
	if err != nil {
		return d, "", err
	}
	today, err := contentConsumedToday(ctx, tx, cs.ID, e.Venue, e.TZ)
	if err != nil {
		return d, "", err
	}
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return d, "", err
	}
	if why := ContentAutoApprovalRefusal(cs, e, d, now, today); why != "" {
		return d, why, nil
	}
	tag, err := tx.Exec(ctx, `UPDATE plugin_content_entries SET consumed_draft_id = $2, consumed_at = now()
		WHERE id = $1 AND consumed_draft_id IS NULL AND vetoed_at IS NULL`, e.ID, d.ID)
	if err != nil {
		return d, "", err
	}
	if tag.RowsAffected() != 1 {
		return d, "entry " + e.Key + " was already approved for another draft", nil
	}
	approved, err := scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET status = 'approved', decided_at = now(), approved_at = now(),
		approved_body_sha256 = $2, approved_media_sha256 = $3
		WHERE id = $1 AND status = 'pending' RETURNING `+draftCols, d.ID, DraftBodySHA256(d.Body), d.MediaSHA256()))
	if err != nil {
		return d, "", err
	}
	if err := audit(ctx, tx, "plugin.draft.approved", DraftObject(d.ID), map[string]any{
		"message_id": 0, "decided_via": ContentVia(cs.ID, e.Key), "content_set_id": cs.ID, "content_entry_id": e.ID,
		"set_sha256": cs.SetSHA256}); err != nil {
		return d, "", err
	}
	if err := audit(ctx, tx, "plugin.content_entry.consumed", ContentEntryObject(e.ID), map[string]any{
		"set_id": cs.ID, "key": e.Key, "draft_id": d.ID}); err != nil {
		return d, "", err
	}
	approved.ContentApproved = true
	return approved, "", nil
}

// contentConsumedToday is how many entries of set setID on venue were
// consumed (approved with no click) on today's date in zone tz, by the
// database's clock: the count ContentAutoApprovalRefusal receives as
// consumedToday, and the one officer_content_due's set_day_left is computed
// from (ContentDue). 🔴 ONE QUERY for both, so the number an officer reads is
// the number the cap is checked against.
func contentConsumedToday(ctx context.Context, q rowQuerier, setID int64, venue, tz string) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(*) FROM plugin_content_entries
		WHERE set_id = $1 AND venue = $2 AND consumed_at IS NOT NULL
		  AND (consumed_at AT TIME ZONE $3)::date = (now() AT TIME ZONE $3)::date`, setID, venue, tz).Scan(&n)
	return n, err
}

// contentSentTx records, in a sent result's transaction, the post's
// reference on the entry draft d (or the root of its retry chain) consumed.
func contentSentTx(ctx context.Context, tx pgx.Tx, d Draft, ref string) error {
	if strings.TrimSpace(ref) == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE plugin_content_entries SET external_ref = left($2, 200)
		WHERE consumed_draft_id = $1 AND external_ref IS NULL`, d.ChainRoot(), ref)
	return err
}

// PurgeableContentMedia is one entry whose media objects no post can need
// any more (ContentMediaToPurge).
type PurgeableContentMedia struct {
	EntryID int64
	// BoundAt is the binding these keys are (MarkContentMediaPurged marks
	// only that binding).
	BoundAt time.Time
	Keys    []string
}

// ContentMediaToPurge is up to limit entries, across every owner (call it as
// authz.System), whose bound media objects are still in the store but can no
// longer be posted, so muster deletes them (internal/api
// RunContentMediaSweep):
//
//   - the entry was vetoed (final), or
//   - it was POSTED: it has the post's reference, or the latest attempt of
//     its draft's retry chain was sent (EntryState's "posted"), or
//   - its set was rejected or suspended (both final), or
//   - its set has expired (ContentMediaForPlugin serves nothing past it).
//
// 🔴 AN ENTRY STILL SCHEDULED, DUE, IN ITS VETO WINDOW, OR CONSUMED BY A
// DRAFT THAT HAS NOT GONE OUT IS NEVER LISTED: its plugin may still read its
// media (a failed draft is retried by re-reading them). Those wait for the
// post or for the set's expiry. Only terminal states are listed, so nothing
// listed can become postable again.
func (s *PGStore) ContentMediaToPurge(ctx context.Context, now time.Time, limit int) ([]PurgeableContentMedia, error) {
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.media_bound_at, e.media
		FROM plugin_content_entries e JOIN plugin_content_sets cs ON cs.id = e.set_id
		WHERE e.media_bound_at IS NOT NULL AND e.media_purged_at IS NULL
		  AND (e.vetoed_at IS NOT NULL
		    OR e.external_ref IS NOT NULL
		    OR (e.consumed_draft_id IS NOT NULL AND coalesce((SELECT d.status FROM plugin_reply_drafts d
		           WHERE d.id = e.consumed_draft_id OR d.retry_of = e.consumed_draft_id
		           ORDER BY d.id DESC LIMIT 1), '') = 'sent')
		    OR cs.status IN ('rejected', 'suspended')
		    OR cs.expires_at <= $1)
		ORDER BY e.id LIMIT $2`, now, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PurgeableContentMedia, error) {
		var p PurgeableContentMedia
		var blob []byte
		if err := r.Scan(&p.EntryID, &p.BoundAt, &blob); err != nil {
			return p, err
		}
		var media []ContentMedia
		if err := json.Unmarshal(blob, &media); err != nil {
			return p, err
		}
		for _, m := range media {
			p.Keys = append(p.Keys, m.Key)
		}
		return p, nil
	})
}

// MarkContentMediaPurged records that entry id's media objects of the binding
// made at boundAt were deleted (call it as authz.System, AFTER the deletes:
// a mark that fails leaves the entry listed, and deleting again is a no-op).
// It reports whether it marked: a binding that changed since it was listed is
// left for the next pass, which lists the new one.
func (s *PGStore) MarkContentMediaPurged(ctx context.Context, id int64, boundAt time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE plugin_content_entries SET media_purged_at = now()
		WHERE id = $1 AND media_purged_at IS NULL AND media_bound_at = $2`, id, boundAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}
