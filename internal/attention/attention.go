// Package attention is the ATTENTION QUEUE's explicit asks (migration 0025): a
// question an agent — a dispatched agent or a mirrored Claude Code session —
// puts to its owner, and the owner's answer.
//
// The attention VIEW (internal/api) is wider: it also lists mirrored sessions
// waiting on the person and reply drafts awaiting approval. Those are derived
// live from the state that owns them; only the explicit asks are stored, here.
//
// 🔴 THE STORE HAS TWO HALVES AND THEY RUN UNDER DIFFERENT PRINCIPALS. Ask,
// Get, Open, Answer, AnswerFromSession and Cancel run under the CALLER's principal: attention_asks
// is under FORCE row-level security, so a request sees, asks into and answers
// only its own user's rows, and the owner of a new row is the principal's user
// (owner_id's default), never a parameter. ExpireDue runs under the
// system scope (sys): the sweep moves every owner's lapsed asks and hands each
// back with its owner, so the caller can notify that owner and no other. The
// delivery sweep's two (DueDeliveries, RecoverDeliveries) are the same shape:
// every owner's rows, each handed back with its owner, so the caller delivers
// under THAT owner's principal.
//
// 🔴 AN ANSWER TO AN AGENT IS DELIVERED (migration 0031). Answer queues the
// delivery in the same statement; the caller (internal/api) pushes it into the
// asker's session as a turn exactly once, unless the asker read it with
// attention_wait first (MarkWaited) — see the Delivery states.
//
// 🔴 AN ASK LEAVES "open" ONCE. Answer, Cancel and ExpireDue are each one
// UPDATE conditional on status = 'open' (and, for an answer or a cancel, on the
// ask not having lapsed), so a concurrent answer and cancel cannot both land:
// the loser reads ErrNotOpen and the row as the winner left it.
package attention

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/users"
)

// Status is where an ask is.
type Status string

const (
	Open      Status = "open"
	Answered  Status = "answered"
	Cancelled Status = "cancelled"
	Expired   Status = "expired"
	// AnsweredInSession: the operator wrote to the asker directly — a message
	// into the mirrored session's window, or to the dispatched agent's chat —
	// after the ask was raised (AnswerInSession, migration 0026). The message is
	// the answer.
	AnsweredInSession Status = "answered_in_session"
)

// ByOperator is who answers an ask: the operator — on the attention view, or
// (migration 0034) through one of their own mirrored Claude Code sessions'
// attention_answer. No dispatched agent answers one — not even the chief —
// except a question a mirrored session addressed TO the chief (ByChief).
const ByOperator = "operator"

// ByChief is answered_by for the chief's answer to a question a mirrored
// session put to it with chief_ask (New.ToChief, migration 0050): the only ask
// an agent answers (AnswerByChief).
const ByChief = "chief"

// ViaMCP is answered_via for an answer given through attention_answer, from a
// mirrored session (migration 0034). An answer given on the attention view has
// no answered_via.
const ViaMCP = "mcp"

// AnswerSource is where the operator gave an answer when it was NOT the
// attention view: Via (ViaMCP) and the mirrored session it came from (Host, the
// session's mirror host; Session, its Claude session id). The zero value is the
// view.
type AnswerSource struct {
	Via     string
	Host    string
	Session string
}

// The owner's own doors (migration 0092), stamped by Answer from the answering
// principal: the Attention view in a signed-in browser session, and the owner's
// paired phone. NULL (the zero AnswerSource) is an answer recorded before 0092,
// one settled in session, or one whose principal was neither — and no binding
// reads that as an owner's door.
const (
	ViaBrowser = "browser"
	ViaDevice  = "device"
)

// ViaSession reports whether src names a mirrored session (an MCP answer).
func (src AnswerSource) ViaSession() bool { return src.Via == ViaMCP }

// OwnerDoor reports whether src is one of the owner's own doors — their
// browser or their phone (0092) — the doors IsOwnerDoor admits for a
// release, read back from the row. An MCP answer, an unrecorded door and an
// answer settled in session are not.
func (src AnswerSource) OwnerDoor() bool { return src.Via == ViaBrowser || src.Via == ViaDevice }

// answerVia is the door ctx's principal answers through (0092): ViaBrowser for
// a signed-in browser session, ViaDevice for the owner's paired phone, "" for
// anything else. THE one mapping from a principal to a recorded door.
func answerVia(ctx context.Context) string {
	p, ok := authz.From(ctx)
	if !ok || p.All() || p.UserID <= 0 {
		return ""
	}
	switch p.Via {
	case authz.ViaSession:
		return ViaBrowser
	case authz.ViaDevice:
		return ViaDevice
	}
	return ""
}

// IsOwnerDoor reports whether ctx is owner answering through one of their own
// doors — a signed-in browser session or their paired phone (answerVia) — and
// nobody else. THE predicate a binding to the owner's own tap uses (a
// release); answerSQL holds an owner card to the same doors.
func IsOwnerDoor(ctx context.Context, owner int64) bool {
	p, ok := authz.From(ctx)
	return ok && owner > 0 && p.UserID == owner && answerVia(ctx) != ""
}

// String is "<host>/<session>", "" for the view.
func (src AnswerSource) String() string {
	if !src.ViaSession() {
		return ""
	}
	return src.Host + "/" + src.Session
}

// The bounds, each also a CHECK in 0025.
const (
	MaxQuestionRunes = 4000
	MaxOptions       = 10
	MaxOptionRunes   = 200
	MaxAnswerRunes   = 8000
	MaxLabelRunes    = 200
	// MaxOpenPerOwner bounds one owner's open asks: an agent asking in a loop
	// would otherwise fill the view (and the owner's lock screen) without limit.
	MaxOpenPerOwner = 50
	// MaxOpenPerChief bounds a CHIEF's own open asks (New.ChiefAskers): a
	// chief's asks stay open until answered on their card (internal/api
	// "Chief: never close"), so they are a pool of their own, never counted
	// toward MaxOpenPerOwner — a chief asking a lot can never refuse another
	// asker's question.
	MaxOpenPerChief = MaxOpenPerOwner
	// MaxOpenPerKey bounds one owner-asks key's open asks (New.APITokenID):
	// well under MaxOpenPerOwner, so a runaway job leaves room for the rest.
	MaxOpenPerKey = 5
	// DefaultTimeout is how long an ask waits for an answer when the asker
	// names no timeout; MinTimeout and MaxTimeout clamp one it does name.
	DefaultTimeout = 24 * time.Hour
	MinTimeout     = time.Minute
	MaxTimeout     = 7 * 24 * time.Hour
)

var (
	// ErrInvalid: the ask or answer breaks a bound (its text says which).
	ErrInvalid = errors.New("attention: invalid")
	// ErrAnswerTooLong: an answer over MaxAnswerRunes (CleanAnswer), always
	// with ErrInvalid — the one refusal a form can name on its own, since a
	// dictated answer can run past the bound.
	// Its text is the refusal's own words, as every other bound's.
	ErrAnswerTooLong = fmt.Errorf("the answer is longer than %d characters", MaxAnswerRunes)
	// ErrNotFound: no such ask among the caller's.
	ErrNotFound = errors.New("attention: no such ask")
	// ErrNotOpen: the ask was already answered, cancelled or expired.
	ErrNotOpen = errors.New("attention: the ask is no longer open")
	// ErrSameHost: a mirrored session tried to answer an OPEN ask that a
	// mirrored session on its OWN host raised (AnswerFromSession).
	//
	// 🔴 THE HOST IS THE PRINCIPAL, NOT THE SESSION. muster knows a mirrored
	// caller's host from its token, but the session only from the pane the
	// caller names (X-Muster-Pane, set by the caller; the host's MCP secret is
	// readable by every session of its user), so one session can claim to be
	// a sibling pane. A per-session "not your own ask" rule would rest on that
	// claim; a per-host rule rests only on the token.
	ErrSameHost = errors.New("attention: a mirrored session cannot answer an ask raised by a session on its own host")
	// ErrTooManyForKey: the owner-asks key already has MaxOpenPerKey open
	// asks (migration 0226): one looping job cannot fill its owner's queue
	// and lock every other asker out with ErrTooMany.
	ErrTooManyForKey = fmt.Errorf("attention: this key already has %d open asks; cancel or wait for one", MaxOpenPerKey)
	// ErrTooManyForChief: this chief already has MaxOpenPerChief open asks.
	ErrTooManyForChief = fmt.Errorf("attention: you already have %d open asks waiting on your owner; wait for some to be answered", MaxOpenPerChief)
	// ErrTooMany: the owner already has MaxOpenPerOwner open asks.
	ErrTooMany = fmt.Errorf("attention: there are already %d open asks; wait for some to be answered", MaxOpenPerOwner)
	// ErrNotice: an answer to a notice (KindNotice). A notice points at a
	// session; it has nothing to answer, so nothing is recorded or relayed.
	ErrNotice = errors.New("attention: that is a notice, not a question: it has no answer (open its session, or dismiss it)")
)

// Kind is what an attention_asks row is (migration 0071).
type Kind string

const (
	// KindAsk is a question: it has an answer (or is dismissed or expires).
	// Every row before 0071 is one.
	KindAsk Kind = "ask"
	// KindNotice is a POINTER muster raised itself (today: a live chief nudge,
	// internal/api actAsk) at a session the owner may want to look at. It has
	// no options and no answer — never answered, only dismissed, withdrawn or
	// expired — and it does NOT count toward MaxOpenPerOwner.
	//
	// 🔴 NEVER ANSWERED, IN THREE PLACES: Clean refuses options on one; the
	// answer UPDATE (answerSQL) moves only kind = 'ask'; and 0071's CHECK
	// refuses an answer on a notice row whatever wrote it.
	KindNotice Kind = "notice"
)

// SystemAskerLabel is the label of an ask muster itself raised.
const SystemAskerLabel = "muster"

// Asker is who raised an ask: a dispatched agent (AgentID), a mirrored
// session (MirrorHost + MirrorSession: a Claude Code session id, or a mirrored
// opencode session's key, "opencode:<id>" — mirror.ValidMCPCaller), or muster
// itself (System: an ask nobody waits on, migration 0028). Exactly one is set.
type Asker struct {
	AgentID       int64
	MirrorHost    string
	MirrorSession string
	// System: muster itself raised the ask (no agent, no session).
	System bool
	// Label is the name the view shows beside the question.
	Label string
}

