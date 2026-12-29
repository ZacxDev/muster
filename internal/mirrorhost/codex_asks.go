package mirrorhost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/atomicfile"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/redact"
)

// WHAT A CODEX WINDOW ASKS THE OWNER, AND THE ANSWER, HOST HALF (internal/mirror's
// codex_asks.go):
//
//   - AN APPROVAL: a command Codex's hook is waiting on (codex_hook.go). The answer
//     goes back through that very hook, so it can reach no other command;
//   - THE QUESTIONS of the latest turn that nothing answered (codexhost.Question),
//     read from the session file. The answer is a message handed to `codex queue`
//     (codex_send.go), written as Codex's own terminal writes one: there is no other
//     way in, and Codex and its terminal then take it for the answer it is. It needs
//     -codex-send and a verified binding, as every message to Codex does.
//
// A window with either is WAITING, whatever its turn does (as opencode's is), so
// Asks, the view and the push treat it as they treat every wait. An approval comes
// first, the oldest of several.

// codexHookInput is what Codex tells its PermissionRequest hook.
type codexHookInput struct {
	Event   string          `json:"hook_event_name"`
	Session string          `json:"session_id"`
	Agent   string          `json:"agent_id"` // a subagent's thread
	Cwd     string          `json:"cwd"`
	Tool    string          `json:"tool_name"`
	Input   json.RawMessage `json:"tool_input"`
}

// codexApproval is one command the hook waits on. It never changes: another command
// is another codexApproval, with its own id.
type codexApproval struct {
	id      string // the PromptID muster answers by
	pid     int    // the Codex process
	pane    string
	session string // the conversation its window showed
	since   int64  // Unix ms
	form    mirror.OpenCodeForm

	mu     sync.Mutex
	closed bool
	answer chan string // the owner's, at most one
	took   chan error  // how handing it to Codex went
}

// close ends the wait, and is false when an answer was already given.
func (a *codexApproval) close() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	was := a.closed
	a.closed = true
	return !was
}

func newCodexApproval(ap AgentPane, in codexHookInput, plainly func(string) bool) *codexApproval {
	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	id := mirror.CodexApprovalID(hex.EncodeToString(rnd[:]))
	return &codexApproval{id: id, pid: ap.PID, pane: ap.Pane, session: ap.Gen, since: time.Now().UnixMilli(),
		form: mirror.CodexApprovalForm(id, codexApprovalText(in, plainly)), answer: make(chan string, 1), took: make(chan error, 1)}
}

// codexApprovalText is what the owner reads of in, and whether it can be allowed from
// muster (Blocked). plainly is whether the session's own record shows a call for that
// command which asks for no permission of its own (codexhost's AsksPlainly).
//
// 🔴 WHAT IS NOT KNOWN IS NOT ALLOWED. Only a command of Codex's shell tool, every
// field of which this code knows, can be: any other tool, a field added since, or a
// kind of permission not listed here may ask for more than the command shows.
//
// Two things Codex asks for look like a shell command to its hook (upstream
// codex-rs/core/src/tools/approvals.rs, rust-v0.180.0, read, not measured):
//
//   - a network connection of its managed network: the command that wants it, and
//     "network-access <target>" as the reason. The model writes a command's reason, so
//     those words prove nothing in either direction: whatever starts so is not allowed;
//   - extra permissions inside the sandbox: said nowhere in what the hook gets.
//     Leaving the sandbox is said, and is more than any of them.
func codexApprovalText(in codexHookInput, plainly func(command string) bool) mirror.CodexApproval {
	var f struct {
		Command     string `json:"command"`
		Description string `json:"description"`
		Sandbox     string `json:"sandbox_permissions"`
	}
	dec := json.NewDecoder(strings.NewReader(string(in.Input)))
	dec.DisallowUnknownFields()
	known := dec.Decode(&f) == nil && in.Tool == "Bash" && strings.TrimSpace(f.Command) != "" &&
		(f.Sandbox == "" || f.Sandbox == "require_escalated")
	command := f.Command
	if !known {
		command = strings.TrimSpace(in.Tool + "\n" + string(in.Input))
	}
	a := mirror.CodexApproval{Command: redact.Secrets(command), Reason: redact.Secrets(f.Description), Dir: redact.Secrets(in.Cwd),
		Unsandboxed: f.Sandbox == "require_escalated"}
	switch {
	case !known:
		a.Blocked = mirror.CodexBlockedOther
	case saysNetwork(f.Description) || saysNetwork(f.Command):
		a.Blocked = mirror.CodexBlockedNetwork
	case a.Command != f.Command || redact.HasSecretValue(f.Command):
		a.Blocked = mirror.CodexBlockedHidden
	case a.Dir != in.Cwd:
		a.Blocked = mirror.CodexBlockedDir
	case mirror.CodexApprovalBlock(a) != "":
		a.Blocked = mirror.CodexApprovalBlock(a)
	case !a.Unsandboxed && !plainly(f.Command):
		a.Blocked = mirror.CodexBlockedPermissions
	}
	return a
}

