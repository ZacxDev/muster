package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/podagent"
)

// terminal is the input side: how a prompt reaches the interactive session.
// The production implementation is tmux (tmux.go); tests substitute a fake.
type terminal interface {
	// Paste delivers text into pane as ONE bracketed paste and submits it. It
	// fails with errPaneNotLive when the pane is gone, its process has exited, or
	// its id now names a pane on another tmux server — and ONLY BEFORE anything is
	// pasted: errPaneNotLive becomes a `503 not_ready`, which muster re-sends.
	// A failure after the paste is never errPaneNotLive (a failed Enter is
	// errPastedNotSubmitted, see afterPaste; a cancelled ctx is ctx.Err()).
	Paste(ctx context.Context, pane paneRef, text string) error
	// Enter presses Enter in pane once more (a submit the TUI may have missed),
	// with the same refusal as Paste.
	Enter(ctx context.Context, pane paneRef) error
	// Alive reports whether the session exists (zero pane) or, once there is a
	// pane, whether it still exists on the server it was created in.
	Alive(ctx context.Context, pane paneRef) error
}

// hookEvent is the subset of a Claude Code hook payload ccd reads. Field names are
// the CLI's (see testdata/hook_*.json, recorded from the pinned CLI).
type hookEvent struct {
	Event          string `json:"hook_event_name"`
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	Cwd            string `json:"cwd"`
	PromptID       string `json:"prompt_id"`
	Prompt         string `json:"prompt"`
	Source         string `json:"source"`
	// StopFailure only.
	Error                string `json:"error"`
	LastAssistantMessage string `json:"last_assistant_message"`
	// Notification only: which notification ("permission_prompt" is the one
	// read here).
	NotificationType string `json:"notification_type"`
}

type pendingTurn struct {
	// want is turnKey of the text ccd pasted: a UserPromptSubmit binds to this
	// turn only when its prompt has the same key (see onHook).
	want      string
	promptID  string
	submitted chan hookEvent // UserPromptSubmit
	done      chan hookEvent // Stop or StopFailure
}

type serverConfig struct {
	Bearer string
	// HookSecret is the credential every hook must present (hookHandler): ccd
	// makes it per process and hands it only to the CLIs it starts (main.go).
	// Empty refuses every hook.
	HookSecret    string
	ConfigDir     string        // CLAUDE_CONFIG_DIR: transcripts must live under <it>/projects
	SubmitTimeout time.Duration // paste → UserPromptSubmit
	TurnTimeout   time.Duration // UserPromptSubmit → Stop/StopFailure
	// TranscriptGrace is how long to wait after Stop for the turn_duration record,
	// which the CLI writes only after its Stop hooks have run.
	TranscriptGrace time.Duration
	// HookLog, when set, is a file every raw hook payload is appended to — the
	// capture step for shapes not yet recorded (a rate-limited StopFailure).
	// ⚠ OFF BY DEFAULT, AND WHEN ON IT WRITES EVERY PROMPT'S TEXT TO THAT FILE (a
	// UserPromptSubmit payload carries the prompt) — on the volume when the path is
	// under it, as the live check's is. It is removed by the PR that closes the
	// OWED note in failure.go.
	HookLog string
	// HasCredential reports whether a credential the CLI would use is visible to
	// ccd; it only shapes the `session` field of /healthz (see sessionState).
	HasCredential func() bool
}

type server struct {
	// codexModel, when set, is what this container was started to run Codex on, and it
	// runs nothing else (codex.go codexContainerTurn).
	codexModel string
	cfg        serverConfig
	term       terminal
	auth       *authTracker

	slot chan struct{} // capacity 1: one ccd-driven turn at a time

	sup *supervisor // nil when ccd does not run the CLI itself
	// checkout is the agent's repository (checkout.go); nil when the pod was
	// given none. While it is not ready the supervisor has not started the CLI.
	checkout *checkout
	// inputPane names the tmux pane prompts are pasted into, and whether there is
	// one to paste into now. Production wires the supervisor's (main.go); nil, or
	// a false answer, is not_ready — never a fallback to the session name, which
	// tmux resolves to whatever pane an attached operator last focused.
	inputPane func() (pane paneRef, ok bool)

	mu             sync.Mutex
	sessionStarted bool
	sessionEnded   bool // a SessionEnd arrived and no SessionStart since
	sessionID      string
	transcriptPath string // the session's transcript, as the last hook named it
	busy           bool   // a prompt was submitted (by anyone) and has not stopped
	// readings are the context window and model each CLI session's status
	// line last reported, by session id (statusline.go).
	readings map[string]statusReading
	// awaitingApproval: the TUI showed a permission prompt (Notification
	// permission_prompt) and no later hook says the session moved on. See
	// blocked.go.
	awaitingApproval bool
	// approvalSince is when awaitingApproval last became true (zero while it
	// is false); a lane stuck there long enough may be stopped (lanes.go).
	approvalSince time.Time
	// blocked reports awaitingApproval to muster; nil when the pod is not
	// offered muster's agent surface. Every CLI's server shares the one
	// reporter, each as its own source (blockedSrc: "" the primary, else the
	// lane's id).
	blocked    *blockedReporter
	blockedSrc string
	// screenBlocked: ccd's last turn was refused because the pane showed a dialog
	// (dialog.go), and nothing since says the session moved on. It is reported
	// on the same badge as awaitingApproval, as its own source (screenSource), so
	// a refusal is never only a silent retry: a dialog no hook announced — or a
	// screen ccd misreads as one — shows on the agent's card.
	screenBlocked bool
	// limitParked: ccd's last paste was refused because the pane showed the
	// CLI's usage-limit menu (pasteRefused), and no paste since went through.
	// The menu stays until someone answers it — past the limit's reset too —
	// so a LANE left on it is stopped once no turn holds it (lanes.release),
	// and its next turn resumes the conversation in a fresh CLI.
	limitParked bool
	clock       func() time.Time
	pending     *pendingTurn
	// clearWait is startNewConversation's wait for the CLI's /clear, while it
	// waits (nil otherwise): handleHook hands it the new session id of a
	// SessionStart with source "clear" that the primary CLI's own process
	// fired, naming a session other than from.
	clearWait *clearWait
	// clearTypedIn is the session in which ccd typed /clear and saw no such
	// SessionStart (the Enter may have landed while the TUI was ingesting the
	// paste, leaving "/clear" in the input line): the next new conversation
	// in that same session presses Enter rather than typing /clear again
	// beside it. "" once a clear is confirmed, and when the CLI exits (the
	// input line goes with it).
	clearTypedIn string
	// work reports the pod's work counts to muster (work.go); set on the
	// primary's server only, nil when the pod is not offered muster's surface.
	work *workReporter

	// lanes runs a CLI per explicit muster session (lanes.go); nil when ccd
	// does not supervise, and on a lane's own server.
	lanes *lanes
	// recordsPrimary: this is the primary's server, and its SessionStart's
	// session id is recorded so the primary resumes ITS conversation (lanes.go).
	recordsPrimary bool
	// primaryPID is the pid of the primary CLI's process (its tmux pane's). A
	// SessionStart is recorded only when THAT process fired it (proctree.go);
	// nil records none.
	primaryPID func(ctx context.Context) (int, error)
	// cliPID is the pid of THIS server's CLI process now (its tmux pane's) —
	// the primary's or a lane's — without waiting for a start; nil when ccd
	// does not know it. The work counter (work.go) reads the CLI's own sessions
	// file by it: a hook cannot tell this CLI from a `claude` a tool call ran
	// inside it (proctree.go), a pid can.
	cliPID func(ctx context.Context) (int, error)
}

// started reports whether the session has sent SessionStart and has neither
// sent SessionEnd nor exited since (cliExited).
func (s *server) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionStarted
}

// runLanes makes l the lanes s (the primary's server) runs. No lane waits for
// the primary: it may start before the primary has ever sent SessionStart
// (lanes.go), and a primary that is restarting, crash-looping or never reaches
// its prompt does not refuse a lane's turn. (A primary that is not logged in is
// not that case: lanes share its config dir, so a lane is not logged in
// either.) What a lane does wait for is the repository checkout (laneFor).
func (s *server) runLanes(l *lanes) {
	s.lanes = l
}

// snapshot is the session state /healthz reports.
func (s *server) snapshot() (started, ended, busy bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sessionStarted, s.sessionEnded, s.busy
}

