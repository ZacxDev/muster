package ui

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	g "maragu.dev/gomponents"
)

// TestTheAgentChatClientIsUnchangedByTheOtherModes: the agent page's chat
// client, a preview frame's and the agent pane are the same bytes they were
// before officer mode existed (their SHA-256s, pinned from origin/main
// 2f1346c58 before the change; re-pinned when a muster tool's label was
// added to the table the clients carry, ui/tool_labels.go, when the chief
// chats' pinned asks left the script, and when a streamed agent card began to
// catch up on events it missed, ui/live_catch_up.go): officer mode
// only adds code paths, and the
// agent's script, which every agent page and the chief panel run, cannot
// drift by accident. An INVARIANT GUARD (green at the base by construction).
func TestTheAgentChatClientIsUnchangedByTheOtherModes(t *testing.T) {
	sum := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	for _, c := range []struct{ what, got, want string }{
		{"the agent client for agent a", chatClientJS("a", chatModeAgent), "dba6b34c181a3e37edb5005d3d3c48d76bb749d640823d279f693a5336690064"},
		{"the agent client for agent op-agent", chatClientJS("op-agent", chatModeAgent), "ec62194a59c7acf64fc1d7dfa8b984b66e3e021cb0fb3059b00edd116f9fa3fa"},
		{"the preview frame's client", chatClientJS("", chatModePreview), "0560964fe5b07af553e83e63b0b777ac7154920c743b4f079c831791e22d9de0"},
		{"an agent's pane", nodeString(agentChatPane(goldenAgentPane())), "fa31b4002fc16dbf29d6be2174d769b6085f7b402272fc7b7bf949e61c7bbfb2"},
	} {
		if got := sum(c.got); got != c.want {
			t.Errorf("%s changed: sha256 %s, want %s", c.what, got, c.want)
		}
	}
	// CONTROL: the officer's client is a different script (the pins above
	// are not of a string every mode shares).
	if sum(chatClientJS("a", chatModeOfficer)) == sum(chatClientJS("a", chatModeAgent)) {
		t.Fatal("CONTROL: officer mode draws the agent's script")
	}
}

// goldenAgentPane is the agent pane the golden hash is of: a page-surface
// chat with a turn in flight, a message, a tool call and its result, and a
// reply, on a fixed clock.
func goldenAgentPane() AgentDetailView {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	return AgentDetailView{Name: "op-agent", ActiveSessionID: 7, Status: "running", Surface: ChatSurfacePage, Now: now, TurnInFlight: true,
		Messages: []ChatLine{
			{ID: 1, Role: "user", Kind: "text", Content: "hello there", At: now.Add(-time.Hour)},
			{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "t1", ToolName: "Read", Content: `{"file":"x"}`, At: now.Add(-time.Hour)},
			{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "t1", ToolName: "Read", ToolOK: true, Content: "ok", At: now.Add(-time.Hour)},
			{ID: 4, Role: "assistant", Kind: "text", Content: "**done**", At: now.Add(-time.Hour)},
		}}
}

// TestTheOfficerChatClientSendsNothing is officer mode's half of "a message
// to an officer goes through the officer's chat route". The client on its tab
// holds NO network sink at all (the scan TestThePreviewChatFrameReachesOnlyItsDoor
// uses): no socket, no form post, no read mark, no presence ping, no card
// fetch — the composer's own script sends. And it is the agent chat's client:
// the follow and "New messages", the conditional re-read's version, the
// local-node rule, and the working row shown on the composer's send.
// CONTROL: the same scan of the agent mode finds its socket and posts.
func TestTheOfficerChatClientSendsNothing(t *testing.T) {
	src := documentSource(t, officerChatScript())
	if got := sinksOf(src); len(got) != 0 {
		t.Errorf("officer mode's client has network sinks (want none):\n  %s", strings.Join(got, "\n  "))
	}
	for _, gone := range []string{"WebSocket", "/read'", "__cgChatPresence", "getElementById('chat-input')", "ws.send", "nativeSend", "sendText", "ownerAsk", "/ws'"} {
		if strings.Contains(src, gone) {
			t.Errorf("officer mode's client carries %q", gone)
		}
	}
	for _, kept := range []string{
		"getElementById('mv-form')", "getElementById('mv-input')",
		"#" + ChatNewMessagesID, "session.toEnd", "new MutationObserver",
		"'" + ChatLogVersionHeader + "'", "querySelector('[data-chat-local]')",
		"document.addEventListener('mv-sent'", "c.showWorking()",
		"window.__cgLayoutLog = function", "htmx:beforeRequest",
	} {
		if !strings.Contains(src, kept) {
			t.Errorf("officer mode's client lacks %q", kept)
		}
	}
	agent := sinksOf(documentSource(t, agentChatScript("a")))
	if j := strings.Join(agent, "\n"); !strings.Contains(j, "new WebSocket") || !strings.Contains(j, "fetch('/agents/sessions/'") {
		t.Fatalf("CONTROL: the scan does not see the agent mode's socket and read mark:\n  %s", strings.Join(agent, "\n  "))
	}
}

