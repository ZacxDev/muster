package api

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// ONE FEED AND A HISTORY (operator decision). The Asks page is ONE list of
// everything waiting on the owner — the questions, notices, waiting windows,
// stalled rows and tasks to route of the old Open tab, and the reply drafts
// awaiting a decision (its old Drafts tab) as cards in the same grid — with
// its search kept and no tabs and no filter chips. What is no longer waiting
// is on the HISTORY page (asksHistoryPath), one "History" link from the
// feed's heading: Done (everything closed), Drafts (the decided ones), Nudges
// and the Log, as its tabs.
//
// 🔴 EVERY OLD ?tab= LINK STILL LANDS (asksTabDestination): a push's tap, a
// bookmark, a link in a doc. "open", "ask" (the Open tab's old name),
// "drafts" and anything unknown draw the feed (the drafts are in it); "done",
// "answered" (Done's old name), "archived", "nudges" and "log" go to History
// on that tab, the rest of the query kept (a Done page's ?before=, a draft's
// ?draft=, the log's filters). The redirect carries no fragment, so the
// browser keeps the link's own (#answered-12, #draft-4) and the History
// page's script opens the tab holding it.
// ---------------------------------------------------------------------------

// asksHistoryPath is the History page.
const asksHistoryPath = attentionPath + "/history"

// asksHistoryTabOf is the History tab an old or a History ?tab= value names
// ("" for one that names the feed): Done for "done" and "answered", the
// decided drafts for "archived", Nudges, and the Log.
func asksHistoryTabOf(v string) string {
	switch v {
	case asksTabDone, asksTabAnswered:
		return asksTabDone
	case asksTabArchived, asksTabNudges, asksTabLog:
		return v
	}
	return ""
}

// asksTabDestination is where a request for the Asks page with query q
// lands: "" to draw the feed, else its History tab's address — q kept, its
// tab named by its canonical name.
func asksTabDestination(q url.Values) string {
	tab := asksHistoryTabOf(q.Get(asksTabParam))
	if tab == "" {
		return ""
	}
	v := url.Values{}
	for k, vs := range q {
		v[k] = append([]string(nil), vs...)
	}
	v.Set(asksTabParam, tab)
	return asksHistoryPath + "?" + v.Encode()
}

// asksHistoryLinkHTML is the feed's way to History, at the end of its heading.
func asksHistoryLinkHTML() string {
	return `<a href="` + asksHistoryPath + `" class="` + ui.AsksCardLinkClass + ` shrink-0" data-asks-history-link>History</a>`
}

// handleAsksHistory is GET /attention/history: the History page on the tab
// ?tab= names (Done for none).
func (s *Server) handleAsksHistory(w http.ResponseWriter, r *http.Request) {
	s.renderAsksHistory(w, r, http.StatusOK, "", asksHistoryTabOf(r.URL.Query().Get(asksTabParam)))
}

