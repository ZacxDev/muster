package plugins

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/ZacxDev/muster/internal/authz"
)

// SESSION ROUTES (session_routes, migration 0021): the chief hands a plugin
// message delivered to it to the session best placed to answer it
// (route_to_session), the session answers (reply_to_chief), and the answer
// becomes the plugin reply — a reply draft that is AUTO-APPROVED when the
// sender is on the owner's allowlist, and an ordinary pending draft the owner
// approves otherwise. The plugin claims and sends it through the existing
// claim/result path, unchanged.
//
// A route carries a TASK instead (task_id, migration 0053): the same row,
// states, deadline and hand-back; its relay is a comment on the task
// (internal/api's relayRoute writes it, then FinishTaskRoute ends the route
// relayed), never a draft.
//
// A route carrying a plugin message its plugin marked no_reply is ONE-WAY
// (one_way, migration 0087): the chief's heads-up to the session already on
// what it is about. Its answer is owed to the chief, exactly as a request
// route's is (FinishAnswerToChiefRoute), and never becomes a reply draft —
// RelayRoute still refuses a no_reply message, and 0087 forbids a draft on the
// row — so the sender is never contacted. A pull-request review whose
// reviewer takes no mail — a no_reply one, routed by pull request — is one-way
// too (Route.ReviewTakesNoMail): route_reply refuses it, and it closes as
// handled by its deadline (TimeOutRoute).
//
// A route carries the OWNER'S OWN REQUEST instead (request_text, migration
// 0084): the chief's relay of a message the owner typed in its chat, checked by
// internal/api's owner_asked (ownerTurnFor) before the route is made. Its relay
// is the answer delivered to the chief's chat session where the owner asked
// (FinishRequestRoute records it as owed, the sweep delivers it), never a
// draft or a comment.
//
//	routed ──answer──▶ answered ──relay──▶ relayed  (approved draft)
//	   │                      └──────────▶ fallback (pending draft)
//	   ├─ deadline ─▶ timed_out
//	   ├─ a send stamped with the message (the plugin's report) ─▶ owner_answered
//	   └─ injection or relay impossible ─▶ failed
//
// 🔴 EXACTLY ONCE, AND THE SCHEMA HOLDS IT. route_id is unique, one route per
// message is open at a time, and a draft names at most one route (0021's
// plugin_reply_drafts_one_per_route). RelayRoute takes the route row FOR UPDATE
// and returns the draft it already became when it has one, so a relay retried,
// raced or replayed files no second reply.
//
// 🔴 EVERY TRANSITION IS AUDITED (session_route.<state>), in the transaction
// that makes it, as the principal that made it — never as the system. The
// timeout sweep reads only ids and owners under System (ExpiredRoutes) and
// times each route out as its owner.

// RouteStore is the session_routes half of the plugin store (PGStore). Every
// method acts as ctx's principal except ExpiredRoutes (see there).
type RouteStore interface {
	CreateRoute(ctx context.Context, chiefID, ownerID, messageID int64, target RouteTarget, timeout time.Duration) (Route, error)
	// CreateRouteFrom is CreateRoute recording who routed it (origin) on the
	// session_route.routed audit row: the one body both run.
	CreateRouteFrom(ctx context.Context, chiefID, ownerID, messageID int64, target RouteTarget, timeout time.Duration, origin RouteOrigin) (Route, error)
	// CreateTaskRouteFrom opens a route carrying task taskID instead of a
	// message: the same row, audit and one-open-route rule.
	CreateTaskRouteFrom(ctx context.Context, chiefID, ownerID, taskID int64, target RouteTarget, timeout time.Duration, origin RouteOrigin) (Route, error)
	// CreateRequestRouteFrom opens a route carrying the owner's request req
	// instead: the same row, audit and target, one open route per owner message
	// and target.
	CreateRequestRouteFrom(ctx context.Context, chiefID, ownerID int64, req RouteRequest, target RouteTarget, timeout time.Duration) (Route, error)
	// FinishAnswerToChiefRoute ends an answered route whose answer goes to the
	// chief — a request route or a one-way route (Route.AnswersToChief) —
	// relayed, owing the chief the answer's delivery (RouteRequestAnswerOwed,
	// RouteOneWayAnswerOwed) in the same transaction; the sweep delivers it,
	// at least once.
	FinishAnswerToChiefRoute(ctx context.Context, routeID string) (Route, error)
	// CreateSessionRequestRoute opens a request route SENT BY one of the
	// owner's own mirrored sessions (req.FromHost / req.FromSession, migration
	// 0240): no chief, no owner message, always a batch member. Its answer
	// stays on the row for the sender to read (FinishSessionRoute).
	CreateSessionRequestRoute(ctx context.Context, ownerID int64, req SessionRouteRequest, target RouteTarget, timeout time.Duration) (Route, error)
	// FinishSessionRoute ends an answered session request route relayed,
	// owing NOTHING to anyone: its answer stays on the row (reply_body), where
	// the sending session reads it.
	FinishSessionRoute(ctx context.Context, routeID string) (Route, error)
	// AuditSessionRouteSent writes one session_route.sent audit row for a
	// session_route call (its batch, the sender, the counts), as the
	// principal: the call's own record, routed or not.
	AuditSessionRouteSent(ctx context.Context, batchID string, detail map[string]any) error
	// TaskRoutes, ChiefTaskEvent and DeclineRoute are a task's routes, the
	// event a judged one is made on, and its session handing it back
	// (judged_routes.go).
	TaskRoutes(ctx context.Context, taskID int64) ([]JudgedRoute, error)
	// MessageRoutes is TaskRoutes for a plugin message.
	MessageRoutes(ctx context.Context, messageID int64) ([]JudgedRoute, error)
	ChiefTaskEvent(ctx context.Context, chiefID, ownerID, taskID int64) (int64, error)
	DeclineRoute(ctx context.Context, routeID, why string) (Route, error)
	// FinishWithoutAnswer ends a message's route whose session says it needs no answer.
	FinishWithoutAnswer(ctx context.Context, routeID, why string) (Route, error)
	// WaitingSessionRoutes counts the principal's session routes still
	// waiting for an answer (routed, before their deadline) that mirrored
	// session (host, session) SENT (sent true), or that were routed TO it
	// (sent false).
	WaitingSessionRoutes(ctx context.Context, host, session string, sent bool) (int, error)
	// FinishTaskRoute ends an answered task route relayed, once its answer is
	// on the task as a comment.
	FinishTaskRoute(ctx context.Context, routeID string) (Route, error)
	// RoutableMessages is the principal's newest inbound messages a route can
	// take, each with its latest route (RoutableMessage), at most limit.
	RoutableMessages(ctx context.Context, limit int) ([]RoutableMessage, error)
	Route(ctx context.Context, routeID string) (Route, error)
	// CallInviteRoute is owner's route carrying HQ call invite inviteID
	// (0239), in any state, as the principal reads it; ok false when there is
	// none.
	CallInviteRoute(ctx context.Context, ownerID, inviteID int64) (r Route, ok bool, err error)
	SetRouteQueued(ctx context.Context, routeID string, sendQueueID int64, pasteSHA256 string) error
	// FailRoute ends an open route as failed; handBack, when not "", is the
	// reason it is owed back to the chief (TakeHandBack delivers it).
	FailRoute(ctx context.Context, routeID, why, handBack string) (Route, error)
	// TakeHandBack clears and returns the hand-back routeID owes its chief,
	// exactly once: ok is false when none is owed (or another taker won).
	TakeHandBack(ctx context.Context, routeID string) (r Route, reason string, ok bool, err error)
	// OwesHandBack reports whether routeID owes its chief a hand-back, without
	// taking it: a request route's answer is taken only once delivered.
	OwesHandBack(ctx context.Context, routeID string) (bool, error)
	// HandBackOwed is OwesHandBack with the reason it is owed: a hand-back is
	// delivered as a turn first and taken (TakeHandBack) only once that turn
	// is on record, so its text is built from the reason read here.
	HandBackOwed(ctx context.Context, routeID string) (reason string, owed bool, err error)
	AnswerRoute(ctx context.Context, routeID, body string) (Route, bool, error)
	RelayRoute(ctx context.Context, routeID, agentName string, approve bool) (Route, Draft, error)
	TimeOutRoute(ctx context.Context, routeID string) (Route, bool, error)
	// TimedOutUndelivered records that a timed-out route's message was never
	// pasted into the session: its error and owed hand-back say so.
	TimedOutUndelivered(ctx context.Context, routeID string) (Route, bool, error)
	ExpiredRoutes(ctx context.Context) ([]DueRoute, error)
	// RoutedPastes is every route still routed with a paste row, across every
	// owner (the sweep's second read; see there).
	RoutedPastes(ctx context.Context) ([]RoutedPaste, error)
	// OlderOpenPRRoutes is the principal's routes still routed that origin (a
	// RouteViaPR one) made BEFORE route routeID — earlier by arrival — for
	// another round (a head commit other than origin.HeadSHA) of the same pull
	// request in the same session. Arrival, not commit order: a route of a newer
	// head made earlier is among them. Parts of origin's own round never are.
	OlderOpenPRRoutes(ctx context.Context, routeID string, origin RouteOrigin) ([]Route, error)
	// SupersedeRoute ends routeID, while it is still routed, as failed with
	// why, owing the chief NO hand-back, and — ONLY when its paste was SENT, so
	// the session has it — settles its message with settle (SettledByMuster).
	// A route whose paste was not sent leaves its message unsettled, so the
	// "not acted on" ask still raises it. superseded is false — and nothing
	// changes — for a route no longer routed.
	SupersedeRoute(ctx context.Context, routeID, why, settle string) (r Route, superseded bool, err error)
	// BindThread and BoundThread are the threads sessions started (threads.go).
	BindThread(ctx context.Context, thread, claudeSession string) (bool, error)
	BoundThread(ctx context.Context, thread string) (string, error)
	// SettleOwnerAnswered ends message messageID's route owner_answered when
	// it is still routed and thread is the message's own: plugin pluginID's
	// stamp that the reply was sent directly (owner_replies.go). settled
	// false, with the route as it is, otherwise; ErrNotFound for a message
	// that is not that plugin's; ErrStampNoThread / ErrStampThreadMismatch
	// (with the route as it is) for a stamp not bound to its conversation.
	SettleOwnerAnswered(ctx context.Context, pluginID, messageID int64, thread string) (r Route, settled bool, err error)
	// BatchRoutes and FinishBatchDigest are a route_many
	// batch's members and its ONE digest (route_batches.go, migration 0137).
	BatchRoutes(ctx context.Context, batchID string) (Batch, error)
	SealBatch(ctx context.Context, batchID string, routeIDs []string) error
	FinishBatchDigest(ctx context.Context, batchID string) error
}