// idle: no turn is being driven (the slot is free) and none was submitted in
// the terminal — a lane that may be stopped without cutting a turn short.
func (s *server) idle() bool {
	s.mu.Lock()
	busy, pending := s.busy, s.pending != nil
	s.mu.Unlock()
	return !busy && !pending && len(s.slot) == 0
}

func newServer(cfg serverConfig, term terminal, auth *authTracker) *server {
	if cfg.SubmitTimeout == 0 {
		cfg.SubmitTimeout = 20 * time.Second
	}
	if cfg.TurnTimeout == 0 {
		cfg.TurnTimeout = 30 * time.Minute
	}
	if cfg.TranscriptGrace == 0 {
		cfg.TranscriptGrace = 3 * time.Second
	}
	return &server{cfg: cfg, term: term, auth: auth, slot: make(chan struct{}, 1), clock: time.Now}
}

// gatewayHandler is the NETWORK-facing mux. It deliberately does not serve /hook:
// a hook is a claim about what happened inside the session, and only a process in
// the pod may make it (see hookHandler).
func (s *server) gatewayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/responses", s.handleResponses)
	// An opencode session's turn (opencode.go): a path of its own, so a ccd
	// without it answers 404 rather than running the turn in a Claude CLI.
	mux.HandleFunc("POST "+opencodeResponsesPath, s.handleOpencodeResponses)
	// A Codex session's turn (codex.go), likewise.
	mux.HandleFunc("POST "+agents.CodexResponsesPath, s.handleCodexResponses)
	// An opencode session's Terminal: its TUI, started on demand, and the
	// turns typed in it (opencode_tui.go).
	mux.HandleFunc("POST "+agents.OpencodeTerminalPath, s.handleOpencodeTerminal)
	mux.HandleFunc("GET "+agents.OpencodeTerminalTurnsPath, s.handleOpencodeTurns)
	// The primary's transcript, incrementally (transcript_route.go).
	mux.HandleFunc("GET /v1/transcript", s.handleTranscript)
	// This pod's Claude usage per session and UTC hour (usage_route.go).
	mux.HandleFunc("GET /v1/usage", s.handleUsage)
	// Which CLIs in the pod are working, by their own sessions files (clis.go).
	mux.HandleFunc("GET /v1/clis", s.handleCLIs)
	// `/` is the same check: muster's default agent health path is "/"
	// (agentspec.DefaultGatewayHealthPath), which its renderer uses for the
	// startup and liveness probes. A per-kind health path for this image is muster
	// PR 2's concern; until then both answer identically.
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /{$}", s.handleHealthz)
	return mux
}