// Valid reports whether a is exactly one kind of asker with valid fields.
func (a Asker) Valid() error {
	mirrored := a.MirrorHost != "" || a.MirrorSession != ""
	switch {
	case a.AgentID > 0 && mirrored, a.System && (a.AgentID > 0 || mirrored):
		return fmt.Errorf("%w: an ask has one asker", ErrInvalid)
	case a.System, a.AgentID > 0:
	case mirrored:
		if err := mirror.ValidHost(a.MirrorHost); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		if !mirror.ValidMCPCaller(a.MirrorSession) {
			return fmt.Errorf("%w: not a mirrored session's id", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: an ask needs an asker", ErrInvalid)
	}
	return nil
}

// Same reports whether b is the same asker as a (the label aside).
func (a Asker) Same(b Asker) bool {
	return a.AgentID == b.AgentID && a.MirrorHost == b.MirrorHost && a.MirrorSession == b.MirrorSession
}

// Ask is one explicit ask.
type Ask struct {
	ID int64 `json:"id"`
	// Kind is KindAsk or KindNotice (migration 0071).
	Kind     Kind     `json:"kind,omitempty"`
	Owner    int64    `json:"-"`
	Asker    Asker    `json:"-"`
	Question string   `json:"question"`
	Options  []string `json:"options"`
	// Multi: the asker's options are CHECKBOXES — the owner may pick any
	// number — and a picked answer is the labels joined by OptionSep
	// (migration 0175). false (every row before 0175, and every ordinary ask)
	// is one option, one button. It is PAGE-ONLY: the phone's notification
	// answers with one chip (internal/push), whatever this says.
	Multi      bool      `json:"multi,omitempty"`
	Status     Status    `json:"status"`
	Answer     string    `json:"answer,omitempty"`
	AnsweredBy string    `json:"answered_by,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	ResolvedAt time.Time `json:"resolved_at,omitzero"`
	// Delivery is the answer's delivery to the asker (migration 0031), ""
	// when there is nothing to deliver; DeliveryDetail why it is waiting or
	// failed; DeliveredSession the chat session it went to (0 = none).
	Delivery         Delivery `json:"-"`
	DeliveryDetail   string   `json:"-"`
	DeliveryAttempts int      `json:"-"`
	DeliveredSession int64    `json:"-"`
	// DeliveryQueuedAt is when the delivery was last queued (the answer, or a
	// Retry); zero when there is none.
	DeliveryQueuedAt time.Time `json:"-"`
	// TaskID is the task the ask is about (migration 0032), 0 for none. Only
	// muster's own task path sets it (New.TaskID); an agent's attention_ask
	// never does.
	TaskID int64 `json:"task_id,omitempty"`
	// AnsweredVia is where the operator gave the answer when it was not the
	// attention view (migration 0034): the zero value for the view (and for
	// every answer recorded before 0034).
	AnsweredVia AnswerSource `json:"-"`
	// AnsweredByUser is the PERSON whose update answered the ask (migration
	// 0127's answered_by_user, stamped by the database from muster.uid, never
	// by the statement): on a team's ask, the member who answered it. 0 for an
	// ask that is not answered, or was answered before 0127.
	AnsweredByUser int64 `json:"-"`
	// ToChief: a mirrored session's question to its owner's chief (chief_ask,
	// migration 0050) — the chief may answer it (AnswerByChief), and the owner's
	// Attention queue does not list it.
	ToChief bool `json:"-"`
	// RouteID is a question's routed message (New.RouteID), "" for none.
	RouteID string `json:"-"`
	// Suggestions are the suggested replies generated for the ask while it was
	// open (migration 0057, SetSuggestions), at most MaxSuggestions; empty for
	// none.
	Suggestions []string `json:"-"`
	// OwnerCard: ask_owner's stored card (New.OwnerCard, migration 0092).
	OwnerCard bool `json:"-"`
	// AskedSession is the chat session key the chief asked an owner card in
	// (New.AskedSession), "" for unknown.
	AskedSession string `json:"-"`
	// SubjectKey is the session the chief's ask was raised about (New.SubjectKey,
	// migration 0103), "" for none.
	SubjectKey string `json:"-"`
	// Context is the officer item the ask is about (New.Context, migration
	// 0129), nil for none.
	Context *ItemContext `json:"-"`
	// Attachments are the files the asker attached (New.Attachments,
	// migration 0145), nil for none.
	Attachments []Attachment `json:"-"`
	// Why is why the ask is here (New.Why, migration 0145), nil for none.
	Why *AskWhy `json:"-"`
	// StepUp is a step-up confirmation card's parts (New.StepUp, migration
	// 0171), nil for every other ask and for a card filed before 0171.
	StepUp *StepUpCard `json:"-"`
	// Refs are the ask's references (New.Refs, migration 0206), nil for none.
	Refs []askref.Ref `json:"-"`
	// Headline is the asker's own one-line headline (New.Headline, migration
	// 0220), "" for none; HeadlineSummary muster's one-line summary of the
	// question, made by a model when the asker gave none (SetHeadlineSummary),
	// "" for none. Untrusted, and always shown marked as a summary
	// (headline.go).
	Headline        string `json:"headline,omitempty"`
	HeadlineSummary string `json:"-"`
	// Proposes is the route an owner card proposes and the option approving
	// it (New.Proposes, migration 0230; proposes.go), nil for none.
	Proposes *Proposal `json:"-"`
	// ProposalOutcome is what muster's one use of an approved proposal did
	// (ClaimProposal, SettleProposal; migration 0230): "" when unused,
	// ProposalRouting while routing, then "routed:<route id>" or
	// "refused:<why>".
	ProposalOutcome string `json:"-"`
	// PhoneDecision is a phone decision card's binding (New.PhoneDecision,
	// migration 0235; phone_decision.go), nil for every other ask.
	PhoneDecision *PhoneDecision `json:"-"`
	// ChiefSlots: the ask is THE CHIEF'S SLOTS CARD (New.ChiefSlots,
	// migration 0237; internal/api chief_slots_card.go), false for every
	// other ask.
	ChiefSlots bool `json:"-"`
	// ChiefSlotsAgents are the agents a slots card lists, in the order they
	// were added (New.ChiefSlotsAgents, AddChiefSlotsAgents); empty for every
	// other ask.
	ChiefSlotsAgents []int64 `json:"-"`
	// PluginMessageID is the plugin message the ask was raised about
	// (New.PluginMessageID, migration 0051), 0 for none.
	PluginMessageID int64 `json:"-"`
	// SaySoMessageID is the owner's typed chat message whose say-so the
	// chief's turn carried when it filed this ask (migration 0244,
	// RecordSaySo), 0 for none: its answer may then be the owner's say-so
	// too (internal/api chief_say_so.go).
	SaySoMessageID int64 `json:"-"`
	// Contract is an officer's ask that met the ask contract (New.Contract,
	// migration 0251; contract.go), nil for every other ask.
	Contract *Contract `json:"-"`
	// CancelledBy is who withdrew a cancelled ask (migration 0255, settled_by.go),
	// "" for any other ask and for one withdrawn before 0255.
	CancelledBy string `json:"-"`
}

// NotedMessage reports whether a is a NOTED MESSAGE (New.Closed): muster's
// record of a plugin message that needed no answer, filed closed. THE one
// reading of it, for every surface that words a closed ask's state: Clean
// files a notice about a plugin message only closed, so a notice that names
// one is such a record.
func (a Ask) NotedMessage() bool {
	return a.Kind == KindNotice && a.PluginMessageID > 0
}

// Delivery is where an answer stands on its way to the asker (migration 0031).
type Delivery string

const (
	// DeliveryNone: nothing to deliver (not answered by the operator in the
	// queue, a system asker's, or answered before delivery existed).
	DeliveryNone Delivery = ""
	// DeliveryQueued: answered; a delivery into the asking agent's session is owed.
	DeliveryQueued Delivery = "queued"
	// DeliveryDelivering: one process holds the delivery lease.
	DeliveryDelivering Delivery = "delivering"
	// DeliveryDelivered: the turn completed in DeliveredSession.
	DeliveryDelivered Delivery = "delivered"
	// DeliveryUnconfirmed: the turn failed after the text may have reached the
	// agent, its lease lapsed mid-turn, or it was still queued a day on. Never
	// resent unless the operator retries it (RetryDelivery) — and not even
	// then once the asker has read it (MarkWaited moves it to waited).
	DeliveryUnconfirmed Delivery = "unconfirmed"
	// DeliveryWaited: the asker read the answer through attention_wait.
	DeliveryWaited Delivery = "waited"
	// DeliveryPull: a mirrored session's answer, left for its attention_wait.
	DeliveryPull Delivery = "pull"
)

// MaxDeliveryDetailRunes bounds DeliveryDetail (0031's CHECK).
const MaxDeliveryDetailRunes = 300

// ErrNotRetryable: only an unconfirmed delivery can be retried.
var ErrNotRetryable = errors.New("attention: only an answer whose delivery failed can be delivered again")

// New is what an asker supplies.
type New struct {
	Asker    Asker
	Question string
	Options  []string
	// Multi: the asker's options are checkboxes, so the owner may pick any
	// number and the answer is the labels joined by OptionSep (migration
	// 0175). false is the single-select default, unchanged.
	Multi bool
	// TaskID links the ask to one of the caller's tasks (0: none). Set ONLY by
	// muster's task path (internal/api askOwnerAboutTask), never from an
	// agent's arguments: agent_dispatch trusts it as the provenance of the
	// owner's answer.
	TaskID int64
	// PluginMessageID links the ask to the plugin message it was raised for
	// (0: none; migration 0051). Set ONLY by muster's unrouted-message sweep
	// (internal/api unrouted.go; docs/plugins.md#a-message-the-chief-does-not-act-on).
	PluginMessageID int64
	// Timeout is how long the ask waits; 0 is DefaultTimeout, and anything
	// else is clamped to [MinTimeout, MaxTimeout].
	Timeout time.Duration
	// StaysOpen files a card with no deadline (task_cards.go): an assigned task
	// nobody could place. Timeout is then not read, and the ask counts toward no
	// cap. Set ONLY by internal/api's task path, and for a notice that muster
	// closes itself when what it is about is over (the Lander's question); Clean
	// requires a TaskID, or a notice's SubjectKey.
	StaysOpen bool
	// ToChief addresses the ask to the owner's chief: set only by the mirrored
	// sessions' chief_ask, and it writes an audit row with the ask
	// (chief_question.asked). RouteID, when set, is the routed message the
	// question is about, stored with it (a retried turn quotes it again) and
	// on that row.
	ToChief bool
	RouteID string
	// Notice files a KindNotice instead of a question: muster's own (System
	// asker), no options, no task, never to the chief — Clean refuses
	// anything else. It is not counted toward MaxOpenPerOwner.
	Notice bool
	// OwnerCard files ask_owner's stored card (internal/api raiseOwnerCard
	// only): answered only through the owner's own doors (answerSQL), and a
	// message the owner types to the asker settles at most one open card
	// (AnswerInSession). AskedSession is the chat session key it was asked in
	// ("" for unknown), where its answer is delivered.
	OwnerCard    bool
	AskedSession string
	// ChiefAskers are the owner's agents whose asks are a CHIEF's (internal/api
	// chiefAsker; when nil, the store's UseChiefAskers source is asked): THE
	// ONE RULE of the two pools. An ask whose asker is one of them counts against that
	// asker's MaxOpenPerChief (ErrTooManyForChief), never MaxOpenPerOwner;
	// every other ask counts against MaxOpenPerOwner with the chiefs' left out.
	// nil: one pool, as before.
	ChiefAskers []int64
	// SubjectKey is the session key (chat_messages.about) of the owner's view
	// line the chief was answering when it raised the ask (migration 0103), ""
	// for none. Set ONLY by internal/api (chiefAskSubject), never from an
	// asker's arguments: WithdrawAbout withdraws by it when the chief files a
	// proposal about that session. On a Lander's notice it is what the notice is
	// about instead (internal/api landerAbout); WithdrawAbout never reads a notice.
	SubjectKey string
	// Context is the officer item the ask is about (migration 0129), nil for
	// none. Set ONLY by muster's builtin-officer path (internal/api
	// officerItemContext), never from an asker's arguments; Clean sanitises
	// and bounds it (item_context.go).
	Context *ItemContext
	// Attachments are files of the asker's owner's upload store the ask
	// carries (migration 0145; ask_media.go), nil for none. Set ONLY by
	// internal/api's attention_ask, from upload rows it read under the
	// owner's principal; Clean checks their shape and count.
	Attachments []Attachment
	// Why is why the ask is here (migration 0145): the agent's own context, or
	// muster's fallback (ask_media.go). Clean sanitises and bounds it.
	Why *AskWhy
	// StepUp is a step-up confirmation card's parts (migration 0171;
	// step_up.go): set ONLY by internal/api's hostStepUpGate, on a System
	// ask. When set, Clean REPLACES Question with StepUp.Text() — the one
	// text the card's push, page and phone prompt read.
	StepUp *StepUpCard
	// Refs are the drafts, officer items, posts and content entries the ask
	// is about (migration 0206; internal/askref): pointers only, drawn as
	// live cards of what they name NOW. Clean checks each (askref.CleanAll).
	Refs []askref.Ref
	// Headline is the asker's one-line headline (migration 0220; headline.go):
	// Clean folds it to one line and cuts it to MaxHeadlineRunes. "" for none
	// (muster then shows the question's first sentence, or its summary).
	Headline string
	// With is an audit row written in Create's OWN transaction, as the
	// caller's principal, naming the new ask (Detail is called with its id):
	// nil for none. Set ONLY by internal/api's agent_dispatch, for a held
	// dispatch's card (its hold): the card and its hold then commit together,
	// so no reader ever sees the card without its hold.
	With *WithAudit
	// APITokenID is the owner-asks key that raised the ask (migration 0226;
	// internal/api token_asks.go), 0 for none. Set ONLY by that route, from
	// the authenticated key, never from a request body: it is what scopes
	// the key's read-back and cancel (GetByToken, CancelByToken) to its own
	// asks. Clean requires muster's own asker and a question.
	APITokenID int64
	// Proposes is the one route an agent's owner card proposes — a session
	// and the exact text — and the option that approves it (migration 0230;
	// proposes.go), nil for none. Set ONLY by internal/api's ask_owner, from
	// the asker's structured arguments; Clean checks the card can carry it.
	Proposes *Proposal
	// PhoneDecision makes the ask a PHONE DECISION CARD (migration 0235;
	// phone_decision.go): the one decision its options take, bound to what
	// its notification showed. Set ONLY by internal/api's phone decision
	// cards, never from a request; Clean requires muster's own asker.
	PhoneDecision *PhoneDecision
	// ChiefSlots files THE CHIEF'S SLOTS CARD (migration 0237; internal/api
	// chief_slots_card.go): muster's own notice listing the agents that hold
	// the chief's live slots, each with a Stop the owner taps. Set ONLY by
	// internal/api raiseChiefSlotsCard; Clean requires a notice. At most one
	// is open per owner (0237's unique index): a second Create is refused
	// with a unique violation (ErrChiefSlotsOpen), which the caller reads as
	// "refresh the open one" (AddChiefSlotsAgents).
	ChiefSlots bool
	// ChiefSlotsAgents are the agents a new slots card lists (its occupants
	// when raised); Clean refuses them on any other ask.
	ChiefSlotsAgents []int64
	// Closed files the row ALREADY SETTLED (status cancelled, resolved at
	// once): a record for the owner's Done tab that never waited on anyone.
	// Set ONLY by internal/api noteMessage, for a plugin message that needs
	// no answer (Ask.NotedMessage). Clean allows it on a notice about a
	// plugin message only, and a notice may name a plugin message only when
	// it is closed. Like every notice it is not counted toward the caps; it
	// is never open, so it is never pushed, listed on the Open tab or counted
	// as open.
	Closed bool
	// Contract is an officer's ask's contract when it met it (migration
	// 0251; contract.go). Set ONLY by muster's officer paths, never from an
	// asker's arguments; Clean checks it against the ask's headline, why and
	// options.
	Contract *Contract
}

// ErrChiefSlotsOpen: Create of a slots card (New.ChiefSlots) while the owner
// already has one open (migration 0237's attention_asks_one_open_chief_slots).
var ErrChiefSlotsOpen = errors.New("attention: the owner already has an open slots card")

// WithAudit is New.With: the audit row's action and object, and its detail
// for the new ask's id.
type WithAudit struct {
	Action, Object string
	Detail         func(askID int64) map[string]any
}

// Clean validates and normalises n: the question and options trimmed, blank
// options dropped, duplicates refused, the timeout clamped.
func Clean(n New) (New, error) {
	if err := n.Asker.Valid(); err != nil {
		return n, err
	}
	n.Asker.Label = truncateRunes(strings.TrimSpace(n.Asker.Label), MaxLabelRunes)
	n.Headline = CleanHeadline(n.Headline)
	if n.StepUp != nil {
		if !n.Asker.System || n.Notice {
			return n, fmt.Errorf("%w: a step-up card is muster's own question", ErrInvalid)
		}
		card, err := CleanStepUp(n.StepUp)
		if err != nil {
			return n, err
		}
		n.StepUp, n.Question = card, card.Text()
	}
	n.Question = strings.TrimSpace(n.Question)
	if n.Question == "" {
		return n, fmt.Errorf("%w: the question is empty", ErrInvalid)
	}
	if utf8.RuneCountInString(n.Question) > MaxQuestionRunes {
		return n, fmt.Errorf("%w: the question is longer than %d characters", ErrInvalid, MaxQuestionRunes)
	}
	var opts []string
	seen := map[string]bool{}
	for _, o := range n.Options {
		o = strings.TrimSpace(o)
		if o == "" {
			continue
		}
		if utf8.RuneCountInString(o) > MaxOptionRunes {
			return n, fmt.Errorf("%w: an option is longer than %d characters", ErrInvalid, MaxOptionRunes)
		}
		if seen[o] {
			return n, fmt.Errorf("%w: option %q is listed twice", ErrInvalid, o)
		}
		seen[o] = true
		opts = append(opts, o)
	}
	if len(opts) > MaxOptions {
		return n, fmt.Errorf("%w: at most %d options", ErrInvalid, MaxOptions)
	}
	n.Options = opts
	// MULTI means "the asker's options are CHECKBOXES" (migration 0175), so an
	// ask with none has nothing to tick: its page would draw a lone note box
	// and no way to answer. Checked AFTER the blanks are dropped, so a list of
	// blanks counts as no options — and a notice, which carries no options and
	// is refused one below, never reaches a multi ask legitimately.
	if n.Multi && len(n.Options) == 0 {
		return n, fmt.Errorf("%w: a multi-select ask needs options to tick", ErrInvalid)
	}
	ictx, err := n.Context.clean()
	if err != nil {
		return n, err
	}
	n.Context = ictx
	if n.Attachments, err = CleanAttachments(n.Attachments); err != nil {
		return n, err
	}
	if n.Why, err = CleanWhy(n.Why); err != nil {
		return n, err
	}
	if n.Refs, err = askref.CleanAll(n.Refs); err != nil {
		return n, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if err := cleanContract(n); err != nil {
		return n, err
	}
	if n.Proposes, err = cleanProposal(n); err != nil {
		return n, err
	}
	if n.PhoneDecision, err = cleanPhoneDecision(n); err != nil {
		return n, err
	}
	if n.APITokenID > 0 && (!n.Asker.System || n.Notice || n.StepUp != nil || n.ToChief || n.TaskID > 0 || n.PluginMessageID > 0 || n.OwnerCard) {
		return n, fmt.Errorf("%w: a key's ask is muster's own question to its owner, and nothing else", ErrInvalid)
	}
	if n.ChiefSlots && (!n.Notice || !n.Asker.System) {
		return n, fmt.Errorf("%w: a slots card is muster's own notice", ErrInvalid)
	}
	if len(n.ChiefSlotsAgents) > 0 && !n.ChiefSlots {
		return n, fmt.Errorf("%w: only a slots card lists agents", ErrInvalid)
	}
	if n.Notice {
		switch {
		case !n.Asker.System:
			return n, fmt.Errorf("%w: a notice is muster's own", ErrInvalid)
		case len(n.Options) > 0:
			return n, fmt.Errorf("%w: a notice has no options", ErrInvalid)
		case n.ToChief || n.TaskID > 0 || n.RouteID != "" || (n.PluginMessageID > 0 && !n.Closed):
			return n, fmt.Errorf("%w: a notice is about a session only", ErrInvalid)
		}
	}
	if n.Closed && (!n.Notice || n.PluginMessageID <= 0 || n.ChiefSlots) {
		return n, fmt.Errorf("%w: only a notice about a plugin message is filed closed", ErrInvalid)
	}
	if n.StaysOpen && (n.ToChief || n.Notice && n.SubjectKey == "" || !n.Notice && n.TaskID <= 0) {
		return n, fmt.Errorf("%w: only a task's card, or a notice about something, stays open", ErrInvalid)
	}
	n.Timeout = EffectiveTimeout(n.Timeout)
	if n.StaysOpen {
		n.Timeout = staysOpenFor
	}
	return n, nil
}

// EffectiveTimeout is how long an ask with timeout d stays open: 0 (or
// less) is DefaultTimeout, anything else clamped to [MinTimeout,
// MaxTimeout]. THE one rule (Clean): what an officer's no-answer snapshot
// reads its deadline from before the ask is filed.
func EffectiveTimeout(d time.Duration) time.Duration {
	switch {
	case d <= 0:
		return DefaultTimeout
	case d < MinTimeout:
		return MinTimeout
	case d > MaxTimeout:
		return MaxTimeout
	}
	return d
}

// MaxSuggestions and MaxSuggestionRunes bound an ask's stored suggested
// replies (0057's CHECK holds the count).
const (
	MaxSuggestions     = 3
	MaxSuggestionRunes = 140
)

// CleanSuggestions is in as an ask stores it: each trimmed; a blank one, an
// over-long one (more than MaxSuggestionRunes), a line-broken one and a
// duplicate (of another suggestion or of one of options, case aside) dropped;
// at most MaxSuggestions kept. A chip is sent as written, so a suggestion is
// kept whole or not at all.
func CleanSuggestions(in, options []string) []string {
	seen := map[string]bool{}
	for _, o := range options {
		seen[strings.ToLower(strings.TrimSpace(o))] = true
	}
	out := []string{}
	for _, t := range in {
		t = strings.TrimSpace(t)
		k := strings.ToLower(t)
		if t == "" || seen[k] || strings.ContainsAny(t, "\r\n") || utf8.RuneCountInString(t) > MaxSuggestionRunes {
			continue
		}
		seen[k] = true
		out = append(out, t)
		if len(out) == MaxSuggestions {
			break
		}
	}
	return out
}

// OptionSep joins the option labels a MULTI-select ask's answer picked into
// the one answer string stored (attention_asks.multi, migration 0175): the
// owner ticks "a" and "b" and the answer recorded is "a; b". A single-select
// answer is one label and never holds it. It is the same separator a
// multi-select owner card joins its picks with (ui.OwnerAskMultiSep): both
// answers read the same way to whoever reads them back.
const OptionSep = "; "

// NotePrefix introduces the owner's optional note on a multi-select answer:
// "a; b — note: use the staging key". Appended to the joined labels by the
// answer form's handler; a single-select answer never carries one.
const NotePrefix = " — note: "

// MaxNoteRunes bounds an owner's note on a multi-select answer, as the form's
// box does (maxlength). The WHOLE answer — every picked label, the separator
// and the note — is what MaxAnswerRunes then bounds (CleanAnswer): a note that
// pushes it past is refused, and the owner shortens it, exactly as an
// over-long free-text answer is.
const MaxNoteRunes = 1000

// CleanAnswer validates an answer's text.
func CleanAnswer(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", fmt.Errorf("%w: the answer is empty", ErrInvalid)
	}
	if utf8.RuneCountInString(s) > MaxAnswerRunes {
		return "", fmt.Errorf("%w: %w", ErrInvalid, ErrAnswerTooLong)
	}
	return s, nil
}

func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// Store is the asks' persistence. See the package doc for which methods run
// under whose principal.
type Store interface {
	// Create files n for the caller's principal.
	Create(ctx context.Context, n New) (Ask, error)
	// Get is one of the caller's asks; an open ask past its expiry reads as
	// Expired even before the sweep has moved it.
	Get(ctx context.Context, id int64) (Ask, error)
	// Open is the caller's open, unexpired asks, oldest first.
	Open(ctx context.Context) ([]Ask, error)
	// Answer records the operator's answer to an open ask, given on the
	// attention view.
	Answer(ctx context.Context, id int64, answer string) (Ask, error)
	// AnswerByChief records the chief's answer to an open question a mirrored
	// session addressed to it (ToChief); ErrNotFound for any other ask.
	AnswerByChief(ctx context.Context, id int64, answer string) (Ask, error)
	// QuestionsDue is every owner's open questions to the chief not yet put to
	// it (system scope); MarkQuestionTurn takes one's turn, once;
	// UnmarkQuestionTurn gives it back.
	QuestionsDue(ctx context.Context, limit int) ([]Ask, error)
	MarkQuestionTurn(ctx context.Context, id int64) (bool, error)
	UnmarkQuestionTurn(ctx context.Context, id int64) error
	// AnswerFromSession records the operator's answer to an open ask, given
	// through attention_answer by their mirrored Claude Code session (host,
	// session): the same transition as Answer, plus its provenance (ViaMCP).
	// ErrSameHost when a mirrored session on host raised the (open) ask.
	AnswerFromSession(ctx context.Context, id int64, answer, host, session string) (Ask, error)
	// DeclineCardFromSession records, as AnswerFromSession, the refusal option
	// of an open OWNER card (which AnswerFromSession refuses: ErrNotOwnerDoor).
	// option must be one of the card's own stored options; the caller
	// establishes it is the refusal.
	DeclineCardFromSession(ctx context.Context, id int64, option, host, session string) (Ask, error)
	// OpenForTask is the caller's open, unexpired asks linked to taskID
	// (migration 0032), oldest first.
	OpenForTask(ctx context.Context, taskID int64) ([]Ask, error)
	// StayingCards is every owner's open card with no deadline (New.StaysOpen),
	// oldest first (system scope; task_cards.go).
	StayingCards(ctx context.Context) ([]Ask, error)
	// ReopenTaskCard opens the caller's EXPIRED task ask id again, with no
	// deadline, unless its task has another ask open. ok is false, with nothing
	// written, when it is not expired or the task has one.
	ReopenTaskCard(ctx context.Context, id int64) (a Ask, ok bool, err error)
	// Cancel withdraws an open ask.
	Cancel(ctx context.Context, id int64) (Ask, error)
	// GetByToken is ask id when owner-asks key tokenID raised it, and
	// ErrNotFound otherwise — another key's ask, an ask no key raised, and
	// one that does not exist read the same (migration 0226).
	GetByToken(ctx context.Context, id, tokenID int64) (Ask, error)
	// CancelByToken withdraws ask id when key tokenID raised it and it is
	// open: ErrNotFound as GetByToken, ErrNotOpen (with the row) once it has
	// left open.
	CancelByToken(ctx context.Context, id, tokenID int64) (Ask, error)
	// WithdrawAbout withdraws (Cancelled) every open, unexpired question agent
	// agentID raised about session key (SubjectKey, migration 0103) — never
	// ask except, and never an ask with no SubjectKey — and returns them.
	WithdrawAbout(ctx context.Context, agentID int64, key string, except int64) ([]Ask, error)
	// AnswerInSession settles as AnsweredInSession every open ask asker raised
	// (of its owner cards, only the oldest) before this statement began (created_at < statement_timestamp()), with
	// message (capped at MaxAnswerRunes) as the answer and queueID (0 = none)
	// as the send-queue row that carried it, and returns them; none for a
	// blank message. keep (nil: none) names asks the message must NOT settle
	// although they qualify — they stay open, and they still count as the
	// oldest owner card (no younger card is settled in a kept one's place).
	AnswerInSession(ctx context.Context, asker Asker, message string, queueID int64, keep func(Ask) bool) ([]Ask, error)
	// AnswerCardInSession settles ONE open owner card of asker's, id, as
	// answered_in_session with message: the message the card itself sent as
	// its answer (a chief's ask_owner card tapped in its chat). ErrNotOpen
	// (with the card as it stands, when readable) for any other row.
	AnswerCardInSession(ctx context.Context, asker Asker, id int64, message string) (Ask, error)
	// AnsweredByQueue is, for each of ids that answered asks in session, the
	// label of the asker it answered.
	AnsweredByQueue(ctx context.Context, ids []int64) (map[int64]string, error)
	// ExpireDue moves every owner's lapsed open asks to Expired and returns
	// them (system scope).
	ExpireDue(ctx context.Context) ([]Ask, error)
	// SetSuggestions stores the suggested replies of the caller's ask id
	// (migration 0057) and returns the ask — ONLY while it is open and
	// unexpired, and only once (an ask that already has some keeps them): ok is
	// false, with nothing written, for an ask that is settled, lapsed, already
	// suggested, or left with no suggestion once cleaned (CleanSuggestions);
	// ErrNotFound for another owner's or a missing one.
	SetSuggestions(ctx context.Context, id int64, suggestions []string) (a Ask, ok bool, err error)
	// SetHeadlineSummary stores muster's one-line summary of the caller's ask
	// id (migration 0220; headline.go) and returns the ask — ONLY while it is
	// open, unexpired and has no headline of either kind: ok is false, with
	// nothing written, otherwise; ErrNotFound for another owner's or a missing
	// one.
	SetHeadlineSummary(ctx context.Context, id int64, summary string) (a Ask, ok bool, err error)

	// --- the answer's delivery (migration 0031) ---

	// MarkWaited records that the asker read ask id's answer through
	// attention_wait: a queued, pull, in-flight or unconfirmed delivery becomes
	// DeliveryWaited (an in-flight one loses its lease), so no turn is pushed
	// and no Retry can queue one.
	// It reports whether it moved the row.
	MarkWaited(ctx context.Context, id int64) (bool, error)
	// ClaimDelivery takes ask id's delivery lease for by, for lease: one
	// conditional UPDATE on DeliveryQueued and on the answer being at least
	// grace old (an asker blocked in attention_wait reads it first). False,
	// with nothing changed, when another claimer or a reader won.
	ClaimDelivery(ctx context.Context, id int64, by string, lease, grace time.Duration) (Ask, bool, error)
	// ReleaseDelivery returns a claimed delivery that sent nothing to
	// DeliveryQueued, detail saying why (only by's own lease).
	ReleaseDelivery(ctx context.Context, id int64, by, detail string) error
	// FinishDelivery settles by's claimed delivery: DeliveryDelivered into
	// sessionID, or DeliveryUnconfirmed with detail. It reports whether by
	// still held the lease.
	FinishDelivery(ctx context.Context, id int64, by string, delivered bool, sessionID int64, detail string) (bool, error)
	// RetryDelivery moves the caller's unconfirmed delivery back to
	// DeliveryQueued (ErrNotRetryable otherwise).
	RetryDelivery(ctx context.Context, id int64) (Ask, error)
	// DueDeliveries is every owner's queued deliveries at least grace old,
	// least-tried first (so answers stuck on an agent that will not take them
	// cannot starve newer ones), then oldest, at most limit (system scope).
	DueDeliveries(ctx context.Context, grace time.Duration, limit int) ([]Ask, error)
	// RecoverDeliveries settles as DeliveryUnconfirmed every owner's delivery
	// whose lease lapsed (its process died mid-turn) and returns them (system
	// scope).
	RecoverDeliveries(ctx context.Context) ([]Ask, error)

	// AnswersForTask is the caller's asks linked to taskID that were answered
	// THROUGH THE ASK ITSELF (Answered) — on the Attention view or through a
	// mirrored session's attention_answer (ViaMCP; AnsweredVia says which) —
	// newest first: agent_dispatch's instructions provenance. Left out on
	// purpose: AnsweredInSession (one message to the asker's session settles
	// every open ask that asker raised, on every task, so it is not an answer
	// to any one task's ask).
	//
	// ⚠ AN MCP ANSWER COUNTS, BY OPERATOR DECISION ("Just remove the filter").
	// Its text came out of a Claude Code session, which may have been fed
	// outside text, so a session (or a leaked mirror token) can write a
	// dispatched agent's instructions this way. That risk was stated and
	// accepted; the kickoff names where the answer came from.
	AnswersForTask(ctx context.Context, taskID int64) ([]Ask, error)

	// Search is the caller's OWN asks (never a team's it can also read, never
	// one put to the chief) matching q, newest first (search.go).
	Search(ctx context.Context, q Search) ([]Ask, error)
	// ConfirmAsksForDrafts is, per draft, the caller's OWN asks whose step-up
	// card confirms it: at most n ids, open first then newest, and the count
	// — one read for every draft on a page (search.go).
	ConfirmAsksForDrafts(ctx context.Context, draftIDs []int64, n int) (map[int64]DraftConfirmAsks, error)

	// SessionAsks is the caller's OWN open and answered asks raised by one
	// session (never a team's, never one put to the chief, never a notice),
	// open first, newest first (session_asks.go).
	SessionAsks(ctx context.Context, q SessionAsksQuery) ([]Ask, error)
	// SessionAskCounts is how many of those asks are open, and how many
	// there are in all, uncapped (session_asks.go).
	SessionAskCounts(ctx context.Context, q SessionAsksQuery) (open, total int, err error)

	// Closed is one page of the caller's OWN closed asks (closed.go): every
	// ask and notice no longer open — answered, answered in session,
	// dismissed, expired — newest closed first, keyset-paged.
	Closed(ctx context.Context, q ClosedPage) ([]Ask, error)
	// Unconfirmed is the caller's OWN answers whose delivery failed, however
	// old, newest first (closed.go): the Done tab pins them above its first
	// page, where their Retry is.
	Unconfirmed(ctx context.Context) ([]Ask, error)
}

// PGStore is Store on Postgres.
type PGStore struct {
	pool *pgxpool.Pool
	// chiefAskers names, under the caller's principal, the owner's agents whose
	// asks are a chief's (New.ChiefAskers when an ask names none); nil: none.
	chiefAskers func(context.Context) []int64
}

// NewPG builds a PGStore.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// UseChiefAskers sets the source of the owner's chief askers every Create asks
// when its New names none (internal/api chiefAskerIDs). Set once, before the
// store serves.
func (s *PGStore) UseChiefAskers(f func(context.Context) []int64) { s.chiefAskers = f }

// sys is the system scope: ExpireDue's, DueDeliveries' and RecoverDeliveries'
// (one helper, ledgered in internal/authz).
func sys(ctx context.Context) context.Context { return authz.System(ctx) }

// cols reads an ask; status is computed so an open ask past its expiry reads
// as expired before the sweep has written it.
const cols = `id, owner_id, coalesce(agent_id, 0), coalesce(mirror_host, ''), coalesce(mirror_session, ''), system_asker, asker_label,
	question, options,
	CASE WHEN status = 'open' AND expires_at <= now() THEN 'expired' ELSE status END,
	coalesce(answer, ''), coalesce(answered_by, ''), created_at, expires_at, resolved_at,
	coalesce(delivery, ''), delivery_detail, delivery_attempts, coalesce(delivered_session_id, 0), delivery_queued_at,
	coalesce(task_id, 0),
	coalesce(answered_via, ''), coalesce(answered_via_host, ''), coalesce(answered_via_session, ''),
	to_chief, coalesce(route_id, ''), suggestions, kind, owner_card, coalesce(asked_session, ''),
	coalesce(about_key, ''), item_context, coalesce(answered_by_user, 0), attachments, why, step_up, multi, refs,
	headline, headline_summary, proposes, coalesce(proposal_outcome, ''), phone_decision, chief_slots, chief_slots_agents,
	coalesce(plugin_message_id, 0), coalesce(say_so_message_id, 0), contract,
	coalesce(cancelled_by, '')`

func scan(row pgx.Row) (Ask, error) {
	var a Ask
	var opts, sugg, ictx, files, why, stepUp, refs, proposes, phone, contract []byte
	var resolved, queued *time.Time
	var status, delivery, kind string
	if err := row.Scan(&a.ID, &a.Owner, &a.Asker.AgentID, &a.Asker.MirrorHost, &a.Asker.MirrorSession, &a.Asker.System, &a.Asker.Label,
		&a.Question, &opts, &status, &a.Answer, &a.AnsweredBy, &a.CreatedAt, &a.ExpiresAt, &resolved,
		&delivery, &a.DeliveryDetail, &a.DeliveryAttempts, &a.DeliveredSession, &queued, &a.TaskID,
		&a.AnsweredVia.Via, &a.AnsweredVia.Host, &a.AnsweredVia.Session, &a.ToChief, &a.RouteID, &sugg, &kind, &a.OwnerCard, &a.AskedSession,
		&a.SubjectKey, &ictx, &a.AnsweredByUser, &files, &why, &stepUp, &a.Multi, &refs,
		&a.Headline, &a.HeadlineSummary, &proposes, &a.ProposalOutcome, &phone, &a.ChiefSlots, &a.ChiefSlotsAgents, &a.PluginMessageID, &a.SaySoMessageID,
		&contract, &a.CancelledBy); err != nil {
		return Ask{}, err
	}
	if queued != nil {
		a.DeliveryQueuedAt = *queued
	}
	a.Status = Status(status)
	a.Delivery = Delivery(delivery)
	a.Kind = Kind(kind)
	if err := json.Unmarshal(opts, &a.Options); err != nil {
		return Ask{}, fmt.Errorf("attention: options of ask %d: %w", a.ID, err)
	}
	if a.Options == nil {
		a.Options = []string{}
	}
	if len(sugg) > 0 {
		if err := json.Unmarshal(sugg, &a.Suggestions); err != nil {
			return Ask{}, fmt.Errorf("attention: suggestions of ask %d: %w", a.ID, err)
		}
	}
	if resolved != nil {
		a.ResolvedAt = *resolved
	}
	if len(ictx) > 0 {
		if err := json.Unmarshal(ictx, &a.Context); err != nil {
			return Ask{}, fmt.Errorf("attention: item context of ask %d: %w", a.ID, err)
		}
	}
	if len(files) > 0 {
		if err := json.Unmarshal(files, &a.Attachments); err != nil {
			return Ask{}, fmt.Errorf("attention: attachments of ask %d: %w", a.ID, err)
		}
	}
	if len(why) > 0 {
		if err := json.Unmarshal(why, &a.Why); err != nil {
			return Ask{}, fmt.Errorf("attention: why of ask %d: %w", a.ID, err)
		}
	}
	if len(stepUp) > 0 {
		if err := json.Unmarshal(stepUp, &a.StepUp); err != nil {
			return Ask{}, fmt.Errorf("attention: step-up card of ask %d: %w", a.ID, err)
		}
	}
	if len(refs) > 0 {
		if err := json.Unmarshal(refs, &a.Refs); err != nil {
			return Ask{}, fmt.Errorf("attention: references of ask %d: %w", a.ID, err)
		}
	}
	if len(proposes) > 0 {
		if err := json.Unmarshal(proposes, &a.Proposes); err != nil {
			return Ask{}, fmt.Errorf("attention: proposal of ask %d: %w", a.ID, err)
		}
	}
	if len(phone) > 0 {
		if err := json.Unmarshal(phone, &a.PhoneDecision); err != nil {
			return Ask{}, fmt.Errorf("attention: phone decision of ask %d: %w", a.ID, err)
		}
	}
	if len(contract) > 0 {
		if err := json.Unmarshal(contract, &a.Contract); err != nil {
			return Ask{}, fmt.Errorf("attention: contract of ask %d: %w", a.ID, err)
		}
	}
	return a, nil
}

func collect(rows pgx.Rows, err error) ([]Ask, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ask
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s *PGStore) Create(ctx context.Context, n New) (Ask, error) {
	n, err := Clean(n)
	if err != nil {
		return Ask{}, err
	}
	opts, err := json.Marshal(n.Options)
	if err != nil {
		return Ask{}, err
	}
	if n.Options == nil {
		opts = []byte("[]")
	}
	var agent any
	if n.Asker.AgentID > 0 {
		agent = n.Asker.AgentID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Ask{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// The per-owner cap: the open asks owned by muster.uid, the owner the
	// INSERT below writes (the column's default). Not every ask row-level
	// security lets the caller read: attention_asks is team-shared (0127),
	// so a member also reads each of their teams' asks, which are not theirs.
	// Serialised per owner by an advisory lock so two concurrent asks cannot
	// both pass at the cap.
	//
	// 🔴 QUESTIONS ONLY, BOTH SIDES OF THE CAP (migration 0071): a notice is
	// neither counted (kind = 'ask') nor refused at it, so a burst of notices
	// can never hold a real ask back — the 6 nudges once suppressed because
	// the cap was full of nudge asks.
	//
	// 🔴 PHONE DECISION CARDS ARE NOT COUNTED either (phone_decision IS NOT
	// NULL, migration 0235): muster files one per undecided draft, batch,
	// budget or held restart, each open up to its subject's expiry (a draft's
	// 7 days), and the Asks page hides them (its subject is listed instead) —
	// so counting them would let a backlog of undecided drafts refuse every
	// real ask while the owner sees nothing filling the cap. They are bounded
	// by their subjects (one open card per subject: settlePhoneDecisions).
	//
	// 🔴 NOR ARE THE CARDS THAT STAY (New.StaysOpen), on either side of the cap:
	// with no deadline they would fill it and refuse every other question. They
	// are bounded by their tasks, one card each.
	kind := KindAsk
	switch {
	case n.Notice:
		kind = KindNotice
	case n.StaysOpen:
	default:
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('attention_asks:' || current_setting('muster.uid', true), 0))`); err != nil {
			return Ask{}, err
		}
		// 🔴 TWO POOLS (New.ChiefAskers): a chief's own asks against its own
		// cap; everyone else's against the owner's, the chiefs' left out.
		chiefs := n.ChiefAskers
		if chiefs == nil && s.chiefAskers != nil {
			chiefs = s.chiefAskers(ctx)
		}
		if chiefs == nil {
			chiefs = []int64{}
		}
		if n.Asker.AgentID > 0 && slices.Contains(chiefs, n.Asker.AgentID) {
			var mine int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM attention_asks WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint
				AND status = 'open' AND expires_at > now() AND kind = 'ask' AND agent_id = $1 AND NOT (`+staysOpenSQL+`)`, n.Asker.AgentID).Scan(&mine); err != nil {
				return Ask{}, err
			}
			if mine >= MaxOpenPerChief {
				return Ask{}, ErrTooManyForChief
			}
		} else {
			var open int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM attention_asks WHERE owner_id = nullif(current_setting('muster.uid', true), '')::bigint
				AND status = 'open' AND expires_at > now() AND kind = 'ask' AND phone_decision IS NULL
				AND NOT (`+staysOpenSQL+`) AND (agent_id IS NULL OR NOT agent_id = ANY($1::bigint[]))`, chiefs).Scan(&open); err != nil {
				return Ask{}, err
			}
			if open >= MaxOpenPerOwner {
				return Ask{}, ErrTooMany
			}
		}
		if n.APITokenID > 0 {
			var mine int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM attention_asks WHERE api_token_id = $1
				AND status = 'open' AND expires_at > now()`, n.APITokenID).Scan(&mine); err != nil {
				return Ask{}, err
			}
			if mine >= MaxOpenPerKey {
				return Ask{}, ErrTooManyForKey
			}
		}
	}
	var task, message any
	if n.TaskID > 0 {
		task = n.TaskID
	}
	if n.PluginMessageID > 0 {
		message = n.PluginMessageID
	}
	var ictx any
	if n.Context != nil {
		raw, err := json.Marshal(n.Context)
		if err != nil {
			return Ask{}, err
		}
		ictx = raw
	}
	var files, why any
	if len(n.Attachments) > 0 {
		raw, err := json.Marshal(n.Attachments)
		if err != nil {
			return Ask{}, err
		}
		files = raw
	}
	if n.Why != nil {
		raw, err := json.Marshal(n.Why)
		if err != nil {
			return Ask{}, err
		}
		why = raw
	}
	var stepUp any
	if n.StepUp != nil {
		raw, err := json.Marshal(n.StepUp)
		if err != nil {
			return Ask{}, err
		}
		stepUp = raw
	}
	var refs any
	if len(n.Refs) > 0 {
		raw, err := json.Marshal(n.Refs)
		if err != nil {
			return Ask{}, err
		}
		refs = raw
	}
	var apiToken any
	if n.APITokenID > 0 {
		apiToken = n.APITokenID
	}
	var proposes any
	if n.Proposes != nil {
		raw, err := json.Marshal(n.Proposes)
		if err != nil {
			return Ask{}, err
		}
		proposes = raw
	}
	var phone any
	if n.PhoneDecision != nil {
		raw, err := json.Marshal(n.PhoneDecision)
		if err != nil {
			return Ask{}, err
		}
		phone = raw
	}
	var contract any
	if n.Contract != nil {
		raw, err := json.Marshal(n.Contract)
		if err != nil {
			return Ask{}, err
		}
		contract = raw
	}
	a, err := scan(tx.QueryRow(ctx, `INSERT INTO attention_asks (agent_id, mirror_host, mirror_session, system_asker, asker_label, question, options, expires_at, task_id,
			to_chief, route_id, plugin_message_id, kind, owner_card, asked_session, about_key, item_context, attachments, why, step_up, multi, refs, headline, api_token_id, proposes, phone_decision, chief_slots, chief_slots_agents,
			status, resolved_at, contract)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => $8), $9, $10, $11, $12, $13, $14, $15, $16, $17::jsonb, $18::jsonb, $19::jsonb, $20::jsonb, $21, $22::jsonb, $23, $24, $25::jsonb, $26::jsonb, $27, $28::bigint[],
			CASE WHEN $29::boolean THEN 'cancelled' ELSE 'open' END, CASE WHEN $29::boolean THEN now() END, $30::jsonb)
		RETURNING `+cols, agent, nullable(n.Asker.MirrorHost), nullable(n.Asker.MirrorSession), n.Asker.System, n.Asker.Label, n.Question, opts, n.Timeout.Seconds(), task,
		n.ToChief, nullable(n.RouteID), message, string(kind), n.OwnerCard, nullable(n.AskedSession), nullable(n.SubjectKey), ictx, files, why, stepUp, n.Multi, refs, n.Headline, apiToken, proposes, phone, n.ChiefSlots, chiefSlotsAgents(n.ChiefSlotsAgents), n.Closed,
		contract))
	if err != nil {
		var pgErr *pgconn.PgError
		if n.ChiefSlots && errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "attention_asks_one_open_chief_slots" {
			return Ask{}, ErrChiefSlotsOpen
		}
		return Ask{}, err
	}
	if n.ToChief {
		detail := map[string]any{"host": n.Asker.MirrorHost, "session": n.Asker.MirrorSession, "expires_at": a.ExpiresAt.UTC().Format(time.RFC3339)}
		if n.RouteID != "" {
			detail["route_id"] = n.RouteID
		}
		if err := auditAsk(ctx, tx, "chief_question.asked", a.ID, detail); err != nil {
			return Ask{}, err
		}
	}
	if w := n.With; w != nil {
		p, ok := authz.From(ctx)
		if !ok || p.UserID <= 0 || w.Detail == nil {
			return Ask{}, errors.New("attention: an audited write needs a user principal and a detail")
		}
		if err := users.AuditTx(ctx, tx, users.Actor{UserID: p.UserID, Via: p.Via}, w.Action, w.Object, w.Detail(a.ID)); err != nil {
			return Ask{}, err
		}
	}
	return a, tx.Commit(ctx)
}

// chiefSlotsAgents is a slots card's agents for the insert, never NULL.
func chiefSlotsAgents(ids []int64) []int64 {
	if ids == nil {
		return []int64{}
	}
	return ids
}

// AddChiefSlotsAgents adds ids (those it does not list yet, in order) to the
// caller's OPEN slots card id: the card's one update (a later live-cap
// refusal's occupants). ErrNotFound when id is no open slots card of the
// caller's (row-level security).
func (s *PGStore) AddChiefSlotsAgents(ctx context.Context, id int64, ids []int64) (Ask, error) {
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks
		SET chief_slots_agents = chief_slots_agents || ARRAY(SELECT x FROM unnest($2::bigint[]) WITH ORDINALITY AS u(x, i)
		                                                     WHERE x <> ALL(chief_slots_agents) ORDER BY i)
		WHERE id = $1 AND chief_slots AND status = 'open' AND expires_at > now() RETURNING `+cols, id, chiefSlotsAgents(ids)))
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, ErrNotFound
	}
	return a, err
}

