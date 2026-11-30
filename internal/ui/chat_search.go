package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// SEARCH THIS CHAT (operator ask): a bar under the header, opened from the
// header's ⋯ menu (chatSearchMenuItem), that finds the typed words in the
// conversation on screen — a mirrored session's Rendered view (#mv-log) and
// every agent's page (#chat-log; the chief's too).
//
//   - WHAT IT SEARCHES: the text of every message bubble on the page
//     ([data-bubble], the reader's and the assistant's), and — on a mirrored
//     view — the reader's EARLIER prompts the host's index names
//     (window.muMirrorIndex, chat_index.go) whose bubbles the page did not
//     load. Those are listed under the bar with the message index's own
//     "earlier — not loaded" mark, never dropped; there is nothing on the page
//     to jump to. Where there is no index (an agent's page, an older host) a
//     line says only the messages on this page are searched.
//   - HOW IT MATCHES (chatSearchCore, pure and unit-tested by
//     e2e/chat-search.test.mjs): case- and accent-insensitive; the query's
//     words in order, each within chatSearchGap characters of the one before;
//     and only when NOTHING matches exactly, one typo per word of four or more
//     letters (a wrong or swapped letter; a missing or extra one from five
//     letters), at the start of a word. Ranked newest first.
//   - BOUNDS: a query under 2 characters (folded, trimmed) searches nothing
//     and says "Type 2 or more letters"; at most 1000 matches are kept, and
//     the count then says "1000+". Each bubble's folded text is kept between
//     runs (by its data-msg-id, else the element, while its text is the
//     same), so a rerun folds only what changed.
//   - WHAT IT SHOWS: as you type (200ms after the last key) it jumps to the
//     NEWEST match, which is "1 of M"; ↑ (and Enter) steps to the next OLDER
//     match, ↓ (and Shift+Enter) to the next newer one, stopping at either
//     end. Every match is highlighted and the current one more strongly, with
//     the CSS Custom Highlight API (::highlight(chat-search) in input.css):
//     ranges over the bubbles' text, so the rendered markdown is never
//     changed. Where the API is missing, the current match's bubble is
//     scrolled to and flashed (the message index's data-flash). A clamped
//     bubble (bubbleClampScript) is opened before the jump. Escape while
//     focus is in the bar, or ✕, closes the bar, clears every highlight and
//     gives focus back to the ⋯.
//   - 🔴 STREAMING KEEPS THE CURRENT MATCH: while the bar is open, a change to
//     the log (a new bubble, a reply growing) re-runs the search 200ms after
//     the last change — but never more than 1s after the first, so a log
//     that keeps changing is still searched — WITHOUT jumping. The current
//     match is kept by its bubble's data-msg-id (an agent page's log redraws
//     every bubble as a NEW element on a refresh, with the same ids; only a
//     bubble with no id is kept by the element) and its place in that
//     bubble's text (a reply only grows at its end), so the count updates
//     under it — a new match is newer, so the current one's N grows — and
//     the reader's place is not taken from them. Only a current match that
//     vanished falls back to the newest, still without scrolling. A reply
//     still streaming is not a bubble yet: it is searched once it lands.
//   - A STEP RIGHT AFTER TYPING (Enter inside the 200ms) runs the waiting
//     search and lands on the newest match; it does not step past it.

// The bar's id and its data marks.
const (
	chatSearchID   = "chat-search"
	chatSearchAttr = "data-chat-search"
)

// chatSearchGap is how far apart (in characters) two of the query's words may
// be and still be one match. The script spells it too (GAP), pinned equal by
// a test.
const chatSearchGap = 60

// chatSearchMenuItem is the header ⋯ menu's Search entry: it opens the bar
// (#chat-search) and closes the menu as it is picked.
func chatSearchMenuItem() g.Node {
	return Button(
		Type("button"),
		ID(chatSearchID+"-open"),
		g.Attr("role", "menuitem"),
		g.Attr("data-menu-close", ""),
		g.Attr(HeaderEntryAttr, HeaderEntrySearch),
		g.Attr("data-chat-search-open", ""),
		g.Attr("aria-controls", chatSearchID),
		g.Attr("aria-expanded", "false"),
		Class(headerMenuItemClass),
		headerMenuIcon(`<circle cx="11" cy="11" r="7"/><path d="m20 20-3.5-3.5"/>`),
		Span(g.Text("Search this chat")),
	)
}