// officerPaneView is an officer's Chat tab, as internal/api draws it: two
// tool calls in a row and a reply, a confirm card and a failure at its end.
func officerPaneView() AgentDetailView {
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	at := now.Add(-time.Minute)
	return AgentDetailView{Name: "officer-pod-1", ActiveSessionID: 9, Status: "running", Surface: ChatSurfaceOfficer, Now: now,
		Messages: []ChatLine{
			{ID: 11, Role: "user", Kind: "text", Content: "What waits on me?", At: at},
			{ID: 12, Role: "assistant", Kind: "tool_call", ToolID: "a1", ToolName: "Bash", Content: `{"command":"ls"}`, At: at},
			{ID: 13, Role: "assistant", Kind: "tool_result", ToolID: "a1", ToolName: "Bash", ToolOK: true, Content: "x", At: at},
			{ID: 14, Role: "assistant", Kind: "tool_call", ToolID: "a2", ToolName: "Read", Content: `{"file":"y"}`, At: at},
			{ID: 15, Role: "assistant", Kind: "tool_result", ToolID: "a2", ToolName: "Read", ToolOK: true, Content: "y", At: at},
			{ID: 16, Role: "assistant", Kind: "text", Content: "Two drafts wait on you.", At: at},
		},
		Tail: g.Raw(`<p data-chat-failed>It did not answer just now.</p>`),
		Officer: &OfficerChatMode{
			LogSrc: "/officers/plan%3Amain/chat-log", EventID: "officer-chat/1/plan:main",
			QuestionsSrc: "/officers/plan%3Amain/chat-questions", Questions: `<section data-chat-questions>Q</section>`,
			Composer: ComposerView{SendPath: "/officers/plan%3Amain/chat", Placeholder: "Message Plan", Aria: "Message to Plan", Nonce: "0123456789abcdef0123456789abcdef"},
		},
	}
}

// TestTheOfficerChatPaneIsTheAgentChatInOfficerMode: an officer's Chat tab is
// THE agent chat pane: #chat-log re-reading the officer's own route on its
// chat's turn event and the composer's send, carrying its version; the "New
// messages" button; the tool rows grouped as the agent page groups them, and
// the script that groups the live ones; the end of the conversation (the
// confirm cards, a failure) inside the log, before the working row; the
// questions in their own slot ABOVE the log; and the officer's composer, which
// draws its Send in #chat-log — with none of the agent page's own parts (its
// socket's form, the session drawer, the presence, a second event stream).
func TestTheOfficerChatPaneIsTheAgentChatInOfficerMode(t *testing.T) {
	page := renderString(t, OfficerChatPane(officerPaneView()))
	log := openTagOf(page, "chat-log")
	for _, want := range []string{
		`hx-get="/officers/plan%3Amain/chat-log"`,
		`hx-trigger="sse:chat.turn[JSON.parse(detail.data).id===&#34;officer-chat/1/plan:main&#34;] from:body, htmx:sseOpen from:body, mv-sent from:document"`,
		`hx-swap="innerHTML settle:0ms"`, `data-chat-version="`,
	} {
		if !strings.Contains(log, want) {
			t.Errorf("#chat-log lacks %s:\n%s", want, log)
		}
	}
	for _, want := range []string{
		`id="chat-new-messages"`, `window.musterToolGroups = {`, `data-tool-group-count="2"`,
		`<form id="mv-form"`, `action="/officers/plan%3Amain/chat"`, `data-compose-log="chat-log"`,
		`id="officer-chat-questions"`, `hx-get="/officers/plan%3Amain/chat-questions"`,
		`<section data-chat-questions>Q</section>`,
		"document.addEventListener('mv-sent'",
		// An ask card in a log drawn from before its answer is read again.
		"window.musterLiveCatchUp = {", "muster:ask-cards-catch-up",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("the Chat tab lacks %s", want)
		}
	}
	for _, gone := range []string{`id="chat-form"`, `id="chat-input"`, `id="session-drawer"`, `sse-connect=`, `data-cg-unlaid=""`, ChatPresenceAttr, "new WebSocket"} {
		if strings.Contains(page, gone) {
			t.Errorf("the Chat tab carries the agent page's %s", gone)
		}
	}
	// In order: the questions above the log, the log's last message, the
	// end of the conversation, the working row, then the composer.
	order := []string{`id="officer-chat-questions"`, `id="chat-log"`, "Two drafts wait on you.", `data-chat-failed`, `id="chat-working"`, `id="chat-new-messages"`, `<form id="mv-form"`}
	last := -1
	for _, s := range order {
		i := strings.Index(page, s)
		if i <= last {
			t.Fatalf("the Chat tab is not in order at %q (%d after %d)", s, i, last)
		}
		last = i
	}
	// The end of the conversation is part of the log's version: a failure
	// that appears changes it (a re-read is answered in full).
	v := officerPaneView()
	_, with, _ := ChatLogBody(v)
	v.Tail = nil
	_, without, _ := ChatLogBody(v)
	if with == without {
		t.Error("the log's version does not change with its end (the cards, a failure)")
	}
}

