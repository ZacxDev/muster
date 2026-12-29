package mirror_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// WHAT A CODEX WINDOW ASKS, SERVER HALF: opencode's named asks (opencode_answer.go,
// opencode_form.go) through the same code, read from Msg.CodexAnswer alone, each
// answered as a form.

var (
	cxApproval = "cxa_" + strings.Repeat("0a", 16)
	cxQuestion = "cxq_" + strings.Repeat("0b", 16)
)

// cxAskHost is a host "h" with three Codex windows: @1 waits on an approval, @2 on a
// question, @3 on its own terminal. mod changes its hello.
func cxAskHost(t *testing.T, mod func(m *mirror.Msg)) (*rig, *rawHost) {
	t.Helper()
	w := func(id string, index int, p mirror.Pending) mirror.Window {
		return mirror.Window{Session: "work", ID: id, Index: index, Active: index == 0, Runtime: "codex", AgentSession: cxThread,
			AgentBind: "verified", Status: "waiting", StatusSince: int64(111 + index), Pending: &p}
	}
	r := newRig(t)
	tok, _ := r.store.mint(t, 1, "h")
	m := winHello("h", true,
		w("@1", 0, mirror.Pending{Kind: "permission", Tool: "Command", Summary: "npm publish", Detail: "why", PromptID: cxApproval, Choices: "once reject", Dir: "/w", Escalated: true}),
		w("@2", 1, mirror.Pending{Kind: "question", Tool: "question", Summary: "Which?", PromptID: cxQuestion, Choices: "answer", Options: "a\nb"}),
		w("@3", 2, mirror.Pending{Tool: "Command", Summary: "Command: ls", Last: "because"}))
	m.StatusReport, m.CodexAnswer = true, true
	if mod != nil {
		mod(&m)
	}
	raw, err := r.rawConnect(t, tok, m)
	if err != nil {
		t.Fatal(err)
	}
	r.online(t, 1, "h", "work")
	return r, raw
}

// TestACodexApprovalIsReadAndAnsweredAsAForm: the form and the answer go to the host
// for exactly that window and ask, named as Codex's; the list keeps what each window
// waits on, words only for the terminal's own prompt.
func TestACodexApprovalIsReadAndAnsweredAsAForm(t *testing.T) {
	r, raw := cxAskHost(t, nil)
	hv := r.svc.Hosts(asUser(1))[0]
	spec, _ := mirror.LookupRuntime("codex")
	if !hv.CodexAnswer || hv.OpenCodeAnswer || !hv.AnswersOn(spec) || !hv.FormsOn(spec) {
		t.Fatalf("the host's answers: %+v", hv)
	}
	want := []mirror.Pending{
		{Kind: "permission", Tool: "Command", Summary: "npm publish", Detail: "why", PromptID: cxApproval, Choices: "once reject", Dir: "/w", Escalated: true},
		{Kind: "question", Tool: "question", Summary: "Which?", PromptID: cxQuestion, Choices: "answer", Options: "a\nb"},
		{Tool: "Command", Summary: "Command: ls", Last: "because"},
	}
	for i, w := range hv.Windows {
		if w.Pending == nil || *w.Pending != want[i] {
			t.Errorf("window %d waits on %+v, want %+v", i, w.Pending, want[i])
		}
	}
	ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
	defer cancel()
	go func() {
		eventually(t, "the form request", func() bool { return len(raw.of(mirror.TypeOpenCodeForm)) == 1 })
		m := raw.of(mirror.TypeOpenCodeForm)[0]
		f := mirror.CodexApprovalForm(m.OpenCodeReply.PromptID, mirror.CodexApproval{Command: "npm publish", Reason: "why", Dir: "/w"})
		raw.write(t, mirror.Msg{Type: mirror.TypeOpenCodeFormed, ID: m.ID, Form: &f})
		eventually(t, "the answer", func() bool { return len(raw.of(mirror.TypeAnswer)) == 1 })
		raw.write(t, mirror.Msg{Type: mirror.TypeAnswered, ID: raw.of(mirror.TypeAnswer)[0].ID})
	}()
	f, err := r.svc.OpenCodeForm(ctx, "h", "work", "@1", cxApproval)
	if err != nil || f.Approval == nil || f.Approval.Command != "npm publish" || len(f.Questions[0].Options) != 2 {
		t.Fatalf("the form: %+v (%v)", f, err)
	}
	if err := r.svc.AnswerOpenCodeForm(ctx, "h", "work", "@1", f, []mirror.OpenCodePick{{Key: "decision", Picks: []int{1}}}); err != nil {
		t.Fatal(err)
	}
	if m := raw.of(mirror.TypeAnswer)[0]; m.Runtime != "codex" || m.Window != "@1" || m.OpenCodeReply.PromptID != cxApproval || m.OpenCodeReply.Picks[0].Picks[0] != 1 {
		t.Fatalf("the answer: %+v", m)
	}
}