var _ RouteStore = (*PGStore)(nil)

// RouteState is where a route is.
type RouteState string

const (
	RouteRouted   RouteState = "routed"
	RouteAnswered RouteState = "answered"
	RouteRelayed  RouteState = "relayed"
	RouteTimedOut RouteState = "timed_out"
	RouteFallback RouteState = "fallback"
	RouteFailed   RouteState = "failed"
	// RouteOwnerAnswered: the reply to the sender went out DIRECTLY — not
	// through muster, so no draft exists — in a send stamped with this
	// message, which its plugin reported (SettleOwnerAnswered). Terminal.
	RouteOwnerAnswered RouteState = "owner_answered"
	// RouteSendFailed: the reply draft the route became (relayed or fallback)
	// was REFUSED by its plugin — reported failed after its claim, or refused
	// by the plugin's pre-approval check (migration 0112; drafts.go,
	// refuseRouteDraftTx). Terminal, owing a hand-back: to the session, as a
	// new route to redraft it (Route.Redraft), or to the chief.
	RouteSendFailed RouteState = "send_failed"
)

// Route is one row of session_routes.
type Route struct {
	ID      int64
	RouteID string
	OwnerID int64
	// MessageID is the plugin message a route carries, TaskID the task: exactly
	// one is set (0053's session_routes_one_item_check), the other 0.
	MessageID int64
	TaskID    int64
	// RequestText is the owner's request a route carries (0084), as the chief
	// relayed it; RequestMessageID the owner's chat row that passed the
	// owner_asked check, ChiefSessionID the chief session it is in. All three
	// set on a request route and on no other.
	RequestText      string
	RequestMessageID int64
	ChiefSessionID   int64
	AgentID          *int64
	TargetKind       string
	TargetKey        string
	TargetLabel      string
	SendQueueID      *int64
	State            RouteState
	CreatedAt        time.Time
	TimeoutAt        time.Time
	AnsweredAt       *time.Time
	FinishedAt       *time.Time
	ReplyBody        string
	DraftID          *int64
	Error            string
	// OwnerRepliedAt is when muster took the plugin's stamp that the reply
	// went out directly: set exactly on an owner_answered route (0062's check).
	OwnerRepliedAt *time.Time
	// PRHeadSHA is the review round a route muster made for a pull-request
	// review carries (RouteOrigin.HeadSHA; migration 0070): "" on every other
	// route, and on a review route made before 0070.
	PRHeadSHA string
	// OneWay marks a route carrying a no_reply plugin message (migration
	// 0087): a heads-up whose answer goes to the chief only — or, on a review
	// route, a review whose reviewer takes no mail (ReviewTakesNoMail), which
	// route_reply never answers (internal/api's answerNoMailReviewRoute).
	OneWay bool
	// HeadsUp marks a ONE-WAY route of a message that CAN be answered (0186):
	// the chief handed it to the session already on it as a heads-up
	// (RouteOrigin.HeadsUp, route_to_session's heads_up), because the decision
	// it asks for is the owner's. Its answer goes to the chief only, as every
	// one-way route's (AnswersToChief); only the words around it differ — the
	// sender is not answered THROUGH the session, rather than not at all — and
	// a hand-back returns a message the chief can still draft a reply to.
	// Always with OneWay (0186's check).
	HeadsUp bool
	// Redraft marks a RouteSendFailed route whose hand-back goes back to the
	// session it was routed to, to write the reply again (migration 0112),
	// rather than to the chief: decided once, when it became send_failed
	// (refuseRouteDraftTx, bounded by MaxRouteRedrafts).
	Redraft bool
	// BatchID is the route_many batch a request route belongs to (migration
	// 0137; route_batches.go), "" for every other route. A member's answer
	// goes to its chief in the batch's one digest, never by itself.
	BatchID string
	// TargetHost is the mirror host the target session ran on when the route
	// was sent (0151); "" for a route made before it.
	TargetHost string
	// AnsweredUnconfirmed marks an answer the owner's "Let sessions answer
	// routed requests without confirming" switch let through WITHOUT a step-up
	// card (migration 0222; internal/api host_stepup.go routeReplySpared): set
	// with the answer, from the context the answer was recorded under
	// (WithAnswerUnconfirmed). A task route's relay reads it: such an answer
	// is never queued to a reference's upstream without the owner's card.
	AnsweredUnconfirmed bool
	// CallInviteID is the HQ call invite a CALL-INVITE route carries (migration
	// 0239; internal/api call_invite.go): a request route whose paste is
	// muster's fixed call-invite prompt, which muster re-checks with HQ at the
	// moment of the paste. 0 on every other route.
	CallInviteID int64
	// FromHost and FromSession are the mirrored session that SENT a session
	// request route (migration 0240; IsSessionRequest): its host and Claude
	// session id. "" on every other route.
	FromHost    string
	FromSession string
	// ByConversation marks a route muster made itself because the message continues a
	// conversation the session is in (migration 0277; RouteViaConversation). Its answer
	// always waits for the owner, and one that ends without an answer gives the chief the
	// whole message, which it has not read (ReturnStraight).
	ByConversation bool
	// PasteSHA256 is the SHA-256 of the block muster pasted into the target
	// session (RoutedPasteSHA256; migration 0155), set with SendQueueID; ""
	// for a route that pasted nothing or was made before 0155. A mirrored
	// view draws a prompt as this route's "From …" card only when the prompt
	// hashes to it (internal/api route_answer_cards.go routedPasteOnRecord).
	PasteSHA256 string
}

// IsPRReview reports whether muster made r for a pull-request review: the one
// structured mark, the round it carries (PRHeadSHA).
func (r Route) IsPRReview() bool { return r.PRHeadSHA != "" }

// ReviewTakesNoMail reports whether r is a pull-request review whose reviewer
// takes no mail, so the session never answers it by mail: a review route
// (IsPRReview) that is ONE-WAY, which CreateRouteFrom makes for a RouteViaPR
// origin exactly when the message is no_reply (no other origin records a
// round). The ONE predicate: the paste (internal/api's noMailReviewPreface)
// and route_reply's refusal both branch on it.
func (r Route) ReviewTakesNoMail() bool { return r.IsPRReview() && r.OneWay }

// RouteTarget names the session a route goes to: a kind ("agent", "mirror"),
// its key (the agent id, the Claude session id) and what it is called.
type RouteTarget struct {
	Kind, Key, Label string
	// Host is the mirror host whose window ran the target session when the
	// route was sent ("" for a target that is no mirrored session):
	// session_routes.target_host (0151).
	Host string
}

// RouteTargetMirror is RouteTarget.Kind for a mirrored Claude Code session
// (focus.KindMirror's value; internal/api pins the two equal).
const RouteTargetMirror = "mirror"

// IsTask reports whether r carries a task rather than a plugin message.
func (r Route) IsTask() bool { return r.TaskID != 0 }

// IsRequest reports whether r carries the owner's own request as their CHIEF
// relayed it (0084): a request route with the owner's chat message. A request
// one of the owner's sessions sent is IsSessionRequest instead, never this.
func (r Route) IsRequest() bool { return r.RequestMessageID != 0 }

// IsSessionRequest reports whether r carries a request one of the owner's own
// mirrored sessions sent (0240: FromSession set): its answer goes back to
// that session's read (session_route_answers), never to a chief, a sender or
// a task.
func (r Route) IsSessionRequest() bool { return r.FromSession != "" }

// IsCallInvite reports whether r is a call-invite route (0239): a request
// route carrying an HQ call invite (CallInviteID).
func (r Route) IsCallInvite() bool { return r.IsRequest() && r.CallInviteID != 0 }

// AnswersToChief reports whether r's answer goes to its chief rather than out
// of muster: a request route's (the owner's own request) and a one-way route's
// (a no_reply message's heads-up). The ONE predicate for it — the relay, the
// answer's screen, the hand-back and the answer's delivery all branch on it.
func (r Route) AnswersToChief() bool { return r.IsRequest() || r.OneWay }

// RouteRequest is the owner's request a route carries: Text, the chief's relay
// of it (what is pasted), MessageID, the owner's chat row whose turn passed the
// owner_asked check, and SessionID, the chief chat session that row is in.
type RouteRequest struct {
	Text      string
	MessageID int64
	SessionID int64
	// BatchID makes the route a member of a route_many batch ("" for none).
	BatchID string
	// CallInviteID makes the route a call-invite route (Route.CallInviteID; 0
	// for none).
	CallInviteID int64
}

// SessionRouteRequest is a request one of the owner's mirrored sessions sends
// (CreateSessionRequestRoute): Text, what is pasted; FromHost and FromSession,
// the sender as the mirror door bound it; BatchID, the call's batch (required:
// a session's route is always read by batch).
type SessionRouteRequest struct {
	Text        string
	FromHost    string
	FromSession string
	BatchID     string
}

// MaxRouteRequestBytes bounds a request route's text (0084's cap).
const MaxRouteRequestBytes = 16384

// RouteRequestAnswerOwed is the hand-back a relayed request route owes its
// chief (FinishRequestRoute): not a route that ended without an answer, but
// its answer, which the sweep delivers AT LEAST ONCE to the chief session the
// owner asked in, taking this hand-back only once the answer is on record
// (internal/api's deliverRouteAnswer, which reads OwesHandBack first).
const RouteRequestAnswerOwed = "the session answered your owner's request"

// RouteOneWayAnswerOwed is RouteRequestAnswerOwed for a one-way route: its
// answer, owed to the chief, never to the message's sender.
const RouteOneWayAnswerOwed = "the session answered the heads-up"

