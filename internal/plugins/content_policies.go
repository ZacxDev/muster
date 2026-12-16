package plugins

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// AUTO-APPROVAL POLICIES FOR CONTENT SETS (migration 0245, docs/plugins.md
// "Auto-approval policies"): the owner lets ONE authoring officer's content
// sets for ONE plugin and posting officer be approved with no tap, within
// terms the owner set — so that officer can try formats and iterate without
// a card per set.
//
//   - The owner PROPOSES a policy (PutContentPolicy: the API or `muster
//     content-set policy put`). A proposed policy approves NOTHING.
//   - The owner ENABLES it (EnableContentPolicy) from their browser under the
//     step-up rule, naming its policy_sha256 (ContentPolicySHA256): a policy
//     whose terms changed since it was shown is refused. Any later change of
//     terms puts it back to proposed.
//   - A set filed through the AGENT DOOR (internal/api POST
//     /agent/content-sets/{plugin}, an agent's own token) carries its author
//     chain (ContentAuthor): the officer that handed off the task the agent is
//     bound to. CreateContentSet re-reads that chain in its transaction and,
//     when the owner's policy for (plugin, posting officer, that officer) holds
//     for the set (ContentPolicyRefusal), approves the set in the same
//     transaction, recording the policy.
//   - The owner's stop switches still work: DisableContentPolicy stops every
//     NEW approval at once (the policy row is locked by both); a set it already
//     approved is suspended, or its entries vetoed, as any set's.
//
// 🔴 A SET THAT FAILS ANY TERM IS AN ORDINARY PENDING SET, decided by the owner
// on the Asks page as ever. The terms never refuse a filing that carries a
// valid chain and names a policy; they only decline to approve it.
//
// 🔴 ONLY THE CHAIN NAMES THE AUTHOR. ContentAuthor is set by internal/api
// from the calling agent's own row, never from a request body, and the
// owner's personal token (the only other door that creates a set) never
// carries one: a set it files is never approved by a policy.

// Content policy statuses (0245's CHECK).
const (
	ContentPolicyProposed = "proposed"
	ContentPolicyEnabled  = "enabled"
	ContentPolicyDisabled = "disabled"
)

// Bounds of a content policy (0245's CHECKs).
const (
	// MinPolicyVetoHours is the shortest veto window a policy may let a set
	// carry: the owner can always veto an auto-approved entry before it posts.
	MinPolicyVetoHours     = 2
	MaxPolicyEntriesPerSet = 100
	MaxPolicySetsPerDay    = 20
	MaxPolicySetsPerWeek   = 100
	MaxPolicyVenues        = 20
)

var (
	// ErrNoContentPolicy: a set filed through the agent door names no policy
	// of its owner for (plugin, posting officer, authoring officer).
	ErrNoContentPolicy = errors.New("plugins: no content policy names this plugin, posting officer and authoring officer")
	// ErrNotAttributable: the agent door's chain does not hold (no hand-off
	// of the agent's task by that officer).
	ErrNotAttributable = errors.New("plugins: the set cannot be attributed to an officer's hand-off")
	// ErrContentPolicyChanged: an enable named a policy_sha256 that is not
	// the policy's now.
	ErrContentPolicyChanged = errors.New("plugins: the content policy is not the one the decision names")
)

var officerIDRE = regexp.MustCompile(`^[a-z0-9-]+:[a-z0-9-]+$`)

// policyHostRE is a trusted host's name: mirror.ValidHost's shape (0245's
// CHECK repeats it).
var policyHostRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// MaxPolicyStartsPerWeek bounds a policy's auto-starts in any 7 days.
const MaxPolicyStartsPerWeek = 50

// ContentAuthor is the hand-off chain a set filed through the agent door
// carries: the officer that handed off task TaskID, and EITHER pod agent
// AgentID, bound to that task, whose own token filed the set, OR host
// dispatch DispatchID on host Host, launched by muster for that task, whose
// launch token filed it. Set by internal/api only.
type ContentAuthor struct {
	Officer    string
	AgentID    int64
	DispatchID int64
	Host       string
	TaskID     int64
}

