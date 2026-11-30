package ui

import (
	"net/url"
	"strconv"
	"time"
)

// ---------------------------------------------------------------------------
// "IS THIS CHIEF CHAT ON SCREEN?" — what an open chief chat tells the server,
// so the "your chief replied" push (internal/api chief_reply_push.go) goes out
// only when its owner is away from that chat.
//
// The chat form of a chief's chat carries ChatPresenceAttr (its POST path,
// session included). agentChatScript starts ChatPresenceJS for it: while the
// chat is SHOWING — document.visibilityState === 'visible' and, in the chief
// slide-out, the panel open — it POSTs visible=1 at once and every
// ChatPresencePingEvery; the moment it stops showing (the tab hidden, the panel
// shut, the page left, the chat switched) it POSTs visible=0 once. Each script
// instance has its own client id, so one tab going hidden never clears another
// tab still showing the same chat.
// ---------------------------------------------------------------------------

// ChatPresenceAttr is #chat-form's attribute naming its presence POST: drawn
// on a chief's chat only.
const ChatPresenceAttr = "data-chat-presence"

// ChatPresencePingEvery is how often a showing chat says so again.
const ChatPresencePingEvery = 20 * time.Second

// ChatPresencePath is the presence POST of agent name's chat session sid.
func ChatPresencePath(name string, sid int64) string {
	return "/ui/agents/" + url.PathEscape(name) + "/chat-presence?session=" + strconv.FormatInt(sid, 10)
}

// ChatPresenceJS defines window.__cgChatPresence(form, log): it starts the
// reports for form's chat (a no-op without ChatPresenceAttr) and returns
// {stop}, which says "hidden" once and stops. agentChatScript calls it from
// start() and stop() from disposeChat().
var ChatPresenceJS = `
  if (!window.__cgChatPresence) window.__cgChatPresence = function (form, log) {
    var url = form && form.getAttribute('` + ChatPresenceAttr + `');
    if (!url || !window.fetch) return { stop: function () {} };
    var client = Math.random().toString(36).slice(2, 12) + Date.now().toString(36);
    var last = null, stopped = false, timer = 0, mo = null, seq = 0;
    function showing() {
      if (stopped || document.visibilityState !== 'visible' || !log || !log.isConnected) return false;
      var p = log.closest('#` + chiefPanelID + `');
      return !(p && p.getAttribute('` + chiefPanelOpenAttr + `') !== '1');
    }
    function post(v) {
      last = v;
      try {
        var body = new URLSearchParams();
        body.set('visible', v ? '1' : '0');
        body.set('client', client);
        // Ordered: the server drops a report older than one it has (a late
        // 'visible' never overrides the 'hidden' sent after it).
        body.set('seq', String(++seq));
        fetch(url, { method: 'POST', body: body, credentials: 'same-origin', keepalive: true }).catch(function () {});
      } catch (e) {}
    }
    // A showing chat says so every time; a hidden one once.
    function report() {
      var v = showing();
      if (v || last !== false) post(v);
    }
    function onVis() { report(); }
    function onHide() { if (last) post(false); }
    document.addEventListener('visibilitychange', onVis);
    window.addEventListener('pagehide', onHide);
    // Back from the back/forward cache: say so now, not at the next ping.
    window.addEventListener('pageshow', onVis);
    var panel = log && log.closest('#` + chiefPanelID + `');
    if (panel && window.MutationObserver) {
      mo = new MutationObserver(report);
      mo.observe(panel, { attributes: true, attributeFilter: ['` + chiefPanelOpenAttr + `'] });
    }
    timer = setInterval(report, ` + strconv.Itoa(int(ChatPresencePingEvery/time.Millisecond)) + `);
    report();
    return {
      stop: function () {
        if (stopped) return;
        stopped = true;
        clearInterval(timer);
        document.removeEventListener('visibilitychange', onVis);
        window.removeEventListener('pagehide', onHide);
        window.removeEventListener('pageshow', onVis);
        if (mo) mo.disconnect();
        if (last) post(false);
      }
    };
  };
`