// AskObject is the audit_log `object` naming an ask.
func AskObject(id int64) string { return "attention_ask:" + strconv.FormatInt(id, 10) }

// auditAsk appends one audit_log row about ask id as ctx's principal (0009's
// self_append), in tx.
func auditAsk(ctx context.Context, tx pgx.Tx, action string, id int64, detail map[string]any) error {
	p, ok := authz.From(ctx)
	if !ok || p.UserID <= 0 {
		return errors.New("attention: an audited write needs a user principal")
	}
	return users.AuditTx(ctx, tx, users.Actor{UserID: p.UserID, Via: p.Via}, action, AskObject(id), detail)
}

// AsksByIDs is Get for each of ids, in one read: the caller's asks among
// them (row-level security), in no order; an id it cannot read is absent.
func (s *PGStore) AsksByIDs(ctx context.Context, ids []int64) ([]Ask, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM attention_asks WHERE id = ANY($1)`, ids))
}

func (s *PGStore) Get(ctx context.Context, id int64) (Ask, error) {
	a, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM attention_asks WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, ErrNotFound
	}
	return a, err
}

// AnswersForTask runs under the caller's principal (row-level security keeps it
// to their own asks), and names the owner as well.
func (s *PGStore) AnswersForTask(ctx context.Context, taskID int64) ([]Ask, error) {
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM attention_asks
		WHERE task_id = $1 AND status = 'answered' AND answered_by = $2
		  AND owner_id = nullif(current_setting('muster.uid', true), '')::bigint
		ORDER BY id DESC`, taskID, ByOperator))
}

