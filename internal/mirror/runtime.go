package mirror

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

// THE RUNTIME INTERFACE, SERVER HALF: what muster knows of each agent CLI a
// mirrored window can run, in ONE table. Every decision that used to compare
// a window's runtime to a name — which runtimes the wire admits, how a
// session is keyed, whether a window has a rendered view, how a send reaches
// it, what its status means, how its pending ask is cleaned, how a list names
// it — asks the window's RuntimeSpec instead, so a runtime is an entry here
// (and its host implementation, internal/mirrorhost's Runtime), not a branch
// at every site.
//
// Claude Code, opencode and Codex are its implementations. Claude
// Code is still special where the WIRE is: it travels as Window.Claude and
// ClaudeSession (never Window.Runtime), and its questions as askq entries.

// Capabilities is what muster can do with a window of a runtime. The host
// reads them here (LookupRuntime); tests in internal/mirrorhost pin that its
// implementations exist where these say.
type Capabilities struct {
	// View: muster shows the window's conversation in a rendered view.
	View bool
	// Send: muster sends a message into the window from a rendered view or
	// the queue (Claude Code: a paste).
	Send bool
	// Prompts: what the window waits on (a permission, an approval, a
	// question) reaches muster, as the window's Pending.
	Prompts bool
}

// RuntimeSpec is one agent runtime as muster's server sees it.
type RuntimeSpec struct {
	// Name is the runtime's wire name (RuntimeClaude, RuntimeOpenCode,
	// RuntimeCodex).
	Name string
	// Kind is what a list names a window of it (SessionView.Kind), and what a
	// sentence calls the runtime.
	Kind string
	// Caps is what muster can do with its windows.
	Caps Capabilities
	// OnWire: a host names a window of it as Window.Runtime, and
	// NormalizeWindows keeps that. Claude Code travels as Window.Claude
	// instead; a stub nothing reports is not on the wire.
	OnWire bool
	// KeyPrefix qualifies the window's AgentSession into its stored session
	// key ("opencode:"); "" for a runtime whose session is its own key (Claude
	// Code) or that names none.
	KeyPrefix string
	// ViewNeedsSession: a window of it has a rendered view only once its
	// host names the conversation (Window.AgentSession).
	ViewNeedsSession bool
	// TurnErrors: an idle window of it carries how its latest turn ended in
	// an error (Window.TurnError, turnerror.go) — read from Claude Code's
	// transcript, opencode's session messages, or Codex's session file.
	TurnErrors bool
	// LastMessage: its host reports when the window's conversation last had a
	// message (Window.LastMessage), read from the conversation itself.
	LastMessage bool
	// Answers reads, from a host's hello, whether it answers this runtime's
	// asks itself. nil: it answers none.
	Answers func(hello Msg) bool
	// GatedSend: muster sends to a window of it only through the host's own
	// gated send (Msg.Runtime names it on the paste), never as keys; only on a
	// host that advertised it (Sends), only to a window its host says it sends
	// to (Window.AgentSend), and only while that window is idle with a status
	// time, which the paste carries (Msg.Since) for the host to check again.
	// The paste waits PasteTimeout for the host's answer.
	GatedSend    bool
	PasteTimeout time.Duration
	// Sends reads, from a host's hello, whether it advertised its gated send.
	// nil: it advertises none.
	Sends func(hello Msg) bool
	// SendOff is the refusal of a send to a window of it on a host that did
	// not advertise its gated send; Unbound the refusal of one to a window its
	// host does not send to (not launcher-bound). nil without a gated send.
	SendOff, Unbound func() error
	// Gated is how its gated send refuses: kinds and words.
	Gated GatedRefusals
	// PendingNamesAsk: a window of it waits on a NAMED ask (Pending.Kind,
	// PromptID, Choices), and a Pending that names none is none. false: the
	// ask fields are not its own and are stripped.
	PendingNamesAsk bool
	// AskKinds are the asks (Pending.Kind) a window of it may name, when
	// PendingNamesAsk: a Pending naming another runtime's kind is none.
	AskKinds []string
	// AskID is what a PromptID of its asks looks like.
	AskID func(id string) bool
	// AsksAsForms: every ask of it, a permission request too, is read and answered
	// whole as a form (opencode_form.go), by any host that answers it.
	AsksAsForms bool
	// WaitsUnnamed: a window of it can also wait on what its host names no ask for,
	// in words only, answered in its terminal. false: such a Pending is none.
	WaitsUnnamed bool
	// ShownRefusal is its half of the session-pin rule (session_pin.go): the
	// refusal of a rendered-view message naming shown (the session it was
	// written for, "" none) to window w of it, nil when it may go. nil: a
	// gated-send runtime's is gatedShownRefusal, any other's messages are never
	// pinned.
	ShownRefusal func(w Window, shown string) error
	// CallSession reads, from a tools/call's params, the session the runtime's
	// own MCP client says is calling (mcpcaller.go), and CallSessionField names
	// where, for a refusal. nil: its callers are found by their pane (Claude
	// Code).
	CallSession      func(params json.RawMessage) string
	CallSessionField string
	// DefaultWait is how long attention_wait holds a call of its sessions that
	// names no time, so the call ends before the runtime's own limit on one
	// does. 0: muster's own default.
	DefaultWait time.Duration
	// BindsCalls reports whether a call from the session w shows may be bound to
	// w. nil: whenever its host names that session.
	BindsCalls func(w Window) bool
	// QuestionTool is its built-in tool for asking the person at it, when what
	// that tool asks reaches the owner in muster. "": it does not, so its
	// sessions are told to ask with attention_ask.
	QuestionTool string
	// SubagentTool is the tool whose row starts a subagent, when its host reports what
	// the subagent does (subagents.go); "" when it does not, and for Claude Code, whose
	// own names are ccsubagents'.
	SubagentTool string
	// Wakes: muster types its own line (an answer that came while nobody waited
	// for it, a decision on a draft) into an idle session of it
	// (internal/sessionwake), through the send queue and, where it has one, the
	// host's gated send, so only on a host that turned that on. Off, the session
	// reads its answer with attention_wait.
	Wakes bool
	// ActsUnasked: its sessions run the tools that act for the owner without the
	// owner's tap, on a machine the step-up gate does not cover (internal/api's
	// session_tap.go). 🔴 false, the zero value, is the strict rule: every machine
	// asks. A runtime gets the looser one only by the owner's decision.
	ActsUnasked bool
	// Spawns is how a host starts an agent of it for the chief or from a task's
	// page (agentspawn.go); nil: none does.
	Spawns *SpawnSpec
	// HostMenu: the host lists the commands of a window of it for the `/`
	// menu; BuiltinMenu are commands every window of it offers. Neither: it
	// has no menu (catalog_runtime.go).
	HostMenu    bool
	BuiltinMenu []CatalogEntry
	// MenuSigil is what an entry of its menu is typed with; "" is "/". MenuNote is a
	// sentence the page shows under the menu, "" for none.
	MenuSigil, MenuNote string
}

