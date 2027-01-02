
(function () {
  var MON = 'Jan Feb Mar Apr May Jun Jul Aug Sep Oct Nov Dec'.split(' ');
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
  var SEL = 'time[data-chat-time]';
  function one(el, now) {
    var ms = at(el.getAttribute('datetime')), text = label(ms, now);
    if (!text) { el.hidden = true; if (el.textContent) el.textContent = ''; el.removeAttribute('title'); return; }
    // Tapped (a touch screen has no hover): the date and time in words.
    if (el.hasAttribute('data-chat-time-abs')) text = title(ms);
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
    t.setAttribute('data-chat-time', '');
    t.setAttribute('datetime', new Date(ms).toISOString());
    t.className = role === 'user' ? '-mt-2 w-[12ch] shrink-0 overflow-visible whitespace-nowrap px-1 text-[11px] leading-4 tabular-nums text-muted [&[data-chat-time-abs]]:w-auto self-end text-right' : '-mt-2 w-[12ch] shrink-0 overflow-visible whitespace-nowrap px-1 text-[11px] leading-4 tabular-nums text-muted [&[data-chat-time-abs]]:w-auto self-start text-left';
    one(t, Date.now());
    return t;
  }
  var timer = null;
  function start() { if (!timer) timer = setInterval(function () { paint(document); }, 30000); }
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
    t.toggleAttribute('data-chat-time-abs');
    one(t, Date.now());
  });
  window.musterChatTime = { paint: paint, el: el };
  paint(document);
  if (!document.hidden) start();
})();