// OpenForTask runs under the caller's principal (row-level security keeps it
// to their own asks).
func (s *PGStore) OpenForTask(ctx context.Context, taskID int64) ([]Ask, error) {
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM attention_asks
		WHERE task_id = $1 AND status = 'open' AND expires_at > now() ORDER BY id`, taskID))
}

func (s *PGStore) Open(ctx context.Context) ([]Ask, error) {
	return collect(s.pool.Query(ctx, `SELECT `+cols+` FROM attention_asks WHERE status = 'open' AND expires_at > now() ORDER BY id`))
}

// settle runs one conditional transition and reads ErrNotFound / ErrNotOpen
// apart when it moved nothing.
func (s *PGStore) settle(ctx context.Context, id int64, q string, args ...any) (Ask, error) {
	a, err := scan(s.pool.QueryRow(ctx, q, args...))
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, err
	}
	cur, gerr := s.Get(ctx, id)
	if gerr != nil {
		return Ask{}, gerr
	}
	return cur, ErrNotOpen
}

// answerSQL is THE answer transition, Answer's and AnswerFromSession's: one
// conditional UPDATE, so the two doors cannot drift apart.
//
// 🔴 THE DELIVERY IS OWED IN THE SAME STATEMENT AS THE ANSWER (migration
// 0031), so no answer to an agent exists without its delivery state: an
// agent's answer is queued for a turn in its session; a mirrored session's
// is left for its attention_wait (pull); a system asker's has nobody to
// reach (NULL).
//
// 🔴 NO MCP ANSWER TO AN ASK RAISED ON THE ANSWERING HOST, IN THE SAME
// STATEMENT: the last condition refuses the row when the ask's mirror_host is
// the answering host ($5) — whichever of that host's sessions asked
// (ErrSameHost says why the host, not the session). An agent's, the chief's
// or a system ask has no mirror_host, so it is unaffected; an answer from
// the view ($4 NULL) is unaffected. 0034's CHECK states the same rule again.
//
// The same-host clause applies to an MCP answer only ($4 = 'mcp'): a browser
// or phone answer (0092) names no host, and must not be refused for that.
//
// 🔴 AN OWNER CARD MOVES ONLY THROUGH THE OWNER'S OWN DOORS, IN THE SAME
// STATEMENT ($4 'browser' or 'device', which answerVia stamps from the
// principal): attention_answer ('mcp') and any other principal (NULL) leave it
// open, and the caller names why (ErrNotOwnerDoor).
const answerSQL = answerTransition + `
	  AND (NOT owner_card OR $4::text IN ('browser', 'device'))
	RETURNING ` + cols

// answerTransition is the answer's UPDATE up to its door rule: answerSQL's,
// and declineCardSQL's, so the two cannot drift apart in anything else (the
// delivery owed, the same-host refusal, open and unexpired questions only).
const answerTransition = `UPDATE attention_asks SET status = 'answered', answer = $2, answered_by = $3, resolved_at = now(),
	  delivery = CASE WHEN agent_id IS NOT NULL THEN 'queued' WHEN mirror_session IS NOT NULL THEN 'pull' END,
	  delivery_queued_at = CASE WHEN agent_id IS NOT NULL THEN now() END,
	  answered_via = $4::text, answered_via_host = $5::text, answered_via_session = $6::text,
	  answered_channel = $7::text
	WHERE id = $1 AND status = 'open' AND expires_at > now() AND kind = 'ask'
	  AND ($4::text IS DISTINCT FROM 'mcp' OR mirror_host IS DISTINCT FROM $5::text)`

// declineCardSQL is DeclineCardFromSession's transition: answerSQL's, with the
// owner-card door rule replaced by its one exception — an OPEN OWNER CARD
// answered with one of its OWN stored options ($2 is in options), which the
// caller has established is the card's refusal (DeclineCardFromSession).
const declineCardSQL = answerTransition + `
	  AND owner_card AND options @> jsonb_build_array($2::text)
	RETURNING ` + cols

// Answer records the owner's answer from the Attention view or their phone,
// stamping the door from ctx's principal (answerVia; NULL for any other).
func (s *PGStore) Answer(ctx context.Context, id int64, answer string) (Ask, error) {
	answer, err := CleanAnswer(answer)
	if err != nil {
		return Ask{}, err
	}
	return ownerDoorRefused(noticeRefused(s.settle(ctx, id, answerSQL, id, answer, ByOperator, nullable(answerVia(ctx)), nil, nil,
		nullable(answerChannel(ctx)))))
}

// AnswerTeamPageCard records a team MEMBER's answer to a team agent's page
// share card (migration 0165's muster_answer_team_page_card): an open owner
// card of a team the caller is a member of (viewer and up), answered from
// their browser or paired phone (answerVia), whose page link the caller has
// already decided. The answer is the same transition as Answer's, the caller
// recorded as answered_by_user. 0127 writes attention_asks at operator, so a
// viewer's answer through Answer would not record; this one function, in the
// database, is the narrow door. ErrNotOpen (with the card as it stands) for
// a row that is not such a card.
func (s *PGStore) AnswerTeamPageCard(ctx context.Context, id int64, answer string) (Ask, error) {
	answer, err := CleanAnswer(answer)
	if err != nil {
		return Ask{}, err
	}
	var got *int64
	if err := s.pool.QueryRow(ctx, `SELECT public.muster_answer_team_page_card($1, $2, $3)`, id, answer, nullable(answerVia(ctx))).Scan(&got); err != nil {
		return Ask{}, err
	}
	cur, err := s.Get(ctx, id)
	if err != nil {
		return Ask{}, err
	}
	if got == nil {
		return cur, ErrNotOpen
	}
	return cur, nil
}

// CancelTeamPageCard withdraws a team page link's card on behalf of the team
// member who revoked the link (migration 0165's
// muster_cancel_team_page_card): an open owner card of a team the caller is a
// member of, named by a revoked, agent-made link of that team. 0127 writes
// attention_asks at operator, so a viewer-role creator's or manager's cancel
// through Cancel would withdraw nothing. ErrNotOpen (with the card as it
// stands) for a row that is not such a card.
func (s *PGStore) CancelTeamPageCard(ctx context.Context, id int64) (Ask, error) {
	var got *int64
	if err := s.pool.QueryRow(ctx, `SELECT public.muster_cancel_team_page_card($1)`, id).Scan(&got); err != nil {
		return Ask{}, err
	}
	cur, err := s.Get(ctx, id)
	if err != nil {
		return Ask{}, err
	}
	if got == nil {
		return cur, ErrNotOpen
	}
	return cur, nil
}

// ErrNotOwnerDoor: an owner card answered through a door that is not the
// owner's own (answerSQL); the card stays open.
var ErrNotOwnerDoor = errors.New("attention: this question is your owner's to answer, in muster or on their phone")

// OwnerDoorOnly reports whether a is an OPEN owner card: one answerSQL moves
// only through the owner's own doors ('browser' or 'device'), so any other
// answer — attention_answer's 'mcp' included — is refused (ErrNotOwnerDoor).
// THE ONE predicate for that rule: the store's refusal (ownerDoorRefused) and
// the step-up gate's "could only be refused" check both read it.
func (a Ask) OwnerDoorOnly() bool {
	return a.OwnerCard && a.Status == Open
}

// ownerDoorRefused names a still-open owner card that answerSQL left unmoved:
// the door was not the owner's.
func ownerDoorRefused(a Ask, err error) (Ask, error) {
	if errors.Is(err, ErrNotOpen) && a.OwnerDoorOnly() {
		return a, ErrNotOwnerDoor
	}
	return a, err
}

// ChosenOption is the index of the stored option a's answer picked: the answer
// is exactly one of a's OWN stored options (the label a button sends), and ok is
// false for a free-text answer, an unanswered ask, or a notice. It binds a tap
// to the option tapped by the row muster stored, never by text the asker wrote
// afterwards. Whether the door was the owner's is a separate question
// (AnsweredVia.OwnerDoor).
//
// A MULTI-select answer that picked several options joins them with OptionSep
// ("a; b") and so matches none of them here: ok is false. A multi answer that
// picked exactly one label still reads as that option.
func (a Ask) ChosenOption() (int, bool) {
	if a.Kind == KindNotice || (a.Status != Answered && a.Status != AnsweredInSession) {
		return 0, false
	}
	ans := strings.TrimSpace(a.Answer)
	for i, o := range a.Options {
		if o == ans {
			return i, true
		}
	}
	return 0, false
}

// noticeRefused is an answer's outcome with a refusal of an open notice named
// as such (ErrNotice) rather than as "no longer open": answerSQL moves only
// questions, so an open notice comes back from settle unmoved.
func noticeRefused(a Ask, err error) (Ask, error) {
	if errors.Is(err, ErrNotOpen) && a.Kind == KindNotice && a.Status == Open {
		return a, ErrNotice
	}
	return a, err
}

// AnswerFromSession runs under the caller's principal, like Answer: row-level
// security keeps it to the caller's own asks, so another owner's ask is
// ErrNotFound exactly as a missing one is.
func (s *PGStore) AnswerFromSession(ctx context.Context, id int64, answer, host, session string) (Ask, error) {
	return s.answerFromSession(ctx, answerSQL, id, answer, host, session)
}

// DeclineCardFromSession records, through attention_answer (ViaMCP, host,
// session), the REFUSAL of an open owner card: the one MCP answer an owner
// card takes (declineCardSQL). The store checks the card is an open owner
// card and option one of its own stored options; WHICH option is the card's
// refusal is the caller's to establish from the card's own record (internal/api
// startCardDecline: the dispatch hold's option values). ErrNotOpen (with the
// row) for any other ask or a card no longer open; ErrNotOwnerDoor for an open
// owner card answered with a text that is not one of its options (it stays
// open); ErrSameHost as AnswerFromSession.
func (s *PGStore) DeclineCardFromSession(ctx context.Context, id int64, option, host, session string) (Ask, error) {
	return s.answerFromSession(ctx, declineCardSQL, id, option, host, session)
}

// answerFromSession is AnswerFromSession's and DeclineCardFromSession's one
// body: q is the transition.
func (s *PGStore) answerFromSession(ctx context.Context, q string, id int64, answer, host, session string) (Ask, error) {
	answer, err := CleanAnswer(answer)
	if err != nil {
		return Ask{}, err
	}
	if err := mirror.ValidHost(host); err != nil {
		return Ask{}, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if !mirror.ValidMCPCaller(session) {
		return Ask{}, fmt.Errorf("%w: not a mirrored session", ErrInvalid)
	}
	a, err := ownerDoorRefused(noticeRefused(s.settle(ctx, id, q, id, answer, ByOperator, ViaMCP, host, session, ChannelMCP)))
	// Only a STILL-OPEN ask is refused for its host: one already answered,
	// cancelled or expired says so (ErrNotOpen), whoever asked.
	if errors.Is(err, ErrNotOpen) && a.Status == Open && a.Asker.MirrorHost == host {
		return a, ErrSameHost
	}
	return a, err
}

// AnswerByChief records the chief's answer to question id — an open question a
// mirrored session addressed to the chief (ToChief) — as answered_by ByChief,
// left for the session's attention_wait (pull), with its audit row. Any other
// ask, another owner's (row-level security) and a missing one are ErrNotFound
// alike: the chief answers no ask but one put to it.
func (s *PGStore) AnswerByChief(ctx context.Context, id int64, answer string) (Ask, error) {
	answer, err := CleanAnswer(answer)
	if err != nil {
		return Ask{}, err
	}
	var a Ask
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		a, err = scan(tx.QueryRow(ctx, `UPDATE attention_asks SET status = 'answered', answer = $2, answered_by = $3, resolved_at = now(),
			  delivery = 'pull'
			WHERE id = $1 AND to_chief AND status = 'open' AND expires_at > now() RETURNING `+cols, id, answer, ByChief))
		if err != nil {
			return err
		}
		return auditAsk(ctx, tx, "chief_question.answered", id, map[string]any{"by": ByChief})
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return a, err
	}
	cur, gerr := s.Get(ctx, id)
	if gerr != nil {
		return Ask{}, gerr
	}
	if !cur.ToChief {
		return Ask{}, ErrNotFound
	}
	return cur, ErrNotOpen
}

// QuestionsDue is every owner's open questions to the chief whose turn has not
// started (chief_turn_at NULL: the chief was busy or stopped), oldest first,
// at most limit (system scope: the attention sweep retries each as its owner).
func (s *PGStore) QuestionsDue(ctx context.Context, limit int) ([]Ask, error) {
	return collect(s.pool.Query(sys(ctx), `SELECT `+cols+` FROM attention_asks
		WHERE to_chief AND status = 'open' AND expires_at > now() AND chief_turn_at IS NULL ORDER BY id LIMIT $1`, limit))
}

// MarkQuestionTurn takes question id's turn: one conditional UPDATE on its turn
// not having started, so of two callers exactly one gets true and puts it to
// the chief. False for a question no longer open.
func (s *PGStore) MarkQuestionTurn(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE attention_asks SET chief_turn_at = now()
		WHERE id = $1 AND to_chief AND status = 'open' AND expires_at > now() AND chief_turn_at IS NULL`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// UnmarkQuestionTurn gives question id's turn back (its runtime provably took
// nothing), for the sweep to retry.
func (s *PGStore) UnmarkQuestionTurn(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE attention_asks SET chief_turn_at = NULL WHERE id = $1 AND to_chief`, id)
	return err
}

// inTx runs fn in one transaction under ctx's principal.
func (s *PGStore) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// cutDetail bounds a delivery detail (0031's CHECK).
func cutDetail(s string) string { return truncateRunes(strings.TrimSpace(s), MaxDeliveryDetailRunes) }

// MarkWaited runs under the caller's principal (the asker's tool call).
//
// 🔴 IT ALSO TAKES AN UNCONFIRMED ONE (#152 r2). A delivery that gave up (a day
// queued, a failed turn, a lapsed lease) and whose asker then read the answer
// here is the asker's: left unconfirmed, the owner's Retry would queue it and
// the sweep push a copy of an answer the agent already has.
//
// 🔴 IT ALSO TAKES A DELIVERY IN FLIGHT. A wait that reads the answer while an
// attempt holds the lease wins it: the lease is dropped, so the attempt's
// give-up (ReleaseDelivery) or outcome (FinishDelivery), both conditional on
// still holding it, change nothing — the give-up used to put a read answer
// back in the queue, and the sweep pushed it a second time.
func (s *PGStore) MarkWaited(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE attention_asks SET delivery = 'waited', delivery_detail = '',
		  delivery_claimed_by = NULL, delivery_lease_until = NULL
		WHERE id = $1 AND delivery IN ('queued', 'pull', 'delivering', 'unconfirmed')`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ClaimDelivery runs under the owner's principal.
func (s *PGStore) ClaimDelivery(ctx context.Context, id int64, by string, lease, grace time.Duration) (Ask, bool, error) {
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET delivery = 'delivering', delivery_claimed_by = $2,
		  delivery_lease_until = now() + make_interval(secs => $3), delivery_attempts = delivery_attempts + 1
		WHERE id = $1 AND delivery = 'queued' AND resolved_at <= now() - make_interval(secs => $4)
		RETURNING `+cols, id, by, lease.Seconds(), grace.Seconds()))
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, false, nil
	}
	if err != nil {
		return Ask{}, false, err
	}
	return a, true, nil
}

func (s *PGStore) ReleaseDelivery(ctx context.Context, id int64, by, detail string) error {
	_, err := s.pool.Exec(ctx, `UPDATE attention_asks SET delivery = 'queued', delivery_claimed_by = NULL, delivery_lease_until = NULL,
		  delivery_detail = $3
		WHERE id = $1 AND delivery = 'delivering' AND delivery_claimed_by = $2`, id, by, cutDetail(detail))
	return err
}

func (s *PGStore) FinishDelivery(ctx context.Context, id int64, by string, delivered bool, sessionID int64, detail string) (bool, error) {
	state := DeliveryUnconfirmed
	if delivered {
		state, detail = DeliveryDelivered, ""
	}
	var session any
	if sessionID > 0 {
		session = sessionID
	}
	tag, err := s.pool.Exec(ctx, `UPDATE attention_asks SET delivery = $3, delivery_claimed_by = NULL, delivery_lease_until = NULL,
		  delivery_detail = $4, delivered_session_id = $5::bigint, delivered_at = CASE WHEN $3 = 'delivered' THEN now() END
		WHERE id = $1 AND delivery = 'delivering' AND delivery_claimed_by = $2`, id, by, string(state), cutDetail(detail), session)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RetryDelivery runs under the caller's principal: row-level security keeps it
// to their own asks.
func (s *PGStore) RetryDelivery(ctx context.Context, id int64) (Ask, error) {
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET delivery = 'queued', delivery_detail = '', delivery_queued_at = now()
		WHERE id = $1 AND delivery = 'unconfirmed' RETURNING `+cols, id))
	if errors.Is(err, pgx.ErrNoRows) {
		cur, gerr := s.Get(ctx, id)
		if gerr != nil {
			return Ask{}, gerr
		}
		return cur, ErrNotRetryable
	}
	return a, err
}

