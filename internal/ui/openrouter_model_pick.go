package ui

import (
	"fmt"
	"strconv"
	"strings"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// THE OPENROUTER MODEL PICK: any OpenRouter model, found by a fuzzy search of
// OpenRouter's catalogue (the operator's decision), in every place a chief
// session's model is picked on the opencode runtime — New session, Continue in
// a new session (runtimeModelForms) and the sessions dropdown's "+" menu
// (chiefNewChatChip).
//
// The field is a text input named `model`: what it holds is what is posted,
// and the server accepts it only as an exact catalogue id, or a case or name
// variant of exactly one model (internal/api ResolveChiefSessionModel), so a
// typed id works without script. Typing asks the server for the top matches
// (OpenRouterModelsOptionsPath, htmx), drawn as buttons under the field; a tap
// on one puts its id in the field (openRouterPickScript).
//
// 🔴 BEFORE ANYTHING IS TYPED, THE RECENT MODELS (an operator ask): the field
// asks with its empty value when it is focused, when it is emptied, and when
// the "+" menu it sits in opens, and the server answers the models the chief's
// sessions were opened on, most recently used first, under "Recent"
// (OpenRouterRecentModels) — or nothing, when there are none.

// OpenRouterModelsOptionsPath is the search's HTML answer (internal/api
// handleChiefSessionModelOptions): the same ranking as GET
// /api/chief/openrouter-models, as the buttons below.
const OpenRouterModelsOptionsPath = "/api/chief/openrouter-models/options"

// The pick's data attributes: what both test tiers read.
const (
	// openRouterSearchAttr marks the model field; openRouterResultsAttr the
	// matches' container; OpenRouterPickAttr each match, valued with the id
	// it puts in the field.
	openRouterSearchAttr  = "data-openrouter-model-search"
	openRouterResultsAttr = "data-openrouter-model-results"
	OpenRouterPickAttr    = "data-openrouter-model-pick"
)

// OpenRouterRuntime is the session runtime the pick is for (agents
// SessionRuntimeOpencode).
const OpenRouterRuntime = "opencode"

// openRouterModelField is the model field and its matches. id makes the
// results container's id unique in the document (one per form).
func openRouterModelField(id string) g.Node { return openRouterModelFieldWith(id, "") }

// openRouterModelFieldWith is openRouterModelField with value already in the
// field: the "Continue on OpenRouter" card's default (chief_limit.go), which
// the owner may keep or search over. beside, when given, sits on the field's
// own row, ABOVE the matches: the "+" menu's Start, which a list of matches
// under the field would otherwise push out of reach.
func openRouterModelFieldWith(id, value string, beside ...g.Node) g.Node {
	results := "openrouter-models-" + id
	cls := "min-h-[40px] min-w-0 rounded-lg border-0 bg-bg px-2 text-sm text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus disabled:opacity-60"
	if len(beside) > 0 {
		cls += " flex-1"
	}
	var field g.Node = Input(
		Type("text"),
		Name("model"),
		g.If(value != "", Value(value)),
		g.Attr(openRouterSearchAttr, ""),
		// Its search fills the "+" menu it may sit in: the menu stays open.
		g.Attr(MenuKeepOpenAttr, ""),
		g.Attr("required", ""),
		g.Attr("autocomplete", "off"),
		g.Attr("spellcheck", "false"),
		g.Attr("placeholder", "Search OpenRouter models"),
		g.Attr("aria-label", "OpenRouter model"),
		hx("hx-get", OpenRouterModelsOptionsPath),
		// focus and the menu OPENING ask with the field as it is: empty, the
		// recent models; a value, its matches again. The popover's toggle
		// fires on close too, so the filter keeps it to the opening
		// (ToggleEvent.newState): a menu shutting asks nothing.
		hx("hx-trigger", "focus, input changed delay:250ms, toggle[newState=='open'] from:closest [popover]"),
		hx("hx-target", "#"+results),
		hx("hx-swap", "innerHTML"),
		hx("hx-sync", "this:replace"),
		Class(cls),
	)
	if len(beside) > 0 {
		field = Div(Class("flex items-center gap-1.5"), field, g.Group(beside))
	}
	return Div(
		Class("flex min-w-0 flex-1 flex-col gap-1"),
		field,
		Div(ID(results), g.Attr(openRouterResultsAttr, ""), g.Attr("role", "listbox"), Class("flex max-h-56 flex-col gap-0.5 overflow-y-auto")),
		openRouterPickScript(),
	)
}

// OpenRouterModelHit is one match the search draws.
type OpenRouterModelHit struct {
	// ID is the model as it is stored and posted ("openrouter/<catalogue id>").
	ID, Name string
	// ContextLength is its context window, 0 when not known; PromptUSD and
	// CompletionUSD its list price per token as the catalogue writes it.
	ContextLength            int64
	PromptUSD, CompletionUSD string
}

// OpenRouterModelOptions is the search's answer: one button per match, or a
// line saying there is none.
func OpenRouterModelOptions(hits []OpenRouterModelHit, q string) g.Node {
	if len(hits) == 0 {
		if strings.TrimSpace(q) == "" {
			return g.Group{}
		}
		return P(Class("px-2 py-1 text-xs text-muted"), g.Text("No OpenRouter model matches “"+q+"”."))
	}
	return openRouterModelButtons(hits)
}

// OpenRouterRecentModelsLabel is the recent list's heading.
const OpenRouterRecentModelsLabel = "Recent"

// OpenRouterRecentModels is the empty field's answer: hits — the chief's
// recent models, most recently used first — under OpenRouterRecentModelsLabel,
// the same buttons a search draws; nothing when there are none.
func OpenRouterRecentModels(hits []OpenRouterModelHit) g.Node {
	if len(hits) == 0 {
		return g.Group{}
	}
	return Div(
		g.Attr("role", "group"),
		g.Attr("aria-label", "Recent models"),
		g.Attr("data-openrouter-model-recent", ""),
		Class("flex flex-col gap-0.5"),
		Span(g.Attr("aria-hidden", "true"), Class("px-2 pt-1 text-[11px] font-semibold uppercase tracking-wide text-muted"), g.Text(OpenRouterRecentModelsLabel)),
		openRouterModelButtons(hits),
	)
}

// openRouterModelButtons is one button per hit: its name (its id without the
// route prefix when it has none) over its id, list price and context.
func openRouterModelButtons(hits []OpenRouterModelHit) g.Node {
	var out g.Group
	for _, h := range hits {
		id := strings.TrimPrefix(h.ID, OpenRouterModelPrefix)
		meta := id
		if p := perMillion(h.PromptUSD); p != "" {
			meta += " · " + p + " in"
			if c := perMillion(h.CompletionUSD); c != "" {
				meta += ", " + c + " out per M"
			}
		}
		if h.ContextLength > 0 {
			meta += " · " + strconv.FormatInt(h.ContextLength/1000, 10) + "k"
		}
		name := h.Name
		if name == "" {
			name = id
		}
		out = append(out, Button(
			Type("button"),
			g.Attr(OpenRouterPickAttr, h.ID),
			g.Attr("role", "option"),
			Class("press flex min-h-[40px] w-full flex-col items-start rounded-lg px-2 py-1 text-left transition hover:bg-s2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
			Span(Class("text-sm font-medium text-fg"), g.Text(name)),
			Span(Class("text-[11px] text-muted"), g.Text(meta)),
		))
	}
	return out
}

// OpenRouterModelUnavailable is the search's answer when the catalogue
// cannot be read: the reason, in the matches' place.
func OpenRouterModelUnavailable(why string) g.Node {
	return P(Class("px-2 py-1 text-xs text-muted"), g.Text(why))
}

// OpenRouterModelPrefix is the stored form's prefix (agents
// OpenRouterModelPrefix).
const OpenRouterModelPrefix = "openrouter/"

// perMillion is a per-token USD price as "$0.15" per million tokens, "" when
// it is not a price.
func perMillion(perToken string) string {
	var v float64
	if _, err := fmt.Sscanf(perToken, "%g", &v); err != nil || v < 0 {
		return ""
	}
	m := v * 1e6
	switch {
	case m == 0:
		return "free"
	case m < 0.01:
		return "<$0.01"
	}
	return "$" + strconv.FormatFloat(m, 'f', 2, 64)
}

// openRouterPickScript binds, once per document:
//
//   - A TAP ON A MATCH: its id goes in its form's model field, the matches are
//     cleared, and the form's submit button takes the focus.
//
//   - 🔴 A SEARCH IN A FLOATING MENU THAT CANNOT HOLD IT TAKES THE VISIBLE
//     SCREEN (an operator report that, with a phone's keyboard open, the "+"
//     menu's parts overlapped and a model could not be typed). The menu had
//     the space between its "+" and the keyboard: the field sat on that
//     space's bottom edge and the matches — Recent included — were drawn below
//     the screen, so a search looked like it found nothing. Now:
//
//     1. FILL. While the focus is in the field's form and the open menu is
//     SCROLLING (it could not be placed whole), it is marked MenuFillAttr:
//     placed over the whole visible height from its top (floatingMenuScript).
//
//     2. THE MENU'S OWN ROWS STAY WHILE THEY FIT (an operator decision: the
//     Default and Claude rows are the suggestions, shown beside Recent). Only
//     while something is TYPED and the filled menu still scrolls are they
//     hidden, so the field, Start and the matches are on screen; the moment
//     the field is EMPTY they are shown again, beside Recent.
//
//     3. THE FIELD STAYS IN VIEW: a filled menu that still scrolls (its rows
//     shown) is scrolled so the field and the first matches are visible.
//
//     Checked on focus, on typing, on every viewport change (a keyboard
//     opening resizes it) and on every answer; it ends when the focus moves to
//     a control outside the menu or the menu closes, and every row is back.
func openRouterPickScript() g.Node {
	return Script(g.Raw(`
(function () {
  if (window.__musterOpenRouterPick) return;
  window.__musterOpenRouterPick = true;
  var FIELD = '[` + openRouterSearchAttr + `]', RESULTS = '[` + openRouterResultsAttr + `]';
  var FILL = '` + MenuFillAttr + `', HID = 'data-menu-fill-hid';
` + keyboardViewportJS + `
  document.addEventListener('click', function (e) {
    var b = e.target && e.target.closest && e.target.closest('button[` + OpenRouterPickAttr + `]');
    if (!b) return;
    var form = b.closest('form');
    if (!form) return;
    var f = form.querySelector(FIELD);
    if (f) f.value = b.getAttribute('` + OpenRouterPickAttr + `');
    var r = b.closest(RESULTS);
    if (r) r.innerHTML = '';
    var s = form.querySelector('button[type="submit"]');
    if (s) s.focus();
  });
  function menuOf(el) { return el && el.closest && el.closest('[data-floating-menu]'); }
  function placeMenu(m) { if (window.__musterPlaceMenu) window.__musterPlaceMenu(m); }
  function scrolls(m) { return m.scrollHeight > m.clientHeight + 1; }
  // searching is the model form the focus is in, inside an open floating
  // menu, or null.
  function searching() {
    var a = document.activeElement, form = a && a.closest && a.closest('form');
    if (!form || !form.querySelector(FIELD) || !menuOf(form)) return null;
    try { if (!menuOf(form).matches(':popover-open')) return null; } catch (e) { return null; }
    return form;
  }
  // hide hides every row of menu m but the one holding form; show brings
  // every hidden row back. Each reports whether it changed anything.
  function hide(m, form) {
    var changed = false;
    for (var c = m.firstElementChild; c; c = c.nextElementSibling) {
      if (c.contains(form) || c.hasAttribute(HID)) continue;
      c.setAttribute(HID, c.style.display);
      c.style.display = 'none';
      changed = true;
    }
    return changed;
  }
  function show(m) {
    var hs = m.querySelectorAll('[' + HID + ']');
    for (var i = 0; i < hs.length; i++) { hs[i].style.display = hs[i].getAttribute(HID); hs[i].removeAttribute(HID); }
    return hs.length > 0;
  }
  function unfill(m) {
    var shown = show(m);
    if (!m.hasAttribute(FILL) && !shown) return;
    m.removeAttribute(FILL);
    placeMenu(m);
  }
  // inView scrolls a still-scrolling menu m so field f, and up to a few rows
  // of its matches, are inside it.
  function inView(m, f, form) {
    var mr = m.getBoundingClientRect(), fr = f.getBoundingClientRect();
    var r = form.querySelector(RESULTS), below = r ? Math.min(r.getBoundingClientRect().height, 132) : 0;
    var over = fr.bottom + below + 8 - mr.bottom;
    if (over > 0) m.scrollTop += Math.min(over, fr.top - mr.top - 4);
    else if (fr.top < mr.top) m.scrollTop -= mr.top - fr.top + 4;
  }
  function check() {
    var form = searching();
    if (!form) return;
    var m = menuOf(form), f = form.querySelector(FIELD);
    if (!m.hasAttribute(FILL)) {
      if (!scrolls(m)) return;
      m.setAttribute(FILL, '');
      placeMenu(m);
    }
    if (f.value === '') {
      if (show(m)) placeMenu(m);
    } else if (scrolls(m) && hide(m, form)) {
      placeMenu(m);
    }
    if (scrolls(m)) inView(m, f, form);
  }
  // A frame later: after the menu's own placement for the same change.
  function soon() { requestAnimationFrame(check); }
  document.addEventListener('focusin', soon);
  document.addEventListener('input', soon);
  document.addEventListener('htmx:afterSettle', soon);
  window.addEventListener('resize', soon);
  // The keyboard's window: the top one inside the view switch's frame
  // (keyboardViewportJS), as the menu's own placement reads it.
  var kv = kbWin().visualViewport;
  if (kv) {
    kv.addEventListener('resize', soon);
    kv.addEventListener('scroll', soon);
  }
  // Only a focus that moves to ANOTHER control outside the menu ends it: a tap
  // on a match blurs the field with no new focus on a phone (a button takes
  // none in Safari), and ending it then would move the match from under the
  // finger before its click.
  document.addEventListener('focusout', function (e) {
    var m = menuOf(e.target), to = e.relatedTarget;
    if (m && to && !m.contains(to)) unfill(m);
  });
  document.addEventListener('toggle', function (e) {
    var m = e.target;
    if (m && m.matches && m.matches('[data-floating-menu]') && e.newState === 'closed') unfill(m);
  }, true);
})();
`))
}
