
(function () {
  var pageOffs = [];
  function pageOn(t, type, fn, opts) {
    t.addEventListener(type, fn, opts);
    pageOffs.push(function () { t.removeEventListener(type, fn, opts); });
    if (t === window && type === 'pagehide') pageOffs.push(function () { fn.call(window, { type: 'pagehide', persisted: false }); });
  }
  function pageEvery(fn, ms) { var id = setInterval(fn, ms); pageOffs.push(function () { clearInterval(id); }); return id; }
  function pageLater(fn, ms) { var id = setTimeout(fn, ms); pageOffs.push(function () { clearTimeout(id); }); return id; }
  function pageClose(o) { pageOffs.push(function () { try { o.close(); } catch (e) {} }); return o; }
  function pageLeave(fn) { pageOffs.push(fn); }
  document.addEventListener('muster:page-leave', function pageLeft() {
    document.removeEventListener('muster:page-leave', pageLeft);
    var fs = pageOffs;
    pageOffs = [];
    for (var i = fs.length - 1; i >= 0; i--) { try { fs[i](); } catch (e) {} }
  });
  var compose = document.getElementById('mv-compose');
  var form = document.getElementById('mv-form');
  var input = document.getElementById('mv-input');
  var sw = document.getElementById('mv-to');
  var cb = document.getElementById('mv-to-chief');
  var chiefSend = document.getElementById('mv-send-chief');
  var log = document.getElementById('mv-chief-log');
  if (!compose || !form || !input || !sw || !cb || !chiefSend || !log) return;
  // A press on the switch, like one on Send, keeps the box's focus (and a
  // phone's keyboard up).
  (function (b) {
    if (b) b.addEventListener('mousedown', function (e) { if (e.button === 0) e.preventDefault(); });
  })(chiefSend);
  (function (b) {
    if (b) b.addEventListener('mousedown', function (e) { if (e.button === 0) e.preventDefault(); });
  })(cb);
  var agentAction = form.getAttribute('action');
  var chiefAction = chiefSend.getAttribute('formaction');
  var agentSend = document.getElementById('mv-send');
  var off = input.hasAttribute('data-agent-off');
  var agentPlaceholder = input.getAttribute('placeholder') || '';
  var agentAria = input.getAttribute('aria-label') || '';
  var key = cb.getAttribute('data-mode-key');
  function load() {
    try { return key && localStorage.getItem(key) === "chief"; } catch (e) { return false; }
  }
  function save(chief) {
    try { if (key) { if (chief) localStorage.setItem(key, "chief"); else localStorage.removeItem(key); } } catch (e) {}
  }
  var version = '', timer = null;
  // The ONE /events stream of the view (viewStreamScript), shared with the
  // succession region.
  var vs = window.musterViewStream;
  if (vs) { vs.on('chat.reply', refresh); vs.on('open', refresh); }
  function refresh() {
    if (!cb.checked || typeof fetch !== 'function') return;
    var h = { 'X-Requested-With': 'XMLHttpRequest' };
    if (version) h["Muster-Chat-Log-Version"] = version;
    fetch(log.getAttribute('data-src'), { credentials: 'same-origin', headers: h }).then(function (r) {
      if (r.status === 204 || !r.ok) return null;
      version = r.headers.get("Muster-Chat-Log-Version") || '';
      return r.text();
    }).then(function (html) {
      if (html === null || html === undefined) return;
      log.innerHTML = html;
      // A question card the strip drew (the chief's ask_owner card, an inline
      // ask card) carries a mic on its box: show it, as every surface a script
      // fills does (dictate.go DictateRevealEvent).
      try { log.dispatchEvent(new Event('muster:dictate-reveal', { bubbles: true })); } catch (e) {}
      log.scrollTop = log.scrollHeight;
      if (window.musterPinMeasure) window.musterPinMeasure();
    }).catch(function () {});
  }
  function listen(on) {
    if (vs) vs.want('chief', on);
    if (on && !timer) timer = pageEvery(refresh, 20000);
    if (!on && timer) { clearInterval(timer); timer = null; }
  }
  function apply() {
    var chief = cb.checked;
    form.setAttribute('action', chief ? chiefAction : agentAction);
    input.setAttribute('placeholder', chief ? "Ask the chief about this session…" : agentPlaceholder);
    input.setAttribute('aria-label', chief ? "Ask your chief about this session" : agentAria);
    // 🔴 A DISABLED AGENT COMPOSER STAYS DISABLED FOR THE AGENT: its box is
    // drawn enabled for the chief mode's sake (see the file's header), and
    // only the chief's mode leaves it enabled (the server refuses a pane send
    // anyway).
    if (off) {
      input.disabled = !chief;
      if (agentSend) agentSend.disabled = true;
    }
    listen(chief);
    if (chief) refresh();
    if (window.musterPinMeasure) window.musterPinMeasure();
  }
  // THE CHIEF'S QUESTION CARD IN THE STRIP (owner_ask.go): the one wiring the
  // chief's chat uses (ownerAskWireJS), bound on the strip. Its answer is NOT
  // a line typed to the chief: this door answers none of the chief's asks
  // (internal/api handleViewChief). A STORED open card carries its ask's
  // answer route, drawn by the server (OwnerAskAnswerPathAttr): the answer is
  // posted there, as the Attention view's card posts it — the picks as option,
  // the "Other" text as the answer (or, beside picks, the note); the strip is
  // then read again and draws it answered. A stored card with no route sends
  // nothing and says to answer it in the chief's chat. A card bound to no ask
  // (a refused raise) is answered as the chief's chat answers it: a line to
  // the chief, here through this view's chief door.
  function cardSay(card, words) {
    var e = card.querySelector('[data-owner-ask-error]');
    if (!e) { e = document.createElement('p'); e.setAttribute('role', 'alert'); e.setAttribute('data-owner-ask-error', ''); e.className = 'break-words text-xs text-st-error-fg'; card.appendChild(e); }
    e.textContent = words;
  }
  function cardBack(card, words) {
    card.setAttribute('data-owner-ask-state', "waiting");
    card.querySelectorAll('button, input, textarea').forEach(function (el) { el.disabled = false; });
    cardSay(card, words);
  }
  function cardPost(card, url, body, headers, done, again) {
    if (typeof fetch !== 'function') { cardBack(card, 'That answer was not sent. Answer it in your chief’s chat.'); return; }
    fetch(url, { method: 'POST', credentials: 'same-origin', headers: headers, body: body.toString() }).then(function (r) {
      return r.text().then(function (t) {
        if (r.ok) { done(); return; }
        // A stale sign-in: the page's "Confirm it's you", then once again.
        var su = window.musterStepUp;
        if (r.status === 403 && r.headers.get('X-Muster-Step-Up') && su && !again) {
          su.stale();
          su.ask('', function () { cardPost(card, url, body, headers, done, true); }, function () { cardBack(card, ''); });
          return;
        }
        // The route's refusal is HTML (asksCardFailed) and the strip's one HTML
        // sink is its fetched body, so its words are not shown here: the
        // card says it was not sent and where else to answer.
        cardBack(card, "That answer was not sent. Answer it in your chief's chat.");
      });
    }).catch(function () { cardBack(card, 'That answer was not sent: no connection. Try again.'); });
  }
  (function (log, send) {
  if (!log) return;
  log.__ownerAskSend = send;
  if (log.__ownerAskBound) return;
  log.__ownerAskBound = true;
  function answer(card, picks, typed) {
    picks = picks.map(function (p) { return String(p || '').trim(); }).filter(Boolean);
    typed = String(typed || '').trim();
    var text = (typed ? picks.concat([typed]) : picks).join("; ");
    if (!text || !card || card.getAttribute('data-owner-ask-state') !== 'waiting') return;
    card.setAttribute('data-owner-ask-state', 'sending');
    card.querySelectorAll('button, input, textarea').forEach(function (el) { el.disabled = true; });
    log.__ownerAskSend(card, { text: text, picks: picks, typed: typed, ask: Number(card.getAttribute('data-owner-ask-id')) || 0 });
  }
  log.addEventListener('click', function (e) {
    var b = e.target && e.target.closest ? e.target.closest('[data-owner-ask-pick]') : null;
    if (!b || !log.contains(b)) return;
    e.preventDefault();
    answer(b.closest('[data-owner-ask]'), [b.getAttribute('data-owner-ask-pick')], '');
  });
  log.addEventListener('submit', function (e) {
    var f = e.target && e.target.closest ? e.target.closest('[data-owner-ask-form]') : null;
    if (!f) return;
    e.preventDefault();
    var picks = [], other = f.querySelector('[data-owner-ask-other]');
    f.querySelectorAll('[data-owner-ask-check]:checked').forEach(function (c) { picks.push(c.value); });
    answer(f.closest('[data-owner-ask]'), picks, other ? other.value : '');
  });
  log.addEventListener('keydown', function (e) {
    var t = e.target;
    if (!t || !t.hasAttribute || !t.hasAttribute('data-owner-ask-other')) return;
    if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) {
      e.preventDefault();
      if (t.form && t.form.requestSubmit) t.form.requestSubmit(); else if (t.form) t.form.dispatchEvent(new Event('submit', { cancelable: true, bubbles: true }));
    }
  });
})(log, function (card, a) {
    var body = new URLSearchParams();
    // The answer route the SERVER drew on the card (OwnerCardState.AnswerPath):
    // never composed here.
    var route = card.getAttribute('data-owner-ask-answer-path');
    if (route) {
      a.picks.forEach(function (p) { body.append('option', p); });
      if (a.typed) body.append(a.picks.length ? 'note' : 'answer', a.typed);
      cardPost(card, route, body,
        { 'Content-Type': 'application/x-www-form-urlencoded', 'HX-Request': 'true', 'X-Muster-Asks-Card': '1' },
        function () { version = ''; refresh(); });
      return;
    }
    // 🔴 A STORED card with no route (its ask could not be read for this
    // draw) is NOT sent as a line: a line settles no ask, so the owner would
    // answer it twice. It says where to answer instead and sends nothing.
    if (a.ask > 0) { cardBack(card, "This question can't be answered here right now: answer it in your chief's chat."); return; }
    form.querySelectorAll('input[type=hidden]').forEach(function (h) {
      if (h.name === 'host' || h.name === 'session' || h.name === 'window') body.append(h.name, h.value);
    });
    body.append('text', a.text);
    cardPost(card, chiefAction, body, { 'Content-Type': 'application/x-www-form-urlencoded', 'X-Requested-With': 'XMLHttpRequest' },
      function () { version = ''; refresh(); });
  });
  cb.addEventListener('change', function () { save(cb.checked); apply(); });
  // The composer says a line went to the chief (composer_pending.go): its
  // "working…" is drawn by the server as soon as the turn is counted.
  pageOn(document, 'mv-chief-sent', refresh);
  pageOn(document, 'visibilitychange', function () { if (!document.hidden) refresh(); });
  cb.checked = !!load();
  apply();
})();