// RuntimeOpenCode: opencode v2 (docs/design/opencode.md). A host whose pane
// runs an opencode TUI names the session the pane's launcher record names, or
// else the one its title matches (Window.AgentSession), and muster draws its
// rendered view from the opencode server's API. A message reaches it only
// through opencode's API (GatedSend, docs/design/opencode-first-class.md):
// on a host that advertised it (Msg.OpenCodeSend), to a launcher-bound window
// (Window.AgentSend), while it is idle — never as keys (the host's paste guard
// still refuses its panes). What it WAITS ON reaches muster (Caps.Prompts): a permission request
// or a question-tool form of its session (or of a subagent's child session)
// makes the window waiting, its Pending naming the ask (PendingPermission,
// PendingQuestion) — and a host that advertised it (Msg.OpenCodeAnswer:
// an -interactive host with an opencode token) relays an answer through opencode's API
// (Hub.AnswerOpenCodeAsk), never keys.
const RuntimeOpenCode = "opencode"

// RuntimeCodex: the Codex CLI (docs/design/codex-first-class.md). A host whose
// pane runs the Codex TUI names the session whose file that process holds open
// (Window.AgentSession; internal/mirrorhost's codex.go), or says in the
// window's note why it cannot, and draws its rendered view, status and readouts
// from that file. What it WAITS ON reaches muster (Caps.Prompts) as the window's
// Pending: an approval its hook holds for the owner, or the questions it posted, each
// named and answered through the host (codex_asks.go; Msg.CodexAnswer); or, in words
// only, what its own terminal is asking (WaitsUnnamed), answered there. A
// rendered-view message reaches it only through Codex's own queue command
// (GatedSend; internal/mirrorhost's codex_send.go), on a host that advertised it
// (Msg.CodexSend), to a window whose binding its host verified
// (Window.AgentBind), while it is idle; the host's paste guard still refuses
// keys. The Terminal view types into it as into any program.
const RuntimeCodex = "codex"