// hookHandler is served ONLY on ccd's hook socket: a unix socket in a directory
// only ccd's user can enter (main.go). The hooks the CLI runs are `ccd hook
// <Event>` commands that POST their stdin there, with the credential ccd put in
// the CLI's environment; a hook without it is refused (401) and changes nothing.
//
// 🔴 A FORGED HOOK IS NOT BOOKKEEPING. ccd decides whether a turn may be pasted
// from hook state, so a forged Stop or SessionStart makes a session sitting at a
// permission prompt read idle (busy and awaitingApproval cleared), and the next
// turn's paste-then-Enter would ANSWER the prompt — Enter takes the highlighted
// "1. Yes", allowing the tool. A forged UserPromptSubmit holds the session busy
// (every turn 409); a forged SessionStart can record a primary session id. That
// is why the channel is off TCP and authenticated, and why ccd will not type
// into a pane showing a dialog whatever the hook state says (dialog.go).
//
// WHO CAN STILL FORGE ONE, STATED PLAINLY: a process running as ccd's user in
// ccd's container — which includes every tool the CLI runs. It can reach the
// socket and read the credential (it inherits it from the CLI, and could read
// /proc/<pid>/environ of any same-user process). The credential is defence in
// depth against everything else, not against that user; and such a process does
// not need ccd at all to answer a dialog — it can `tmux send-keys` itself.
// Another container in the pod cannot: it has its own filesystem (the socket is
// not in it, and no volume is shared) and its own process namespace (no /proc
// of ccd's), and a unix socket bound to a PATH — unlike 127.0.0.1, and unlike
// an abstract unix socket — is not reachable through the network namespace the
// two share.
func (s *server) hookHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /hook/{event}", s.handleHook)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !bearerOK(r, s.cfg.HookSecret) {
			log.Printf("ccd: refused a %s %s without the hook credential", r.Method, r.URL.Path)
			http.Error(w, "missing or wrong hook credential", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) handleHook(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		http.Error(w, "read", http.StatusBadRequest)
		return
	}
	var ev hookEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		http.Error(w, "payload is not JSON", http.StatusBadRequest)
		return
	}
	if ev.Event == "" {
		ev.Event = r.PathValue("event")
	}
	// A lane's CLI says which lane it is (?lane=, from CCD_LANE in its
	// environment; lanes.go). Its hooks are that lane's, never the primary's.
	target := s
	if id := r.URL.Query().Get("lane"); id != "" {
		var ln *lane
		if s.lanes != nil {
			ln = s.lanes.get(id)
		}
		if ln == nil {
			log.Printf("ccd: a %s hook for session %s, which is not running; ignored", ev.Event, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		target = ln.srv
	}
	// The status line (statusline.go) is not a hook: it runs on every redraw
	// and says nothing about whether the session is busy or at a prompt, so it
	// changes no session state (onHook is not called) and is not appended to
	// the hook log, which it would flood.
	if isStatusLine(ev.Event) {
		target.noteStatusLine(body)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if s.cfg.HookLog != "" {
		if f, err := os.OpenFile(s.cfg.HookLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			_, _ = f.Write(append(bytes.TrimSpace(body), '\n'))
			f.Close()
		}
	}
	target.onHook(ev)
	if target.recordsPrimary && strings.EqualFold(ev.Event, "sessionstart") && ev.SessionID != "" {
		if why := s.notFiredByPrimary(r); why != "" {
			log.Printf("ccd: not recording session %s as the primary's: %s", ev.SessionID, why)
		} else {
			if err := recordPrimary(s.cfg.ConfigDir, ev.SessionID); err != nil {
				log.Printf("ccd: record the primary session id: %v", err)
			}
			// Fired by the primary's own process: the /clear
			// startNewConversation waits for, if its source says so.
			target.primaryCleared(ev)
		}
	}
	// A session a lane's hooks name that is not marked as a lane's (/clear in
	// the lane's CLI) is recorded so the primary's unrecorded fallback never
	// resumes it (newestPrimaryTranscript).
	if target != s && strings.EqualFold(ev.Event, "sessionstart") && ev.SessionID != "" {
		if err := recordLaneSession(s.cfg.ConfigDir, ev.SessionID); err != nil {
			log.Printf("ccd: record lane session %s: %v", ev.SessionID, err)
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// supervisePrimary makes s the PRIMARY CLI's server, run by sup: turns paste
// into sup's pane while its CLI runs, and a SessionStart is recorded as the
// primary's only when the CLI's own process fired it — that process read with
// panePID (tmuxTerminal.PanePID) from the pane sup started, waiting for the
// first start (supervisor.cliPID): the CLI's first SessionStart can arrive
// before tmux new-session has returned the pane (see startedRef).
func (s *server) supervisePrimary(sup *supervisor, panePID func(context.Context, paneRef) (int, error)) {
	s.supervisedBy(sup)
	s.recordsPrimary = true
	s.primaryPID = func(ctx context.Context) (int, error) { return sup.cliPID(ctx, panePID) }
	s.cliPID = func(ctx context.Context) (int, error) { return sup.runningPID(ctx, panePID) }
}

// supervisedBy makes sup the CLI s serves, the primary's or a lane's: turns
// paste into sup's pane while its CLI runs, and every exit sup records clears
// the session's SessionStart (cliExited).
func (s *server) supervisedBy(sup *supervisor) {
	s.sup, s.inputPane = sup, sup.inputPane
	sup.onExit = s.cliExited
}

// cliExited: the CLI exited, with or without a SessionEnd. Its SessionStart
// no longer says the TUI is at its prompt — only the next CLI's will (see
// supervisor.run) — and an exited CLI is not mid-turn: busy is cleared too, so a
// lane killed mid-turn is idle (evictable at the cap) while it restarts, and
// /healthz does not call a dead CLI busy (TestALaneKilledMidTurnIsEvictableWhileItRestarts).
//
// ⚠ KNOWN NARROW GAP, NOT CLOSED: a SessionStart hook sent by the DEAD CLI that
// lands AFTER this clear — its orphaned `ccd hook` child still POSTing when
// the supervisor saw the exit — sets sessionStarted again for a CLI that is
// gone, and a turn could then paste into the respawn before ITS SessionStart.
// onHook does not check which process sent a hook (only the primary's
// recording does, notFiredByPrimary), so this clear does not exclude that
// case. It needs a SessionStart in flight at the moment of a crash, which a CLI
// sends only as it starts.
func (s *server) cliExited() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sessionStarted, s.busy = false, false
	// The input line went with the CLI: a /clear typed and unconfirmed is no
	// longer sitting in it (startNewConversation).
	s.clearTypedIn = ""
}

// notFiredByPrimary says why a hook cannot be shown to come from the primary
// CLI's own process ("" when it can). See proctree.go: a `claude` the primary
// runs inside itself sends its hooks here with no lane too.
func (s *server) notFiredByPrimary(r *http.Request) string {
	pid, err := strconv.Atoi(r.URL.Query().Get("pid"))
	if err != nil || pid <= 1 {
		return "the hook named no pid"
	}
	if s.primaryPID == nil {
		return "ccd does not know the primary's process"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	cli, err := s.primaryPID(ctx)
	if err != nil {
		return "the primary's process: " + err.Error()
	}
	if !hookFiredBy(procRoot, cli, pid) {
		return fmt.Sprintf("hook process %d was not started by the primary CLI (pid %d) — a CLI running inside it, or none", pid, cli)
	}
	return ""
}

// onHook updates session state from one hook. It never blocks: a hook command that
// waited on ccd would stall the TUI that ran it.
func (s *server) onHook(ev hookEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defer s.trackApprovalLocked(ev)
	switch strings.ToLower(ev.Event) {
	case "sessionstart":
		// SessionStart only fires once the CLI is past its first-run screens AND the
		// workspace trust dialog (hooks do not run in an untrusted workspace), so it
		// is the readiness signal that does not depend on reading the screen.
		s.sessionStarted, s.sessionEnded, s.sessionID, s.busy = true, false, ev.SessionID, false
		s.transcriptPath = ev.TranscriptPath
	case "sessionend":
		// The session is ending (an operator's /exit, after which the supervisor
		// restarts the CLI). Until the next SessionStart there is no prompt to
		// paste into.
		s.sessionStarted, s.sessionEnded, s.busy = false, true, false
	case "userpromptsubmit":
		s.busy = true
		if ev.TranscriptPath != "" {
			s.transcriptPath = ev.TranscriptPath
		}
		// Only the submit of the text ccd pasted is ccd's turn. Another one
		// arriving while a turn is pending (an operator submitting in the
		// attached terminal) is left unbound, so its reply is never returned as
		// this caller's.
		if p := s.pending; p != nil && p.promptID == "" && reportedPromptMatches(ev.Prompt, p.want) {
			p.promptID = ev.PromptID
			select {
			case p.submitted <- ev:
			default:
			}
		}
	case "stop", "stopfailure":
		s.busy = false
		if p := s.pending; p != nil && p.promptID != "" && (ev.PromptID == "" || ev.PromptID == p.promptID) {
			select {
			case p.done <- ev:
			default:
			}
		}
		if strings.EqualFold(ev.Event, "stopfailure") && ev.Error != "" {
			s.auth.observeTurn(classifyAPIError(apiError{Code: ev.Error, Message: ev.LastAssistantMessage}))
		}
	}
}

// --- /v1/responses ---------------------------------------------------------

// The request is the OpenAI-Responses shape muster's client sends
// (internal/agents.responsesRequest). `model`, `instructions` and `tools` are
// accepted and IGNORED: the session's model comes from the CLI's own settings,
// its instructions from CLAUDE.md, and Claude Code cannot take function tools —
// a toolless answer is what muster's chat and kickoff paths ask for anyway.
type responsesRequest struct {
	Model  string          `json:"model"`
	Input  json.RawMessage `json:"input"`
	Stream *bool           `json:"stream"`
}

// promptFrom extracts the LAST user message's text from `input`
// (internal/podagent.PromptFrom).
func promptFrom(raw json.RawMessage) (string, error) { return podagent.PromptFrom(raw) }

// sanitizePrompt folds line endings and refuses control characters; handleResponses
// runs it BEFORE neutralizeInputMode, so the `!` check sees the text that will
// actually be pasted.
//
// 🔴 A CONTROL CHARACTER CAN END THE PASTE, AND WHAT FOLLOWS IT IS TYPED. tmux
// wraps the buffer in ESC[200~ … ESC[201~, and tmux 3.3a (the image's) and 3.4
// pass an ESC inside it through raw (measured; 3.7c sends it as the text "^["),
// so a prompt "\x1b[201~!touch X" closes the paste at its first byte and the `!`
// lands as TYPED input at an empty prompt — shell mode, past the neutraliser,
// which only ever sees a first byte of ESC (measured on the pinned CLI in the
// image: the file was created and no UserPromptSubmit fired). So every C0 control except LF and
// TAB is refused, and so are DEL and the C1 controls U+0080–U+009F (U+009B is a
// one-character CSI to a terminal that honours C1) — a typed 400 invalid_input,
// never a silent strip, so the caller learns the text was not sent.
//
// CR IS FOLDED, NOT REFUSED: CRLF and then any lone CR become LF. tmux turns every
// LF in a paste into CR anyway, so the pane receives the same bytes either way;
// folding makes the text ccd records (pendingTurn.want) the text the CLI reports
// (measured: a pasted "cr\rinside" came back in UserPromptSubmit as "cr\ninside"),
// and stops a CRLF arriving as TWO newlines.
func sanitizePrompt(prompt string) (string, error) {
	prompt = strings.ReplaceAll(prompt, "\r\n", "\n")
	prompt = strings.ReplaceAll(prompt, "\r", "\n")
	for i, r := range prompt {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f) {
			return "", fmt.Errorf("the prompt contains control character U+%04X at byte %d; only "+
				"newline and tab are accepted (a control character could end the bracketed paste early)", r, i)
		}
	}
	return prompt, nil
}

// promptKey is how a UserPromptSubmit's `prompt` is matched to the text ccd
// pasted: equal after deleting every Unicode whitespace character from both.
//
// Exact equality was measured to be wrong for the pinned CLI, whose reported
// prompt differs from the pasted text in whitespace alone: a TAB comes back as
// four spaces; a trailing run of whitespace holding a space, tab or NBSP is
// trimmed whole ("endsp \n" → "endsp", "endnl\n  " → "endnl") while a run of
// newlines alone survived ("trail\nline2\n\n" intact); a lone CR comes back as
// LF. Leading spaces, inner blank lines and a 4194-byte multi-line paste came back
// verbatim. Deleting whitespace absorbs all of that and still separates any two
// prompts that differ in a non-whitespace character — which is the case this
// match exists for: an operator's own prompt is never bound to ccd's turn.
//
// Two differences it does not absorb, handled by reportedPromptMatches: the
// CLI's paste wrapper (cctranscript.UnwrapPastedContent) and its escaping of that wrapper's
// tag name (turnKey).
func promptKey(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

// turnKey is the key a turn is matched on: the CLI's escaping of its
// paste-wrapper tag name removed (cctranscript.UnescapePastedContentTag), THEN promptKey. It is
// applied to BOTH sides — the text ccd pasted and the prompt the CLI reported.
//
// The order matters: the CLI applies its rule to text that still has its
// whitespace, so this must too. Stripping whitespace first turns a pasted
// `< \pasted_content>` (which the CLI reports as `<\ \pasted_content>`) into
// keys that differ by one backslash — a false not_submitted.
func turnKey(s string) string {
	return promptKey(cctranscript.UnescapePastedContentTag(s))
}

// reportedPromptMatches says whether a UserPromptSubmit's `prompt` is the text
// ccd pasted, given want = turnKey of that text. It is turnKey equality on the
// reported prompt as it stands, or — when the CLI reported the paste inside its
// own wrapper — on the wrapper's body (cctranscript.UnwrapPastedContent).
func reportedPromptMatches(reported, want string) bool {
	if turnKey(reported) == want {
		return true
	}
	body, ok := cctranscript.UnwrapPastedContent(reported)
	return ok && turnKey(body) == want
}

// neutralizeInputMode keeps a leading `!` from becoming a shell command.
//
// 🔴 A PROMPT WHOSE FIRST BYTE IS `!` RUNS IN BASH INSIDE THE POD — EVEN AS A
// BRACKETED PASTE. Measured on the pinned CLI: a pasted "! pasted bang first" ran
// `pasted bang first` in bash (the TUI's shell mode, which no permission prompt
// and no approval hook sees) and fired no UserPromptSubmit. One leading space
// disarms it (measured: " ! …" reached the model as text, the space kept verbatim
// in the transcript).
//
// ONLY THE FIRST BYTE IS CHECKED, AND THAT IS MEASURED TO BE ENOUGH on the pinned
// CLI (2.1.296, in the image, tmux 3.3a, pasted exactly as ccd pastes, one fresh
// container per shape, 2026-10-10): a `!touch <marker>` behind each of "\n",
// "\t", " ", "\n\n", " \n", U+00A0 and U+3000 created no marker and fired
// UserPromptSubmit — a model turn, 0 of 7 — while the bare `!touch <marker>`
// positive control created its marker and fired no UserPromptSubmit, 2 of 2 (first
// and last). A CR never reaches the paste (sanitizePrompt folds it to LF). A
// different CLI version can decide differently: re-measure on a bump.
//
// 🔴 IT IS ONE OF TWO GUARDS, AND NEITHER IS ENOUGH ALONE. This one covers the
// paste's own first byte; it cannot see a `!` that a control sequence smuggles
// OUT of the paste ("\x1b[201~!…" starts with ESC) — sanitizePrompt refuses those.
// And sanitizePrompt alone would let a plain "!ls" through. The space is the only
// byte ccd ADDS to a prompt; the only bytes it CHANGES are CRs (sanitizePrompt).
//
// `/` IS DELIBERATELY LET THROUGH (operator decision, 2026-10-10: the session is
// a trusted operator's, sandboxed in its own pod). Measured on the pinned CLI: a
// known command ("/compact") runs locally and fires NO UserPromptSubmit (see
// runTurn's local_command failure); a `/` text that is not a command ("/etc/hosts
// is broken") fires UserPromptSubmit and is an ordinary model turn. `#`, `&`, `@`,
// `>` and `?` were measured too and are plain text.
func neutralizeInputMode(prompt string) string {
	if strings.HasPrefix(prompt, "!") {
		return " " + prompt
	}
	return prompt
}

func (s *server) handleResponses(w http.ResponseWriter, r *http.Request) {
	if !bearerOK(r, s.cfg.Bearer) {
		writeFailure(w, &failure{Status: http.StatusUnauthorized, Type: failUnauthorized,
			Message: "missing or wrong bearer"})
		return
	}
	var req responsesRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: "body: " + err.Error()})
		return
	}
	prompt, err := promptFrom(req.Input)
	if err != nil {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: err.Error()})
		return
	}
	if prompt, err = sanitizePrompt(prompt); err != nil {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failInvalidInput, Message: err.Error()})
		return
	}
	if strings.TrimSpace(prompt) == "" {
		writeFailure(w, &failure{Status: http.StatusBadRequest, Type: failBadRequest, Message: "empty prompt"})
		return
	}
	if s.codexModel != "" {
		s.codexContainerTurn(w, r, req, prompt)
		return
	}
	prompt = neutralizeInputMode(prompt)

	// The turn's CLI: a lane's when muster names an explicit session, else the
	// primary — every request without the header, as before (lanes.go).
	target := s
	if key := r.Header.Get(headerCCSession); key != "" {
		mode := laneMode{
			ephemeral:  r.Header.Get(headerCCEphemeral) == "1",
			toolless:   r.Header.Get(headerCCToolless) == "1",
			mcpSession: r.Header.Get(headerCCMCPSession) == "1",
			mcpSecret:  r.Header.Get(headerCCLaneSecret),
			pinned:     r.Header.Get(headerCCPinned) == "1",
		}
		ln, f := s.laneFor(r.Context(), key, r.Header.Get(headerCCModel), r.Header.Get(headerCCWorkdir), mode)
		if f != nil {
			writeFailure(w, f)
			return
		}
		// Held until runTurn returns: no eviction may take the lane under its turn.
		// For a throwaway check lane this release also stops its CLI (lanes.release).
		defer s.lanes.release(ln)
		target = ln.srv
		// Before any body is written: success or failure, the answer says where
		// the lane's CLI works.
		w.Header().Set(headerCCWorkdirUsed, s.lanes.dir(ln))
	}
	// 🔴 THE CLI TOOK THE PROMPT: a 103 carrying headerCCPromptAccepted, sent
	// the moment its UserPromptSubmit matched the pasted text and before the turn
	// runs (runTurn's onSubmitted). muster marks an owner's turn in flight on it
	// (internal/agents turnaccepted.go); a turn refused before that (busy,
	// not_ready, a paste that never submitted) sends none. Informational only:
	// the final status still says how the turn ended. ONLY when the request asks
	// for it (the same header, "1", on the request): a caller that never asked
	// gets exactly the one answer it always got.
	ctx := r.Context()
	// A new conversation before the turn: the PRIMARY's only (an explicit
	// session's lane is a conversation of its own already, and the header is
	// ignored there). See startNewConversation.
	if target == s && r.Header.Get(headerCCNewConversation) == "1" {
		// Its answer names the new conversation, on the 103 below and the
		// final answer: set before the 103 is written, which carries the
		// headers set so far. A ccd that predates the request header never
		// sets it, which is how muster tells one (agents.TurnAcceptance.
		// NewConversation).
		ctx = context.WithValue(ctx, newConversationKey{}, func(session string) {
			w.Header().Set(headerCCNewConversationSession, session)
		})
	}
	if r.Header.Get(headerCCPromptAccepted) == "1" {
		ctx = withPromptSubmitted(ctx, func() {
			w.Header().Set(headerCCPromptAccepted, "1")
			w.WriteHeader(http.StatusEarlyHints)
			w.Header().Del(headerCCPromptAccepted)
		})
	}
	res, f := target.runTurn(ctx, prompt)
	if f != nil {
		log.Printf("ccd: turn failed: %s (code=%q upstream=%d)", f.Error(), f.Code, f.Upstream)
		writeFailure(w, f)
		return
	}
	stream := req.Stream == nil || *req.Stream
	writeResponse(w, res.promptID, res.Items, res.Usage, stream)
}

