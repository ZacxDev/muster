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

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/fence"
	"github.com/ZacxDev/muster/internal/itemorigin"
	"github.com/ZacxDev/muster/internal/textscreen"
)

// REPLY DRAFTS (plugin_reply_drafts, migration 0016): the chief drafts a
// reply to a plugin message (the reply_draft tool), its OWNER approves or rejects
// the exact text on /plugins, and the plugin then CLAIMS an approved draft, sends
// it upstream, and reports the result. muster never sends anything itself.
//
// The life of a draft:
//
//	pending ──approve──▶ approved ──claim──▶ (approved, claimed, leased)
//	   │  ╲                  │                    │            ╲
//	reject  superseded    7 days               result         lease lapses
//	   ▼      (newer          ▼                    ▼               ▼
//	rejected   draft)      expired          sent / failed     unconfirmed
//
// and, from pending or approved-unclaimed: superseded, when ANOTHER draft of the
// same message is reported sent (FinishDraft).
//
// 🔴 AT MOST ONCE, AND THAT IS WHY A LAPSED LEASE IS NOT RE-OFFERED. A plugin that
// claimed a draft and then went quiet may have sent it upstream before it died.
// Offering the draft again would risk the sender receiving it twice; so a claim
// whose lease lapses without a result becomes `unconfirmed` and is never offered
// again. The claim query's `claimed_at IS NULL` is the rule; the lapse is
// bookkeeping. What the owner may do instead is approve a NEW draft for the same
// message (the chief files one; its card warns that an earlier reply may already
// have reached the sender) — and if the unconfirmed one is then reported sent
// after all, that new draft is superseded before it can go (FinishDraft).
//
// An outbound draft whose plugin reports `failed` AND asserts nothing was
// sent is not re-offered either: a NEW row, its successor, goes instead
// (draft_retry.go "RETRY CHAINS"); the failed row keeps its claim.

// DraftStatus is a draft's state. The set is closed (the 0015 CHECK).
type DraftStatus string

const (
	DraftPending     DraftStatus = "pending"
	DraftApproved    DraftStatus = "approved"
	DraftRejected    DraftStatus = "rejected"
	DraftSuperseded  DraftStatus = "superseded"
	DraftSent        DraftStatus = "sent"
	DraftFailed      DraftStatus = "failed"
	DraftUnconfirmed DraftStatus = "unconfirmed"
	DraftExpired     DraftStatus = "expired"
	// DraftShadow: filed by (or, at its claim, held for) an officer in
	// shadow mode — what it WOULD have sent. Never checked, approved,
	// claimed or sent (migration 0214).
	DraftShadow DraftStatus = "shadow"
)

const (
	// MaxDraftBytes caps a draft's body, the same as an inbound message's.
	MaxDraftBytes = 16 << 10
	// MaxPendingDraftsPerAgent: drafts one agent may have awaiting its owner.
	MaxPendingDraftsPerAgent = 20
	// DraftTTL: a draft not sent within this of being written expires, whether
	// it was still pending or approved and never claimed.
	DraftTTL = 7 * 24 * time.Hour
	// LeaseDuration: how long a claiming plugin has to report a result, or
	// to renew its lease (RenewDraft) for another LeaseDuration.
	LeaseDuration = 2 * time.Minute
	// MaxLeaseTotal bounds a claim's renewals: a lease never runs past
	// claimed_at + MaxLeaseTotal, so a plugin cannot hold a draft for ever.
	MaxLeaseTotal = 10 * time.Minute
	// MaxClaimWait bounds one long-poll of the claim route.
	MaxClaimWait = 25 * time.Second
	// MaxExternalRefRunes and MaxDetailBytes cap what a result may carry.
	MaxExternalRefRunes = 200
	MaxDetailBytes      = 4096
	// MaxResultRequestBytes bounds what the result route reads at all; the caps
	// above are checked after decoding. 🔴 IT IS THE WORST-CASE ESCAPED SIZE OF A
	// VALID RESULT (MaxRequestBytes' reasoning): detail is capped in BYTES and any
	// byte may arrive as a 6-byte `\u00XX` escape (encoding/json spells `<` so),
	// external_ref in RUNES and a 4-byte rune may arrive as a 12-byte surrogate
	// pair; 1 KiB covers the keys, `ok` and indentation. A smaller cap refused a
	// valid detail of 4,096 `<` (audit round 1).
	MaxResultRequestBytes = 6*MaxDetailBytes + 12*MaxExternalRefRunes + 1024
)

// Draft is one row of plugin_reply_drafts.
type Draft struct {
	ID          int64       `json:"id"`
	OwnerID     int64       `json:"-"`
	MessageID   int64       `json:"messageId"`
	AgentID     *int64      `json:"-"`
	AgentName   string      `json:"agentName"`
	Body        string      `json:"body"`
	Status      DraftStatus `json:"status"`
	CreatedAt   time.Time   `json:"createdAt"`
	ExpiresAt   time.Time   `json:"expiresAt"`
	DecidedAt   *time.Time  `json:"decidedAt,omitempty"`
	ApprovedAt  *time.Time  `json:"approvedAt,omitempty"`
	ClaimedAt   *time.Time  `json:"claimedAt,omitempty"`
	LeaseUntil  *time.Time  `json:"leaseUntil,omitempty"`
	FinishedAt  *time.Time  `json:"finishedAt,omitempty"`
	ExternalRef string      `json:"externalRef,omitempty"`
	Detail      string      `json:"detail,omitempty"`
	// RouteID is the session route this draft was relayed from (0021), when
	// it is one: a routed session's answer that fell back to the owner.
	RouteID *string `json:"-"`
	// CheckState is the plugin's pre-approval check (0112): "" when none is
	// asked for (its plugin lacks CapDraftChecks), else CheckAwaiting,
	// CheckSendable or CheckRefused. CheckedAt is when the verdict came.
	CheckState DraftCheckState `json:"checkState,omitempty"`
	CheckedAt  *time.Time      `json:"checkedAt,omitempty"`
	// Refusal is what the store DECIDED, in the transaction that recorded a
	// refusal of this draft (refuseRouteDraftTx): set only on the Draft that
	// FinishDraft (a fresh "failed") or CheckDraft (a fresh "refused")
	// returns; never stored, never read back. internal/api acts on it — the
	// push's wording, the sweep, the chief's note — and reads nothing again.
	Refusal RefusalOutcome `json:"-"`
	// An OUTBOUND draft's (migration 0121, outbound.go): MessageID is 0, and
	// PluginID names its plugin. Venue, TargetKind/TargetRef, MediaRefs and
	// Officer/OfficerItemID are what the officer filed; Media is what the
	// plugin uploaded for the refs; the Approved* hashes are what the owner
	// approved (set with ApprovedAt, cleared by a withdrawal). All nil/empty
	// on a reply draft.
	PluginID            *int64       `json:"pluginId,omitempty"`
	Venue               *string      `json:"venue,omitempty"`
	TargetKind          *string      `json:"targetKind,omitempty"`
	TargetRef           *string      `json:"targetRef,omitempty"`
	MediaRefs           []string     `json:"mediaRefs,omitempty"`
	Media               []DraftMedia `json:"media,omitempty"`
	Officer             *string      `json:"officer,omitempty"`
	OfficerItemID       *int64       `json:"officerItemId,omitempty"`
	ApprovedBodySHA256  *string      `json:"-"`
	ApprovedMediaSHA256 []string     `json:"-"`
	// DecisionReason is the reason its OWNER gave with a rejection (or a
	// withdrawal), when they gave one (migration 0123, DraftDecision.Reason):
	// shown on the card's history, and an outbound draft's officer is told it
	// (internal/api outboundSettled). nil otherwise.
	DecisionReason *string `json:"-"`
	// An OUTREACH draft's (migration 0132, outreach.go): the recorded
	// engagement that motivates it (required for a dm, a follow and a like),
	// the person it reaches (an officer contact's id, as the filing's guard
	// resolved it; nil for a post, or a reply to no recorded person), and
	// the officer's one-line reason (shown on the outreach batch).
	BecauseRef     *string `json:"becauseRef,omitempty"`
	ContactID      *int64  `json:"contactId,omitempty"`
	OutreachReason *string `json:"outreachReason,omitempty"`
	// RequestedByUser is who CAUSED the draft (migration 0130, team sharing
	// phase 3): the acting principal's id when it was filed — a person's
	// routed session or chief, or for a TEAM officer's draft the team itself
	// — stamped by the database, never by hand. nil for a draft the system
	// scope filed and every draft filed before 0130. internal/api's
	// draftDeciderRefusal refuses a person approving a team draft they
	// caused; 0130's draft_approver trigger refuses it again.
	RequestedByUser *int64 `json:"-"`
	// A RETRY CHAIN's (migration 0175, see "RETRY CHAINS" below): RetryOf is
	// a successor's chain root (nil on a root and on every other draft),
	// Attempt its number in the chain (1 on a root), NotBefore when a
	// successor may first be claimed, RetryLastDetail the detail of the
	// attempt it follows. NothingSent is a FAILED draft's result's assertion
	// (DraftResult); its transient flag is not stored (it decides the retry,
	// in the result's transaction, and its audit row records it).
	RetryOf         *int64     `json:"retryOf,omitempty"`
	Attempt         int        `json:"attempt,omitempty"`
	NotBefore       *time.Time `json:"notBefore,omitempty"`
	RetryLastDetail string     `json:"retryLastDetail,omitempty"`
	// AutoFrom is the attempt the chain's current AUTOMATIC retry budget
	// began at: 1, or the attempt an owner's manual retry filed
	// (MaxAutoAttempts).
	AutoFrom    int  `json:"autoFrom,omitempty"`
	NothingSent bool `json:"nothingSent,omitempty"`
	// ReplyContext is what an outbound REPLY answers, as its officer filed it
	// (migration 0182, reply_context.go): an outside party's words, UNTRUSTED.
	// nil for every other draft, and for a reply filed without one.
	ReplyContext *ReplyContext `json:"replyContext,omitempty"`
	// Project is the project an OUTBOUND draft belongs to, as its officer
	// named it (migration 0198, NewOutbound.Project): handed to the plugin
	// with the draft (OutboundFields). nil for none, and on every reply draft;
	// a retry successor carries its root's.
	Project *string `json:"project,omitempty"`
	// Origin is where an officer's instance filed it from (migration 0185:
	// the instance, its session, the moment); zero for a draft no officer
	// instance filed, and for every draft filed before 0185. Read-only: the
	// outbound filing writes it from its context alone (internal/itemorigin);
	// a retry successor carries its root's.
	Origin itemorigin.Origin `json:"-"`
	// Retry is what the store DECIDED about a retry in the transaction that
	// recorded this draft's failed result (FinishDraft), like Refusal: never
	// stored, never read back. internal/api acts on it.
	Retry RetryDecision `json:"-"`
	// ContentEntryID is the content entry an outbound post was filed for
	// (migration 0199, content_sets.go); nil for every other draft.
	ContentEntryID *int64 `json:"contentEntryId,omitempty"`
	// ContentTemplateID and ContentTemplateVars are the content template an
	// outbound DM was filed from and the slot values it was rendered with
	// (migration 0214, content_templates.go: a JSON object); nil for every
	// other draft.
	ContentTemplateID   *int64 `json:"contentTemplateId,omitempty"`
	ContentTemplateVars []byte `json:"-"`
	// ContentApproved and ContentRefusal are what CheckDraft DECIDED for a
	// draft filed for a content entry, in the transaction that recorded its
	// sendable verdict: approved with no click (the owner's standing
	// approval of the set), or why not. Never stored; internal/api acts on
	// them.
	ContentApproved bool   `json:"-"`
	ContentRefusal  string `json:"-"`
	// ContentEntryRef is the content entry (its own, or its retry chain
	// root's) as a plugin's check and claim listings read it; nil elsewhere.
	ContentEntryRef *ContentEntryRef `json:"-"`
}

// RetryDecision is what FinishDraft decided about retrying a failed outbound
// draft (Draft.Retry).
type RetryDecision struct {
	// Next is the successor it filed (approved, claimable from its
	// NotBefore), nil for none.
	Next *Draft
	// Exhausted: the result asked for a retry, but the chain already made
	// MaxAutoAttempts automatic attempts in its current budget, so it stops
	// retrying on its own here (a manual retry may still start a new budget).
	Exhausted bool
	// EndedAtExpiry: the result asked for a retry (nothing_sent + transient)
	// but the next attempt's backoff would run past the chain's expiry, so
	// the chain ended unsent here.
	EndedAtExpiry bool
	// Err is why a successor that should have been filed was not (a
	// database refusal, rolled back to its savepoint): the failure itself is
	// still recorded, and the chain ends as an ordinary failure. "" for none.
	Err string
}

// ChainRoot is the id of the retry chain d belongs to: its RetryOf, or its
// own id for a root (every draft is the root of its own chain of one).
func (d Draft) ChainRoot() int64 {
	if d.RetryOf != nil {
		return *d.RetryOf
	}
	return d.ID
}

// Retrying reports whether d is a live attempt of a retry chain: a
// successor that is approved (waiting for its NotBefore, or collected).
func (d Draft) Retrying() bool { return d.RetryOf != nil && d.Status == DraftApproved }

// RefusalOutcome is where a refused draft goes (Draft.Refusal).
type RefusalOutcome string