// TestACodexAnswerIsRefusedBeforeTheHost: nothing reaches a host for an ask its window
// does not wait on now, an answer it does not offer, a stale sign-in, or one that does
// not answer Codex.
func TestACodexAnswerIsRefusedBeforeTheHost(t *testing.T) {
	once := func(r *rig, ctx context.Context, window, prompt, choice string) error {
		return r.svc.AnswerOpenCodeAsk(ctx, "h", "work", window, prompt, choice)
	}
	other := "cxa_" + strings.Repeat("ff", 16)
	for name, c := range map[string]struct {
		mod                    func(m *mirror.Msg)
		window, prompt, choice string
		stale                  bool
		want                   error
	}{
		"another ask's id":         {window: "@1", prompt: other, choice: "once", want: mirror.ErrOpenCodeAskGone},
		"another window's":         {window: "@2", prompt: cxApproval, choice: "once", want: mirror.ErrOpenCodeAskGone},
		"the terminal's own":       {window: "@3", prompt: cxApproval, choice: "once", want: mirror.ErrOpenCodeAskGone},
		"always":                   {window: "@1", prompt: cxApproval, choice: "always", want: mirror.ErrOpenCodeAskGone},
		"a stale sign-in":          {window: "@1", prompt: cxApproval, choice: "once", stale: true, want: mirror.ErrStepUpRequired},
		"an older host":            {mod: func(m *mirror.Msg) { m.CodexAnswer, m.OpenCodeAnswer, m.CodexSend = false, true, true }, window: "@1", prompt: cxApproval, choice: "once", want: mirror.ErrOpenCodeAnswerUnsupported},
		"a host that is read-only": {mod: func(m *mirror.Msg) { m.Interactive = false }, window: "@1", prompt: cxApproval, choice: "once", want: mirror.ErrOpenCodeAnswerUnsupported},
	} {
		t.Run(name, func(t *testing.T) {
			r, raw := cxAskHost(t, c.mod)
			ctx := asUser(1)
			if c.stale {
				ctx = asStaleUser(1)
			}
			if err := once(r, ctx, c.window, c.prompt, c.choice); !errors.Is(err, c.want) {
				t.Fatalf("%v, want %v", err, c.want)
			}
			if n := len(raw.of(mirror.TypeAnswer)); n != 0 {
				t.Fatalf("the host was sent %d answers", n)
			}
		})
	}
}

// TestAHostHoldsAnApprovalOnlyForAMusterThatShowsIt: the welcome says so to a host that
// answers Codex, and to no other.
func TestAHostHoldsAnApprovalOnlyForAMusterThatShowsIt(t *testing.T) {
	for _, on := range []bool{true, false} {
		_, raw := cxAskHost(t, func(m *mirror.Msg) { m.CodexAnswer = on })
		if raw.welcome.Type != mirror.TypeWelcome || raw.welcome.CodexAsks != on {
			t.Fatalf("answers Codex %v: welcomed with %+v", on, raw.welcome)
		}
	}
}