// SentToMirrorSession reports whether r was routed to the mirrored Claude Code
// session sid: route_reply's binding of an answer to the route's target.
func (r Route) SentToMirrorSession(sid string) bool {
	return sid != "" && r.TargetKind == RouteTargetMirror && r.TargetKey == sid
}

// SentToMirrorSessionOn is SentToMirrorSession AND the route recorded host as
// its target's host (0151). A route with no recorded host is never sent to a
// host by this test: the step-up gate's route_reply carve-out needs both.
func (r Route) SentToMirrorSessionOn(host, sid string) bool {
	return host != "" && r.TargetHost == host && r.SentToMirrorSession(sid)
}

// FromItsHost reports whether a caller on host may answer r: r recorded no
// host (a route made before 0151), or recorded that one.
func (r Route) FromItsHost(host string) bool {
	return r.TargetHost == "" || r.TargetHost == host
}

// The route errors.
var (
	// ErrAlreadyRouted: the message (or task) already has an open route.
	ErrAlreadyRouted = errors.New("plugins: this message is already routed to a session and not yet answered")
	// ErrRouteNotFound: no such route for this principal (another owner's is the same).
	ErrRouteNotFound = errors.New("plugins: no such route")
	// ErrRouteClosed: the route is no longer waiting for an answer (timed out,
	// failed, or answered with a different text).
	ErrRouteClosed = errors.New("plugins: this route is no longer waiting for an answer")
	// ErrRouteNotAnswered: a relay of a route with no answer.
	ErrRouteNotAnswered = errors.New("plugins: this route has no answer to relay")
	// ErrCallInviteRouted: the owner's HQ call invite already has a route, in
	// whatever state (0239's session_routes_one_route_per_call_invite: an
	// invite is single-use, so it is routed once).
	ErrCallInviteRouted = errors.New("plugins: this call invite is already routed to a session")
)

// MaxRouteError bounds a route's recorded error (0021's cap).
const MaxRouteError = 1024

// RouteViaMCP is RouteOrigin.Via for a route the OWNER made from one of their
// mirrored Claude Code sessions (internal/api/plugin_message_route_tools.go).
const RouteViaMCP = "mcp"

// RouteOrigin is who made a route, as its session_route.routed audit row
// records it: the zero value is the chief (route_to_session; the row's
// agent_id names it), RouteViaMCP the owner over the mirror MCP door, from
// Host (proven by its mirror token) and Session (the Claude session the
// caller's pane names: a claim), RouteViaThread muster itself, because the
// message is a reply on Thread, which Session started (threads.go), and
// RouteViaPR muster itself, because the message is a review of pull request
// PR ("<owner>/<repo>#<n>"), which Session authored (pr_sessions.go), at
// head commit HeadSHA — the review ROUND, which the route row records
// (Route.PRHeadSHA). String never spells HeadSHA: routed_via names the pull
// request and session, the round is its own field.
//
// RouteViaRule is muster itself too, because the message matched the owner's
// approved routing rule Rule, which names Session (rules.go).
//
// RouteViaRedraft is muster itself, handing a message back to Session — the
// session its earlier route Redraft went to — because the reply it wrote
// there was refused by the plugin (RouteSendFailed with Route.Redraft).
// Refusal is the plugin's reason, which the paste carries (as data); String
// never spells it.
//
// HeadsUp is not WHO made the route but how the chief asked for it: as a
// one-way heads-up of a message that can be answered (Route.HeadsUp). Only the
// chief's own route (Via "") takes it; CreateRouteFrom refuses it from any
// other origin, and it changes nothing for a no_reply message, already
// one-way. String never spells it: the audit row says heads_up itself.
type RouteOrigin struct {
	Via, Host, Session, Thread, PR, HeadSHA string
	Rule                                    int64
	Redraft, Refusal                        string
	HeadsUp                                 bool
	// ByChief marks a RouteViaPR route the CHIEF made: a review muster could
	// not hand over itself, routed by the chief to the session that wrote the
	// pull request (internal/api's chiefReviewOrigin). It is the same review
	// route, but its message is already the chief's.
	ByChief bool
	// How is a RouteViaConversation route's PlacedHow.
	How PlacedHow
	// Judged is the chief's reason for the session it JUDGED a task or a
	// message to belong to (judged_routes.go), "" for every other route.
	// taskEvent is the event a task's was made on, set by CreateTaskRouteFrom.
	Judged    string
	taskEvent int64
}

// RouteViaRedraft is RouteOrigin.Via for a route muster makes to hand a
// refused reply back to the session that wrote it (internal/api's
// redraftRoute). Not ByMuster: the message was already delivered to the chief.
const RouteViaRedraft = "redraft"

// RouteViaRule is RouteOrigin.Via for a route an approved routing rule made
// (rules.go; internal/api routing_rules.go).
const RouteViaRule = "rule"

// RouteViaConversation is RouteOrigin.Via for a route muster makes because the message
// certainly continues a conversation Session is in; How says by what (conversations.go).
const RouteViaConversation = "conversation"

// ByMuster reports whether muster itself made the route (RouteViaThread,
// RouteViaPR, RouteViaRule, RouteViaConversation): the route takes a QUEUED message, handing it to
// the chief in its own transaction (CreateRouteFrom), and a route that cannot
// be injected owes the chief its hand-back.
func (o RouteOrigin) ByMuster() bool {
	return !o.ByChief && (o.Via == RouteViaThread || o.Via == RouteViaPR || o.Via == RouteViaRule || o.Via == RouteViaConversation)
}

// String is the origin as the audit row's routed_via spells it:
// "mcp from <host>/<session>", "thread <thread> started by <session>",
// "pr <owner>/<repo>#<n> authored by <session>"; "" for the chief.
func (o RouteOrigin) String() string {
	switch o.Via {
	case RouteViaMCP:
		return o.Via + " from " + o.Host + "/" + o.Session
	case RouteViaThread:
		return o.Via + " " + o.Thread + " started by " + o.Session
	case RouteViaPR:
		return o.Via + " " + o.PR + " authored by " + o.Session
	case RouteViaRule:
		return o.Via + " #" + strconv.FormatInt(o.Rule, 10) + " to " + o.Session
	case RouteViaConversation:
		return o.Via + " with " + o.Session + " (by " + string(o.How) + ")"
	case RouteViaRedraft:
		return o.Via + " of " + o.Redraft + " to " + o.Session
	}
	return o.Via
}

// RoutableMessage is one inbound message a route can take, as
// RoutableMessages reads it: the message, its plugin's label, and its LATEST
// route (Route.RouteID "" for none).
type RoutableMessage struct {
	Message     Message
	PluginLabel string
	Route       Route
}

var routeIDPattern = regexp.MustCompile(`^rt_[0-9a-f]{24}$`)

// ValidRouteID reports whether id is a route id.
func ValidRouteID(id string) bool { return routeIDPattern.MatchString(id) }

// NewRouteID is a fresh, unguessable route id.
func NewRouteID() string {
	var b [12]byte
	_, _ = rand.Read(b[:])
	return "rt_" + hex.EncodeToString(b[:])
}

// RouteObject is the audit_log `object` naming a route.
func RouteObject(routeID string) string { return "session_route:" + routeID }

const routeCols = `id, route_id, owner_id, coalesce(plugin_message_id, 0), coalesce(task_id, 0),
	coalesce(request_text, ''), coalesce(request_message_id, 0), coalesce(chief_session_id, 0), agent_id, target_kind, target_key, target_label, send_queue_id,
	state, created_at, timeout_at, answered_at, finished_at, coalesce(reply_body, ''), draft_id, error, owner_replied_at,
	coalesce(pr_head_sha, ''), one_way, heads_up, redraft, coalesce(batch_id, ''), coalesce(target_host, ''), coalesce(paste_sha256, ''),
	answered_unconfirmed, coalesce(call_invite_id, 0), coalesce(from_host, ''), coalesce(from_session, ''), by_conversation`

// routeDest is routeCols' scan destinations in r, its state into st.
func routeDest(r *Route, st *string) []any {
	return []any{&r.ID, &r.RouteID, &r.OwnerID, &r.MessageID, &r.TaskID, &r.RequestText, &r.RequestMessageID, &r.ChiefSessionID, &r.AgentID, &r.TargetKind, &r.TargetKey, &r.TargetLabel,
		&r.SendQueueID, st, &r.CreatedAt, &r.TimeoutAt, &r.AnsweredAt, &r.FinishedAt, &r.ReplyBody, &r.DraftID, &r.Error, &r.OwnerRepliedAt,
		&r.PRHeadSHA, &r.OneWay, &r.HeadsUp, &r.Redraft, &r.BatchID, &r.TargetHost, &r.PasteSHA256, &r.AnsweredUnconfirmed, &r.CallInviteID, &r.FromHost, &r.FromSession, &r.ByConversation}
}

func scanRoute(row pgx.Row) (Route, error) {
	var r Route
	var st string
	err := row.Scan(routeDest(&r, &st)...)
	r.State = RouteState(st)
	return r, err
}

func clampRouteError(msg string) string {
	if len(msg) > MaxRouteError {
		return strings.ToValidUTF8(msg[:MaxRouteError], "")
	}
	return msg
}

// CreateRoute opens a route for message messageID, by chief agent chiefID of
// owner ownerID, to target, answerable until timeout from now. The message
// must be one delivered (or being delivered) to that chief (DeliveredTo), with
// no reply already approved and in flight, and not already routed
// (ErrAlreadyRouted). A message marked no_reply makes a ONE-WAY route
// (Route.OneWay); CreateRouteFrom says when it is refused instead.
func (s *PGStore) CreateRoute(ctx context.Context, chiefID, ownerID, messageID int64, target RouteTarget, timeout time.Duration) (Route, error) {
	return s.CreateRouteFrom(ctx, chiefID, ownerID, messageID, target, timeout, RouteOrigin{})
}