const (
	// RefusalNone: not a fresh refusal.
	RefusalNone RefusalOutcome = ""
	// RefusalAnsweredElsewhere: another reply to the message was sent or is in
	// flight (OtherReplyOut): recorded on the draft only, nothing goes back.
	RefusalAnsweredElsewhere RefusalOutcome = "answered_elsewhere"
	// RefusalRedraft: its route ended send_failed owing a hand-back to its
	// SESSION (Route.Redraft).
	RefusalRedraft RefusalOutcome = "redraft"
	// RefusalRouteToChief: its route ended send_failed owing a hand-back to
	// the CHIEF (past MaxRouteRedrafts, or no session to go back to).
	RefusalRouteToChief RefusalOutcome = "route_to_chief"
	// RefusalNoRoute: no route took it (the chief filed it, or its route had
	// moved on): the chief is to be told directly.
	RefusalNoRoute RefusalOutcome = "no_route"
	// RefusalOutbound: an officer's outbound draft (outbound.go): its officer
	// is told, by a draft.refused item (internal/api).
	RefusalOutbound RefusalOutcome = "outbound"
)

// DraftCheckState is a draft's pre-approval check by its plugin (0112's
// check_state); "" is none asked for.
type DraftCheckState string

const (
	// CheckAwaiting: filed for a plugin with CapDraftChecks and not yet
	// checked. The owner cannot approve it (ErrDraftUnchecked), and is not
	// asked to until it is sendable.
	CheckAwaiting DraftCheckState = "awaiting"
	// CheckSendable: the plugin said it can send it; the owner decides.
	CheckSendable DraftCheckState = "sendable"
	// CheckRefused: the plugin said it cannot send it. The draft is rejected
	// and its Detail is the plugin's reason.
	CheckRefused DraftCheckState = "refused"
	// CheckLapsed: the plugin gave no verdict within DraftCheckWait
	// (LapseDraftCheck). The draft is an ordinary pending one the owner may
	// approve; the card and the push say the plugin did not check it.
	CheckLapsed DraftCheckState = "lapsed"
)

// Scan reads check_state, NULL as "".
func (c *DraftCheckState) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*c = ""
	case string:
		*c = DraftCheckState(v)
	case []byte:
		*c = DraftCheckState(v)
	default:
		return fmt.Errorf("plugins: check_state is %T", src)
	}
	return nil
}

// AwaitingCheck reports whether d is pending its plugin's verdict: THE ONE
// PREDICATE for "the owner cannot approve this yet" — the decision's refusal
// (DecideDraftFrom), the Asks card, the attention queue and the owner's push
// all branch on it.
func (d Draft) AwaitingCheck() bool { return d.Status == DraftPending && d.CheckState == CheckAwaiting }

// RefusedByCheck reports whether d's plugin refused it before approval.
func (d Draft) RefusedByCheck() bool { return d.CheckState == CheckRefused }

// Claim is what the claim route hands a plugin: an approved draft to send.
type Claim struct {
	DraftID           int64     `json:"draft_id"`
	MessageExternalID string    `json:"message_external_id"`
	Body              string    `json:"body"`
	ApprovedAt        time.Time `json:"approved_at"`
	// Kind is "reply" (a reply draft) or "outbound" (outbound.go). Only an
	// outbound claim carries the fields below (Claim.MarshalJSON).
	Kind string `json:"kind"`
	// ReplyTo is, for a reply, the upstream id of the message it answers, when the plugin
	// said what its delivery carries (ReplyToRef); "" otherwise.
	ReplyTo string `json:"reply_to,omitempty"`
	// AgentCode is, for a reply, the mark of the session or agent that wrote it
	// (SessionCode, AgentMarks): the plugin sends it, and cannot know it.
	AgentCode  string `json:"agent_code,omitempty"`
	BodySHA256 string `json:"body_sha256,omitempty"`
	OutboundFields
	Media []ClaimMedia `json:"media"`
}

// OutboundFields is what BOTH of a plugin's listings of an outbound draft —
// the check (AwaitingCheck) and the claim (Claim) — say about what it does,
// beside its media: THE one source for both, built by outboundFieldsOf and
// written by put. A plugin checks a draft on the same fields it later acts
// on, so a field here cannot reach one listing and not the other: an outreach
// draft's because_ref once reached only the claim, and a plugin that refuses
// an outreach citing nothing refused every follow, like and dm at its check.
type OutboundFields struct {
	Venue  string         `json:"venue,omitempty"`
	Target OutboundTarget `json:"target"`
	// BecauseRef is an outreach draft's motivating engagement (outreach.go):
	// the plugin may check it is still there before it acts. "" (and no key
	// on the wire) for a draft that cites none.
	BecauseRef string `json:"because_ref,omitempty"`
	// Project is the project the draft belongs to, as its officer named it
	// (Draft.Project). "" (and no key on the wire) for a draft filed without
	// one, so a plugin that predates it sees exactly what it always did.
	Project string `json:"project,omitempty"`
	// ContentEntry is the content entry a post was filed for
	// (content_sets.go): its id and key, so the plugin reads the entry's
	// bound media (GET /plugin/v1/content-entries/{id}/media/{n}) and uploads
	// exactly those. nil (no key on the wire) for every other draft.
	ContentEntry *ContentEntryRef `json:"content_entry,omitempty"`
	// Origin is where the draft's TEXT came from (DraftOrigin): an approved
	// template, a content entry, or the officer's exact text. Always set on
	// an outbound listing.
	Origin DraftOrigin `json:"origin"`
	// Approval is how it is, or will be, approved: ApprovalPending in the
	// check listing (nothing is approved before its check: the owner's
	// approval is refused and a set's runs only at a sendable verdict), and
	// in a claim ApprovalAuto (a content set approved it with no click) or
	// ApprovalOwner (the owner approved its exact text).
	Approval string `json:"approval"`
}

// The origins of an outbound draft's text (DraftOrigin.Kind).
const (
	OriginTemplate     = "template"
	OriginContentEntry = "content_entry"
	OriginExact        = "exact"
)

// The approvals a listing names (OutboundFields.Approval).
const (
	ApprovalPending = "pending"
	ApprovalAuto    = "auto"
	ApprovalOwner   = "owner"
)

// DraftOrigin is where an outbound draft's text came from, as both listings
// name it: {kind: "template", set_id, template_key, step} for a DM filed from
// a content template, {kind: "content_entry", set_id, entry_key} for a post
// filed for a content entry, {kind: "exact"} for text the officer wrote. A
// retry successor names its chain root's. It says nothing about whether the
// draft was approved with no click: that is Approval (a template draft whose
// set's rules did not hold is approved by the owner, on its exact text).
type DraftOrigin struct {
	Kind        string `json:"kind"`
	SetID       int64  `json:"set_id,omitempty"`
	TemplateKey string `json:"template_key,omitempty"`
	Step        int    `json:"step,omitempty"`
	EntryKey    string `json:"entry_key,omitempty"`
}

// listingRead is what both listings read beside a draft's columns
// (contentEntrySelect, in order): its content entry, its template, and
// whether a content set approved its chain root with no click.
type listingRead struct {
	ceID, ceSet  int64
	ceKey        string
	ctSet        int64
	ctKey        string
	ctStep       int
	autoApproved bool
}

func (l *listingRead) dest() []any {
	return []any{&l.ceID, &l.ceKey, &l.ceSet, &l.ctSet, &l.ctKey, &l.ctStep, &l.autoApproved}
}

// origin is the draft's DraftOrigin from l.
func (l listingRead) origin() DraftOrigin {
	switch {
	case l.ctKey != "":
		return DraftOrigin{Kind: OriginTemplate, SetID: l.ctSet, TemplateKey: l.ctKey, Step: l.ctStep}
	case l.ceID > 0:
		return DraftOrigin{Kind: OriginContentEntry, SetID: l.ceSet, EntryKey: l.ceKey}
	}
	return DraftOrigin{Kind: OriginExact}
}

// claimApproval is a claimed draft's Approval from l.
func (l listingRead) claimApproval() string {
	if l.autoApproved {
		return ApprovalAuto
	}
	return ApprovalOwner
}

// ContentEntryRef is a content entry as a plugin's listing names it.
type ContentEntryRef struct {
	ID  int64  `json:"id"`
	Key string `json:"key"`
}

// contentEntryJoin is the listings' read of a draft's content entry: its own
// (content_entry_id), or for a retry successor its chain root's; d is the
// draft's alias. Select contentEntrySelect after the draft's columns.
//
// It also reads the draft's content template (its own, or its chain
// root's) and whether a content set approved the chain root with no click —
// a template use, or a content entry consumed by it (listingRead).
const (
	contentEntryJoin = ` LEFT JOIN plugin_content_entries ce ON ce.id = coalesce(d.content_entry_id,
		(SELECT r.content_entry_id FROM plugin_reply_drafts r WHERE r.id = d.retry_of))
		  LEFT JOIN plugin_content_templates ct ON ct.id = coalesce(d.content_template_id,
		(SELECT r.content_template_id FROM plugin_reply_drafts r WHERE r.id = d.retry_of))`
	contentEntrySelect = `, coalesce(ce.id, 0), coalesce(ce.key, ''), coalesce(ce.set_id, 0),
		coalesce(ct.set_id, 0), coalesce(ct.key, ''), coalesce(ct.step, 0),
		(EXISTS (SELECT 1 FROM plugin_content_template_uses u WHERE u.draft_id = coalesce(d.retry_of, d.id))
		 OR coalesce(ce.consumed_draft_id = coalesce(d.retry_of, d.id), false))`
)

// withContentEntry sets d's ContentEntryRef from the listing's read (id 0:
// none).
func withContentEntry(d Draft, id int64, key string) Draft {
	if id > 0 {
		d.ContentEntryRef = &ContentEntryRef{ID: id, Key: key}
	}
	return d
}

// outboundFieldsOf is outbound draft d's OutboundFields.
func outboundFieldsOf(d Draft) OutboundFields {
	f := OutboundFields{Venue: d.VenueText(), Target: d.Target(), ContentEntry: d.ContentEntryRef}
	if d.BecauseRef != nil {
		f.BecauseRef = *d.BecauseRef
	}
	if d.Project != nil {
		f.Project = *d.Project
	}
	return f
}

// put writes f into a listing's wire form.
func (f OutboundFields) put(out map[string]any) {
	out["venue"], out["target"] = f.Venue, f.Target
	if f.BecauseRef != "" {
		out["because_ref"] = f.BecauseRef
	}
	if f.ContentEntry != nil {
		out["content_entry"] = f.ContentEntry
	}
	if f.Project != "" {
		out["project"] = f.Project
	}
	out["origin"], out["approval"] = f.Origin, f.Approval
}

// The draft kinds a claim or a check listing names.
const (
	DraftKindReply    = "reply"
	DraftKindOutbound = "outbound"
)

// MarshalJSON is the claim's wire form: a reply draft's four fields plus its
// kind; an outbound draft's also its body hash, its media and its
// OutboundFields (venue, target, because_ref when it cites one, project when
// it names one).
func (c Claim) MarshalJSON() ([]byte, error) {
	out := map[string]any{"draft_id": c.DraftID, "message_external_id": c.MessageExternalID, "body": c.Body,
		"approved_at": c.ApprovedAt, "kind": c.Kind}
	putReply(out, c.ReplyTo, c.AgentCode)
	if c.Kind == DraftKindOutbound {
		out["body_sha256"], out["media"] = c.BodySHA256, c.Media
		c.OutboundFields.put(out)
	}
	return json.Marshal(out)
}

// putReply writes a reply draft's reply_to and agent_code into a listing's wire form.
func putReply(out map[string]any, replyTo, agentCode string) {
	if replyTo != "" {
		out["reply_to"] = replyTo
	}
	if agentCode != "" {
		out["agent_code"] = agentCode
	}
}

// writerCode is the mark of who wrote reply draft d: the session its route went to
// (target, "" for none), else the agent that drafted it, whose mark is mark. "" for an
// outbound one, whose officer is no party of a conversation.
func writerCode(d Draft, target, mark string) string {
	switch {
	case d.IsOutbound():
		return ""
	case target != "":
		return SessionCode(target)
	}
	return mark
}

// draftWriter selects the session reply draft d's route went to, and the mark of the agent
// that filed it.
const draftWriter = `coalesce((SELECT r.target_key FROM session_routes r WHERE r.route_id = d.route_id AND r.target_kind = 'mirror'), ''),
	coalesce((SELECT g.message_mark FROM agents g WHERE g.id = d.agent_id), '')`

// DraftResult is what a plugin reports after trying to send a claimed draft.
//
// NothingSent and Transient (migration 0175) are meaningful only with OK
// false, and an old plugin sends neither: its result is recorded exactly as
// before. NothingSent is the plugin's assertion that NOTHING reached the
// venue (it refused before any submit, or the post is provably absent) —
// never set when the outcome is unknown. Transient (only with NothingSent)
// says the cause should clear without changing the draft. Both together on
// an outbound draft make FinishDraft file its retry (see "RETRY CHAINS").
type DraftResult struct {
	OK          bool   `json:"ok"`
	ExternalRef string `json:"external_ref"`
	Detail      string `json:"detail"`
	NothingSent bool   `json:"nothing_sent"`
	Transient   bool   `json:"transient"`
	// PostID (migration 0247) is the venue's own id of the post a sent draft
	// became, beside ExternalRef (which is unchanged: often a URL for a
	// person). Optional, with OK true only; what a post_metrics plugin reads
	// the post's counters by (post_metrics.go). A draft sent without one is
	// never read.
	PostID string `json:"post_id"`
}

