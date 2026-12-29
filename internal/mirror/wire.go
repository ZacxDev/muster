// Package mirror is the server half of MIRRORED sessions: tmux sessions that live
// on an operator's own machines (a workstation, a laptop) and appear in muster's
// sidebar and session switcher beside its provisioned agents, so the list is complete.
//
// 🔴 A MIRRORED SESSION IS NOT AN AGENT. Nothing about it is persisted: the hub
// holds each connected host's session list IN MEMORY, keyed by the host's token
// OWNER and host name, and the sidebar renders it from there. No agents row,
// no kind, no chat, no lifecycle — so it can never be dispatched, deleted,
// chatted with, or mistaken for an agent by name (a tmux session named "chief"
// is not the chief). The only table is mirror_tokens (migration 0008).
//
// It is an OPTIONAL PLUGIN, off unless MUSTER_MIRROR=1. The other half is the
// `muster-mirror` binary (internal/cmd/host, internal/mirrorhost), installed only
// on the machines whose sessions should be mirrored.
//
// 🔴 THE HOST DIALS OUT; muster NEVER DIALS IN. muster holds no SSH key, no
// address and no inbound route to any host. A host's muster-mirror opens ONE
// WebSocket to muster (GET /mirror/connect), authenticated by a per-host mirror
// token, registers its session list on it, and serves terminal attaches that
// muster multiplexes back down the same connection. Nothing crosses from muster
// to the host but the tunnel's own frames: no muster credential, no agent token,
// no configuration.
//
// This file is the WIRE, shared by both halves so they cannot disagree about it.
package mirror

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ZacxDev/muster/internal/askq"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/ccsubagents"
	"github.com/ZacxDev/muster/internal/cctranscript"
)

// ProtocolVersion is the newest tunnel version this side speaks.
//
//   - 1: session names, terminals.
//   - 2: adds the RENDERED VIEW — which sessions' panes run Claude Code (Msg.Claude),
//     a transcript stream per open view (watch / events), and pasting a message
//     into such a pane (paste / pasted).
//
// 🔴 THE BUMP IS BACKWARD-COMPATIBLE IN BOTH DIRECTIONS, because hosts and the
// server upgrade at different times:
//
//   - a v2 muster accepts a v1 host (MinProtocolVersion) and speaks v1 to it: its
//     sessions are listed and attachable exactly as before, with no rendered view
//     (nothing v2 is ever sent to it);
//   - a v2 host that reaches a v1 muster is refused with that muster's version
//     error, and retries AT ONCE as v1 (mirrorhost.Client) rather than staying
//     offline until muster is upgraded.
//
// Anything else outside [MinProtocolVersion, ProtocolVersion] is refused, so a
// genuinely skewed pair still fails loudly at connect rather than mid-attach.
const ProtocolVersion = 2

// MinProtocolVersion is the oldest host version this muster accepts.
const MinProtocolVersion = 1

// V1RefusalPrefix is how a v1 muster's refusal of a newer host begins — its
// readHello error, frozen in every v1 build. A v2 host that sees it falls back
// to v1. (A v2 muster never sends it for a version it accepts.)
const V1RefusalPrefix = "mirror: this muster speaks tunnel version 1 and the host sent "

// ConnectPath is the route a host's muster-mirror dials.
const ConnectPath = "/mirror/connect"

// TokenPrefix starts every mirror token. It is how an operator (and a leak
// scanner) recognises one, and how muster-mirror refuses a pasted credential
// that is plainly something else — the hook token or an agent's token.
const TokenPrefix = "mmt_"

// MaxFrame bounds one WebSocket message in either direction. A pty read is at
// most a few KiB; a control message is a session list. Both ends set it as the
// read limit (coder/websocket defaults to 32 KiB, which a burst of terminal
// output can exceed).
const MaxFrame = 1 << 20

// MaxSessions bounds the SESSION list a per-session host may register (a
// muster-mirror from before per-window registration; Msg.Sessions). A host with
// more is truncated to this many, sorted, so the set is stable between
// refreshes. A per-window host is bounded by MaxWindows instead.
const MaxSessions = 64

// MaxWindows bounds the WINDOW list one host may register (Msg.Windows). A host
// with more is truncated to this many in (session, index) order, so the set is
// stable between refreshes.
//
// 🔴 IT REPLACES MaxSessions FOR A PER-WINDOW HOST, AND THE NUMBER IS A DECISION:
// one entry per tmux WINDOW is several times one per session (an operator runs
// one coding agent per window), and 64 was already exceeded by a real host. 512
// leaves that host room to grow several-fold.
//
// 🔴 IT IS ALSO A SIZE, AND THE SIZE IS WHAT CAPS IT. The whole list travels in
// ONE message, and a message over MaxFrame ends the connection. A count is not
// a size — JSON writes some bytes six-fold (`<` is \u003c) — so the bound that
// matters is the WORST-CASE encoding of MaxWindows entries, each field at its
// own limit, beside the per-session fields at theirs: it must stay within
// MaxFrame. TestTheLargestWindowListFitsOneFrame measures that, so raising
// this number (or a field's limit) past what fits fails there rather than on a
// host with many windows.
const MaxWindows = 512

// MaxCommand bounds Window.Command, in bytes.
const MaxCommand = 32

// ViewSessionPrefix starts the name of every tmux session muster-mirror itself
// creates: the short-lived session a terminal viewer attaches to, holding a
// link to the one window it shows, so that viewing a window never moves the
// operator's own current window (internal/mirrorhost). Such a session is never
// registered, on either side.
const ViewSessionPrefix = "muster-view-"

// MaxStreamsPerHost bounds the terminals open on one host at once.
const MaxStreamsPerHost = 8

// MaxHosts bounds the hosts connected to one muster at once (all owners).
const MaxHosts = 64

// Message types. Host → muster: hello, sessions, closed. muster → host:
// welcome, open, resize, close. Binary frames carry terminal bytes in both
// directions (see EncodeData).
const (
	TypeHello    = "hello"
	TypeWelcome  = "welcome"
	TypeSessions = "sessions"
	TypeOpen     = "open"
	TypeResize   = "resize"
	TypeClose    = "close"
	TypeClosed   = "closed"

	// v2. muster → host: watch (open a transcript stream), paste. Host → muster:
	// events (a batch of one stream), pasted (a paste's outcome). A watch is
	// ended like a terminal — close / closed — and shares the stream id space.
	TypeWatch  = "watch"
	TypeEvents = "events"
	TypePaste  = "paste"
	TypePasted = "pasted"

	// Scrolling a pane's history (tmux copy-mode). muster → host: scroll. Host →
	// muster: scrolled (its outcome). Sent only to a host that advertised
	// Msg.PaneScroll — see that field for the compatibility.
	TypeScroll   = "scroll"
	TypeScrolled = "scrolled"

	// Answering an AskUserQuestion picker by keys (askanswer.go). muster →
	// host: answer (Msg.Ask). Host → muster: answered (its outcome, with
	// Msg.Refusal naming the kind of refusal). Sent only to a host that
	// advertised Msg.AskAnswer.
	TypeAnswer   = "answer"
	TypeAnswered = "answered"

	// Dismissing an AskUserQuestion picker (askcancel.go). muster → host:
	// cancel-ask — the window only (ID, Session, Window): it carries NO keys,
	// and the host's one response to it is a single Escape into that pane's
	// picker. Host → muster: ask-cancelled (its outcome: Msg.Refusal naming
	// the kind of refusal; on success, Msg.Text a note, "" for none). Sent
	// only to a host that advertised Msg.AskCancel.
	TypeCancelAsk    = "cancel-ask"
	TypeAskCancelled = "ask-cancelled"
)