// CreateRouteFrom is CreateRoute made by origin: the same checks, row and
// audit, with routed_via on the audit row when origin is not the chief.
// chiefID is still the chief the message was delivered to — the route's
// agent_id, so the relay files its draft as that chief's and a hand-back goes
// to that chief — whoever made the route.
//
// A route muster makes (RouteOrigin.ByMuster: by thread or by pull request)
// takes a queued message, handing it to the chief in the same transaction:
// docs/plugins.md#a-reply-on-a-thread-a-session-started.
//
// 🔴 A no_reply MESSAGE IS ROUTED ONE-WAY BY THE CHIEF ONLY (origin zero) — and
// by an approved routing rule (RouteViaRule), which does what the chief's
// route_to_session would — and by a route by pull request (RouteViaPR): a
// no_reply review is never answered by mail (Route.ReviewTakesNoMail).
// Every other origin — the owner's door, a route by thread — still refuses it
// (ErrNoReply), as does a TASK EVENT (IsTaskEvent: its task is routed with
// task_id instead). The route is marked one_way in its row, so 0087's check
// forbids it a reply draft.
func (s *PGStore) CreateRouteFrom(ctx context.Context, chiefID, ownerID, messageID int64, target RouteTarget, timeout time.Duration, origin RouteOrigin) (Route, error) {
	if chiefID <= 0 || ownerID <= 0 {
		return Route{}, invalid("the agent has no owner")
	}
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		m, inFlight := lockMessage(ctx, tx, messageID, 0)
		if inFlight != nil && !errors.Is(inFlight, ErrReplyInFlight) {
			return inFlight
		}
		if origin.ByMuster() {
			if m.Status != StatusQueued {
				return ErrNotFound
			}
			var err error
			if m, err = scanMessage(tx.QueryRow(ctx, `UPDATE plugin_messages SET status = 'delivered', agent_id = $2,
				delivered_at = now(), attempts = attempts + 1, last_attempt_at = now()
				WHERE id = $1 RETURNING `+messageCols, messageID, chiefID)); err != nil {
				return err
			}
			if err := audit(ctx, tx, "plugin.delivered", MessageObject(messageID), map[string]any{
				"plugin_id": m.PluginID, "agent_id": chiefID, "outcome": string(StatusDelivered), "routed": true}); err != nil {
				return err
			}
		}
		if !DeliveredTo(m, chiefID, ownerID) {
			return ErrNotFound
		}
		if m.NoReply && ((origin.Via != "" && origin.Via != RouteViaRule && origin.Via != RouteViaPR) || IsTaskEvent(m)) {
			return ErrNoReply
		}
		if origin.HeadsUp && (origin.Via != "" || IsTaskEvent(m)) {
			return invalid("only the chief's own route of a message can be a heads-up")
		}
		if inFlight != nil {
			return inFlight
		}
		if origin.Judged != "" {
			// One judged route per message, under its lock (judged_routes.go).
			if err := unjudgedMessage(ctx, tx, messageID); err != nil {
				return err
			}
		}
		// A heads-up is one-way; on a no_reply message, already one-way, it
		// is no more than that (HeadsUp marks a message that CAN be answered).
		headsUp := origin.HeadsUp && !m.NoReply
		// 🔴 A HEADS-UP IS STICKY: the chief's later route of a message that
		// had a heads-up route is a heads-up too, whatever it asked for. The
		// first heads-up said the decision is the owner's; a two-way re-route
		// (after a time-out, say) would send the new session's answer to an
		// allowlisted sender as the reply. Coerced, not refused, so the
		// hand-back's "route it to another session" still works.
		if !headsUp && !m.NoReply && origin.Via == "" {
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_routes WHERE plugin_message_id = $1 AND heads_up)`,
				messageID).Scan(&headsUp); err != nil {
				return err
			}
		}
		var err error
		r, err = insertRouteTx(ctx, tx, chiefID, ownerID, "plugin_message_id", "message_id", messageID, target, timeout, origin, nil,
			m.NoReply || headsUp, headsUp)
		return err
	})
	return r, err
}

// openRouteStates is the states of an OPEN route: 0021's session_routes_one_open
// and 0053's session_routes_one_open_task predicates, the ones that make
// insertRouteTx answer ErrAlreadyRouted.
const openRouteStates = `state IN ('routed', 'answered')`

// RouteBlocked reports, WITHOUT writing or locking anything, why a route of
// message messageID (or, with taskID > 0, of that task) would be refused as
// already handled: ErrAlreadyRouted for an open route, ErrReplyInFlight for a
// message whose reply is approved and on its way; nil when neither. A read
// ahead of the chief's route (internal/api route_to_session), so a message or
// task already handled elsewhere is refused for THAT before muster resolves a
// target or puts anything in front of the owner. The route's own create
// re-checks under its lock (CreateRouteFrom, CreateTaskRouteFrom).
func (s *PGStore) RouteBlocked(ctx context.Context, messageID, taskID int64) error {
	var open, inFlight bool
	var err error
	if taskID > 0 {
		err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_routes WHERE task_id = $1 AND `+openRouteStates+`)`,
			taskID).Scan(&open)
	} else {
		err = s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM session_routes WHERE plugin_message_id = $1 AND `+openRouteStates+`),
			EXISTS (SELECT 1 FROM plugin_reply_drafts WHERE message_id = $1 AND `+replyInFlight+`)`, messageID).Scan(&open, &inFlight)
	}
	switch {
	case err != nil:
		return err
	case open:
		return ErrAlreadyRouted
	case inFlight:
		return ErrReplyInFlight
	}
	return nil
}

// CreateTaskRouteFrom: see RouteStore. The task must be one ownerID can see
// (row-level security) and owns (0053's session_routes_task_is_owners); a
// task that is neither is ErrNotFound, one already routed ErrAlreadyRouted.
// The caller (internal/api's route_to_session) checks the chief's owner owns
// it first, as every chief task tool does (ownersTask).
func (s *PGStore) CreateTaskRouteFrom(ctx context.Context, chiefID, ownerID, taskID int64, target RouteTarget, timeout time.Duration, origin RouteOrigin) (Route, error) {
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if origin.Judged != "" {
			// One judged route per task event (judged_routes.go).
			if origin.taskEvent, err = lockUnjudgedEvent(ctx, tx, chiefID, ownerID, taskID); err != nil {
				return err
			}
		}
		r, err = insertRouteTx(ctx, tx, chiefID, ownerID, "task_id", "task_id", taskID, target, timeout, origin, nil, false, false)
		var pg *pgconn.PgError
		// Another owner's task (the trigger) and a missing one (the key) alike.
		if errors.As(err, &pg) && ((pg.Code == "23514" && strings.HasPrefix(pg.Message, "session_routes: owner")) ||
			(pg.Code == "23503" && pg.ConstraintName == "session_routes_task_id_fkey")) {
			return ErrNotFound
		}
		return err
	})
	return r, err
}

// insertRouteTx writes one route carrying id in column col (plugin_message_id,
// task_id or, for a request route, request_message_id with req's text and
// session) and its session_route.routed audit row (the id under key), the ONE
// writer of a route row for every kind.
//
// Only a RouteViaPR origin records its round (pr_head_sha): every other route
// has none, whatever its origin carries. oneWay marks a no_reply message's
// route (0087), and its audit row says so.
func insertRouteTx(ctx context.Context, tx pgx.Tx, chiefID, ownerID int64, col, key string, id int64, target RouteTarget, timeout time.Duration, origin RouteOrigin, req *RouteRequest, oneWay, headsUp bool) (Route, error) {
	round := ""
	if origin.Via == RouteViaPR {
		round = origin.HeadSHA
	}
	var text *string
	var sess *int64
	batch := ""
	var invite int64
	if req != nil {
		text, sess, batch, invite = &req.Text, &req.SessionID, req.BatchID, req.CallInviteID
	}
	r, err := scanRoute(tx.QueryRow(ctx, `INSERT INTO session_routes (owner_id, route_id, `+col+`, agent_id,
			target_kind, target_key, target_label, timeout_at, pr_head_sha, request_text, chief_session_id, one_way, batch_id, target_host, heads_up,
			call_invite_id, by_conversation)
		VALUES ($1, $2, $3, $4, $5, $6, $7, now() + make_interval(secs => $8), nullif($9, ''), $10, $11, $12, nullif($13, ''), nullif($14, ''), $15,
			nullif($16::bigint, 0), $17) RETURNING `+routeCols,
		ownerID, NewRouteID(), id, chiefID, target.Kind, target.Key, cutRunes(target.Label, 200), timeout.Seconds(), round, text, sess, oneWay, batch, target.Host, headsUp,
		invite, origin.Via == RouteViaConversation))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Code == "23505" && (pg.ConstraintName == "session_routes_one_open" ||
		pg.ConstraintName == "session_routes_one_open_task" || pg.ConstraintName == "session_routes_one_open_request") {
		return Route{}, ErrAlreadyRouted
	}
	if errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "session_routes_one_route_per_call_invite" {
		// A second route of one invite (two calls racing past the tool's own
		// read, CallInviteRoute): the index decides, and the loser is told so.
		return Route{}, ErrCallInviteRouted
	}
	if err != nil {
		return Route{}, err
	}
	detail := map[string]any{
		key: id, "agent_id": chiefID, "target": target.Kind + ":" + target.Key,
		"timeout_at": r.TimeoutAt.UTC().Format(time.RFC3339)}
	if origin.Via != "" {
		detail["routed_via"] = origin.String()
	}
	if r.PRHeadSHA != "" {
		detail["pr_head_sha"] = r.PRHeadSHA
	}
	if r.ByConversation {
		detail["judged_why"] = StraightJudgedWhy
	}
	if origin.Judged != "" {
		detail["judged_why"] = origin.Judged
		if origin.taskEvent > 0 {
			detail["task_event"] = origin.taskEvent
		}
	}
	if r.OneWay {
		detail["one_way"] = true
	}
	if r.HeadsUp {
		detail["heads_up"] = true
	}
	if r.BatchID != "" {
		detail["batch_id"] = r.BatchID
	}
	if r.CallInviteID != 0 {
		detail["call_invite_id"] = r.CallInviteID
	}
	return r, audit(ctx, tx, "session_route.routed", RouteObject(r.RouteID), detail)
}

// CreateRequestRouteFrom: see RouteStore. The caller (internal/api's
// route_to_session) has already checked that req.MessageID is the owner's
// typed turn in flight on chief chiefID (ownerTurnFor) and req.SessionID its
// session; the store checks only the shape. A request route is always the
// chief's own (no origin): its audit row names the owner's message.
func (s *PGStore) CreateRequestRouteFrom(ctx context.Context, chiefID, ownerID int64, req RouteRequest, target RouteTarget, timeout time.Duration) (Route, error) {
	switch {
	case chiefID <= 0 || ownerID <= 0:
		return Route{}, invalid("the agent has no owner")
	case req.MessageID <= 0 || req.SessionID <= 0:
		return Route{}, invalid("a request route needs the owner's message and the chief's session")
	case strings.TrimSpace(req.Text) == "" || len(req.Text) > MaxRouteRequestBytes:
		return Route{}, invalid("a request route's text is 1 to %d bytes", MaxRouteRequestBytes)
	case req.BatchID != "" && !ValidBatchID(req.BatchID):
		return Route{}, invalid("a batch id is rb_ and 24 hex digits")
	case req.CallInviteID < 0 || (req.CallInviteID != 0 && req.BatchID != ""):
		return Route{}, invalid("a call invite id is positive, and a call-invite route is never a batch member")
	}
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		r, err = insertRouteTx(ctx, tx, chiefID, ownerID, "request_message_id", "owner_message_id", req.MessageID, target, timeout, RouteOrigin{}, &req, false, false)
		return err
	})
	return r, err
}

// CreateSessionRequestRoute: see RouteStore. The caller (internal/api's
// session_route) has already bound req.FromHost / req.FromSession to a
// mirrored session of the owner's through the host's token; the store checks
// the shape. The row has no chief (agent_id NULL) and no owner message: the
// session is its provenance (0240's session_routes_request_check), and its
// audit row names it.
func (s *PGStore) CreateSessionRequestRoute(ctx context.Context, ownerID int64, req SessionRouteRequest, target RouteTarget, timeout time.Duration) (Route, error) {
	switch {
	case ownerID <= 0:
		return Route{}, invalid("a session's request route needs its owner")
	case req.FromHost == "" || req.FromSession == "":
		return Route{}, invalid("a session's request route names the session that sent it")
	case strings.TrimSpace(req.Text) == "" || len(req.Text) > MaxRouteRequestBytes:
		return Route{}, invalid("a request route's text is 1 to %d bytes", MaxRouteRequestBytes)
	case !ValidBatchID(req.BatchID):
		return Route{}, invalid("a session's request route is a batch member: its batch id is rb_ and 24 hex digits")
	}
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		if r, err = scanRoute(tx.QueryRow(ctx, `INSERT INTO session_routes (owner_id, route_id, target_kind, target_key, target_label,
				timeout_at, request_text, batch_id, target_host, from_host, from_session)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6), $7, $8, nullif($9, ''), $10, $11) RETURNING `+routeCols,
			ownerID, NewRouteID(), target.Kind, target.Key, cutRunes(target.Label, 200), timeout.Seconds(), req.Text, req.BatchID,
			target.Host, req.FromHost, req.FromSession)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.routed", RouteObject(r.RouteID), map[string]any{
			"from": req.FromHost + "/" + req.FromSession, "target": target.Kind + ":" + target.Key,
			"timeout_at": r.TimeoutAt.UTC().Format(time.RFC3339), "batch_id": r.BatchID})
	})
	return r, err
}

// WaitingSessionRoutes: see RouteStore. Row-level security scopes it to the
// principal's routes.
func (s *PGStore) WaitingSessionRoutes(ctx context.Context, host, session string, sent bool) (int, error) {
	q := `SELECT count(*) FROM session_routes WHERE from_host = $1 AND from_session = $2
		AND state = 'routed' AND timeout_at > now()`
	if !sent {
		q = `SELECT count(*) FROM session_routes WHERE from_session IS NOT NULL AND target_kind = 'mirror'
			AND target_host = $1 AND target_key = $2 AND state = 'routed' AND timeout_at > now()`
	}
	var n int
	err := s.pool.QueryRow(ctx, q, host, session).Scan(&n)
	return n, err
}

// SessionRouteSentAction is a session_route call's own audit action.
const SessionRouteSentAction = "session_route.sent"

// AuditSessionRouteSent: see RouteStore.
func (s *PGStore) AuditSessionRouteSent(ctx context.Context, batchID string, detail map[string]any) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		return audit(ctx, tx, SessionRouteSentAction, "route-batch:"+batchID, detail)
	})
}

// FinishSessionRoute: see RouteStore. internal/api's relayRoute calls it once a
// session's request route is answered: relayed, with NO hand-back — nothing
// is delivered anywhere; the answer stays on the row for the sending session.
// A route already relayed is returned as it is; one not answered is
// ErrRouteNotAnswered, any other route ErrRouteNotFound.
func (s *PGStore) FinishSessionRoute(ctx context.Context, routeID string) (Route, error) {
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		switch {
		case !cur.IsSessionRequest():
			return ErrRouteNotFound
		case cur.State == RouteRelayed:
			return nil
		case cur.State != RouteAnswered:
			return ErrRouteNotAnswered
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'relayed', finished_at = now(), handback = NULL
			WHERE route_id = $1 RETURNING `+routeCols, routeID)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.relayed", RouteObject(routeID), map[string]any{
			"from": cur.FromHost + "/" + cur.FromSession, "batch_id": cur.BatchID})
	})
	return r, err
}

