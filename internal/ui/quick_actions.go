package ui

import g "maragu.dev/gomponents"

// quickActionsScript is THE quick-action fill handler (QuickActions): one
// static script, carried by every shell document through appScripts — the
// tabs shell (Page), the nav documents (NavDocument: an officer's page, whose
// Chat tab draws its starter prompts as quick actions) and the rest.
//
// 🔴 WHY IT IS NOT THE CHIEF PANEL'S. The handler used to live in
// chiefPanelScript, which only the tabs shell (Page) loads; an officer's page
// is a nav document, so its starters rendered, said "Tapping one fills the
// box below", and a tap did nothing at all. A block that renders on a page
// must have its handler on that page; appScripts is the one group every
// document carries, so that is where it lives.
//
// It is also the one fill (window.musterFillInput): the chief panel's
// "Ask the chief about this" prefill puts its text in the box through it.
func quickActionsScript() g.Node { return staticScript(quickActionsScriptSrc) }

// quickActionsScriptSrc is quickActionsScript's code, /static/js/quick-actions.js.
var quickActionsScriptSrc = staticJS("quick-actions", `
(function () {
  // fillInput puts text in the box target names (an element id; '' or null:
  // the chief's #chat-input) and focuses it — 🔴 NEVER SENDING, AND NEVER
  // DESTROYING A DRAFT: a non-empty box is kept and text goes after it on a
  // line of its own (a whitespace-only box counts as empty). The quick actions
  // and the chief panel's prefill both fill a box through here; the box's own
  // form stays the only way a message leaves.
  function fillInput(text, target) {
    var input = document.getElementById(target || 'chat-input');
    if (!input) return false;
    var draft = input.value || '';
    // The newline is safe in these controls: each box is a <textarea> whose
    // Enter-to-send lives on a keydown handler, so text CONTAINING a newline
    // sends nothing by itself.
    input.value = draft.trim() === '' ? text : draft.replace(/\s+$/, '') + '\n' + text;
    // An 'input' event so the box's listeners see the change — the composer's
    // autosize fallback (composer_fit.go) and the draft keeper among them. A
    // value assigned by script fires nothing on its own.
    try { input.dispatchEvent(new Event('input', { bubbles: true })); } catch (err) {}
    input.focus();
    // Caret at the end, so a follow-on keystroke appends rather than replacing
    // a fully-selected value.
    try { input.setSelectionRange(input.value.length, input.value.length); } catch (err) {}
    return true;
  }
  window.musterFillInput = fillInput;

  // Bound ONCE per window, on document: a boosted navigation re-runs this
  // script, and a listener on document outlives every body swap.
  if (window.__musterQuickActionsInit) return;
  window.__musterQuickActionsInit = true;

  // 🔴 THE CLICK HANDLER OBSERVES AND DOES NOT SWALLOW. It returns at once for
  // anything that is not a quick action and suppresses no default and no
  // propagation for anything — a quick action is type=button, so there is
  // nothing to suppress, and the page's other delegated listeners (the chief
  // panel's, a summary's toggle) still see every click.
  // 🔴 A QUICK ACTION FILLS AND FOCUSES; IT DOES NOT SEND. The reason fill was
  // chosen over send is that a stray tap on a phone must not cost the person
  // something they cannot undo — and an unconditional write to the box would
  // cost them their draft, the same harm in a different currency. So a draft
  // is KEPT and the prompt appended on its own line (fillInput).
  document.addEventListener('click', function (e) {
    var t = e.target;
    if (!t || !t.closest) return;
    var qa = t.closest('[` + QuickActionAttr + `]');
    if (!qa) return;
    fillInput(qa.getAttribute('` + QuickActionAttr + `') || '', qa.getAttribute('` + QuickActionTargetAttr + `'));
  });
})();
`)