// Msg is every control message on the tunnel, as one JSON text frame.
type Msg struct {
	Type    string `json:"type"`
	Version int    `json:"version,omitempty"`
	// Host is the registering host's name (hello only). It must equal the host
	// the presented token was minted for.
	Host string `json:"host,omitempty"`
	// Sessions is the host's full tmux session list (hello, sessions).
	Sessions []string `json:"sessions,omitempty"`
	// Labels (hello, sessions) is an optional DISPLAY name per session —
	// session → label, e.g. "scratch13" → "mango:1" (the host's codename for the
	// session plus its active window). Display only: a session is still
	// addressed by its name everywhere (opens, URLs), because a label changes
	// whenever the active window does.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster's JSON
	// decode ignores the unknown field, and a host that sends none is shown by
	// its raw session names. muster keeps only entries NormalizeLabels accepts
	// and drops the rest — never the hello.
	Labels map[string]string `json:"labels,omitempty"`
	// Activity (hello, sessions) is, per session, WHEN it was last active on
	// the host: Unix seconds, floored to ActivityBucket. muster lists mirrored
	// sessions most recently active first (Ordered), and each card prints it
	// as "active … ago". Ordering and display only — it never addresses
	// anything.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, exactly like Labels: an
	// older muster ignores the field, and a host that sends none is listed in
	// the order it always was (host, then session name). muster keeps only
	// entries NormalizeActivity accepts and drops the rest — never the hello.
	Activity map[string]int64 `json:"activity,omitempty"`
	// Interactive (hello) is the host ADVERTISING that it accepts interactive
	// attaches — muster-mirror's -interactive flag. Without it the host is
	// read-only: muster offers no Interactive switch and refuses a rw attach,
	// and the host refuses one itself.
	Interactive bool `json:"interactive,omitempty"`
	// PanePaste (hello) is the host ADVERTISING that a paste may name a
	// session's ACTIVE PANE whatever runs in it (AnyPane) — a shell, another
	// TUI — and not only a Claude Code pane: what the Terminal view's composer
	// needs for a session with no rendered view. Only an -interactive v2 host
	// whose backend can do it sets it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Labels: an older
	// muster ignores the field and never asks; an older host never sets it, so
	// muster never sends it AnyPane (Hub.Paste) — and if it somehow did, that
	// host would ignore the unknown field and apply its Claude-only rule, which
	// REFUSES a pane that is not Claude Code. The failure direction is "not
	// sent", never "sent somewhere unintended".
	PanePaste bool `json:"panePaste,omitempty"`
	// PaneScroll (hello) is the host ADVERTISING that it scrolls a window's
	// active pane through its history in tmux COPY-MODE (scroll / scrolled):
	// what the Terminal view's drag-to-scroll needs, since the viewer's own tmux
	// client paints only the visible screen and so the browser holds no history.
	// Only an -interactive v2 host whose backend can do it sets it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like PanePaste: an older
	// muster ignores the field and never asks; an older host never sets it, so
	// muster never sends it a scroll and the page draws no gesture at all. (An
	// older host that somehow got one would ignore the unknown type — its read
	// loop has no default case — and muster's wait would time out; it is never
	// sent one.)
	PaneScroll bool `json:"paneScroll,omitempty"`
	// StatusReport (hello) is the host ADVERTISING that it reports each window's
	// Claude Code status (Window.Status). Only a per-window v2 host sets it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like PanePaste: an older
	// muster ignores it; an older host never sets it, and muster then treats
	// every one of its windows' status as unknown — so nothing queued for it is
	// sent (Hub.AgentState says why).
	StatusReport bool `json:"statusReport,omitempty"`
	// CatalogReport (hello) is the host ADVERTISING that it answers a catalog
	// request (TypeCatalog): a window's Claude Code commands and skills, for the
	// composer's `/` menu (catalog.go).
	// Only a v2 host sets it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like PaneScroll: an older
	// muster ignores it and never asks; an older host never sets it, so muster
	// never asks it and the composer offers the built-in commands alone.
	CatalogReport bool `json:"catalogReport,omitempty"`
	// Catalog (cataloged) is the answer to catalog request ID; nil with Error
	// set when the host refused it.
	Catalog *Catalog `json:"catalog,omitempty"`
	// CairnReport (hello) is the host ADVERTISING that it answers an arc read
	// (TypeCairnArc, cairnarc.go). Only a v2 host sets it. Backward-compatible
	// both ways, like CatalogReport.
	CairnReport bool `json:"cairnReport,omitempty"`
	// CairnArc (cairn-arced) is the answer to arc read ID; nil with Error set
	// when the host refused it.
	CairnArc *CairnArc `json:"cairnArc,omitempty"`
	// CairnSearchReport (hello) is the host ADVERTISING that it answers a
	// search (TypeCairnSearch, cairnsearch.go). Only a v2 host sets it; its own
	// capability, since a host that reads arcs may predate it.
	CairnSearchReport bool `json:"cairnSearchReport,omitempty"`
	// CairnQuery (cairn-search) is the query to search for: one argv element
	// on the host, never a shell word.
	CairnQuery string `json:"cairnQuery,omitempty"`
	// CairnSearch (cairn-searched) is the answer to search ID; nil with Error
	// set when the host refused it.
	CairnSearch *CairnSearch `json:"cairnSearch,omitempty"`
	// CairnArcs (cairn-arcs) is, per window id, the arc the host last read
	// for the Claude Code session that window runs — the WHOLE map each time
	// (cairnarcs.go).
	CairnArcs map[string]WindowArc `json:"cairnArcs,omitempty"`
	// ID names one terminal stream (open, resize, close, closed).
	ID uint32 `json:"id,omitempty"`
	// Session is the tmux session an open attaches to.
	Session string `json:"session,omitempty"`
	// ReadOnly asks the host to attach `tmux attach -r` and to drop input.
	ReadOnly bool   `json:"readOnly,omitempty"`
	Cols     uint16 `json:"cols,omitempty"`
	Rows     uint16 `json:"rows,omitempty"`
	// Error is why a stream ended (closed), why a paste failed (pasted), or why
	// a connection is refused.
	Error string `json:"error,omitempty"`

	// ---- v2 ----

	// Claude (hello, sessions) is the subset of Sessions whose active pane runs
	// Claude Code with a transcript the host can read: the sessions muster opens
	// in the rendered view by default.
	Claude []string `json:"claude,omitempty"`
	// Gen names the transcript a watch / events refers to (the Claude Code
	// session id). Offset is a byte offset into it — always a line boundary
	// (cctranscript): a watch's Offset is where to RESUME (honoured only when
	// Gen still names the session's current transcript, else the host backfills),
	// an events' Offset is where the next batch continues from.
	Gen    string `json:"gen,omitempty"`
	Offset int64  `json:"offset,omitempty"`
	// Reset (events): drop what was drawn; Events starts the transcript Gen
	// over (a fresh backfill, a /clear, a rotated or truncated file).
	Reset bool `json:"reset,omitempty"`
	// Busy (events): the session has a turn running.
	Busy bool `json:"busy,omitempty"`
	// StatusSince (events) is the time of the status Busy was read from (Claude Code's
	// statusUpdatedAt; Unix ms on the HOST's clock): the same
	// number the host lists as Window.StatusSince. So a turn end on the stream
	// names the exact status token of the turn's own idle, and muster can tell
	// it from the idle BEFORE the turn without guessing (suggested replies,
	// internal/api's suggestTracker). A status that moved with Busy unchanged
	// (a turn the host never saw busy) is sent as a marker of its own.
	// 🔴 NO VERSION BUMP: an older host never sends it (0), and an older muster
	// ignores it.
	StatusSince int64                `json:"statusSince,omitempty"`
	Events      []cctranscript.Event `json:"events,omitempty"`
	// PromptIndex (events) marks the message that carries the transcript's
	// PROMPT INDEX: Prompts is every prompt in the WHOLE file up to the
	// backfill's end (cctranscript.Prompts), the newest BoundPrompts keeps, and
	// PromptsMore how many earlier ones it dropped. The host sends it once per
	// Reset, as its own events message after the backfill, with no events and
	// the backfill's own Offset and Busy — so the message index can list a
	// prompt the backfill never loaded.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Labels: an older
	// muster ignores the fields and relays the message as an empty batch at an
	// offset it already had; an older host never sends it, and the view lists
	// the prompts on the page and says that is all it can show.
	PromptIndex bool                     `json:"promptIndex,omitempty"`
	Prompts     []cctranscript.PromptRef `json:"prompts,omitempty"`
	PromptsMore int                      `json:"promptsMore,omitempty"`
	// Text is what a paste types into the session's pane.
	Text string `json:"text,omitempty"`
	// AnyPane (paste) asks for the session's ACTIVE pane whatever runs in it.
	// Unset — every paste before this field existed — the host pastes only into
	// a pane it resolves as Claude Code NOW, and refuses otherwise: the rendered
	// view's send must never land a prompt meant for Claude in a shell.
	AnyPane bool `json:"anyPane,omitempty"`
	// Runtime (answer) is the agent runtime an answer is for: "opencode"
	// relays it through opencode's API (OpenCodeReply); "" is Claude Code's
	// picker. A host never trusts it to OPEN anything: it re-checks what runs
	// in the pane NOW. On a PASTE it names a runtime's gated send
	// (RuntimeSpec.GatedSend: "opencode", through its API; "codex", through
	// its queue command), with Since and
	// MessageID; an older host, which never advertised that send, is never
	// sent one.
	Runtime string `json:"runtime,omitempty"`
	// Since (paste, with Runtime) is the window's StatusSince muster decided
	// the gated send on: the host sends only while the window is still idle
	// since exactly then.
	Since int64 `json:"since,omitempty"`
	// MessageID (paste, with Runtime "opencode") is the id the message is
	// posted under (OpenCodeMessageID): the same send retried posts the same
	// id, and opencode admits it once. Codex takes no id from its caller: a
	// "codex" paste's is ignored, and a repeat is a second message.
	MessageID string `json:"messageID,omitempty"`
	// AgentSession (paste, with Runtime) is the session the message was
	// written for — the sender's view's, or a queued row's — which the hub has
	// checked is the one its window list names now (ShownSessionRefusal); so
	// the ONLY session the host may post to: it refuses
	// (PasteRefusalOpenCodeMoved) when the pane resolves to any other now,
	// and refuses a pane bound by verification (Window.AgentBind) when the
	// paste names none. 🔴 BACKWARD-COMPATIBLE BOTH WAYS: an older host
	// ignores it and sends only to launcher-bound panes, as before; an older
	// muster never sends it, and so never reaches a verified pane.
	//
	// On a CLAUDE CODE paste (no Runtime, no AnyPane) it is the Claude
	// session a queued message was queued for (Window.ClaudeSession then),
	// which the hub has checked the window list still names: the host types
	// only while the pane's session (ClaudePane.Gen) is still exactly it,
	// else refuses (PasteRefusalClaudeMoved); "" checks nothing (a person's
	// Send, a row queued before muster recorded it). 🔴 BACKWARD-COMPATIBLE
	// BOTH WAYS: an older host ignores it on a Claude paste (its paste path
	// never reads it), leaving the hub's check against the window list; an
	// older muster never sends it.
	AgentSession string `json:"agentSession,omitempty"`
	// Context (events) is the agent's context fill for the view's header
	// readout, from a runtime that reports it beside its events (opencode:
	// AgentContext). Sent when it changed, and on the batch that ends a
	// Reset's backfill. 🔴 BACKWARD-COMPATIBLE BOTH WAYS: an older muster
	// ignores it (no readout, as before); an older host never sends it.
	Context *AgentContext `json:"context,omitempty"`
	// Lines (scroll) is how far to scroll the pane's history: positive is BACK
	// (tmux scroll-up, older output), negative is forward (scroll-down, toward
	// the live screen). 0 and anything beyond MaxScrollLines either way is
	// refused (ClampScroll is the bound both halves apply).
	Lines int `json:"lines,omitempty"`
	// Refusal (scrolled, answered, pasted) is WHICH KIND of refusal Error is,
	// for muster to act on without reading the host's prose: ScrollRefusalMode
	// or ScrollRefusalUnsupported on scrolled, an AskRefusal* on answered, a
	// PasteRefusal* on pasted; "" for any other (and for every refusal an
	// older host sends — which muster then treats as a plain refusal, never as
	// "this host cannot scroll"). Backward-compatible both ways, like PaneScroll.
	Refusal string `json:"refusal,omitempty"`
	// AskAnswer (hello) is the host ADVERTISING that it types answers into
	// Claude Code's AskUserQuestion picker (TypeAnswer) — an -interactive host
	// whose muster-mirror can. 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH
	// WAYS, like PaneScroll: an older muster ignores it, and an older host
	// never sets it, so muster never sends it an answer (the question is the
	// terminal's to answer there).
	AskAnswer bool `json:"askAnswer,omitempty"`
	// Ask (answer) is what to type: the questions as muster showed them, and
	// one choice per question.
	Ask *AskTyping `json:"ask,omitempty"`
	// AskCancel (hello) is the host ADVERTISING that it dismisses an
	// AskUserQuestion picker with one Escape (TypeCancelAsk) — an -interactive
	// host whose muster-mirror can. 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE
	// BOTH WAYS, like AskAnswer: an older host never sets it, so muster never
	// sends it a cancel (and the card offers none); an older muster ignores it.
	AskCancel bool `json:"askCancel,omitempty"`
	// Keys (answered) is how many keys of the answer's plan the picker has
	// received from muster (askdrive.DriveFrom): what the next answer's
	// AskTyping.Prior is when this one stopped part way. 🔴 NO VERSION BUMP,
	// BACKWARD-COMPATIBLE BOTH WAYS: an older host never sets it (0: nothing
	// muster can vouch for), and an older muster ignores it.
	Keys int `json:"keys,omitempty"`
	// Screen (answered, a refusal) is the pane as the host read it when the
	// answer stopped — plain text, redacted and then capped at MaxAskScreen by the host (CapAskScreen) — for
	// the answer-attempt log (internal/askattempt redacts and caps it again
	// before it is stored). 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH
	// WAYS: an older host never sets it (no snapshot), an older muster
	// ignores it.
	Screen string `json:"screen,omitempty"`
	// OpenCodeAnswer (hello) is the host ADVERTISING that it relays an answer
	// to an opencode ask — a permission request, a question-tool form —
	// through the opencode server's API (opencode_answer.go): an -interactive
	// v2 host that holds an opencode token — the same gate as AskAnswer.
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like AskCancel: an
	// older muster ignores it; an older host never sets it, so muster never
	// sends it an answer, and the ask says to answer it in the terminal.
	OpenCodeAnswer bool `json:"openCodeAnswer,omitempty"`
	// OpenCodeSend (hello) is the host ADVERTISING that it sends a message to
	// an opencode session through the opencode server's API (a paste with
	// Runtime "opencode", docs/design/opencode-first-class.md): an
	// -interactive v2 host started with -opencode-send that holds an opencode
	// token. Only to a window it lists as AgentSend (launcher-bound).
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like OpenCodeAnswer:
	// an older muster ignores it; an older host never sets it, so muster sends
	// it no opencode message and the composer says why.
	OpenCodeSend bool `json:"openCodeSend,omitempty"`
	// CodexSend (hello) is the host ADVERTISING that it sends a message to a
	// Codex conversation through Codex's own queue command (a paste with Runtime
	// "codex", docs/design/codex-first-class.md): an -interactive v2 host started
	// with -codex-send. Only to a window it lists as AgentBind verified.
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like OpenCodeSend: an
	// older muster ignores it and sends Codex nothing; an older host never sets
	// it, so muster sends it no Codex message and the composer says why.
	CodexSend bool `json:"codexSend,omitempty"`
	// CodexAnswer (hello) is the host ADVERTISING that it takes the owner's answer to
	// a Codex ask (codex_asks.go) and sends its form: an -interactive v2 host.
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores it.
	CodexAnswer bool `json:"codexAnswer,omitempty"`
	// CodexAsks (welcome) is muster saying it shows a Codex approval and can answer
	// it. 🔴 A host holds an approval for the owner only on a connection that said so:
	// an older muster would show nothing to answer, while Codex's terminal waited.
	CodexAsks bool `json:"codexAsks,omitempty"`
	// OpenCodeForms (hello) is the host ADVERTISING that it sends a pending
	// opencode question's whole form (TypeOpenCodeForm → TypeOpenCodeFormed,
	// Form) and takes its answer as OpenCodeReply.Picks (opencode_form.go):
	// an -interactive v2 host that holds an opencode token. 🔴 NO VERSION
	// BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores it; an
	// older host never sets it, so muster never asks it for a form.
	OpenCodeForms bool `json:"openCodeForms,omitempty"`
	// Form (opencode-formed) is the form asked for; nil with Error set when
	// refused.
	Form *OpenCodeForm `json:"form,omitempty"`
	// OpenCodeReply (answer, with Runtime "opencode") is the opencode ask to
	// answer and how: the PromptID muster showed (Pending.PromptID) and one of
	// its offered answers (Pending.Offers). An older host, which never
	// advertised OpenCodeAnswer, is never sent one.
	OpenCodeReply *OpenCodeReply `json:"openCodeReply,omitempty"`
	// ResumeSpawn (hello) is the host ADVERTISING that it resumes an ended
	// Claude Code session in a new window (TypeSpawnResume, resume.go): an
	// -interactive v2 host started with -resume-spawn. 🔴 NO VERSION BUMP,
	// BACKWARD-COMPATIBLE BOTH WAYS, like PaneScroll: an older muster ignores
	// it; an older host never sets it, so muster never asks it to resume.
	ResumeSpawn bool `json:"resumeSpawn,omitempty"`
	// ResumeRuntimes (hello) is the OTHER runtimes whose ended sessions this host
	// resumes ("codex", "opencode"), beside ResumeSpawn's Claude Code and under
	// the same -resume-spawn: a spawn-resume then names one in Msg.Runtime.
	// 🔴 An older host names none, so muster never asks it: it would look for a
	// Claude Code session with that id.
	ResumeRuntimes []string `json:"resumeRuntimes,omitempty"`
	// AgentSpawn (hello) is the runtimes this host STARTS for the chief
	// (TypeAgentSpawn, agentspawn.go): -interactive with -agent-spawn, and
	// each runtime's binary found. Empty for every other host.
	AgentSpawn []string `json:"agentSpawn,omitempty"`
	// AgentSpawnSkipPermissions (hello) is the host saying it starts the
	// CLAUDE CODE agents it spawns WITHOUT permission prompts
	// (-agent-spawn-skip-permissions, OFF by default; never on a root mirror,
	// where Claude Code refuses bypassPermissions). It is one bool per host,
	// not per runtime, because Claude Code's is the only wording muster varies
	// by it: an opencode spawn is told it does not ask either way. muster only
	// words its prompts by it (what the agent and the chief are told): the HOST
	// builds the argv, and nothing muster sends changes it. An older host never
	// sets it, and starts in normal permission mode, which is what false reads as.
	AgentSpawnSkipPermissions bool `json:"agentSpawnSkipPermissions,omitempty"`
	// AgentSpawnClones (hello) is the host ADVERTISING that it answers an
	// agent-clones request (TypeAgentClones, clones.go) and honours an
	// agent-spawn's clone hint (AgentSpawnReq.Clone), checked against its own
	// clones. Backward-compatible both ways: an older muster ignores it and
	// sends no hint; an older host never sets it, so muster asks it nothing
	// and sends it no hint (and a hint it was sent anyway it ignores, refusing
	// a repository with several clones as it always did).
	AgentSpawnClones bool `json:"agentSpawnClones,omitempty"`
	// SpawnReady (hello, and TypeSpawnReady) is the host's spawn readiness
	// (spawnready.go): its allow-list, scratch spawns, and whether claude is
	// found and logged in. A hint muster reads, never a gate the host skips.
	// Backward-compatible both ways; nil from an older host reads as unknown.
	SpawnReady *SpawnReadiness `json:"spawnReady,omitempty"`
	// CloneRepo is an agent-clones request's repository (<owner>/<repo>);
	// Clones an agent-clones-list's answer (clones.go).
	CloneRepo string       `json:"cloneRepo,omitempty"`
	Clones    []AgentClone `json:"clones,omitempty"`
	// Dispatch is the host dispatch an agent-spawn / agent-spawned is for, or
	// the one a paste is for (ForDispatch: the host checks the window's tag).
	Dispatch int64 `json:"dispatch,omitempty"`
	// Spawn is an agent-spawn's request; Spawned an agent-spawned's window.
	Spawn   *AgentSpawnReq `json:"spawn,omitempty"`
	Spawned *AgentSpawned  `json:"spawned,omitempty"`
	// AgentClose (hello) is the host ADVERTISING that it ends an agent window
	// on muster's request (TypeAgentClose, agentclose.go): -interactive, and a
	// backend that can close a window. Backward-compatible both ways.
	AgentClose bool `json:"agentClose,omitempty"`
	// CloseReq is an agent-close's window; CloseResult an agent-closed's
	// outcome.
	CloseReq    *AgentCloseReq    `json:"closeReq,omitempty"`
	CloseResult *AgentCloseResult `json:"closeResult,omitempty"`

	// ---- subagent cards (subagents.go) ----

	// SubagentReport (hello) is the host ADVERTISING that it answers a
	// subagent tail request (TypeSubagentTail). Backward-compatible both ways,
	// like CatalogReport.
	SubagentReport bool `json:"subagentReport,omitempty"`
	// SubagentList (events) marks a message carrying the view's subagent
	// summaries: Subagents is the WHOLE list (empty is a list too). Set on
	// every backfill's Reset batch by a host that reports subagents.
	SubagentList bool       `json:"subagentList,omitempty"`
	Subagents    []Subagent `json:"subagents,omitempty"`
	// Agent (subagent-tail) is the subagent whose steps are asked for.
	Agent string `json:"agent,omitempty"`
	// Tail (subagent-tailed) is the answer; nil with Error set when refused.
	Tail *SubagentTail `json:"tail,omitempty"`

	// ---- Claude Code's own input queue (ccqueue.go) ----

	// QueuedList (events) marks a message carrying the messages Claude Code
	// has queued itself: Queued is the WHOLE list, oldest first (empty is a
	// list too). Set on every backfill's Reset batch and resume marker by a
	// host that reads the queue. Backward-compatible both ways, like
	// SubagentList.
	QueuedList bool     `json:"queuedList,omitempty"`
	Queued     []string `json:"queued,omitempty"`

	// ---- the calls still running (running.go) ----

	// RunningList (events) marks a message carrying the session's calls that
	// have no answer yet: Running is the WHOLE list, oldest first (empty is a
	// list too). Only from a runtime whose finished calls cannot be matched to
	// a row drawn earlier (Codex). Backward-compatible both ways.
	RunningList bool                 `json:"runningList,omitempty"`
	Running     []cctranscript.Event `json:"running,omitempty"`

	// ---- per-window registration ----

	// Windows (hello, sessions) is EVERY WINDOW of every session on the host,
	// one entry each: what muster lists when it is present. A host that sends
	// it is a PER-WINDOW host; it still sends Sessions / Labels / Activity /
	// Claude beside it, describing each session by its ACTIVE window exactly as
	// before, for a muster that predates this field.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Labels:
	//   - an older muster's JSON decode ignores the field and lists the host per
	//     session from the fields it always read; it never sends Window, so the
	//     host serves it the session's active window as it always did;
	//   - an older host sends none, and muster lists it per session, addresses it
	//     by session name alone, and never sends it Window.
	// muster keeps only what NormalizeWindows accepts and derives its own
	// per-session view of a per-window host from Windows — never from the
	// host's Sessions, so the two cannot disagree.
	Windows []Window `json:"windows,omitempty"`
	// HostLimit (hello, sessions) is a usage limit the host's Claude Code
	// sessions are under right now, across ALL its Claude windows — the limit
	// is the account's, not a window's, and Windows carries a TurnError on at
	// most MaxTurnErrorWindows of them. nil when none (turnerror.go).
	// Backward-compatible both ways, like Windows' TurnError.
	HostLimit *HostLimit `json:"hostLimit,omitempty"`
	// AgentLimits (hello, sessions) are the usage limits the host's windows of other
	// runtimes are under, each named by the windows it holds (turnerror.go). An older
	// muster ignores them, and an older host sends none.
	AgentLimits []AgentLimit `json:"agentLimits,omitempty"`
	// TmuxServer (hello, sessions) is the identity of the tmux SERVER the
	// listing came from, "<pid>:<start time>" (CleanTmuxServer), "" when the
	// host does not say. 🔴 tmux numbers window ids from @0 again in a new
	// server (measured on 3.7c after a restart), so a window id names ONE
	// window only together with this: a session share link is bound to it
	// (internal/sessionshare), and a host that sends none cannot make one.
	// Backward-compatible both ways: an older muster ignores it, and an older
	// host's windows simply cannot be shared.
	TmuxServer string `json:"tmuxServer,omitempty"`
	// Window (open, watch, paste) is the tmux window id (Window.ID) the request
	// is for, within Session. Empty — every request before this field existed,
	// and every request to a per-session host — is the session's ACTIVE window.
	Window string `json:"window,omitempty"`

	// Repos (repos) is, per window id, the short name of the repository the
	// window works in — the WHOLE map each time (repos.go).
	Repos map[string]string `json:"repos,omitempty"`
	// GitHubRepos (repos) is, per window id, the GitHub <owner>/<name> the
	// window's checkout's origin names — on the same message as Repos, the
	// WHOLE map each time (repos.go).
	GitHubRepos map[string]string `json:"github_repos,omitempty"`

	// Work (work) is, per window id, the subagents and background shells its
	// Claude Code session has running — the WHOLE map each time (work.go).
	Work map[string]WindowWork `json:"work,omitempty"`
	// Colors (colors) is, per window id, the window's tmux identity colour as
	// lowercase #rrggbb — the WHOLE map each time (work.go).
	Colors map[string]string `json:"colors,omitempty"`
	// Outcomes (outcomes) is, per window id, the final reply of an idle
	// opencode window the chief started — the WHOLE map each time (outcomes.go).
	Outcomes map[string]WindowOutcome `json:"outcomes,omitempty"`
	// Previews (previews) is, per window id, how many of its web servers the
	// host offers and how many previews of it are open — the WHOLE map each
	// time (previews.go).
	Previews map[string]WindowPreviews `json:"previews,omitempty"`

	// ---- scheduled host jobs (hostjobs.go) ----

	// Jobs (jobs) is the host's whole declared job list (empty is a list
	// too); JobsError (jobs) why its jobs file could not be read, and then
	// Jobs says nothing.
	Jobs      []HostJob `json:"jobs,omitempty"`
	JobsError string    `json:"jobsError,omitempty"`
	// JobRun (job-run) is which declared job to run, as which run.
	JobRun *JobRunReq `json:"jobRun,omitempty"`
	// JobResult (job-result) is how a run ended.
	JobResult *JobResult `json:"jobResult,omitempty"`

	// ---- the error log (hosterror.go) ----

	// MirrorVersion (hello) is this host's muster-mirror build; ClaudeVersion
	// (hello, sessions) its Claude Code version, when it can tell. Recorded
	// beside the host's errors in muster's error log. Backward-compatible
	// both ways: an older muster ignores them, an older host sends none.
	MirrorVersion string `json:"mirrorVersion,omitempty"`
	ClaudeVersion string `json:"claudeVersion,omitempty"`
	// ErrorReport (welcome) is muster saying it takes this host's error
	// reports (TypeHostError); a host sends none to a muster that did not.
	ErrorReport bool `json:"errorReport,omitempty"`
	// HostError (host-error) is one report.
	HostError *HostErrorReport `json:"hostError,omitempty"`

	// ---- tracing (internal/telemetry) ----

	// Traceparent (every request muster sends a host: open, watch, paste,
	// scroll, catalog, answer, cancel-ask, subagent-tail) is the W3C trace
	// context of the server span that sent it, so the host's spans for the
	// request are children of it — one trace from the browser to the host's
	// transcript read. "" while the server's tracing is off.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS: an older host's JSON
	// decode ignores the field (its spans simply do not exist); a host whose
	// tracing is off ignores it too; an older muster never sends it.
	// TestAnOlderHostIgnoresTheTraceContext drives both directions.
	Traceparent string `json:"traceparent,omitempty"`
}