// FinishAnswerToChiefRoute: see RouteStore. internal/api's relayRoute calls it
// once a request or one-way route is answered; a route already relayed is
// returned as it is (its answer already owed, or delivered), one not answered
// is ErrRouteNotAnswered, and any other route ErrRouteNotFound.
func (s *PGStore) FinishAnswerToChiefRoute(ctx context.Context, routeID string) (Route, error) {
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		switch {
		case !cur.AnswersToChief():
			return ErrRouteNotFound
		case cur.State == RouteRelayed:
			return nil
		case cur.State != RouteAnswered:
			return ErrRouteNotAnswered
		}
		owed, detail := RouteRequestAnswerOwed, map[string]any{
			"owner_message_id": cur.RequestMessageID, "chief_session_id": cur.ChiefSessionID}
		if cur.OneWay {
			owed, detail = RouteOneWayAnswerOwed, map[string]any{"message_id": cur.MessageID, "one_way": true}
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'relayed', finished_at = now(), handback = $2
			WHERE route_id = $1 RETURNING `+routeCols, routeID, owed)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.relayed", RouteObject(routeID), detail)
	})
	return r, err
}

// FinishTaskRoute: see RouteStore. internal/api's relayRoute calls it once the
// answer is on the task (notes.Store.AddCommentOnce: a retried relay finds the
// comment there and writes none). A route already relayed is returned as it
// is; one not answered is ErrRouteNotAnswered.
func (s *PGStore) FinishTaskRoute(ctx context.Context, routeID string) (Route, error) {
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		switch {
		case !cur.IsTask():
			return ErrRouteNotFound
		case cur.State == RouteRelayed:
			return nil
		case cur.State != RouteAnswered:
			return ErrRouteNotAnswered
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'relayed', finished_at = now()
			WHERE route_id = $1 RETURNING `+routeCols, routeID)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route.relayed", RouteObject(routeID), map[string]any{"task_id": cur.TaskID})
	})
	return r, err
}

// RoutableMessages is the principal's newest inbound plugin messages that a
// route can take — handed to a chief that still exists (agent_id set, which
// 0015 allows only on a delivering, delivered or unconfirmed row) and not
// no_reply (which every task event and notice muster routed itself is: their
// writers refuse one that is not) — newest first (by id), at most limit, each
// with its plugin's label and its LATEST route, if any. Row-level security
// scopes it to the principal.
func (s *PGStore) RoutableMessages(ctx context.Context, limit int) ([]RoutableMessage, error) {
	if limit <= 0 {
		return []RoutableMessage{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+prefixed("m", messageCols)+`, p.label,
		       coalesce(r.route_id, ''), coalesce(r.state, ''), coalesce(r.target_kind, ''), coalesce(r.target_key, ''),
		       coalesce(r.target_label, ''), r.timeout_at
		  FROM plugin_messages m
		  JOIN plugins p ON p.id = m.plugin_id
		  LEFT JOIN LATERAL (SELECT route_id, state, target_kind, target_key, target_label, timeout_at
		                       FROM session_routes WHERE plugin_message_id = m.id ORDER BY id DESC LIMIT 1) r ON true
		 WHERE NOT m.no_reply AND m.agent_id IS NOT NULL
		 ORDER BY m.id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RoutableMessage{}
	for rows.Next() {
		var rm RoutableMessage
		var mst, rst string
		var timeout *time.Time
		dest := append(messageDest(&rm.Message, &mst), &rm.PluginLabel, &rm.Route.RouteID, &rst,
			&rm.Route.TargetKind, &rm.Route.TargetKey, &rm.Route.TargetLabel, &timeout)
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		rm.Message.Status, rm.Route.State = Status(mst), RouteState(rst)
		if timeout != nil {
			rm.Route.TimeoutAt = *timeout
		}
		if rm.Route.RouteID != "" {
			rm.Route.MessageID = rm.Message.ID
		}
		out = append(out, rm)
	}
	return out, rows.Err()
}

// Route reads one of the principal's routes.
func (s *PGStore) Route(ctx context.Context, routeID string) (Route, error) {
	if !ValidRouteID(routeID) {
		return Route{}, ErrRouteNotFound
	}
	r, err := scanRoute(s.pool.QueryRow(ctx, `SELECT `+routeCols+` FROM session_routes WHERE route_id = $1`, routeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, ErrRouteNotFound
	}
	return r, err
}

// CallInviteRoute is owner's route carrying HQ call invite inviteID, in any
// state (0239 keeps it to one per owner), under the principal's row-level
// security; ok false when there is none.
func (s *PGStore) CallInviteRoute(ctx context.Context, ownerID, inviteID int64) (Route, bool, error) {
	if inviteID <= 0 {
		return Route{}, false, nil
	}
	r, err := scanRoute(s.pool.QueryRow(ctx, `SELECT `+routeCols+` FROM session_routes WHERE owner_id = $1 AND call_invite_id = $2`, ownerID, inviteID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, false, nil
	}
	if err != nil {
		return Route{}, false, err
	}
	return r, true, nil
}

// SetRouteQueued records the send-queue row that carries routeID's message into
// its session (a mirrored target), and the SHA-256 of the block it pastes
// (RoutedPasteSHA256).
func (s *PGStore) SetRouteQueued(ctx context.Context, routeID string, sendQueueID int64, pasteSHA256 string) error {
	_, err := s.pool.Exec(ctx, `UPDATE session_routes SET send_queue_id = $2, paste_sha256 = nullif($3, '') WHERE route_id = $1`, routeID, sendQueueID, pasteSHA256)
	return err
}

// lockRoute is routeID's row, locked.
func lockRoute(ctx context.Context, tx pgx.Tx, routeID string) (Route, error) {
	if !ValidRouteID(routeID) {
		return Route{}, ErrRouteNotFound
	}
	r, err := scanRoute(tx.QueryRow(ctx, `SELECT `+routeCols+` FROM session_routes WHERE route_id = $1 FOR UPDATE`, routeID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, ErrRouteNotFound
	}
	return r, err
}

// lockRouteMessageFirst is lockRoute for a transaction that may also write the
// route's message (settleByMusterTx): it locks the plugin_messages row FIRST,
// then the route, the order every draft write and RelayRoute take them in — a
// writer taking them the other way round can deadlock against those. A route's
// plugin_message_id never changes, so reading it unlocked is safe; a route
// carrying a task has no message to lock.
func lockRouteMessageFirst(ctx context.Context, tx pgx.Tx, routeID string) (Route, error) {
	if !ValidRouteID(routeID) {
		return Route{}, ErrRouteNotFound
	}
	var messageID int64
	err := tx.QueryRow(ctx, `SELECT coalesce(plugin_message_id, 0) FROM session_routes WHERE route_id = $1`, routeID).Scan(&messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, ErrRouteNotFound
	}
	if err != nil {
		return Route{}, err
	}
	if messageID != 0 {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM plugin_messages WHERE id = $1 FOR UPDATE`, messageID); err != nil {
			return Route{}, err
		}
	}
	return lockRoute(ctx, tx, routeID)
}