// codexDefaultWait stays under Codex's own limit on one tool call, 60 s unless
// its config's tool_timeout_sec says otherwise.
const codexDefaultWait = 50 * time.Second

// runtimes is every runtime muster knows, Claude Code first.
var runtimes = []RuntimeSpec{
	{
		Name: RuntimeClaude, Kind: KindClaudeCode,
		Caps:       Capabilities{View: true, Send: true, Prompts: true},
		TurnErrors: true, LastMessage: true, QuestionTool: "AskUserQuestion", Wakes: true, ActsUnasked: true,
		HostMenu: true, BuiltinMenu: BuiltinCommands,
		Spawns: &SpawnSpec{Kinds: standingKinds},
		// Its session is Window.ClaudeSession; a message naming none (a
		// person's Send, an older row) goes as before.
		ShownRefusal: func(w Window, shown string) error { return claudeShownSessionCheck(shown, w.ClaudeSession) },
	},
	{
		Name: RuntimeOpenCode, Kind: KindOpenCode,
		Caps:   Capabilities{View: true, Send: true, Prompts: true},
		OnWire: true, KeyPrefix: RuntimeOpenCode + ":", ViewNeedsSession: true, TurnErrors: true, LastMessage: true,
		HostMenu: true, SubagentTool: "subagent",
		// It answers asks (OpenCodeAnswer), and sends through its API
		// (OpenCodeSend), never keys.
		Answers:      func(m Msg) bool { return m.OpenCodeAnswer },
		GatedSend:    true,
		PasteTimeout: openCodePasteTimeout,
		Sends:        func(m Msg) bool { return m.OpenCodeSend },
		SendOff: func() error {
			return &PasteRefusedError{Why: PasteRefusedOpenCodeOffText, Refusal: PasteRefusalOpenCodeOff, Cause: ErrOpenCodeSendOff}
		},
		Unbound: func() error {
			return &PasteRefusedError{Why: PasteRefusedOpenCodeUnboundText, Refusal: PasteRefusalOpenCodeUnbound, Cause: ErrOpenCodeUnbound}
		},
		Gated: GatedRefusals{
			NotIdle: PasteRefusalOpenCodeNotIdle, Moved: PasteRefusalOpenCodeMoved, Unconfirmed: PasteRefusalOpenCodeUnconfirmed,
			ForGood: []string{PasteRefusalOpenCodeSlash},
			Busy:    PasteRefusedOpenCodeBusyText, Waiting: PasteRefusedOpenCodeWaitingText, Unknown: PasteRefusedOpenCodeUnknownText,
			MovedText: PasteRefusedOpenCodeMovedText, UnnamedText: PasteRefusedOpenCodeUnnamedText,
			BindWords: AgentBindWords, Setting: OpenCodeSendSetting,
		},
		PendingNamesAsk: true,
		AskKinds:        []string{PendingPermission, PendingQuestion},
		AskID:           ValidOpenCodeAskID,
		CallSession:     OpenCodeCallSession, CallSessionField: `params._meta["` + OpenCodeSessionMeta + `"]`, QuestionTool: "question", Wakes: true,
		// A title match its host does not send to binds no call either.
		BindsCalls: func(w Window) bool { return w.AgentSend || w.AgentBind == AgentBindVerified },
		// Its first prompt is posted through the API its gated send uses.
		Spawns: &SpawnSpec{Needs: func(m Msg) bool { return m.OpenCodeSend }, NeedsModel: true, ReadsReply: true},
	},
	{
		Name: RuntimeCodex, Kind: KindCodex,
		Caps:   Capabilities{View: true, Send: true, Prompts: true},
		OnWire: true, KeyPrefix: RuntimeCodex + ":", ViewNeedsSession: true, TurnErrors: true, LastMessage: true,
		Answers:         func(m Msg) bool { return m.CodexAnswer },
		PendingNamesAsk: true,
		AskKinds:        []string{PendingPermission, PendingQuestion},
		AskID:           ValidCodexAskID,
		AsksAsForms:     true,
		WaitsUnnamed:    true,
		GatedSend:       true,
		PasteTimeout:    codexPasteTimeout,
		Sends:           func(m Msg) bool { return m.CodexSend },
		SendOff: func() error {
			return &PasteRefusedError{Why: PasteRefusedCodexOffText, Refusal: PasteRefusalCodexOff, Cause: ErrCodexSendOff}
		},
		Unbound: func() error {
			return &PasteRefusedError{Why: PasteRefusedCodexUnboundText, Refusal: PasteRefusalCodexUnbound, Cause: ErrCodexUnbound}
		},
		Gated: GatedRefusals{
			NotIdle: PasteRefusalCodexNotIdle, Moved: PasteRefusalCodexMoved, Unconfirmed: PasteRefusalCodexUnconfirmed,
			ForGood: []string{PasteRefusalCodexSlash, PasteRefusalCodexSecret},
			Busy:    PasteRefusedCodexBusyText, Waiting: PasteRefusedCodexWaitingText, Unknown: PasteRefusedCodexUnknownText,
			MovedText: PasteRefusedCodexMovedText, UnnamedText: PasteRefusedCodexUnnamedText,
			BindWords: codexBindWords, Setting: CodexSendSetting,
		},
		// Its session is the one whose file the window's own process holds open,
		// so a call that names it is bound whatever the title says.
		CallSession: CodexCallSession, CallSessionField: "params._meta." + CodexThreadMeta,
		DefaultWait: codexDefaultWait, Wakes: true,
		SubagentTool: "spawn_agent",
		// Its skills, which a message names in its text. Its own commands run only
		// from its terminal's box: queued, they are text for the model.
		HostMenu: true, MenuSigil: "$", MenuNote: "Codex's own commands, like /compact, work only in its terminal.",
		Spawns: &SpawnSpec{ReadsReply: true, NamesSessionLate: true, Kinds: standingKinds},
	},
}