// Window is one tmux window of a host (Msg.Windows).
//
// 🔴 A WINDOW IS ADDRESSED BY (Session, ID), NEVER BY ITS INDEX. tmux renumbers
// indexes (renumber-windows, move-window, a window closing below it), so an
// index names whatever sits there NOW; the id (@12) is the window's own for as
// long as it exists. Index is carried for DISPLAY only ("Gold:8").
type Window struct {
	// Session is the tmux session the window belongs to.
	Session string `json:"session"`
	// ID is tmux's window id, "@<n>" (#{window_id}).
	ID string `json:"id"`
	// Index is the window's index in its session NOW. Display only.
	Index int `json:"index"`
	// Active: this is its session's current window — the one a request that
	// names only the session reaches.
	Active bool `json:"active,omitempty"`
	// Label is the host's display name, "<codename>:<index>", "" for none
	// (muster then shows "<session>:<index>").
	Label string `json:"label,omitempty"`
	// Activity is when the window was last active (Unix seconds, floored to
	// ActivityBucket); 0 = unknown. Ordering and display only (the sidebar
	// row's recency dot).
	Activity int64 `json:"activity,omitempty"`
	// Claude: the window's active pane runs Claude Code with a transcript the
	// host can read — it has a rendered view.
	Claude bool `json:"claude,omitempty"`
	// Command is what runs in the window's active pane (#{pane_current_command}:
	// "zsh", "opencode", "vim"), "" for unknown. Display and search only.
	Command string `json:"command,omitempty"`
	// Status is what the Claude Code session in the window's pane reports about
	// itself (StatusBusy, StatusIdle, StatusWaiting), "" when unknown — no Claude
	// pane, or one whose status the host cannot read. It is what decides when a
	// QUEUED message may be sent (internal/sendqueue), and only a host that
	// advertised Msg.StatusReport is believed about it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Labels: an older
	// muster ignores the field; an older host never sends it, and never sets
	// StatusReport, so muster treats every window of it as UNKNOWN — and a queued
	// message for it is NOT sent (it fails closed), never sent on a guess.
	Status string `json:"status,omitempty"`
	// StatusSince is WHEN Claude Code last wrote Status, in Unix milliseconds:
	// its sessions file's own statusUpdatedAt, the CLI's clock, not muster's
	// or the host's guess. 0 when unknown. The send queue reads an idle window
	// as idle SINCE this, and sends the next message only once it is later than
	// the last one was handed over: a turn the message started and finished
	// between two host refreshes still moves it.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Status: an older
	// muster ignores it; a host that sends a Status without it is UNKNOWN to the
	// send queue (Hub.AgentState: ErrNoStatusSince) — held, never timed out on a
	// guess.
	StatusSince int64 `json:"statusSince,omitempty"`
	// ClaudeSession is the Claude Code SESSION ID of the conversation in the
	// window's pane (the transcript's own name, Msg.Gen's value), "" when the
	// pane is not Claude Code or the host does not say. It is what a mirrored
	// session's FOCUS is keyed by (internal/focus): the conversation, not the
	// window, so a focus survives tmux reissuing window ids and an operator
	// moving a conversation to another window.
	//
	// 🔴 NO VERSION BUMP, BACKWARD-COMPATIBLE BOTH WAYS, like Status: an older
	// muster ignores it; an older host never sends it, and its windows simply
	// have no focus. Only an id ValidClaudeSession accepts is kept.
	//
	// ⚠ THE TRANSCRIPT PATH IS DELIBERATELY NOT ON THE WIRE. The window list is
	// ONE message within MaxFrame, and with this field at its 64-byte bound its
	// worst case measures 98% of it (1,030,215 of 1,048,576 bytes, with every
	// field this list carries now: TestTheLargestWindowListFitsOneFrame, which
	// logs the figure) — a host path
	// per window does not fit beside it. muster never needs the path: it reads a transcript
	// through the host's own watch (Hub.WatchWindow), which resolves the path
	// on the host.
	ClaudeSession string `json:"claudeSession,omitempty"`
	// OtherClaude are the Claude Code session ids running in the window's
	// OTHER panes (a split), "" never. Only so a session in a non-active pane
	// is recognised as this host's by the mirrored sessions' MCP door
	// (internal/api's mirrorSessionOf); nothing renders them.
	//
	// 🔴 BOUNDED LIST-WIDE, NOT PER WINDOW: at most MaxOtherClaudePerWindow per
	// window and MaxOtherClaude across the whole list (NormalizeWindows), so the
	// list's worst case grows by a few KiB of the frame's last 4%
	// (TestTheLargestWindowListFitsOneFrame encodes it at its bound).
	// Backward-compatible both ways, like ClaudeSession.
	OtherClaude []string `json:"otherClaude,omitempty"`
	// AgentLimit is the usage limit that holds the window, by its place in
	// Msg.AgentLimits counted from 1; 0 for none, and for a Claude Code window
	// (Msg.HostLimit is its own). Its name on the wire is short because every window
	// of a full list can carry it, and that list barely fits a frame.
	AgentLimit int `json:"lim,omitempty"`
	// Pending is what a WAITING Claude session waits on (pending.go): nil
	// unless Claude and StatusWaiting, and on at most MaxPendingWindows windows
	// of a list. Backward-compatible both ways, like ClaudeSession.
	Pending *Pending `json:"pending,omitempty"`
	// Runtime names the agent CLI in the window's active pane when it is NOT
	// Claude Code: RuntimeOpenCode, or "" (Claude Code, which Claude says, or
	// no agent at all). AgentRuntime is the one way to read it. A name muster
	// does not know (an older host's "hermes") is dropped by NormalizeWindows:
	// the window is a plain terminal window.
	//
	// 🔴 "" FOR CLAUDE CODE, NOT "claude", ON PURPOSE: a Claude window's bytes
	// on the wire stay exactly what they were before runtimes existed, and the
	// worst-case window list stays inside MaxFrame
	// (TestTheLargestWindowListFitsOneFrame measures both).
	//
	// 🔴 A WINDOW OF A RUNTIME ON THE WIRE IS NEVER Claude (NormalizeWindows
	// enforces it), so an older muster — which ignores this field — shows it
	// as a plain terminal window, and its only way in, the Terminal view's
	// paste, is refused by the host's paste guard. Backward-compatible both
	// ways, like ClaudeSession.
	Runtime string `json:"runtime,omitempty"`
	// AgentSession is the SESSION ID of the conversation in a non-Claude
	// window's pane (an opencode session id), "" when the host does not say. Bounded by ValidAgentSession,
	// which is wider than a Claude id's 64 bytes. A Claude window's id stays in
	// ClaudeSession (never in both, so a list's worst case grows by one id per
	// window at most). SessionKey is the runtime-qualified key it is stored by.
	// Backward-compatible both ways, like ClaudeSession.
	AgentSession string `json:"agentSession,omitempty"`
	// AgentNote is a line for the person about a window of a runtime on the
	// wire (opencode): why it has NO rendered view ("opencode is not paired on
	// this host…", an ambiguous title, a refused token), or what its view's
	// credential needs (a token about to expire, a failing renewal). On a
	// window that is NOT Claude and names no runtime, it is why a Claude Code
	// pane there has no rendered view (mirrorhost's NoView* lines: its
	// transcript not written yet, not found, ambiguous, or a host that cannot
	// read processes); a Claude window never carries one. "" for
	// none. Bounded (MaxAgentNote bytes, on at most MaxAgentNoteWindows windows
	// of a list) and stripped of control characters by NormalizeWindows.
	// Backward-compatible both ways, like AgentSession.
	AgentNote string `json:"agentNote,omitempty"`
	// AgentNoteCode is the REASON of a Claude Code pane's no-view note
	// (AgentNote on a window that is not Claude and names no runtime), as a
	// code: one of the AgentNote* constants. "" for none — an older host
	// sends only the words, and muster then knows no reason (ClaudeUnmatched
	// is false). Kept only on such a window, and only a known code. It
	// outlives the list-wide note bound (a few bytes): a capped note's window
	// still says why. Backward-compatible both ways, like AgentNote.
	AgentNoteCode string `json:"agentNoteCode,omitempty"`
	// AgentSend: the host sends to this window's session (AgentSession)
	// through its runtime's gated send — an opencode pane started by the
	// launcher (`muster-mirror opencode`), whose session the host knows
	// deterministically. Only a window of a GatedSend runtime naming a session
	// keeps it (NormalizeWindows). A title-matched opencode pane never has it,
	// and is view-only. Backward-compatible both ways, like AgentSession.
	AgentSend bool `json:"agentSend,omitempty"`
	// AgentBind is how a window of a gated-send runtime that is NOT AgentSend
	// (an opencode pane muster's launcher did not start) is bound to its
	// session, as a closed code (agentbind.go): AgentBindVerified — its host
	// verified the binding through opencode's own API and sends to it, but
	// only to a paste that names that very session (Msg.AgentSession) — or
	// why it is not sent to (AgentBindTitleShared, AgentBindArgv,
	// AgentBindStream). "" for none: a launcher-bound window, a window with
	// no view, any other runtime's, and every window of an older host.
	// 🔴 A SEPARATE FIELD FROM AgentSend ON PURPOSE, BACKWARD-COMPATIBLE BOTH
	// WAYS: an older muster ignores it, so such a pane stays view-only there
	// (and its pastes, which name no session, are refused by the host); an
	// older host never sets it.
	AgentBind string `json:"agentBind,omitempty"`
	// LastMessage is when the conversation in the window, of a runtime whose
	// host reads it (RuntimeSpec.LastMessage), last had
	// a MESSAGE — the newest timestamp of a user or assistant row in its
	// transcript that is not meta (mirrorhost's lastMessageReader) — Unix
	// seconds, floored to ActivityBucket; 0 when the window has none or the
	// host did not say. While the session is WORKING (a turn running, waiting
	// on the person, a background shell of its own) it is instead the host's
	// now: Claude Code writes no row then, and a working window must not read
	// as idle (mirrorhost's WireWindows). CardActivity prefers it over Activity.
	//
	// 🔴 WHY: Activity is tmux's #{window_activity}, which a tmux restart (a
	// tmux-resurrect restore) resets for EVERY window to the restore — measured:
	// all 67 windows on one host read "active since the restore", so nothing
	// could ever look idle. A resumed session's transcript is written on start
	// too (attachment and system rows), so a file's mtime is no better; the last
	// MESSAGE's own timestamp is the one that survives both.
	//
	// Backward-compatible both ways, like ClaudeSession: an older muster ignores
	// it (and keeps ordering by Activity); an older host sends none, and muster
	// falls back to Activity.
	LastMessage int64 `json:"lastMessage,omitempty"`
	// TurnError is how the latest turn of an IDLE Claude window ended when it
	// ended in an error Claude Code wrote itself — a usage limit, "Not logged
	// in", an API error (turnerror.go); nil otherwise, and on at most
	// MaxTurnErrorWindows windows of a list. What the send queue holds on.
	// Backward-compatible both ways, like Pending.
	TurnError *TurnError `json:"turnError,omitempty"`
	// LiveCopy is the Claude Code session id of ANOTHER transcript of the same
	// conversation that is still running elsewhere — a `claude --resume` of a
	// conversation that was still open in another client copies it into a new
	// session instead of attaching to it (livecopy.go) — "" for none. Only a
	// Claude window carries one, and only one whose id ValidClaudeSession
	// accepts, on at most MaxLiveCopyWindows windows of a list. muster shows
	// it as a warning on the card and the views (SessionView.LiveCopyWarning).
	// Backward-compatible both ways, like ClaudeSession.
	LiveCopy string `json:"liveCopy,omitempty"`
	// Dispatch is the host dispatch this window was started for: its own
	// @muster-dispatch window option (DispatchOption), 0 for every window the
	// chief did not start. An older muster ignores it.
	Dispatch int64 `json:"dispatch,omitempty"`
	// Started: the agent in this window works in the host's own agents directory, so
	// muster started its session, also when the window has no Dispatch (a session
	// reopened) and muster has no record of it. Such a session never has the owner's
	// powers. Backward-compatible both ways, like Dispatch.
	Started bool `json:"started,omitempty"`
}