// TestAnApprovalIsNeverOfferedWithoutItsWholeCommand: muster's own check of a form,
// whatever the host did.
func TestAnApprovalIsNeverOfferedWithoutItsWholeCommand(t *testing.T) {
	good := mirror.CodexApproval{Command: "ls", Dir: "/w"}
	allow := mirror.CodexApprovalForm(cxApproval, good)
	with := func(a *mirror.CodexApproval) mirror.OpenCodeForm {
		f := allow
		f.Approval = a
		return f
	}
	bad := func(mod func(a *mirror.CodexApproval)) mirror.OpenCodeForm {
		a := good
		mod(&a)
		return with(&a)
	}
	for name, c := range map[string]struct {
		f  mirror.OpenCodeForm
		ok bool
	}{
		"the whole command":               {allow, true},
		"rejected only, though blocked":   {mirror.CodexApprovalForm(cxApproval, mirror.CodexApproval{Command: strings.Repeat("a", 5000), Blocked: "long"}), true},
		"allowed, though blocked":         {bad(func(a *mirror.CodexApproval) { a.Blocked = "hidden" }), false},
		"allowed, and cut":                {bad(func(a *mirror.CodexApproval) { a.Command = strings.Repeat("a", 2001) }), false},
		"allowed, with something unseen":  {bad(func(a *mirror.CodexApproval) { a.Command = "ls\ufe0f" }), false},
		"allowed, with no command":        {bad(func(a *mirror.CodexApproval) { a.Command = " " }), false},
		"allowed, with no folder":         {bad(func(a *mirror.CodexApproval) { a.Dir = "" }), false},
		"allowed, its folder cut":         {bad(func(a *mirror.CodexApproval) { a.Dir = "/" + strings.Repeat("a", 300) }), false},
		"allowed, its folder changed":     {bad(func(a *mirror.CodexApproval) { a.Dir = "/a\u200b" }), false},
		"allowed, its reason cut":         {bad(func(a *mirror.CodexApproval) { a.Reason = strings.Repeat("a", 601) }), false},
		"an approval without its command": {with(nil), false},
		"a question with a command": {mirror.OpenCodeForm{PromptID: cxQuestion, Approval: &good,
			Questions: []mirror.OpenCodeQuestion{{Key: "q0", Question: "?", Custom: true}}}, false},
	} {
		if _, ok := mirror.NormalizeOpenCodeForm(c.f); ok != c.ok {
			t.Errorf("%s: %v, want %v", name, ok, c.ok)
		}
	}
}