// LookupRuntime is the runtime named name, and whether muster knows it.
func LookupRuntime(name string) (RuntimeSpec, bool) {
	for _, r := range runtimes {
		if r.Name == name {
			return r, true
		}
	}
	return RuntimeSpec{}, false
}

// Runtimes is every runtime muster knows, Claude Code first.
func Runtimes() []RuntimeSpec { return append([]RuntimeSpec(nil), runtimes...) }

// wireRuntime is the runtime a host's Window.Runtime names, when muster keeps
// that name on the wire (OnWire).
func wireRuntime(name string) (RuntimeSpec, bool) {
	r, ok := LookupRuntime(name)
	return r, ok && r.OnWire
}

// AnswersOn reports whether h's host advertised that it answers r's asks —
// read from the HostView's hello flags through r.Answers, the one place a
// flag is mapped to its runtime.
func (h HostView) AnswersOn(r RuntimeSpec) bool {
	if r.Answers == nil {
		return false
	}
	return r.Answers(Msg{OpenCodeAnswer: h.OpenCodeAnswer, CodexAnswer: h.CodexAnswer})
}

// FormsOn reports whether h's host sends the forms of r's asks.
func (h HostView) FormsOn(r RuntimeSpec) bool {
	if r.AsksAsForms {
		return h.AnswersOn(r)
	}
	return h.OpenCodeForms
}