// NewContentPolicy is what PutContentPolicy stores.
type NewContentPolicy struct {
	Plugin, PostingOfficer, AuthorOfficer           string
	MaxEntriesPerSet, MaxSetsPerDay, MaxSetsPerWeek int
	Venues                                          []string
	MinVetoHours                                    int
	ExpiresAt                                       time.Time
	// TrustedHost, when set, is the ONE host whose hand-off sessions muster
	// launched qualify (the owner accepts the same-host limit).
	TrustedHost string
	// AutoStart: the authoring officer's hand-offs to host/<TrustedHost>/
	// claude in AutoStartRepo start with no tap, at most MaxStartsPerWeek in
	// any 7 days.
	AutoStart        bool
	AutoStartRepo    string
	MaxStartsPerWeek int
}

// ContentPolicy is one row of plugin_content_policies.
type ContentPolicy struct {
	ID               int64      `json:"id"`
	OwnerID          int64      `json:"-"`
	PluginID         int64      `json:"plugin_id"`
	PostingOfficer   string     `json:"posting_officer"`
	AuthorOfficer    string     `json:"author_officer"`
	Status           string     `json:"status"`
	MaxEntriesPerSet int        `json:"max_entries_per_set"`
	MaxSetsPerDay    int        `json:"max_sets_per_day"`
	MaxSetsPerWeek   int        `json:"max_sets_per_week"`
	Venues           []string   `json:"venues"`
	MinVetoHours     int        `json:"min_veto_hours"`
	ExpiresAt        time.Time  `json:"expires_at"`
	PolicySHA256     string     `json:"policy_sha256"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
	EnabledAt        *time.Time `json:"enabled_at,omitempty"`
	EnabledVia       *string    `json:"enabled_via,omitempty"`
	DisabledAt       *time.Time `json:"disabled_at,omitempty"`
	TrustedHost      *string    `json:"trusted_host,omitempty"`
	AutoStart        bool       `json:"auto_start"`
	AutoStartRepo    *string    `json:"auto_start_repo,omitempty"`
	MaxStartsPerWeek int        `json:"max_starts_per_week"`
}

// trustedHost is p's trusted host, "" when none.
func (p ContentPolicy) trustedHost() string {
	if p.TrustedHost == nil {
		return ""
	}
	return *p.TrustedHost
}

// autoStartRepo is p's auto-start repository, "" when none.
func (p ContentPolicy) autoStartRepo() string {
	if p.AutoStartRepo == nil {
		return ""
	}
	return *p.AutoStartRepo
}

// ContentPolicyObject is the audit_log `object` naming a content policy.
func ContentPolicyObject(id int64) string {
	return "plugin_content_policy:" + strconv.FormatInt(id, 10)
}

// ContentPolicyVia is the decided_via of a set a policy approved.
func ContentPolicyVia(id int64) string { return "content policy " + strconv.FormatInt(id, 10) }

// ContentPolicySHA256 is THE binding of policy p as the owner is shown it:
// the lowercase hex SHA-256 of these lines, joined by "\n" —
//
//	muster content policy v1
//	plugin <plugin id>
//	posting_officer <officer>
//	author_officer <officer>
//	max_entries_per_set <n>
//	max_sets_per_day <n>
//	max_sets_per_week <n>
//	venues <venues, sorted, joined by ",">
//	min_veto_hours <n>
//	expires <expires_at, RFC 3339 UTC to the second>
//	trusted_host <host, or "-">
//	auto_start <repo> <max starts per week>   (or "auto_start off")
//
// Officers and venues hold no newline or comma (validated). The status is not
// part of it: the owner enables exactly these terms.
func ContentPolicySHA256(p ContentPolicy) string {
	vs := slices.Clone(p.Venues)
	sort.Strings(vs)
	lines := []string{"muster content policy v1", "plugin " + strconv.FormatInt(p.PluginID, 10),
		"posting_officer " + p.PostingOfficer, "author_officer " + p.AuthorOfficer,
		"max_entries_per_set " + strconv.Itoa(p.MaxEntriesPerSet), "max_sets_per_day " + strconv.Itoa(p.MaxSetsPerDay),
		"max_sets_per_week " + strconv.Itoa(p.MaxSetsPerWeek), "venues " + strings.Join(vs, ","),
		"min_veto_hours " + strconv.Itoa(p.MinVetoHours),
		"expires " + p.ExpiresAt.UTC().Truncate(time.Second).Format(time.RFC3339)}
	host := p.trustedHost()
	if host == "" {
		host = "-"
	}
	lines = append(lines, "trusted_host "+host)
	if p.AutoStart {
		lines = append(lines, "auto_start "+strings.ToLower(p.autoStartRepo())+" "+strconv.Itoa(p.MaxStartsPerWeek))
	} else {
		lines = append(lines, "auto_start off")
	}
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(sum[:])
}

// ContentPolicyRefusal is why set cs, filed with author chain officer
// author, may NOT be approved by policy p at now — "" when every term holds.
// approvedDay and approvedWeek are how many sets p approved in the last 24
// hours and 7 days. THE TERMS, in the order they are checked:
//
//  1. the policy is enabled and not expired;
//  2. the set's plugin, posting officer and author are the policy's, and a
//     set filed from a host session comes from the policy's trusted host;
//  3. the set is pending and carries posts only (no DM templates);
//  4. it has 1 to max_entries_per_set entries;
//  5. every entry's venue is one of the policy's, and names its media's
//     hashes (no "media later": the owner's binding covers the bytes);
//  6. its veto window is at least the policy's min_veto_hours, and it
//     expires no later than the policy;
//  7. the policy's per-day and per-week caps of approved sets are not reached.
func ContentPolicyRefusal(p ContentPolicy, cs ContentSet, author string, approvedDay, approvedWeek int, now time.Time) string {
	return ContentPolicyRefusalFrom(p, cs, author, "", approvedDay, approvedWeek, now)
}

// ContentPolicyRefusalFrom is ContentPolicyRefusal for a set filed from host
// dispatch session on host (a pod agent's: host ""): a host's session
// qualifies only on the ONE host the policy trusts (term 2b).
func ContentPolicyRefusalFrom(p ContentPolicy, cs ContentSet, author, host string, approvedDay, approvedWeek int, now time.Time) string {
	pid := strconv.FormatInt(p.ID, 10)
	switch {
	case p.Status != ContentPolicyEnabled:
		return "content policy " + pid + " is " + p.Status + ", not enabled"
	case !now.Before(p.ExpiresAt):
		return "content policy " + pid + " expired " + p.ExpiresAt.UTC().Format(time.RFC3339)
	case cs.PluginID != p.PluginID:
		return "the set's plugin is not content policy " + pid + "'s"
	case cs.Officer != p.PostingOfficer:
		return "the set's officer " + cs.Officer + " is not content policy " + pid + "'s posting officer " + p.PostingOfficer
	case author == "" || author != p.AuthorOfficer:
		return "the set was not filed through a hand-off of content policy " + pid + "'s authoring officer " + p.AuthorOfficer
	case host != "" && host != p.trustedHost():
		return "the set was filed from a session on host " + host + ", which content policy " + pid + " does not trust"
	case cs.Status != ContentSetPending:
		return "the set is " + cs.Status + ", not pending"
	case len(cs.Templates) > 0:
		return "the set carries DM templates: a content policy approves posts only"
	case len(cs.Entries) == 0 || len(cs.Entries) > p.MaxEntriesPerSet:
		return fmt.Sprintf("the set has %d entries; content policy %s approves 1-%d", len(cs.Entries), pid, p.MaxEntriesPerSet)
	}
	for _, e := range cs.Entries {
		if !slices.Contains(p.Venues, e.Venue) {
			return "entry " + e.Key + "'s venue " + e.Venue + " is not one of content policy " + pid + "'s (" + strings.Join(p.Venues, ", ") + ")"
		}
		if e.MediaSHA256 == nil {
			return "entry " + e.Key + " has media later: a content policy approves only entries that name their media's hashes"
		}
	}
	switch {
	case cs.VetoHours < p.MinVetoHours:
		return fmt.Sprintf("the set's veto window is %d hours; content policy %s needs at least %d", cs.VetoHours, pid, p.MinVetoHours)
	case cs.ExpiresAt.After(p.ExpiresAt):
		return "the set expires after content policy " + pid + " (" + p.ExpiresAt.UTC().Format(time.RFC3339) + ")"
	case approvedDay >= p.MaxSetsPerDay:
		return fmt.Sprintf("content policy %s already approved %d sets in the last 24 hours (its cap)", pid, approvedDay)
	case approvedWeek >= p.MaxSetsPerWeek:
		return fmt.Sprintf("content policy %s already approved %d sets in the last 7 days (its cap)", pid, approvedWeek)
	}
	return ""
}

// validate checks a new policy's terms (the plugin and officers are checked
// against the owner's rows by PutContentPolicy).
func (in NewContentPolicy) validate(now time.Time) error {
	switch {
	case ValidName(in.Plugin) != nil:
		return invalid("plugin is the name of one of your plugins")
	case !officerIDRE.MatchString(in.PostingOfficer) || !officerIDRE.MatchString(in.AuthorOfficer):
		return invalid("posting_officer and author_officer are officer ids (type:name)")
	case in.PostingOfficer == in.AuthorOfficer:
		return invalid("the authoring officer is not the posting officer: an officer never approves its own posts")
	case in.MaxEntriesPerSet < 1 || in.MaxEntriesPerSet > MaxPolicyEntriesPerSet:
		return invalid("max_entries_per_set is 1-%d", MaxPolicyEntriesPerSet)
	case in.MaxSetsPerDay < 1 || in.MaxSetsPerDay > MaxPolicySetsPerDay:
		return invalid("max_sets_per_day is 1-%d", MaxPolicySetsPerDay)
	case in.MaxSetsPerWeek < in.MaxSetsPerDay || in.MaxSetsPerWeek > MaxPolicySetsPerWeek:
		return invalid("max_sets_per_week is max_sets_per_day-%d", MaxPolicySetsPerWeek)
	case len(in.Venues) == 0 || len(in.Venues) > MaxPolicyVenues:
		return invalid("venues names 1-%d venues", MaxPolicyVenues)
	case in.MinVetoHours < MinPolicyVetoHours || in.MinVetoHours > MaxVetoHours:
		return invalid("min_veto_hours is %d-%d: the owner can always veto an entry before it posts", MinPolicyVetoHours, MaxVetoHours)
	case !in.ExpiresAt.After(now) || in.ExpiresAt.After(now.Add(MaxContentSetDays*24*time.Hour)):
		return invalid("expires_at is after now and at most %d days from now", MaxContentSetDays)
	case in.TrustedHost != "" && !policyHostRE.MatchString(in.TrustedHost):
		return invalid("trusted_host is a host name (lower-case letters, digits and '-')")
	case in.AutoStart && in.TrustedHost == "":
		return invalid("auto_start needs trusted_host: it starts hand-offs to that host only")
	case in.AutoStart && (len(in.AutoStartRepo) < 3 || len(in.AutoStartRepo) > 200 || !strings.Contains(in.AutoStartRepo, "/") || strings.ContainsAny(in.AutoStartRepo, " \t\n")):
		return invalid("auto_start_repo is the repository (owner/name) the auto-started hand-offs work in")
	case in.AutoStart && (in.MaxStartsPerWeek < 1 || in.MaxStartsPerWeek > MaxPolicyStartsPerWeek):
		return invalid("max_starts_per_week is 1-%d", MaxPolicyStartsPerWeek)
	case !in.AutoStart && (in.AutoStartRepo != "" || in.MaxStartsPerWeek != 0):
		return invalid("auto_start_repo and max_starts_per_week go with auto_start")
	}
	seen := map[string]bool{}
	for _, v := range in.Venues {
		if !ValidVenue(v) {
			return invalid("venue %q is 1-64 lower-case letters, digits, '.', '_' and '-'", v)
		}
		if seen[v] {
			return invalid("venue %s is named twice", v)
		}
		seen[v] = true
	}
	return nil
}

const contentPolicyCols = `id, owner_id, plugin_id, posting_officer, author_officer, status, max_entries_per_set, max_sets_per_day,
	max_sets_per_week, venues, min_veto_hours, expires_at, policy_sha256, created_at, updated_at, enabled_at, enabled_via, disabled_at,
	trusted_host, auto_start, auto_start_repo, max_starts_per_week`

func scanContentPolicy(row pgx.Row) (ContentPolicy, error) {
	var p ContentPolicy
	err := row.Scan(&p.ID, &p.OwnerID, &p.PluginID, &p.PostingOfficer, &p.AuthorOfficer, &p.Status, &p.MaxEntriesPerSet, &p.MaxSetsPerDay,
		&p.MaxSetsPerWeek, &p.Venues, &p.MinVetoHours, &p.ExpiresAt, &p.PolicySHA256, &p.CreatedAt, &p.UpdatedAt, &p.EnabledAt, &p.EnabledVia,
		&p.DisabledAt, &p.TrustedHost, &p.AutoStart, &p.AutoStartRepo, &p.MaxStartsPerWeek)
	return p, err
}

// PutContentPolicy stores the principal's policy for (in.Plugin,
// in.PostingOfficer, in.AuthorOfficer) as PROPOSED: a new one, or new terms
// for the existing one — which stops it approving anything until the owner
// enables it again. A proposed policy approves nothing.
func (s *PGStore) PutContentPolicy(ctx context.Context, in NewContentPolicy) (ContentPolicy, error) {
	now := time.Now().UTC().Truncate(time.Second)
	in.ExpiresAt = in.ExpiresAt.UTC().Truncate(time.Second)
	if err := in.validate(now); err != nil {
		return ContentPolicy{}, err
	}
	venues := slices.Clone(in.Venues)
	sort.Strings(venues)
	var out ContentPolicy
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		p, err := scanPlugin(tx.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE name = $1 AND revoked_at IS NULL AND `+ownedByPrincipal+` FOR SHARE`, in.Plugin))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if p.DeliverTo == nil || *p.DeliverTo != DeliverToOfficerPrefix+in.PostingOfficer {
			return invalid("plugin %s is not bound to officer %s (deliver_to)", p.Name, in.PostingOfficer)
		}
		owner, ok := p.PersonalOwner()
		if !ok {
			return invalid("a server app takes no content policy")
		}
		for _, o := range []string{in.PostingOfficer, in.AuthorOfficer} {
			if err := s.officerDefined(ctx, owner, o); err != nil {
				return err
			}
		}
		var trusted, repo *string
		if in.TrustedHost != "" {
			trusted = &in.TrustedHost
		}
		if in.AutoStartRepo != "" {
			r := strings.ToLower(in.AutoStartRepo)
			repo = &r
		}
		probe := ContentPolicy{PluginID: p.ID, PostingOfficer: in.PostingOfficer, AuthorOfficer: in.AuthorOfficer, MaxEntriesPerSet: in.MaxEntriesPerSet,
			MaxSetsPerDay: in.MaxSetsPerDay, MaxSetsPerWeek: in.MaxSetsPerWeek, Venues: venues, MinVetoHours: in.MinVetoHours, ExpiresAt: in.ExpiresAt,
			TrustedHost: trusted, AutoStart: in.AutoStart, AutoStartRepo: repo, MaxStartsPerWeek: in.MaxStartsPerWeek}
		binding := ContentPolicySHA256(probe)
		cur, err := scanContentPolicy(tx.QueryRow(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
			WHERE owner_id = $1 AND plugin_id = $2 AND posting_officer = $3 AND author_officer = $4 FOR UPDATE`,
			owner, p.ID, in.PostingOfficer, in.AuthorOfficer))
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			out, err = scanContentPolicy(tx.QueryRow(ctx, `INSERT INTO plugin_content_policies (owner_id, plugin_id, posting_officer, author_officer,
					max_entries_per_set, max_sets_per_day, max_sets_per_week, venues, min_veto_hours, expires_at, policy_sha256,
					trusted_host, auto_start, auto_start_repo, max_starts_per_week)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15) RETURNING `+contentPolicyCols,
				owner, p.ID, in.PostingOfficer, in.AuthorOfficer, in.MaxEntriesPerSet, in.MaxSetsPerDay, in.MaxSetsPerWeek, venues,
				in.MinVetoHours, in.ExpiresAt, binding, trusted, in.AutoStart, repo, in.MaxStartsPerWeek))
		case err != nil:
			return err
		default:
			// 🔴 NEW TERMS ARE NOT ENABLED TERMS: back to proposed, so a
			// change never rides on the owner's earlier confirmation.
			out, err = scanContentPolicy(tx.QueryRow(ctx, `UPDATE plugin_content_policies
				SET max_entries_per_set = $2, max_sets_per_day = $3, max_sets_per_week = $4, venues = $5, min_veto_hours = $6,
				    expires_at = $7, policy_sha256 = $8, status = 'proposed', enabled_at = NULL, enabled_via = NULL, updated_at = now(),
				    trusted_host = $9, auto_start = $10, auto_start_repo = $11, max_starts_per_week = $12
				WHERE id = $1 RETURNING `+contentPolicyCols,
				cur.ID, in.MaxEntriesPerSet, in.MaxSetsPerDay, in.MaxSetsPerWeek, venues, in.MinVetoHours, in.ExpiresAt, binding,
				trusted, in.AutoStart, repo, in.MaxStartsPerWeek))
		}
		if err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.content_policy.proposed", ContentPolicyObject(out.ID), map[string]any{
			"plugin_id": p.ID, "posting_officer": in.PostingOfficer, "author_officer": in.AuthorOfficer, "policy_sha256": binding,
			"max_entries_per_set": in.MaxEntriesPerSet, "max_sets_per_day": in.MaxSetsPerDay, "max_sets_per_week": in.MaxSetsPerWeek,
			"venues": venues, "min_veto_hours": in.MinVetoHours, "expires_at": in.ExpiresAt.Format(time.RFC3339),
			"trusted_host": in.TrustedHost, "auto_start": in.AutoStart, "auto_start_repo": in.AutoStartRepo, "max_starts_per_week": in.MaxStartsPerWeek})
	})
	return out, err
}

// ContentPolicies is the principal's own content policies, newest first.
func (s *PGStore) ContentPolicies(ctx context.Context) ([]ContentPolicy, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
		WHERE owner_id = `+principalOwner+` ORDER BY id DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (ContentPolicy, error) { return scanContentPolicy(r) })
}

// ContentPolicy is one of the principal's own content policies (another
// owner's reads as ErrNotFound).
func (s *PGStore) ContentPolicy(ctx context.Context, id int64) (ContentPolicy, error) {
	p, err := scanContentPolicy(s.pool.QueryRow(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
		WHERE id = $1 AND owner_id = `+principalOwner, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return ContentPolicy{}, ErrNotFound
	}
	return p, err
}

