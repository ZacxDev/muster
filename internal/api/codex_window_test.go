package api

import (
	"io"
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestCodexIsNotSpokenOfAsClaudeCode: the card that ends a Codex session says
// its window is closed, never that /exit is typed into Claude Code (the
// control); and a Codex window is linked to its rendered view once its session
// is known, else to its terminal.
func TestCodexIsNotSpokenOfAsClaudeCode(t *testing.T) {
	const closed = "muster closes its window at once (codex is not asked to exit: muster types nothing into it)"
	if got := endSessionHow("codex"); got != closed {
		t.Errorf("ending a Codex session: %q, want %q", got, closed)
	}
	if got := endSessionHow("claude"); got == closed || got == "" {
		t.Errorf("control: ending a Claude Code session: %q", got)
	}
	ref := mirrorRef(mirror.SessionView{Host: "ws", Session: "work", Window: "@3"})
	for session, want := range map[string]string{codexThread: ref.ViewPath(), "": ref.TerminalPath()} {
		got := fleetSessionHref(fleetSubject{kind: "mirror", view: mirror.SessionView{Host: "ws", Session: "work", Window: "@3",
			Runtime: "codex", AgentSession: session}})
		if got != want {
			t.Errorf("session %q: linked to %q, want %q", session, got, want)
		}
	}
}

const codexThread = "01900000-0000-7000-8000-00000000000a"

// TestAWaitingCodexWindowIsAnAttentionItem: a Codex window waiting on an
// approval is one waiting session, under its own key, with the command and why
// on the page and the tool's name alone in the push; it offers no answer. One
// whose host says nothing of what it waits on, or cannot name its session, is
// still listed; a busy one is not.
func TestAWaitingCodexWindowIsAnAttentionItem(t *testing.T) {
	w := func(id, session, status string, p *mirror.Pending) mirror.Window {
		return mirror.Window{Session: "main", ID: id, Runtime: "codex", AgentSession: session, Status: status, StatusSince: 1792000002222, Pending: p}
	}
	ws := []mirror.Window{
		w("@1", codexThread, "waiting", &mirror.Pending{Summary: "Command: npm publish", Tool: "Command", Last: "It needs the network."}),
		w("@2", "", "waiting", nil),
		w("@3", codexThread, "busy", nil),
	}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Mirror: &fakeMirror{online: true, interactive: true, statusReport: true, windows: ws}})
	by := itemsByWindow(s.waitingSessions(attentionUser()))
	if len(by) != 2 {
		t.Fatalf("%d items, want the two waiting windows: %+v", len(by), by)
	}
	it := by["@1"]
	if it.Kind != "session" || it.Text != "Command: npm publish" || it.Detail != "It needs the network." || it.subject.Key != "codex:"+codexThread ||
		it.openCode != nil || len(it.Options) != 0 || it.Since.UnixMilli() != 1792000002222 {
		t.Fatalf("the item: %+v", it)
	}
	if n := attentionNotification(it, false); n.Body != "Waiting: Command · "+it.Source || strings.Contains(n.Title+n.Body, "publish") {
		t.Fatalf("its notification: %+v", n)
	}
	if it := by["@2"]; it.Text != "Waiting on you: a permission prompt or a question in the session." || it.subject.Key != "" {
		t.Fatalf("a window with no session: %+v", it)
	}
}

// TestACodexWindowIsJudgedLikeAnOpenCodeOne: its stop opens an episode under its
// own key and it is never nudged, only noticed; one that names no session is
// not judged.
func TestACodexWindowIsJudgedLikeAnOpenCodeOne(t *testing.T) {
	key, runtime := stateWindowKey(mirror.Window{Session: "s", ID: "@1", Runtime: "codex", AgentSession: codexThread})
	if key != "codex:"+codexThread || runtime != "codex" {
		t.Errorf("judged as %q %q", key, runtime)
	}
	if key, _ := stateWindowKey(mirror.Window{Session: "s", ID: "@1", Runtime: "codex"}); key != "" {
		t.Errorf("a window with no session is judged as %q", key)
	}
	c := nudgeCandidate{}
	c.Kind, c.Runtime = "mirror", runtime
	if !viewOnly(c) {
		t.Error("a Codex window could be nudged: muster cannot type into it")
	}
}