// saysNetwork reports whether s starts as Codex starts a request for a network
// connection.
func saysNetwork(s string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(s)), "network-access")
}

// codexCallSettle is how long the session file may take to show the call the hook asks
// about.
const codexCallSettle = time.Second

// asksPlainly reports whether the session file at path shows command running by a call
// that asks for no permission of its own. A call that never shows is a no.
func (s *CodexSource) asksPlainly(path, command string) bool {
	for end := time.Now().Add(codexCallSettle); ; time.Sleep(codexCallSettle / 10) {
		if meta, err := s.meta(path); err == nil {
			c := s.followed(path)
			c.mu.Lock()
			ok := c.read(path, meta) == nil && c.w.AsksPlainly(command)
			c.mu.Unlock()
			if ok {
				return true
			}
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// pending is a as its window's Pending. Its answers ride along only when the list then
// says all that the card does (mirror's wholeInList): the session's view answers the
// others.
func (a *codexApproval) pending() *mirror.Pending {
	ap := a.form.Approval
	p := &mirror.Pending{Kind: mirror.PendingPermission, PromptID: a.id, Tool: codexCommandTool, Summary: ap.Command, Detail: ap.Reason}
	if ap.Blocked == "" {
		p.Choices, p.Dir, p.Escalated = strings.Join(mirror.OpenCodePermissionChoices, " "), ap.Dir, ap.Unsandboxed
	}
	return mirror.CleanPending(p)
}

// hold lists a as waiting; false when too many are.
func (s *CodexSource) hold(a *codexApproval) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.held) >= maxHeldApprovals {
		return false
	}
	if s.held == nil {
		s.held = map[string]*codexApproval{}
	}
	s.held[a.id] = a
	return true
}

func (s *CodexSource) release(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.held, id)
}

// heldFor is the oldest approval that conversation session of process pid waits on.
func (s *CodexSource) heldFor(pid int, session string) *codexApproval {
	s.mu.Lock()
	defer s.mu.Unlock()
	var first *codexApproval
	for _, a := range s.held {
		if a.pid == pid && a.session == session && (first == nil || a.since < first.since || (a.since == first.since && a.id < first.id)) {
			first = a
		}
	}
	return first
}

// codexFell is an approval that went to Codex's terminal unanswered, when, and whether
// the terminal's prompt was seen since.
type codexFell struct {
	a    *codexApproval
	at   time.Time
	seen bool
}

// codexFellSettle is how long Codex may take to show the prompt a hook left to it:
// until then the window waits on, so that Asks neither drops it nor tells of it twice.
const codexFellSettle = 3 * time.Second

// fell notes that a is asked in its terminal now, which says only that something is.
func (s *CodexSource) fell(a *codexApproval) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fallen == nil {
		s.fallen = map[int]*codexFell{}
	}
	s.fallen[a.pid] = &codexFell{a: a, at: time.Now()}
}

// inTerminal is the approval that process pid's own prompt is about in conversation
// session, as the hook last heard it: nil when it did not, or once that prompt is gone
// (shows false).
func (s *CodexSource) inTerminal(pid int, session string, shows bool) *codexApproval {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.fallen[pid]
	switch {
	case f == nil:
		return nil
	case shows:
		f.seen = true
	case f.a.form.Approval.Blocked != "" && !f.seen && time.Since(f.at) <= codexFellSettle:
		// Never held, so never said to wait: it does once the prompt shows. Codex may
		// refuse it without one (a granular policy, its own reviewer).
		return nil
	case f.seen || time.Since(f.at) > codexFellSettle:
		delete(s.fallen, pid)
		return nil
	}
	if f.a.session != session {
		return nil
	}
	return f.a
}

