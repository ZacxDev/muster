package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestAReplyBoxNamesTheConversationItIsWrittenFor: a gated send goes only to a named one,
// so an opencode or Codex window's box names what the window shows, and a window muster
// does not send to has no box. A waiting one's reply is queued, whatever runs in it.
func TestAReplyBoxNamesTheConversationItIsWrittenFor(t *testing.T) {
	h := mirror.HostView{Host: "ws", Online: true, Interactive: true, OpenCodeSend: true, CodexSend: true,
		Windows: append(codexSendWindows(), mirror.Window{Session: "oc", ID: "@3", Runtime: "opencode", AgentSession: "ses_0fixture1a2b", AgentSend: true, Status: mirror.StatusWaiting},
			mirror.Window{Session: "cc", ID: "@4", Claude: true, ClaudeSession: "c1", Status: mirror.StatusIdle}, mirror.Window{Session: "sh", ID: "@5", Command: "zsh"})}
	box := func(h mirror.HostView, session, window string) string {
		return sessionReplyFormHTML("k", sessionReplyTo([]mirror.HostView{h}, "ws", session, window))
	}
	field := func(v string) string { return `<input type="hidden" name="agent_session" value="` + v + `">` }
	if got := box(h, "main", "@1"); !strings.Contains(got, field(codexThread)) || strings.Contains(got, "data-asks-reply-queue") {
		t.Errorf("Codex's box: %s", got)
	}
	if got := box(h, "main", "@2"); got != "" {
		t.Errorf("a Codex window showing a newer conversation has a box: %s", got)
	}
	if got := box(h, "oc", "@3"); !strings.Contains(got, field("ses_0fixture1a2b")) || !strings.Contains(got, "data-asks-reply-queue") {
		t.Errorf("a waiting opencode's box: %s", got)
	}
	for _, w := range [][2]string{{"cc", "@4"}, {"sh", "@5"}} {
		if got := box(h, w[0], w[1]); got == "" || strings.Contains(got, "agent_session") {
			t.Errorf("%s: %s", w[0], got)
		}
	}
	h.CodexSend = false
	if got := box(h, "main", "@1"); got != "" {
		t.Errorf("a box on a host that does not send to Codex: %s", got)
	}
}
