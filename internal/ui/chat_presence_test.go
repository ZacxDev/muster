package ui

import (
	"regexp"
	"strings"
	"testing"
)

// TestOnlyAChiefsChatReportsItsPresence: a chief's #chat-form carries its
// presence POST (its own session's), on the page and in the panel; a worker's
// carries none, so its script reports nothing.
func TestOnlyAChiefsChatReportsItsPresence(t *testing.T) {
	formTag := regexp.MustCompile(`<form id="chat-form"[^>]*>`)
	for _, surface := range []ChatSurface{ChatSurfacePage, ChatSurfaceChiefPanel} {
		tag := formTag.FindString(renderPane(t, chiefChatView(surface, ChiefChatBar{SessionID: 5, Primary: true}, chiefSheetSessions(5))))
		if want := ChatPresenceAttr + `="/ui/agents/chiefy/chat-presence?session=5"`; !strings.Contains(tag, want) {
			t.Errorf("%s: a chief's chat form lacks %s: %s", surface, want, tag)
		}
	}
	if tag := formTag.FindString(renderPane(t, AgentDetailView{ID: 1, Name: "w", ActiveSessionID: 3})); tag == "" || strings.Contains(tag, ChatPresenceAttr) {
		t.Errorf("a worker's chat form reports presence (or has no form): %s", tag)
	}
}

// TestTheChatScriptReportsVisibilityOnly: the chat script defines the
// reporter and starts it from start() and stops it from disposeChat(); the
// reporter reads document.visibilityState === 'visible' and the panel's open
// mark, pings at ChatPresencePingEvery, says hidden on visibilitychange,
// pagehide and stop, and says it again on visibilitychange and pageshow.
func TestTheChatScriptReportsVisibilityOnly(t *testing.T) {
	js := renderString(t, agentChatScript("a"))
	for _, want := range []string{
		"window.__cgChatPresence = function (form, log)",
		"session.presence = window.__cgChatPresence(form, logEl);",
		"if (c.presence) { c.presence.stop(); }",
		"document.visibilityState !== 'visible'",
		"getAttribute('" + chiefPanelOpenAttr + "') !== '1'",
		"setInterval(report, 20000)",
		"document.addEventListener('visibilitychange', onVis);",
		"window.addEventListener('pagehide', onHide);",
		"window.addEventListener('pageshow', onVis);",
		"if (last) post(false);",
		"body.set('seq', String(++seq));",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the chat script lacks %q", want)
		}
	}
}
