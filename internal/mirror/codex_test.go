package mirror_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

const cxThread = "01900000-0000-7000-8000-00000000000a"

// TestCodexsRuntimeEntry pins what muster says of Codex today: named, keyed and
// on the wire, with NO capability. The wiring that adds one changes this with
// it.
func TestCodexsRuntimeEntry(t *testing.T) {
	r, ok := mirror.LookupRuntime("codex")
	if !ok || r.Name != "codex" || r.Kind != "Codex" || !r.OnWire || r.KeyPrefix != "codex:" || !r.ViewNeedsSession {
		t.Fatalf("Codex's entry: %+v", r)
	}
	if r.Caps != (mirror.Capabilities{}) || r.TurnErrors || r.GatedSend || r.PendingNamesAsk || r.Answers != nil || r.Sends != nil || r.ShownRefusal != nil {
		t.Fatalf("Codex claims something muster cannot do yet: %+v", r)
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

// TestACodexWindowIsNamedAndOpensInTheTerminal: a Codex window keeps its
// runtime, session and note on the wire, drops what Codex does not report yet
// (a status, a pending ask, a send), names no MCP caller, is listed as "Codex",
// and has no rendered view — its terminal says why.
func TestACodexWindowIsNamedAndOpensInTheTerminal(t *testing.T) {
	ws := mirror.NormalizeWindows([]mirror.Window{
		{Session: "s", ID: "@1", Command: "codex", Runtime: "codex", AgentSession: cxThread, AgentSend: true, AgentBind: mirror.AgentBindVerified,
			Claude: true, ClaudeSession: "abc", Pending: &mirror.Pending{Summary: "x"}},
		{Session: "s", ID: "@2", Index: 1, Command: "codex", Runtime: "codex", AgentNote: "why not"},
		{Session: "s", ID: "@3", Index: 2, Command: "codex"}, // an older host: a command, no runtime
	}, 0)
	if len(ws) != 3 {
		t.Fatalf("%+v", ws)
	}
	if w := ws[0]; w.Claude || w.ClaudeSession != "" || w.AgentRuntime() != "codex" || w.SessionKey() != "codex:"+cxThread || w.AgentSend || w.AgentBind != "" || w.Pending != nil {
		t.Errorf("bound: %+v", w)
	}
	if keys := ws[0].MCPCallerKeys(); len(keys) != 0 {
		t.Errorf("a Codex window runs the MCP callers %q; its calls are not bound yet", keys)
	}
	if w := ws[2]; w.AgentRuntime() != "" {
		t.Errorf("a window whose command is codex is a runtime by its command alone: %+v", w)
	}
	h := mirror.HostView{Host: "h", Online: true, Rendered: true, Windows: ws}
	es := h.Entries()
	for i, want := range []struct{ kind, why string }{
		{"Codex", "This Codex window has no conversation muster can show yet."},
		{"Codex", "why not"},
		{"codex", "muster found no Claude Code conversation in this window."},
	} {
		if e := es[i]; e.Kind() != want.kind || e.HasRenderedView() || e.AgentView() || e.TerminalOnlyReason() != want.why {
			t.Errorf("entry %d: kind %q, view %v, %q; want %q, none, %q", i, e.Kind(), e.HasRenderedView(), e.TerminalOnlyReason(), want.kind, want.why)
		}
	}
}

// TestARenderedSendToCodexIsRefusedBeforeTheHost: the hub refuses a
// rendered-view send to a Codex window in the Codex words, asking the host
// nothing, while the Terminal view's paste reaches it. Its agent state is that
// of a window with no Claude Code, so nothing queued waits for it.
func TestARenderedSendToCodexIsRefusedBeforeTheHost(t *testing.T) {
	r := newRig(t)
	ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
	defer cancel()
	tok, _ := r.store.mint(t, 1, "ws")
	h := connectScripted(t, r, tok, `{"type":"hello","version":2,"host":"ws","interactive":true,"panePaste":true,"statusReport":true,"windows":[`+
		`{"session":"work","id":"@1","index":0,"active":true,"command":"codex","runtime":"codex","agentSession":"`+cxThread+`"}]}`,
		func(mirror.Msg) mirror.Msg { return mirror.Msg{} })
	r.online(t, 1, "ws", "work")
	err := r.svc.PasteWindow(ctx, "ws", "work", "@1", "no", mirror.PasteClaude)
	var pr *mirror.PasteRefusedError
	if !errors.As(err, &pr) || !errors.Is(err, mirror.ErrCodexNoSend) || mirror.PasteGuardRefusal(err) != "codex" || pr.Why != mirror.PasteRefusedCodexText {
		t.Fatalf("a rendered send = %v; want the Codex refusal", err)
	}
	if n := len(h.got()); n != 0 {
		t.Fatalf("the refused send reached the host (%d pastes)", n)
	}
	if err := r.svc.PasteWindow(ctx, "ws", "work", "@1", "yes", mirror.PasteActivePane); err != nil {
		t.Fatalf("the Terminal view's paste: %v", err)
	}
	if ms := h.got(); len(ms) != 1 || !ms[0].AnyPane || ms[0].Text != "yes" || ms[0].Window != "@1" {
		t.Fatalf("the host was sent %+v", ms)
	}
	if st := r.svc.AgentState(ctx, "ws", "work", "@1"); st.Runtime != "codex" || !errors.Is(st.Unknown, mirror.ErrNotClaude) {
		t.Fatalf("agent state %+v; want codex, ErrNotClaude", st)
	}
}