// TestTheChatTabsFitLeavesWithThePage: the column's fit binds its window
// listeners and observer through the page-leave helpers (pageLeaveJS), so an
// in-place navigation away removes them; none is bound to window directly.
// RED at b0cda763d: window.addEventListener('resize', fit), never removed.
func TestTheChatTabsFitLeavesWithThePage(t *testing.T) {
	src := documentSource(t, officerChatFitScript())
	for _, want := range []string{"pageOn(window, 'resize', fit)", "pageOn(window.visualViewport, 'resize', fit)", "pageOn(window, 'load', fit)", "pageLeave(function () { ro.disconnect(); })", "'" + PageLeaveEvent + "'"} {
		if !strings.Contains(src, want) {
			t.Errorf("the fit script lacks %q", want)
		}
	}
	if strings.Contains(src, "window.addEventListener('resize'") || strings.Contains(src, ".addEventListener('load'") {
		t.Error("the fit script binds a window listener that outlives the page")
	}
}

// openTagOf is the opening tag of the element with id in page ("" if none).
func openTagOf(page, id string) string {
	i := strings.Index(page, `id="`+id+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(page[:i], "<")
	end := strings.Index(page[i:], ">")
	return page[start : i+end+1]
}

// TestAnOfficersEmptyChatSitsUnderItsQuestions: an officer's chat with no
// message draws its line and starter prompts at the TOP of #chat-log, right
// under the questions slot — not at the foot of the fixed-height column under
// a tall blank gap (every chat log is bottom-aligned by input.css's spacer).
// Pinned on the structure the CSS keys on: the log's first element is the
// line, marked data-officer-chat-empty (and still data-chat-empty, which the
// composer's pending bubble takes out), the starters straight after it; and
// input.css's rule that lets the spacer take no room while the log holds that
// mark. The pane keeps its order — questions, then #chat-log (still the flex-1
// scroller), then the composer — and a chat with messages carries no mark, so
// it stays bottom-aligned. (The browser half: e2e officer-starter-tap.)
//
// RED at origin/main 0283b9e83: the line carried no mark and input.css had no
// such rule, so the spacer took the log's free space above it.
func TestAnOfficersEmptyChatSitsUnderItsQuestions(t *testing.T) {
	v := officerPaneView()
	v.Messages, v.Tail = nil, nil
	v.Starters, v.StarterTarget = []string{"What waits on me?"}, "mv-input"
	body, _, err := ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	log := strings.TrimSpace(string(body))
	const line = `<p data-chat-empty="" data-officer-chat-empty="" class="text-sm text-fg2">`
	if !strings.HasPrefix(log, line) {
		t.Errorf("the empty chat's log does not open on its marked line:\n%.600s", log)
	}
	if i, j := strings.Index(log, "</p>"), strings.Index(log, `<div data-officer-starters="">`); i < 0 || j != i+len("</p>") {
		t.Errorf("the starters do not follow the line at once (line ends %d, starters at %d):\n%.900s", i, j, log)
	}
	css, err := os.ReadFile("../../web/css/input.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^#chat-log:has\(> \[data-officer-chat-empty\]\)::before \{\s*margin-bottom: 0;\s*\}`).Match(css) {
		t.Error("input.css has no rule letting #chat-log's spacer take no room in an officer's empty chat")
	}
	page := renderString(t, OfficerChatPane(v))
	order := []string{`id="officer-chat-questions"`, `id="chat-log"`, `data-officer-chat-empty=""`, `data-officer-starters=""`, `<form id="mv-form"`}
	last := -1
	for _, s := range order {
		i := strings.Index(page, s)
		if i <= last {
			t.Fatalf("the empty Chat tab is not in order at %q (%d after %d)", s, i, last)
		}
		last = i
	}
	if tag := openTagOf(page, "chat-log"); !strings.Contains(tag, " flex-1 ") || !strings.Contains(tag, " overflow-auto ") {
		t.Errorf("#chat-log is no longer the column's flex-1 scroller: %s", tag)
	}
	full, _, err := ChatLogBody(officerPaneView())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(full), "data-officer-chat-empty") || strings.Contains(string(full), "data-chat-empty") {
		t.Error("a chat with messages carries the empty chat's mark")
	}
}