// decide gives the owner's answer to approval id, once.
func (s *CodexSource) decide(ctx context.Context, id string, allow bool) error {
	s.mu.Lock()
	a := s.held[id]
	delete(s.held, id)
	s.mu.Unlock()
	// 🔴 Taken from the list and closed: a second answer finds nothing to answer.
	if a == nil || !a.close() {
		return fmt.Errorf("%w: it is no longer waiting on this host", errCodexGone)
	}
	d := hookDeny
	if allow {
		d = hookAllow
	}
	a.answer <- d
	select {
	case err := <-a.took:
		if err != nil {
			return fmt.Errorf("%w (%v)", errCodexUnknown, err)
		}
		return nil
	case <-ctx.Done():
		return fmt.Errorf("%w (%v)", errCodexUnknown, ctx.Err())
	}
}

// The causes of a refused answer to a Codex ask, sent as opencode's are
// (mirror.AskRefusalOpenCode…).
var (
	errCodexGone    = errors.New("Codex is no longer waiting on that")
	errCodexNotSent = errors.New("the answer could not be given to Codex")
	errCodexUnknown = errors.New("the answer was given to Codex, which did not say that it took it")
	errCodexRefused = errors.New("that is not an answer it takes")
)

// codexQuestions is what the owner is asked of open questions qs.
type codexQuestions struct {
	id   string
	qs   []codexhost.Question
	form mirror.OpenCodeForm
	// ok: form shows them all as they are, so they can be answered from muster.
	ok bool
}

// codexQuestionsOf is qs as one form. All of them, because the first message Codex
// takes begins a turn, and that closes the rest. Another question is another id.
func codexQuestionsOf(qs []codexhost.Question) codexQuestions {
	sum := sha256.New()
	c := codexQuestions{qs: qs}
	whole := true
	for i, q := range qs {
		fmt.Fprintf(sum, "%s\x00%d\x00", q.Item, q.Index)
		title := redact.Secrets(q.Title)
		// The question goes back beside the answer, on a command line.
		whole = whole && !codexExposes(q.Title)
		fq := mirror.OpenCodeQuestion{Key: fmt.Sprintf("q%d", i), Question: title, Custom: true}
		for _, o := range q.Options {
			label := strings.Join(strings.Fields(o), " ")
			// The label is sent back as the person's own words, so it is offered
			// only when it is shown whole.
			whole = whole && redact.Secrets(o) == o && mirror.OneLine(o, mirror.MaxFormLabel) == label
			fq.Options = append(fq.Options, mirror.OpenCodeOption{Label: label})
		}
		c.form.Questions = append(c.form.Questions, fq)
	}
	c.id = mirror.CodexQuestionID(hex.EncodeToString(sum.Sum(nil)[:16]))
	c.form.PromptID = c.id
	form, ok := mirror.NormalizeOpenCodeForm(c.form)
	c.form, c.ok = form, ok && whole
	return c
}

// codexQuestionTool is what a question's Pending names as its tool.
const codexQuestionTool = "question"

// pending is c as its window's Pending, with an answer only when answerable. over is
// when the turn that posted them ended, 0 while it runs.
func (c codexQuestions) pending(answerable bool, over int64) *mirror.Pending {
	p := &mirror.Pending{Kind: mirror.PendingQuestion, Tool: codexQuestionTool, Summary: redact.Secrets(c.qs[0].Title), PromptID: c.id, TurnOver: over}
	if n := len(c.qs) - 1; n > 0 {
		more := " (and 1 more question)"
		if n > 1 {
			more = fmt.Sprintf(" (and %d more questions)", n)
		}
		p.Summary = mirror.OneLine(p.Summary, mirror.MaxPendingSummary-len([]rune(more))) + more
	}
	if answerable && c.ok {
		p.Choices = mirror.CodexAnswerChoice
		if len(c.qs) == 1 {
			p.Options = strings.Join(labelsOf(c.form.Questions[0]), "\n")
		}
	}
	return mirror.CleanPending(p)
}

func labelsOf(q mirror.OpenCodeQuestion) (out []string) {
	for _, o := range q.Options {
		out = append(out, o.Label)
	}
	return out
}

