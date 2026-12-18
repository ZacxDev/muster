package ui

import (
	"html"
	"strconv"
	"time"
)

// A TIME AS HOW LONG AGO (the Pages list's rows and the page switcher only;
// every other screen keeps PlainWhen's day words). "Updated just now",
// "Updated 5 min ago", "Updated 3 h ago", "Updated 2 days ago", and past
// RelativeWhenDays the day words again: "Updated on Nov 11".
//
// The operator rule still holds (no timestamp in the top layer): the words are
// relative, and the exact date and time is only in the hover (title), which
// the script writes in the reader's own zone. On a touch screen, where nothing
// hovers, a press and hold on the words shows the same exact time.
//
// The server knows neither the reader's zone nor the moment the reader reads,
// so, as PlainWhenHTML, it writes a fallback (the words against its own now)
// and the instant in milliseconds; relativeWhenJS redraws the words against
// the reader's clock as the document (or an htmx swap, or the switcher's
// fetch) loads, and again every relativeWhenRefreshMS while it is open.

// RelativeWhenDays is how many days back a time is told as "N days ago";
// from then on it is the day itself ("on Nov 11").
const RelativeWhenDays = 7

// relativeWhenRefreshMS is how often the script redraws the words.
const relativeWhenRefreshMS = 60000

// RelativeWhen is t against now in words: "just now" (under a minute, or a
// t after now: a clock a little ahead), "5 min ago" (under an hour), "3 h ago"
// (under a day), "1 day ago" / "2 days ago" (under RelativeWhenDays days),
// then PlainWhen's day ("on Nov 11", "on Nov 11, 2025": in UTC on the
// server; the script redraws it in the reader's zone).
func RelativeWhen(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + " min ago"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + " h ago"
	case d < RelativeWhenDays*24*time.Hour:
		n := int(d / (24 * time.Hour))
		if n == 1 {
			return "1 day ago"
		}
		return strconv.Itoa(n) + " days ago"
	}
	// Past a week the day: "on Nov 11". PlainWhen's "today" and "yesterday"
	// cannot be reached from here (a week has passed).
	return PlainWhen(t, now)
}

// RelativeWhenHTML is t as RelativeWhen's words after prefix ("Updated "), as
// a <time> relativeWhenJS redraws: its datetime is the exact time (never
// drawn), data-rel-when the same instant in Unix milliseconds, its text the
// server's fallback. The script gives it its title (the exact date and time in
// the reader's zone): the server, knowing no zone, writes none.
func RelativeWhenHTML(prefix string, t, now time.Time) string {
	return `<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-rel-when="` + strconv.FormatInt(t.UnixMilli(), 10) +
		`" data-rel-when-prefix="` + html.EscapeString(prefix) + `">` + html.EscapeString(prefix+RelativeWhen(t, now)) + `</time>`
}

// RelativeUntil is a time still to come, t, against now in words — the
// mirror of RelativeWhen: "in under a minute", "in 5 min", "in 3 h", "in 1
// day" / "in 2 days" (under RelativeWhenDays days), then PlainWhen's day ("on
// Nov 11"). A t at or before now is "now" (a fire that is due).
func RelativeUntil(t, now time.Time) string {
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "now"
	case d < time.Minute:
		return "in under a minute"
	case d < time.Hour:
		return "in " + strconv.Itoa(int(d/time.Minute)) + " min"
	case d < 24*time.Hour:
		return "in " + strconv.Itoa(int(d/time.Hour)) + " h"
	case d < RelativeWhenDays*24*time.Hour:
		n := int(d / (24 * time.Hour))
		if n == 1 {
			return "in 1 day"
		}
		return "in " + strconv.Itoa(n) + " days"
	}
	return PlainWhen(t, now)
}

// RelativeUntilHTML is a time still to come, t, as RelativeUntil's words, in
// a <time> relativeWhenJS redraws against the reader's clock as it nears
// ("in 3 h", then "in 59 min", then "now"): its datetime the exact time,
// data-rel-until the same instant in Unix milliseconds, its text the server's
// fallback. Never a server-frozen string.
func RelativeUntilHTML(t, now time.Time) string {
	return `<time datetime="` + t.UTC().Format(time.RFC3339) + `" data-rel-until="` + strconv.FormatInt(t.UnixMilli(), 10) + `">` +
		html.EscapeString(RelativeUntil(t, now)) + `</time>`
}

// RelativeWhenScript is relativeWhenJS, for a document that does not load the
// app's script (the page view's shell: its switcher's times).
func RelativeWhenScript() string { return relativeWhenJS }