// postIDRE is a venue's post id: no spaces, no URL (0247's CHECK).
var postIDRE = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,200}$`)

// DraftCard is a draft with the message it answers and its plugin, for /plugins.
type DraftCard struct {
	Draft       Draft
	Message     Message
	PluginName  string
	PluginLabel string
	// EarlierUnconfirmed: another draft for the same message is unconfirmed —
	// it may already have reached the sender. The card says so.
	EarlierUnconfirmed bool
	// Route is the session route the draft came from (Draft.RouteID's row), or
	// the zero RouteTarget for a draft the chief filed itself.
	Route RouteTarget
	// ReplyTo is, for an outbound draft replying on a thread, the message its
	// plugin delivered with that venue and thread — the human reply it
	// answers (untrusted) — when one arrived; nil otherwise. Message is the
	// zero Message on every outbound card.
	ReplyTo *Message
	// AgentDisplay is how the Asks page names the drafting agent: its
	// session's name by the one naming rule (internal/api readDraftViews),
	// set by the reader for display only; "" draws AgentName.
	AgentDisplay string
	// OfficerDisplay is how the cards name the officer that filed an
	// outbound draft: its display name (internal/api officerDisplayName),
	// set by the reader for display only; "" draws a generic "your officer",
	// NEVER the officer's id (the top layer carries no ids).
	OfficerDisplay string
	// RetryOpen: a manual retry of this card's chain is open — set by the
	// reader for display only (internal/api withRetryOpen), after the one
	// rule of whether its officer has taken up the hand-back. false (the
	// zero value) hides Retry now and can_retry: a reader that forgot to
	// ask offers nothing; plugins.PGStore.RetryDraft decides either way.
	RetryOpen bool
	// Person is, for an outreach draft (a follow, a like, a DM), what the
	// officer's record of the person says of them — the plugin's words, so
	// UNTRUSTED — set by the reader for display only (internal/api
	// withBatches); nil when there is no record or it could not be read.
	Person *OutreachPerson
	// WakeLine is where the owner's decision on a draft a mirrored session
	// wrote — or its send outcome — went to that session ("Sent to …",
	// "Waiting for … to be idle", "Not delivered: …"), set by the reader for
	// display only (internal/api withWakeLines); "" draws nothing.
	// WakeRetryID is the wake whose Retry delivery the card offers (0: none).
	// WakeRetryLabel is its button's label ("Retry delivery", "Send to the
	// session"), and WakeStepUp whether that post needs a fresh sign-in.
	WakeLine       string
	WakeRetryID    int64
	WakeRetryLabel string
	WakeStepUp     bool
	// ConfirmAskIDs is the reader's OWN confirm asks of this draft — the
	// attention asks whose step-up card is bound to it — at most
	// internal/api draftConfirmAsksShown of them, open first then newest;
	// ConfirmAsks is how many there are in all. Set by the reader for display
	// only (internal/api withConfirmAsks); nil and 0 draw only the draft's id.
	ConfirmAskIDs []int64
	ConfirmAsks   int
	// Request is the newest OPEN confirm ask of those — a session's
	// plugin_draft_decide request, waiting on the owner's phone — that this
	// card draws in its place (internal/api withConfirmAsks: one draft, one
	// card); nil for none.
	Request *DraftRequest
}

// DraftRequest is a session's open request to decide a draft (its step-up
// card), as the draft's own card names it. Asker and Reason are the session's
// words: UNTRUSTED.
type DraftRequest struct {
	// AskID is the step-up card's ask.
	AskID int64
	// Asker names the session that asked ("" for unnamed).
	Asker string
	// Reject: it asks to reject the draft, with Reason ("" for none); else
	// to approve it.
	Reject bool
	Reason string
}

// OutreachPerson is an outreach draft's person as its card draws them: what
// their plugin reported (display name, a short bio, a profile address), every
// field the person's own and untrusted.
type OutreachPerson struct {
	Display, Bio, ProfileURL string
}

var (
	// ErrNoReply: the message was marked no_reply by its plugin.
	ErrNoReply = errors.New("plugins: this message may not be replied to (no_reply)")
	// ErrTooManyPendingDrafts: the agent has MaxPendingDraftsPerAgent awaiting its owner.
	ErrTooManyPendingDrafts = errors.New("plugins: too many reply drafts awaiting the owner")
	// ErrDraftState: the draft is not in a state that allows this (409).
	ErrDraftState = errors.New("plugins: the draft is not in a state that allows this")
	// ErrReplyInFlight: another reply to the same message is approved and not yet
	// settled; a second one would risk two replies reaching the sender.
	ErrReplyInFlight = errors.New("plugins: another reply to this message is already approved and on its way")
	// ErrResultConflict: the draft already settled with the OTHER result (409).
	ErrResultConflict = errors.New("plugins: the draft already settled with a different result")
	// ErrDraftBodyMismatch: the decision named a body_sha256 that is not the
	// draft's body (DraftDecision.BodySHA256).
	ErrDraftBodyMismatch = errors.New("plugins: the draft's body is not the one the decision names")
	// ErrDraftUnchecked: an approval of a draft its plugin has not checked yet
	// (Draft.AwaitingCheck).
	ErrDraftUnchecked = errors.New("plugins: the plugin has not checked this draft yet")
	// ErrLeaseLapsed: the claim's lease already lapsed, so the draft is (or
	// is about to be swept) unconfirmed and can no longer be renewed (409).
	ErrLeaseLapsed = errors.New("plugins: the claim's lease has already lapsed")
	// ErrLeaseAtMax: the lease already runs to claimed_at + MaxLeaseTotal
	// (409).
	ErrLeaseAtMax = errors.New("plugins: the claim's lease is already as long as it may be")
	// ErrCheckConflict: the draft already has the OTHER verdict (409).
	ErrCheckConflict = errors.New("plugins: the draft already has a different verdict")
)

// Where an owner's decision on a draft was made: the decided_via its
// plugin.draft.* audit row records.
const (
	// DraftViaBrowser: the Asks page's Reply drafts tab.
	DraftViaBrowser = "browser"
	// DraftViaMCP: plugin_draft_decide, from one of the owner's mirrored Claude
	// Code sessions (internal/api/plugin_draft_tools.go).
	DraftViaMCP = "mcp"
	// DraftViaPhone: a button on the owner's paired phone, signed with its
	// step-up key (internal/api phone_decisions.go). Like an MCP decision,
	// an approval names the body_sha256 of the text it decides.
	DraftViaPhone = "phone"
)

// DraftDecisionSource is where a decision was made: Via (DraftViaBrowser,
// DraftViaMCP, or "" for none recorded) and, for DraftViaMCP, the mirror host
// (proven by its token) and the Claude session the caller named (a claim).
type DraftDecisionSource struct {
	Via, Host, Session string
}

// String is the source as the audit row names it: "mcp from ws/<session>".
func (src DraftDecisionSource) String() string {
	if src.Via == DraftViaMCP {
		return src.Via + " from " + src.Host + "/" + src.Session
	}
	return src.Via
}

// DraftDecision is one owner decision on a draft (DecideDraftFrom).
type DraftDecision struct {
	// Approve sends it; otherwise it is rejected (or, on the Asks page, an
	// unclaimed approval withdrawn).
	Approve bool
	// Via is where the decision was made, recorded on its audit row.
	Via DraftDecisionSource
	// BodySHA256, when set, must be the lowercase hex SHA-256 of the draft's
	// stored body (ErrDraftBodyMismatch): the decision is on exactly the text
	// the decider read. Required for DraftViaMCP, and for any approval of an
	// outbound draft.
	BodySHA256 string
	// MediaSHA256, for an OUTBOUND draft, is the SHA-256 of each medium the
	// decider saw, in the draft's ref order (Draft.MediaSHA256): an approval
	// must carry it (empty, not nil, for a draft with no media), and it is
	// refused unless it is exactly the uploaded media (ErrDraftMediaMismatch).
	// The approval records it, with BodySHA256, as the binding the claim
	// re-checks. Ignored for a reply draft.
	MediaSHA256 []string
	// Reason is the owner's optional reason for a REJECTION (a withdrawal
	// included): plain text, at most MaxDecisionReasonRunes characters
	// (ScreenDecisionReason), stored on the draft (0123) and its audit row.
	// "" is none. An approval with a reason is refused.
	Reason string
}

// MaxDecisionReasonRunes bounds an owner's rejection reason (0123's CHECK
// says the same).
const MaxDecisionReasonRunes = 1000

// ScreenDecisionReason is an owner's rejection reason as it is stored: CRLF
// as LF, trimmed, "" for none; or an ErrInvalid. 🔴 PLAIN TEXT: valid UTF-8,
// no NUL, no control or invisible character but a newline or a tab
// (fence.Unsafe), at most MaxDecisionReasonRunes — it is repeated to an
// officer as an item's detail and drawn on the card.
func ScreenDecisionReason(reason string) (string, error) {
	reason = strings.TrimSpace(strings.ReplaceAll(reason, "\r\n", "\n"))
	if reason == "" {
		return "", nil
	}
	if !utf8.ValidString(reason) {
		return "", invalid("reason must be UTF-8 text")
	}
	if n := utf8.RuneCountInString(reason); n > MaxDecisionReasonRunes {
		return "", invalid("reason is %d characters; at most %d", n, MaxDecisionReasonRunes)
	}
	for _, r := range reason {
		if r != '\n' && r != '\t' && fence.Unsafe(r) {
			return "", invalid("reason is plain text: no control or invisible characters (found U+%04X)", r)
		}
	}
	return reason, nil
}

// DraftBodySHA256 is the lowercase hex SHA-256 of a draft body: what
// DraftDecision.BodySHA256 must equal.
func DraftBodySHA256(body string) string {
	sum := sha256.Sum256([]byte(body))
	return hex.EncodeToString(sum[:])
}

// DraftObject is the audit_log `object` naming a reply draft.
func DraftObject(id int64) string { return "plugin_draft:" + strconv.FormatInt(id, 10) }

// ScreenDraft is the screen an agent's reply text passes before it is stored:
// the form it is stored, shown and sent in (NFKC — textscreen.NormalizeAgentText), or
// an ErrInvalid naming why it is refused.
//
// 🔴 THE CONTROL IS THE OWNER'S APPROVAL OF THE EXACT VISIBLE TEXT, as for a
// browser-flow request (internal/textscreen/screen.go). So: no character the approval
// card cannot show (textscreen.HiddenCharRefusal), and the deny patterns
// (textscreen.AgentTextRefusal) — a heuristic against an agent talked into sending an
// address, a credential or the deployment's own names to an outside party. It is
// never the gate; the approval is.
func ScreenDraft(body string, denyWords []string) (string, error) {
	return screenDraft(body, denyWords, textscreen.AgentTextRefusal)
}

// screenDraft is ScreenDraft with the deny screen refusal (ScreenOutbound's
// differs: public host names pass).
func screenDraft(body string, denyWords []string, refusal func(string, []string) string) (string, error) {
	if !utf8.ValidString(body) || strings.ContainsRune(body, 0) {
		return "", invalid("body must be UTF-8 text without NUL")
	}
	body = textscreen.NormalizeAgentText(body)
	switch {
	case strings.TrimSpace(body) == "":
		return "", invalid("body is required")
	case len(body) > MaxDraftBytes:
		return "", invalid("body is over %d bytes", MaxDraftBytes)
	}
	// posted text: an emoji sequence's selector, joiner or keycap mark is
	// taken inside its sequence (textscreen.HiddenCharRefusalInPost), so a
	// content set's entry and an ordinary draft are screened alike
	if why := textscreen.HiddenCharRefusalInPost(body); why != "" {
		return "", invalid("body: %s", why)
	}
	if why := refusal(body, denyWords); why != "" {
		return "", invalid("body: %s", why)
	}
	return body, nil
}

// Validate checks a result's free-text fields.
func (r DraftResult) Validate() error {
	switch {
	case !utf8.ValidString(r.ExternalRef) || strings.ContainsRune(r.ExternalRef, 0) ||
		utf8.RuneCountInString(r.ExternalRef) > MaxExternalRefRunes:
		return invalid("external_ref is at most %d characters of UTF-8 text", MaxExternalRefRunes)
	case !utf8.ValidString(r.Detail) || strings.ContainsRune(r.Detail, 0) || len(r.Detail) > MaxDetailBytes:
		return invalid("detail is at most %d bytes of UTF-8 text", MaxDetailBytes)
	case r.OK && (r.NothingSent || r.Transient):
		return invalid("nothing_sent and transient go with ok: false only")
	case r.Transient && !r.NothingSent:
		return invalid("transient goes with nothing_sent: true only (a cause that clears matters only when nothing was sent)")
	case r.PostID != "" && !r.OK:
		return invalid("post_id goes with ok: true only")
	case r.PostID != "" && !postIDRE.MatchString(r.PostID):
		return invalid("post_id is the venue's id of the post: 1-200 letters, digits, '_', '.', ':' and '-'")
	}
	return nil
}

// WithAgentDenyWords sets the deployment's own infrastructure names a reply
// draft may not carry (MUSTER_FLOW_AGENT_DENY_WORDS, the browser-flow screen's
// list): configuration, because this repository is public.
func (s *PGStore) WithAgentDenyWords(words []string) *PGStore {
	s.denyWords = append([]string(nil), words...)
	return s
}

const draftCols = `id, owner_id, message_id, agent_id, agent_name, body, status, created_at, expires_at, decided_at,
	approved_at, claimed_at, lease_until, finished_at, external_ref, detail, route_id, check_state, checked_at,
	plugin_id, venue, target_kind, target_ref, media_refs, media, officer, officer_item_id, approved_body_sha256, approved_media_sha256,
	decision_reason, requested_by_user, because_ref, contact_id, outreach_reason,
	retry_of, attempt, not_before, retry_last_detail, nothing_sent, auto_from, reply_context,
	origin_agent_id, origin_session_id, origin_message_id, content_entry_id, project, content_template_id, content_template_vars`

func draftDest(d *Draft, st *string) []any {
	return []any{&d.ID, &d.OwnerID, (*zeroIfNull)(&d.MessageID), &d.AgentID, &d.AgentName, &d.Body, st, &d.CreatedAt, &d.ExpiresAt,
		&d.DecidedAt, &d.ApprovedAt, &d.ClaimedAt, &d.LeaseUntil, &d.FinishedAt, &d.ExternalRef, &d.Detail, &d.RouteID,
		&d.CheckState, &d.CheckedAt,
		&d.PluginID, &d.Venue, &d.TargetKind, &d.TargetRef, &d.MediaRefs, &d.Media, &d.Officer, &d.OfficerItemID,
		&d.ApprovedBodySHA256, &d.ApprovedMediaSHA256, &d.DecisionReason, &d.RequestedByUser, &d.BecauseRef, &d.ContactID, &d.OutreachReason,
		&d.RetryOf, &d.Attempt, &d.NotBefore, &d.RetryLastDetail, &d.NothingSent, &d.AutoFrom, &d.ReplyContext,
		(*zeroIfNull)(&d.Origin.AgentID), (*zeroIfNull)(&d.Origin.SessionID), (*zeroIfNull)(&d.Origin.MessageID), &d.ContentEntryID, &d.Project,
		&d.ContentTemplateID, &d.ContentTemplateVars}
}

// zeroIfNull scans a nullable bigint as 0 for NULL: an outbound draft's
// message_id (0121), so Draft.MessageID stays an int64 and 0 means "none";
// and the origin_* ids (0185). Plain columns, never coalesce(): prefixed()
// qualifies draftCols by splitting it on commas.
type zeroIfNull int64

func (z *zeroIfNull) Scan(src any) error {
	switch v := src.(type) {
	case nil:
		*z = 0
	case int64:
		*z = zeroIfNull(v)
	default:
		return fmt.Errorf("plugins: a nullable bigint column is %T", src)
	}
	return nil
}

// checkDueSQL is the check_due_at a NEW draft is filed with, given the SQL
// parameter holding its check_state: now + DraftCheckWait for an awaiting
// one, NULL otherwise (0112's plugin_reply_drafts_check_due).
func checkDueSQL(param string) string {
	return fmt.Sprintf(`CASE WHEN %s::text = 'awaiting' THEN now() + make_interval(secs => %d) END`, param, int(DraftCheckWait/time.Second))
}

// checkStateFor is the check_state a NEW pending draft of message messageID
// is filed with: CheckAwaiting when the message's plugin has CapDraftChecks,
// else nil (none asked for). Read in the filing's transaction.
//
// 🔴 THE PLUGIN ROW IS LOCKED (FOR SHARE) UNTIL THE FILING COMMITS, and the
// caller takes it BEFORE it locks any draft. SetDraftChecks turning the
// capability off takes the same row FOR UPDATE, then the drafts: so the two
// are serialised — a filing either sees the capability gone, or is committed
// before the turn-off's lapse runs and is lapsed by it — and they take their
// locks in one order (the plugin, then drafts), so they cannot deadlock.
// Without it a filing racing a turn-off was left awaiting a check nobody
// would make (audit round 2).
func checkStateFor(ctx context.Context, tx pgx.Tx, messageID int64) (*string, error) {
	var checks bool
	if err := tx.QueryRow(ctx, `SELECT $2 = ANY (p.capabilities) FROM plugin_messages m JOIN plugins p ON p.id = m.plugin_id
		WHERE m.id = $1 FOR SHARE OF p`, messageID, string(CapDraftChecks)).Scan(&checks); err != nil {
		return nil, err
	}
	if !checks {
		return nil, nil
	}
	st := string(CheckAwaiting)
	return &st, nil
}

func scanDraft(row pgx.Row) (Draft, error) {
	var d Draft
	var st string
	err := row.Scan(draftDest(&d, &st)...)
	d.Status = DraftStatus(st)
	return d, err
}

// sweep runs sweepDrafts in a transaction of its own.
//
// 🔴 IT IS NEVER RUN INSIDE A TRANSACTION THAT HOLDS A MESSAGE OR DRAFT LOCK.
// It updates rows across every message the principal can see, so inside such a
// transaction it could wait on a row another writer holds while that writer
// waits on this one's (a deadlock, as a 500). Run first and on its own, it
// holds nothing it waits for; and its rows are taken in id order
// (sweepDrafts), so two sweeps cannot deadlock each other either.
func (s *PGStore) sweep(ctx context.Context) error {
	var ended []Draft
	if err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		ended, err = s.sweepDrafts(ctx, tx)
		return err
	}); err != nil {
		return err
	}
	// After the commit, never inside it: a retry chain that ended unsent
	// (its live attempt expired) is told to its owner once
	// (WithRetryEnded), and a rolled-back sweep tells nobody.
	if s.retryEnded != nil {
		for _, d := range ended {
			s.retryEnded(ctx, d)
		}
	}
	return nil
}

// WithRetryEnded sets what is called, after the sweep that expired it
// commits, with each live attempt of a RETRY CHAIN (a successor) that
// expired unsent: internal/api pushes its owner once.
func (s *PGStore) WithRetryEnded(f func(context.Context, Draft)) *PGStore {
	s.retryEnded = f
	return s
}

// sweepDrafts settles what time has decided, for the principal's rows: a draft
// pending or approved-but-unclaimed past its expiry is `expired`, and a claim
// whose lease lapsed without a result is `unconfirmed` — the at-most-once rule
// acting. Each is audited, one row per draft, as whichever principal's request
// ran the sweep; and an OUTBOUND draft's officer item is settled in the same
// transaction (outboundEnded: its item never waits on a draft that ended).
// retryEnded is the successors (RETRY CHAINS) among the expired: each ended
// its chain unsent.
func (s *PGStore) sweepDrafts(ctx context.Context, tx pgx.Tx) (retryEnded []Draft, err error) {
	for _, step := range []struct {
		q, action, why string
		how            OutboundEnd
	}{
		{`UPDATE plugin_reply_drafts SET status = 'expired', decided_at = coalesce(decided_at, now())
			WHERE id IN (SELECT id FROM plugin_reply_drafts
			              WHERE status IN ('pending', 'approved') AND claimed_at IS NULL AND expires_at <= now()
			              ORDER BY id FOR UPDATE)
			RETURNING ` + draftCols,
			"plugin.draft.expired", "not sent within 7 days of being written", OutboundExpired},
		{`UPDATE plugin_reply_drafts SET status = 'unconfirmed'
			WHERE id IN (SELECT id FROM plugin_reply_drafts
			              WHERE ` + lapsedLeaseSQL("plugin_reply_drafts") + `
			              ORDER BY id FOR UPDATE)
			RETURNING ` + draftCols,
			"plugin.draft.unconfirmed", "lease lapsed without a result", OutboundUnconfirmed},
	} {
		rows, err := tx.Query(ctx, step.q)
		if err != nil {
			return nil, err
		}
		ds, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Draft, error) { return scanDraft(r) })
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			if err := audit(ctx, tx, step.action, DraftObject(d.ID), map[string]any{"why": step.why}); err != nil {
				return nil, err
			}
			if step.how == OutboundExpired && d.RetryOf != nil {
				retryEnded = append(retryEnded, d)
			}
		}
		if err := s.outboundEnded(ctx, tx, ds, step.how); err != nil {
			return nil, err
		}
	}
	return retryEnded, nil
}

// replyInFlight is THE predicate on a plugin_reply_drafts row for a reply
// approved and on its way (ErrReplyInFlight): lockMessage's, and
// RouteBlocked's read of it.
const replyInFlight = `status = 'approved' AND (claimed_at IS NULL OR lease_until > now())`

// lockMessage locks message id's row and answers ErrReplyInFlight when another
// draft for it (not except) is approved and unsettled: not yet claimed, or
// claimed within its lease. (A lapsed lease is unconfirmed, whether or not the
// sweep has said so yet: it no longer blocks, and its card warns instead.)
//
// 🔴 ONE REPLY IN FLIGHT PER MESSAGE, AND THE MESSAGE ROW IS THE LOCK. Filing,
// approving and settling all take it first, so an owner approving draft 1
// while the chief files draft 2 for the same message are serialised, and the
// second never becomes a second approved reply the sender would receive too.
// A reply that has SETTLED (sent, failed) does not block a new one: answering
// again after a send is the owner's decision to make on the new card.
func lockMessage(ctx context.Context, tx pgx.Tx, id, except int64) (Message, error) {
	m, err := scanMessage(tx.QueryRow(ctx, `SELECT `+messageCols+` FROM plugin_messages WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Message{}, ErrNotFound
	}
	if err != nil {
		return Message{}, err
	}
	var inFlight bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_reply_drafts
		WHERE message_id = $1 AND id <> $2 AND `+replyInFlight+`)`, id, except).Scan(&inFlight); err != nil {
		return Message{}, err
	}
	if inFlight {
		return m, ErrReplyInFlight
	}
	return m, nil
}

// FileDraft stores agent agentID's reply to message messageID: the message must
// be one delivered to that agent and its owner (DeliveredTo — checked here, so
// it holds whatever store is wired) and not marked no_reply; the body passes
// ScreenDraft. A pending draft already filed for the message is superseded
// (superseded counts them). At most MaxPendingDraftsPerAgent may be pending per
// agent, not counting the one this replaces.
func (s *PGStore) FileDraft(ctx context.Context, agentID, ownerID int64, agentName string, messageID int64, body string) (Draft, int, error) {
	if ownerID <= 0 || agentID <= 0 {
		return Draft{}, 0, invalid("the agent has no owner")
	}
	body, err := ScreenDraft(body, s.denyWords)
	if err != nil {
		return Draft{}, 0, err
	}
	if err := s.sweep(ctx); err != nil {
		return Draft{}, 0, err
	}
	var d Draft
	superseded := 0
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		// 🔴 THE MESSAGE ROW IS LOCKED FIRST (lockMessage): two drafts for one
		// message are filed one at a time, so "supersede the pending one, insert
		// mine" cannot leave two pending (the one-pending index would refuse it, as
		// a 500), and none is filed while another reply to it is in flight.
		m, inFlight := lockMessage(ctx, tx, messageID, 0)
		if inFlight != nil && !errors.Is(inFlight, ErrReplyInFlight) {
			return inFlight
		}
		// Who may draft is decided before whether they may draft NOW, so the
		// in-flight answer says nothing about a message that is not theirs.
		if !DeliveredTo(m, agentID, ownerID) {
			return ErrNotFound
		}
		if m.NoReply {
			return ErrNoReply
		}
		if inFlight != nil {
			return inFlight
		}
		// One agent's filings are serialised so the pending count cannot be raced.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('plugin_reply_drafts.file'), $1::int)`, int32(agentID)); err != nil {
			return err
		}
		var pending int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_reply_drafts
			WHERE agent_id = $1 AND status = 'pending' AND message_id <> $2`, agentID, messageID).Scan(&pending); err != nil {
			return err
		}
		if pending >= MaxPendingDraftsPerAgent {
			return fmt.Errorf("%w: %d await your owner (the limit is %d); wait for a decision",
				ErrTooManyPendingDrafts, pending, MaxPendingDraftsPerAgent)
		}
		// The plugin row before any draft (checkStateFor's lock order).
		check, err := checkStateFor(ctx, tx, messageID)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE plugin_reply_drafts SET status = 'superseded', decided_at = now()
			WHERE message_id = $1 AND status = 'pending'`, messageID)
		if err != nil {
			return err
		}
		superseded = int(tag.RowsAffected())
		d, err = scanDraft(tx.QueryRow(ctx, `
			INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at, check_state, check_due_at)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6), $7, `+checkDueSQL("$7")+`) RETURNING `+draftCols,
			ownerID, messageID, agentID, cutRunes(agentName, 100), body, DraftTTL.Seconds(), check))
		if err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.draft.filed", DraftObject(d.ID), map[string]any{
			"message_id": messageID, "agent_id": agentID, "superseded": superseded,
		})
	})
	if err != nil {
		return Draft{}, 0, err
	}
	return d, superseded, nil
}

