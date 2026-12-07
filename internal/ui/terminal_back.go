package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE TERMINAL'S BACK ARROW GOES BACK (an operator decision): to where the
// reader was before the terminal — almost always the window's own Rendered
// view — and, when there is no "before" to go to, to that Rendered view.
//
//   - THE HREF IS THE FALLBACK, and it alone works without script, in a new
//     tab, on a middle click: the window's Rendered view (MirrorTerminalBack),
//     or, for a window with none, home LEAVING the window
//     (HomeLeavingMirrorPath: home must not be the window being left).
//   - A PLAIN CLICK GOES BACK IN HISTORY ONLY WHEN THE ENTRY IT WOULD LAND ON
//     IS ONE OF THIS ORIGIN'S (termBackScript). Opened from a notification,
//     a link in another app, a fresh tab, the Android app: there is no such
//     entry, and the href is followed.
//   - 🔴 FRAMED, THE SCRIPT DOES NOTHING. The Chat | Terminal switch opens the
//     terminal in a frame over the Rendered view (view_swap.go) and adds no
//     history entry: history.back() there would leave the WINDOW. The frame's
//     own link handling takes the click instead, and a link to the page
//     under the frame shows it (musterViews.showOwn) — the Rendered view, as
//     it was, with no reload. That is why the href must be the Rendered view.
//
// Which entry counts as "before": the Navigation API's entries are exactly
// this origin's contiguous entries, so any entry before the current one is a
// muster page. Entries that are THIS view again (the same address, give or
// take a ?notice= a browser-submitted send redirected back with) are skipped,
// so Back never just reloads the terminal. Where the API is missing, the
// document's referrer stands in: same origin, not this view, and a history
// with more than this page in it.

// termBackHistoryAttr marks #term-back as upgraded by termBackScript.
const termBackHistoryAttr = "data-back-history"

// The back arrow's accessible names, by where its href goes.
const (
	TermBackToChat = "Back to the chat"
	TermBackToHome = "Back to home"
)

// MirrorTerminalBack is a mirrored window's terminal back arrow: its href and
// its accessible name. rendered: the window has a Rendered view (its Chat).
func MirrorTerminalBack(r MirrorRef, rendered bool) (href, label string) {
	if rendered {
		return r.ViewPath(), TermBackToChat
	}
	return HomeLeavingMirrorPath(r), TermBackToHome
}

// termBackScript upgrades #term-back's plain click to a step back through
// history, when that lands on one of this origin's pages (see above).
func termBackScript() g.Node { return staticScript(termBackScriptSrc, Defer()) }

// termBackScriptSrc is termBackScript's code, /static/js/term-back.js.
var termBackScriptSrc = staticJS("term-back", `
(function () {
  var a = document.getElementById('term-back');
  if (!a || !a.hasAttribute('`+termBackHistoryAttr+`') || a.__musterBack) return;
  a.__musterBack = true;
  // view: a same-origin address as the view it names (its path and query,
  // without a ?notice=); null for another origin's or an unreadable one.
  function view(u) {
    try {
      var x = new URL(u, location.href);
      if (x.origin !== location.origin) return null;
      x.searchParams.delete('notice');
      return x.pathname + '?' + x.searchParams.toString();
    } catch (e) { return null; }
  }
  // target is where Back lands: {key} (Navigation API), {back} (history), or
  // null for nowhere of this origin's.
  function target() {
    var here = view(location.href), nav = window.navigation;
    if (nav && typeof nav.entries === 'function' && nav.currentEntry) {
      var es = nav.entries();
      for (var j = nav.currentEntry.index - 1; j >= 0; j--) {
        // A null url is still this origin's entry (entries() holds no other).
        if (!es[j].url || view(es[j].url) !== here) return { key: es[j].key };
      }
      return null;
    }
    var r = document.referrer ? view(document.referrer) : null;
    return (history.length > 1 && r && r !== here) ? { back: true } : null;
  }
  a.addEventListener('click', function (e) {
    if (e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return;
    // Framed (the Chat | Terminal switch): the frame's own handling shows the
    // page under it.
    var framed = true;
    try { framed = window.self !== window.top; } catch (x) {}
    if (framed) return;
    var t = target();
    if (!t) return;
    e.preventDefault();
    if (t.key) window.navigation.traverseTo(t.key); else history.back();
  });
})();
`)
