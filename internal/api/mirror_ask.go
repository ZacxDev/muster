package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// ASKUSERQUESTION IN BOTH PLACES AT ONCE (internal/askq; an operator decision:
// "it should show instantly in both").
//
// When a mirrored session calls AskUserQuestion, the terminal draws its own
// picker at once AND the window's rendered view shows the question at once;
// whichever is answered first wins, and the other side shows how it went.
//
//   - THE HOOK (`muster-mirror ask`, a PreToolUse hook on the operator's own
//     machine) — POST /mirror/ask — registers the call's questions and returns
//     at once, authenticated by its host's MIRROR TOKEN (the same door as
//     /mirror/connect). It never holds the call: the picker shows at once.
//   - THE OPEN-QUESTION SCAN (mirror_ask_scan.go) registers the same call
//     again whenever muster reads it open in a WAITING window's transcript —
//     when a host connects (a muster restart, every deploy; a host's
//     reconnect) and whenever a window starts waiting — so a question outlives
//     both. Idempotent on the same askq.Key (askq.Store.Restore): never a
//     second card, never a resolved question reopened; an expired one
//     reopened. No host change: it reads through the same transcript stream.
//   - THE WATCHER (askWatch) reads the window's transcript, through the host,
//     for the call's result — the CLI's own record of which answer it took —
//     and resolves the question: answered here, answered in the terminal, or
//     dismissed there.
//   - THE PERSON answers in the live region (ui.MirrorAsksPath) by POSTing
//     ui.MirrorAskPath; muster asks the host to TYPE the answer into the
//     picker (mirror.Hub.AnswerWindow → internal/askdrive), which reads the
//     pane before and after every key and never types into a picker that is
//     not this question, untouched — or exactly as muster's own earlier typing
//     left it: a typing that stopped part way records what it typed
//     (askq.Entry.Left), and trying again from the card continues it.
//
// 🔴 AN ANSWER IS A WRITE INTO THE OPERATOR'S SESSION, SO IT PASSES EXACTLY THE
// GATES A SEND PASSES (mirrorSend): a same-origin request from the session's
// owner (another owner's host is not found), a host that advertised
// -interactive, and a FRESH sign-in (internal/stepup). Only then are the answers
// read and checked against the question set (askq.FromForm).
//
// 🔴 WHICH ANSWER WON IS THE CLI'S WORD. Muster's answer is "typing" until the
// transcript records the call's result; if the person in the terminal got there
// first, the host finds no untouched picker and types nothing, and the card
// shows the terminal's answer.
// ---------------------------------------------------------------------------

// mirrorAsker is what the ask routes need from the mirror plugin beyond the
// Mirror interface. *mirror.Service implements it; a plugin that does not has
// no ask routes (404 — the question is then the terminal's only).
type mirrorAsker interface {
	AuthenticateHost(w http.ResponseWriter, r *http.Request) (owner int64, host string, ok bool)
	AnswerWindow(ctx context.Context, host, session, window string, qs []askq.Question, choices []askq.Choice, prior *askq.Progress) error
	Nudge(owner int64)
}

// askSourceMirror is the askq.Key Source of a question a mirror host's hook
// asked; its Scope is the host's name.
const askSourceMirror = "mirror"

const (
	// mirrorAskBodyMax bounds a registration's body: the questions within
	// askq's bounds fit with room to spare.
	mirrorAskBodyMax = 256 << 10
	// mirrorAskFormMax bounds an answer form, derived so that the largest
	// form a card can submit always fits: every question (an opencode form's
	// MaxFormQuestions, or askq.MaxQuestions) with a FULL answer box of
	// askq.MaxFreeText characters, url-encoded at the worst bytes per
	// character a box can hold: a three-byte character is "%XX%XX%XX", 9
	// bytes (a four-byte one is 12, but takes two of the box's UTF-16 units,
	// so a box holds half as many), plus mirrorAskFormOverhead for the
	// picks, ids and names. A full box of CJK text on every question is
	// about 144 KiB; a fixed 64 KiB refused four of them with a 413.
	mirrorAskFormMax = max(mirror.MaxFormQuestions, askq.MaxQuestions)*askq.MaxFreeText*mirrorAskEncodedChar + mirrorAskFormOverhead
	// mirrorAskEncodedChar is the url-encoded size of a three-byte character.
	mirrorAskEncodedChar = 9
	// mirrorAskFormOverhead covers a form's other fields: host, session,
	// window, tool, nonce, and each question's picks and field names.
	mirrorAskFormOverhead = 16 << 10
	// mirrorAskShownFor is how long a resolved question stays listed in the
	// live region's poll, whatever the conversation shows. The page hides a
	// listed card once its conversation holds the call's result row (which it
	// usually does at once; ui askScript), so it is shown in the meantime only.
	mirrorAskShownFor = 3 * time.Minute
)

// toolUseIDPattern is a tool_use id as accepted here ("toolu_…" in practice).
var toolUseIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// Questions is the question store, keyed surface-neutrally (askq.Key). An
// attention view lists a user's open questions with Questions().Pending(owner).
func (s *Server) Questions() *askq.Store { return s.asks }

// RunAskSweep runs the question store's expiry every interval until ctx ends.
func (s *Server) RunAskSweep(ctx context.Context, interval time.Duration) {
	if s.asks != nil {
		s.asks.RunSweep(ctx, interval)
	}
}