// EnableContentPolicy is the OWNER'S confirmation of policy id (internal/api
// calls it only from the browser under the step-up rule), naming the
// policy_sha256 they were shown: a policy whose terms changed since is
// ErrContentPolicyChanged; an expired one is refused.
func (s *PGStore) EnableContentPolicy(ctx context.Context, id int64, binding, via string) (ContentPolicy, error) {
	if !sha256RE.MatchString(binding) {
		return ContentPolicy{}, invalid("policy_sha256 is the policy's SHA-256 as it was shown, 64 lower-case hex digits")
	}
	var out ContentPolicy
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentPolicy(tx.QueryRow(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
			WHERE id = $1 AND owner_id = `+principalOwner+` FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = cur
		switch {
		case ContentPolicySHA256(cur) != binding || cur.PolicySHA256 != binding:
			return ErrContentPolicyChanged
		case cur.Status == ContentPolicyEnabled:
			return nil // enabled already: the same answer
		case !time.Now().Before(cur.ExpiresAt):
			return invalid("content policy %d expired %s: put it again with a later expiry", id, cur.ExpiresAt.UTC().Format(time.RFC3339))
		}
		if out, err = scanContentPolicy(tx.QueryRow(ctx, `UPDATE plugin_content_policies
			SET status = 'enabled', enabled_at = now(), enabled_via = nullif($2, ''), disabled_at = NULL, updated_at = now()
			WHERE id = $1 RETURNING `+contentPolicyCols, id, via)); err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.content_policy.enabled", ContentPolicyObject(id), map[string]any{"policy_sha256": binding, "via": via})
	})
	return out, err
}

