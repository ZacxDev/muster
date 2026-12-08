package ui

import (
	"regexp"
	"strconv"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// A CHAT MESSAGE'S TIME (an operator decision): every user message and every
// assistant reply, in every chat view — a mirrored session's Rendered view
// (and its shared page), the chief panel, an agent's chat page — carries a
// small muted label under it saying how long ago it was sent ("3m ago"), and
// its absolute local date and time on hover (title) or, on a touch screen,
// when tapped (a second tap goes back). Tool calls
// and results inside a reply carry none of their own.
//
//   - IT IS A <time> AFTER THE BUBBLE, NOT INSIDE IT. Inside, it would be part
//     of the bubble's text — what search, the message index and the
//     optimistic-send matcher read — and a head-first clamp (bubble_clamp.go)
//     would hide it under the fold of a long message.
//   - ONE LADDER (ChatTimeLabel), drawn twice: by the server, so the label is
//     there in the first paint and with no script, and by chatTimeScript,
//     which keeps it current. Both are pinned to the one table in
//     e2e/testdata/chat-time-ladder.json (TestChatTimeLabelLadder and
//     e2e/chat-time.test.mjs), so they cannot drift apart.
//   - LIVE: chatTimeScript re-draws every label every chatTimeTickMS while the
//     page is visible (none while it is hidden, all of them when it shows
//     again), and any label the moment it is added to the page — a mirrored
//     batch, a chat-log refetch, a snapshot painted from storage.
//   - No time, or one before 1970, draws no label — never "56 years ago". A
//     time in the future (a clock ahead of this one) is "now".
//   - The server does not know the reader's time zone: its date (past a week)
//     and its title are UTC's, the title saying so; the script re-draws both
//     in the reader's own zone.

// chatTimeAttr marks a chat message's time label.
const chatTimeAttr = "data-chat-time"

// chatTimeAbsAttr marks a label tapped to show its date and time in words
// (a touch screen has no hover for its title).
const chatTimeAbsAttr = "data-chat-time-abs"

// chatTimeTickMS is how often the labels are re-drawn while the page shows.
const chatTimeTickMS = 30000

// The label's classes, by the side its bubble is on. -mt-2 tucks it under
// its bubble across the log's gap-3.
//
// 🔴 ITS BOX NEVER CHANGES SIZE WHEN ITS TEXT DOES, so a redraw ("now" → "1m
// ago", the server's UTC date → the reader's) moves nothing: a FIXED width
// (w-[12ch], room for the longest label, "31 Dec 1999") and one fixed line
// (leading-4, nowrap), the text aligned inside it to its bubble's side. A box
// sized by its text, at the right edge, moved its left edge with every new
// width: a layout shift on every tick (cls-long-transcript.spec caught one).
// The text node itself is replaced on a redraw, never moved. A tapped label
// (its date and time in words, chatTimeAbsAttr) widens to its text: that
// one follows the reader's own tap.
const (
	chatTimeClass      = "-mt-2 w-[12ch] shrink-0 overflow-visible whitespace-nowrap px-1 text-[11px] leading-4 tabular-nums text-muted [&[data-chat-time-abs]]:w-auto "
	chatTimeClassMine  = chatTimeClass + "self-end text-right"
	chatTimeClassTheir = chatTimeClass + "self-start text-left"
)

// chatMonths are the ladder's month names (time's own, which the script
// spells out too).
const chatMonths = "Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec"

// ChatTimeLabel is a message's label for a message sent at t, read at now:
// "now" under a minute (and for a t after now), then "Nm ago", "Nh ago",
// "Nd ago" under a week, then the date — "2 Jan", with its year when that is
// not now's ("2 Jan 2006"). Both are read in UTC. "" for no time.
func ChatTimeLabel(t, now time.Time) string {
	if !chatTimeKnown(t) {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h ago"
	case d < 7*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d ago"
	}
	t, now = t.UTC(), now.UTC()
	if t.Year() == now.Year() {
		return t.Format("2 Jan")
	}
	return t.Format("2 Jan 2006")
}

// chatTimeTitle is the label's tooltip as the server draws it: the date and
// time in words (CardTimeTitle's), in UTC and saying so.
func chatTimeTitle(t time.Time) string { return CardTimeTitle(t.UTC()) + " UTC" }

// chatTimeKnown is whether t is a time a label can be drawn for.
func chatTimeKnown(t time.Time) bool { return !t.IsZero() && t.Unix() > 0 }

// chatTime is the time label of a message by role ("user" on the right), sent
// at t and drawn at now; nil when t is not known.
func chatTime(role string, t, now time.Time) g.Node {
	if !chatTimeKnown(t) {
		return nil
	}
	cls := chatTimeClassTheir
	if role == "user" {
		cls = chatTimeClassMine
	}
	return g.El("time",
		g.Attr(chatTimeAttr, ""),
		g.Attr("datetime", t.UTC().Format(time.RFC3339)),
		g.Attr("title", chatTimeTitle(t)),
		Class(cls),
		g.Text(ChatTimeLabel(t, now)),
	)
}

// chatTimeText matches a label's relative text, which changes with the clock
// and nothing else: chatLogVersionOf leaves it out of the log's version, as it
// does a dispatch card's.
var chatTimeText = regexp.MustCompile(`(<time ` + chatTimeAttr + `[^>]*>)[^<]*(</time>)`)

// chatTimeScript keeps every chat time label current (see above). One copy
// per window, whichever surfaces the page holds.
func chatTimeScript() g.Node { return staticScript(chatTimeScriptSrc, Defer()) }

// ChatTimeScriptHTML is chatTimeScript's tag, for a page internal/api writes
// as a string: an officer's Chat tab.
func ChatTimeScriptHTML() string { return nodeString(chatTimeScript()) }

// chatTimeScriptSrc is chatTimeScript's code, /static/js/chat-time.js. With no
// `document` (e2e/chat-time.test.mjs runs it in node) it only publishes its
// pure core, globalThis.musterChatTimeCore, and stops.
var chatTimeScriptSrc = staticJS("chat-time", `
(function () {
  var MON = '`+chatMonths+`'.split(' ');
  // at is a label's datetime as Unix ms; NaN for none, garbage, or 1970.
  function at(v) {
    if (typeof v !== 'string' || !v) return NaN;
    var ms = Date.parse(v);
    return ms > 999 ? ms : NaN;
  }
  // label is ChatTimeLabel's ladder, in this browser's time zone.
  function label(ms, now) {
    if (!(ms > 999) || !isFinite(now)) return '';
    var s = Math.floor((now - ms) / 1000);
    if (s < 60) return 'now';
    var m = Math.floor(s / 60); if (m < 60) return m + 'm ago';
    var h = Math.floor(m / 60); if (h < 24) return h + 'h ago';
    var d = Math.floor(h / 24); if (d < 7) return d + 'd ago';
    var t = new Date(ms);
    return t.getDate() + ' ' + MON[t.getMonth()] + (t.getFullYear() === new Date(now).getFullYear() ? '' : ' ' + t.getFullYear());
  }
  // title is the date and time in words, local: "2 Jan 2006, 3:04 pm".
  function title(ms) {
    var t = new Date(ms), h = t.getHours(), mi = t.getMinutes();
    return t.getDate() + ' ' + MON[t.getMonth()] + ' ' + t.getFullYear() + ', ' +
      ((h % 12) || 12) + ':' + (mi < 10 ? '0' : '') + mi + ' ' + (h < 12 ? 'am' : 'pm');
  }
  var core = { at: at, label: label, title: title };
  if (typeof document === 'undefined') { globalThis.musterChatTimeCore = core; return; }
  if (window.musterChatTime) { window.musterChatTime.paint(document); return; }
  var SEL = 'time[`+chatTimeAttr+`]';
  function one(el, now) {
    var ms = at(el.getAttribute('datetime')), text = label(ms, now);
    if (!text) { el.hidden = true; if (el.textContent) el.textContent = ''; el.removeAttribute('title'); return; }
    // Tapped (a touch screen has no hover): the date and time in words.
    if (el.hasAttribute('`+chatTimeAbsAttr+`')) text = title(ms);
    if (el.textContent !== text) el.textContent = text;
    var tt = title(ms);
    if (el.getAttribute('title') !== tt) el.setAttribute('title', tt);
    if (el.hidden) el.hidden = false;
  }
  function paint(root) {
    var now = Date.now();
    if (root.nodeType === 1 && root.matches(SEL)) one(root, now);
    var list = root.querySelectorAll ? root.querySelectorAll(SEL) : [];
    for (var i = 0; i < list.length; i++) one(list[i], now);
  }
  // el is a new label for a message sent at ms by role, drawn by a page
  // script (the agent chat's own sent bubble).
  function el(ms, role) {
    var t = document.createElement('time');
    t.setAttribute('`+chatTimeAttr+`', '');
    t.setAttribute('datetime', new Date(ms).toISOString());
    t.className = role === 'user' ? '`+chatTimeClassMine+`' : '`+chatTimeClassTheir+`';
    one(t, Date.now());
    return t;
  }
  var timer = null;
  function start() { if (!timer) timer = setInterval(function () { paint(document); }, `+strconv.Itoa(chatTimeTickMS)+`); }
  function stop() { if (timer) { clearInterval(timer); timer = null; } }
  document.addEventListener('visibilitychange', function () {
    if (document.hidden) { stop(); return; }
    paint(document);
    start();
  });
  // A label added to the page is drawn at once, in the reader's zone, by the
  // reader's clock: a server's text can be minutes old (a stored snapshot)
  // or another zone's.
  new MutationObserver(function (recs) {
    for (var i = 0; i < recs.length; i++) {
      var add = recs[i].addedNodes;
      for (var j = 0; j < add.length; j++) if (add[j].nodeType === 1) paint(add[j]);
    }
  }).observe(document.documentElement, { childList: true, subtree: true });
  // A tap on a label shows its date and time in words; another, how long ago.
  document.addEventListener('click', function (e) {
    var t = e.target && e.target.closest ? e.target.closest(SEL) : null;
    if (!t) return;
    t.toggleAttribute('`+chatTimeAbsAttr+`');
    one(t, Date.now());
  });
  window.musterChatTime = { paint: paint, el: el };
  paint(document);
  if (!document.hidden) start();
})();
`)