// Draft reads one of the principal's drafts.
func (s *PGStore) Draft(ctx context.Context, id int64) (Draft, error) {
	d, err := scanDraft(s.pool.QueryRow(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	return d, err
}

// DraftCards is the principal's drafts — every one awaiting a decision
// (pending), then the most recent others — at most limit, after a sweep.
func (s *PGStore) DraftCards(ctx context.Context, limit int) ([]DraftCard, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	// A RETRY CHAIN is ONE card, its latest attempt's: an attempt a later one
	// follows is left out (draft_retry.go).
	return s.draftCards(ctx, `WHERE NOT `+supersededAttempt+` ORDER BY (d.status = 'pending') DESC, d.id DESC LIMIT $1`, draftsPendingFirst, limit, limit)
}

// SentByOfficer is owner's officer's SENT drafts sent strictly before
// before — at coalesce(finished_at, created_at), newest first — at most
// limit (migration 0194's plugin_reply_drafts_officer_sent): an officer
// page's Recent activity, a page at a time. Read under ctx's principal
// (row-level security).
func (s *PGStore) SentByOfficer(ctx context.Context, owner int64, officer string, before time.Time, limit int) ([]Draft, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts
		WHERE owner_id = $1 AND officer = $2 AND status IN ('sent', 'shadow') AND coalesce(finished_at, created_at) < $3
		ORDER BY coalesce(finished_at, created_at) DESC, id DESC LIMIT $4`, owner, officer, before, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Draft, error) { return scanDraft(r) })
	if out == nil {
		out = []Draft{}
	}
	return out, err
}

// PostedByOfficer is owner's officer's SENT posts and replies (target kinds
// TargetPost and TargetReply; no shadow draft, DM, follow or like) finished
// before before, newest first, at most limit (1..200; else 50): the officer
// page's Posted section, filtered here so a page of it is exact however many
// other drafts are newer.
func (s *PGStore) PostedByOfficer(ctx context.Context, owner int64, officer string, before time.Time, limit int) ([]Draft, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts
		WHERE owner_id = $1 AND officer = $2 AND status = 'sent' AND target_kind IN ($5, $6) AND coalesce(finished_at, created_at) < $3
		ORDER BY coalesce(finished_at, created_at) DESC, id DESC LIMIT $4`, owner, officer, before, limit, TargetPost, TargetReply)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Draft, error) { return scanDraft(r) })
	if out == nil {
		out = []Draft{}
	}
	return out, err
}