// CardActivity is the window's activity as the sidebar and the switcher use
// it — the order, the recency dot and the Idle section, one number: its
// LastMessage when the host reported one, else Activity.
func (w Window) CardActivity() int64 {
	if w.LastMessage > 0 {
		return w.LastMessage
	}
	return w.Activity
}

// The agent runtimes a window can run (Window.AgentRuntime). What muster
// knows of each is its RuntimeSpec (runtime.go); RuntimeOpenCode is there.
const (
	// RuntimeClaude: Claude Code. On the wire it is Window.Claude, never
	// Window.Runtime.
	RuntimeClaude = "claude"
)

// AgentRuntime is the agent CLI in w's active pane: RuntimeClaude, a runtime
// the wire carries as Window.Runtime (RuntimeSpec.OnWire: RuntimeOpenCode,
// RuntimeCodex), or "" for none. What the hub's waiting set, AgentState and the gated-send
// switch key on, instead of w.Claude.
func (w Window) AgentRuntime() string {
	if w.Claude {
		return RuntimeClaude
	}
	if r, ok := wireRuntime(w.Runtime); ok {
		return r.Name
	}
	return ""
}

// Spec is the RuntimeSpec of w's AgentRuntime, false for none.
func (w Window) Spec() (RuntimeSpec, bool) { return LookupRuntime(w.AgentRuntime()) }