type turnOutcome struct {
	turnResult
	promptID string
}

// promptSubmittedKey carries runTurn's onSubmitted callback (withPromptSubmitted).
type promptSubmittedKey struct{}

// withPromptSubmitted returns ctx carrying fn, which runTurn calls once, the
// moment the CLI reports a UserPromptSubmit for the prompt ccd pasted.
func withPromptSubmitted(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, promptSubmittedKey{}, fn)
}

// newConversationKey carries, for a turn that starts a new conversation first
// (headerCCNewConversation), the func startNewConversation hands the new
// conversation's session id once it has one.
type newConversationKey struct{}

// clearCommand is the CLI's own command for a new conversation.
const clearCommand = "/clear"

// clearWait is one startNewConversation's wait (server.clearWait): the session
// it cleared from, and where primaryCleared sends the new one.
type clearWait struct {
	from string
	got  chan string // capacity 1
}

// primaryCleared hands a SessionStart the PRIMARY CLI's own process fired
// (handleHook has checked: notFiredByPrimary) to the /clear wait, if one is
// running and the event is that clear: source "clear", naming a session other
// than the one cleared from. Any other SessionStart — another source, or
// (never reaching here) one a `claude` nested in the pane sent — is not the
// clear, and the wait goes on.
func (s *server) primaryCleared(ev hookEvent) {
	if !strings.EqualFold(ev.Source, "clear") || ev.SessionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if w := s.clearWait; w != nil && ev.SessionID != w.from {
		select {
		case w.got <- ev.SessionID:
		default:
		}
	}
}

