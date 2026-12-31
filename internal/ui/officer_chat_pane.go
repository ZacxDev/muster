package ui

import (
	"encoding/json"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S CHAT TAB IS THE AGENT CHAT, IN OFFICER MODE (operator ask: "the
// officer chat should use the same components as the rest of the agent chat").
//
// OfficerChatPane draws agentChatPane — the same #chat-log (the bubbles, the
// tool calls as chips and their "N tool calls" groups, the version a re-read
// sends back, the working row the server draws from its count of the chat's
// turns), the same "New messages" button and the same client (chatClientJS in
// officer mode: the follow, the tool groups, the conditional re-read) — with
// what is the OFFICER's in the agent's place:
//
//   - its composer (OfficerChatComposer: THE composer, its microphone,
//     paperclip, nonce and pending bubble), which posts to the officer's own
//     chat route, so its rules (who may chat, one turn at a time, the lane)
//     still apply — never the agent socket;
//   - its log's route and turn event (OfficerChatMode.LogSrc, EventID);
//   - its questions, in their own slot ABOVE the conversation and outside its
//     scroll (officerQuestionsSlot), re-read on their own route.
//
// What the agent page has and an officer's chat has not is left out: the
// session drawer and switcher, the presence pings, the chief's bar, the
// read mark, the "new chat" button.
//
// Replies arrive WHOLE, as an agent's do when a turn is not streamed to this
// page (operator decision: match agents now, live progress later): the log is
// re-read when the turn starts and ends (EventChatTurn).
//
// 🔴 THE TAB IS A FIXED-HEIGHT COLUMN, so #chat-log is the scroller (as on the
// agent page, whose body is h-dvh): the officer page scrolls the WINDOW, so
// the column is sized to the viewport under the page's header and tabs
// (officerChatFitScript), and again when the viewport changes (a phone's
// keyboard, a rotation).
// ---------------------------------------------------------------------------

// OfficerChatMode is what an officer's Chat tab gives the pane in place of an
// agent's (AgentDetailView.Officer).
type OfficerChatMode struct {
	// LogSrc is the chat log's own route (GET /officers/{id}/chat-log).
	LogSrc string
	// EventID is the id the chat's EventChatTurn carries.
	EventID string
	// Composer is the officer's composer (OfficerChatComposer), its Log the
	// pane's #chat-log.
	Composer ComposerView
	// QuestionsSrc is the questions slot's own route (GET
	// /officers/{id}/chat-questions); Questions its content as drawn now.
	QuestionsSrc string
	Questions    string
	// ReadPath is the chat's read mark (POST /officers/{id}/chat/read): the
	// pane's script posts it when the Chat tab is on screen, and takes the
	// tab's unread dot away (OfficerChatUnreadDot).
	ReadPath string
}

// OfficerChatEmptyAttr marks an officer's empty chat's line (chatLogInner),
// a child of #chat-log. 🔴 IT IS WHAT TOPS THE EMPTY CHAT: every chat log is
// bottom-aligned (input.css, "Chat logs are bottom-aligned"), which drew the
// line — and the starter prompts after it — at the foot of the fixed-height
// column, a tall blank gap under the questions. While the log holds it, the
// rule's spacer takes no room (input.css, "an officer's empty chat"), so the
// line sits right under the questions; the first message (the server's, or a
// pending bubble, which removes the line) brings the bottom-align back.
const OfficerChatEmptyAttr = "data-officer-chat-empty"

// OfficerChatUnreadAttr marks the Chat tab's unread dot.
const OfficerChatUnreadAttr = "data-officer-chat-unread"

// OfficerChatUnreadDot is the dot after the officer page's Chat tab label: a
// reply of the officer's the person has not seen (the chief chat switcher's
// unread dot, the same look). No bell entry and no push carry it.
func OfficerChatUnreadDot() g.Node {
	return Span(g.Attr(OfficerChatUnreadAttr, ""), g.Attr("role", "img"), g.Attr("aria-label", "New reply"),
		Class("ml-1.5 h-2 w-2 shrink-0 rounded-full bg-accent"))
}

// OfficerChatSectionID is the Chat tab's section (the officer page's
// #officer-chat: a send without script lands back on it).
const OfficerChatSectionID = "officer-chat"

// OfficerChatLogID is the officer chat's log: THE chat log's id, which the
// chat's document-wide hooks key on (chatClientJS's globals, the composer's
// pending bubbles: ComposerView.Log).
const OfficerChatLogID = "chat-log"

// OfficerQuestionsID is the questions slot above the conversation.
const OfficerQuestionsID = "officer-chat-questions"

// officerChatPaneClass is the Chat tab's column: a fixed height (refined by
// officerChatFitScript, which sets it to the viewport under the page's
// header), so #chat-log is the scroller.
const officerChatPaneClass = "flex h-[calc(100dvh-12rem)] min-h-[12rem] min-w-0 flex-col"

// officerQuestionsClass is the questions slot: never more than about 40% of
// the viewport, scrolling on its own, so the conversation and the composer
// stay on screen however many questions wait. 🔴 AND IT GIVES WAY FIRST
// (min-h-0, shrinking): with a phone's keyboard up the column is short, and a
// slot that kept its height pushed the composer below the screen (e2e
// officer-chat-ui, 390×520: the composer's foot at 583px). The conversation
// keeps its own floor (#chat-log's min-h) and the composer its height.
const officerQuestionsClass = "flex max-h-[40dvh] min-h-0 min-w-0 flex-col gap-2 overflow-auto empty:hidden"

// OfficerChatPane is an officer's Chat tab: the agent chat pane in officer
// mode (v.Officer set).
func OfficerChatPane(v AgentDetailView) g.Node {
	return Section(
		ID(OfficerChatSectionID),
		Class(officerChatPaneClass),
		g.Attr("data-officer-chat-pane", ""),
		H2(Class("sr-only"), g.Text("Chat with it")),
		// Before the pane, as the agent page has them: the long-reply clamp
		// watches the bubbles as they are parsed, and the time labels.
		bubbleClampScript(),
		chatTimeScript(),
		// Its ask cards, when the log is drawn from before one was answered.
		liveCatchUpScript(),
		agentChatPane(v),
		officerLogRedrawnScript(),
		officerChatFitScript(),
		officerChatReadScript(v),
	)
}

// officerChatReadScript marks the chat read while its tab is on screen: when
// the page opens on it, when the tab is chosen, and when a re-read of the log
// lands while it shows (a reply read as it arrives) — POSTing ReadPath, and
// taking the tab's dot away. Nothing is posted while the tab is hidden.
func officerChatReadScript(v AgentDetailView) g.Node {
	if v.Officer == nil || v.Officer.ReadPath == "" {
		return nil
	}
	q, _ := json.Marshal(OfficerChatSectionID)
	path, _ := json.Marshal(v.Officer.ReadPath)
	return Script(g.Raw(`
(function () {
` + pageLeaveJS + `
  var el = document.getElementById(` + string(q) + `);
  if (!el || el.__musterRead) return;
  el.__musterRead = true;
  // busy: a mark is on its way; again: another was asked meanwhile, and is
  // sent when it lands (never dropped: the log may have drawn a newer reply).
  var busy = false, again = false;
  // through: the newest STORED message drawn (data-msg-id) — the mark goes
  // up to it and no further, so a reply stored after it stays unread.
  function through() {
    var m = 0, bs = el.querySelectorAll('#` + OfficerChatLogID + ` [data-msg-id]');
    for (var i = 0; i < bs.length; i++) { var n = +bs[i].getAttribute('data-msg-id') || 0; if (n > m) m = n; }
    return m;
  }
  function read() {
    if (document.visibilityState !== 'visible' || !el.getClientRects().length) return;
    if (busy) { again = true; return; }
    var upTo = through();
    if (!upTo) return;
    var dots = document.querySelectorAll('[` + OfficerChatUnreadAttr + `]');
    busy = true;
    fetch(` + string(path) + `, { method: 'POST', credentials: 'same-origin',
      headers: { 'X-Requested-With': 'XMLHttpRequest', 'Content-Type': 'application/x-www-form-urlencoded' }, body: 'through=' + upTo })
      .then(function (r) { if (r.ok) dots.forEach(function (d) { d.remove(); }); })
      .catch(function () {})
      .then(function () { busy = false; if (again) { again = false; read(); } });
  }
  read();
  pageOn(document, 'click', function (e) { if (e.target && e.target.closest && e.target.closest('[role="tab"]')) setTimeout(read, 0); });
  pageOn(document, 'visibilitychange', read);
  var log = document.getElementById(` + "'" + OfficerChatLogID + "'" + `);
  if (log) pageOn(log, 'htmx:afterSwap', function (e) { if (e.target === log) read(); });
})();
`))
}

// officerPaneComposer is the pane's composer in officer mode: THE composer,
// drawing a Send at once in #chat-log.
func officerPaneComposer(v AgentDetailView) g.Node {
	if v.Officer == nil {
		return nil
	}
	c := v.Officer.Composer
	c.Log = OfficerChatLogID
	return Div(Class("flex-none"), g.Attr("data-officer-chat-composer", ""), OfficerChatComposer(c))
}

// officerChatLogTrigger is an officer chat's #chat-log hx-trigger: ONLY its
// own events — its chat's turn starting or ending (EventChatTurn carrying
// eventID: a "/" no agent name holds, so no agent's event matches it), its
// composer's own send (mv-sent: the server took it), and the event stream
// (re)connecting (a turn event missed meanwhile). 🔴 NOT THE AGENT LOG'S
// FLEET-WIDE ARMS (chat.reply, task:changed, agent.changed): each re-ran the
// officer log's whole render on every reply or task change anywhere in the
// person's fleet, for a log none of them can change.
func officerChatLogTrigger(eventID string) string {
	quoted, _ := json.Marshal(eventID)
	return `sse:chat.turn[JSON.parse(detail.data).id===` + string(quoted) + `] from:body, htmx:sseOpen from:body, mv-sent from:document`
}

// officerQuestionsShown is a trigger filter: the page shown and the tab not
// hidden.
const officerQuestionsShown = `document.visibilityState==='visible' && !this.closest('[hidden]')`

// OfficerQuestionsTrigger is the questions slot's hx-trigger: an ask raised or
// answered anywhere, the event stream (re)connecting, and — only while a row
// shows the officer still working after an answer (data-chat-working) —
// every few seconds. 🔴 NO POLLING WHILE NOTHING MOVES.
const OfficerQuestionsTrigger = `sse:` + askerAsksEvent + `[` + officerQuestionsShown + `] from:body delay:500ms, ` +
	`htmx:sseOpen from:body, ` +
	`every 3s [` + officerQuestionsShown + ` && !!this.querySelector('[data-chat-working]')]`

// officerQuestionsSlot is the officer's questions, above the conversation:
// its own element, re-read on its own route, so a re-read of the log never
// redraws a question being answered (and its text box keeps what was typed:
// hx-preserve on the box).
func officerQuestionsSlot(v AgentDetailView) g.Node {
	if v.Officer == nil {
		return nil
	}
	return Div(
		ID(OfficerQuestionsID),
		Class(officerQuestionsClass),
		g.Attr("data-officer-questions", ""),
		hx("hx-get", v.Officer.QuestionsSrc),
		hx("hx-trigger", OfficerQuestionsTrigger),
		// Its own target: nothing it inherits may swap elsewhere.
		hx("hx-target", "this"),
		hx("hx-swap", "innerHTML"),
		g.Raw(v.Officer.Questions),
	)
}

// officerLogRedrawnScript tells the composer the log was re-read whole
// (musterPendingSends.redrawn, composer_pending.go), in the swap's own task,
// so a pending bubble and the row that settles it are never on screen
// together. Bound once on #chat-log, the element htmx swaps the inside of.
func officerLogRedrawnScript() g.Node {
	q, _ := json.Marshal(OfficerChatLogID)
	return Script(g.Raw(`
(function () {
  var el = document.getElementById(` + string(q) + `);
  if (!el || el.__musterRedrawn) return;
  el.__musterRedrawn = true;
  el.addEventListener('htmx:afterSwap', function (e) {
    if (e.target === el && window.musterPendingSends) window.musterPendingSends.redrawn();
  });
})();
`))
}

// officerChatFitScript sizes the Chat tab's column to the viewport under the
// page's header and tabs: its height is what the (visual) viewport leaves
// below the column's top, less what the page draws under it (the padding of
// its containers, the switcher bar's room), never under the class's floor.
// Again on a resize (a phone's keyboard opening resizes the visual
// viewport) and when the tab is shown (a hidden column has no top to read).
// 🔴 ITS LISTENERS AND OBSERVER GO WHEN THE PAGE IS LEFT (pageLeaveJS: an
// in-place navigation, a history restore): window outlives the page, so
// every visit to an officer's chat would otherwise leave another set.
func officerChatFitScript() g.Node {
	q, _ := json.Marshal(OfficerChatSectionID)
	return Script(g.Raw(`
(function () {
` + pageLeaveJS + `
  var el = document.getElementById(` + string(q) + `);
  if (!el || el.__musterFit) return;
  el.__musterFit = true;
  // below: the room the page keeps under the column — each container's
  // bottom padding, border and margin, and what is drawn after it.
  function below() {
    var r = 0, n = el;
    while (n && n !== document.body && n !== document.documentElement) {
      var cs = getComputedStyle(n);
      r += parseFloat(cs.paddingBottom) + parseFloat(cs.borderBottomWidth) + parseFloat(cs.marginBottom);
      for (var s = n.nextElementSibling; s; s = s.nextElementSibling) {
        var ss = getComputedStyle(s);
        if (ss.position === 'fixed' || ss.position === 'absolute' || ss.display === 'none') continue;
        r += s.offsetHeight;
      }
      n = n.parentElement;
    }
    var bs = getComputedStyle(document.body);
    return r + parseFloat(bs.paddingBottom);
  }
  function fit() {
    if (!el.getClientRects().length) return; // its tab is hidden
    var vv = window.visualViewport;
    var vh = vv ? vv.height : window.innerHeight;
    var top = el.getBoundingClientRect().top + window.scrollY;
    var room = below();
    // At least the class's floor (12rem: the composer and a strip of the
    // conversation), and never more than the viewport: with a phone's
    // keyboard up the column fills what is left above it.
    var h = Math.floor(Math.min(vh - room, Math.max(vh - top - room, 192)));
    if (h > 0) el.style.height = h + 'px';
  }
  fit();
  pageOn(window, 'resize', fit);
  if (window.visualViewport) pageOn(window.visualViewport, 'resize', fit);
  pageOn(window, 'load', fit);
  // The tab shown (ui tabs.go): its panel stops being hidden.
  if (typeof ResizeObserver !== 'undefined') {
    var seen = false;
    var ro = new ResizeObserver(function () {
      var on = !!el.getClientRects().length;
      if (on && !seen) fit();
      seen = on;
    });
    ro.observe(el.parentElement || el);
    pageLeave(function () { ro.disconnect(); });
  }
})();
`))
}