// DisableContentPolicy is the owner's stop switch: policy id approves no new
// set from the moment it commits (CreateContentSet reads the policy row
// under the same lock). Sets it already approved are left as they are: the
// owner suspends them, or vetoes their entries, as any set's.
func (s *PGStore) DisableContentPolicy(ctx context.Context, id int64) (ContentPolicy, error) {
	var out ContentPolicy
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanContentPolicy(tx.QueryRow(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
			WHERE id = $1 AND owner_id = `+principalOwner+` FOR UPDATE`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = cur
		if cur.Status == ContentPolicyDisabled {
			return nil
		}
		if out, err = scanContentPolicy(tx.QueryRow(ctx, `UPDATE plugin_content_policies
			SET status = 'disabled', disabled_at = now(), updated_at = now() WHERE id = $1 RETURNING `+contentPolicyCols, id)); err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.content_policy.disabled", ContentPolicyObject(id), map[string]any{"was": cur.Status})
	})
	return out, err
}

// HandoffOfficerOfTask is the officer that handed off task taskID (one of
// the principal's), or ErrNotAttributable. A first read for internal/api's
// door; CreateContentSet reads the whole chain again in its transaction.
func (s *PGStore) HandoffOfficerOfTask(ctx context.Context, taskID int64) (string, error) {
	var officer string
	err := s.pool.QueryRow(ctx, `SELECT officer FROM officer_task_handoffs WHERE task_id = $1 AND owner_id = `+principalOwner, taskID).Scan(&officer)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotAttributable
	}
	return officer, err
}

// contentAuthorChainTx is THE CHAIN CHECK, in the filing's transaction: agent
// a.AgentID is owner's and bound to task a.TaskID, which is a live task of
// owner's that officer a.Officer handed off (officer_task_handoffs, written
// only by officer_task_handoff for a task that officer filed). Anything else
// is ErrNotAttributable.
func contentAuthorChainTx(ctx context.Context, tx pgx.Tx, owner int64, a ContentAuthor) error {
	var ok bool
	var err error
	switch {
	case a.AgentID > 0 && a.DispatchID == 0:
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM officer_task_handoffs h
				JOIN notes n ON n.id = h.task_id AND n.owner_id = h.owner_id AND n.deleted_at IS NULL
				JOIN agents ag ON ag.note_id = h.task_id AND ag.owner_id = h.owner_id
			WHERE h.owner_id = $1 AND h.task_id = $2 AND h.officer = $3 AND ag.id = $4)`,
			owner, a.TaskID, a.Officer, a.AgentID).Scan(&ok)
	case a.DispatchID > 0 && a.AgentID == 0 && a.Host != "":
		// 🔴 A HOST SESSION: the dispatch muster launched on that host for the
		// task, still live, the task still open, handed off by the officer.
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM officer_task_handoffs h
				JOIN notes n ON n.id = h.task_id AND n.owner_id = h.owner_id AND n.deleted_at IS NULL AND n.status <> 'complete'
				JOIN host_dispatches d ON d.task_id = h.task_id AND d.owner_id = h.owner_id
			WHERE h.owner_id = $1 AND h.task_id = $2 AND h.officer = $3 AND d.id = $4 AND d.host = $5
			  AND d.status IN ('pending', 'running') AND d.content_token_hash IS NOT NULL)`,
			owner, a.TaskID, a.Officer, a.DispatchID, a.Host).Scan(&ok)
	}
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotAttributable
	}
	return nil
}

// policyApproveTx, inside CreateContentSet's transaction for a set filed
// with author chain a (already checked), reads the owner's policy for the
// set's plugin, posting officer and a.Officer under a row lock (none:
// ErrNoContentPolicy, and the whole filing rolls back) and, when every term
// of ContentPolicyRefusal holds, approves the set. It answers the set as it
// now is and, when it was not approved, why.
func policyApproveTx(ctx context.Context, tx pgx.Tx, owner int64, cs ContentSet, a ContentAuthor) (ContentSet, string, error) {
	p, err := scanContentPolicy(tx.QueryRow(ctx, `SELECT `+contentPolicyCols+` FROM plugin_content_policies
		WHERE owner_id = $1 AND plugin_id = $2 AND posting_officer = $3 AND author_officer = $4 FOR UPDATE`,
		owner, cs.PluginID, cs.Officer, a.Officer))
	if errors.Is(err, pgx.ErrNoRows) {
		return cs, "", ErrNoContentPolicy
	}
	if err != nil {
		return cs, "", err
	}
	var day, week int
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE decided_at > now() - interval '1 day'),
			count(*) FILTER (WHERE decided_at > now() - interval '7 days'), now()
		FROM plugin_content_sets WHERE policy_id = $1`, p.ID).Scan(&day, &week, &now); err != nil {
		return cs, "", err
	}
	author := ""
	if cs.AuthorOfficer != nil {
		author = *cs.AuthorOfficer
	}
	host := ""
	if a.DispatchID > 0 {
		host = a.Host
	}
	if why := ContentPolicyRefusalFrom(p, cs, author, host, day, week, now); why != "" {
		cs.PolicyRefusal = why
		return cs, why, audit(ctx, tx, "plugin.content_set.policy_declined", ContentObject(cs.ID), map[string]any{
			"policy_id": p.ID, "why": why})
	}
	approved, err := scanContentSet(tx.QueryRow(ctx, `UPDATE plugin_content_sets
		SET status = 'approved', decided_at = now(), decided_via = $2, policy_id = $3
		WHERE id = $1 AND status = 'pending' RETURNING `+contentSetCols, cs.ID, ContentPolicyVia(p.ID), p.ID))
	if err != nil {
		return cs, "", err
	}
	approved.Entries, approved.Templates = cs.Entries, cs.Templates
	return approved, "", audit(ctx, tx, "plugin.content_set.auto_approved", ContentObject(cs.ID), map[string]any{
		"policy_id": p.ID, "policy_sha256": p.PolicySHA256, "set_sha256": cs.SetSHA256, "entries": len(cs.Entries),
		"author_officer": a.Officer, "author_agent_id": a.AgentID, "author_dispatch_id": a.DispatchID, "author_host": a.Host,
		"author_task_id": a.TaskID, "decided_via": ContentPolicyVia(p.ID)})
}