// supersededAttempt is true of a draft d that a later attempt of its retry
// chain follows (draft_retry.go): the lists show a chain as its latest.
const supersededAttempt = `EXISTS (SELECT 1 FROM plugin_reply_drafts n
	WHERE n.retry_of = coalesce(d.retry_of, d.id) AND n.attempt > d.attempt)`

// DraftCard is one of the principal's drafts as a card (after a sweep):
// what the Asks page draws for a just-decided draft that DraftCards' cut
// left out. ErrNotFound for none (or another owner's: row-level security).
func (s *PGStore) DraftCard(ctx context.Context, id int64) (DraftCard, error) {
	cards, err := s.draftCards(ctx, `WHERE d.id = $1`, draftsPendingFirst, 1, id)
	if err != nil {
		return DraftCard{}, err
	}
	if len(cards) == 0 {
		return DraftCard{}, ErrNotFound
	}
	return cards[0], nil
}

// DraftCardsByID is the drafts ids names that ctx's principal can read
// (row-level security: another owner's is simply absent), as cards — exactly
// what DraftCard reads for one — in two fixed reads (the reply drafts' shape
// and the outbound drafts'), however many ids. 🔴 IT DOES NOT SWEEP: the Asks
// page calls it on every render (its step-up cards' drafts: their decision
// controls and their filter chips), and a sweep is a write transaction. A
// draft whose time has decided it but that no sweep has yet settled reads as
// its stored status; the caller tells (DraftTimeDecided).
func (s *PGStore) DraftCardsByID(ctx context.Context, ids []int64) ([]DraftCard, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	out, err := s.replyDraftCards(ctx, `WHERE d.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	outbound, err := s.outboundDraftCards(ctx, `WHERE d.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	return append(out, outbound...), nil
}

// DraftTimeDecided reports whether d is one the next sweep settles by time
// alone (sweepDrafts' first step: pending or approved, unclaimed, past its
// expiry) — what a read that does not sweep must not offer a decision on.
func DraftTimeDecided(d Draft, now time.Time) bool {
	return (d.Status == DraftPending || d.Status == DraftApproved) && d.ClaimedAt == nil && !d.ExpiresAt.After(now)
}

// SearchDraftCards is the Asks page's search box over drafts: the draft with
// id draftID (0: none), or the caller's OWN drafts whose text contains text
// ("" none: case-insensitive, a plain substring — % _ and \ are themselves)
// whatever their age, newest first, at most limit (≤ 0 or over 200: 100).
//
// 🔴 TWO REACHES (operator decision). AN ID finds any draft the caller can
// already open — row-level security, exactly what DraftCard (the Drafts tab's
// ?draft= card, where the search sends it) reads — so a team's draft whose id
// chip a member sees is found by that id; another owner's reads as a missing
// one. TEXT is the caller's OWN drafts, named in the query: plugin_reply_drafts
// is team-shared (0127: a team's operator reads the team's drafts), so
// row-level security alone would list a team's drafts as the caller's.
func (s *PGStore) SearchDraftCards(ctx context.Context, draftID int64, text string, limit int) ([]DraftCard, error) {
	text = strings.TrimSpace(text)
	if draftID <= 0 && text == "" {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	pattern := ""
	if text != "" {
		pattern = "%" + db.LikeEscape(text) + "%"
	}
	// The whole condition in one pair of parentheses: outboundTail ANDs its
	// own condition onto it.
	return s.draftCards(ctx, `WHERE (($1::bigint > 0 AND d.id = $1)
		     OR ($2::text <> '' AND d.owner_id = nullif(current_setting('muster.uid', true), '')::bigint
		         AND d.body ILIKE $2 ESCAPE '\'))
		 ORDER BY d.id DESC LIMIT $3`, draftsNewestFirst, limit, draftID, pattern, limit)
}

// draftOrder is how draftCards orders the merged cards BEFORE it cuts them to
// the limit — so the cut keeps what that order puts first.
type draftOrder int

const (
	// draftsPendingFirst: every pending draft, then the newest others (the
	// Drafts tab: what awaits a decision is never cut).
	draftsPendingFirst draftOrder = iota
	// draftsNewestFirst: by id, newest first, whatever the status (a search:
	// "the newest" when it is cut means the newest).
	draftsNewestFirst
)

// draftCards is DraftCards' and DraftCard's two queries — the reply drafts
// (each with its message) and the outbound drafts (outbound.go: its plugin,
// and the human reply it answers) — tail their WHERE / ORDER BY / LIMIT,
// merged in order and cut to limit.
func (s *PGStore) draftCards(ctx context.Context, tail string, order draftOrder, limit int, args ...any) ([]DraftCard, error) {
	if err := s.sweep(ctx); err != nil {
		return nil, err
	}
	out, err := s.replyDraftCards(ctx, tail, args...)
	if err != nil {
		return nil, err
	}
	outbound, err := s.outboundDraftCards(ctx, tail, args...)
	if err != nil {
		return nil, err
	}
	out = append(out, outbound...)
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := out[i].Draft.Status == DraftPending, out[j].Draft.Status == DraftPending
		if order == draftsPendingFirst && pi != pj {
			return pi
		}
		return out[i].Draft.ID > out[j].Draft.ID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// lapsedLeaseSQL is the condition, over table alias t, of a draft whose claim
// lapsed without a result: what the sweep's second step makes `unconfirmed`.
// ONE PLACE: the sweep and unconfirmedSQL both spell it from here.
func lapsedLeaseSQL(t string) string {
	return t + ".status = 'approved' AND " + t + ".claimed_at IS NOT NULL AND " + t + ".lease_until <= now()"
}

// unconfirmedSQL is the condition, over alias t, of a draft that IS
// unconfirmed — stored so, or a lapsed lease no sweep has settled yet
// (lapsedLeaseSQL): a read that does not sweep (DraftCardsByID) must still
// warn that the sender may get both.
func unconfirmedSQL(t string) string {
	return t + ".status = 'unconfirmed' OR (" + lapsedLeaseSQL(t) + ")"
}

func (s *PGStore) replyDraftCards(ctx context.Context, tail string, args ...any) ([]DraftCard, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("d", draftCols)+`, `+prefixed("m", messageCols)+`, p.name, p.label,
		       EXISTS (SELECT 1 FROM plugin_reply_drafts o
		                WHERE o.message_id = d.message_id AND o.id <> d.id AND (`+unconfirmedSQL("o")+`)),
		       coalesce(r.target_kind, ''), coalesce(r.target_key, ''), coalesce(r.target_label, '')
		  FROM plugin_reply_drafts d
		  JOIN plugin_messages m ON m.id = d.message_id
		  JOIN plugins p ON p.id = m.plugin_id
		  LEFT JOIN session_routes r ON r.route_id = d.route_id
		 `+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DraftCard{}
	for rows.Next() {
		var c DraftCard
		var dst, mst string
		dest := draftDest(&c.Draft, &dst)
		m := &c.Message
		dest = append(dest, messageDest(m, &mst)...)
		dest = append(dest, &c.PluginName, &c.PluginLabel, &c.EarlierUnconfirmed, &c.Route.Kind, &c.Route.Key, &c.Route.Label)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		c.Draft.Status, m.Status = DraftStatus(dst), Status(mst)
		out = append(out, c)
	}
	return out, rows.Err()
}

// outboundDraftCards is the outbound half of draftCards: each card's plugin,
// and — for a reply target — the human reply its plugin delivered with that
// venue and thread (OutboundReplyTo), when one arrived.
func (s *PGStore) outboundDraftCards(ctx context.Context, tail string, args ...any) ([]DraftCard, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("d", draftCols)+`, p.name, p.label
		  FROM plugin_reply_drafts d
		  JOIN plugins p ON p.id = d.plugin_id
		 `+outboundTail(tail), args...)
	if err != nil {
		return nil, err
	}
	out := []DraftCard{}
	for rows.Next() {
		var c DraftCard
		d, err := scanDraftWith(rows, &c.PluginName, &c.PluginLabel)
		if err != nil {
			rows.Close()
			return nil, err
		}
		c.Draft = d
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		d := out[i].Draft
		// What it answers: a reply's thread, or an outreach's because_ref —
		// the engagement message its plugin delivered with that ref
		// (engagement.go sets an engagement's thread to its event ref).
		ref := ""
		if t := d.Target(); t.Kind == TargetReply {
			ref = t.Ref
		}
		if d.BecauseRef != nil {
			ref = *d.BecauseRef
		}
		if ref != "" {
			m, ok, err := s.outboundReplyTo(ctx, *d.PluginID, d.VenueText(), ref, d.ContactID)
			if err != nil {
				return nil, err
			}
			if ok {
				out[i].ReplyTo = &m
			}
		}
	}
	return out, nil
}

// outboundTail is draftCards' tail restricted to outbound drafts.
func outboundTail(tail string) string {
	if rest, ok := strings.CutPrefix(tail, "WHERE "); ok {
		return "WHERE d.message_id IS NULL AND " + rest
	}
	return "WHERE d.message_id IS NULL " + tail
}

// lockedDraft locks draft id after its message (lockMessage, the lock order
// every draft write takes), answering the message's in-flight check as well.
func lockedDraft(ctx context.Context, tx pgx.Tx, id int64) (Draft, error) {
	var messageID *int64
	err := tx.QueryRow(ctx, `SELECT message_id FROM plugin_reply_drafts WHERE id = $1`, id).Scan(&messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, err
	}
	// An outbound draft (no message, outbound.go) has no message to lock and
	// no sibling reply in flight: its own row is the lock.
	var inFlight error
	if messageID != nil {
		_, inFlight = lockMessage(ctx, tx, *messageID, id)
		if inFlight != nil && !errors.Is(inFlight, ErrReplyInFlight) {
			return Draft{}, inFlight
		}
	}
	cur, err := scanDraft(tx.QueryRow(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts WHERE id = $1 FOR UPDATE`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Draft{}, ErrNotFound
	}
	if err != nil {
		return Draft{}, err
	}
	return cur, inFlight
}

// DecideDraftFrom approves or rejects one of the principal's PENDING, unexpired
// drafts (ErrDraftState otherwise), recording where the decision was made
// (dec.Via) on its audit row. An approved draft is what the plugin's next claim
// may hand out. Approving while another reply to the same message is in flight
// is ErrReplyInFlight; rejecting is always allowed.
//
// Rejecting an APPROVED draft that no plugin has claimed yet WITHDRAWS the
// approval (rejected, its approval time cleared — the audit row keeps it): an
// owner who spots a mistake, or whose plugin is offline, is not left with a
// reply that blocks the message for its whole 7 days. A claimed draft cannot be
// withdrawn: the plugin may already be sending it. A withdrawal is the Asks
// page's alone: an MCP decision acts only on a PENDING draft, the one
// plugin_drafts_list showed it.
//
// 🔴 A BodySHA256 THAT IS NOT THE STORED BODY'S IS REFUSED HERE, under the row
// lock beside the state (ErrDraftBodyMismatch), so every door gets it; an MCP
// decision must carry one. The body is immutable (0016's trigger), so the hash
// names one text for the draft's whole life.
func (s *PGStore) DecideDraftFrom(ctx context.Context, id int64, dec DraftDecision) (Draft, error) {
	switch dec.Via.Via {
	case "", DraftViaBrowser:
		if dec.Via.Host != "" || dec.Via.Session != "" {
			return Draft{}, invalid("only an MCP decision names a host and session")
		}
	case DraftViaPhone:
		if dec.Via.Host != "" || dec.Via.Session != "" {
			return Draft{}, invalid("only an MCP decision names a host and session")
		}
		if dec.Approve && dec.BodySHA256 == "" {
			return Draft{}, invalid("a phone's approval names the body_sha256 of the text it showed")
		}
	case DraftViaMCP:
		if dec.Via.Host == "" || dec.Via.Session == "" {
			return Draft{}, invalid("an MCP decision names its host and session")
		}
		if dec.BodySHA256 == "" {
			return Draft{}, invalid("an MCP decision names the body_sha256 of the text it decides")
		}
	default:
		return Draft{}, invalid("unknown decision source %q", dec.Via.Via)
	}
	reason, err := ScreenDecisionReason(dec.Reason)
	if err != nil {
		return Draft{}, err
	}
	if dec.Approve && reason != "" {
		return Draft{}, invalid("a reason goes with a rejection, not an approval")
	}
	var reasonArg *string
	if reason != "" {
		reasonArg = &reason
	}
	if err := s.sweep(ctx); err != nil {
		return Draft{}, err
	}
	approve := dec.Approve
	var d Draft
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockedDraft(ctx, tx, id)
		if errors.Is(err, ErrReplyInFlight) && (!approve || cur.Status != DraftPending) {
			err = nil
		}
		if err != nil && !errors.Is(err, ErrReplyInFlight) {
			d = cur
			return err
		}
		inFlight := err
		if dec.BodySHA256 != "" && dec.BodySHA256 != DraftBodySHA256(cur.Body) {
			d = cur
			return ErrDraftBodyMismatch
		}
		if inFlight != nil {
			d = cur
			return inFlight
		}
		detail := map[string]any{}
		if dec.Via.Via != "" {
			detail["decided_via"] = dec.Via.String()
		}
		if reasonArg != nil {
			detail["reason"] = *reasonArg
		}
		if !approve && cur.Status == DraftApproved && cur.ClaimedAt == nil && dec.Via.Via != DraftViaMCP {
			if d, err = scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts
				SET status = 'rejected', decided_at = now(), approved_at = NULL, approved_body_sha256 = NULL, approved_media_sha256 = NULL,
				    decision_reason = $2
				WHERE id = $1 RETURNING `+draftCols, id, reasonArg)); err != nil {
				return err
			}
			detail["message_id"], detail["approved_at"] = d.MessageID, cur.ApprovedAt.UTC().Format(time.RFC3339)
			return audit(ctx, tx, "plugin.draft.withdrawn", DraftObject(id), detail)
		}
		if cur.Status != DraftPending {
			d = cur
			return ErrDraftState
		}
		if approve && cur.AwaitingCheck() {
			// 🔴 ITS PLUGIN HAS NOT SAID IT CAN SEND IT (CheckDraft): the owner is
			// never asked to approve what the plugin may refuse. Rejecting it is
			// still allowed.
			d = cur
			return ErrDraftUnchecked
		}
		q, action := `UPDATE plugin_reply_drafts SET status = 'rejected', decided_at = now(), decision_reason = $2 WHERE id = $1 RETURNING `+draftCols, "plugin.draft.rejected"
		args := []any{id, reasonArg}
		if approve {
			q, action = `UPDATE plugin_reply_drafts SET status = 'approved', decided_at = now(), approved_at = now() WHERE id = $1 RETURNING `+draftCols, "plugin.draft.approved"
			args = []any{id}
		}
		if approve && cur.IsOutbound() {
			// 🔴 AN OUTBOUND APPROVAL BINDS THE BODY AND EVERY MEDIUM (outbound.go):
			// refused while a ref has no bytes, or unless the decider names exactly
			// the stored body's and media's hashes; the hashes are recorded and the
			// claim re-checks them (ClaimDraft).
			// 🔴 A FOLLOW OR A LIKE IS APPROVED IN ITS OUTREACH BATCH ONLY
			// (outreach.go DecideOutreachBatch), ticked with the day's others.
			if IsBatchKind(cur.Target().Kind) {
				d = cur
				return ErrBatchOnly
			}
			if missing := cur.MissingMedia(); len(missing) > 0 {
				d = cur
				return MissingMediaError{Missing: missing}
			}
			if dec.BodySHA256 == "" || dec.MediaSHA256 == nil {
				d = cur
				return invalid("an approval of an outbound draft names the body_sha256 and media_sha256 of what it approves")
			}
			if !slices.Equal(dec.MediaSHA256, cur.MediaSHA256()) {
				d = cur
				return ErrDraftMediaMismatch
			}
			if why, err := s.contactBlockedTx(ctx, tx, cur); err != nil {
				return err
			} else if why != "" {
				d = cur
				return ContactBlockedError{Why: why}
			}
			q = `UPDATE plugin_reply_drafts SET status = 'approved', decided_at = now(), approved_at = now(),
				approved_body_sha256 = $2, approved_media_sha256 = $3 WHERE id = $1 RETURNING ` + draftCols
			args = append(args, DraftBodySHA256(cur.Body), cur.MediaSHA256())
		}
		if d, err = scanDraft(tx.QueryRow(ctx, q, args...)); err != nil {
			return err
		}
		detail["message_id"] = d.MessageID
		return audit(ctx, tx, action, DraftObject(id), detail)
	})
	return d, err
}