// startNewConversation starts a NEW conversation in the CLI before a turn that
// asked for one (headerCCNewConversation): muster sets it on every turn of an
// officer instance whose pool works each item in a conversation of its own
// (internal/api OfficerTurnContext). Called by runTurn under the turn slot,
// with the CLI's pane; on success it hands the new conversation's session id
// to the turn's newConversationKey func, which names it on the answer
// (headerCCNewConversationSession).
//
// 🔴 IT IS THE CLI'S OWN /clear, AND ccd CONFIRMS IT BY THE HOOK. Measured on
// the real CLI (2.1.289, a workstation, 2026-11-06): /clear, in the same
// process, fires SessionEnd (reason "clear") for the old session, then
// SessionStart (source "clear") with a NEW session id and a new transcript
// path; the old transcript is left on disk as it was, and the CLI's
// sessions/<pid>.json names the new id — which is what GET /v1/transcript
// reads, so muster's per-item transcript forwarding follows the new
// conversation. The image's 2.1.296 was read, not run: its bundle still has
// /clear as the local command "Start a new session with empty context;
// previous session stays on disk", with SessionStart source "clear" and
// SessionEnd reason "clear" in its hook schema. ccd waits for a SessionStart
// with source "clear", naming a session other than the one it saw before the
// paste, that the PRIMARY CLI's own process fired (primaryCleared) — never one
// a `claude` nested in the pane sent, which onHook does not tell apart. The
// primary's handleHook records that session as the one every later start
// resumes (primaryRecordFile), so a restart never returns to the old
// conversation.
//
//   - No transcript yet (a CLI on a fresh volume: the CLI writes none until
//     its first prompt): the conversation is already new; nothing is typed.
//     (A /clear does write one at once — measured: its local-command record —
//     so a second request right after a clear clears again.)
//   - 🔴 No such SessionStart within SubmitTimeout: a typed failure that is
//     NOT not_ready — "/clear" was typed and may still sit in the input line
//     (an Enter that landed while the TUI was ingesting the paste), and
//     not_ready promises nothing was typed, on which muster re-sends at once.
//     The turn is NOT typed. ccd remembers the session it typed /clear in
//     (clearTypedIn): the next new conversation asked for in that same
//     session presses Enter instead of typing /clear again — which submits a
//     /clear still in the input line, and is a no-op on an empty one — so it
//     never pastes a second /clear beside the first ("/clear/clear", which the
//     CLI would take as a prompt in the OLD conversation).
//   - The pane refuses the paste (a dialog, the usage-limit menu, a dead
//     pane): the same refusal a turn's own paste gets (pasteRefused), with
//     nothing typed.
func (s *server) startNewConversation(ctx context.Context, pane paneRef) *failure {
	s.mu.Lock()
	started, busy, old, path, typed := s.sessionStarted, s.busy, s.sessionID, s.transcriptPath, s.clearTypedIn
	s.mu.Unlock()
	switch {
	case !started:
		return notStartedFailure()
	case busy:
		return busyFailure()
	}
	named := func(session string) {
		if fn, ok := ctx.Value(newConversationKey{}).(func(string)); ok && fn != nil {
			fn(session)
		}
	}
	if path == "" || !fileIsRegular(path) {
		log.Printf("ccd: a new conversation was asked for; session %s has no transcript yet, so it is one already", old)
		named(old)
		return nil
	}
	wait := &clearWait{from: old, got: make(chan string, 1)}
	s.mu.Lock()
	s.clearWait = wait
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		if s.clearWait == wait {
			s.clearWait = nil
		}
		s.mu.Unlock()
	}()
	enterOnly := typed != "" && typed == old
	var err error
	if enterOnly {
		log.Printf("ccd: a new conversation was asked for; ccd typed %s in session %s and saw it take no effect, so it presses Enter (never a second %s beside it)",
			clearCommand, old, clearCommand)
		err = s.term.Enter(ctx, pane)
	} else {
		if f := s.inputDraft(ctx, pane); f != nil {
			return f
		}
		err = s.term.Paste(ctx, pane, clearCommand)
	}
	if err != nil && !errors.Is(err, errPastedNotSubmitted) {
		// Refused before anything was typed.
		return s.pasteRefused(err)
	}
	s.mu.Lock()
	s.clearTypedIn = old // until the clear is confirmed
	s.mu.Unlock()
	if err != nil {
		return s.pasteRefused(err)
	}
	s.pasted()
	deadline := time.NewTimer(s.cfg.SubmitTimeout)
	defer deadline.Stop()
	select {
	case id := <-wait.got:
		s.mu.Lock()
		s.clearTypedIn = ""
		s.mu.Unlock()
		log.Printf("ccd: started a new conversation, session %s; the previous one, %s, is kept at %s", id, old, path)
		named(id)
		return nil
	case <-deadline.C:
		return &failure{Status: http.StatusBadGateway, Type: failNewConversation,
			Message: fmt.Sprintf("ccd typed %s for a new conversation, but the CLI sent no SessionStart (source clear) for a new session within %s; "+
				"the turn was NOT typed. %s may still be in the input line: the next new-conversation turn presses Enter rather than typing it again — "+
				"attach to the pane to see it", clearCommand, s.cfg.SubmitTimeout, clearCommand)}
	case <-ctx.Done():
		return &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout,
			Message: "caller went away while ccd started a new conversation; the turn was not typed"}
	}
}

// lateSubmitGrace is how long a turn whose text has LEFT the input line by its
// submit deadline waits for the CLI's own (late) UserPromptSubmit of it.
func (s *server) lateSubmitGrace() time.Duration { return s.cfg.SubmitTimeout / 4 }

// clearKeyGap is the pause after each Escape, for the TUI to draw its answer.
var clearKeyGap = 400 * time.Millisecond

// settleUnsubmitted is a turn's end when no UserPromptSubmit matched its text
// by the submit deadline: the submit, when the CLI took the text late (the
// turn goes on, bound to it), else the not_submitted failure saying which the
// text is now:
//
//   - CLEARED (podagent.CodeInputCleared): the input box held EXACTLY the text
//     ccd pasted, unsent, and ccd took it out — the box found and EMPTY after,
//     under no dialog, nothing submitted. It never ran, so the same text may be
//     sent again, and the next prompt goes into an empty box.
//   - UNCONFIRMED (podagent.CodeUnconfirmed): anything else — the box did not
//     hold the text, a dialog or no box was on screen, something was submitted
//     — and no submit of the text came in the grace. It may have run: a resend
//     could run it twice.
//
// 🔴 WHY (measured in production): a side chat's first message was pasted into
// a CLI started that same second. It sat in the input line through the retry
// Enter (not_submitted); the retry's paste joined it, the CLI submitted the two
// as ONE prompt, which matched neither paste — a second not_submitted — and
// ran it with no turn bound to it, so the owner's turn was never marked and an
// agent start the chief asked for in it fell back to an approval card.
//
// 🔴 ONCE THE TURN MAY HAVE STARTED, THE PANE IS NOT TOUCHED AND NOTHING IS
// CALLED CLEARED. The clear is Escape twice, and Escape interrupts a running
// turn: so before EACH Escape, and before answering, the submit channel, busy
// (any UserPromptSubmit since the paste) and the screen are read again; a
// submit of the text seen at any point is the turn, and anything else that
// says a turn began is UNCONFIRMED, by the late-submit grace.
func (s *server) settleUnsubmitted(ctx context.Context, pane paneRef, prompt string, p *pendingTurn) (hookEvent, *failure) {
	notSubmitted := func(code, why string) *failure {
		return &failure{Status: http.StatusGatewayTimeout, Type: failNotSubmitted, Code: code,
			Message: fmt.Sprintf("no UserPromptSubmit matching the pasted prompt within %s of the paste: %s", s.cfg.SubmitTimeout, why)}
	}
	// late is every path but a verified clear: the CLI's submit of the text in
	// the grace is the turn, else it is unconfirmed.
	late := func() (hookEvent, *failure) {
		grace := time.NewTimer(s.lateSubmitGrace())
		defer grace.Stop()
		select {
		case ev := <-p.submitted:
			log.Printf("ccd: the CLI submitted the prompt after its deadline; the turn is bound to it")
			return ev, nil
		case <-grace.C:
		case <-ctx.Done():
		}
		return hookEvent{}, notSubmitted(podagent.CodeUnconfirmed, "the prompt is not provably still unsent in the "+
			"input line (the CLI may have taken it, a dialog or no input line is on screen, or it could not be read), "+
			"so it may have run — attach to the pane")
	}
	// started reports a submit of the text (ev, the turn), or busy: any
	// submit since the paste.
	submitted := func() (hookEvent, bool) {
		select {
		case ev := <-p.submitted:
			return ev, true
		default:
			return hookEvent{}, false
		}
	}
	busy := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.busy
	}
	scr, ok := s.term.(inputScreen)
	if !ok {
		return late()
	}
	box := func() (boxState, bool) {
		screen, err := scr.Screen(ctx, pane)
		if err != nil {
			return boxState{}, false
		}
		return readBox(screen), true
	}
	for i := 0; i < 2; i++ {
		if ev, ok := submitted(); ok {
			return ev, nil
		}
		if busy() {
			return late()
		}
		if b, ok := box(); !ok || !b.holds(prompt) {
			return late()
		}
		if err := scr.Escape(ctx, pane); err != nil {
			return late()
		}
		select {
		case <-time.After(clearKeyGap):
		case <-ctx.Done():
			return late()
		}
	}
	if ev, ok := submitted(); ok {
		return ev, nil
	}
	if b, ok := box(); !ok || !b.empty() || busy() {
		return late()
	}
	if ev, ok := submitted(); ok {
		return ev, nil
	}
	log.Printf("ccd: the prompt was still unsent in the input line at the submit deadline; ccd cleared it")
	return hookEvent{}, notSubmitted(podagent.CodeInputCleared, "the prompt was still sitting unsent in the input "+
		"line, and ccd cleared it, so it did not run")
}