func (s *PGStore) DueDeliveries(ctx context.Context, grace time.Duration, limit int) ([]Ask, error) {
	return collect(s.pool.Query(sys(ctx), `SELECT `+cols+` FROM attention_asks
		WHERE delivery = 'queued' AND resolved_at <= now() - make_interval(secs => $1)
		ORDER BY delivery_attempts, resolved_at, id LIMIT $2`, grace.Seconds(), limit))
}

// DeliveryLapsedDetail is an unconfirmed delivery's detail when its process
// stopped mid-turn.
const DeliveryLapsedDetail = "muster stopped while delivering it, so the agent may or may not have received it"

func (s *PGStore) RecoverDeliveries(ctx context.Context) ([]Ask, error) {
	return collect(s.pool.Query(sys(ctx), `UPDATE attention_asks SET delivery = 'unconfirmed', delivery_claimed_by = NULL,
		  delivery_lease_until = NULL, delivery_detail = $1
		WHERE delivery = 'delivering' AND delivery_lease_until < now() RETURNING `+cols, DeliveryLapsedDetail))
}

// Cancel records who withdrew it (cancelledBy: the actor ctx is marked with,
// else the owner's own door, else the system).
func (s *PGStore) Cancel(ctx context.Context, id int64) (Ask, error) {
	return s.settle(ctx, id, `UPDATE attention_asks SET status = 'cancelled', resolved_at = now(), cancelled_by = $2
		WHERE id = $1 AND status = 'open' AND expires_at > now() RETURNING `+cols, id, cancelledBy(ctx, ""))
}

