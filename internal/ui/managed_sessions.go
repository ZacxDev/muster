package ui

import (
	"net/url"
	"strconv"
	"time"
	"unicode/utf8"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/textplain"
)

// ---------------------------------------------------------------------------
// MANAGED SESSIONS ON SCREEN (docs/managed-sessions.md; internal/api
// managed_sessions_ui.go): the settings page of one session, the list of all of
// them, the one line on a session's own page, and the mark in the sidebar.
//
// Its words are for someone who has never used muster: what happens and when,
// never a key, a host's address or a setting's name.
// ---------------------------------------------------------------------------

// ManagedPath is the page of one session (host, session, window), and without
// them the list of every one.
const ManagedPath = "/managed-sessions"

// ManagedLinePath is the session page's one line, polled.
const ManagedLinePath = ManagedPath + "/line"

// ManagedLabel is what the feature is called wherever it is offered.
const ManagedLabel = "Keep this session going"

// Where a Pause, Resume or Turn off was pressed (the form's "from"): where its
// answer goes back to.
const (
	ManagedFromSession = "session"
	ManagedFromPage    = "page"
	ManagedFromList    = "list"
)

// ManagedHref is the settings page of the window at ref.
func ManagedHref(ref MirrorRef) string {
	q := url.Values{"host": {ref.Host}, "session": {ref.Session}}
	if ref.Window != "" {
		q.Set("window", ref.Window)
	}
	return ManagedPath + "?" + q.Encode()
}

// ManagedState is where one managed session stands.
type ManagedState struct {
	ID     int64
	Paused bool
	Line   string // "Next check in 1 h 20 m"
}

func managedAction(id int64, what string) string {
	return ManagedPath + "/" + strconv.FormatInt(id, 10) + "/" + what
}

// managedToggle is Pause, or for a paused one Resume (which asks for a recent
// sign-in; pausing never does).
func managedToggle(s ManagedState, from, cls string) g.Node {
	what, word := "pause", "Pause"
	if s.Paused {
		what, word = "resume", "Resume"
	}
	return Form(Method("post"), Action(managedAction(s.ID, what)), Class("contents"), hx("hx-boost", "false"),
		g.If(s.Paused, g.Attr("data-step-up-form", "")),
		Input(Type("hidden"), Name("from"), Value(from)),
		Button(Type("submit"), g.Attr("data-managed-"+what, ""), Class(cls), g.Text(word)))
}

const (
	managedQuietButton   = "press min-h-[44px] shrink-0 rounded-lg bg-s2 px-3 text-sm font-semibold text-fg ring-1 ring-inset ring-line"
	managedPrimaryButton = "press min-h-[44px] shrink-0 rounded-lg bg-accent px-3 text-sm font-semibold text-on-accent"
	managedField         = "w-full min-w-0 rounded-lg bg-bg px-3 text-base text-fg ring-1 ring-inset ring-edge focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"
)

// ManagedStrip is the line under a session page's header: where it stands, and
// Pause or Resume. It redraws itself every minute. Nothing for nil.
func ManagedStrip(ref MirrorRef, s *ManagedState) g.Node {
	if s == nil {
		return nil
	}
	q := url.Values{"host": {ref.Host}, "session": {ref.Session}}
	if ref.Window != "" {
		q.Set("window", ref.Window)
	}
	return Div(
		ID("mv-managed"),
		g.Attr("role", "region"),
		g.Attr("aria-label", ManagedLabel),
		hx("hx-get", ManagedLinePath+"?"+q.Encode()), hx("hx-trigger", "every 60s"), hx("hx-swap", "outerHTML"),
		Class("flex items-center gap-2 border-b border-line bg-s1 px-3 text-xs text-fg2"),
		A(Href(ManagedHref(ref)), hx("hx-boost", "false"), g.Attr("data-managed-line", ""),
			Class("flex min-h-[44px] min-w-0 flex-1 items-center break-words"), g.Text(s.Line)),
		managedToggle(*s, ManagedFromSession,
			"press inline-flex h-11 shrink-0 items-center rounded-md px-2 text-xs font-semibold text-fg focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-focus"),
	)
}

// managedStripScripts is what a page showing the line needs for Resume to ask
// for the sign-in in place.
func managedStripScripts(s *ManagedState) g.Node {
	if s == nil {
		return nil
	}
	return g.Raw(StepUpFormScript)
}

// managedMenuItem is the ⋯'s entry; nothing for "".
func managedMenuItem(href string) g.Node {
	if href == "" {
		return nil
	}
	return A(
		ID("view-managed"),
		Href(href),
		hx("hx-boost", "false"),
		g.Attr("role", "menuitem"),
		g.Attr(HeaderEntryAttr, HeaderEntryManaged),
		Class(headerMenuItemClass),
		headerMenuIcon(`<path d="M21 12a9 9 0 1 1-2.6-6.4"/><path d="M21 3v6h-6"/>`),
		g.Text(ManagedLabel),
	)
}