// inputDraft refuses — before ccd types anything — a pane whose input box
// holds text: someone's draft, or text left by anything else. ccd never
// pastes beside it (the two would be submitted as one prompt). A failure of
// the not_ready class (nothing was typed: the caller may send again), coded
// podagent.CodeInputNotEmpty. nil when the box is empty, or when the screen
// cannot be read or shows no box (Paste's own checks then decide: a dialog
// refuses there).
func (s *server) inputDraft(ctx context.Context, pane paneRef) *failure {
	scr, ok := s.term.(inputScreen)
	if !ok {
		return nil
	}
	screen, err := scr.Screen(ctx, pane)
	if err != nil {
		return nil
	}
	if b := readBox(screen); b.dialog == "" && b.found && b.text != "" {
		return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Code: podagent.CodeInputNotEmpty,
			Message: "the CLI's input line already holds text ccd did not type (someone's draft): nothing was typed, " +
				"so it is not joined to this message — attach to the pane, or send again once it is empty"}
	}
	return nil
}

// notStartedFailure is runTurn's refusal while the CLI has sent no SessionStart.
func notStartedFailure() *failure {
	return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady,
		Message: "the session has not started (no SessionStart hook yet): the TUI may be on a " +
			"first-run, trust or login screen, or restarting — attach to the pane to see it"}
}

// busyFailure is runTurn's refusal while a prompt submitted in the terminal runs.
func busyFailure() *failure {
	return &failure{Status: http.StatusConflict, Type: failBusy,
		Message: "the session is mid-turn (a prompt was submitted in the terminal)"}
}

// pasteRefused is the failure for a Paste into the CLI's pane that failed, with
// what the refusal tells: the usage-limit menu (the account's limit), a dialog
// (awaiting approval), a pane that is not live (not_ready), else a terminal
// error.
func (s *server) pasteRefused(err error) *failure {
	// The usage-limit menu first: it is a dialog too (errDialogShown), but
	// the account's limit, not an approval (dialog.go limitMenuShown).
	var lm *limitMenuShown
	if errors.As(err, &lm) {
		s.mu.Lock()
		s.limitParked = true
		s.mu.Unlock()
		s.setScreenBlocked(true, err.Error())
		f := limitMenuFailure(lm)
		s.auth.observeTurn(f)
		return f
	}
	if errors.Is(err, errDialogShown) {
		s.setScreenBlocked(true, err.Error())
		return awaitingApproval(err.Error())
	}
	if errors.Is(err, errPaneNotLive) {
		return paneNotReady(err.Error())
	}
	return &failure{Status: http.StatusBadGateway, Type: failTerminal, Message: err.Error()}
}

// pasted records a paste the pane took: no dialog, and no usage-limit menu,
// refuses turns now.
func (s *server) pasted() {
	s.mu.Lock()
	s.limitParked = false
	s.mu.Unlock()
	s.setScreenBlocked(false, "")
}

// parkedOnLimitMenu reports whether ccd's last paste found the pane on the
// CLI's usage-limit menu, with no paste through since (limitParked).
func (s *server) parkedOnLimitMenu() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limitParked
}

// runTurn drives one prompt through the session and returns its reply or a
// failure. It holds the single turn slot for its whole duration.
func (s *server) runTurn(ctx context.Context, prompt string) (turnOutcome, *failure) {
	select {
	case s.slot <- struct{}{}:
		defer func() { <-s.slot }()
	default:
		return turnOutcome{}, &failure{Status: http.StatusConflict, Type: failBusy,
			Message: "another turn is already being driven through this session"}
	}

	if s.inputPane == nil {
		return turnOutcome{}, paneNotReady("ccd does not supervise the CLI (CCD_SUPERVISE is not 1), so it " +
			"knows no pane id to paste into, and it never falls back to the session name")
	}
	pane, ok := s.inputPane()
	if !ok {
		if s.checkout != nil && !s.checkout.Ready() {
			return turnOutcome{}, paneNotReady(s.checkout.NotReady())
		}
		return turnOutcome{}, paneNotReady("the supervisor reports no running CLI in its pane (starting, " +
			"restarting, crash_loop or terminal_lost — see /healthz)")
	}

	// The CLI is at its prompt, but may not have muster's tools yet: hold the
	// turn until it does (toolgate.go), then read the pane again — the CLI may
	// have been restarted meanwhile.
	if s.started() {
		if f := s.waitTools(ctx); f != nil {
			return turnOutcome{}, f
		}
		if pane, ok = s.inputPane(); !ok {
			return turnOutcome{}, paneNotReady("the CLI exited while it connected to its muster tools")
		}
	}

	if _, ok := ctx.Value(newConversationKey{}).(func(string)); ok {
		if f := s.startNewConversation(ctx, pane); f != nil {
			return turnOutcome{}, f
		}
	}

	p := &pendingTurn{want: turnKey(prompt), submitted: make(chan hookEvent, 1), done: make(chan hookEvent, 1)}
	s.mu.Lock()
	switch {
	case !s.sessionStarted:
		s.mu.Unlock()
		return turnOutcome{}, notStartedFailure()
	case s.busy:
		s.mu.Unlock()
		return turnOutcome{}, busyFailure()
	}
	s.pending = p
	// Where this turn's records can start: the transcript's size BEFORE the paste.
	// A long-lived session's transcript grows without bound, and readTurn re-reads
	// it while waiting for turn_duration, so it reads from here rather than from 0.
	offsetPath, offset := s.transcriptPath, int64(0)
	s.mu.Unlock()
	if offsetPath != "" {
		if fi, err := os.Stat(offsetPath); err == nil {
			offset = fi.Size()
		}
	}
	defer func() {
		s.mu.Lock()
		s.pending = nil
		s.mu.Unlock()
	}()

	if f := s.inputDraft(ctx, pane); f != nil {
		return turnOutcome{}, f
	}
	if err := s.term.Paste(ctx, pane, prompt); err != nil {
		return turnOutcome{}, s.pasteRefused(err)
	}
	s.pasted()

	// Wait for the CLI to accept the prompt. One extra Enter half-way through
	// covers an Enter that landed while the TUI was still ingesting the paste; an
	// extra Enter on an empty input line is a no-op in the TUI.
	//
	// ⚠ NOT FOR A `/` PROMPT: a slash command may have opened a picker or menu
	// (/model, /login), where an extra Enter would SELECT whatever is highlighted.
	slash := strings.HasPrefix(prompt, "/")
	var submitted hookEvent
	submitTimer := time.NewTimer(s.cfg.SubmitTimeout)
	defer submitTimer.Stop()
	retry := time.NewTimer(s.cfg.SubmitTimeout / 2)
	defer retry.Stop()
	if slash {
		retry.Stop()
	}
waitSubmit:
	for {
		select {
		case submitted = <-p.submitted:
			break waitSubmit
		case <-retry.C:
			_ = s.term.Enter(ctx, pane)
		case <-submitTimer.C:
			if slash {
				return turnOutcome{}, &failure{Status: http.StatusBadGateway, Type: failLocalCommand,
					Message: fmt.Sprintf("no UserPromptSubmit within %s of pasting a `/` prompt: the CLI most "+
						"likely ran it as a local slash command, which has no model turn and so no reply — "+
						"attach to the pane to see its output", s.cfg.SubmitTimeout)}
			}
			// Settle what became of the text (settleUnsubmitted): taken back out
			// of the input line, or — gone from it — the CLI's late submit,
			// bound as this turn's when it comes.
			ev, f := s.settleUnsubmitted(ctx, pane, prompt, p)
			if f != nil {
				return turnOutcome{}, f
			}
			submitted = ev
			break waitSubmit
		case <-ctx.Done():
			return turnOutcome{}, &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout,
				Message: "caller went away before the prompt was submitted"}
		}
	}
	// The CLI accepted THIS prompt: say so before the turn runs (handleResponses).
	if fn, ok := ctx.Value(promptSubmittedKey{}).(func()); ok && fn != nil {
		fn()
	}

	var stop hookEvent
	turnTimer := time.NewTimer(s.cfg.TurnTimeout)
	defer turnTimer.Stop()
	select {
	case stop = <-p.done:
	case <-turnTimer.C:
		return turnOutcome{}, &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout,
			Message: fmt.Sprintf("no Stop/StopFailure within %s; the turn is still running in the session", s.cfg.TurnTimeout)}
	case <-ctx.Done():
		// ⚠ The turn KEEPS RUNNING in the TUI: ccd does not interrupt work the
		// operator may be watching. The session stays busy until its Stop arrives.
		return turnOutcome{}, &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout,
			Message: "caller went away mid-turn; the turn is still running in the session"}
	}

	path := stop.TranscriptPath
	if path == "" {
		path = submitted.TranscriptPath
	}
	from := int64(0)
	if path == offsetPath {
		from = offset
	}
	res, err := s.readTurn(path, submitted.PromptID, from)
	if err != nil {
		return turnOutcome{}, &failure{Status: http.StatusBadGateway, Type: failTranscript, Message: err.Error()}
	}
	out := turnOutcome{turnResult: res, promptID: submitted.PromptID}
	// The window the turn's fill is measured against, and the model it ran on:
	// the CLI's own, from its status line (statusline.go), for the session the
	// turn ran in.
	if out.Usage != nil {
		sid := stop.SessionID
		if sid == "" {
			sid = submitted.SessionID
		}
		w, m := s.statusOf(sid)
		if w > 0 {
			out.Usage.ContextWindow = &w
		}
		if m != "" {
			out.Usage.Model = &m
		}
	}

	// Failure precedence: the transcript's own error record, then the hook's.
	// Either one makes the turn a failure EVEN IF some text was also produced
	// before it — a partial answer delivered as a success hides the failure.
	if res.Err != nil {
		f := classifyAPIError(*res.Err)
		if f.Code == "" && stop.Error != "" {
			f.Code = stop.Error
		}
		s.auth.observeTurn(f)
		return turnOutcome{}, f
	}
	if strings.EqualFold(stop.Event, "StopFailure") {
		f := classifyAPIError(apiError{Code: stop.Error, Message: stop.LastAssistantMessage})
		s.auth.observeTurn(f)
		return turnOutcome{}, f
	}
	if strings.TrimSpace(res.Text()) == "" {
		return turnOutcome{}, &failure{Status: http.StatusBadGateway, Type: failEmptyReply,
			Message: fmt.Sprintf("the turn ended (Stop) with no assistant text (%d tool calls, transcript "+
				"complete=%v)", res.ToolUses, res.Complete)}
	}
	s.auth.observeTurn(nil)
	return out, nil
}