// HasView reports whether a window of r whose host names agentSession has a
// rendered view.
func (r RuntimeSpec) HasView(agentSession string) bool {
	return r.Caps.View && (!r.ViewNeedsSession || agentSession != "")
}

// AgentKey is the stored session key of r's conversation agentSession: the
// prefix and the id, "" when r keys none or the window names none.
func (r RuntimeSpec) AgentKey(agentSession string) string {
	if r.KeyPrefix == "" || agentSession == "" {
		return ""
	}
	return r.KeyPrefix + agentSession
}

// SessionIDOf is the bare conversation id a stored session key names: a
// Claude Code id as it is, a runtime-qualified one without its KeyPrefix.
func SessionIDOf(key string) string {
	for _, r := range runtimes {
		if r.KeyPrefix != "" && strings.HasPrefix(key, r.KeyPrefix) {
			return key[len(r.KeyPrefix):]
		}
	}
	return key
}

// RuntimeOfKey is the name of the runtime whose session key key is: the one whose
// KeyPrefix it starts with, else Claude Code, whose keys have none.
func RuntimeOfKey(key string) string {
	for _, r := range runtimes {
		if r.KeyPrefix != "" && strings.HasPrefix(key, r.KeyPrefix) {
			return r.Name
		}
	}
	return RuntimeClaude
}

// cleanPending is p as a window of r keeps it (CleanPending first).
func (r RuntimeSpec) cleanPending(p *Pending) *Pending {
	p = CleanPending(p)
	switch {
	case p == nil:
	case !r.PendingNamesAsk || (r.WaitsUnnamed && p.Kind == ""):
		// The named ask's fields are another runtime's: this one's Pending is
		// what it always was.
		c := *p
		c.Kind, c.Detail, c.PromptID, c.Choices = "", "", "", ""
		p = CleanPending(&c)
	case p.PromptID != "" && !r.AskID(p.PromptID):
		p = nil // another runtime's ask
	case p.Kind == "" || !slices.Contains(r.AskKinds, p.Kind):
		// A window of a runtime that names its asks, naming none of its own:
		// none.
		p = nil
	}
	return p
}

// sessionKeyPattern is SessionKeyPattern compiled.
var sessionKeyPattern = regexp.MustCompile(SessionKeyPattern)

// SessionKeyPattern is every session key muster stores (SessionKey): a
// Claude session id as it always was (1-64 bytes), or a runtime's KeyPrefix
// and an id of 1-128 bytes, for each runtime that keys its sessions so.
// 🔴 IT IS SPELLED ONCE, HERE, FROM THE RUNTIME TABLE: internal/focus
// validates with it, and the CHECKs of agent_focus.subject_key,
// agent_focus_history.subject_key, session_routes.target_key,
// attention_asks.mirror_session and session_wakes' mirror_session and
// via_session carry the same expression — the migration
// that last wrote them is read by a test in internal/db that fails
// when the two differ (0266 last wrote them). A runtime that adds a
// KeyPrefix changes this pattern, so it fails that test until a NEW migration
// writes the wider CHECKs.
var SessionKeyPattern = buildSessionKeyPattern()

func buildSessionKeyPattern() string {
	alts := []string{`[0-9A-Za-z][0-9A-Za-z_-]{0,63}`}
	for _, r := range runtimes {
		if r.KeyPrefix != "" {
			alts = append(alts, regexp.QuoteMeta(r.KeyPrefix)+`[0-9A-Za-z][0-9A-Za-z_-]{0,127}`)
		}
	}
	return `^(` + strings.Join(alts, "|") + `)$`
}