// ClaimDraft hands plugin pluginID ONE of its approved, unclaimed, unexpired
// drafts — the oldest approval first — and leases it for LeaseDuration. ok is
// false when there is none. A retry chain's successor is not handed out
// before its not_before (its backoff).
//
// 🔴 `claimed_at IS NULL` IS THE AT-MOST-ONCE RULE (see the file header): a
// draft is claimed once and its claim is never cleared. SKIP LOCKED lets two
// claims race without both taking one draft.
func (s *PGStore) ClaimDraft(ctx context.Context, pluginID int64) (Claim, bool, error) {
	if err := s.sweep(ctx); err != nil {
		return Claim{}, false, err
	}
	// An outbound draft whose binding broke is withdrawn and the next one
	// tried; a bounded number per call, so one claim cannot spin.
	for range maxClaimTries {
		c, found, retry, err := s.claimOne(ctx, pluginID)
		if err != nil || found || !retry {
			return c, found, err
		}
	}
	return Claim{}, false, nil
}

// maxClaimTries bounds how many broken outbound drafts one claim withdraws
// before it answers "nothing".
const maxClaimTries = 5

// claimOne is one attempt of ClaimDraft. retry: it withdrew an outbound
// draft whose body or media no longer hash to what was approved.
//
// 🔴 THE BINDING IS RE-CHECKED UNDER THE ROW LOCK, BEFORE THE LEASE (Draft.
// BindingHolds): the body is immutable and the media cannot change once
// approved (0121's triggers), so this fires only if something got past both
// — and then the owner's approval no longer describes what would be sent, so
// nothing is handed out and the approval is withdrawn, audited.
func (s *PGStore) claimOne(ctx context.Context, pluginID int64) (c Claim, found, retry bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var ext string
		var refs []MessageRef
		var target, mark string
		var lr listingRead
		d, err := scanDraftWith(tx.QueryRow(ctx, `
			SELECT `+prefixed("d", draftCols)+`, coalesce(m.external_id, ''), m.refs, `+draftWriter+contentEntrySelect+`
			  FROM plugin_reply_drafts d
			  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id`+contentEntryJoin+`
			 WHERE coalesce(m.plugin_id, d.plugin_id) = $1 AND d.status = 'approved' AND d.claimed_at IS NULL
			   AND d.expires_at > now() AND NOT coalesce(m.no_reply, false)
			   AND (d.not_before IS NULL OR d.not_before <= now())
			 ORDER BY d.approved_at, d.id
			 LIMIT 1
			   FOR UPDATE OF d SKIP LOCKED`, pluginID), append([]any{&ext, &refs, &target, &mark}, lr.dest()...)...)
		d = withContentEntry(d, lr.ceID, lr.ceKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if d.IsOutbound() && d.Officer != nil && s.officers == nil {
			// 🔴 FAIL CLOSED: no officer link, no read of its mode — nothing
			// of an officer's is handed out.
			return ErrOfficerUnavailable
		}
		if d.IsOutbound() && d.Officer != nil {
			// 🔴 THE OFFICER'S MODE IS RE-CHECKED AT THE CLAIM: an officer put
			// back in shadow mode after this draft was approved sends
			// nothing — the draft is held as DraftShadow (what it would have
			// sent), never handed out, and its item settled quietly.
			shadow, err := s.officers.ShadowTx(ctx, tx, d.OwnerID, *d.Officer)
			if err != nil {
				return err
			}
			if shadow {
				held, err := scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET status = 'shadow', finished_at = now(), detail = $2
					WHERE id = $1 RETURNING `+draftCols, d.ID, ShadowHeldDetail))
				if err != nil {
					return err
				}
				retry = true
				if err := audit(ctx, tx, "plugin.draft.shadowed", DraftObject(d.ID), map[string]any{"plugin_id": pluginID, "officer": *d.Officer}); err != nil {
					return err
				}
				return s.outboundEnded(ctx, tx, []Draft{held}, OutboundShadowed)
			}
		}
		if d.IsOutbound() && d.ContactID != nil {
			// 🔴 THE PERSON IS RE-CHECKED AT THE CLAIM (outreach.go): one who
			// said "stop", blocked the owner or was marked since the approval
			// is never reached — the draft is withdrawn, not handed out.
			why, err := s.contactBlockedTx(ctx, tx, d)
			if err != nil {
				return err
			}
			if why != "" {
				withdrawn, err := scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET status = 'rejected', decided_at = now(), approved_at = NULL,
					approved_body_sha256 = NULL, approved_media_sha256 = NULL, detail = $2 WHERE id = $1 RETURNING `+draftCols, d.ID, ContactBlockedDetail(why)))
				if err != nil {
					return err
				}
				retry = true
				if err := audit(ctx, tx, "plugin.draft.contact_blocked", DraftObject(d.ID), map[string]any{"plugin_id": pluginID, "why": why}); err != nil {
					return err
				}
				return s.outboundEnded(ctx, tx, []Draft{withdrawn}, OutboundContactBlocked)
			}
		}
		if d.IsOutbound() && !d.BindingHolds() {
			withdrawn, err := scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET status = 'rejected', decided_at = now(), approved_at = NULL,
				approved_body_sha256 = NULL, approved_media_sha256 = NULL, detail = $2 WHERE id = $1 RETURNING `+draftCols, d.ID, BindingBrokenDetail))
			if err != nil {
				return err
			}
			retry = true
			if err := audit(ctx, tx, "plugin.draft.binding_broken", DraftObject(d.ID), map[string]any{"plugin_id": pluginID, "why": BindingBrokenDetail}); err != nil {
				return err
			}
			// Its officer's item is settled with it (outboundEnded).
			return s.outboundEnded(ctx, tx, []Draft{withdrawn}, OutboundBindingBroken)
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_reply_drafts
			SET claimed_at = now(), lease_until = now() + make_interval(secs => $2) WHERE id = $1`,
			d.ID, LeaseDuration.Seconds()); err != nil {
			return err
		}
		c = Claim{DraftID: d.ID, MessageExternalID: ext, Body: d.Body, ApprovedAt: d.ApprovedAt.UTC(), Kind: DraftKindReply,
			ReplyTo: ReplyToRef(refs), AgentCode: writerCode(d, target, mark)}
		if d.IsOutbound() {
			c.Kind, c.BodySHA256, c.OutboundFields, c.Media = DraftKindOutbound, *d.ApprovedBodySHA256, outboundFieldsOf(d), claimMediaOf(d)
			c.OutboundFields.Origin, c.OutboundFields.Approval = lr.origin(), lr.claimApproval()
		}
		found = true
		return audit(ctx, tx, "plugin.draft.claimed", DraftObject(d.ID), map[string]any{"plugin_id": pluginID})
	})
	if err != nil {
		return Claim{}, false, false, err
	}
	return c, found, retry, nil
}