// relativeWhenJS redraws every <time data-rel-when> with RelativeWhen's words
// against the reader's clock (the day past RelativeWhenDays in the reader's
// zone), and its title as the exact date and time there; on load, on an htmx
// swap, when window.__musterRelWhen() is called (the switcher, after it fills
// its list), and every relativeWhenRefreshMS. A press and hold on one with a
// finger shows its title in a small bubble (and the tap that ends the hold
// does not also open the row it is in).
var relativeWhenJS = `
  (function () {
    if (window.__musterRelWhen) { window.__musterRelWhen(); return; }
    var DAYS = ` + strconv.Itoa(RelativeWhenDays) + `;
    var words = function (ms, now) {
      var d = now - ms;
      if (d < 60000) return 'just now';
      if (d < 3600000) return Math.floor(d / 60000) + ' min ago';
      if (d < 86400000) return Math.floor(d / 3600000) + ' h ago';
      if (d < DAYS * 86400000) { var n = Math.floor(d / 86400000); return n === 1 ? '1 day ago' : n + ' days ago'; }
      var t = new Date(ms), y = new Date(now);
      if (t.getFullYear() === y.getFullYear()) return 'on ' + t.toLocaleDateString([], { month: 'short', day: 'numeric' });
      return 'on ' + t.toLocaleDateString([], { month: 'short', day: 'numeric', year: 'numeric' });
    };
    // RelativeUntil's words: a time still to come.
    var until = function (ms, now) {
      var d = ms - now;
      if (d <= 0) return 'now';
      if (d < 60000) return 'in under a minute';
      if (d < 3600000) return 'in ' + Math.floor(d / 60000) + ' min';
      if (d < 86400000) return 'in ' + Math.floor(d / 3600000) + ' h';
      if (d < DAYS * 86400000) { var n = Math.floor(d / 86400000); return n === 1 ? 'in 1 day' : 'in ' + n + ' days'; }
      var t = new Date(ms), y = new Date(now);
      if (t.getFullYear() === y.getFullYear()) return 'on ' + t.toLocaleDateString([], { month: 'short', day: 'numeric' });
      return 'on ' + t.toLocaleDateString([], { month: 'short', day: 'numeric', year: 'numeric' });
    };
    var draw = function () {
      var us = document.querySelectorAll('time[data-rel-until]');
      for (var j = 0; j < us.length; j++) {
        try {
          var um = parseInt(us[j].getAttribute('data-rel-until'), 10);
          if (!um) continue;
          us[j].textContent = until(um, Date.now());
          us[j].title = new Date(um).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
        } catch (e) {}
      }
      var ts = document.querySelectorAll('time[data-rel-when]');
      var now = Date.now();
      for (var i = 0; i < ts.length; i++) {
        try {
          var ms = parseInt(ts[i].getAttribute('data-rel-when'), 10);
          if (!ms) continue;
          ts[i].textContent = (ts[i].getAttribute('data-rel-when-prefix') || '') + words(ms, now);
          ts[i].title = new Date(ms).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
        } catch (e) {}
      }
    };
    window.__musterRelWhen = draw;
    if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', draw); else draw();
    document.addEventListener('htmx:load', draw);
    setInterval(draw, ` + strconv.Itoa(relativeWhenRefreshMS) + `);
    // THE TOUCH EQUIVALENT OF THE HOVER: a finger held on the words for half
    // a second shows the exact time; the tap that ends the hold opens nothing.
    var hold = 0, held = false, tip = null, x0 = 0, y0 = 0, touched = 0;
    var drop = function () { if (tip) { tip.remove(); tip = null; } };
    var show = function (t) {
      drop();
      tip = document.createElement('div');
      tip.setAttribute('role', 'status');
      tip.setAttribute('data-rel-when-tip', '');
      tip.textContent = t.title;
      var r = t.getBoundingClientRect(), s = tip.style;
      s.position = 'fixed'; s.zIndex = '60'; s.left = Math.max(8, Math.min(r.left, window.innerWidth - 248)) + 'px';
      s.top = Math.max(8, r.top - 40) + 'px'; s.maxWidth = '240px'; s.padding = '6px 10px'; s.borderRadius = '8px';
      s.font = '13px/1.4 system-ui, sans-serif'; s.background = 'rgb(var(--mu-text))'; s.color = 'rgb(var(--mu-bg))';
      s.pointerEvents = 'none';
      document.body.appendChild(tip);
      setTimeout(drop, 3000);
    };
    document.addEventListener('pointerdown', function (e) {
      drop(); held = false; clearTimeout(hold);
      if (e.pointerType !== 'touch') return;
      touched = Date.now();
      var t = e.target && e.target.closest && e.target.closest('time[data-rel-when]');
      if (!t || !t.title) return;
      x0 = e.clientX; y0 = e.clientY;
      hold = setTimeout(function () { held = true; show(t); }, 500);
    }, true);
    document.addEventListener('pointermove', function (e) {
      if (Math.abs(e.clientX - x0) > 10 || Math.abs(e.clientY - y0) > 10) clearTimeout(hold);
    }, true);
    document.addEventListener('pointerup', function () { clearTimeout(hold); }, true);
    document.addEventListener('pointercancel', function () { clearTimeout(hold); }, true);
    document.addEventListener('contextmenu', function (e) {
      if (Date.now() - touched < 1500 && e.target && e.target.closest && e.target.closest('time[data-rel-when]')) e.preventDefault();
    }, true);
    document.addEventListener('click', function (e) {
      if (held) { held = false; e.preventDefault(); e.stopPropagation(); }
    }, true);
  })();
`