// renderAsksHistory writes the History page on tab ("" for Done), problem (""
// for none) over its tabs: Done (a page of it: ?before=), the decided drafts
// (plugins on), Nudges (the feature on) and the Log (the ask log on). The
// address's filter (?type=, ?from=: asks_filter.go) narrows Done and the
// drafts, as it did their tabs.
func (s *Server) renderAsksHistory(w http.ResponseWriter, r *http.Request, code int, problem, tab string) {
	if s.ext.Attention == nil && s.ext.Plugins == nil && !s.chiefNudgesOn() {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	// The stream's mark, read before any list (renderAsksPage's rule).
	mark := s.streamMark(ctx)
	q := r.URL.Query()
	hosts := s.liveHosts(ctx)
	flt := s.requestAsksFilter(r, hosts)
	now := s.now()
	done := s.readDone(ctx, parseDoneCursor(q.Get(asksBeforeParam)), flt, hosts)
	var archived []plugins.DraftCard
	draftsOK := true
	if s.ext.Plugins != nil {
		_, archived, draftsOK = s.readDraftViews(ctx, asksFocus(r))
		x := s.readAskSources(ctx, archived, done.read)
		archived = flt.draftCards(x, archived)
	}
	nudges := ""
	if s.chiefNudgesOn() {
		nudges = s.chiefNudgesPanelHTML(ctx, now)
	}
	// The log is read only when the page is opened ON its tab; otherwise the
	// panel is a placeholder the page's script fills when the tab is opened.
	logPanel := ""
	switch {
	case s.askLogStore() == nil:
		// The ask log off: no Log tab, and ?tab=log opens Done.
	case tab == asksTabLog:
		logPanel = s.askLogPanelHTML(ctx, q)
	default:
		logPanel = askLogLazyHTML(q)
	}
	var b strings.Builder
	b.WriteString(`<section class="flex flex-col gap-3" data-testid="asks-history-page">
<div class="flex min-w-0 items-center gap-2 px-1"><a href="` + attentionPath + `" class="` + ui.AsksCardLinkClass + `" data-asks-history-back>Asks</a><span class="text-muted" aria-hidden="true">›</span><h1 class="text-balance text-base font-semibold text-fg">History</h1></div>
`)
	b.WriteString(problemNode(problem))
	if !draftsOK && problem == "" {
		b.WriteString(problemNode("The reply drafts could not be read."))
	}
	if flt.on() {
		// The address's filter (a session page's badge links with ?from=)
		// says whose history this is, and how to see all of it.
		b.WriteString(ui.AsksFilterHTML(flt.label, asksFilterHref(asksHistoryPath, q, "", "")))
	}
	b.WriteString(attentionNotice(r))
	// The Done feed keeps its old id (#attention-answered): asks_done.go.
	answered := `<ul id="attention-answered" class="` + ui.AsksFeedGridClass + `" data-testid="attention-answered" data-asks-feed>` + doneFeedHTML(done, flt, q, now) + `</ul>`
	b.WriteString(s.asksHistoryTabsHTML(answered, s.ext.Plugins != nil, archived, nudges, logPanel, tab))
	b.WriteString(`</section>
`)
	// THE LIVE DONE FEED: the queue's event re-reads the page of it this
	// address names (its ?before=, its filter), and tells the page's other
	// parts (the decided drafts) with asks:changed.
	live := url.Values{"part": {asksTabDone}}
	if v := q.Get(asksBeforeParam); v != "" {
		live.Set(asksBeforeParam, v)
	}
	flt.into(live)
	b.WriteString(ui.AttentionLiveScript("attention-answered", attentionPath+"/items?"+live.Encode(), EventAttentionChanged, mark))
	b.WriteString(ui.DictateScriptHTML(s.dictatePath()))
	b.WriteString(asksHistoryScript)
	// The cards (a Done card expands; its Retry delivery): the feed's script.
	b.WriteString(ui.AsksFeedScriptHTML())
	b.WriteString(ui.IDCopyScriptHTML())
	// The confirm dialog: a decided draft's Withdraw, a Retry delivery.
	b.WriteString(s.draftStepUpHTML(r))
	b.WriteString(stepUpCardScript)
	s.writeNavDocument(w, r, code, "Asks history", ui.NavAttention, false, b.String(), navFull)
}

// asksFilterHref is path with q's search and the filter's type and from set
// (each "" drops it): a filter's own links, and its Clear.
func asksFilterHref(path string, q url.Values, typ, from string) string {
	v := url.Values{}
	if s := strings.TrimSpace(q.Get(asksSearchParam)); s != "" && path == attentionPath {
		v.Set(asksSearchParam, s)
	}
	if path == asksHistoryPath {
		if t := asksHistoryTabOf(q.Get(asksTabParam)); t != "" {
			v.Set(asksTabParam, t)
		}
	}
	if typ != "" {
		v.Set(asksTypeParam, typ)
	}
	if from != "" {
		v.Set(askerFromParam, from)
	}
	if len(v) == 0 {
		return path
	}
	return path + "?" + v.Encode()
}

// asksHistoryScript is the History page's own behaviour around its tabs (the
// cards' is ui/asks_card.go's):
//
//   - the tab is kept in the URL (?tab=), replaced not pushed, so a reload or
//     a shared link opens the same tab. The PATH is always the History page's:
//     a refusal drawn in answer to a POST must not leave a POST-only address
//     behind for a reload to 405 on. A tab CHANGE also drops the fragment and
//     lands at the top of the page;
//   - the Log tab's panel is fetched the first time the tab is opened;
//   - a fragment naming a card inside a hidden panel opens that panel's tab
//     and scrolls to it (an old ?tab=archived#draft-4 link);
//   - a fragment naming an ask History does not hold (#ask-N, still open)
//     goes to the feed, where its card is;
//   - the decided drafts follow the queue's event (asks:changed, which the
//     live Done feed dispatches) — never while the confirm dialog is open or
//     a reason is being written.
const asksHistoryScript = `<script>
(function () {
  var root = document.querySelector('[data-asks-tabs]');
  if (!root) return;
  // AN OPEN ASK'S LINK LANDS ON ITS CARD. An old ?tab=answered#ask-N (or
  // ?tab=done) link is sent here, but an ask still open is on the feed, not
  // on History: a fragment naming an ask this page does not hold goes to the
  // feed, where its card is.
  var frag = window.location.hash;
  if (/^#ask-[0-9]+$/.test(frag) && !document.getElementById(frag.slice(1))) {
    window.location.replace('` + attentionPath + `' + frag);
    return;
  }
  function filterQuery(sep) {
    var out = [];
    try {
      var u = new URL(window.location.href);
      ['` + asksTypeParam + `', '` + askerFromParam + `'].forEach(function (k) { var v = u.searchParams.get(k); if (v) out.push(k + '=' + encodeURIComponent(v)); });
    } catch (e) {}
    return out.length ? sep + out.join('&') : '';
  }
  function selected(id) {
    var list = document.getElementById(id);
    var t = list && list.querySelector('[role="tab"][aria-selected="true"]');
    return t ? t.getAttribute('data-tab') : '';
  }
  // shown: the tab on screen, so syncURL can tell a tab CHANGE from a
  // re-sync on the same one.
  var shown = selected('asks-tabs');
  function syncURL() {
    var top = selected('asks-tabs'), v = top === '` + asksTabDone + `' ? '' : top;
    var moved = top !== shown;
    shown = top;
    try {
      var u = new URL(window.location.href);
      u.pathname = '` + asksHistoryPath + `';
      if (v) u.searchParams.set('` + asksTabParam + `', v); else u.searchParams.delete('` + asksTabParam + `');
      // The Done tab's page (?before=) is that tab's: another tab drops it.
      if (top !== '` + asksTabDone + `') u.searchParams.delete('` + asksBeforeParam + `');
      // 🔴 A TAB CHANGE DROPS THE FRAGMENT: it named a card of the tab left,
      // and kept it re-opened THAT tab on the next reload.
      if (moved) u.hash = '';
      if (u.href !== window.location.href) history.replaceState(history.state, '', u.href);
    } catch (e) {}
    // 🔴 A NEW TAB OPENS AT ITS TOP.
    if (moved && window.scrollY > 0) window.scrollTo(0, 0);
    if (top === '` + asksTabLog + `') loadLog();
  }
  // The Log tab's panel is fetched the first time the tab is opened
  // (ask_log_read.go): the page's own render reads nothing from the log.
  function loadLog() {
    var lazy = root.querySelector('[data-asklog-lazy]');
    if (!lazy || lazy.hasAttribute('data-loading')) return;
    lazy.setAttribute('data-loading', '');
    // Drawn hidden (askLogLazyHTML): only a page that runs this says Loading….
    var shownP = lazy.querySelector('[data-asklog-loading]');
    if (shownP) shownP.hidden = false;
    fetch(lazy.getAttribute('data-src'), { credentials: 'same-origin' }).then(function (r) {
      if (!r.ok) throw new Error(String(r.status));
      return r.text();
    }).then(function (h) {
      var t = document.createElement('template');
      t.innerHTML = h;
      lazy.replaceWith(t.content);
    }).catch(function () {
      lazy.removeAttribute('data-loading');
      var p = lazy.querySelector('[data-asklog-loading]');
      if (!p) return;
      // What failed, and a Retry: a link to the tab's own page (it works
      // without this script), which here loads the panel again.
      var a = document.createElement('a');
      a.className = 'underline';
      a.href = lazy.getAttribute('data-href') || '';
      a.textContent = 'Retry';
      a.setAttribute('data-asklog-retry', '');
      a.addEventListener('click', function (ev) {
        ev.preventDefault();
        p.textContent = "` + askLogLoadingText + `";
        loadLog();
      });
      p.textContent = "` + askLogFailedText + ` ";
      p.appendChild(a);
    });
  }
  if (window.location.pathname !== '` + asksHistoryPath + `') syncURL();
  root.addEventListener('click', function (e) {
    if (e.target && e.target.closest && e.target.closest('[role="tab"]')) setTimeout(syncURL, 0);
  });
  root.addEventListener('keydown', function () { setTimeout(syncURL, 0); });
  function reveal() {
    var id = decodeURIComponent((window.location.hash || '').slice(1));
    var el = id && document.getElementById(id);
    if (!el || !root.contains(el) || !window.muTabs) return;
    for (var p = el.parentElement; p; p = p.parentElement) {
      if (p.getAttribute && p.getAttribute('role') === 'tabpanel' && p.hidden) {
        var tab = document.getElementById(p.getAttribute('aria-labelledby'));
        if (tab) window.muTabs.select(tab.closest('[data-tabs]'), tab, {});
      }
    }
    shown = selected('asks-tabs');
    syncURL();
    el.scrollIntoView({ block: 'start' });
  }
  reveal();
  window.addEventListener('hashchange', reveal);
  var archivedList = document.getElementById('asks-drafts-archived');
  if (!archivedList) return;
  function reasonBusy(list) {
    var a = document.activeElement;
    if (a && list.contains(a) && a.tagName === 'TEXTAREA') return true;
    var fields = list.querySelectorAll('textarea');
    for (var i = 0; i < fields.length; i++) if (fields[i].value.trim() !== '') return true;
    return false;
  }
  document.addEventListener('asks:changed', function () {
    var dlg = document.getElementById('term-confirm');
    if (dlg && dlg.open) return;
    var q = '';
    try { var d = new URL(window.location.href).searchParams.get('` + asksDraftParam + `'); if (d) q = '?` + asksDraftParam + `=' + encodeURIComponent(d); } catch (e) {}
    q += filterQuery(q ? '&' : '?');
    fetch('` + asksDraftsPath + `' + q, { credentials: 'same-origin' }).then(function (r) {
      return r.ok ? r.json() : null;
    }).then(function (j) {
      if (!j || (dlg && dlg.open) || reasonBusy(archivedList)) return;
      archivedList.innerHTML = j.archived;
      try { archivedList.dispatchEvent(new Event('` + ui.DictateRevealEvent + `', { bubbles: true })); } catch (e) {}
    }).catch(function () {});
  });
})();
</script>`