// SessionKey is the key w's conversation is stored by (a focus, a route, an
// ask): a Claude session id as itself — exactly the key it always was — and
// another runtime's runtime-qualified, "opencode:<id>" (ValidSessionKey); ""
// when w names no conversation.
func (w Window) SessionKey() string {
	if w.Claude {
		return w.ClaudeSession
	}
	if r, ok := w.Spec(); ok {
		return r.AgentKey(w.AgentSession)
	}
	return ""
}

// agentSessionPattern is a non-Claude session id as the wire carries one
// (Window.AgentSession): 1-128 bytes, wider than a Claude id's 64-byte bound.
var agentSessionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,127}$`)

// ValidAgentSession reports whether id is a non-Claude session id the wire
// carries.
func ValidAgentSession(id string) bool { return agentSessionPattern.MatchString(id) }

// ValidSessionKey reports whether key is a session key muster stores.
func ValidSessionKey(key string) bool { return sessionKeyPattern.MatchString(key) }

// The AgentNote bounds: a note's bytes, and how many windows of one list
// carry one (the frame budget: TestTheLargestWindowListFitsOneFrame).
const (
	MaxAgentNote        = 200
	MaxAgentNoteWindows = 8
)

// The reasons a Claude Code pane has no rendered view (Window.AgentNoteCode;
// mirrorhost's NoView* lines, one code each).
const (
	// AgentNoteNotYet: Claude Code runs and named its session, but has
	// written no transcript for it yet — a NEW conversation (a CLI just
	// started), so not one muster already knows.
	AgentNoteNotYet = "not_yet"
	// AgentNoteNoTranscript: Claude Code runs, holding a conversation the host
	// cannot match to a transcript (none of its own, or only a guess another
	// pane makes too).
	AgentNoteNoTranscript = "no_transcript"
	// AgentNoteNoEnv: Claude Code runs, and its environment could not be
	// read, so which config directory — and so which transcript — is unknown.
	AgentNoteNoEnv = "no_env"
	// AgentNoteNoProcs: the host cannot read its process table at all; the
	// pane only looks like Claude Code.
	AgentNoteNoProcs = "no_procs"
)

// validNoteCode reports whether c is an AgentNote* code.
func validNoteCode(c string) bool {
	return c == AgentNoteNotYet || c == AgentNoteNoTranscript || c == AgentNoteNoEnv || c == AgentNoteNoProcs
}

// ClaudeUnmatched reports whether w is a Claude Code pane holding a
// conversation the host could not match to its transcript (AgentNoteCode
// no_transcript or no_env): a running conversation muster may already know
// by its key. False for a NEW conversation (not_yet), a host that cannot read
// processes (no_procs), and a note with no code (an older host: unknown).
func (w Window) ClaudeUnmatched() bool {
	return w.AgentNoteCode == AgentNoteNoTranscript || w.AgentNoteCode == AgentNoteNoEnv
}

// cleanNote is a note as the wire carries it: control characters made
// spaces, trimmed, cut to MaxAgentNote bytes on a rune boundary.
func cleanNote(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	for len(s) > MaxAgentNote {
		_, size := utf8.DecodeLastRuneInString(s)
		s = s[:len(s)-size]
	}
	return s
}

// The OtherClaude bounds.
const (
	MaxOtherClaudePerWindow = 4
	MaxOtherClaude          = 32
)

// claudeSessionPattern is a Claude Code session id as the wire carries one: a
// UUID in practice, bounded so the window list's worst case stays inside
// MaxFrame. It is the Claude half of SessionKeyPattern, which internal/focus
// and the stored keys' CHECKs (migration 0036) apply.
var claudeSessionPattern = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]{0,63}$`)

// ValidClaudeSession reports whether id is a Claude session id the wire carries.
func ValidClaudeSession(id string) bool { return claudeSessionPattern.MatchString(id) }

// The values of Window.Status: Claude Code's own session status, as its
// sessions file spells it.
const (
	// StatusBusy: a turn is running.
	StatusBusy = "busy"
	// StatusIdle: no turn is running and nothing is being asked of the person.
	StatusIdle = "idle"
	// StatusWaiting: the session is waiting on the person (a permission prompt,
	// a question). Not idle: a message pasted now would answer the prompt.
	StatusWaiting = "waiting"
)

// ClaudeStatusShell is what Claude Code's sessions file says INSTEAD of idle
// while a background shell (a run_in_background Bash task) is still running
// and no turn is (measured in Claude Code 2.1.289: an idle status with a live
// local_bash task is written as "shell"). The prompt is free and takes input
// exactly as when idle, so NormalizeStatus reads it as StatusIdle. Its
// statusUpdatedAt is a real status time: a turn that ends with a background
// shell still running writes "shell" with a newer time, which is what the send
// queue's "newer than the paste" rule waits for.
const ClaudeStatusShell = "shell"