// GetByToken runs under the caller's principal (row-level security keeps it
// to the owner's asks) AND names the key: 🔴 THE KEY IS THE SCOPE, in the
// statement itself, so one key of an owner never reads another key's ask.
func (s *PGStore) GetByToken(ctx context.Context, id, tokenID int64) (Ask, error) {
	if tokenID <= 0 {
		return Ask{}, ErrNotFound
	}
	a, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+` FROM attention_asks WHERE id = $1 AND api_token_id = $2`, id, tokenID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, ErrNotFound
	}
	return a, err
}

// CancelByToken is Cancel's one conditional UPDATE with the key in it.
func (s *PGStore) CancelByToken(ctx context.Context, id, tokenID int64) (Ask, error) {
	if tokenID <= 0 {
		return Ask{}, ErrNotFound
	}
	// The asker's own key withdrew it: the statement knows who.
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET status = 'cancelled', resolved_at = now(), cancelled_by = $3
		WHERE id = $1 AND api_token_id = $2 AND status = 'open' AND expires_at > now() RETURNING `+cols, id, tokenID, cancelledBy(ctx, CancelledByAsker)))
	if err == nil {
		return a, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Ask{}, err
	}
	cur, gerr := s.GetByToken(ctx, id, tokenID)
	if gerr != nil {
		return Ask{}, gerr
	}
	return cur, ErrNotOpen
}

// WithdrawAbout runs under the caller's principal: row-level security keeps
// it to the caller's own asks. 🔴 ONLY THE STRUCTURAL LINK: an ask is
// withdrawn when agent agentID raised it (agent_id) about exactly key
// (about_key, which only muster sets), never by what its question says; a
// notice, a question to the chief and an ask with no about_key are never
// touched.
func (s *PGStore) WithdrawAbout(ctx context.Context, agentID int64, key string, except int64) ([]Ask, error) {
	if agentID <= 0 || strings.TrimSpace(key) == "" {
		return nil, nil
	}
	// The asker asked again about the same subject: superseded, whoever's
	// context it runs on.
	return collect(s.pool.Query(ctx, `UPDATE attention_asks SET status = 'cancelled', resolved_at = now(), cancelled_by = $4
		WHERE status = 'open' AND expires_at > now() AND kind = 'ask' AND NOT to_chief
		  AND agent_id = $1 AND about_key = $2 AND id <> $3
		RETURNING `+cols, agentID, key, except, cancelledBy(ctx, CancelledBySuperseded)))
}

// AnswerCardInSession runs under the caller's principal, like AnswerInSession
// (row-level security keeps it to the caller's own asks); unlike it, it names
// the card, so the card answered is the one its own message names, whichever
// of the asker's open cards is oldest.
func (s *PGStore) AnswerCardInSession(ctx context.Context, asker Asker, id int64, message string) (Ask, error) {
	message = truncateRunes(strings.TrimSpace(message), MaxAnswerRunes)
	if message == "" || id <= 0 || asker.Valid() != nil {
		return Ask{}, ErrNotOpen
	}
	var agent any
	if asker.AgentID > 0 {
		agent = asker.AgentID
	}
	got, err := collect(s.pool.Query(ctx, `UPDATE attention_asks SET status = 'answered_in_session', answer = $5, answered_by = $6, resolved_at = now(),
		  answered_channel = 'in_session'
		WHERE id = $4 AND owner_card AND status = 'open' AND expires_at > now()
		  AND agent_id IS NOT DISTINCT FROM $1::bigint AND mirror_host IS NOT DISTINCT FROM $2::text AND mirror_session IS NOT DISTINCT FROM $3::text
		RETURNING `+cols, agent, nullable(asker.MirrorHost), nullable(asker.MirrorSession), id, message, ByOperator))
	if err != nil {
		return Ask{}, err
	}
	if len(got) == 0 {
		cur, _ := s.Get(ctx, id)
		return cur, ErrNotOpen
	}
	return got[0], nil
}

// AnswerInSession runs under the caller's principal, like Answer: row-level
// security keeps it to the caller's own asks.
//
// 🔴 ONLY ASKS RAISED BEFORE THE MESSAGE: the caller runs it as the message is
// sent (or queued), and an ask is answered only when its created_at is before
// this UPDATE's statement_timestamp() — the time the statement began.
//
// 🔴 ONE OWNER CARD PER MESSAGE (#496's one card per answer): of the asker's
// open owner cards (OwnerCard), only the OLDEST is settled — the one the chat
// draws as the card this message answers — and every other stays open for its
// own answer. Every other ask settles as it always did.
func (s *PGStore) AnswerInSession(ctx context.Context, asker Asker, message string, queueID int64, keep func(Ask) bool) ([]Ask, error) {
	message = truncateRunes(strings.TrimSpace(message), MaxAnswerRunes)
	if message == "" || asker.Valid() != nil {
		return nil, nil
	}
	var agent any
	if asker.AgentID > 0 {
		agent = asker.AgentID
	}
	var queue any
	if queueID > 0 {
		queue = queueID
	}
	// The asks this message settles, as one predicate ($1..$3 the asker).
	const settles = `status = 'open' AND expires_at > now() AND created_at < statement_timestamp()
		  AND agent_id IS NOT DISTINCT FROM $1::bigint AND mirror_host IS NOT DISTINCT FROM $2::text AND mirror_session IS NOT DISTINCT FROM $3::text
		  AND (NOT owner_card OR id = (SELECT min(c.id) FROM attention_asks c
		    WHERE c.owner_card AND c.status = 'open' AND c.expires_at > now() AND c.created_at < statement_timestamp()
		      AND c.agent_id IS NOT DISTINCT FROM $1::bigint AND c.mirror_host IS NOT DISTINCT FROM $2::text
		      AND c.mirror_session IS NOT DISTINCT FROM $3::text))`
	host, session := nullable(asker.MirrorHost), nullable(asker.MirrorSession)
	if keep == nil {
		return collect(s.pool.Query(ctx, `UPDATE attention_asks SET status = 'answered_in_session', answer = $4, answered_by = $5, resolved_at = now(),
		  answer_queue_id = $6::bigint, answered_channel = 'in_session' WHERE `+settles+` RETURNING `+cols, agent, host, session, message, ByOperator, queue))
	}
	// With keep: the candidates first, then ONLY those not kept, by id — and
	// still only while they settle (an ask answered in between is not).
	cands, err := collect(s.pool.Query(ctx, `SELECT `+cols+` FROM attention_asks WHERE `+settles, agent, host, session))
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, a := range cands {
		if !keep(a) {
			ids = append(ids, a.ID)
		}
	}
	if len(ids) == 0 {
		return nil, nil
	}
	return collect(s.pool.Query(ctx, `UPDATE attention_asks SET status = 'answered_in_session', answer = $4, answered_by = $5, resolved_at = now(),
		  answer_queue_id = $6::bigint, answered_channel = 'in_session' WHERE id = ANY($7) AND `+settles+` RETURNING `+cols, agent, host, session, message, ByOperator, queue, ids))
}

// AnsweredByQueue runs under the caller's principal (row-level security keeps
// it to their own asks).
func (s *PGStore) AnsweredByQueue(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (answer_queue_id) answer_queue_id, asker_label, coalesce(agent_id, 0), coalesce(mirror_session, '')
		FROM attention_asks WHERE answer_queue_id = ANY($1) AND status = 'answered_in_session' ORDER BY answer_queue_id, id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, agent int64
		var label, session string
		if err := rows.Scan(&id, &label, &agent, &session); err != nil {
			return nil, err
		}
		if label == "" {
			label = askerLabelOf(Asker{AgentID: agent, MirrorSession: session})
		}
		out[id] = label
	}
	return out, rows.Err()
}

// askerLabelOf names an asker that has no label.
func askerLabelOf(a Asker) string {
	if a.AgentID > 0 {
		return fmt.Sprintf("agent %d", a.AgentID)
	}
	return "session " + a.MirrorSession
}

// ExpireDue closes each lapsed ask AT ITS EXPIRY (resolved_at = expires_at,
// never later than now): an open row past its expiry already reads as
// expired at that time (cols; attention.Closed orders it there), so the
// sweep's write does not move it on the Done tab, whenever the sweep runs.
func (s *PGStore) ExpireDue(ctx context.Context) ([]Ask, error) {
	return collect(s.pool.Query(sys(ctx), `UPDATE attention_asks SET status = 'expired', resolved_at = least(now(), expires_at)
		WHERE status = 'open' AND expires_at <= now() RETURNING `+cols))
}

// SetSuggestions implements Store under the caller's principal (row-level
// security: another owner's ask is not found, as a missing one is).
//
// 🔴 ONE CONDITIONAL UPDATE, ON THE ASK STILL BEING OPEN. A generation starts
// after the ask is filed and can finish after it was answered, dismissed or
// expired; the condition is what keeps a settled ask from being given chips —
// and so from being re-pushed, which the caller does only on ok.
func (s *PGStore) SetSuggestions(ctx context.Context, id int64, suggestions []string) (Ask, bool, error) {
	cur, err := s.Get(ctx, id)
	if err != nil {
		return Ask{}, false, err
	}
	kept := CleanSuggestions(suggestions, cur.Options)
	if len(kept) == 0 {
		return cur, false, nil
	}
	b, err := json.Marshal(kept)
	if err != nil {
		return Ask{}, false, err
	}
	a, err := scan(s.pool.QueryRow(ctx, `UPDATE attention_asks SET suggestions = $2
		WHERE id = $1 AND status = 'open' AND expires_at > now() AND suggestions = '[]'::jsonb AND kind = 'ask'
		RETURNING `+cols, id, b))
	if errors.Is(err, pgx.ErrNoRows) {
		return cur, false, nil
	}
	if err != nil {
		return Ask{}, false, err
	}
	return a, true, nil
}