// wireAsks connects the question store to the mirror plugin: every change
// nudges the owner's open views and the attention queue.
func (s *Server) wireAsks(m Mirror) {
	a, ok := m.(mirrorAsker)
	if !ok || s.asks == nil {
		return
	}
	s.asks.OnChange(func(e askq.Entry) {
		if e.Key.Source == askSourceMirror {
			// The ask log (ask_log.go): the question opened, or ended.
			s.askLogQuestion(e)
			a.Nudge(e.Key.Owner)
			s.AttentionMirrorChanged(e.Key.Owner)
			s.askNotify(askWatchKey{e.Key.Owner, e.Key.Scope, e.Key.Session})
		}
	})
}

func (s *Server) registerMirrorAskRoutes(mux Mux) {
	// 🔴 NO SESSION: the hook is a host, authenticated by its mirror token
	// alone (mirror.Service.AuthenticateHost) — like /mirror/connect.
	mux.HandleFunc("POST /mirror/ask", s.handleMirrorAskOpen)
	// The person: the live region, and an answer.
	mux.HandleFunc("GET "+ui.MirrorAsksPath, s.requireSession(s.handleMirrorAsks))
	mux.HandleFunc("POST "+ui.MirrorAskPath, s.requireOperatorWrite(s.handleMirrorAskAnswer))
	mux.HandleFunc("POST "+ui.MirrorAskCancelPath, s.requireOperatorWrite(s.handleMirrorAskCancel))
	mux.HandleFunc("POST "+ui.MirrorAskMessagePath, s.requireOperatorWrite(s.handleMirrorAskMessage))
}

// mirrorAskCanceller is the plugin's half of dismissing a picker
// (mirror.Service.CancelAsk). A plugin without it has no Cancel control.
type mirrorAskCanceller interface {
	CancelAsk(ctx context.Context, host, session, window string) (note string, err error)
}

// mirrorAskOpenRequest is the hook's registration: the PreToolUse payload's
// session_id, tool_use_id and tool_input, under the hook's own id for it.
type mirrorAskOpenRequest struct {
	ID        string          `json:"id"`
	SessionID string          `json:"sessionId"`
	ToolUseID string          `json:"toolUseId"`
	ToolInput json.RawMessage `json:"toolInput"`
}

