package mirror_test

import (
	"context"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

const cxThread = "01900000-0000-7000-8000-00000000000a"

// TestCodexsRuntimeEntry pins what muster says of Codex today: viewed, sent to
// through its host's gated send alone, and what it waits on read, but no ask of
// it answered. The wiring that adds one changes this with it.
func TestCodexsRuntimeEntry(t *testing.T) {
	r, ok := mirror.LookupRuntime("codex")
	if !ok || r.Name != "codex" || r.Kind != "Codex" || !r.OnWire || r.KeyPrefix != "codex:" || !r.ViewNeedsSession {
		t.Fatalf("Codex's entry: %+v", r)
	}
	if r.Caps != (mirror.Capabilities{View: true, Send: true, Prompts: true}) || !r.TurnErrors || !r.LastMessage {
		t.Fatalf("Codex's capabilities: %+v", r)
	}
	if !r.GatedSend || r.PasteTimeout <= 0 || !r.Sends(mirror.Msg{CodexSend: true}) || r.Sends(mirror.Msg{OpenCodeSend: true, Interactive: true, PanePaste: true}) {
		t.Fatalf("Codex's send is not its host's own, read from CodexSend alone: %+v", r)
	}
	if !r.PendingNamesAsk || !r.AsksAsForms || !r.WaitsUnnamed || !r.Answers(mirror.Msg{CodexAnswer: true}) ||
		r.Answers(mirror.Msg{OpenCodeAnswer: true, CodexSend: true, AskAnswer: true, Interactive: true}) {
		t.Fatalf("Codex's asks are not answered as forms, on CodexAnswer alone: %+v", r)
	}
	for key, want := range map[string]bool{"codex:" + cxThread: true, "codex:": false, "codex:a b": false, "Codex:" + cxThread: false} {
		if got := mirror.ValidSessionKey(key); got != want {
			t.Errorf("ValidSessionKey(%q) = %v, want %v", key, got, want)
		}
	}
	if got := mirror.SessionIDOf("codex:" + cxThread); got != cxThread {
		t.Errorf("SessionIDOf = %q", got)
	}
}

// TestACodexWindowOnTheList: a Codex window keeps its runtime, session, status,
// turn error, last message and what it waits on, in words, and how it is
// bound. It is its session's MCP caller, is listed as "Codex", and opens in its rendered view once its session
// is known, else in the terminal, which says why.
func TestACodexWindowOnTheList(t *testing.T) {
	ws := mirror.NormalizeWindows([]mirror.Window{
		{Session: "s", ID: "@1", Command: "codex", Runtime: "codex", AgentSession: cxThread, AgentBind: mirror.AgentBindVerified,
			Claude: true, ClaudeSession: "abc", Status: "waiting", StatusSince: 5, LastMessage: 1767225661, AgentNote: "beside its view",
			Pending: &mirror.Pending{Summary: "Command: ls", Tool: "Command", Last: "Why."}},
		{Session: "s", ID: "@2", Index: 1, Command: "codex", Runtime: "codex", AgentNote: "why not"},
		{Session: "s", ID: "@3", Index: 2, Command: "codex", LastMessage: 1767225661, Activity: 60}, // an older host: a command, no runtime
		{Session: "s", ID: "@4", Index: 3, Runtime: "codex", AgentSession: cxThread, Status: "idle", TurnError: &mirror.TurnError{Kind: "usage_limit", At: 9, ResetsAt: 10}},
		{Session: "s", ID: "@5", Index: 4, Runtime: "opencode", AgentSession: "ses_1", LastMessage: 1767225661, Activity: 60},
	}, 0)
	if len(ws) != 5 {
		t.Fatalf("%+v", ws)
	}
	w := ws[0]
	if w.Claude || w.ClaudeSession != "" || w.AgentRuntime() != "codex" || w.SessionKey() != "codex:"+cxThread || w.AgentSend || w.AgentBind != "verified" ||
		w.Status != "waiting" || w.StatusSince != 5 || w.CardActivity() != 1767225660 {
		t.Errorf("bound: %+v", w)
	}
	if w.Pending == nil || *w.Pending != (mirror.Pending{Summary: "Command: ls", Tool: "Command", Last: "Why."}) {
		t.Errorf("what it waits on: %+v", w.Pending)
	}
	if keys := w.MCPCallerKeys(); len(keys) != 1 || keys[0] != "codex:"+cxThread {
		t.Errorf("a Codex window runs the MCP callers %q", keys)
	}
	if ws[2].AgentRuntime() != "" {
		t.Errorf("a window whose command is codex is a runtime by its command alone: %+v", ws[2])
	}
	if e := ws[3].TurnError; e == nil || e.Kind != "usage_limit" || e.ResetsAt != 10 {
		t.Errorf("a turn error: %+v", e)
	}
	if ws[2].LastMessage != 0 || ws[2].CardActivity() != 60 {
		t.Errorf("a window of no runtime keeps a last message: %+v", ws[2])
	}
	if ws[4].CardActivity() != 1767225660 {
		t.Errorf("an opencode window's activity is not its last message: %+v", ws[4])
	}
	es := mirror.HostView{Host: "h", Online: true, Rendered: true, Windows: ws}.Entries()
	for i, want := range []struct {
		kind, key string
		view      bool
		why       string
	}{
		{"Codex", "codex:" + cxThread, true, ""},
		{"Codex", "", false, "why not"},
		{"codex", "", false, "muster found no Claude Code conversation in this window."},
	} {
		if e := es[i]; e.Kind() != want.kind || e.SessionKey() != want.key || e.HasRenderedView() != want.view || e.TerminalOnlyReason() != want.why {
			t.Errorf("entry %d: kind %q, key %q, view %v, %q; want %+v", i, e.Kind(), e.SessionKey(), e.HasRenderedView(), e.TerminalOnlyReason(), want)
		}
	}
}

// TestATerminalPasteReachesACodexWindow: the Terminal view's box is no gated
// send: it goes to any host that takes one, whatever runs in the window.
func TestATerminalPasteReachesACodexWindow(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
	defer cancel()
	tok, _ := r.store.mint(t, 1, "ws")
	h := connectScripted(t, r, tok, `{"type":"hello","version":2,"host":"ws","interactive":true,"panePaste":true,"statusReport":true,"windows":[`+
		`{"session":"work","id":"@1","index":0,"active":true,"command":"codex","runtime":"codex","agentSession":"`+cxThread+`"}]}`,
		func(mirror.Msg) mirror.Msg { return mirror.Msg{} })
	r.online(t, 1, "ws", "work")
	if err := r.svc.PasteWindow(ctx, "ws", "work", "@1", "yes", mirror.PasteActivePane); err != nil {
		t.Fatalf("the Terminal view's paste: %v", err)
	}
	if ms := h.got(); len(ms) != 1 || !ms[0].AnyPane || ms[0].Runtime != "" || ms[0].Text != "yes" || ms[0].Window != "@1" {
		t.Fatalf("the host was sent %+v", ms)
	}
}