// TestTheListOffersOnlyWhatItSaysWhole: the buttons ride beside a command only when its
// folder and its reason are there too, uncut, in plain characters. Else the list names
// the ask alone, and its card says the rest.
func TestTheListOffersOnlyWhatItSaysWhole(t *testing.T) {
	whole := mirror.Pending{Kind: "permission", Tool: "Command", Summary: "npm publish", Detail: "to release", PromptID: cxApproval, Choices: "once reject", Dir: "/srv/x", Escalated: true}
	for name, c := range map[string]struct {
		mod  func(p *mirror.Pending)
		want bool
	}{
		"all of it":                  {func(*mirror.Pending) {}, true},
		"no reason given":            {func(p *mirror.Pending) { p.Detail = "" }, true},
		"120 characters":             {func(p *mirror.Pending) { p.Summary = strings.Repeat("a", 120) }, true},
		"a command cut":              {func(p *mirror.Pending) { p.Summary = strings.Repeat("a", 121) }, false},
		"of two lines":               {func(p *mirror.Pending) { p.Summary = "a\nb" }, false},
		"a reason cut":               {func(p *mirror.Pending) { p.Detail = strings.Repeat("a", 121) }, false},
		"no folder":                  {func(p *mirror.Pending) { p.Dir = "" }, false},
		"a folder cut":               {func(p *mirror.Pending) { p.Dir = "/" + strings.Repeat("a", 60) }, false},
		"a letter that looks like a": {func(p *mirror.Pending) { p.Summary = "npm publish \u0430" }, false},
		"in the folder":              {func(p *mirror.Pending) { p.Dir = "/\u0430" }, false},
		"in the reason":              {func(p *mirror.Pending) { p.Detail = "\u0430" }, false},
	} {
		p := whole
		c.mod(&p)
		got := mirror.CleanPending(&p)
		if c.want && *got != p {
			t.Errorf("%s: %+v, want %+v", name, got, p)
		}
		if !c.want && (got.Choices != "" || got.Dir != "" || got.PromptID != cxApproval) {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

// TestAQuestionLeftByAFinishedTurnHoldsUpNoMessage: the window waits, and a message
// goes to it as to one idle since the turn ended; while the turn runs it does not.
func TestAQuestionLeftByAFinishedTurnHoldsUpNoMessage(t *testing.T) {
	for _, over := range []int64{0, 222} {
		r, raw := cxAskHost(t, func(m *mirror.Msg) {
			m.CodexSend, m.PanePaste, m.Windows[1].Pending.TurnOver = true, true, over
			m.Windows[1].TurnError = &mirror.TurnError{Kind: "usage_limit", At: 222, ResetsAt: 999}
		})
		ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
		defer cancel()
		st := r.svc.AgentState(ctx, "h", "work", "@2")
		if st.Status != "waiting" || st.Since != 112 || st.TurnOver != over || st.Observed.IsZero() {
			t.Fatalf("over %d: %+v", over, st)
		}
		// How the finished turn ended goes with it: the queue must not send into a limit.
		if (st.TurnError != nil) != (over > 0) || over > 0 && (st.TurnError.Kind != "usage_limit" || st.TurnError.ResetsAt != 999) {
			t.Fatalf("over %d: failed %+v", over, st.TurnError)
		}
		if over > 0 {
			answerPaste(t, raw, mirror.Msg{})
		}
		err := r.svc.PasteWindow(ctx, "h", "work", "@2", "hello", mirror.PasteClaude, mirror.ShownSession(cxThread))
		if over == 0 {
			var ni *mirror.GatedNotIdleError
			if !errors.As(err, &ni) || len(raw.of(mirror.TypePaste)) != 0 {
				t.Fatalf("while it runs: %v", err)
			}
			continue
		}
		if m := raw.of(mirror.TypePaste); err != nil || len(m) != 1 || m[0].Since != 222 {
			t.Fatalf("over: %v, sent %+v", err, m)
		}
	}
}

// TestACodexQuestionIsDismissedWithoutAFreshSignIn: nothing reaches Codex. An approval,
// and an ask the window does not wait on, are not.
func TestACodexQuestionIsDismissedWithoutAFreshSignIn(t *testing.T) {
	r, raw := cxAskHost(t, nil)
	ctx, cancel := context.WithTimeout(asStaleUser(1), 5*time.Second)
	defer cancel()
	for window, prompt := range map[string]string{"@1": cxApproval, "@2": "cxq_" + strings.Repeat("0c", 16)} {
		if err := r.svc.DismissCodexQuestion(ctx, "h", "work", window, prompt); !errors.Is(err, mirror.ErrOpenCodeAskGone) {
			t.Fatalf("%s: %v", window, err)
		}
	}
	go func() {
		eventually(t, "the dismissal", func() bool { return len(raw.of(mirror.TypeAnswer)) == 1 })
		raw.write(t, mirror.Msg{Type: mirror.TypeAnswered, ID: raw.of(mirror.TypeAnswer)[0].ID})
	}()
	if err := r.svc.DismissCodexQuestion(ctx, "h", "work", "@2", cxQuestion); err != nil {
		t.Fatal(err)
	}
	if m := raw.of(mirror.TypeAnswer); len(m) != 1 || !m[0].OpenCodeReply.Dismiss || m[0].OpenCodeReply.PromptID != cxQuestion || m[0].OpenCodeReply.Choice != "" || m[0].OpenCodeReply.Picks != nil {
		t.Fatalf("sent %+v", m)
	}
}

// TestTheNextAskOfAWaitingWindowIsNews: a second approval right after the first leaves
// the window waiting, and the status hook (the ask log's) still hears of it.
func TestTheNextAskOfAWaitingWindowIsNews(t *testing.T) {
	r, raw := cxAskHost(t, nil)
	heard := make(chan int64, 8)
	r.svc.Hub().SetStatusNotify(func(owner int64) { heard <- owner })
	ws := r.svc.Hosts(asUser(1))[0].Windows
	next := *ws[0].Pending
	next.PromptID = "cxa_" + strings.Repeat("0c", 16)
	ws[0].Pending = &next
	raw.write(t, mirror.Msg{Type: mirror.TypeSessions, Windows: ws, Sessions: []string{"work"}})
	select {
	case <-heard:
	case <-time.After(5 * time.Second):
		t.Fatal("nothing was heard of the second ask")
	}
}