// RenewDraft extends plugin pluginID's lease on a draft IT claimed: to
// LeaseDuration from now, but never past claimed_at + MaxLeaseTotal. For a
// plugin whose send legitimately takes longer than one lease (a post through
// a browser), so a slow success is not swept unconfirmed under it.
//
// 🔴 ONLY A LIVE LEASE IS RENEWED, under the draft's row lock: a lapsed one
// is unconfirmed — the at-most-once rule (file header) — whether or not the
// sweep has said so yet, and renewing it would revive a claim muster has
// given up on (ErrLeaseLapsed, also once the sweep has made it
// unconfirmed). Refused: another plugin's draft or none
// (ErrNotFound); one not claimed, or already settled (ErrDraftState); one
// whose lease already runs to the bound (ErrLeaseAtMax). Audited.
func (s *PGStore) RenewDraft(ctx context.Context, pluginID, draftID int64) (Draft, error) {
	var d Draft
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := scanDraft(tx.QueryRow(ctx, `SELECT `+prefixed("d", draftCols)+`
			  FROM plugin_reply_drafts d
			  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id
			 WHERE d.id = $1 AND coalesce(m.plugin_id, d.plugin_id) = $2
			   FOR UPDATE OF d`, draftID, pluginID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d = cur
		if cur.Status == DraftUnconfirmed {
			// Lapsed and already swept: the same answer as lapsed and not yet.
			return ErrLeaseLapsed
		}
		if cur.Status != DraftApproved || cur.ClaimedAt == nil || cur.LeaseUntil == nil {
			return ErrDraftState
		}
		// clock_timestamp(), not now(): the transaction's start time would let
		// a renewal that waited on the row lock past lease_until revive it.
		var lapsed, atMax bool
		if err := tx.QueryRow(ctx, `SELECT lease_until <= clock_timestamp(), lease_until >= claimed_at + make_interval(secs => $2)
			FROM plugin_reply_drafts WHERE id = $1`, draftID, MaxLeaseTotal.Seconds()).Scan(&lapsed, &atMax); err != nil {
			return err
		}
		switch {
		case lapsed:
			return ErrLeaseLapsed
		case atMax:
			return ErrLeaseAtMax
		}
		if d, err = scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts
			SET lease_until = least(clock_timestamp() + make_interval(secs => $2), claimed_at + make_interval(secs => $3))
			WHERE id = $1 RETURNING `+draftCols, draftID, LeaseDuration.Seconds(), MaxLeaseTotal.Seconds())); err != nil {
			return err
		}
		return audit(ctx, tx, "plugin.draft.renewed", DraftObject(draftID), map[string]any{"plugin_id": pluginID, "lease_until": d.LeaseUntil})
	})
	return d, err
}

// BindingBrokenDetail is an outbound draft's detail when the claim withdrew
// it (claimOne).
const BindingBrokenDetail = "the body or media changed after approval"

// scanDraftWith scans draftCols then extra destinations.
func scanDraftWith(row pgx.Row, extra ...any) (Draft, error) {
	var d Draft
	var st string
	err := row.Scan(append(draftDest(&d, &st), extra...)...)
	d.Status = DraftStatus(st)
	return d, err
}

// FinishDraft records plugin pluginID's result for a draft IT claimed: sent when
// r.OK, failed otherwise. The same result again answers the stored draft
// unchanged (fresh false); the other result is ErrResultConflict. A draft of
// another plugin is ErrNotFound; one never claimed is ErrDraftState.
//
// 🔴 A "FAILED" ENDS THE DRAFT'S SESSION ROUTE send_failed, IN THE SAME
// TRANSACTION (refuseRouteDraftTx): the route stops reading as relayed, and it
// owes a hand-back — to the session that wrote the reply, to redraft it, or
// past MaxRouteRedrafts to the chief. A draft the chief filed itself has no
// route; internal/api tells the chief and the owner.
//
// A result arriving after the lease lapsed (the draft is `unconfirmed`) is still
// recorded: it is exactly the fact the owner would otherwise have to find out
// upstream.
//
// 🔴 A "SENT" SUPERSEDES EVERY OTHER UNDECIDED OR UNCLAIMED REPLY TO THE SAME
// MESSAGE, IN THE SAME TRANSACTION. The sender has the reply now, so another draft
// of that message must not go too: every OTHER draft of it that is pending, or
// approved and not yet claimed, becomes `superseded` (audited, naming the sent
// draft). This is the MESSAGE-scoped rule, not a per-draft chain: it is what
// closes the case where a draft's lease lapses (unconfirmed), the chief files a
// new draft for the message, the owner approves it — and the first is then
// reported sent after all. A claimed sibling is left alone (its plugin may be
// sending it; its own result will settle it), and a "failed" supersedes nothing.
func (s *PGStore) FinishDraft(ctx context.Context, pluginID, draftID int64, r DraftResult) (Draft, bool, error) {
	if err := r.Validate(); err != nil {
		return Draft{}, false, err
	}
	fresh := false
	want := DraftFailed
	if r.OK {
		want = DraftSent
	}
	var d Draft
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// 🔴 THE MESSAGE ROW FIRST, the lock order every draft write takes
		// (lockMessage): a result and a filing, approval or withdrawal of the same
		// message's drafts are serialised rather than deadlocking, and the
		// supersede below sees every sibling committed before it.
		var messageID *int64
		err := tx.QueryRow(ctx, `SELECT d.message_id FROM plugin_reply_drafts d
			  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id
			 WHERE d.id = $1 AND coalesce(m.plugin_id, d.plugin_id) = $2`, draftID, pluginID).Scan(&messageID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if messageID != nil {
			if _, err := lockMessage(ctx, tx, *messageID, draftID); err != nil && !errors.Is(err, ErrReplyInFlight) {
				return err
			}
		}
		cur, err := scanDraft(tx.QueryRow(ctx, `SELECT `+prefixed("d", draftCols)+`
			  FROM plugin_reply_drafts d
			  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id
			 WHERE d.id = $1 AND coalesce(m.plugin_id, d.plugin_id) = $2
			   FOR UPDATE OF d`, draftID, pluginID))
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		d = cur
		switch {
		case cur.Status == DraftSent || cur.Status == DraftFailed:
			if cur.Status != want {
				return ErrResultConflict
			}
			return nil // the same result again: the stored draft is the answer
		case cur.ClaimedAt == nil:
			return ErrDraftState
		case cur.Status != DraftApproved && cur.Status != DraftUnconfirmed:
			return ErrDraftState
		}
		var late bool
		if err := tx.QueryRow(ctx, `SELECT lease_until <= now() FROM plugin_reply_drafts WHERE id = $1`, draftID).Scan(&late); err != nil {
			return err
		}
		if d, err = scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts
			SET status = $2, finished_at = now(), external_ref = $3, detail = $4, nothing_sent = $5, post_id = nullif($6, '')
			WHERE id = $1 RETURNING `+draftCols, draftID, string(want), r.ExternalRef, r.Detail, r.NothingSent, r.PostID)); err != nil {
			return err
		}
		detail := map[string]any{"plugin_id": pluginID, "external_ref": r.ExternalRef, "late": late || cur.Status == DraftUnconfirmed}
		if r.NothingSent {
			detail["nothing_sent"], detail["transient"] = true, r.Transient
		}
		if err := audit(ctx, tx, "plugin.draft."+string(want), DraftObject(draftID), detail); err != nil {
			return err
		}
		fresh = true
		if want == DraftFailed {
			if d.Refusal, err = refuseRouteDraftTx(ctx, tx, d, r.Detail); err != nil {
				return err
			}
			// 🔴 THE AUTO RETRY (RETRY CHAINS): only an OUTBOUND draft, only
			// when the plugin asserted nothing was sent AND the cause is
			// transient, and only a result within its lease — a late one's
			// draft was already given up on as unconfirmed.
			// At most MaxAutoAttempts automatic attempts per budget.
			if d.IsOutbound() && r.NothingSent && r.Transient && !late && cur.Status == DraftApproved {
				if n := d.autoAttempts(); n >= MaxAutoAttempts {
					d.Retry = RetryDecision{Exhausted: true}
				} else {
					d.Retry, _ = s.fileRetryTx(ctx, tx, d, RetryBackoff(n), false, retryAuto)
				}
			}
			return nil
		}
		if d.IsOutbound() {
			// A content entry's post: its reference, on the entry
			// (content_sets.go), for the officer's Content tab.
			if err := contentSentTx(ctx, tx, d, r.ExternalRef); err != nil {
				return err
			}
		}
		if d.IsOutbound() && d.ContactID != nil && s.officers != nil {
			// The person was reached: an outreach event on them, in this
			// transaction (outreach.go), so the guards see it at once.
			if err := s.officers.OutreachSentTx(ctx, tx, d); err != nil {
				return err
			}
		}
		// 🔴 THE MESSAGE-SCOPED SUPERSEDE (see the doc comment). Lock order: the
		// message (above), this row, then its siblings in id order. This row is
		// `sent` by now, so the status filter already excludes it.
		if want == DraftSent && !cur.IsOutbound() {
			rows, err := tx.Query(ctx, `UPDATE plugin_reply_drafts SET status = 'superseded', decided_at = now()
				WHERE id IN (SELECT id FROM plugin_reply_drafts
				              WHERE message_id = $1
				                AND (status = 'pending' OR (status = 'approved' AND claimed_at IS NULL))
				              ORDER BY id FOR UPDATE)
				RETURNING id`, cur.MessageID)
			if err != nil {
				return err
			}
			ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
			if err != nil {
				return err
			}
			for _, id := range ids {
				if err := audit(ctx, tx, "plugin.draft.superseded", DraftObject(id), map[string]any{
					"why": "another reply to the same message was reported sent", "sent_draft_id": draftID}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return d, fresh && err == nil, err
}

// MaxRouteRedrafts is how many times one message's refused routed reply goes
// back to the session that wrote it to be written again (refuseRouteDraftTx):
// the refusal after that many goes to the chief instead, so a reply that keeps
// being refused cannot loop between the session and the plugin.
const MaxRouteRedrafts = 2

// MaxRefusalRunes bounds a plugin's refusal as muster repeats it on one line
// (RefusalText): in a push, a hand-back, a note to the chief, a routed paste.
const MaxRefusalRunes = 300

// RefusalText is a plugin's refusal detail as muster repeats it on one line:
// sanitised (fence.Sanitize — it may carry an upstream's words) and cut to
// MaxRefusalRunes, or muster's own words when the plugin gave none.
func RefusalText(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return "the plugin gave no reason"
	}
	return fence.Cut(fence.Sanitize(detail), MaxRefusalRunes)
}

// RouteSendFailedHandBack is the hand-back a send_failed route owes: why its
// reply (draft draftID) is back.
func RouteSendFailedHandBack(draftID int64, detail string) string {
	return "its reply (draft " + strconv.FormatInt(draftID, 10) + ") was not sent: the plugin refused it, saying «" +
		RefusalText(detail) + "»"
}

// rowQuerier is what OtherReplyOut reads with: a transaction or the pool.
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// OtherReplyOut reports whether a reply to message messageID other than draft
// draftID was SENT, or is approved and in flight (unclaimed, or claimed within
// its lease: lockMessage's in-flight rule). THE ONE PREDICATE for "the sender
// has, or is getting, another answer": refuseRouteDraftTx reads it, and its
// decision (Draft.Refusal) is what internal/api acts on.
func OtherReplyOut(ctx context.Context, q rowQuerier, messageID, draftID int64) (bool, error) {
	var out bool
	err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_reply_drafts
		WHERE message_id = $1 AND id <> $2
		  AND (status = 'sent' OR (status = 'approved' AND (claimed_at IS NULL OR lease_until > now()))))`,
		messageID, draftID).Scan(&out)
	return out, err
}

// DraftCheckWait is how long a draft awaits its plugin's check before it
// LAPSES (LapseDraftCheck): it then becomes an ordinary pending draft the
// owner may approve, and the owner is asked, told the plugin did not check
// it — so a plugin that stops checking never leaves a reply to expire unseen.
const DraftCheckWait = time.Hour

// DueDraftCheck is a draft whose check is past DraftCheckWait, and whose.
type DueDraftCheck struct{ ID, OwnerID int64 }

// DraftChecksDue is EVERY owner's drafts awaiting a check past
// DraftCheckWait (system scope; ids and owners only): each is then lapsed AS
// ITS OWNER (LapseDraftCheck), by internal/api's attention sweep.
func (s *PGStore) DraftChecksDue(ctx context.Context) ([]DueDraftCheck, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT id, owner_id FROM plugin_reply_drafts
		WHERE status = 'pending' AND check_state = 'awaiting' AND expires_at > now()
		  AND check_due_at <= now() ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (DueDraftCheck, error) {
		var d DueDraftCheck
		err := r.Scan(&d.ID, &d.OwnerID)
		return d, err
	})
}

// LapseDraftCheck ends draft id's wait for its plugin's check when it is still
// awaiting one past DraftCheckWait: check_state becomes CheckLapsed, and the
// draft is an ordinary pending draft the owner may approve. lapsed is false —
// and nothing changes — otherwise (a verdict came, it left pending, it is not
// yet due). A verdict after a lapse is ErrDraftState (CheckDraft): the owner
// decides it now.
func (s *PGStore) LapseDraftCheck(ctx context.Context, id int64) (Draft, bool, error) {
	var d Draft
	lapsed := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockedDraft(ctx, tx, id)
		if err != nil && !errors.Is(err, ErrReplyInFlight) {
			return err
		}
		d = cur
		var due bool
		if err := tx.QueryRow(ctx, `SELECT coalesce(check_due_at <= now(), false) AND expires_at > now()
			FROM plugin_reply_drafts WHERE id = $1`, id).Scan(&due); err != nil {
			return err
		}
		if !cur.AwaitingCheck() || !due {
			return nil
		}
		if d, err = scanDraft(tx.QueryRow(ctx, `UPDATE plugin_reply_drafts SET check_state = 'lapsed', checked_at = now()
			WHERE id = $1 RETURNING `+draftCols, id)); err != nil {
			return err
		}
		lapsed = true
		return audit(ctx, tx, "plugin.draft.check_lapsed", DraftObject(id), map[string]any{
			"why": "the plugin did not check it within " + DraftCheckWait.String()})
	})
	return d, lapsed, err
}

// refuseRouteDraftTx is the route half of a refused draft d (FinishDraft's
// "failed", CheckDraft's "refused"), in the caller's transaction, which holds
// d's message and then d (the lock order every draft write takes; the route
// comes last). When d is the reply of a session route still relayed or
// fallback, that route ends send_failed, owing a hand-back, and is marked
// redraft — the hand-back goes back to its SESSION, with the plugin's reason —
// while fewer than MaxRouteRedrafts of the message's routes ended send_failed
// before it (and it went to a mirrored session, for a chief that still
// exists). A draft with no route, or whose route moved on, changes nothing here.
func refuseRouteDraftTx(ctx context.Context, tx pgx.Tx, d Draft, detail string) (RefusalOutcome, error) {
	if d.IsOutbound() {
		// No message, no route, no sibling reply: its officer is told.
		return RefusalOutbound, nil
	}
	// 🔴 ANOTHER REPLY TO THE MESSAGE WENT OUT, OR IS ON ITS WAY: the sender
	// has (or is getting) an answer, so this refusal is recorded on the draft
	// only. A route is left as it is — no send_failed, no hand-back — or a
	// redraft would tell the session "the sender has no answer yet" and its new
	// reply could reach the sender as a second one (an auto-approved relay).
	// The case: this draft's lease lapsed (unconfirmed), another was sent, and
	// this one's failure arrived late.
	if out, err := OtherReplyOut(ctx, tx, d.MessageID, d.ID); err != nil || out {
		return RefusalAnsweredElsewhere, err
	}
	if d.RouteID == nil {
		return RefusalNoRoute, nil
	}
	cur, err := lockRoute(ctx, tx, *d.RouteID)
	if errors.Is(err, ErrRouteNotFound) {
		return RefusalNoRoute, nil
	}
	if err != nil {
		return RefusalNone, err
	}
	if cur.DraftID == nil || *cur.DraftID != d.ID || (cur.State != RouteRelayed && cur.State != RouteFallback) {
		return RefusalNoRoute, nil
	}
	var before int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM session_routes WHERE plugin_message_id = $1 AND state = 'send_failed'`,
		cur.MessageID).Scan(&before); err != nil {
		return RefusalNone, err
	}
	redraft := before < MaxRouteRedrafts && cur.TargetKind == RouteTargetMirror && cur.AgentID != nil
	if _, err := tx.Exec(ctx, `UPDATE session_routes SET state = 'send_failed', error = $2, handback = $3, redraft = $4
		WHERE route_id = $1`, cur.RouteID, clampRouteError(RefusalText(detail)), clampHandBack(RouteSendFailedHandBack(d.ID, detail)),
		redraft); err != nil {
		return RefusalNone, err
	}
	out := RefusalRouteToChief
	if redraft {
		out = RefusalRedraft
	}
	return out, audit(ctx, tx, "session_route.send_failed", RouteObject(cur.RouteID), map[string]any{
		"from": string(cur.State), "draft_id": d.ID, "redraft": redraft, "refusals": before + 1})
}