// navRowManaged is navManagedMark for row m, nothing for an agent's row.
func navRowManaged(m *MirrorCardView) g.Node {
	if m == nil {
		return nil
	}
	return navManagedMark(m.Managed)
}

// navManagedMark is a sidebar row's mark for a session being kept going, or
// one that was and is paused; nothing for "".
func navManagedMark(status string) g.Node {
	word, title := "Managed", "Your chief keeps this session going"
	switch status {
	case "active":
	case "paused":
		word, title = "Paused", "Your chief stopped keeping this session going"
	default:
		return nil
	}
	return Span(
		g.Attr("data-nav-managed", status),
		g.Attr("title", title),
		Class("shrink-0 rounded-full px-1.5 text-[11px] font-normal leading-4 text-muted ring-1 ring-inset ring-line"),
		g.Text(word),
	)
}

// ManagedRound is one row of the history.
type ManagedRound struct {
	At    time.Time
	Words string // "Prompt sent"
	Line  string // the chief's one line, or what went wrong
}

// ManagedChoice is one offered time between prompts.
type ManagedChoice struct {
	Minutes int
	Words   string
}

// ManagedPage is one session's settings page.
type ManagedPage struct {
	Title string
	// Back is the session's own page.
	Back                  string
	Host, Session, Window string
	// Key is the conversation the page was drawn for: the form carries it back,
	// so settings are never saved for another one that took the window since.
	Key string
	// Refusal is why this session cannot be kept going, in place of the form.
	Refusal string
	// State is set once it is on (or paused).
	State *ManagedState
	// Prompt, Gap (minutes) and Daily fill in the form.
	Prompt     string
	Gap, Daily int
	Gaps       []ManagedChoice
	DailyMax   int
	PromptMax  int
	// Problem is what was wrong with what was posted; Done what was done.
	Problem, Done string
	// Prefilled: a link filled the form in. Offered: the prompt is the one of the
	// conversation that was in this window before.
	Prefilled, Offered bool
	// Current is what is on now, when a link proposes something else.
	Current *ManagedCurrent
	Rounds  []ManagedRound
	Now     time.Time
}

// ManagedCurrent is what a session that is on is sent today.
type ManagedCurrent struct {
	Prompt     string
	Gap, Daily int
}

// The page's words.
const (
	ManagedIntro = "Your chief checks this session when it goes quiet and sends it your prompt, so it carries on without you. " +
		"It stops and tells you when the session needs you, or when three prompts in a row bring nothing new."
	ManagedPromptHint = "Sent word for word. It approves nothing: whatever needs you today still does."
	ManagedPrefilled  = "These settings were filled in for you. Read the prompt before you turn it on: nothing is on yet."
	// ManagedProposed heads a link's form on a session that is already on.
	ManagedProposed = "This session is already on. A link filled in the changes below: nothing changes until you press Save changes."
	ManagedOffered  = "This is the prompt you saved for the conversation that was in this window before."
)

