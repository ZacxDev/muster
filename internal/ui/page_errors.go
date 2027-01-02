package ui

import (
	g "maragu.dev/gomponents"
)

// pageErrorsSrc is the page's uncaught-error reporter, a STATIC script
// (static_script.go): every uncaught error and unhandled rejection on one of
// muster's own pages is posted, same-origin, to the error log's door
// (internal/api's BrowserErrorsPath, POST /telemetry/errors; docs/errors.md),
// whether or not Faro is configured. It never leaves the server: the error
// log is this install's own.
//
// 🔴 THE ERROR'S OWN TEXT, NOTHING ELSE: its message and the script it was
// thrown from (the server keeps only a /static/ path of it). No page URL —
// muster's name a session or a window — no stack, no rejected value that is
// not an Error (that could be anything: a response, a message). At most five
// reports per page load, each message once; the server redacts and rate
// limits what it takes.
var pageErrorsSrc = staticJS("page-errors", pageErrorsJS)

const pageErrorsJS = `
(function () {
  if (window.__musterPageErrors) return;
  window.__musterPageErrors = true;
  var sent = 0, seen = {};
  function post(kind, message, script) {
    message = String(message || '').slice(0, 500);
    if (!message || sent >= 5 || seen[kind + message]) return;
    seen[kind + message] = true;
    sent++;
    try {
      fetch('/telemetry/errors', { method: 'POST', credentials: 'same-origin', keepalive: true,
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ kind: kind, message: message, script: String(script || '').split('?')[0] }) }).catch(function () {});
    } catch (e) {}
  }
  window.addEventListener('error', function (e) {
    var err = e.error;
    post('error', err instanceof Error ? (err.name + ': ' + err.message) : e.message, e.filename);
  });
  window.addEventListener('unhandledrejection', function (e) {
    var r = e && e.reason;
    if (r instanceof Error) post('rejection', r.name + ': ' + r.message, '');
    else post('rejection', 'a promise was rejected with something that is not an Error', '');
  });
})();
`

// pageErrorsHead is the reporter's tag for a page head.
func pageErrorsHead() g.Node { return staticScript(pageErrorsSrc) }