// AwaitingCheck is one draft a plugin with CapDraftChecks is asked to check
// (DraftsAwaitingCheck): the identity a claim hands out, and the text; an
// outbound one also what the claim will say it does (OutboundFields).
type AwaitingCheck struct {
	DraftID           int64     `json:"draft_id"`
	MessageExternalID string    `json:"message_external_id"`
	Body              string    `json:"body"`
	CreatedAt         time.Time `json:"created_at"`
	// ReplyTo and AgentCode are Claim's.
	ReplyTo   string `json:"reply_to,omitempty"`
	AgentCode string `json:"agent_code,omitempty"`
	// Kind is DraftKindReply or DraftKindOutbound; only an outbound entry
	// carries the fields below (AwaitingCheck.MarshalJSON).
	Kind string `json:"kind"`
	OutboundFields
	Media []CheckMedia `json:"media"`
}

// MarshalJSON is the checks listing's wire form (docs/plugins.md): an
// outbound entry carries its media and the same OutboundFields its claim will.
func (a AwaitingCheck) MarshalJSON() ([]byte, error) {
	out := map[string]any{"draft_id": a.DraftID, "message_external_id": a.MessageExternalID, "body": a.Body,
		"created_at": a.CreatedAt, "kind": a.Kind}
	putReply(out, a.ReplyTo, a.AgentCode)
	if a.Kind == DraftKindOutbound {
		out["media"] = a.Media
		a.OutboundFields.put(out)
	}
	return json.Marshal(out)
}

// MaxChecksListed bounds one GET /plugin/v1/drafts/checks.
const MaxChecksListed = 20

// DraftsAwaitingCheck is plugin pluginID's pending, unexpired drafts awaiting
// its verdict (Draft.AwaitingCheck), oldest first, at most limit. Reading one
// leases nothing: a check sends nothing, so checking a draft twice is
// harmless, and the first verdict recorded is the one kept (CheckDraft).
func (s *PGStore) DraftsAwaitingCheck(ctx context.Context, pluginID int64, limit int) ([]AwaitingCheck, error) {
	if limit <= 0 || limit > MaxChecksListed {
		limit = MaxChecksListed
	}
	if err := s.sweep(ctx); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("d", draftCols)+`, coalesce(m.external_id, ''), m.refs, `+draftWriter+contentEntrySelect+`
		  FROM plugin_reply_drafts d
		  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id`+contentEntryJoin+`
		 WHERE coalesce(m.plugin_id, d.plugin_id) = $1 AND d.status = 'pending' AND d.check_state = 'awaiting' AND d.expires_at > now()
		 ORDER BY d.id LIMIT $2`, pluginID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (AwaitingCheck, error) {
		var ext, target, mark string
		var refs []MessageRef
		var lr listingRead
		d, err := scanDraftWith(r, append([]any{&ext, &refs, &target, &mark}, lr.dest()...)...)
		d = withContentEntry(d, lr.ceID, lr.ceKey)
		a := AwaitingCheck{DraftID: d.ID, MessageExternalID: ext, Body: d.Body, CreatedAt: d.CreatedAt.UTC(), Kind: DraftKindReply,
			ReplyTo: ReplyToRef(refs), AgentCode: writerCode(d, target, mark)}
		if d.IsOutbound() {
			a.Kind, a.OutboundFields, a.Media = DraftKindOutbound, outboundFieldsOf(d), checkMediaOf(d)
			// nothing is approved before its check (DecideDraft refuses it;
			// a content set approves only at a sendable verdict)
			a.OutboundFields.Origin, a.OutboundFields.Approval = lr.origin(), ApprovalPending
		}
		return a, err
	})
}

// DraftCheck is a plugin's verdict on a draft awaiting its check.
type DraftCheck struct {
	Sendable bool
	Detail   string
}

// CheckDraft records plugin pluginID's verdict on draft draftID, a draft of
// one of ITS messages awaiting the check (Draft.AwaitingCheck): sendable
// leaves it pending for the owner to decide; refused rejects it — it can never
// be approved — with the plugin's reason as its detail, and ends its session
// route send_failed (refuseRouteDraftTx), as a failed send does. The same
// verdict again answers the stored draft (fresh false); the other is
// ErrCheckConflict. A draft of another plugin is ErrNotFound; one not awaiting
// a check (none was asked, or it left pending first — superseded, expired,
// rejected by the owner) is ErrDraftState.
func (s *PGStore) CheckDraft(ctx context.Context, pluginID, draftID int64, v DraftCheck) (Draft, bool, error) {
	if err := (DraftResult{Detail: v.Detail}).Validate(); err != nil {
		return Draft{}, false, err
	}
	if err := s.sweep(ctx); err != nil {
		return Draft{}, false, err
	}
	want := CheckRefused
	if v.Sendable {
		want = CheckSendable
	}
	var d Draft
	fresh := false
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var mine bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_reply_drafts d
			  LEFT JOIN plugin_messages m ON m.id = d.message_id AND m.owner_id = d.owner_id
			 WHERE d.id = $1 AND coalesce(m.plugin_id, d.plugin_id) = $2)`, draftID, pluginID).Scan(&mine); err != nil {
			return err
		}
		if !mine {
			return ErrNotFound
		}
		// The message first, then the draft (lockedDraft's order, every draft
		// write's).
		cur, err := lockedDraft(ctx, tx, draftID)
		if err != nil && !errors.Is(err, ErrReplyInFlight) {
			return err
		}
		d = cur
		switch {
		case cur.CheckState == CheckSendable || cur.CheckState == CheckRefused:
			if cur.CheckState != want {
				return ErrCheckConflict
			}
			return nil // the same verdict again: the stored draft is the answer
		case !cur.AwaitingCheck():
			return ErrDraftState
		}
		if v.Sendable && cur.IsOutbound() {
			// 🔴 THE OWNER IS NEVER ASKED TO APPROVE A POST WHOSE MEDIA MUSTER
			// HAS NOT SEEN (outbound.go): sendable waits for every ref's bytes.
			if missing := cur.MissingMedia(); len(missing) > 0 {
				return MissingMediaError{Missing: missing}
			}
		}
		action, q, args := "plugin.draft.checked", `UPDATE plugin_reply_drafts SET check_state = 'sendable', checked_at = now()
			WHERE id = $1 RETURNING `+draftCols, []any{draftID}
		if !v.Sendable {
			action, q, args = "plugin.draft.check_refused", `UPDATE plugin_reply_drafts SET check_state = 'refused', checked_at = now(),
				status = 'rejected', decided_at = now(), detail = $2 WHERE id = $1 RETURNING `+draftCols, []any{draftID, v.Detail}
		}
		if d, err = scanDraft(tx.QueryRow(ctx, q, args...)); err != nil {
			return err
		}
		if err := audit(ctx, tx, action, DraftObject(draftID), map[string]any{"plugin_id": pluginID, "sendable": v.Sendable}); err != nil {
			return err
		}
		fresh = true
		if v.Sendable && (d.ContentEntryID != nil || d.ContentTemplateID != nil) {
			// 🔴 A DRAFT FILED FOR A CONTENT ENTRY (content_sets.go), OR FROM A
			// CONTENT TEMPLATE (content_templates.go): approved
			// with no click only if every rule holds, in this transaction —
			// in a savepoint, so a failure of any part leaves the verdict
			// written and the draft an ordinary pending one for its owner.
			sp, err := tx.Begin(ctx)
			if err != nil {
				return err
			}
			got, why, aerr := s.autoApproveContentTx(ctx, sp, d)
			switch {
			case aerr != nil:
				_ = sp.Rollback(ctx)
				d.ContentRefusal = "the content set's rules could not be read: " + aerr.Error()
			case why != "":
				_ = sp.Rollback(ctx)
				d.ContentRefusal = why
			default:
				if err := sp.Commit(ctx); err != nil {
					return err
				}
				d = got
			}
		}
		if !v.Sendable {
			d.Refusal, err = refuseRouteDraftTx(ctx, tx, d, v.Detail)
			return err
		}
		return nil
	})
	return d, fresh && err == nil, err
}

// QueuedForOwner is ownerID's undelivered messages across the owner's LIVE
// plugins, oldest first, at most limit — what the claim route retries — less
// any a mail resume holds (resumeHolds: the resume delivers it itself).
func (s *PGStore) QueuedForOwner(ctx context.Context, ownerID int64, limit int) ([]Message, error) {
	if limit <= 0 || ownerID <= 0 {
		return []Message{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("m", messageCols)+`
		  FROM plugin_messages m JOIN plugins p ON p.id = m.plugin_id
		 WHERE m.owner_id = $1 AND m.status = 'queued' AND p.revoked_at IS NULL AND NOT `+resumeHolds+`
		 ORDER BY m.id LIMIT $2`, ownerID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Message{}
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// QueuedCounts is how many undelivered messages each of the principal's plugins
// has, by plugin id (a plugin with none is absent).
func (s *PGStore) QueuedCounts(ctx context.Context) (map[int64]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT plugin_id, count(*) FROM plugin_messages WHERE status = 'queued' GROUP BY plugin_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// PendingDraft is a pending draft's identity and deadline: what the attention
// queue needs to withdraw its notification when it expires unseen.
type PendingDraft struct {
	ID, OwnerID, MessageID int64
	ExpiresAt              time.Time
}

// PendingDrafts is EVERY owner's pending drafts (system scope): read once by
// the attention sweep when a process starts, so a draft notified before a
// restart still has its notification withdrawn when it expires. Ids, owners
// and deadlines only — no body is read.
func (s *PGStore) PendingDrafts(ctx context.Context) ([]PendingDraft, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT id, owner_id, coalesce(message_id, 0), expires_at FROM plugin_reply_drafts WHERE status = 'pending'`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (PendingDraft, error) {
		var d PendingDraft
		err := r.Scan(&d.ID, &d.OwnerID, &d.MessageID, &d.ExpiresAt)
		return d, err
	})
}

// PendingOwnedBy is owner's pending drafts, oldest first, read AS ctx's
// principal (row-level security applies: the caller acts as owner). The team
// withdrawal sweep (internal/api team_withdraw.go) reads it to close, on a
// departing member's devices, the notification of each of a team's drafts
// and outreach batches still awaiting a decision.
func (s *PGStore) PendingOwnedBy(ctx context.Context, owner int64) ([]Draft, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts WHERE owner_id = $1 AND status = 'pending' ORDER BY id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Draft
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// cutRunes keeps at most n runes of s.
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