// ManagedMain is the settings page's content.
func ManagedMain(v ManagedPage) g.Node {
	pw := " " + proseWidth()
	button := "Keep it going"
	if v.State != nil {
		button = "Save changes"
		if v.State.Paused {
			button = "Save and resume"
		}
	}
	prefilled := ManagedPrefilled
	if v.Current != nil {
		prefilled = ManagedProposed
	}
	note := func(id, cls, text string) g.Node {
		if text == "" {
			return nil
		}
		return P(ID(id), g.Attr("role", "status"), Class("rounded-lg px-3 py-2 text-sm "+cls+pw), g.Text(text))
	}
	when := func(on bool, s string) string {
		if on {
			return s
		}
		return ""
	}
	var gaps []g.Node
	known := false
	for _, c := range v.Gaps {
		known = known || c.Minutes == v.Gap
		gaps = append(gaps, Option(Value(strconv.Itoa(c.Minutes)), g.If(c.Minutes == v.Gap, Selected()), g.Text(c.Words)))
	}
	if !known && v.Gap > 0 {
		gaps = append(gaps, Option(Value(strconv.Itoa(v.Gap)), Selected(), g.Text(strconv.Itoa(v.Gap)+" minutes")))
	}
	return Div(
		ID("managed-session"),
		Class("flex flex-col gap-4"),
		A(Href(v.Back), Class("inline-flex min-h-[44px] items-center text-xs text-muted"), g.Text("← Back to the session")),
		H1(Class("text-lg font-semibold break-words"), g.Text("Keep “"+textplain.Title(v.Title)+"” going")),
		P(Class("text-sm text-muted"+pw), g.Text(ManagedIntro)),
		note("managed-done", "bg-s2", v.Done),
		note("managed-problem", "bg-danger/15", v.Problem),
		managedStateCard(v.State, pw),
		managedCurrentCard(v, pw),
		note("managed-refusal", "bg-s2", v.Refusal),
		g.If(v.Refusal == "", Form(
			Method("post"), Action(ManagedPath), ID("managed-form"), hx("hx-boost", "false"),
			g.Attr("data-step-up-form", ""),
			Class("flex flex-col gap-4 rounded-lg border border-line bg-s1 px-3 py-3"+pw),
			note("managed-prefilled", "bg-st-warning-bg text-st-warning-fg", when(v.Prefilled, prefilled)),
			note("managed-offered", "bg-s2", when(v.Offered, ManagedOffered)),
			Input(Type("hidden"), Name("host"), Value(v.Host)),
			Input(Type("hidden"), Name("session"), Value(v.Session)),
			Input(Type("hidden"), Name("window"), Value(v.Window)),
			Input(Type("hidden"), Name("key"), Value(v.Key)),
			Input(Type("hidden"), Name("tz"), ID("managed-tz")),
			Div(Class("flex flex-col gap-1"),
				Label(For("managed-prompt"), Class("text-sm font-semibold"), g.Text("What to send")),
				Textarea(ID("managed-prompt"), Name("prompt"), Rows("8"), Required(), MaxLength(strconv.Itoa(v.PromptMax)),
					g.Attr("data-managed-grow", ""),
					g.Attr("aria-describedby", "managed-prompt-hint"),
					Placeholder("Keep going: pick the next most promising idea, try it, and check the result."),
					// 🔴 AS TALL AS ITS TEXT, WITH NO CAP: what is confirmed is all of it,
					// so no line may sit below an edge (managedGrowScript where the
					// browser cannot).
					Class(managedField+" min-h-[12rem] py-2 [field-sizing:content]"), g.Text(v.Prompt)),
				P(ID("managed-prompt-length"), Class("text-xs text-muted"), g.Text(managedLength(v.Prompt, v.PromptMax))),
				managedGrowScript(v.PromptMax),
				P(ID("managed-prompt-hint"), Class("text-xs text-muted"), g.Text(ManagedPromptHint)),
			),
			Div(Class("flex flex-col gap-1"),
				Label(For("managed-gap"), Class("text-sm font-semibold"), g.Text("Leave at least this long between prompts")),
				Select(ID("managed-gap"), Name("gap"), Class(managedField+" min-h-[44px]"), g.Group(gaps)),
			),
			Div(Class("flex flex-col gap-1"),
				Label(For("managed-daily"), Class("text-sm font-semibold"), g.Text("Most prompts in a day")),
				Input(ID("managed-daily"), Name("daily"), Type("number"), g.Attr("inputmode", "numeric"), Min("1"), Max(strconv.Itoa(v.DailyMax)),
					Required(), Value(strconv.Itoa(v.Daily)), Class(managedField+" min-h-[44px]")),
			),
			Button(Type("submit"), ID("managed-save"), Class(managedPrimaryButton), g.Text(button)),
			// The day the limit counts is the owner's: their browser names the zone.
			Script(g.Raw(`(function(){try{document.getElementById('managed-tz').value=Intl.DateTimeFormat().resolvedOptions().timeZone||'';}catch(e){}})();`)),
		)),
		managedHistory(v, pw),
		A(Href(ManagedPath), ID("managed-all"), Class("inline-flex min-h-[44px] items-center text-sm underline"), g.Text("All managed sessions")),
	)
}

// managedLength is a prompt's length in words.
func managedLength(prompt string, most int) string {
	return strconv.Itoa(utf8.RuneCountInString(prompt)) + " of " + strconv.Itoa(most) + " characters"
}

// managedGrowScript keeps the prompt's box as tall as its text where the browser
// does not (field-sizing), and its length current.
func managedGrowScript(most int) g.Node {
	return Script(g.Raw(`(function () {
  var t = document.getElementById('managed-prompt'), n = document.getElementById('managed-prompt-length');
  if (!t || !n) return;
  var fit = function () {
    t.style.height = 'auto';
    t.style.height = (t.scrollHeight + 2) + 'px';
    n.textContent = Array.from(t.value).length + ' of ` + strconv.Itoa(most) + ` characters';
  };
  t.addEventListener('input', fit);
  fit();
})();`))
}