// awaitingApproval is the answer for a pane showing a dialog (dialog.go): 409
// `busy`, the refusal muster reads as "nothing was pasted, send it later", with
// code awaiting_approval naming why.
func awaitingApproval(why string) *failure {
	return &failure{Status: http.StatusConflict, Type: failBusy, Code: codeAwaitingApproval,
		Message: why + "; nothing was typed — answer it in the terminal (attach to the pane), then send again"}
}

// paneNotReady is the not_ready answer for a pane ccd cannot or will not paste into.
func paneNotReady(why string) *failure {
	return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady, Message: why}
}

// readTurn reads the turn for promptID, re-reading briefly until the CLI has
// written the turn_duration record that follows its Stop hooks.
func (s *server) readTurn(path, promptID string, from int64) (turnResult, error) {
	if path == "" || promptID == "" {
		return turnResult{}, errors.New("the hooks carried no transcript path or prompt id")
	}
	if err := s.underProjects(path); err != nil {
		return turnResult{}, err
	}
	deadline := time.Now().Add(s.cfg.TranscriptGrace)
	for {
		res, err := readTurnFile(path, promptID, from)
		if err == nil && res.Found && res.Complete {
			return res, nil
		}
		if time.Now().After(deadline) {
			if err != nil {
				return res, err
			}
			if !res.Found {
				return res, fmt.Errorf("prompt %s is not in %s", promptID, path)
			}
			return res, nil // no turn_duration yet: the records before it are complete
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// readTurnFile extracts the turn from byte offset `from` onwards, falling back to
// the whole file when the prompt is not found after it (the file was replaced or
// truncated since the offset was taken). A `from` that lands mid-record only
// costs that one unparseable line, which extractTurn skips.
func readTurnFile(path, promptID string, from int64) (turnResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return turnResult{}, err
	}
	defer f.Close()
	if from > 0 {
		if _, err := f.Seek(from, io.SeekStart); err == nil {
			if res, err := extractTurn(f, promptID); err != nil || res.Found {
				return res, err
			}
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return turnResult{}, err
		}
	}
	return extractTurn(f, promptID)
}

// underProjects refuses a transcript path outside <CLAUDE_CONFIG_DIR>/projects.
func (s *server) underProjects(path string) error {
	root := filepath.Join(s.cfg.ConfigDir, "projects")
	rel, err := filepath.Rel(root, filepath.Clean(path))
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return fmt.Errorf("transcript path %q is not under %s", path, root)
	}
	return nil
}

// --- /healthz ---------------------------------------------------------------

// Session states reported on /healthz (never gating).
const (
	sessionStartedState = "started"       // SessionStart seen: the TUI is at its prompt
	sessionEndedState   = "ended"         // SessionEnd seen: the CLI is exiting or restarting
	sessionWaitLogin    = "waiting_login" // no SessionStart, and no credential visible (see below)
	sessionNotStarted   = "not_started"   // no SessionStart yet (first-run/trust screens, or still booting)
)

type health struct {
	OK       bool   `json:"ok"`
	Terminal string `json:"terminal"`
	// Supervisor is the supervised CLI's state; absent when ccd does not run it.
	Supervisor *cliState `json:"supervisor,omitempty"`
	Session    string    `json:"session"`
	Busy       bool      `json:"busy"`
	// Lanes are the explicit sessions' CLIs (lanes.go); reported, never gating.
	Lanes []laneHealth `json:"lanes,omitempty"`
	// Repo is the agent's repository checkout (checkout.go); absent when the
	// pod was given none. Reported, never gating.
	Repo *checkoutState `json:"repo,omitempty"`
	// ToollessLanes says this ccd honours X-Muster-CC-Toolless (lanes.go "A
	// CHECK LANE HAS NO TOOLS"), for an operator to read by hand after
	// restarting a chief onto a new image (docs/chief-nudges.md, "Rolling
	// out"): a ccd that predates it has no such field, and would start a
	// check's CLI with every tool. True whenever ccd
	// runs lanes (one with none refuses every session turn anyway). Reported,
	// never gating; muster does not read it.
	ToollessLanes bool `json:"toolless_lanes,omitempty"`
	// NewConversation says this ccd honours X-Muster-CC-New-Conversation
	// (startNewConversation) on the primary's turns, for an operator to read
	// by hand after moving a fresh_session_per_item officer onto a new image:
	// a ccd that predates it has no such field, and runs every item in the
	// conversation its CLI already has. muster does not read it — it reads
	// the per-turn answer (headerCCNewConversationSession) instead.
	NewConversation bool `json:"new_conversation,omitempty"`
	// MCPSessionLanes says this ccd starts a chat lane (X-Muster-CC-MCP-Session
	// with its lane secret) with an MCP config naming the lane (lanes.go "A
	// CHAT LANE SAYS WHO IT IS"). muster READS it: an officer's chat runs only
	// on a ccd that says it (internal/api officerChatLanes.Supports). True
	// whenever ccd runs lanes.
	MCPSessionLanes bool `json:"mcp_session_lanes,omitempty"`
	// OpencodeLanes are the opencode sessions' servers (opencode.go), and
	// Opencode says whether this ccd runs them ("" when it does, else why
	// not: no binary, no muster connector). Reported, never gating.
	OpencodeLanes []ocLaneHealth `json:"opencode_lanes,omitempty"`
	Opencode      string         `json:"opencode,omitempty"`
	// Codex says the same of Codex sessions (codex.go).
	Codex string `json:"codex,omitempty"`
	authSnapshot
}

// handleHealthz serves /healthz and / (identically). It answers 200 when ccd is
// up and the tmux session is alive, and non-200 only when one of these is not:
//   - tmux is not answering for the session (`tmux has-session` fails) or, once
//     the supervisor has started the CLI, the CLI's pane no longer exists on the
//     tmux server it was created in (tmuxTerminal.Alive);
//   - the supervised CLI is in crash_loop or terminal_lost (supervise.go) — so
//     the liveness probe restarts the pod.
//
// 🔴 SESSION AND AUTH ARE REPORTED, NEVER GATING. muster's renderer points the
// pod's startup and liveness probes at this path, so anything that fails it gets
// the pod restarted:
//   - waiting for SessionStart would kill a pod sitting at the /login screen
//     before an operator could attach and log in;
//   - a rate-limited account is healthy and resting, and an auth-failed one needs
//     a new token, not a restart — either would restart-loop a pod that cannot
//     fix itself by restarting.
//
// `auth` comes only from real turns (authTracker.observeTurn); ccd spends no
// request of its own to learn it.
func (s *server) handleHealthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	h := health{Terminal: "ok", authSnapshot: s.auth.snapshot()}
	var ref paneRef
	if s.sup != nil {
		st := s.sup.state()
		h.Supervisor = &st
		ref = s.sup.ref()
	}
	// 🔴 NO TERMINAL YET IS NOT A FAILURE WHILE THE CHECKOUT IS PENDING: the
	// supervisor creates the tmux session only once the repository is checked
	// out, which can wait on an operator approving the github connector. Failing
	// here would restart-loop the pod for that whole wait.
	waitingCheckout := false
	if s.checkout != nil {
		st := s.checkout.State()
		h.Repo = &st
		waitingCheckout = st.State != checkoutReady && ref == (paneRef{})
	}
	if s.codexModel != "" {
		// Codex has no terminal, and no CLI of ccd's to be up: the container is as
		// healthy as ccd is, and Codex below says why it cannot run a turn.
		h.Terminal = "ok"
	} else if waitingCheckout {
		h.Terminal = "not started: waiting for the repository checkout"
	} else if err := s.term.Alive(ctx, ref); err != nil {
		h.Terminal = err.Error()
	}
	s.mu.Lock()
	started, ended := s.sessionStarted, s.sessionEnded
	h.Busy = s.busy
	s.mu.Unlock()
	h.Session = s.sessionState(started, ended)
	if s.codexModel != "" {
		h.Session = sessionStartedState
	}
	if s.lanes != nil {
		h.Lanes = s.lanes.health()
		h.ToollessLanes = true
		h.MCPSessionLanes = true
		h.OpencodeLanes = s.lanes.ocHealth()
		h.Opencode = "on"
		if s.lanes.ocCfg == nil {
			h.Opencode = "off: " + s.lanes.ocOff
		}
		h.Codex = "on"
		if s.lanes.cxCfg == nil {
			h.Codex = "off: " + s.lanes.cxOff
		}
	}
	h.NewConversation = true
	h.OK = (h.Terminal == "ok" || waitingCheckout) && (h.Supervisor == nil || (h.Supervisor.CLI != cliCrashLoop && h.Supervisor.CLI != cliLost))
	w.Header().Set("Content-Type", "application/json")
	if !h.OK {
		w.WriteHeader(http.StatusServiceUnavailable)
	}
	_ = json.NewEncoder(w).Encode(h)
}