// NormalizeStatus is the Window.Status a sessions-file status is read as: busy,
// idle and waiting as themselves, ClaudeStatusShell as StatusIdle, anything
// else "" (unknown, which never releases a queued message). Both halves apply
// it.
func NormalizeStatus(status string) string {
	switch status {
	case StatusBusy, StatusIdle, StatusWaiting:
		return status
	case ClaudeStatusShell:
		return StatusIdle
	}
	return ""
}

// The v2 bounds. Each is a property of the wire, so both halves read it here.
const (
	// MaxWatchesPerHost bounds the transcript streams open on one host.
	MaxWatchesPerHost = 8
	// MaxBatchEvents and MaxBatchBytes bound one events message: at most this
	// many events, and at most this many bytes of them ENCODED (Batches). Bytes,
	// not a count alone, because JSON escaping can inflate a capped field up to
	// six-fold (`<` is written \u003c), so a count bound alone could exceed
	// MaxFrame and end the whole connection.
	MaxBatchEvents = 64
	MaxBatchBytes  = 256 << 10
	// MaxBackfillEvents bounds a fresh view's history; BackfillWindow is the
	// tail of the transcript file it is read from. The file is never sent
	// wholesale: a viewer gets the recent conversation, not tens of MiB.
	MaxBackfillEvents = 300
	BackfillWindow    = ccsubagents.BackfillWindow // defined in the leaf ccd links too
	// MaxPaste bounds a paste's text.
	MaxPaste = 16 << 10
	// MaxIndexPrompts and MaxIndexBytes bound a prompt index (Msg.Prompts): at
	// most this many prompts, at most this many bytes of them ENCODED — the
	// count alone could not keep a message inside MaxFrame, for the reason
	// MaxBatchBytes gives. The newest are kept (BoundPrompts).
	MaxIndexPrompts = 2000
	MaxIndexBytes   = 512 << 10
	// MaxScrollLines bounds one scroll request either way: a page coalesces a
	// drag into one request per animation frame, and a frame's worth of a fast
	// fling is tens of lines, not hundreds.
	MaxScrollLines = 200
)

// BoundPrompts is the newest of refs that fit the index bounds, in order, and
// how many earlier ones it dropped. A ref with no Line, or whose Line does not
// follow the one before it, is dropped too — not counted, since it names no
// prompt — and every Text is capped again: muster applies this to what a host
// sent as well as the host to what it read.
func BoundPrompts(refs []cctranscript.PromptRef) ([]cctranscript.PromptRef, int) {
	valid := make([]cctranscript.PromptRef, 0, len(refs))
	var last int64
	for _, r := range refs {
		if r.Line <= last {
			continue
		}
		last = r.Line
		r.Text = cctranscript.Cap(r.Text, cctranscript.MaxPromptRefText)
		valid = append(valid, r)
	}
	size, keep := 0, 0
	for i := len(valid) - 1; i >= 0 && keep < MaxIndexPrompts; i-- {
		b, _ := json.Marshal(valid[i])
		if size+len(b)+1 > MaxIndexBytes {
			break
		}
		size += len(b) + 1
		keep++
	}
	return valid[len(valid)-keep:], len(valid) - keep
}

// The kinds of scroll refusal a host names (Msg.Refusal).
const (
	// ScrollRefusalMode: the pane is in a mode other than copy-mode at the top
	// of its stack (a tmux menu, choose-tree, view-mode): nothing scrolls until
	// it is closed. The pane can scroll again later.
	ScrollRefusalMode = "mode"
	// ScrollRefusalUnsupported: this host cannot scroll a pane at all (read-only,
	// or its backend has no copy-mode). The only refusal that means "stop asking".
	ScrollRefusalUnsupported = "unsupported"
)

// ClampScroll is n bounded to [-MaxScrollLines, MaxScrollLines], and ok=false
// for 0 (nothing to scroll). Both halves apply it: muster to what a browser
// asked for, the host again to what muster sent.
func ClampScroll(n int) (int, bool) {
	if n == 0 {
		return 0, false
	}
	return max(-MaxScrollLines, min(MaxScrollLines, n)), true
}

// dataHeader is the stream id prefixed to every binary frame.
const dataHeader = 4

// EncodeData frames terminal bytes for stream id.
func EncodeData(id uint32, p []byte) []byte {
	b := make([]byte, dataHeader+len(p))
	binary.BigEndian.PutUint32(b, id)
	copy(b[dataHeader:], p)
	return b
}

// DecodeData splits a binary frame into its stream id and bytes.
func DecodeData(b []byte) (uint32, []byte, error) {
	if len(b) < dataHeader {
		return 0, nil, fmt.Errorf("mirror: a %d-byte data frame is shorter than its %d-byte header", len(b), dataHeader)
	}
	return binary.BigEndian.Uint32(b), b[dataHeader:], nil
}

// hostPattern is a DNS label, lowercase: what a host is called in a token, a
// hello, an agent name and a card badge.
var hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ErrBadHost is the refusal for a host name that is not a lowercase DNS label.
var ErrBadHost = errors.New("mirror: a host name must be a lowercase DNS label ([a-z0-9-], 1-63 chars, not starting or ending with '-')")

// ValidHost reports whether host is a usable host name.
func ValidHost(host string) error {
	if !hostPattern.MatchString(host) {
		return fmt.Errorf("%w: got %q", ErrBadHost, host)
	}
	return nil
}

// maxSessionName bounds a session name. tmux has no limit of its own; muster
// renders the name, keys a row on it and passes it back to `tmux attach -t`.
const maxSessionName = 128

// ValidSession reports whether name is a session name the tunnel carries: valid
// UTF-8, 1-128 bytes, and no control characters. The name is passed to tmux as
// ONE argv element (never through a shell), behind tmux's `=` exact-match
// prefix, so nothing else about it is interpreted.
func ValidSession(name string) error {
	if name == "" || len(name) > maxSessionName || !utf8.ValidString(name) {
		return fmt.Errorf("mirror: session name %q must be 1-%d bytes of valid UTF-8", name, maxSessionName)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("mirror: session name %q carries a control character", name)
		}
	}
	return nil
}

// MaxLabel bounds a session's display label (Msg.Labels), in bytes.
const MaxLabel = 64

// ValidLabel reports whether label is a display label the tunnel carries: valid
// UTF-8, 1-MaxLabel bytes, no control characters (C0, DEL or C1) and not all
// whitespace. It is rendered as text only, never parsed or passed to tmux.
func ValidLabel(label string) error {
	if strings.TrimSpace(label) == "" || len(label) > MaxLabel || !utf8.ValidString(label) {
		return fmt.Errorf("mirror: label %q must be 1-%d bytes of valid UTF-8, not blank", label, MaxLabel)
	}
	for _, r := range label {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return fmt.Errorf("mirror: label %q carries a control character", label)
		}
	}
	return nil
}

// NormalizeLabels is labels restricted to sessions (a host cannot label a
// session it does not list) with every invalid label dropped; nil when nothing
// is left. Both halves apply it: the host to what it sends, muster to what it
// keeps — muster never trusts the host to have done it.
func NormalizeLabels(labels map[string]string, sessions []string) map[string]string {
	if len(labels) == 0 {
		return nil
	}
	var out map[string]string
	for _, s := range sessions {
		l, ok := labels[s]
		if !ok || ValidLabel(l) != nil {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[s] = l
	}
	return out
}

// ActivityBucket is the granularity of Msg.Activity, in seconds. A session's
// activity is carried and compared floored to it.
//
// 🔴 IT IS THE RE-SEND AND RE-ORDER POLICY, NOT A ROUNDING NICETY. A busy pane's
// raw activity time moves every second; sent raw, every refresh would differ,
// every one would be re-sent, and two busy sessions would swap places in the
// sidebar each time. Floored, a host's map changes at most once per bucket
// per session, sessions active within the same bucket TIE (and keep their
// name order), and the list reorders only when a session falls a whole bucket
// behind another.
const ActivityBucket = 60

// NormalizeActivity is activity restricted to sessions (a host cannot rank a
// session it does not list), each time floored to ActivityBucket; nil when
// nothing is left. An entry that is not a positive time is dropped, and one
// later than now is CAPPED at now — a host whose clock runs ahead ties with
// "active now" rather than outranking every other host forever (now <= 0
// skips the cap). Both halves apply it: the host to what it sends, muster to
// what it keeps.
func NormalizeActivity(activity map[string]int64, sessions []string, now int64) map[string]int64 {
	if len(activity) == 0 {
		return nil
	}
	var out map[string]int64
	for _, s := range sessions {
		v, ok := activity[s]
		if !ok || v <= 0 {
			continue
		}
		if now > 0 && v > now {
			v = now
		}
		if v -= v % ActivityBucket; v <= 0 {
			continue
		}
		if out == nil {
			out = map[string]int64{}
		}
		out[s] = v
	}
	return out
}

// windowIDPattern is a tmux window id.
var windowIDPattern = regexp.MustCompile(`^@[0-9]{1,10}$`)

// maxWindowIndex bounds Window.Index (tmux's own base-index arithmetic stays
// far below it).
const maxWindowIndex = 1 << 20

// ValidWindowID reports whether id is a tmux window id ("@12"): the only thing
// the tunnel carries as a window address, and — being digits behind an `@` —
// safe as one argv element of a tmux target.
func ValidWindowID(id string) error {
	if !windowIDPattern.MatchString(id) {
		return fmt.Errorf("mirror: %q is not a tmux window id (@<n>)", id)
	}
	return nil
}

// IsViewSession reports whether name is one of muster-mirror's own viewer
// sessions (ViewSessionPrefix), which are never listed.
func IsViewSession(name string) bool { return strings.HasPrefix(name, ViewSessionPrefix) }

// validCommand is command when it is a usable Window.Command, else "".
func validCommand(command string) string {
	if command == "" || len(command) > MaxCommand || !utf8.ValidString(command) {
		return ""
	}
	for _, r := range command {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return ""
		}
	}
	return command
}