// FailRoute ends an OPEN route as failed, recording why (the message could not
// be put into the session, or its window moved on) and, when handBack is not
// "", the hand-back it owes the chief. A route that is no longer open is
// returned unchanged, and owes nothing new.
func (s *PGStore) FailRoute(ctx context.Context, routeID, why, handBack string) (Route, error) {
	var r Route
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		if cur.State != RouteRouted && cur.State != RouteAnswered {
			return nil
		}
		r, err = failRouteTx(ctx, tx, cur, why, handBack)
		return err
	})
	return r, err
}

// failRouteTx ends cur — locked by the caller, and open — as failed, in tx,
// owing the chief handBack ("" for nothing).
func failRouteTx(ctx context.Context, tx pgx.Tx, cur Route, why, handBack string) (Route, error) {
	r, err := scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'failed', finished_at = now(), error = $2,
		handback = nullif($3, '') WHERE route_id = $1 RETURNING `+routeCols, cur.RouteID, clampRouteError(why), clampHandBack(handBack)))
	if err != nil {
		return Route{}, err
	}
	return r, audit(ctx, tx, "session_route.failed", RouteObject(cur.RouteID), map[string]any{"from": string(cur.State), "why": clampRouteError(why)})
}

// answerUnconfirmedKey marks a context whose route answer the owner's switch
// let through without a step-up card (WithAnswerUnconfirmed).
type answerUnconfirmedKey struct{}

// WithAnswerUnconfirmed is ctx marked so that AnswerRoute records the answer it
// takes as Route.AnsweredUnconfirmed. Only the step-up gate's switch rule sets
// it (internal/api host_stepup.go).
func WithAnswerUnconfirmed(ctx context.Context) context.Context {
	return context.WithValue(ctx, answerUnconfirmedKey{}, true)
}

// AnswerUnconfirmed reports whether ctx carries WithAnswerUnconfirmed's mark.
func AnswerUnconfirmed(ctx context.Context) bool {
	on, _ := ctx.Value(answerUnconfirmedKey{}).(bool)
	return on
}

// AnswerRoute records body as routeID's answer. fresh is false when the route
// was ALREADY answered with exactly this body (a retried reply: the stored
// route is the answer, and nothing changes); any other answer to a route that
// is no longer routed is ErrRouteClosed. body is screened as a reply draft is
// (ScreenDraft), since a message route's answer becomes one — with the
// deployment's deny words for every route but a REQUEST route's, whose answer
// goes only to the owner's own chief, never outward (answerDenyWords).
func (s *PGStore) AnswerRoute(ctx context.Context, routeID, body string) (r Route, fresh bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		if body, err = ScreenDraft(body, s.answerDenyWords(cur)); err != nil {
			return err
		}
		r = cur
		switch cur.State {
		case RouteRouted:
		case RouteAnswered, RouteRelayed, RouteFallback:
			if cur.ReplyBody == body {
				return nil
			}
			return ErrRouteClosed
		default:
			return ErrRouteClosed
		}
		unconfirmed := AnswerUnconfirmed(ctx)
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'answered', answered_at = now(), reply_body = $2,
			answered_unconfirmed = $3 WHERE route_id = $1 RETURNING `+routeCols, routeID, body, unconfirmed)); err != nil {
			return err
		}
		fresh = true
		return audit(ctx, tx, "session_route.answered", RouteObject(routeID), map[string]any{"bytes": len(body), "unconfirmed": unconfirmed})
	})
	return r, fresh, err
}

// answerDenyWords is the deny words route r's answer is screened against: the
// deployment's own names for a route whose answer may leave muster (a message
// route's reply draft; a task route's comment, which a task reference may queue
// to its upstream), none for a route whose answer stays inside muster: the
// owner's chief's (Route.AnswersToChief: a request route, a one-way route) or
// the sending session's (Route.IsSessionRequest). The rest of ScreenDraft (hidden characters, the agent-text
// patterns such as a credential, the size cap) applies to every route.
func (s *PGStore) answerDenyWords(r Route) []string {
	if r.AnswersToChief() || r.IsSessionRequest() {
		return nil
	}
	return s.denyWords
}

// RelayRoute turns routeID's answer into the reply draft for its message,
// ONCE: approve files it already APPROVED (relayed — the plugin's next claim
// takes it, the owner is not asked), otherwise PENDING for the owner
// (fallback). A route that already became a draft returns that draft and
// files nothing (exactly once). A relay that cannot be made — the chief is
// gone, the message is no_reply, another reply to it is already in flight, a
// pending draft would pass MaxPendingDraftsPerAgent — fails the route, saying
// why, in the same transaction (ErrRouteClosed: exactly one caller gets it).
func (s *PGStore) RelayRoute(ctx context.Context, routeID, agentName string, approve bool) (Route, Draft, error) {
	if err := s.sweep(ctx); err != nil {
		return Route{}, Draft{}, err
	}
	var r Route
	var d Draft
	var failWhy string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		// The MESSAGE lock first, as every draft write takes it (lockMessage),
		// then the route.
		var messageID int64
		if err := tx.QueryRow(ctx, `SELECT plugin_message_id FROM session_routes WHERE route_id = $1`, routeID).Scan(&messageID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrRouteNotFound
			}
			return err
		}
		m, inFlight := lockMessage(ctx, tx, messageID, 0)
		if inFlight != nil && !errors.Is(inFlight, ErrReplyInFlight) {
			return inFlight
		}
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		if cur.DraftID != nil {
			// 🔴 EXACTLY ONCE: it is already a draft.
			d, err = scanDraft(tx.QueryRow(ctx, `SELECT `+draftCols+` FROM plugin_reply_drafts WHERE id = $1`, *cur.DraftID))
			return err
		}
		if cur.State != RouteAnswered {
			return ErrRouteNotAnswered
		}
		switch {
		case cur.AgentID == nil:
			failWhy = "the chief that routed it no longer exists"
		case m.NoReply:
			failWhy = "the message may not be replied to (no_reply)"
		case inFlight != nil:
			failWhy = "another reply to the message is already approved and on its way"
		}
		if failWhy == "" && !approve {
			// FileDraft's cap: a PENDING draft awaits the owner, and one agent may
			// have at most MaxPendingDraftsPerAgent of them (this message's own
			// pending one, superseded below, not counted). Serialised as FileDraft
			// serialises it.
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('plugin_reply_drafts.file'), $1::int)`, int32(*cur.AgentID)); err != nil {
				return err
			}
			var pending int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_reply_drafts
				WHERE agent_id = $1 AND status = 'pending' AND message_id <> $2`, *cur.AgentID, messageID).Scan(&pending); err != nil {
				return err
			}
			if pending >= MaxPendingDraftsPerAgent {
				failWhy = fmt.Sprintf("%d reply drafts already await the owner (the limit is %d)", pending, MaxPendingDraftsPerAgent)
			}
		}
		if failWhy != "" {
			// Failed IN THIS TRANSACTION, under the route's lock: a second relay
			// waiting on it then finds the route failed (ErrRouteNotAnswered),
			// so exactly one caller sees the failure happen.
			r, err = failRouteTx(ctx, tx, cur, failWhy, "its answer could not be sent ("+failWhy+")")
			return err
		}
		// A PENDING draft awaits its plugin's check when the plugin has
		// CapDraftChecks (checkStateFor). An auto-approved one is not checked
		// first: its plugin's own send-time check refuses it, as a failed
		// result (FinishDraft), if it must. Read — and the plugin row locked —
		// BEFORE the supersede locks any draft (checkStateFor's lock order).
		check, err := checkStateFor(ctx, tx, messageID)
		if err != nil {
			return err
		}
		// FileDraft's supersede, with FileDraft's accounting: the count on the
		// filing's audit row.
		tag, err := tx.Exec(ctx, `UPDATE plugin_reply_drafts SET status = 'superseded', decided_at = now()
			WHERE message_id = $1 AND status = 'pending'`, messageID)
		if err != nil {
			return err
		}
		superseded := int(tag.RowsAffected())
		status, q, args := DraftPending, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at, route_id,
				check_state, check_due_at)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6), $7, $8, `+checkDueSQL("$8")+`) RETURNING `+draftCols, []any{check}
		if approve {
			status, q, args = DraftApproved, `INSERT INTO plugin_reply_drafts (owner_id, message_id, agent_id, agent_name, body, expires_at, route_id,
				status, decided_at, approved_at)
			VALUES ($1, $2, $3, $4, $5, now() + make_interval(secs => $6), $7, 'approved', now(), now()) RETURNING `+draftCols, nil
		}
		if d, err = scanDraft(tx.QueryRow(ctx, q, append([]any{cur.OwnerID, messageID, *cur.AgentID, cutRunes(agentName, 100), cur.ReplyBody,
			DraftTTL.Seconds(), routeID}, args...)...)); err != nil {
			return err
		}
		if err := audit(ctx, tx, "plugin.draft.filed", DraftObject(d.ID), map[string]any{
			"message_id": messageID, "agent_id": *cur.AgentID, "route_id": routeID, "superseded": superseded}); err != nil {
			return err
		}
		next := RouteFallback
		if status == DraftApproved {
			next = RouteRelayed
			if err := audit(ctx, tx, "plugin.draft.approved", DraftObject(d.ID), map[string]any{
				"message_id": messageID, "route_id": routeID, "auto": true}); err != nil {
				return err
			}
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = $2, draft_id = $3, finished_at = now()
			WHERE route_id = $1 RETURNING `+routeCols, routeID, string(next), d.ID)); err != nil {
			return err
		}
		return audit(ctx, tx, "session_route."+string(next), RouteObject(routeID), map[string]any{"draft_id": d.ID})
	})
	if err != nil {
		return r, d, err
	}
	if failWhy != "" {
		return r, Draft{}, fmt.Errorf("%w: %s", ErrRouteClosed, failWhy)
	}
	return r, d, nil
}