// asks sets what ap's window waits on when muster can name it: an approval held for
// it, else the open questions of its file. qs is the file's, and why the reason its
// newest running call gave for asking, "" for none.
//
// Codex's title says "Action Required" for a question as for an approval (measured,
// while the turn that posted it runs). The terminal's prompt is an approval when the
// hook just left it one, or a running call gives a reason; else it is the question.
func (s *CodexSource) asks(ap *AgentPane, qs []codexhost.Question, why string) {
	if a := s.heldFor(ap.PID, ap.Gen); a != nil {
		ap.Status, ap.StatusSince, ap.Busy, ap.TurnError = mirror.StatusWaiting, a.since, false, nil
		ap.Pending = a.pending()
		return
	}
	if a := s.inTerminal(ap.PID, ap.Gen, ap.Status == mirror.StatusWaiting); a != nil {
		// The same wait, so since the same moment; nothing in muster answers it now.
		ap.Status, ap.StatusSince, ap.Busy, ap.TurnError = mirror.StatusWaiting, a.since, false, nil
		ap.Pending = a.pending()
		ap.Pending.PromptID, ap.Pending.Choices, ap.Pending.Dir, ap.Pending.Escalated = "", "", "", false
		return
	}
	if qs = s.unanswered(ap.Gen, qs); len(qs) == 0 || (ap.Status == mirror.StatusWaiting && why != "") {
		return
	}
	c := codexQuestionsOf(qs)
	s.mu.Lock()
	sends := s.sends
	s.mu.Unlock()
	// 🔴 A question stops nothing: once its turn is over the window takes a message as
	// an idle one does, and that closes it.
	// How that turn ended (ap.TurnError, of an idle one only) still counts: the queue
	// must not send into a usage limit.
	over := int64(0)
	if ap.Status == mirror.StatusIdle {
		over = ap.StatusSince
	}
	ap.Status, ap.StatusSince, ap.Busy = mirror.StatusWaiting, qs[len(qs)-1].At, false
	ap.Pending = c.pending(sends && ap.Bind == mirror.AgentBindVerified, over)
}

// openQuestions is the open questions of the session file at path, read to its end.
func (s *CodexSource) openQuestions(path string) (codexQuestions, bool) {
	meta, err := s.meta(path)
	if err != nil {
		return codexQuestions{}, false
	}
	c := s.followed(path)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.read(path, meta) != nil {
		return codexQuestions{}, false
	}
	qs := s.unanswered(meta.ThreadID, c.w.Questions())
	if len(qs) == 0 {
		return codexQuestions{}, false
	}
	return codexQuestionsOf(qs), true
}

// codexQuestionKey is question q of conversation session.
func codexQuestionKey(session string, q codexhost.Question) string {
	return fmt.Sprintf("%s %s %d", session, q.Item, q.Index)
}

// maxSettled bounds the questions remembered as settled.
const maxSettled = 256

func settledFile(dir string) string { return filepath.Join(dir, "questions.json") }

// settle notes that qs of session need nobody any more, though their file calls them
// open: Codex holds an answer, which it takes when the turn that posted them ends, or
// the owner dismissed them. Kept beside the hook's records, so that a restart does not
// ask again; best effort.
func (s *CodexSource) settle(session string, qs []codexhost.Question) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, q := range qs {
		s.settled = append(s.settled, codexQuestionKey(session, q))
	}
	if n := len(s.settled) - maxSettled; n > 0 {
		s.settled = slices.Delete(s.settled, 0, n)
	}
	if s.hookDir == "" {
		return
	}
	if b, err := json.Marshal(s.settled); err == nil && os.MkdirAll(s.hookDir, 0o700) == nil {
		_ = atomicfile.Write(settledFile(s.hookDir), b)
	}
}

// unanswered is qs of session without the settled ones.
func (s *CodexSource) unanswered(session string, qs []codexhost.Question) []codexhost.Question {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.DeleteFunc(qs, func(q codexhost.Question) bool { return slices.Contains(s.settled, codexQuestionKey(session, q)) })
}

// codexSource is the backend's CodexSource, if it has one.
func (h *hostSide) codexSource() (*CodexSource, bool) {
	s, ok := capabilityOf[CodexSourcer](h.c.cfg.Backend)
	if !ok || s.CodexSource() == nil {
		return nil, false
	}
	return s.CodexSource(), true
}

// codexAnswer is what this host advertises as Msg.CodexAnswer: the same gate as an
// answer typed for Claude Code.
func (h *hostSide) codexAnswer() bool {
	_, ok := h.codexSource()
	return ok && h.version >= 2 && h.c.cfg.Interactive
}