// chatSearchBar is the search bar for the log with id logID, closed. Its
// parts are found by their data-chat-search-part, inside the bar.
func chatSearchBar(logID string) g.Node {
	part := func(name string) g.Node { return g.Attr("data-chat-search-part", name) }
	btn := "press inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-fg2 transition hover:bg-s2 disabled:opacity-40 disabled:hover:bg-transparent"
	return Div(
		ID(chatSearchID),
		g.Attr(chatSearchAttr, ""),
		g.Attr("data-chat-search-log", logID),
		g.Attr("role", "search"),
		g.Attr("aria-label", "Search this chat"),
		g.Attr("hidden", ""),
		Class("border-b border-line bg-bg px-2 py-1"),
		Div(
			Class("flex min-w-0 items-center gap-1"),
			Input(
				Type("search"),
				part("input"),
				g.Attr("aria-label", "Search this chat"),
				g.Attr("placeholder", "Search this chat"),
				g.Attr("autocomplete", "off"),
				g.Attr("enterkeyhint", "search"),
				g.Attr("spellcheck", "false"),
				Class("min-h-[44px] min-w-0 flex-1 rounded-lg bg-s2 px-3 text-sm text-fg ring-1 ring-inset ring-line placeholder:text-muted focus:outline-none focus:ring-2 focus:ring-focus"),
			),
			Span(part("count"), g.Attr("aria-live", "polite"), Class("shrink-0 px-1 text-xs tabular-nums text-muted")),
			Button(Type("button"), part("older"), g.Attr("data-chat-search-step", "older"), g.Attr("aria-label", "Older match"), g.Attr("title", "Older match"), g.Attr("disabled", ""), Class(btn),
				g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m18 15-6-6-6 6"/></svg>`)),
			Button(Type("button"), part("newer"), g.Attr("data-chat-search-step", "newer"), g.Attr("aria-label", "Newer match"), g.Attr("title", "Newer match"), g.Attr("disabled", ""), Class(btn),
				g.Raw(`<svg class="h-5 w-5" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="m6 9 6 6 6-6"/></svg>`)),
			Button(Type("button"), g.Attr("data-chat-search-close", ""), g.Attr("aria-label", "Close search"), g.Attr("title", "Close search"), Class(btn),
				g.Raw(`<svg class="h-4 w-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M18 6 6 18M6 6l12 12"/></svg>`)),
		),
		P(part("page-only"), g.Attr("hidden", ""), Class("px-1 pb-1 text-xs text-muted"), g.Text("Only the messages on this page are searched.")),
		Div(
			part("earlier"),
			g.Attr("hidden", ""),
			Class("px-1 pb-1"),
			P(part("earlier-count"), Class("text-xs text-muted")),
			Ol(part("earlier-list"), Class("max-h-40 overflow-y-auto")),
		),
	)
}

// chatSearchScript is the bar's behaviour (see above), bound once per document
// (window.muSearch) by delegation.
func chatSearchScript() g.Node { return staticScript(chatSearchScriptSrc) }

// chatSearchScriptSrc is /static/js/chat-search.js. 🔴 ONE LITERAL, NO GO
// CONSTANTS SPLICED IN: e2e/chat-search.test.mjs reads this literal out of
// this file and runs its core in node (with no document the script publishes
// globalThis.musterChatSearchCore and stops).
var chatSearchScriptSrc = staticJS("chat-search", `
(function () {
  var root = typeof window !== 'undefined' ? window : globalThis;
  if (root.musterChatSearchCore && root.muSearch) return;

  // ---- The matcher: pure, no DOM. ----
  // GAP: how far apart two words of one match may be. CAP: matches in one
  // text. MAX: matches in all (the count then says MAX+). MIN: the shortest
  // query searched. WAIT/MAXWAIT: the debounce, and the longest a rerun
  // waits while the log keeps changing.
  var GAP = 60, CAP = 200, MAX = 1000, MIN = 2, WAIT = 200, MAXWAIT = 1000;
  var MARKS = /[\u0300-\u036f]/g;
  // Letters NFD does not take apart.
  var EXTRA = { '\u00f8': 'o', '\u0142': 'l', '\u0111': 'd', '\u00df': 'ss', '\u00e6': 'ae', '\u0153': 'oe', '\u0131': 'i' };
  // fold is s lower-cased and stripped of accents, with, for each of its
  // characters, where in s it came from (at) and ends (end).
  function fold(s) {
    s = String(s == null ? '' : s);
    var t = '', at = [], end = [];
    for (var i = 0; i < s.length; i++) {
      var c = s.charAt(i), code = s.charCodeAt(i);
      if (code >= 0xd800 && code <= 0xdbff && i + 1 < s.length) c = s.substr(i, 2);
      var f = c.toLowerCase();
      if (f.normalize) f = f.normalize('NFD').replace(MARKS, '');
      if (EXTRA[f]) f = EXTRA[f];
      for (var k = 0; k < f.length; k++) { t += f.charAt(k); at.push(i); end.push(i + c.length); }
      i += c.length - 1;
    }
    return { t: t, at: at, end: end };
  }
  // terms is the query's words, folded; none for an empty or blank query.
  function terms(q) { return fold(q).t.split(/\s+/).filter(function (w) { return w.length > 0; }); }
  function wordy(ch) { return /[0-9a-z]/.test(ch) || (ch > '\u007f' && ch.toLowerCase() !== ch.toUpperCase()); }
  // typo is the length of t's text at p that is ONE typo from w (a wrong or
  // two swapped letters, from 4 letters; a missing or extra one, from 5), or 0.
  function typo(t, p, w) {
    var L = w.length;
    if (L < 4) return 0;
    var win = t.substr(p, L);
    if (win.length === L) {
      var diff = [];
      for (var i = 0; i < L && diff.length < 3; i++) if (win.charAt(i) !== w.charAt(i)) diff.push(i);
      if (diff.length === 1) return L;
      if (diff.length === 2 && diff[1] === diff[0] + 1 && win.charAt(diff[0]) === w.charAt(diff[1]) && win.charAt(diff[1]) === w.charAt(diff[0])) return L;
    }
    if (L < 5) return 0;
    var less = t.substr(p, L - 1), more = t.substr(p, L + 1), j;
    if (less.length === L - 1) for (j = 0; j < L; j++) if (w.slice(0, j) + w.slice(j + 1) === less) return L - 1;
    if (more.length === L + 1) for (j = 0; j <= L; j++) if (more.slice(0, j) + more.slice(j + 1) === w) return L + 1;
    return 0;
  }
  // find is the first place at or after from, starting no later than last,
  // where w is (exactly, or with fuzzy one typo at a word's start).
  function find(t, w, from, last, fuzzy) {
    var i = t.indexOf(w, from);
    if (!fuzzy) return i >= 0 && i <= last ? [i, i + w.length] : null;
    for (var p = from; p <= last && p < t.length; p++) {
      if (p > 0 && wordy(t.charAt(p - 1))) continue;
      var n = typo(t, p, w);
      if (n) return [p, p + n];
    }
    return null;
  }
  // occurrences is every match of words ws in folded text t, in order, none
  // overlapping: each is the spans of its words.
  function occurrences(t, ws, fuzzy) {
    var out = [], from = 0;
    if (!ws.length) return out;
    while (out.length < CAP) {
      var first = find(t, ws[0], from, t.length, fuzzy);
      if (!first) break;
      var spans = [first], ok = true, at = first[1];
      for (var k = 1; k < ws.length; k++) {
        var r = find(t, ws[k], at, at + GAP, fuzzy);
        if (!r) { ok = false; break; }
        spans.push(r);
        at = r[1];
      }
      if (ok) { out.push(spans); from = at; } else from = first[0] + 1;
    }
    return out;
  }
  // short: q is too short to search (under MIN characters, folded and trimmed).
  function short(q) { return fold(q).t.trim().length < MIN; }
  // search finds q in texts (oldest first): {matches, fuzzy, short, capped},
  // each match {i: its text's index, spans: [[start, end], …] in that text's
  // own characters}, NEWEST FIRST — the last text first, and in a text its
  // last match first. Exact matches only; one typo a word only when nothing
  // at all matched exactly (fuzzy says so). A query under MIN characters
  // searches nothing (short); at most MAX matches are kept (capped).
  // opts.folded: texts already folded (fold(texts[i]), a caller's cache);
  // an entry missing there is folded here.
  function search(texts, q, opts) {
    var ws = terms(q), folded = [], res = { matches: [], fuzzy: false, short: false, capped: false };
    if (!ws.length) return res;
    if (short(q)) { res.short = true; return res; }
    var pre = (opts && opts.folded) || [];
    for (var i = 0; i < texts.length; i++) folded.push(pre[i] || fold(texts[i]));
    function pass(fuzzy) {
      var out = [];
      for (var i = folded.length - 1; i >= 0; i--) {
        var f = folded[i], os = occurrences(f.t, ws, fuzzy);
        for (var j = os.length - 1; j >= 0; j--) {
          if (out.length >= MAX) { res.capped = true; return out; }
          out.push({ i: i, spans: os[j].map(function (s) { return [f.at[s[0]], f.end[s[1] - 1]]; }) });
        }
      }
      return out;
    }
    res.matches = pass(false);
    if (!res.matches.length) { res.matches = pass(true); res.fuzzy = res.matches.length > 0; }
    return res;
  }
  // keepAt is where the match keyed key ({id, el, at}: its bubble's
  // data-msg-id — or, with none, the bubble element — and where in its text
  // it starts) is in ms, or -1. By id first: an agent page's log redraws
  // every bubble as a new element on a refresh, with the same ids.
  function keepAt(ms, key) {
    if (!key) return -1;
    for (var i = 0; i < ms.length; i++) {
      var m = ms[i];
      if (m.spans[0][0] !== key.at) continue;
      if (key.id ? m.id === key.id : m.el === key.el) return i;
    }
    return -1;
  }
  // wait is how long a rerun of the log's changes waits, the first of them
  // seen at since, now now: WAIT after the last change, but never later than
  // MAXWAIT after the first, so a log that keeps changing is still searched.
  function wait(since, now) { return Math.max(0, Math.min(WAIT, since + MAXWAIT - now)); }
  // stepTo is the match to show after a step of d (1 older, -1 newer) from
  // cur among n; typed: the step flushed a search still waiting on typing,
  // which landed on the newest — the step is spent on that, and moves no
  // further.
  function stepTo(cur, d, n, typed) {
    if (typed) return n ? 0 : -1;
    var to = cur + d;
    return to < 0 || to >= n ? cur : to;
  }
  var core = { fold: fold, terms: terms, occurrences: occurrences, search: search, short: short, keepAt: keepAt, wait: wait, stepTo: stepTo,
    GAP: GAP, MAX: MAX, MIN: MIN, WAIT: WAIT, MAXWAIT: MAXWAIT };
  root.musterChatSearchCore = core;
  if (typeof document === 'undefined' || root.muSearch) return;

  // ---- The bar. ----
  var HL = typeof CSS !== 'undefined' && CSS.highlights && typeof Highlight === 'function';
  var reduce = root.matchMedia && matchMedia('(prefers-reduced-motion: reduce)');
  var BLOCK = 'p,li,pre,blockquote,h1,h2,h3,h4,h5,h6,td,th,tr,div,ul,ol,table,details,summary';
  var SKIP = 'button,script,style,[aria-hidden="true"]';
  var st = { bar: null, opener: null, ms: [], cur: -1, key: null, timer: 0, since: 0, keep: true, watch: null, flash: null, capped: false, short: false };
  // The folded text of each bubble (and index prompt) last searched, by its
  // data-msg-id (or id) — else by the element — so a rerun folds only what
  // changed: an entry is reused while its text is the same.
  var byId = {}, byEl = typeof WeakMap === 'function' ? new WeakMap() : null;
  function idOf(el) { return el.getAttribute('data-msg-id') || el.id || ''; }
  function folded(key, el, text) {
    var c = key ? byId[key] : (byEl && byEl.get(el));
    if (c && c.len === text.length && c.text === text) return c.f;
    c = { len: text.length, text: text, f: core.fold(text) };
    if (key) byId[key] = c; else if (byEl) byEl.set(el, c);
    return c.f;
  }

  function part(bar, n) { return bar.querySelector('[data-chat-search-part="' + n + '"]'); }
  function logOf(bar) { return document.getElementById(bar.getAttribute('data-chat-search-log') || ''); }
  function live() { return !!(st.bar && st.bar.isConnected && !st.bar.hidden); }

  // textOf is a bubble's text and its text nodes (each with where it starts);
  // a line break stands between two blocks.
  function textOf(el) {
    var w = document.createTreeWalker(el, NodeFilter.SHOW_TEXT, null), n, text = '', nodes = [], last;
    while ((n = w.nextNode())) {
      var p = n.parentElement, s = p && p.closest(SKIP);
      if (s && el.contains(s)) continue;
      var b = p && p !== el ? p.closest(BLOCK) : el;
      if (nodes.length && b !== last) text += '\n';
      last = b;
      nodes.push({ n: n, at: text.length });
      text += n.nodeValue;
    }
    return { text: text, nodes: nodes };
  }
  function point(nodes, off, isEnd) {
    var pick = nodes[0];
    for (var i = 0; i < nodes.length; i++) {
      var x = nodes[i];
      if (isEnd ? x.at < off : x.at <= off) pick = x; else break;
    }
    return { n: pick.n, o: Math.max(0, Math.min(off - pick.at, pick.n.nodeValue.length)) };
  }
  function rangeOf(info, span) {
    if (!info.nodes.length) return null;
    var a = point(info.nodes, span[0], false), b = point(info.nodes, span[1], true), r = document.createRange();
    try { r.setStart(a.n, a.o); r.setEnd(b.n, b.o); } catch (e) { return null; }
    return r;
  }

  function clearMarks() {
    if (HL) { CSS.highlights.delete('chat-search'); CSS.highlights.delete('chat-search-current'); }
    var c = document.querySelectorAll('[data-chat-search-current]');
    for (var i = 0; i < c.length; i++) c[i].removeAttribute('data-chat-search-current');
  }
  function paint() {
    clearMarks();
    var m = st.ms[st.cur];
    if (m) m.el.setAttribute('data-chat-search-current', '');
    if (!HL) return;
    var all = [], now = [];
    st.ms.forEach(function (x, i) {
      x.spans.forEach(function (s) { var r = rangeOf(x.info, s); if (r) (i === st.cur ? now : all).push(r); });
    });
    var h = new Highlight(); all.forEach(function (r) { h.add(r); });
    var c = new Highlight(); now.forEach(function (r) { c.add(r); });
    c.priority = 1;
    CSS.highlights.set('chat-search', h);
    CSS.highlights.set('chat-search-current', c);
  }
  function count() {
    var bar = st.bar, q = part(bar, 'input').value, M = st.ms.length;
    part(bar, 'count').textContent = st.short ? 'Type 2 or more letters' :
      M ? (st.cur + 1) + ' of ' + M + (st.capped ? '+' : '') : (q.trim() ? 'No matches' : '');
    part(bar, 'older').disabled = !(M && st.cur < M - 1);
    part(bar, 'newer').disabled = !(M && st.cur > 0);
  }
  // settled calls fn once el's clamp is no longer opening (data-clamp is not
  // "moving" or "closed"): the clamp's open animation grows the bubble for
  // up to 600ms (bubbleClampScript), so a line centred before then is pushed
  // out of view by the growth. A 1.2s fallback calls it regardless.
  function settled(el, fn) {
    var done = false;
    function now() { var c = el.getAttribute('data-clamp'); return c !== 'moving' && c !== 'closed'; }
    function fire() { if (done) return; done = true; if (mo) mo.disconnect(); fn(); }
    if (now()) { fire(); return; }
    var mo = typeof MutationObserver !== 'undefined' ? new MutationObserver(function () { if (now()) fire(); }) : null;
    if (mo) mo.observe(el, { attributes: true, attributeFilter: ['data-clamp'] });
    setTimeout(fire, 1200);
  }
  // go brings match m into view: its bubble opened first if clamped, then
  // the match's line centred — and centred again once the clamp has finished
  // opening (settled), if m is still the current match.
  function go(m) {
    if (!m) return;
    var opening = !!root.muClamp && m.el.getAttribute('data-clamp') === 'closed';
    if (opening) root.muClamp.expand(m.el, { follow: false });
    var r = rangeOf(m.info, m.spans[0]);
    var target = r && r.startContainer.parentElement && m.el.contains(r.startContainer) ? r.startContainer.parentElement : m.el;
    var how = reduce && reduce.matches ? 'auto' : 'smooth';
    target.scrollIntoView({ block: 'center', behavior: how });
    // 🔴 "Still current" is by KEY (core.keepAt), not by object: opening the
    // clamp changes its Show more/less text, which re-runs the search 200ms
    // later and rebuilds every match object — before the 220ms opening ends.
    // Compared by identity, the re-centre never ran and the match was left
    // below the fold (CI e2e chat-search, the clamp case).
    var key = { id: m.id, el: m.el, at: m.spans[0][0] };
    if (opening) settled(m.el, function () {
      var cur = st.ms[st.cur];
      if (cur && core.keepAt([cur], key) === 0 && target.isConnected) target.scrollIntoView({ block: 'center', behavior: 'auto' });
    });
    if (!HL) {
      if (st.flash) st.flash.removeAttribute('data-flash');
      m.el.removeAttribute('data-flash');
      void m.el.offsetWidth;
      m.el.setAttribute('data-flash', '');
      st.flash = m.el;
      setTimeout(function () { m.el.removeAttribute('data-flash'); }, 1600);
    }
  }
  function show(i, scroll) {
    st.cur = i;
    var m = st.ms[i];
    st.key = m ? { id: m.id, el: m.el, at: m.spans[0][0] } : null;
    paint();
    count();
    if (scroll) go(m);
  }
  // step moves d (1 older, -1 newer). A search still waiting on typing is
  // run first, and lands on the newest: that is this step (stepTo).
  function step(d) {
    var typed = false;
    if (st.timer) { clearTimeout(st.timer); st.timer = 0; typed = !st.keep; run(st.keep); }
    var n = core.stepTo(st.cur, d, st.ms.length, typed);
    if (n !== st.cur) show(n, true);
  }

  // earlierList draws the index's prompts that match but are not on the page.
  function earlierList(items) {
    var bar = st.bar, box = part(bar, 'earlier'), list = part(bar, 'earlier-list');
    list.textContent = '';
    box.hidden = items.length === 0;
    part(bar, 'earlier-count').textContent = items.length ? items.length + (items.length === 1 ? ' earlier message matches' : ' earlier messages match') : '';
    items.forEach(function (it) {
      var li = document.createElement('li');
      li.setAttribute('data-chat-search-unloaded', it.id || '');
      li.className = 'flex flex-col gap-0.5 py-1 text-sm text-fg2';
      var mark = document.createElement('span');
      mark.className = 'text-[11px] font-medium uppercase tracking-wide text-muted';
      mark.setAttribute('data-chat-index-mark', '');
      mark.textContent = 'earlier \u2014 not loaded';
      var t = document.createElement('span');
      t.className = 'whitespace-pre-wrap [overflow-wrap:anywhere]';
      t.textContent = it.text || '';
      li.appendChild(mark); li.appendChild(t);
      list.appendChild(li);
    });
  }

  // run searches again; keep: hold the current match (and do not scroll).
  function run(keep) {
    st.timer = 0;
    st.keep = true;
    if (!live()) return;
    var bar = st.bar, q = part(bar, 'input').value, log = logOf(bar);
    var bs = log ? Array.prototype.slice.call(log.querySelectorAll('[data-bubble]')) : [];
    var infos = bs.map(textOf);
    var idx = root.muMirrorIndex, earlier = [];
    if (idx && idx.items) idx.items.forEach(function (it) {
      var el = it.id ? document.getElementById(it.id) : null;
      if (!(el && log && log.contains(el))) earlier.push(it);
    });
    var E = earlier.length, ids = bs.map(idOf);
    var texts = earlier.map(function (it) { return it.text || ''; }).concat(infos.map(function (x) { return x.text; }));
    var pre = texts.map(function (t, i) { return i < E ? folded('index:' + (earlier[i].id || i), null, t) : folded(ids[i - E], bs[i - E], t); });
    var res = core.search(texts, q, { folded: pre });
    var ms = [], gone = [], seen = {};
    res.matches.forEach(function (m) {
      if (m.i < E) { if (!seen[m.i]) { seen[m.i] = true; gone.push(earlier[m.i]); } return; }
      ms.push({ el: bs[m.i - E], id: ids[m.i - E], info: infos[m.i - E], spans: m.spans });
    });
    st.ms = ms;
    st.capped = res.capped;
    st.short = res.short;
    part(bar, 'page-only').hidden = !!idx || !q.trim();
    earlierList(gone);
    var at = keep ? core.keepAt(ms, st.key) : -1;
    if (at >= 0) { show(at, false); return; }
    show(ms.length ? 0 : -1, !keep);
  }
  // schedule runs the search WAIT after the last call; a rerun the log's
  // changes asked for (keep) waits no longer than MAXWAIT after the first of
  // them (core.wait), so a reply streaming faster than WAIT is still searched.
  function schedule(keep) {
    var now = Date.now();
    if (!st.timer) st.since = now;
    st.keep = st.keep && keep;
    if (st.timer) clearTimeout(st.timer);
    st.timer = setTimeout(function () { run(st.keep); }, st.keep ? core.wait(st.since, now) : core.WAIT);
  }

  function open(bar, opener) {
    if (live() && st.bar !== bar) close({ focus: false });
    st.bar = bar; st.opener = opener || document.querySelector('[data-chat-search-open][aria-controls="' + bar.id + '"]');
    bar.hidden = false;
    if (st.opener) st.opener.setAttribute('aria-expanded', 'true');
    var log = logOf(bar);
    if (st.watch) st.watch.disconnect();
    st.watch = null;
    if (log && typeof MutationObserver !== 'undefined') {
      st.watch = new MutationObserver(function () { if (live() && part(st.bar, 'input').value.trim()) schedule(true); });
      st.watch.observe(log, { childList: true, subtree: true, characterData: true });
    }
    var input = part(bar, 'input');
    try { input.focus({ preventScroll: true }); input.select(); } catch (e) {}
    if (input.value.trim()) run(false);
  }
  function close(opts) {
    var bar = st.bar, opener = st.opener;
    if (st.timer) clearTimeout(st.timer);
    if (st.watch) st.watch.disconnect();
    st.timer = 0; st.watch = null; st.ms = []; st.cur = -1; st.key = null; st.keep = true; st.capped = false; st.short = false;
    clearMarks();
    if (st.flash) { st.flash.removeAttribute('data-flash'); st.flash = null; }
    if (bar) {
      bar.hidden = true;
      part(bar, 'input').value = '';
      part(bar, 'count').textContent = '';
      part(bar, 'page-only').hidden = true;
      earlierList([]);
    }
    st.bar = null; st.opener = null;
    if (bar && opener) {
      opener.setAttribute('aria-expanded', 'false');
      if (opts && opts.focus === false) return;
      var f = root.__musterFocusBack ? root.__musterFocusBack(opener) : opener;
      try { if (f) f.focus({ preventScroll: true }); } catch (e) {}
    }
  }

  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var o = t.closest('[data-chat-search-open]');
    if (o) {
      var bar = document.getElementById(o.getAttribute('aria-controls') || '');
      if (!bar) return;
      if (live() && st.bar === bar) { var i = part(bar, 'input'); try { i.focus(); i.select(); } catch (err) {} }
      else open(bar, o);
      return;
    }
    if (!st.bar || !st.bar.contains(t)) return;
    var s = t.closest('[data-chat-search-step]');
    if (s) { step(s.getAttribute('data-chat-search-step') === 'older' ? 1 : -1); return; }
    if (t.closest('[data-chat-search-close]')) close();
  });
  document.addEventListener('input', function (e) {
    var t = e.target;
    if (t && t.matches && t.matches('[data-chat-search-part="input"]') && st.bar && st.bar.contains(t)) schedule(false);
  });
  document.addEventListener('keydown', function (e) {
    if (!live() || !st.bar.contains(e.target)) return;
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); close(); return; }
    if (e.key === 'Enter' && e.target.matches('[data-chat-search-part="input"]')) {
      e.preventDefault();
      step(e.shiftKey ? -1 : 1);
    }
  });
  // The host's index arrived (or a Reset dropped it) while the bar is open.
  document.addEventListener('muster:chat-index', function () { if (live()) schedule(true); });
  // A boosted navigation replaced the bar: what it held is gone.
  document.addEventListener('htmx:afterSettle', function () { if (st.bar && !st.bar.isConnected) close({ focus: false }); });

  root.muSearch = { open: open, close: close, core: core };
})();
`)