// managedCurrentCard is what is on now, above a link's proposed changes: the
// whole prompt, every character of it visible.
func managedCurrentCard(v ManagedPage, pw string) g.Node {
	if v.Current == nil {
		return nil
	}
	gap := strconv.Itoa(v.Current.Gap) + " minutes"
	for _, c := range v.Gaps {
		if c.Minutes == v.Current.Gap {
			gap = c.Words
		}
	}
	return Section(ID("managed-current"), Class("flex flex-col gap-2 rounded-lg border border-line bg-s1 px-3 py-3"+pw),
		H2(Class("text-sm font-semibold"), g.Text("What is sent now")),
		Div(ID("managed-current-prompt"), Class("whitespace-pre-wrap break-words text-sm text-fg"), g.Raw(HiddenFlagHTML(v.Current.Prompt))),
		P(Class("text-xs text-muted"), g.Text("At least "+gap+" apart, at most "+strconv.Itoa(v.Current.Daily)+" a day.")))
}

// managedStateCard is where it stands, with Pause or Resume, and Turn off.
func managedStateCard(s *ManagedState, pw string) g.Node {
	if s == nil {
		return nil
	}
	return Div(ID("managed-state"), Class("flex flex-col gap-3 rounded-lg border border-line bg-s1 px-3 py-3"+pw),
		P(g.Attr("data-managed-line", ""), Class("text-sm font-semibold break-words"), g.Text(s.Line)),
		Div(Class("flex flex-wrap gap-2"),
			managedToggle(*s, ManagedFromPage, managedQuietButton),
			Form(Method("post"), Action(managedAction(s.ID, "off")), Class("contents"), hx("hx-boost", "false"),
				Input(Type("hidden"), Name("from"), Value(ManagedFromPage)),
				Button(Type("submit"), g.Attr("data-managed-off", ""), Class(managedQuietButton), g.Text("Turn off"))),
		))
}

func managedHistory(v ManagedPage, pw string) g.Node {
	if v.State == nil {
		return nil
	}
	if len(v.Rounds) == 0 {
		return Section(H2(Class("text-sm font-semibold"), g.Text("Rounds")),
			P(Class("text-sm text-muted"+pw), g.Text("None yet. Each check shows here with what came of it.")))
	}
	var rows []g.Node
	for _, r := range v.Rounds {
		rows = append(rows, Li(g.Attr("data-managed-round", ""), Class("flex flex-col gap-0.5 rounded-lg border border-line bg-s1 px-3 py-2"),
			P(Class("text-sm font-semibold"), g.Text(r.Words), Span(Class("font-normal text-muted"), g.Text(" · "), g.Raw(PlainWhenHTML("", r.At, v.Now)))),
			g.If(r.Line != "", P(Class("text-sm text-fg2 break-words"), g.Text(r.Line)))))
	}
	return Section(Class("flex flex-col gap-2"), H2(Class("text-sm font-semibold"), g.Text("Rounds")),
		Ul(ID("managed-rounds"), Class("flex flex-col gap-2"+pw), g.Group(rows)))
}

// ManagedListRow is one session on the list.
type ManagedListRow struct {
	State ManagedState
	Title string
	// Href is its settings page, "" while no window holds it.
	Href string
}

// ManagedListMain is the list of every managed session.
func ManagedListMain(rows []ManagedListRow, done string) g.Node {
	pw := " " + proseWidth()
	var items []g.Node
	for _, r := range rows {
		title := g.Node(Span(Class("text-sm font-semibold break-words"), g.Text(textplain.Title(r.Title))))
		if r.Href != "" {
			title = A(Href(r.Href), Class("inline-flex min-h-[44px] items-center text-sm font-semibold break-words underline"), g.Text(textplain.Title(r.Title)))
		}
		items = append(items, Li(g.Attr("data-managed-session", strconv.FormatInt(r.State.ID, 10)),
			Class("flex flex-wrap items-center gap-3 rounded-lg border border-line bg-s1 px-3 py-2"),
			Div(Class("min-w-0 flex-1 basis-40"), title, P(Class("text-sm text-fg2 break-words"), g.Text(r.State.Line))),
			managedToggle(r.State, ManagedFromList, managedQuietButton),
			Form(Method("post"), Action(managedAction(r.State.ID, "off")), Class("contents"), hx("hx-boost", "false"),
				Input(Type("hidden"), Name("from"), Value(ManagedFromList)),
				Button(Type("submit"), g.Attr("data-managed-off", ""), Class(managedQuietButton), g.Text("Turn off")))))
	}
	return Div(ID("managed-sessions"), Class("flex flex-col gap-4"),
		H1(Class("text-lg font-semibold"), g.Text("Managed sessions")),
		P(Class("text-sm text-muted"+pw), g.Text("The sessions your chief keeps going with a prompt you saved.")),
		g.If(done != "", P(ID("managed-done"), g.Attr("role", "status"), Class("rounded-lg bg-s2 px-3 py-2 text-sm"+pw), g.Text(done))),
		g.If(len(items) == 0, P(Class("text-sm"+pw), g.Text("None. Open a session, then choose “"+ManagedLabel+"” from its ⋯ menu."))),
		g.If(len(items) > 0, Ul(Class("flex flex-col gap-2"+pw), g.Group(items))),
	)
}