// codexAsk is the window m names, re-resolved NOW, when it runs Codex and waits on
// exactly the ask promptID.
func (h *hostSide) codexAsk(ctx context.Context, m mirror.Msg, promptID string) (*AgentPane, *CodexSource, error) {
	src, _ := h.codexSource()
	if src == nil || !h.codexAnswer() {
		return nil, nil, fmt.Errorf("%w: this host does not answer Codex (muster-mirror needs -interactive)", errCannotAnswer)
	}
	if err := h.allowed(m); err != nil {
		return nil, nil, err
	}
	if !mirror.ValidCodexAskID(promptID) {
		return nil, nil, fmt.Errorf("%w: not an ask muster names", errCodexGone)
	}
	wi, err := h.window(ctx, m.Session, m.Window)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: %v", errCodexGone, err)
	}
	ag := wi.Agent
	if wi.Claude != nil || ag == nil || ag.Runtime != mirror.RuntimeCodex || ag.Codex == nil || ag.Gen == "" ||
		ag.Status != mirror.StatusWaiting || ag.Pending == nil || ag.Pending.PromptID != promptID {
		return nil, nil, fmt.Errorf("%w: the window's pane is not Codex waiting on that now", errCodexGone)
	}
	return ag, src, nil
}

// askForm is the form of the ask ag's window waits on: an approval's, or its
// questions (then qs holds them).
func (s *CodexSource) askForm(ag *AgentPane) (f mirror.OpenCodeForm, qs codexQuestions, err error) {
	if ag.Pending.Kind == mirror.PendingPermission {
		if a := s.heldFor(ag.PID, ag.Gen); a != nil && a.id == ag.Pending.PromptID {
			return a.form, qs, nil
		}
		return f, qs, fmt.Errorf("%w: it was settled", errCodexGone)
	}
	qs, ok := s.openQuestions(ag.Transcript)
	if !ok || qs.id != ag.Pending.PromptID {
		return f, qs, fmt.Errorf("%w: it was settled", errCodexGone)
	}
	if !qs.ok {
		return f, qs, fmt.Errorf("%w: these questions are answered in the terminal", errCannotAnswer)
	}
	return qs.form, qs, nil
}

// form answers a form request for a Codex window.
func (codexRuntime) form(h *hostSide, m mirror.Msg) {
	out := mirror.Msg{Type: mirror.TypeOpenCodeFormed, ID: m.ID}
	ctx, cancel := context.WithTimeout(h.ctx, 4*time.Second)
	defer cancel()
	f, err := func() (mirror.OpenCodeForm, error) {
		if m.OpenCodeReply == nil {
			return mirror.OpenCodeForm{}, errCodexGone
		}
		ag, src, err := h.codexAsk(ctx, m, m.OpenCodeReply.PromptID)
		if err != nil {
			return mirror.OpenCodeForm{}, err
		}
		f, _, err := src.askForm(ag)
		return f, err
	}()
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Form = &f
	}
	_ = h.send(out)
}

// answer takes the owner's answer to a Codex ask (m.OpenCodeReply) and answers
// answered.
func (codexRuntime) answer(h *hostSide, m mirror.Msg) {
	err := h.answerCodex(m)
	ans := mirror.Msg{Type: mirror.TypeAnswered, ID: m.ID}
	if err != nil {
		ans.Error = err.Error()
		switch {
		case errors.Is(err, errCodexGone):
			ans.Refusal = mirror.AskRefusalOpenCodeGone
		case errors.Is(err, errCodexNotSent):
			ans.Refusal = mirror.AskRefusalOpenCodeUnreachable
		case errors.Is(err, errCodexUnknown):
			ans.Refusal = mirror.AskRefusalOpenCodeUnknown
		case errors.Is(err, errCodexRefused):
			ans.Refusal = mirror.AskRefusalOpenCodeRefused
		case errors.Is(err, errCannotAnswer):
			ans.Refusal = mirror.AskRefusalUnsupported
		}
		h.c.log.Printf("muster-mirror: Codex ask in %q%s not answered: %v", m.Session, windowSuffix(m.Window), err)
	}
	h.nudge()
	_ = h.send(ans)
}