// sessionState names where the TUI is. ⚠ `waiting_login` IS AN INFERENCE: before
// SessionStart ccd cannot see which screen the TUI is on (it never reads the
// screen), so it says `waiting_login` when it also cannot see any credential the
// CLI would use — the case in which the pinned CLI stops at its login-method
// screen (measured: with no token it never fires SessionStart).
func (s *server) sessionState(started, ended bool) string {
	switch {
	case started:
		return sessionStartedState
	case ended:
		return sessionEndedState
	case s.cfg.HasCredential != nil && !s.cfg.HasCredential():
		return sessionWaitLogin
	}
	return sessionNotStarted
}

// envClaudeOAuthToken is agentspec.EnvClaudeOAuthToken, the CLI's model
// credential: ccd's one spelling of it.
const envClaudeOAuthToken = "CLAUDE_CODE_OAUTH_TOKEN"

// credentialVisible is the production HasCredential: CLAUDE_CODE_OAUTH_TOKEN in
// the environment ccd (and so the tmux server it starts) runs with, or the file
// an interactive /login writes, <CLAUDE_CONFIG_DIR>/.credentials.json. The file
// name is the one the pinned CLI binary carries; a /login writing it was not
// observed (that needs a real account).
func credentialVisible(configDir string) func() bool {
	return func() bool {
		if os.Getenv(envClaudeOAuthToken) != "" {
			return true
		}
		_, err := os.Stat(filepath.Join(configDir, ".credentials.json"))
		return err == nil
	}
}

// laneFor resolves an explicit session's lane, starting its CLI when it is not
// running, and waits for that CLI to reach its prompt. The lane it returns is
// reserved (lanes.acquire) and the caller releases it; on failure nothing is
// held.
//
// A non-empty workdir (X-Muster-CC-Workdir) starts the lane's CLI there instead
// of in ccd's workspace: a machine job's worktree, which muster created and
// overlaid before the turn (internal/agentprovision jobworkspace.go). It is
// refused unless it is exactly a job worktree of THIS workspace
// (agents.IsJobWorktreeDir) and an existing directory, not a symlink — so the
// header cannot point a CLI anywhere else on the volume (checkJobDir).
//
// mode.ephemeral (X-Muster-CC-Ephemeral: 1) makes it a throwaway check lane
// (lanes.go): refused rather than stopping an operator lane at the cap, and
// stopped when released — here too, when its CLI never reached its prompt.
// mode.toolless (X-Muster-CC-Toolless: 1) starts its CLI with no tools.
func (s *server) laneFor(ctx context.Context, key, model, workdir string, mode laneMode) (*lane, *failure) {
	if s.lanes == nil {
		return nil, paneNotReady("this ccd runs one Claude Code session only (it does not supervise the CLI, " +
			"or CCD_MAX_SESSIONS is 0), so it cannot run a session of its own for " + strconv.Quote(key))
	}
	if model != "" && !laneModelPattern.MatchString(model) {
		return nil, &failure{Status: http.StatusBadRequest, Type: failInvalidInput,
			Message: fmt.Sprintf("%q is not a Claude model ccd will pass to --model", model)}
	}
	// 🔴 No lane before the repository is checked out — the primary is held back
	// the same way (main.go, checkout.wait). A lane CLI in the empty workspace
	// would run without the repository's CLAUDE.md and .claude/, and a file it
	// wrote there would make every later clone refuse the directory, so the
	// primary would never start (TestNoLaneStartsBeforeTheCheckoutExists).
	if s.checkout != nil && !s.checkout.Ready() {
		return nil, paneNotReady(s.checkout.NotReady())
	}
	if workdir != "" {
		if f := s.lanes.checkJobDir(workdir); f != nil {
			return nil, f
		}
	}
	ln, f := s.lanes.acquireIn(ctx, key, model, workdir, mode)
	if f != nil {
		return nil, f
	}
	s.lanes.touch(ln)
	if f := ln.waitStarted(ctx, s.lanes.startTimeout); f != nil {
		s.lanes.release(ln)
		return nil, f
	}
	return ln, nil
}