// NormalizeWindows is in as the tunnel carries it: every entry with a valid
// session and window id, de-duplicated on (session, id), sorted by session,
// then index, then id, and capped at MaxWindows. Within an entry an invalid
// label or command is blanked and the activity is floored and capped exactly
// as NormalizeActivity does; at most ONE window per session stays Active (the
// first in order). A viewer session's windows (IsViewSession) are dropped.
// Both halves apply it: the host to what it sends, muster to what it keeps.
//
// It returns nil for no input and a non-nil empty slice when every entry was
// dropped, so "sent no window list" and "sent one that was all invalid" stay
// distinguishable to the caller.
func NormalizeWindows(in []Window, now int64) []Window {
	if in == nil {
		return nil
	}
	type key struct{ session, id string }
	seen := map[key]bool{}
	out := make([]Window, 0, len(in))
	for _, w := range in {
		if ValidSession(w.Session) != nil || IsViewSession(w.Session) || ValidWindowID(w.ID) != nil ||
			w.Index < 0 || w.Index > maxWindowIndex || seen[key{w.Session, w.ID}] {
			continue
		}
		seen[key{w.Session, w.ID}] = true
		if w.Label != "" && ValidLabel(w.Label) != nil {
			w.Label = ""
		}
		w.Command = validCommand(w.Command)
		// 🔴 A WINDOW OF A RUNTIME ON THE WIRE (opencode) IS NEVER A CLAUDE ONE:
		// a host claiming both gets the more restrictive reading, that
		// runtime's (its own view, no Claude paste).
		// Any runtime name the wire does not carry is dropped — an older
		// host's "hermes" among them: that window is a plain terminal window.
		r, onWire := wireRuntime(w.Runtime)
		unknownRuntime := w.Runtime != "" && !onWire
		if onWire {
			// Its Pending is its own runtime's (boundPending).
			w.Claude, w.ClaudeSession = false, ""
		} else {
			w.Runtime = ""
		}
		if !onWire || r.KeyPrefix == "" || !ValidAgentSession(w.AgentSession) {
			w.AgentSession = ""
		}
		// Only a gated-send runtime's window naming its session can be sent
		// to that way.
		if !onWire || !r.GatedSend || w.AgentSession == "" {
			w.AgentSend = false
		}
		if !onWire || w.AgentLimit < 0 || w.AgentLimit > MaxAgentLimits {
			w.AgentLimit = 0
		}
		w.AgentBind = cleanAgentBind(w, onWire && r.GatedSend)
		// A note says why a window has no rendered view (or what its runtime's
		// credential needs): a window of a runtime on the wire, or a window
		// with NO Claude view whose pane runs Claude Code all the same (the
		// host's NoView lines). A Claude window has its view; it has no note.
		// A note about a runtime muster does not know is that runtime's
		// words: dropped with it.
		if w.AgentNote = cleanNote(w.AgentNote); (!onWire && w.Claude) || unknownRuntime {
			// Its code goes with it: the two never disagree.
			w.AgentNote, w.AgentNoteCode = "", ""
		}
		// Its code names a Claude Code pane's reason: only on a window that is
		// not Claude and names no runtime; only a known one. NOT tied to the
		// note's words: the list-wide bound below (on either side of the wire)
		// may drop those, and the code still says why.
		if w.Claude || w.Runtime != "" || !validNoteCode(w.AgentNoteCode) {
			w.AgentNoteCode = ""
		}
		// A status describes an agent's pane; a window without one has none.
		if w.Status = NormalizeStatus(w.Status); w.AgentRuntime() == "" {
			w.Status = ""
		}
		// And so does its time: none without a status, none before 1970.
		if w.Status == "" || w.StatusSince < 0 {
			w.StatusSince = 0
		}
		// A session id names a Claude pane's conversation; nothing else has one.
		if !w.Claude || !ValidClaudeSession(w.ClaudeSession) {
			w.ClaudeSession = ""
		}
		w.OtherClaude = validOtherClaude(w.OtherClaude, w.ClaudeSession)
		// A live copy is another conversation's id beside a Claude one's.
		if !w.Claude || w.ClaudeSession == "" || !ValidClaudeSession(w.LiveCopy) || w.LiveCopy == w.ClaudeSession {
			w.LiveCopy = ""
		}
		// A dispatch id is a positive row id; anything else names none.
		if w.Dispatch < 0 {
			w.Dispatch = 0
		}
		if w.Activity < 0 {
			w.Activity = 0
		}
		if now > 0 && w.Activity > now {
			w.Activity = now
		}
		w.Activity -= w.Activity % ActivityBucket
		// The same bounds for the last message, which only a window of a
		// runtime whose host reads it has.
		if spec, ok := w.Spec(); !ok || !spec.LastMessage || w.LastMessage < 0 {
			w.LastMessage = 0
		}
		if now > 0 && w.LastMessage > now {
			w.LastMessage = now
		}
		w.LastMessage -= w.LastMessage % ActivityBucket
		out = append(out, w)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Session != b.Session {
			return a.Session < b.Session
		}
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		return a.ID < b.ID
	})
	if len(out) > MaxWindows {
		out = out[:MaxWindows]
	}
	// The list-wide AgentNote bound, after the sort, likewise — in TWO passes:
	// a runtime's notes first (opencode's: why it has no view, a token about
	// to expire), then the "no rendered view" notes of Claude Code panes with
	// what is left. A list of many fresh Claude Code windows must not push a
	// credential warning off its card.
	notes := 0
	for _, runtimeFirst := range []bool{true, false} {
		for i := range out {
			if out[i].AgentNote == "" || (out[i].Runtime != "") != runtimeFirst {
				continue
			}
			if notes++; notes > MaxAgentNoteWindows {
				out[i].AgentNote = ""
			}
		}
	}
	// The list-wide OtherClaude bound, after the sort, so which windows keep
	// theirs does not depend on the host's order.
	others := 0
	for i := range out {
		if others >= MaxOtherClaude {
			out[i].OtherClaude = nil
			continue
		}
		if n := MaxOtherClaude - others; len(out[i].OtherClaude) > n {
			out[i].OtherClaude = out[i].OtherClaude[:n]
		}
		others += len(out[i].OtherClaude)
	}
	boundPending(out)
	boundTurnError(out)
	boundLiveCopy(out)
	active := map[string]bool{}
	for i := range out {
		if out[i].Active {
			if active[out[i].Session] {
				out[i].Active = false
			}
			active[out[i].Session] = true
		}
	}
	return out
}

// ActiveWindow is the window of session a request naming only the session
// reaches: the one marked Active, else (a list with none marked) the session's
// first. ok is false when windows lists none for session. windows must be
// NormalizeWindows' output.
func ActiveWindow(windows []Window, session string) (Window, bool) {
	var first Window
	found := false
	for _, w := range windows {
		if w.Session != session {
			continue
		}
		if w.Active {
			return w, true
		}
		if !found {
			first, found = w, true
		}
	}
	return first, found
}

// SessionsOf is the PER-SESSION view of a per-window list — what a muster that
// predates Windows is sent, and what muster itself answers a request that names
// only a session with: the distinct session names (sorted), and per session its
// ACTIVE window's label and Claude flag and the NEWEST activity of any of its
// windows. windows must be NormalizeWindows' output.
func SessionsOf(windows []Window) (sessions, claude []string, labels map[string]string, activity map[string]int64) {
	sessions = []string{}
	for _, w := range windows {
		if n := len(sessions); n == 0 || sessions[n-1] != w.Session {
			sessions = append(sessions, w.Session)
		}
		if w.Activity > activity[w.Session] {
			if activity == nil {
				activity = map[string]int64{}
			}
			activity[w.Session] = w.Activity
		}
	}
	for _, s := range sessions {
		w, _ := ActiveWindow(windows, s)
		if w.Claude {
			claude = append(claude, s)
		}
		if w.Label != "" {
			if labels == nil {
				labels = map[string]string{}
			}
			labels[s] = w.Label
		}
	}
	return sessions, claude, labels, activity
}

// BatchLines frames lines — read from a transcript starting at offset from —
// as events messages, each within MaxBatchEvents and MaxBatchBytes ENCODED,
// with Offset set to that message's exact resume point: just past the last line
// it carries whole. A line whose events do not fit one message is split; the
// messages before its last part then resume at the line's START, so a resume
// there re-sends the line — and a line with several events is tool results,
// which the view keys by tool id, so a repeat redraws rather than duplicates.
// Type, ID and Gen are the caller's to fill.
func BatchLines(lines []cctranscript.Line, from int64) []Msg {
	var out []Msg
	var cur Msg
	size, done := 0, from // done: the end of the last line fully read
	flush := func(offset int64) {
		if len(cur.Events) > 0 {
			cur.Offset = offset
			out = append(out, cur)
		}
		cur, size = Msg{}, 0
	}
	for _, l := range lines {
		for _, ev := range l.Events {
			b, _ := json.Marshal(ev)
			if len(cur.Events) > 0 && (len(cur.Events) >= MaxBatchEvents || size+len(b) > MaxBatchBytes) {
				// done is the end of the last WHOLE line: everything in cur when
				// this line has not started (ev is its first event), else this
				// line's start.
				flush(done)
			}
			cur.Events = append(cur.Events, ev)
			size += len(b) + 1
		}
		done = l.End
	}
	flush(done)
	return out
}

// SanitizePaste is text ready to paste into a pane, or why it cannot be:
// CRLF and lone CR fold to LF, and every other control character is REFUSED
// (tab and newline excepted), with the size bounded by MaxPaste.
//
// 🔴 A CONTROL CHARACTER CAN END A BRACKETED PASTE, AND WHAT FOLLOWS IT IS
// TYPED. tmux wraps the buffer in ESC[200~ … ESC[201~ and passes an ESC inside
// it through raw on some versions (ccd measured 3.3a and 3.4), so "\x1b[201~…"
// would close the paste and type the rest as keys. muster checks this before
// sending and the host checks it again before pasting.
func SanitizePaste(text string) (string, error) {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	if strings.TrimSpace(text) == "" || len(text) > MaxPaste {
		return "", fmt.Errorf("mirror: a message must be 1-%d bytes of text", MaxPaste)
	}
	if !utf8.ValidString(text) {
		return "", errors.New("mirror: a message must be valid UTF-8")
	}
	for i, r := range text {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", fmt.Errorf("mirror: the message contains control character U+%04X at byte %d; only newline and tab are accepted", r, i)
		}
	}
	return text, nil
}