// TimeOutRoute times routeID out when it is still routed and its deadline has
// passed (on the database's clock). timedOut is false — and nothing changes —
// otherwise. The hand-back it owes says no answer came by the deadline;
// TimedOutUndelivered re-words it once the message is known never to have
// reached the session.
//
// 🔴 A ROUTE WHOSE PASTE HAS NOT HAD ITS CHANCE IS NOT TIMED OUT: its
// deadline moves instead (waitForPaste) while the paste waits in the queue for
// a busy session, up to RouteQueueGiveUp.
//
// 🔴 EXCEPT A PULL-REQUEST REVIEW THE SESSION HAS (Route.IsPRReview, its paste
// SENT): that route is HANDLED, not lost. The review is of the session's own
// pull request, which it acts on in its work; route_reply is optional for it
// (renderRoutedMessageBy says so), so no answer by the deadline is the normal
// end, not a failure. It owes the chief NO hand-back, its error says it was
// delivered (RoutePRDeliveredError), and its message is settled by muster in
// this transaction, so the unrouted sweep raises no "not acted on" ask. A
// review whose paste was NOT sent — still queued, being sent, cancelled,
// failed — times out as every other route does: the session may never have
// had it. Every non-review route is unchanged.
//
// Locks the message row, then the route (lockRouteMessageFirst): the delivered
// branch writes the message.
func (s *PGStore) TimeOutRoute(ctx context.Context, routeID string) (r Route, timedOut bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRouteMessageFirst(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		var due bool
		if err := tx.QueryRow(ctx, `SELECT timeout_at <= now() FROM session_routes WHERE route_id = $1`, routeID).Scan(&due); err != nil {
			return err
		}
		if cur.State != RouteRouted || !due {
			return nil
		}
		if waited, err := waitForPaste(ctx, tx, cur); err != nil || waited.RouteID != "" {
			if waited.RouteID != "" {
				r = waited
			}
			return err
		}
		delivered, err := prReviewPasteSent(ctx, tx, cur)
		if err != nil {
			return err
		}
		if delivered {
			if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'timed_out', finished_at = now(),
				error = $2, handback = NULL WHERE route_id = $1 RETURNING `+routeCols, routeID, RoutePRDeliveredError)); err != nil {
				return err
			}
			timedOut = true
			if err := audit(ctx, tx, "session_route.timed_out", RouteObject(routeID), map[string]any{
				"timeout_at": cur.TimeoutAt.UTC().Format(time.RFC3339), "handled": "pr review delivered"}); err != nil {
				return err
			}
			return settleByMusterTx(ctx, tx, cur.MessageID, prReviewDeliveredSettle(cur), map[string]any{"route_id": routeID})
		}
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET state = 'timed_out', finished_at = now(),
			error = 'no answer before the deadline', handback = $2 WHERE route_id = $1 RETURNING `+routeCols,
			routeID, "no answer came by "+cur.TimeoutAt.UTC().Format(time.RFC3339))); err != nil {
			return err
		}
		timedOut = true
		return audit(ctx, tx, "session_route.timed_out", RouteObject(routeID), map[string]any{
			"timeout_at": cur.TimeoutAt.UTC().Format(time.RFC3339)})
	})
	return r, timedOut, err
}

// A ROUTE TO A BUSY SESSION WAITS FOR IT (waitForPaste). A route's paste
// goes through the window's send queue, which pastes only once the session
// has been idle a while; a session that keeps working never goes idle. The
// deadline used to cancel that still-queued paste and hand the item back
// "never delivered", so a task routed to the session already on it was lost
// whenever that session stayed busy for the route's 30 minutes.
const (
	// RouteQueueGiveUp is how long, from the route's creation, a paste still
	// queued for a busy session keeps its route open: past it the route times
	// out as before (the paste cancelled, "never delivered"). A day, as a
	// session wake's own give-up.
	RouteQueueGiveUp = 24 * time.Hour
	// RouteWaitStep is how far each due check moves the deadline of a route
	// whose paste is still queued, and the least time a session has to
	// answer once a waiting route's paste was sent.
	RouteWaitStep = 30 * time.Minute
)

// routeWaitingAudit is the audit action of a deadline moved by waitForPaste:
// what marks a route as one that waited, for the answer window after its paste.
const routeWaitingAudit = "session_route.waiting"

// waitForPaste moves due route cur's deadline instead of timing it out, and
// returns it as updated, when its paste has not had its chance:
//
//   - the paste is still QUEUED (never claimed, so never pasted) or being
//     SENT right now (claimed, its outcome not yet recorded), and the route is
//     younger than RouteQueueGiveUp: the deadline moves to RouteWaitStep from
//     now, never past the give-up. Timing out a route whose paste is mid-send
//     would hand back a message the session is receiving;
//   - the route waited before and its paste was SENT less than RouteWaitStep
//     ago: the deadline moves to RouteWaitStep after the paste, so a paste
//     made just before a moved deadline is not handed back unanswered at once.
//
// A route_many batch member (BatchID) is never moved: its deadline is the
// batch's, which answers in one digest. Every other case returns the zero
// Route, and the caller times the route out as before. Moving a deadline is
// always safe against a concurrent claim of the row: the route stays routed.
func waitForPaste(ctx context.Context, tx pgx.Tx, cur Route) (Route, error) {
	if cur.SendQueueID == nil || cur.BatchID != "" {
		return Route{}, nil
	}
	var state string
	var finished *time.Time
	err := tx.QueryRow(ctx, `SELECT state, finished_at FROM send_queue WHERE id = $1`, *cur.SendQueueID).Scan(&state, &finished)
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, nil
	}
	if err != nil {
		return Route{}, err
	}
	var row pgx.Row
	switch state {
	case "queued", "sending": // sendqueue.Queued and Sending, spelled in SQL as prReviewPasteSent spells "sent"
		row = tx.QueryRow(ctx, `UPDATE session_routes
			SET timeout_at = LEAST(now() + make_interval(secs => $2), created_at + make_interval(secs => $3))
			WHERE route_id = $1 AND created_at + make_interval(secs => $3) > now() RETURNING `+routeCols,
			cur.RouteID, RouteWaitStep.Seconds(), RouteQueueGiveUp.Seconds())
	case "sent":
		var waited bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM audit_log WHERE action = $1 AND object = $2)`,
			routeWaitingAudit, RouteObject(cur.RouteID)).Scan(&waited); err != nil || !waited || finished == nil {
			return Route{}, err
		}
		row = tx.QueryRow(ctx, `UPDATE session_routes SET timeout_at = $3::timestamptz + make_interval(secs => $2)
			WHERE route_id = $1 AND $3::timestamptz + make_interval(secs => $2) > now() RETURNING `+routeCols,
			cur.RouteID, RouteWaitStep.Seconds(), *finished)
	default:
		return Route{}, nil
	}
	r, err := scanRoute(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return Route{}, nil // past the give-up, or the answer window after the paste is over
	}
	if err != nil {
		return Route{}, err
	}
	return r, audit(ctx, tx, routeWaitingAudit, RouteObject(cur.RouteID), map[string]any{"paste": state,
		"timeout_at": cur.TimeoutAt.UTC().Format(time.RFC3339), "moved_to": r.TimeoutAt.UTC().Format(time.RFC3339)})
}

// RoutePRDeliveredError is the error of a pull-request review route that timed
// out after its paste was sent (TimeOutRoute): handled, owing no hand-back.
const RoutePRDeliveredError = "delivered to the session that authored the pull request; no route_reply by the deadline, which a review of its own pull request does not need"

// prReviewDeliveredSettle is the settle reason of r's message once r timed out
// handled (TimeOutRoute).
func prReviewDeliveredSettle(r Route) string {
	return SettledByMuster + "a review of a pull request, delivered to the session that authored it (route " + r.RouteID +
		"), which acts on it in its work; a route_reply was optional"
}

// prReviewPasteSent reports whether cur is a pull-request review route
// (IsPRReview) whose paste the send queue SENT: the one case TimeOutRoute
// treats as handled. "sent" is sendqueue.Sent's value, spelled in SQL here as
// every other cross-table read in this package spells its states; the
// time-out tests in internal/api deliver through the real send queue, so a
// drift fails them.
func prReviewPasteSent(ctx context.Context, tx pgx.Tx, cur Route) (bool, error) {
	if !cur.IsPRReview() || cur.SendQueueID == nil {
		return false, nil
	}
	var sent bool
	err := tx.QueryRow(ctx, `SELECT state = 'sent' FROM send_queue WHERE id = $1`, *cur.SendQueueID).Scan(&sent)
	if errors.Is(err, pgx.ErrNoRows) {
		// Its owner deleted the finished row: not proof it was sent.
		return false, nil
	}
	return sent, err
}

// RouteNeverDeliveredError is a timed-out route's error once its message is
// known never to have been pasted (TimedOutUndelivered).
const RouteNeverDeliveredError = "never delivered: the session stayed busy until the deadline, so its queued message was cancelled"

// routeNeverDeliveredHandBack is the hand-back TimedOutUndelivered owes the
// chief for route r: the session stayed busy until r's deadline.
func routeNeverDeliveredHandBack(r Route) string {
	return "it was never delivered: the session stayed busy until the deadline (" + r.TimeoutAt.UTC().Format(time.RFC3339) +
		"), and its queued message was cancelled unsent"
}

// TimedOutUndelivered records that timed-out routeID's message was NEVER
// pasted into the session: its error becomes RouteNeverDeliveredError and,
// while the chief is still owed its hand-back (TakeHandBack has not taken it),
// the hand-back says so instead of TimeOutRoute's "no answer came by". The
// caller's evidence is a send-queue Cancel that succeeded on the route's row
// AFTER TimeOutRoute: Cancel takes only a row still queued, and a row is
// queued again after a claim only when nothing reached the host
// (sendqueue.Outcome.Superseded), so a successful Cancel is proof no paste
// happened — and, the route being timed_out by then, none can
// (internal/api's sendQueueRoutedGate). noted is false — and nothing changes
// — for a route that is not timed_out.
func (s *PGStore) TimedOutUndelivered(ctx context.Context, routeID string) (r Route, noted bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		if cur.State != RouteTimedOut {
			return nil
		}
		// handback is rewritten only while it is still owed: a hand-back already
		// taken was delivered in TimeOutRoute's words, and is not owed twice.
		if r, err = scanRoute(tx.QueryRow(ctx, `UPDATE session_routes SET error = $2,
			handback = CASE WHEN handback IS NULL THEN NULL ELSE $3 END WHERE route_id = $1 RETURNING `+routeCols,
			routeID, RouteNeverDeliveredError, clampHandBack(routeNeverDeliveredHandBack(cur)))); err != nil {
			return err
		}
		noted = true
		return audit(ctx, tx, "session_route.undelivered", RouteObject(routeID), map[string]any{
			"send_queue_id": cur.SendQueueID})
	})
	return r, noted, err
}

// DueRoute is one route the sweep must act on, and whose: a ROUTED one past
// its deadline (time it out), an ANSWERED one whose relay never happened —
// a crash or an error between the answer's commit and the relay — which would
// otherwise hold the message's one open route forever (relay it again: the
// relay is idempotent), or an ended one that still OWES its chief a hand-back
// (HandBack; deliver it).
type DueRoute struct {
	RouteID  string
	OwnerID  int64
	State    RouteState
	HandBack bool
}

// RelayGrace is how long an answered route may wait for its relay before the
// sweep retries it: longer than any relay that is merely in progress.
const RelayGrace = time.Minute

// ExpiredRoutes is every route the sweep must act on (DueRoute), across every
// owner — ids, owners and states only. Under the system scope (internal/authz's ledger
// names this one method): each is then timed out AS ITS OWNER (TimeOutRoute).
func (s *PGStore) ExpiredRoutes(ctx context.Context) ([]DueRoute, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT route_id, owner_id, state, handback IS NOT NULL FROM session_routes
		WHERE (state = 'routed' AND timeout_at <= now())
		   OR (state = 'answered' AND answered_at <= now() - make_interval(secs => $1))
		   OR handback IS NOT NULL
		ORDER BY id`, RelayGrace.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (DueRoute, error) {
		var d DueRoute
		var st string
		err := row.Scan(&d.RouteID, &d.OwnerID, &st, &d.HandBack)
		d.State = RouteState(st)
		return d, err
	})
}

