package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// LiveCatchUpEvent is dispatched on one live element of the chat (a dispatched
// agent's card, liveCard; the running turn's asks, TurnAsksSlot) to have it
// read itself again (liveCatchUpJS). One of its hx-trigger's events.
const LiveCatchUpEvent = "muster:live-catch-up"

// AskCardsCatchUpEvent is LiveCatchUpEvent for the open inline ask cards,
// which one script re-reads together (askCardJS): dispatched on document.
const AskCardsCatchUpEvent = "muster:ask-cards-catch-up"

// liveCatchUpJS re-reads a live card that was DRAWN FROM BEFORE an event the
// page has already heard.
//
// 🔴 AN EVENT IS SENT ONCE, TO WHAT IS ON THE PAGE THEN. #chat-log's refetch is
// rendered by the server at one moment and swapped in at a later one. An agent
// that moves in between tells the page while the OLD card is there, or none
// yet, and the card that is then swapped in shows the state from before, with
// nothing left to tell it. Seen on CI: the agent's first turn began while the
// log that first drew its card was on its way, and the card said "Starting"
// for as long as the agent worked. The version guard (dispatchCardGuardJS)
// cannot help: it orders a card's own refreshes, not the log's.
//
// So the page counts the events it hears (now), whichever element they were
// for. Whoever asks the server for something with live cards in it keeps the
// count from before the request, and once the answer is on the page the cards
// with an event of theirs since then are read again. Only those: a log is
// redrawn often and may hold many cards. Two callers: #chat-log's refetch, here,
// and a card a streamed agent_dispatch draws (agentChatScript's dispatchCard).
//
// chat.reply counts for a card as agent.changed does (dispatchCardTrigger). A
// host dispatch's card is also read again after an event that names no agent:
// that is how a host says one of its windows changed, which its state is read
// from. Not after another agent's, the chief's own replies among them.
const liveCatchUpJS = `(function () {
  if (window.musterLiveCatchUp) return;
  var now = 0, asks = 0, any = 0, agents = {};
  function moved(e) {
    var id = '';
    try { id = JSON.parse(e.detail.data).id || ''; } catch (err) {}
    any = agents['$' + id] = ++now;
  }
  document.addEventListener('sse:agent.changed', moved);
  document.addEventListener('sse:chat.reply', moved);
  document.addEventListener('sse:` + AttentionChangedEvent + `', function () { asks = ++now; });
  function cards(root, since) {
    var all = Array.prototype.slice.call(root.querySelectorAll('[` + DispatchLiveAttr + `]'));
    if (root.hasAttribute('` + DispatchLiveAttr + `')) all.push(root);
    all.forEach(function (w) {
      var name = w.getAttribute('` + DispatchLiveAgentAttr + `');
      var at = (name ? agents['$' + name] : any) || 0;
      if (name && name.indexOf('` + hostDispatchEvent + `') === 0) at = Math.max(at, agents.$ || 0);
      if (at > since) window.htmx.trigger(w, '` + LiveCatchUpEvent + `');
    });
  }
  window.musterLiveCatchUp = { now: function () { return now; }, cards: cards };
  document.addEventListener('htmx:beforeRequest', function (e) {
    var d = e.detail;
    if (d && d.elt && d.elt.id === 'chat-log' && d.xhr) d.xhr.musterSince = now;
  });
  document.addEventListener('htmx:afterSettle', function (e) {
    var d = e.detail, x = d && d.xhr, log = d && d.target;
    if (!x || !log || log.id !== 'chat-log' || x.musterSince === undefined) return;
    var since = x.musterSince;
    x.musterSince = undefined;
    cards(log, since);
    if (asks <= since) return;
    var slot = document.getElementById('` + TurnAsksID + `');
    if (slot) window.htmx.trigger(slot, '` + LiveCatchUpEvent + `');
    document.dispatchEvent(new Event('` + AskCardsCatchUpEvent + `'));
  });
})();`

// liveCatchUpScript is liveCatchUpJS alone, for a chat whose log draws no
// started agent's card (OfficerChatPane); a chat that draws them has it with
// their guard (DispatchCardGuard). Installed once per page either way.
func liveCatchUpScript() g.Node { return Script(g.Raw(liveCatchUpJS)) }