// validOtherClaude is ids with the invalid, the duplicates and the window's own
// active-pane session dropped, at most MaxOtherClaudePerWindow; nil for none.
func validOtherClaude(ids []string, active string) []string {
	var out []string
	seen := map[string]bool{active: true}
	for _, id := range ids {
		if len(out) == MaxOtherClaudePerWindow {
			break
		}
		if !ValidClaudeSession(id) || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// Equal reports whether w and o are the same window in every field (Window
// holds a slice, so it has no ==).
func (w Window) Equal(o Window) bool {
	return w.Session == o.Session && w.ID == o.ID && w.Index == o.Index && w.Active == o.Active && w.Label == o.Label &&
		w.Activity == o.Activity && w.Claude == o.Claude && w.Command == o.Command && w.Status == o.Status &&
		w.StatusSince == o.StatusSince && w.ClaudeSession == o.ClaudeSession && slices.Equal(w.OtherClaude, o.OtherClaude) &&
		pendingEqual(w.Pending, o.Pending) && w.Runtime == o.Runtime && w.AgentSession == o.AgentSession && w.AgentSend == o.AgentSend &&
		w.AgentBind == o.AgentBind && w.AgentLimit == o.AgentLimit &&
		w.AgentNote == o.AgentNote && w.AgentNoteCode == o.AgentNoteCode && w.LastMessage == o.LastMessage && turnErrorEqual(w.TurnError, o.TurnError) &&
		w.LiveCopy == o.LiveCopy && w.Dispatch == o.Dispatch && w.Started == o.Started
}

// AskTyping is an answer to type into an AskUserQuestion picker (Msg.Ask):
// the call's questions as muster showed them — which the host checks the
// picker against before every key — and one choice per question.
type AskTyping struct {
	Questions []askq.Question `json:"questions"`
	Choices   []askq.Choice   `json:"choices"`
	// Prior is what an earlier answer's typing is known to have left in this
	// picker (askq.Entry.Left): the host continues it when the picker shows
	// exactly that, and only then (askdrive.DriveFrom). nil: nothing. An
	// older host ignores it and requires the picker untouched, as before.
	Prior *askq.Progress `json:"prior,omitempty"`
}

// The kinds of paste refusal a host names (Msg.Refusal on pasted): the host
// paste guard's (mirrorhost's paneguard.go). An older host names none — or a
// kind muster no longer knows (an older host's "hermes…" kinds) — and muster
// then shows the host's prose as a plain refusal.
const (
	// PasteRefusalMultiplexer: the pane's process tree holds a terminal
	// multiplexer client (tmux, screen, dtach, abduco, zellij), which can hide
	// an agent the host cannot see. Nothing was typed.
	PasteRefusalMultiplexer = "multiplexer"
	// PasteRefusalUnchecked: the host could not read the pane's processes, so
	// it could not rule out an agent it does not type into. Nothing was typed.
	PasteRefusalUnchecked = "unchecked"
	// PasteRefusalOpenCode: the pane's process tree holds opencode. muster
	// never types into opencode (its send goes through opencode's own API, the
	// gated send, from the Rendered view), so the host types nothing into such
	// a pane. Nothing was typed.
	PasteRefusalOpenCode = "opencode"
	// PasteRefusalCodex: a rendered-view message for a pane the Codex TUI runs
	// in, sent as keys. muster sends to Codex through its queue command only (the
	// gated send), never as keys from there; the Terminal view's box still types
	// into it. Nothing was typed.
	PasteRefusalCodex = "codex"
	// PasteRefusalClaudeWaiting: the Claude prompt guard — the Claude Code
	// pane is waiting on the person (its session status is waiting, or its
	// screen shows a permission prompt, a picker or a select menu), or the host
	// could not read its screen to rule that out. Enter there would ANSWER the
	// dialog. Nothing was typed, so a queued message is decided on again
	// (Hub.PasteWindow turns it into ErrSuperseded) and held until it clears.
	PasteRefusalClaudeWaiting = "claude-waiting"
	// PasteRefusalClaudePasted: the Claude prompt guard's check before the
	// Enter refused — a dialog opened (or the pane changed) between the paste
	// and its Enter — so the text is in Claude Code's input box and Enter was
	// withheld. Not to be resent blindly: that would paste it twice.
	PasteRefusalClaudePasted = "claude-pasted"
	// PasteRefusalClaudeBox: the Claude prompt guard — Claude Code's input
	// box already holds text (a message left there unsubmitted, say), which
	// this one would be pasted after and submitted with as one turn. Nothing
	// was typed; a queued message is held, as for PasteRefusalClaudeWaiting.
	PasteRefusalClaudeBox = "claude-box"
	// PasteRefusalClaudeMoved: the paste named the Claude session it was
	// queued for (Msg.AgentSession) and the pane holds another now (its Gen:
	// Claude Code restarted, or /clear). Nothing was typed. Unlike
	// PasteRefusalClaudeWaiting it does not clear by waiting, so a queued
	// message FAILS on it, saying so, rather than landing in the new session.
	PasteRefusalClaudeMoved = "claude-moved"
	// The opencode gated send's refusals (docs/design/opencode-first-class.md).
	// Nothing was sent to opencode, except for PasteRefusalOpenCodeUnconfirmed.
	//
	// PasteRefusalOpenCodeOff: the host does not send to opencode (no
	// -interactive, no -opencode-send or no token).
	PasteRefusalOpenCodeOff = "opencode-off"
	// PasteRefusalOpenCodeUnbound: the window's pane was not started by the
	// launcher, so the host cannot say which session it shows.
	PasteRefusalOpenCodeUnbound = "opencode-unbound"
	// PasteRefusalOpenCodeNotIdle: the session is not idle since the status
	// muster decided on (busy, waiting on an ask, or newer). A queued message is
	// decided on again (Hub.PasteWindow turns it into ErrSuperseded).
	PasteRefusalOpenCodeNotIdle = "opencode-not-idle"
	// PasteRefusalOpenCodeSlash: the message is one of opencode's slash
	// commands, or may be, and the host could not run it. Nothing ran.
	PasteRefusalOpenCodeSlash = "opencode-slash"
	// PasteRefusalOpenCodeGone: opencode has no such session any more.
	PasteRefusalOpenCodeGone = "opencode-gone"
	// PasteRefusalOpenCodeConflict: opencode holds the message's id in
	// another session (409) — a Send again after the pane was started on
	// another session. muster forgets that first try, so the next send is a
	// new message.
	PasteRefusalOpenCodeConflict = "opencode-conflict"
	// PasteRefusalOpenCodeMoved: the pane resolves now to another session
	// than the one the paste named (Msg.AgentSession), or a pane bound by
	// verification was sent a paste naming none.
	PasteRefusalOpenCodeMoved = "opencode-moved"
	// PasteRefusalOpenCodeUnconfirmed: the host posted the message and heard
	// no answer: it MAY have been admitted (muster reads it as
	// ErrPasteUnconfirmed).
	PasteRefusalOpenCodeUnconfirmed = "opencode-unconfirmed"
)

// The texts of the paste guard's refusals, for the person sending: the host
// sends them as its reason, and muster shows the same words when the page
// posted without script (one source, so the two paths cannot drift).
const (
	PasteRefusedMultiplexerText = "Not sent: this pane runs another terminal multiplexer (tmux, screen, dtach, " +
		"abduco or zellij), so muster cannot see what runs inside it. Type it in the terminal."
	PasteRefusedUncheckedText = "Not sent: muster-mirror could not check what runs in this pane. " +
		"Type it in the terminal."
	PasteRefusedOpenCodeText = "Not sent from here: opencode runs in this pane, and muster never types into it, " +
		"because Enter there can answer a prompt opencode is showing, such as a permission request. Send it from " +
		"the session's Rendered view (when it was started with `muster-mirror opencode`), or type it in the terminal."
	PasteRefusedCodexText = "Not sent from here: Codex runs in this pane, and muster does not type into it from " +
		"this view, because Enter there can answer a prompt Codex is showing, such as an approval. " +
		"Type it in the terminal."
	// The opencode gated send's refusals, in the person's words.
	// No flag in it (the operator rule): the setting is the ⓘ's, for an
	// admin (OpenCodeSendSetting).
	PasteRefusedOpenCodeOffText = "Not sent: replying to opencode from muster is not turned on for this computer. " +
		"Type it in the terminal."
	PasteRefusedOpenCodeUnboundText = "Not sent: muster can't be sure which session this opencode shows, " +
		"because it wasn't started with `muster-mirror opencode`. Type it in the terminal, or restart it that way."
	PasteRefusedOpenCodeBusyText    = "Not sent: opencode is working. Queue it instead."
	PasteRefusedOpenCodeWaitingText = "Not sent: opencode is waiting for you (a permission request or a question). Answer it first."
	PasteRefusedOpenCodeUnknownText = "Not sent: muster cannot tell whether opencode is idle right now. Try again in a moment."
	PasteRefusedOpenCodeSlashText   = "Not sent: this looks like an opencode slash command, and muster could not run it " +
		"just now. Try again in a moment, or type it in the terminal."
	PasteRefusedOpenCodeGoneText     = "Not sent: that opencode session no longer exists."
	PasteRefusedOpenCodeConflictText = "Not sent: opencode already has this message in another session " +
		"(the pane was started on another session since the first try). Send it again to send it as a new message."
	// The Claude prompt guard's refusals (PasteRefusalClaudeWaiting): its
	// session says it is waiting on the person; its screen shows a dialog; its
	// screen could not be read.
	ClaudeWaitingText = "Not sent: Claude is waiting on a permission prompt — answer it first. " +
		"Nothing was typed into the pane."
	ClaudeDialogText = "Not sent: Claude Code's pane shows a dialog (a permission prompt, a question or a menu) — " +
		"answer it first. Nothing was typed into the pane."
	ClaudeScreenUnreadText = "Not sent: muster-mirror could not read Claude Code's screen, so it could not rule out " +
		"a permission prompt. Nothing was typed into the pane."
	// ClaudeBoxText (PasteRefusalClaudeBox): the input box holds text.
	ClaudeBoxText = "Not sent: Claude's input box already has text — clear or send it first. Nothing was typed into the pane."
	// ClaudeBoxUnreadText (PasteRefusalClaudeWaiting): the screen shows no
	// input box muster-mirror can read, so it cannot tell the box is empty.
	ClaudeBoxUnreadText = "Not sent: muster-mirror could not find Claude Code's input box on its screen, so it could not " +
		"tell whether it is empty. Nothing was typed into the pane."
	// ClaudeMovedText (PasteRefusalClaudeMoved): the window holds another
	// Claude session now than the one the message was queued for.
	ClaudeMovedText = "Not sent: the window no longer holds the Claude session this was queued for " +
		"(Claude Code was restarted or cleared since). Nothing was typed into the pane. " +
		"To send it there, write it again in the session shown now."
)

// The kinds of answer refusal a host names (Msg.Refusal on answered).
const (
	// AskRefusalNoPicker: the question's picker is not on screen — answered
	// or dismissed in the terminal already.
	AskRefusalNoPicker = "no-picker"
	// AskRefusalTouched: the picker shows the question but someone has started
	// answering it in the terminal.
	AskRefusalTouched = "touched"
	// AskRefusalLost: typing stopped mid-way (the picker changed under it);
	// nothing was submitted.
	AskRefusalLost = "lost"
	// AskRefusalUnsupported: this host cannot type answers at all.
	AskRefusalUnsupported = "unsupported"
	// AskRefusalUnrecognised: the pane shows something like the picker that
	// the host cannot read — Claude Code's layout has probably changed.
	AskRefusalUnrecognised = "unrecognised"
	// AskRefusalBusy: another answer is being typed into that pane.
	AskRefusalBusy = "busy"
	// AskRefusalUnreadable: the host could not read the question off the
	// screen as the one muster registered (the picker untouched, its question
	// in other words; or the picker taller than the pane) — nobody is
	// answering it in the terminal. Nothing was typed.
	AskRefusalUnreadable = "unreadable"
	// AskRefusalUnreadableTyped: as AskRefusalUnreadable, but keys were typed
	// before the picker went out of reading (off the top of the pane); nothing
	// was submitted.
	AskRefusalUnreadableTyped = "unreadable-typed"
)