// handleMirrorAskOpen is POST /mirror/ask: 201 {id, state}, at once — the
// terminal's picker is waiting for the hook to return.
//
// The question is the token's own owner's and host's (askq.Key): muster shows
// it only in a window that host lists as running that Claude session, and only
// to that owner, so a host can register nothing anywhere else.
func (s *Server) handleMirrorAskOpen(w http.ResponseWriter, r *http.Request) {
	if s.ext.Mirror == nil || s.asks == nil {
		http.NotFound(w, r)
		return
	}
	a, can := s.ext.Mirror.(mirrorAsker)
	if !can {
		http.NotFound(w, r)
		return
	}
	owner, host, ok := a.AuthenticateHost(w, r)
	if !ok {
		return
	}
	var req mirrorAskOpenRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, mirrorAskBodyMax)).Decode(&req); err != nil {
		http.Error(w, "the registration is not JSON within its size bound", http.StatusBadRequest)
		return
	}
	if !mirror.ValidClaudeSession(req.SessionID) || !toolUseIDPattern.MatchString(req.ToolUseID) {
		http.Error(w, "a registration needs the call's session_id and tool_use_id", http.StatusBadRequest)
		return
	}
	qs, err := askq.ParseInput(req.ToolInput)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	e, err := s.asks.Open(askq.Key{Owner: owner, Source: askSourceMirror, Scope: host, Session: req.SessionID, ToolUseID: req.ToolUseID}, qs, req.ID)
	if err != nil {
		status := http.StatusBadRequest
		switch {
		case errors.Is(err, askq.ErrFull):
			status = http.StatusServiceUnavailable
		case errors.Is(err, askq.ErrIDTaken):
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.logger.Printf("mirror: %s asks %d question(s) in session %s (%s)", host, len(qs), req.SessionID, e.ID)
	s.watchAsks(owner, host, req.SessionID)
	s.writeJSON(w, http.StatusCreated, map[string]any{"id": e.ID, "state": e.State})
}

// askWindow resolves a card request's (host, session, window) against the
// viewing principal's hosts: the entry (whose ClaudeSession keys its
// questions; "" for a window with no Claude session, which has none) and its
// host. ok false has answered (404: not the principal's host, or not a listed
// window).
func (s *Server) askWindow(w http.ResponseWriter, r *http.Request, host, session, window string) (h mirror.HostView, e mirror.SessionView, ok bool) {
	if s.ext.Mirror == nil || s.asks == nil {
		http.NotFound(w, r)
		return h, e, false
	}
	h, e, listed, _, found := s.mirrorEntry(r, host, session, window)
	if !found || !listed {
		http.NotFound(w, r)
		return h, e, false
	}
	return h, e, true
}

// askKey is the key of the call tool in e's Claude session, for the window's
// owner (windowOwner: a team host's questions are the team's, registered
// under its token's owner — team sharing 2b.4's pane answer).
func askKey(r *http.Request, h mirror.HostView, e mirror.SessionView, tool string) askq.Key {
	return askq.Key{Owner: windowOwner(r.Context()), Source: askSourceMirror, Scope: h.Host, Session: e.ClaudeSession, ToolUseID: tool}
}

// questionCard is entry x as a card of e's window, h being its host. Its
// WindowName (what "Cancel question"'s dialog calls the window) is the
// window's stable name (mirrorWindowName), never its codename alone.
func (s *Server) questionCard(ctx context.Context, h mirror.HostView, e mirror.SessionView, x askq.Entry) ui.MirrorAskLiveView {
	return questionCardNamed(h, e, x, s.mirrorWindowName(ctx, e))
}

// questionCardNamed is questionCard with the window's name already resolved
// (mirrorWindowName) — for a caller drawing several cards of one window, which
// reads the name once (handleMirrorAsks).
func questionCardNamed(h mirror.HostView, e mirror.SessionView, x askq.Entry, name string) ui.MirrorAskLiveView {
	v := ui.MirrorAskLiveView{Ref: mirrorRef(e), ToolID: x.Key.ToolUseID, Questions: x.Questions, Answers: x.Answers, Note: x.Note,
		WindowName: name, CanCancel: h.Interactive && h.Online && h.AskCancel}
	switch {
	case x.State == askq.Pending:
		v.State = ui.AskStatePending
	case x.State == askq.Typing:
		v.State, v.Answers = ui.AskStateTyping, x.Typed
	case x.State == askq.Failed:
		v.State, v.Retry = ui.AskStateFailed, x.Retry
		if x.Left != nil {
			v.Chosen = x.Left.Choices
		}
		// The failure's own record (answers_page.go), and — when typing again
		// cannot work (the picker is gone or unreadable) and the answer is
		// known — "Send as a message" (handleMirrorAskMessage).
		v.Record = answersCardPath(x.Key.ToolUseID)
		v.Message = askattempt.Recovery(x.Reason) == askattempt.RecoverMessage && len(x.Typed) > 0 && !x.Sending &&
			h.Interactive && h.Online
	case x.State == askq.Answered:
		v.State = ui.AskStateAnsweredTerminal
		if x.By == askq.ByMuster {
			v.State = ui.AskStateAnswered
		}
	case x.State == askq.Declined:
		v.State = ui.AskStateDeclined
	case x.State == askq.Superseded:
		v.State = ui.AskStateSuperseded
	default:
		v.State = ui.AskStateExpired
	}
	switch {
	case !h.Interactive:
		v.Unanswerable = ui.MirrorReadOnlyNote(h.Host)
	case !h.Online:
		v.Unanswerable = "This host is offline — answer it in the terminal."
	case !h.AskAnswer:
		v.Unanswerable = "This host's muster-mirror cannot type an answer into the terminal — update it, or answer in the terminal."
	}
	return v
}

// writeAskLive answers with one card of the live region, its state in
// X-Ask-State.
func (s *Server) writeAskLive(w http.ResponseWriter, status int, v ui.MirrorAskLiveView) {
	// Every "Other" box carries the microphone (ui/dictate.go) while
	// dictation is on: here, and in handleMirrorAsks, the two places a card
	// is written.
	v.Dictate = s.dictatePath()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Ask-State", v.State)
	w.WriteHeader(status)
	if err := ui.MirrorAskLive(v).Render(w); err != nil {
		s.logger.Printf("mirror: render question card: %v", err)
	}
}

// handleMirrorAsks is GET ui.MirrorAsksPath?host&session&window: the window's
// live region — a card for every question its Claude session is asking, and
// for each resolved in the last mirrorAskShownFor.
func (s *Server) handleMirrorAsks(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	h, e, ok := s.askWindow(w, r, q.Get("host"), q.Get("session"), q.Get("window"))
	if !ok {
		return
	}
	var vs []ui.MirrorAskLiveView
	// 🔴 A TEAM HOST'S WINDOW (team sharing 2b.3): its questions are the
	// TEAM's (the hook registers them under the token's owner), read by the
	// request's target. An answer typed into the pane is typing (2b.4): an
	// operator's or a manager's (its routes are mirrorTeamOperate), so a
	// viewer's cards are drawn UNANSWERABLE (teamWatcherOf, the one rule the
	// Asks list draws a team's asks by too).
	watchOnly := teamWatcherOf(r.Context(), mirror.TargetOwner(r.Context()))
	// An opencode or Codex window's ask, read live from its host
	// (mirror_opencode_ask.go).
	if !watchOnly {
		if p, ok := openCodePending(h, e); ok {
			vs = append(vs, s.openCodeLiveCard(r, h, e, p))
		} else if v, ok := terminalAskCard(h, e); ok {
			vs = append(vs, v)
		}
	}
	if e.ClaudeSession != "" {
		// The window's name, read once per poll, not once per card.
		var name string
		for i, x := range s.asks.ForSession(windowOwner(r.Context()), askSourceMirror, h.Host, e.ClaudeSession, mirrorAskShownFor) {
			if i == 0 {
				name = s.mirrorWindowName(r.Context(), e)
			}
			c := questionCardNamed(h, e, x, name)
			if watchOnly {
				c.Unanswerable, c.CanCancel, c.Retry, c.Message = MirrorTeamAskNote, false, false, false
			}
			vs = append(vs, c)
		}
	}
	dict := s.dictatePath()
	for i := range vs {
		vs[i].Dictate = dict
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err := ui.MirrorAsksLive(vs).Render(w); err != nil {
		s.logger.Printf("mirror: render question cards: %v", err)
	}
}

// MirrorTeamAskNote is what a team host's question card says in place of its
// answer controls to a VIEWER of the team (team sharing 2b.3, 2b.4).
const MirrorTeamAskNote = "This is a team session and you are a viewer of its team: an operator or a manager answers its question."

// askPartlyFilled ends a failure note when muster may have typed part of the
// answer before it stopped.
const askPartlyFilled = " The picker may be partly filled in — check what it shows before you submit it in the terminal."

// The failure notes a card can show, by what happened.
const (
	// askNoteLost: muster's own keys stopped part way (the picker did not
	// show what a key should have produced). Muster recorded what it typed,
	// so trying again continues it.
	askNoteLost = "Muster lost track of the terminal's picker part-way through typing your answer, and nothing was submitted. " +
		"Try again: muster continues from where it stopped."
	// askNoteLostUnknown: as askNoteLost, with nothing recorded to continue.
	askNoteLostUnknown = "Muster lost track of the terminal's picker while typing your answer, and nothing was submitted." + askPartlyFilled
	// askNoteTouched: the picker is not as muster left it — someone typed in
	// the terminal.
	askNoteTouched = "Someone else has started answering it in the terminal — finish it there."
)

// askTypeFailure is what a card says when muster could not type the answer
// in: what happened, and what to do next — try again here, or answer in the
// terminal; and, when keys may have been typed before it stopped and muster
// cannot continue them, that the picker may be partly filled in. resumable
// says muster recorded what it typed (the next answer continues it); typed
// that keys of muster's reached the picker before it stopped.
func askTypeFailure(err error, resumable, typed bool) string {
	switch {
	case errors.Is(err, mirror.ErrAskNoPicker):
		return "The question is no longer on the terminal's screen — it was answered or dismissed there."
	// Before lost and touched: muster could not read the question — which
	// says nothing about anyone in the terminal, so the card does not either.
	case errors.Is(err, mirror.ErrAskUnreadable) && errors.Is(err, mirror.ErrAskLost):
		return "Couldn't type it in: the question went off the terminal's screen while typing (its picker is taller than the terminal), and nothing was submitted." + askPartlyFilled
	case errors.Is(err, mirror.ErrAskUnreadable):
		return "Couldn't read this question off the terminal's screen as the one muster was sent — answer it in the terminal."
	case errors.Is(err, mirror.ErrAskTouched) && typed:
		return askNoteTouched + askPartlyFilled
	case errors.Is(err, mirror.ErrAskTouched):
		return askNoteTouched
	case errors.Is(err, mirror.ErrAskBusy):
		return "Another answer is being typed into this terminal — wait for it, then try again (or answer in the terminal)."
	case errors.Is(err, mirror.ErrAskUnrecognised):
		return "Couldn't recognise the terminal's picker (Claude Code may have changed) — answer it in the terminal."
	case errors.Is(err, mirror.ErrAskLost) && resumable:
		return askNoteLost
	case errors.Is(err, mirror.ErrAskLost):
		return askNoteLostUnknown
	case errors.Is(err, mirror.ErrAskUnsupported):
		return "This host's muster-mirror cannot type an answer into the terminal — answer it there."
	case errors.Is(err, mirror.ErrAskNotSent) && (errors.Is(err, mirror.ErrHostOffline) || errors.Is(err, mirror.ErrHostDisconnected)):
		return "The host is offline — answer it in the terminal."
	case errors.Is(err, mirror.ErrAskNotSent):
		return "Couldn't send the answer to the host — answer it in the terminal."
	case errors.Is(err, mirror.ErrHostOffline), errors.Is(err, mirror.ErrHostDisconnected):
		return "The host went offline while typing." + askPartlyFilled
	}
	return "Couldn't type it in." + askPartlyFilled
}

// askFailure is how a drive that ended in err (AnswerWindow's) leaves the
// question: what the card says, its reason (askTypingResult) and so whether
// it can be tried again from muster (askattempt.Recovery: RecoverRetry), and
// what the picker is known to hold of muster's — choices' first keys
// (mirror.AskKeys). A drive whose outcome is unknown records nothing it may
// have typed (askq.Failure.Settled).
func askFailure(err error, choices []askq.Choice) askq.Failure {
	f := askq.Failure{Settled: mirror.AskOutcomeKnown(err), Reason: askTypingResult(err)}
	if f.Settled && mirror.AskKeys(err) > 0 {
		f.Left = &askq.Progress{Choices: choices, Keys: mirror.AskKeys(err)}
	}
	// Lost part way with what it typed recorded: continue it — the card
	// resends exactly that answer (ui: a fixed retry). Every other
	// recoverable reason: Try again re-reads the picker and resets it first
	// (askq.Progress.Reset).
	resumable := f.Left != nil && errors.Is(err, mirror.ErrAskLost) && !errors.Is(err, mirror.ErrAskUnreadable)
	f.Retry = askattempt.Recovery(f.Reason) == askattempt.RecoverRetry
	f.Note = askTypeFailure(err, resumable, mirror.AskKeys(err) > 0)
	return f
}

// handleMirrorAskAnswer is POST ui.MirrorAskPath: a person's answers, typed
// into the terminal's picker. 200 with the card (typing: the CLI's record of
// the result is what resolves it); 403 + X-Muster-Step-Up for a stale sign-in;
// 409 with the card when the question is not open, or when typing failed (the
// card says why, and that the terminal has it); 400 for answers the question
// set (or the picker) cannot take.
func (s *Server) handleMirrorAskAnswer(w http.ResponseWriter, r *http.Request) {
	att := s.beginAttempt(r, askattempt.DoorCard, askattempt.ActionSubmit, askattempt.MethodTyped)
	defer att.done()
	r.Body = http.MaxBytesReader(w, r.Body, mirrorAskFormMax)
	if err := r.ParseForm(); err != nil {
		att.end("too-large")
		http.Error(w, "the answers are too large", http.StatusRequestEntityTooLarge)
		return
	}
	att.a.Door = cardDoor(r.PostForm)
	tool := r.PostFormValue("tool")
	att.where(r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"), tool)
	h, e, ok := s.askWindow(w, r, r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"))
	if !ok {
		att.end("not-found")
		return
	}
	if rt, ok := e.Spec(); ok && rt.PendingNamesAsk {
		att.a.Runtime, att.a.Method = askWordsOf(rt.Name).attempt, askattempt.MethodRelayed
	}
	if !h.Interactive {
		att.end("read-only")
		http.Error(w, mirror.ViewOnlyWords(h.Host), http.StatusConflict)
		return
	}
	if !stepup.Admit(r.Context(), s.stepUpNow()) {
		att.end("step-up")
		refuseStale(w)
		return
	}
	if att.a.Method == askattempt.MethodRelayed {
		// An opencode or Codex window's ask: relayed through its host
		// (mirror_opencode_ask.go), never typed.
		s.handleOpenCodeAskAnswer(w, r, h, e, att)
		return
	}
	if !toolUseIDPattern.MatchString(tool) {
		att.end("invalid")
		http.Error(w, "an answer names the call it answers (tool)", http.StatusBadRequest)
		return
	}
	if e.ClaudeSession == "" {
		att.end("not-found")
		http.NotFound(w, r)
		return
	}
	key := askKey(r, h, e, tool)
	entry, found := s.asks.Find(key)
	if !found {
		att.end("not-found")
		http.NotFound(w, r)
		return
	}
	att.shape(entry.Questions, nil)
	if !entry.State.Open() {
		att.end("closed")
		s.writeAskLive(w, http.StatusConflict, s.questionCard(r.Context(), h, e, entry))
		return
	}
	choices, answers, err := askq.FromForm(entry.Questions, r.PostForm)
	if err != nil {
		att.end("invalid")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	att.shape(entry.Questions, choices)
	res := s.typeAskChoices(r.Context(), h, e, key, entry, choices, answers)
	switch {
	case res.err != nil:
		att.failed(res.err)
		s.writeAskLive(w, res.status, s.questionCard(r.Context(), h, e, res.entry))
		return
	case !res.card && res.status == http.StatusNotFound:
		att.end(res.kind)
		http.NotFound(w, r)
		return
	case !res.card:
		att.end(res.kind)
		http.Error(w, res.msg, res.status)
		return
	}
	att.end(res.kind)
	s.writeAskLive(w, res.status, s.questionCard(r.Context(), h, e, res.entry))
}

// askTyped is one typing of an answer into a held picker (typeAskChoices):
// the entry as it stands after, the answer's status and — when card is false —
// its plain-text refusal, the attempt's end (kind) and, for a typing that
// failed, its error.
type askTyped struct {
	entry  askq.Entry
	status int
	card   bool
	msg    string
	kind   string
	err    error
}

// typeAskChoices types choices (answers, as the CLI records them) into window
// e's picker for question set entry (key): its host must answer asks, the
// entry must not be typing already (a double submit is "duplicate", never
// typed twice), and the host types it reading the pane before and after every
// key. 🔴 THE ONE TYPING OF AN ANSWER: every answer to a held picker types
// through it (the person's card, handleMirrorAskAnswer, among them).
func (s *Server) typeAskChoices(ctx context.Context, h mirror.HostView, e mirror.SessionView, key askq.Key, entry askq.Entry,
	choices []askq.Choice, answers map[string]string) askTyped {
	a, can := s.ext.Mirror.(mirrorAsker)
	if !can || !h.AskAnswer {
		return askTyped{status: http.StatusConflict, msg: mirror.ErrAskUnsupported.Error(), kind: "unsupported"}
	}
	retrying := entry.State == askq.Failed
	got, again, err := s.asks.BeginTyping(key, answers)
	switch {
	case errors.Is(err, askq.ErrNotFound):
		return askTyped{status: http.StatusNotFound, kind: "not-found"}
	case errors.Is(err, askq.ErrBusy):
		return askTyped{entry: got, status: http.StatusConflict, card: true, kind: "in-progress"}
	case errors.Is(err, askq.ErrClosed):
		return askTyped{entry: got, status: http.StatusConflict, card: true, kind: "closed"}
	case err != nil:
		return askTyped{status: http.StatusBadRequest, msg: err.Error(), kind: "invalid"}
	case again:
		// The same answers again (a double submit): already typed, or being
		// typed — never typed twice.
		return askTyped{entry: got, status: http.StatusOK, card: true, kind: "duplicate"}
	}
	// 🔴 NOT THE REQUEST'S CONTEXT: a page that goes away (a dropped
	// connection, a closed tab) must not end the wait while the host may
	// still be typing — that would mark the answer failed and let another
	// drive start into the same picker. The hub bounds the wait itself.
	// got.Left is what an earlier drive is known to have left in the picker:
	// the host continues it when the picker shows exactly that. A Try again
	// after a failure also asks the host to re-read the picker and reset it to
	// its first option when it is neither (askq.Progress.Reset).
	prior := got.Left
	if retrying {
		if prior == nil {
			prior = &askq.Progress{}
		}
		prior.Reset = true
	}
	err = a.AnswerWindow(context.WithoutCancel(ctx), h.Host, e.Session, e.Window, entry.Questions, choices, prior)
	metrics.MirrorAskTyping.WithLabelValues(askTypingResult(err)).Inc()
	if err != nil {
		s.logger.Printf("mirror: typing an answer into %s/%s%s failed: %v", h.Host, e.Session, e.Window, err)
		failed, _ := s.asks.TypingFailed(key, askFailure(err, choices))
		return askTyped{entry: failed, status: http.StatusConflict, card: true, err: err}
	}
	s.asks.TypingDone(key)
	s.logger.Printf("mirror: typed an answer into %s/%s%s (%s)", h.Host, e.Session, e.Window, got.ID)
	// The watcher resolves it from the CLI's record; a page reading this
	// before then shows "typing".
	now, _ := s.asks.Find(key)
	return askTyped{entry: now, status: http.StatusOK, card: true, kind: "typed"}
}

// askCancelFailure is what a card says when muster could not dismiss its
// picker: what happened, and whether the Escape was sent.
func askCancelFailure(err error) string {
	switch {
	case errors.Is(err, mirror.ErrAskNoPicker):
		return "The question is no longer on the terminal's screen — nothing was sent."
	case errors.Is(err, mirror.ErrAskBusy):
		return "An answer is being typed into this terminal — nothing was sent. Try again once it is done."
	case errors.Is(err, mirror.ErrAskTouched):
		return "The terminal's picker changed while muster was reading it — nothing was sent."
	case errors.Is(err, mirror.ErrAskUnreadable), errors.Is(err, mirror.ErrAskUnrecognised):
		return "Couldn't read the terminal's picker as this question — nothing was sent. Press Esc in the terminal."
	case errors.Is(err, mirror.ErrAskCancelUnsupported), errors.Is(err, mirror.ErrAskUnsupported):
		return "This host's muster-mirror cannot dismiss a question — press Esc in the terminal."
	case errors.Is(err, mirror.ErrAskNotSent) && (errors.Is(err, mirror.ErrHostOffline) || errors.Is(err, mirror.ErrHostDisconnected)):
		return "The host is offline — nothing was sent."
	case errors.Is(err, mirror.ErrAskNotSent):
		return "Couldn't reach the host — nothing was sent."
	}
	return "Couldn't dismiss it — check the terminal."
}

// handleMirrorAskCancel is POST ui.MirrorAskCancelPath: dismiss a question's
// picker in the terminal with ONE Escape (the host's askdrive.Cancel). 200
// with the card, saying the Esc was sent (the CLI's record of the call ending
// unanswered then resolves it, as any dismissal); 409 with the card when the
// question is not open,
// or with what happened (text) when the host refused; 404 for a question
// that is not the request's owner's.
//
// 🔴 THE SAME GATES AS AN ANSWER BUT ONE (handleMirrorAskAnswer): a
// same-origin request from the session's owner (requireOperatorWrite;
// another owner's host is not found), a host that advertised -interactive
// and AskCancel — and NO step-up re-authentication, an operator decision:
// the page asks for confirmation in a dialog naming the window. The host
// checks the rest: a picker on screen, the pane's one-drive lock.
func (s *Server) handleMirrorAskCancel(w http.ResponseWriter, r *http.Request) {
	att := s.beginAttempt(r, askattempt.DoorCard, askattempt.ActionDismiss, askattempt.MethodEscape)
	defer att.done()
	r.Body = http.MaxBytesReader(w, r.Body, mirrorAskFormMax)
	if err := r.ParseForm(); err != nil {
		att.end("too-large")
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	att.a.Door = cardDoor(r.PostForm)
	tool := r.PostFormValue("tool")
	att.where(r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"), tool)
	h, e, ok := s.askWindow(w, r, r.PostFormValue("host"), r.PostFormValue("session"), r.PostFormValue("window"))
	if !ok {
		att.end("not-found")
		return
	}
	if !h.Interactive {
		att.end("read-only")
		http.Error(w, mirror.ViewOnlyWords(h.Host), http.StatusConflict)
		return
	}
	if rt, ok := e.Spec(); ok && rt.AsksAsForms {
		att.a.Runtime, att.a.Method = askWordsOf(rt.Name).attempt, askattempt.MethodRelayed
		code, text, reason := s.dismissCodexQuestion(r, h, e, tool)
		att.end(reason)
		v := ui.MirrorAskLiveView{Ref: mirrorRef(e), ToolID: tool, State: ui.AskStateExpired, Note: text, Agent: askWordsOf(rt.Name).agent}
		s.writeAskLive(w, code, v)
		return
	}
	if !toolUseIDPattern.MatchString(tool) {
		att.end("invalid")
		http.Error(w, "a dismissal names the call it dismisses (tool)", http.StatusBadRequest)
		return
	}
	if e.ClaudeSession == "" {
		att.end("not-found")
		http.NotFound(w, r)
		return
	}
	key := askKey(r, h, e, tool)
	entry, err := s.asks.Dismissing(key)
	att.shape(entry.Questions, nil)
	switch {
	case errors.Is(err, askq.ErrNotFound):
		att.end("not-found")
		http.NotFound(w, r)
		return
	case errors.Is(err, askq.ErrClosed):
		att.end("closed")
		s.writeAskLive(w, http.StatusConflict, s.questionCard(r.Context(), h, e, entry))
		return
	case errors.Is(err, askq.ErrBusy):
		att.end("in-progress")
		s.writeAskLive(w, http.StatusConflict, s.questionCard(r.Context(), h, e, entry))
		return
	case err != nil:
		att.end("invalid")
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	c, can := s.ext.Mirror.(mirrorAskCanceller)
	if !can || !h.AskCancel {
		att.end("unsupported")
		http.Error(w, askCancelFailure(mirror.ErrAskCancelUnsupported), http.StatusConflict)
		return
	}
	// Not the request's context, as for an answer: a page that goes away must
	// not end the wait while the host may be sending the key.
	note, err := c.CancelAsk(context.WithoutCancel(r.Context()), h.Host, e.Session, e.Window)
	if err != nil {
		att.failed(err)
		s.logger.Printf("mirror: dismissing a question in %s/%s%s failed: %v", h.Host, e.Session, e.Window, err)
		http.Error(w, askCancelFailure(err), http.StatusConflict)
		return
	}
	att.end("dismissed")
	s.logger.Printf("mirror: dismissed a question in %s/%s%s with Escape (%s)", h.Host, e.Session, e.Window, entry.ID)
	v := s.questionCard(r.Context(), h, e, entry)
	// The host's note says the picker is still showing (the Escape did not
	// take): the question is still the person's to answer or dismiss.
	v.Sent, v.SentShowing = note, note != ""
	if note == "" {
		v.Sent = "Esc sent — the question left the terminal's screen."
	}
	s.writeAskLive(w, http.StatusOK, v)
}

// ---------------------------------------------------------------------------
// THE QUESTION WATCHER: for every (owner, host, Claude session) with open
// questions, the window's transcript, read through the host (WatchWindow), for
// each call's result — a tool_result whose record carries toolUseResult
// {questions, answers} (cctranscript.Event.Ask) answered it; one without
// answers (a dismissed picker) declined it. One watch per session, ended once
// it has no open question; restarted while it has one (a host reconnect, a
// window not listed yet).
//
// 🔴 A HOST'S QUESTION WATCHES ARE BOUNDED AND TAKE TURNS: at most
// askWatchPerHost stream at once, the rest queued and rotated so every session
// is read in turn (mirror_ask_slots.go: the bound, the watch-slot budget, and
// what a session loses while it waits its turn).
// ---------------------------------------------------------------------------

type askWatchKey struct {
	owner         int64
	host, session string
}

// askWatchRetry is how long a watch waits before looking again for the window
// (not listed yet, host offline) or after its stream ended.
const askWatchRetry = 2 * time.Second

// askGoneGrace is how long a session with open questions may be missing from
// its host's windows, while the host is online, before its questions are
// expired as gone.
//
// A listing can drop a session for a while that has not ended (Claude Code
// restarting in the pane, a window moved): such a FALSELY gone question is
// reopened when the session is listed waiting again and the open-question
// scan reads the call still open (askq.Store.Restore) — so the grace stays
// short, and decides only how soon a really-ended session's card stops
// offering an answer.
const askGoneGrace = 30 * time.Second

// askGoneNote is the card's note for a question whose session went away.
const askGoneNote = "Claude's session in this window ended (or the window closed) before the question was answered."

// askWatchers is the set of running watches.
type askWatchers struct {
	mu      sync.Mutex
	running map[askWatchKey]bool
	// retry replaces askWatchRetry, grace askGoneGrace, turn askWatchTurn
	// (tests; 0 = default); clock the slots' time.Now (tests; nil = default).
	retry, grace, turn time.Duration
	clock              func() time.Time
	// slots is the question watches' share of each host's watch slots
	// (mirror_ask_slots.go).
	slots askSlots
	// subs are the rendered views' sockets listening for k's questions
	// (askSubscribe).
	subs map[askWatchKey]map[chan struct{}]bool
}

func (w *askWatchers) goneGrace() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.grace > 0 {
		return w.grace
	}
	return askGoneGrace
}

func (w *askWatchers) retryEvery() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.retry > 0 {
		return w.retry
	}
	return askWatchRetry
}

// askPrincipal is ctx acting as owner, through authz.ViaAsk: how the watcher
// and the open-question scan read that owner's window's transcript. Its
// callers are watchAsks, handed the owner of a registered question, and
// scanOpenAsk, handed the owner the mirror hub's nudge named;
// internal/authz's withPrincipalLedger lists it.
func (s *Server) askPrincipal(ctx context.Context, owner int64) context.Context {
	return authz.WithPrincipal(ctx, s.principalFor(ctx, owner, authz.ViaAsk))
}

// watchAsks makes sure a watch runs for (owner, host, claudeSession).
func (s *Server) watchAsks(owner int64, host, claudeSession string) {
	k := askWatchKey{owner, host, claudeSession}
	s.askWatch.mu.Lock()
	if s.askWatch.running == nil {
		s.askWatch.running = map[askWatchKey]bool{}
	}
	if s.askWatch.running[k] {
		s.askWatch.mu.Unlock()
		return
	}
	s.askWatch.running[k] = true
	s.askWatch.mu.Unlock()
	safeGo(s.logger, "mirror: watch a session's questions", func() {
		defer func() {
			s.askWatch.mu.Lock()
			delete(s.askWatch.running, k)
			s.askWatch.mu.Unlock()
			// A question opened as this watch was ending: watch again — as a
			// new comer to its host's slots (runAskWatch gave up this one's
			// slot or queue place as it ended), so the cap holds.
			if len(s.asks.OpenIn(owner, askSourceMirror, host, claudeSession)) > 0 && s.streams.context().Err() == nil {
				s.watchAsks(owner, host, claudeSession)
			}
		}()
		s.runAskWatch(s.askPrincipal(s.streams.context(), owner), k)
	})
}

// runAskWatch is one session's watch, until it has no open question or the
// server ends.
//
// 🔴 A SESSION THAT GOES AWAY TAKES ITS QUESTIONS WITH IT: once the host has
// been ONLINE and not listed the Claude session for askGoneGrace in all
// (Claude exited, the window closed), its open questions are expired with
// askGoneNote. Time the host is OFFLINE does not count: a host reconnecting
// (its backoff reaches a minute) is not a session ending. And an expired
// question is still watched while retained: a result that turns up later (the
// session came back) still resolves it, and the scan reading it open again
// reopens it.
//
// 🔴 A LISTED SESSION'S QUESTION NEVER AGES OUT: every look that finds the
// session listed marks its questions Seen (askq.Store.Seen), so MaxOpen only
// ever expires a question whose session has not been seen for that long.
func (s *Server) runAskWatch(ctx context.Context, k askWatchKey) {
	open := func() bool { return len(s.asks.OpenIn(k.owner, askSourceMirror, k.host, k.session)) > 0 }
	watched := func() bool { return len(s.asks.Watched(k.owner, askSourceMirror, k.host, k.session)) > 0 }
	var missing time.Duration // online and not listing the session, in all
	var missingAt time.Time   // when that was last seen (zero: not now)
	// Its slot, or its place in its host's queue, goes with the watch.
	defer s.askWatch.slotLeave(k)
	for ctx.Err() == nil && watched() {
		e, found := s.askSessionWindow(ctx, k)
		now := time.Now()
		switch {
		case found:
			missing, missingAt = 0, time.Time{}
			s.asks.Seen(k.owner, askSourceMirror, k.host, k.session)
		case !s.askHostOnline(ctx, k.host):
			missingAt = time.Time{} // paused while the host is away
		default:
			if !missingAt.IsZero() {
				missing += now.Sub(missingAt)
			}
			missingAt = now
			if missing >= s.askWatch.goneGrace() && open() {
				if n := s.asks.Gone(k.owner, askSourceMirror, k.host, k.session, askGoneNote); n > 0 {
					s.logger.Printf("mirror: %d question(s) of a Claude session on %s expired: the session is gone", n, k.host)
				}
			}
		}
		// One of its host's askWatchPerHost slots, or a place in its queue
		// (mirror_ask_slots.go). A session not listed (or its host away) has
		// nothing to stream, so it holds neither.
		var granted bool
		var wake <-chan struct{}
		if found {
			granted, wake = s.askWatch.slotWant(k)
		} else {
			s.askWatch.slotLeave(k)
		}
		if granted {
			wctx, cancel := context.WithCancel(ctx)
			// Stop once nothing is open (resolved here, or expired).
			stop := make(chan struct{})
			safeGo(s.logger, "mirror: end a question watch", func() {
				t := time.NewTicker(s.askWatch.retryEvery())
				defer t.Stop()
				for {
					select {
					case <-stop:
						return
					case <-t.C:
						// Nothing open any more, or the session left its
						// window, or its turn is over and another session
						// of its host is queued: end this watch (the loop
						// above decides, and queues it again behind them).
						_, listed := s.askSessionWindow(ctx, k)
						if !watched() || !listed || s.askWatch.slotTurnOver(k) {
							cancel()
							return
						}
						s.asks.Seen(k.owner, askSourceMirror, k.host, k.session)
					}
				}
			})
			_ = s.ext.Mirror.WatchWindow(wctx, e.Host, e.Session, e.Window, "", 0, func(m mirror.Msg) error {
				if m.Gen != "" && m.Gen != k.session {
					cancel() // another conversation is in the window now
					return nil
				}
				s.resolveAsks(k, m.Events)
				if !watched() {
					cancel()
				}
				return nil
			})
			close(stop)
			cancel()
			// Hand the slot on: to the queue's head at once; this session
			// asks again after the wait below, behind whoever is queued.
			s.askWatch.slotLeave(k)
			wake = nil
		}
		select {
		case <-ctx.Done():
		case <-wake: // given a slot: look again now
		case <-time.After(s.askWatch.retryEvery()):
		}
	}
}

// askHostOnline reports whether owner's host is online now.
func (s *Server) askHostOnline(ctx context.Context, host string) bool {
	for _, h := range s.ext.Mirror.Hosts(ctx) {
		if h.Host == host {
			return h.Online
		}
	}
	return false
}

// askSessionWindow is the window of k's host that runs k's Claude session.
func (s *Server) askSessionWindow(ctx context.Context, k askWatchKey) (mirror.SessionView, bool) {
	for _, h := range s.ext.Mirror.Hosts(ctx) {
		if h.Host != k.host || !h.Online {
			continue
		}
		for _, e := range h.Entries() {
			if e.Claude && e.ClaudeSession == k.session {
				return e, true
			}
		}
	}
	return mirror.SessionView{}, false
}

// resolveAsks records the results among evs of k's open questions.
func (s *Server) resolveAsks(k askWatchKey, evs []cctranscript.Event) {
	for _, ev := range evs {
		if ev.Kind != cctranscript.KindToolResult || ev.ToolID == "" {
			continue
		}
		var answers map[string]string
		if ev.Ask != nil && ev.Ask.Answers != nil {
			answers = ev.Ask.Answers
		}
		// Only the calls this session asked: any other tool's result names a
		// tool id with no question, and Resolve leaves it alone.
		if e, ok := s.asks.Resolve(k.owner, askSourceMirror, k.host, k.session, ev.ToolID, answers); ok {
			s.logger.Printf("mirror: question %s in %s resolved: %s %s", e.ID, k.host, e.State, strings.TrimSpace(e.By))
		}
	}
}

// askSubscribe is a channel that receives (coalesced) whenever a question of
// k changes, and its cancel: what a rendered view's socket listens on.
func (s *Server) askSubscribe(k askWatchKey) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	s.askWatch.mu.Lock()
	if s.askWatch.subs == nil {
		s.askWatch.subs = map[askWatchKey]map[chan struct{}]bool{}
	}
	if s.askWatch.subs[k] == nil {
		s.askWatch.subs[k] = map[chan struct{}]bool{}
	}
	s.askWatch.subs[k][ch] = true
	s.askWatch.mu.Unlock()
	return ch, func() {
		s.askWatch.mu.Lock()
		delete(s.askWatch.subs[k], ch)
		if len(s.askWatch.subs[k]) == 0 {
			delete(s.askWatch.subs, k)
		}
		s.askWatch.mu.Unlock()
	}
}

// askNotify tells k's subscribers that a question of k changed.
func (s *Server) askNotify(k askWatchKey) {
	s.askWatch.mu.Lock()
	defer s.askWatch.mu.Unlock()
	for ch := range s.askWatch.subs[k] {
		select {
		case ch <- struct{}{}:
		default: // one pending signal is enough
		}
	}
}
