package ui

import (
	"html"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ASK CARDS IN THE CHIEF'S CHAT: the session card's rule (session_card.go),
// for an Attention ask. When the chief names one of its owner's asks, the chat
// draws a compact card — the ask's title, who asked, how long ago and its
// state in words — that opens the ask on the Attention view on a tap.
//
// 🔴 THE CHIEF WRITES A MARKER; THE SERVER RESOLVES IT. The markers are
//
//	[[ask:<id>]]           the ask's id, as attention_list's ask_id gives it
//	[[attention:ask-<id>]] the same ask by its Attention key (attention_list's key)
//
// parsed by THE ONE marker rule, chatCardMarkerRe, which session markers go
// through too: same escaping, same code-span rule, same id characters. The id
// is a KEY, never a title: everything the card says is what the server read
// for it (internal/api askMentionCard), under the VIEWER's principal, from the
// viewer's OWN asks. So:
//
//   - a marker naming one of the viewer's asks draws its card, in any state
//     (open, answered, expired, cancelled);
//   - any other marker — another owner's ask, a team's, one put to the chief,
//     a deleted or made-up id, a malformed id, an Attention key that names
//     anything but an ask — draws the plain words askMentionUnknown, the SAME
//     words whatever the reason, so the text says nothing about whether the id
//     exists.
//
// 🔴 THE OPTIONS ANSWER IN PLACE ONLY ON A PLAIN OPEN ASK, and the server
// decides which (internal/api askAnswersInline): AnswerPath is set only then.
// The buttons post to THE Attention view's own answer route (the same form
// fields, the same handler, its auth, same-origin, ownership and once-only
// checks); a step-up card, a content-set approval, an owner card, a team's
// ask and anything else needing a confirmation is drawn with NO answer
// control at all — its card only opens it.

// AskMentionCard is one ask a chief's reply can name, as the server read it.
type AskMentionCard struct {
	// ID is the ask's id.
	ID int64
	// Title is the ask's headline (its question, a step-up card's title);
	// Source who asked, as the Attention view names them.
	Title, Source string
	// Asked is when it was asked; Now the render's clock (its age's).
	Asked, Now time.Time
	// Status is AskMentionOpen, AskMentionAnswered, AskMentionExpired or
	// AskMentionCancelled.
	Status string
	// Href opens the ask on the Attention view. "" marks no card.
	Href string
	// Options are the asker's options and AnswerPath the Attention view's
	// answer route, both set ONLY for an ask answerable in place (a plain open
	// ask with options); empty otherwise, and then no control is drawn.
	Options    []string
	AnswerPath string
}

// The card's states, in words.
const (
	AskMentionOpen      = "open"
	AskMentionAnswered  = "answered"
	AskMentionExpired   = "expired"
	AskMentionCancelled = "cancelled"
)

// askMentionUnknown is what a marker no card answers for draws: one phrase
// for every reason (unknown, another owner's, gone, malformed).
const askMentionUnknown = "an ask"

// askMentionLookupCap bounds how many distinct ask ids one index asks about;
// a marker past it draws askMentionUnknown.
const askMentionLookupCap = 32

// askMentionDotClass is each state's dot colour (theme tokens only).
var askMentionDotClass = map[string]string{
	AskMentionOpen:      "bg-st-warning-fg",
	AskMentionAnswered:  "bg-accent",
	AskMentionExpired:   "bg-idle-5",
	AskMentionCancelled: "bg-idle-5",
}

// askMentionMinH is an ask card's tap target's height: a phone's 44px, for
// the card and each option.
const askMentionMinH = "min-h-[44px]"

// chatCardMarkerRe is THE card marker, in ESCAPED inline text (no character of
// it is one mdEscape changes): [[<kind>:<id>]], kind session, ask or
// attention. Every kind is matched by this one pattern, so a marker's escaping
// and code-span rule cannot differ by kind.
var chatCardMarkerRe = regexp.MustCompile(`\[\[(session|ask|attention):([^\]\s\x00]{1,300})\]\]`)

var (
	// askMentionIDRe is an ask marker's id; askMentionKeyRe an Attention key
	// that names an ask.
	askMentionIDRe  = regexp.MustCompile(`^[1-9][0-9]{0,17}$`)
	askMentionKeyRe = regexp.MustCompile(`^ask-([1-9][0-9]{0,17})$`)
)

// askMentionSeq numbers the ask cards' answer forms, process-wide, so two
// renders on one page (the log and a streamed reply) never share an id.
var askMentionSeq atomic.Uint64

// askMentionAns is one id's answer, remembered.
type askMentionAns struct {
	card AskMentionCard
	ok   bool
}

// AskMentionMarker is the marker the chief writes for ask id.
func AskMentionMarker(id int64) string { return "[[ask:" + strconv.FormatInt(id, 10) + "]]" }

// markerCard is what marker kind:id draws: its card, stashed in v, or the
// kind's plain words.
func (mc *mentionCtx) markerCard(kind, id string, v *mdVault) string {
	switch kind {
	case "ask", "attention":
		n := askMentionMarkerID(kind, id)
		if c, ok := mc.askCard(n); ok {
			return mc.stashAskCard(c, v)
		}
		return askMentionUnknown
	}
	if c, ok := mc.card(id); ok {
		return mc.stashCard(c, v)
	}
	return sessionCardUnknown
}

// askMentionMarkerID is the ask id an ask or attention marker's id names, 0
// for none (malformed, or an Attention key that is not an ask's).
func askMentionMarkerID(kind, id string) int64 {
	digits := ""
	switch kind {
	case "ask":
		if askMentionIDRe.MatchString(id) {
			digits = id
		}
	case "attention":
		if m := askMentionKeyRe.FindStringSubmatch(id); m != nil {
			digits = m[1]
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// askCard is ask id's card, when the index holds one.
func (mc *mentionCtx) askCard(id int64) (AskMentionCard, bool) {
	if mc == nil || mc.mx == nil || id <= 0 {
		return AskMentionCard{}, false
	}
	c, ok := mc.mx.askCard(id)
	return c, ok && c.Href != "" && c.ID == id
}

// askCard is ask id's card, asking the loader once per id.
func (mx *MentionIndex) askCard(id int64) (AskMentionCard, bool) {
	if mx == nil || mx.loadAsk == nil {
		return AskMentionCard{}, false
	}
	mx.mu.Lock()
	defer mx.mu.Unlock()
	if mx.asks == nil {
		mx.asks = map[int64]askMentionAns{}
	}
	if a, seen := mx.asks[id]; seen {
		return a.card, a.ok
	}
	if len(mx.asks) >= askMentionLookupCap {
		return AskMentionCard{}, false
	}
	c, ok := mx.loadAsk(id)
	mx.asks[id] = askMentionAns{card: c, ok: ok}
	return c, ok
}

// stashAskCard stashes card c's inline markup in v and keeps its answer form
// (when it has one) for the end of the message, as a session card's sheet: a
// <form> may not sit inside the paragraph the card is in, so the card's
// buttons name it with form=.
func (mc *mentionCtx) stashAskCard(c AskMentionCard, v *mdVault) string {
	inline, form := askMentionHTML(c, "amc-"+strconv.FormatUint(askMentionSeq.Add(1), 10))
	if form != "" {
		mc.sheets = append(mc.sheets, form)
	}
	return v.stash(inline)
}

// askMentionAnswerable reports whether c draws its options as buttons.
func askMentionAnswerable(c AskMentionCard) bool {
	return c.Status == AskMentionOpen && len(c.Options) > 0 && c.AnswerPath != ""
}

// askMentionHTML is card c's inline markup and its answer form ("" for none),
// the form's element id formID. The card is phrasing content (a span holding
// the link and, for an ask answerable in place, the option buttons), so it
// sits inside a sentence. The title and the source WRAP (break-words), never
// overflow the bubble.
func askMentionHTML(c AskMentionCard, formID string) (inline, form string) {
	status := c.Status
	if askMentionDotClass[status] == "" {
		status = AskMentionOpen
	}
	title := plainOr(c.Title, askMentionUnknown)
	source := plainOr(c.Source, "")
	label := "Open the ask " + title
	if source != "" {
		label += ", from " + source
	}
	label += ", " + status
	answerable := askMentionAnswerable(c)
	meta := []g.Node{}
	if source != "" {
		meta = append(meta, Span(g.Attr("data-ask-card-source", ""), g.Text(source)), g.Text(" · "))
	}
	if !c.Asked.IsZero() {
		meta = append(meta, g.Raw(RelativeWhenHTML("", c.Asked, c.Now)), g.Text(" · "))
	}
	meta = append(meta, Span(g.Attr("data-ask-card-state", ""), g.Text(status)))
	var options g.Node
	if answerable {
		buttons := []g.Node{g.Attr("data-ask-card-options", ""), g.Attr("role", "group"), g.Attr("aria-label", "The asker's options"),
			Class(AsksOptionsClass + " w-full p-1")}
		for _, o := range c.Options {
			buttons = append(buttons, Button(Type("submit"), g.Attr("form", formID), Name("option"), Value(o),
				g.Attr("data-ask-card-option", ""), Class(AsksOptionClass), g.Text(o)))
		}
		options = Span(buttons...)
	}
	card := Span(
		g.Attr("data-ask-card", status),
		g.Attr("data-ask-card-id", strconv.FormatInt(c.ID, 10)),
		g.If(answerable, g.Attr("data-ask-card-form-ref", formID)),
		Class(chatCardShellClass+" flex-wrap"),
		A(
			Href(c.Href),
			hx("hx-boost", "false"),
			g.Attr("data-ask-card-open", ""),
			g.Attr("aria-label", label),
			Class(chatCardOpenClass(askMentionMinH)),
			Span(
				g.Attr("data-ask-card-dot", status),
				g.Attr("aria-hidden", "true"),
				g.Attr("title", status),
				Class("inline-block h-2 w-2 shrink-0 rounded-full "+askMentionDotClass[status]),
			),
			Span(Class("flex min-w-0 flex-col"),
				Span(g.Attr("data-ask-card-title", ""), Class("min-w-0 break-words font-medium"), g.Text(title)),
				Span(append([]g.Node{g.Attr("data-ask-card-meta", ""), Class("min-w-0 break-words text-xs text-muted")}, meta...)...),
			),
		),
		options,
	)
	var a strings.Builder
	_ = card.Render(&a)
	if !answerable {
		return a.String(), ""
	}
	// The Attention view's own answer route: a plain POST without script
	// (landing on the Attention view, the ask settled), askMentionJS's fetch
	// with it.
	form = `<form id="` + formID + `" method="post" action="` + html.EscapeString(c.AnswerPath) +
		`" hidden hx-boost="false" data-ask-card-form="` + strconv.FormatInt(c.ID, 10) + `"></form>`
	return a.String(), form
}

// askMentionJS answers an ask card's option ONCE (on every shell page,
// appScripts): the first press sends that option to the card's form's action
// — the Attention view's answer route, posted as the Asks page's own card
// posts it (askCardHeaders) — and turns every button of the card off; a second
// press, or a second submit of the form, sends nothing. Accepted, the card
// says "answered" and drops its buttons; refused, it shows the server's own
// sentence, and keeps its buttons only when the refusal was not about the ask
// (a server error, no network).
const askMentionJS = `(function () {
  if (window.__muAskMention) return;
  window.__muAskMention = true;
  function cardOf(f) { return document.querySelector('[data-ask-card-form-ref="' + f.id + '"]'); }
  function buttons(f) { return document.querySelectorAll('button[form="' + f.id + '"]'); }
  function setOff(f, off) {
    var bs = buttons(f);
    for (var i = 0; i < bs.length; i++) { bs[i].disabled = off; if (off) bs[i].setAttribute('aria-disabled', 'true'); else bs[i].removeAttribute('aria-disabled'); }
  }
  function settle(card, state) {
    if (!card) return;
    card.setAttribute('data-ask-card', state);
    var s = card.querySelector('[data-ask-card-state]');
    if (s) s.textContent = state;
    var d = card.querySelector('[data-ask-card-dot]');
    if (d) d.setAttribute('title', state);
    var o = card.querySelector('[data-ask-card-options]');
    if (o) o.remove();
  }
  function refuse(card, text) {
    if (!card) return;
    var e = card.querySelector('[data-ask-card-error]');
    if (!e) {
      e = document.createElement('span');
      e.setAttribute('role', 'alert');
      e.setAttribute('data-ask-card-error', '');
      e.className = 'w-full px-2 pb-1 text-xs text-st-error-fg';
      card.appendChild(e);
    }
    e.textContent = text;
  }
  document.addEventListener('submit', function (e) {
    var f = e.target;
    if (!f || !f.hasAttribute || !f.hasAttribute('data-ask-card-form')) return;
    e.preventDefault();
    var s = e.submitter;
    if (f.getAttribute('data-ask-card-sent') || !s || s.name !== 'option') return;
    f.setAttribute('data-ask-card-sent', '1');
    setOff(f, true);
    var card = cardOf(f);
    fetch(f.action, {
      method: 'POST', credentials: 'same-origin',
      headers: { 'Content-Type': 'application/x-www-form-urlencoded', 'HX-Request': 'true', '` + AsksCardHeader + `': '1' },
      body: new URLSearchParams({ option: s.value }).toString()
    }).then(function (r) {
      return r.text().then(function (t) {
        if (r.ok) { settle(card, '` + AskMentionAnswered + `'); return; }
        // An inert document: the reply is read for its words only.
        var p = new DOMParser().parseFromString(t, 'text/html').body;
        refuse(card, ((p && p.textContent) || '').trim() || 'That answer was not sent.');
        if (r.status >= 500) { f.removeAttribute('data-ask-card-sent'); setOff(f, false); return; }
        var o = card && card.querySelector('[data-ask-card-options]');
        if (o) o.remove();
      });
    }, function () {
      refuse(card, 'That answer was not sent: no connection. Try again.');
      f.removeAttribute('data-ask-card-sent');
      setOff(f, false);
    });
  });
})();`

// AsksCardHeader marks a card's post to the Attention view's routes: the Asks
// page's card (internal/api asksCardFormAttrs) and an ask card in the chief's
// chat (askMentionJS). With it, and HX-Request, the route answers a 2xx or
// the refusal's own sentence instead of a redirect (internal/api
// asksCardRequest).
const AsksCardHeader = "X-Muster-Asks-Card"

// askMentionScriptSrc is askMentionJS, a static file (static_script.go).
var askMentionScriptSrc = staticJS("ask-mention-card", askMentionJS)

// askMentionScript is the ask cards' tag: appScripts carries it.
func askMentionScript() g.Node { return staticScript(askMentionScriptSrc) }