// RoutedPaste is one route still `routed` whose message has a send-queue row
// (SendQueueID), and whose: what the sweep needs to see whether that row was
// cancelled or its target window is gone (internal/api's routedPastePass).
type RoutedPaste struct {
	RouteID     string
	OwnerID     int64
	TargetKind  string
	TargetKey   string
	SendQueueID int64
}

// RoutedPastes is every RoutedPaste, across every owner — ids, owners, targets
// and row ids only. Under the system scope (internal/authz's ledger names this
// method): each is then read and, when it must end, failed AS ITS OWNER.
func (s *PGStore) RoutedPastes(ctx context.Context) ([]RoutedPaste, error) {
	rows, err := s.pool.Query(authz.System(ctx), `SELECT route_id, owner_id, target_kind, target_key, send_queue_id
		FROM session_routes WHERE state = 'routed' AND send_queue_id IS NOT NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (RoutedPaste, error) {
		var p RoutedPaste
		err := row.Scan(&p.RouteID, &p.OwnerID, &p.TargetKind, &p.TargetKey, &p.SendQueueID)
		return p, err
	})
}

// OlderOpenPRRoutes: see RouteStore. A route is origin's pull request's when
// its session_route.routed audit row — written in the transaction that made it
// (insertRouteTx) — records origin's routed_via, which names both the pull
// request and the session ("pr <owner>/<repo>#<n> authored by <session>"). Its
// ROUND is the route row's own pr_head_sha (migration 0070).
//
// 🔴 THE ROUND IS THE KEY, NOT THE PULL REQUEST. One round can arrive as several
// messages (a long review split into parts), each its own route with the SAME
// head commit: those must all reach the session, so a route of origin's own
// head is never among them. "Older" is by ARRIVAL (r.id below the new route's),
// not by commit: muster cannot order head commits, so a late review of an older
// head returns a newer head's earlier route (SupersedeRoute then leaves its
// message unsettled unless its paste was sent). A review route made before 0070
// has no round (NULL) and IS DISTINCT FROM any: another round. Only a RouteViaPR origin with a round
// has any: every other is nil. Row-level security scopes both tables to the
// principal.
func (s *PGStore) OlderOpenPRRoutes(ctx context.Context, routeID string, origin RouteOrigin) ([]Route, error) {
	if origin.Via != RouteViaPR || origin.HeadSHA == "" || !ValidRouteID(routeID) {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+routeCols+` FROM session_routes r
		WHERE r.state = 'routed' AND r.target_kind = $1 AND r.target_key = $2
		  AND r.id < (SELECT n.id FROM session_routes n WHERE n.route_id = $3)
		  AND r.pr_head_sha IS DISTINCT FROM $5
		  AND EXISTS (SELECT 1 FROM audit_log a WHERE a.action = 'session_route.routed'
		              AND a.object = 'session_route:' || r.route_id AND a.detail->>'routed_via' = $4)
		ORDER BY r.id`, RouteTargetMirror, origin.Session, routeID, origin.String(), origin.HeadSHA)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Route, error) { return scanRoute(row) })
}

// SupersedeRoute: see RouteStore. The caller (internal/api's
// supersedePRRoutes) cancels the route's paste when it is still queued, AFTER
// this: a delivery that claims the row in between finds the route closed and
// pastes nothing (sendQueueRoutedGate). A route already answered is left to its
// relay.
//
// 🔴 ONLY A ROUTE WHOSE PASTE WAS SENT IS SETTLED (prReviewPasteSent). The
// supersede falls back to ARRIVAL order when the heads' order is unknown, so a
// late review of an older head can supersede a newer head's route. When that route's paste was
// still queued (or being sent, or never made), the session never had it:
// its message is left unsettled. Superseded by a verified newer head
// (SupersededByNewerHeadError) it raises no "not acted on" ask
// (supersededByNewerHead, unrouted.go); superseded by arrival alone it still
// does. Locks the message row, then the route (lockRouteMessageFirst).
func (s *PGStore) SupersedeRoute(ctx context.Context, routeID, why, settle string) (r Route, superseded bool, err error) {
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRouteMessageFirst(ctx, tx, routeID)
		if err != nil {
			return err
		}
		r = cur
		if cur.State != RouteRouted {
			return nil
		}
		sent, err := prReviewPasteSent(ctx, tx, cur)
		if err != nil {
			return err
		}
		if r, err = failRouteTx(ctx, tx, cur, why, ""); err != nil {
			return err
		}
		superseded = true
		if !sent {
			return nil
		}
		return settleByMusterTx(ctx, tx, cur.MessageID, settle, map[string]any{"route_id": routeID})
	})
	return r, superseded, err
}

// MaxHandBack bounds a recorded hand-back reason (0021's cap).
const MaxHandBack = 2048

func clampHandBack(s string) string {
	if len(s) <= MaxHandBack {
		return s
	}
	return strings.ToValidUTF8(s[:MaxHandBack], "")
}

// OwesHandBack: see RouteStore. A route the principal cannot see owes nothing.
func (s *PGStore) OwesHandBack(ctx context.Context, routeID string) (bool, error) {
	if !ValidRouteID(routeID) {
		return false, nil
	}
	var owed bool
	err := s.pool.QueryRow(ctx, `SELECT handback IS NOT NULL FROM session_routes WHERE route_id = $1`, routeID).Scan(&owed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return owed, err
}

// HandBackOwed: see RouteStore. A route the principal cannot see owes nothing.
func (s *PGStore) HandBackOwed(ctx context.Context, routeID string) (string, bool, error) {
	if !ValidRouteID(routeID) {
		return "", false, nil
	}
	var reason *string
	err := s.pool.QueryRow(ctx, `SELECT handback FROM session_routes WHERE route_id = $1`, routeID).Scan(&reason)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && reason == nil {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return *reason, true, nil
}

// TakeHandBack clears routeID's owed hand-back and returns it with the route,
// under the route's lock: of two takers, exactly one gets ok.
func (s *PGStore) TakeHandBack(ctx context.Context, routeID string) (Route, string, bool, error) {
	var r Route
	var reason *string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		cur, err := lockRoute(ctx, tx, routeID)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT handback FROM session_routes WHERE id = $1`, cur.ID).Scan(&reason); err != nil {
			return err
		}
		if reason == nil {
			return nil
		}
		r = cur
		_, err = tx.Exec(ctx, `UPDATE session_routes SET handback = NULL WHERE id = $1`, cur.ID)
		return err
	})
	if err != nil || reason == nil {
		return Route{}, "", false, err
	}
	return r, *reason, true, nil
}