// answerCodex checks the answer against the ask the window waits on NOW, whatever
// muster checked, and gives it to Codex.
func (h *hostSide) answerCodex(m mirror.Msg) error {
	r := m.OpenCodeReply
	if r == nil {
		return fmt.Errorf("%w: no answer", errCodexRefused)
	}
	ctx, cancel := context.WithTimeout(h.ctx, codexSendTimeout)
	defer cancel()
	ag, src, err := h.codexAsk(ctx, m, r.PromptID)
	if err != nil {
		return err
	}
	if r.Dismiss {
		qs, ok := src.openQuestions(ag.Transcript)
		if ag.Pending.Kind != mirror.PendingQuestion || r.Choice != "" || len(r.Picks) > 0 || !ok || qs.id != r.PromptID {
			return fmt.Errorf("%w: only a question that is open is dismissed", errCodexGone)
		}
		src.settle(ag.Gen, qs.qs)
		h.c.log.Printf("muster-mirror: the owner dismissed a question of Codex conversation %s in %q%s", ag.Gen, m.Session, windowSuffix(m.Window))
		return nil
	}
	f, qs, err := src.askForm(ag)
	if err != nil {
		return err
	}
	picks := r.Picks
	if len(picks) == 0 {
		// A button on the Asks card: one of what the list offered.
		if !ag.Pending.Offers(r.Choice) {
			return fmt.Errorf("%w: not an answer it was offered with", errCodexRefused)
		}
		picks = []mirror.OpenCodePick{{Key: f.Questions[0].Key, Picks: []int{codexChoice(f.Questions[0], r.Choice)}}}
	}
	if err := mirror.CheckOpenCodePicks(f, picks); err != nil {
		return fmt.Errorf("%w (%v)", errCodexRefused, err)
	}
	if ag.Pending.Kind == mirror.PendingPermission {
		// 🔴 What the pick says in THIS host's form: one that cannot be allowed
		// offers no such label, so no answer allows it.
		label := f.Questions[0].Options[picks[0].Picks[0]].Label
		if err := src.decide(ctx, r.PromptID, label == mirror.CodexAllowLabel); err != nil {
			return err
		}
		// 🔴 AUDIT LINE: which approval, and how; never the command.
		h.c.log.Printf("muster-mirror: the owner answered %q to a Codex approval in %q%s (%s)", label, m.Session, windowSuffix(m.Window), r.PromptID)
		return nil
	}
	answers := make([]string, len(qs.qs))
	for i, q := range qs.qs {
		if p := picks[i]; p.Other != "" {
			answers[i] = p.Other
		} else {
			answers[i] = q.Options[p.Picks[0]]
		}
	}
	if err := h.queueCodexAnswer(ctx, ag, qs, answers); err != nil {
		return err
	}
	src.settle(ag.Gen, qs.qs)
	h.c.log.Printf("muster-mirror: sent the owner's answer to a question of Codex conversation %s in %q%s", ag.Gen, m.Session, windowSuffix(m.Window))
	return nil
}

// codexChoice is the place in q of an Asks card's answer: a permission's "once" or
// "reject", or a question's label. -1 for none, which no form takes.
func codexChoice(q mirror.OpenCodeQuestion, choice string) int {
	if q.Key == "decision" {
		choice = map[string]string{"once": mirror.CodexAllowLabel, "reject": mirror.CodexRejectLabel}[choice]
	}
	for i, o := range q.Options {
		if o.Label == choice {
			return i
		}
	}
	return -1
}

// queueCodexAnswer hands the answers to qs to Codex's queue. A turn that still runs
// takes them when it ends, so Codex's word that it holds them is then enough.
func (h *hostSide) queueCodexAnswer(ctx context.Context, ag *AgentPane, qs codexQuestions, answers []string) error {
	if !h.codexSend() || ag.Bind != mirror.AgentBindVerified || !codexThreadID.MatchString(ag.Gen) {
		return fmt.Errorf("%w: this host does not send to that Codex conversation", errCannotAnswer)
	}
	// Judged in the clear: in the message each is JSON, which hides one from the rule.
	for _, a := range answers {
		if codexExposes(a) {
			return fmt.Errorf("%w: it holds what looks like a secret, which other users of this computer could read on its way", errCodexRefused)
		}
	}
	_, err := h.queueToCodex(ctx, *ag, codexhost.AnswerText(qs.qs, answers), ag.Codex.Turn == mirror.StatusBusy)
	var cr *codexRefusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &cr) && cr.refusal != mirror.PasteRefusalCodexUnconfirmed:
		return fmt.Errorf("%w (%v)", errCodexNotSent, err)
	}
	return fmt.Errorf("%w (%v)", errCodexUnknown, err)
}
