package ui

import (
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/fleetstate"
	"github.com/ZacxDev/muster/internal/textplain"
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ---------------------------------------------------------------------------
// THE WORK REPORT'S PAGE (internal/api fleet_report_read.go; docs/cli.md
// "The fleet report with no chief turn"): the report the chief's fleet_report tool answers, for a
// window the owner picks, drawn by muster with no chief turn — every session
// that worked in the window, one section per repository (FleetReportRepos),
// each card headed by its state in words and its latest stored focus.
//
// 🔴 PLAIN WORDS IN THE TOP LAYER (the operator rule, info_sheet.go): a
// session is its name, its project, when it started and was last active (in
// words: "3 h ago"), what it worked on and its pull requests. No address, id,
// host name or setting is drawn outside an ⓘ: where a session ran is its
// row's ⓘ, and what the report could not see is the coverage line's. The one
// exception is the sidebar's own: a mirrored session's name is the sidebar's
// (mirror qualify), which adds a host or window only when two sessions would
// otherwise share one name.
//
// Phone first: one column of cards, the window picker on top, every control
// at least 44px tall. The picker is a plain GET form: no script needed.
// ---------------------------------------------------------------------------

// FleetReportPath is the page's route.
const FleetReportPath = "/fleet-report"

// FleetReportWindowParam is the picker's query parameter.
const FleetReportWindowParam = "window"

// FleetReportWindow is one window the picker offers: its value (a Go
// duration, never drawn) and its words.
type FleetReportWindow struct {
	Value, Label string
	Span         time.Duration
}

// FleetReportWindows is the picker's choices, the first the default. The
// longest is the report's own limit (four days).
var FleetReportWindows = []FleetReportWindow{
	{Value: "24h", Label: "The last day", Span: 24 * time.Hour},
	{Value: "12h", Label: "The last 12 hours", Span: 12 * time.Hour},
	{Value: "48h", Label: "The last 2 days", Span: 48 * time.Hour},
	{Value: "96h", Label: "The last 4 days", Span: 96 * time.Hour},
}

// FleetReportWindowFor is the choice v names, and false for none (the
// default is FleetReportWindows[0]).
func FleetReportWindowFor(v string) (FleetReportWindow, bool) {
	for _, w := range FleetReportWindows {
		if w.Value == v {
			return w, true
		}
	}
	return FleetReportWindows[0], v == ""
}

// FleetReportView is one report as its page draws it.
type FleetReportView struct {
	// Window is the picked choice's value.
	Window string
	// Unavailable is a plain sentence when the report could not be read
	// ("" when it was).
	Unavailable string
	// Repos are the sessions by the repository they work in, in the order
	// FleetReportRepos sets. An empty section is not drawn.
	Repos []FleetReportRepo
	// Count is how many sessions are drawn; Omitted how many more the report
	// left out.
	Count, Omitted int
	// Gaps are what the report could not see, in its own words: drawn only
	// inside the coverage ⓘ.
	Gaps []string
	// Now is when the report was read: the relative times' and the focus
	// age's clock (FocusAgeOf).
	Now time.Time
}

// FleetReportRepo is one section's sessions: a repository's, an officer
// project's ("<project> officers"), the "Officers" one or "Other"
// (internal/api fleetReportSection decides which).
type FleetReportRepo struct {
	// Key is the section's identity (FleetReportSession.RepoKey); "" is the
	// "Other" section: sessions with no known repository and no officer;
	// FleetReportOfficersKey the "Officers" one.
	Key string
	// Name is the heading: the repository's name (FleetReportOtherHeading
	// for Key "", FleetReportOfficersHeading for FleetReportOfficersKey).
	Name     string
	Sessions []FleetReportSession
}

// FleetReportSession is one session's card.
type FleetReportSession struct {
	Name string
	// RepoKey and RepoName are the session's SECTION (internal/api
	// fleetReportSection): the repository it works in — its identity, one
	// spelling for every window of one repository, a worktree's included —
	// and its name as drawn; for an officer's session with no repository
	// its project's section (FleetReportOfficersKey + the project, "<project>
	// officers") or the "Officers" one. "" for none: Other.
	RepoKey, RepoName string
	// Officer is set on an officer's session: its card leads with the item
	// it is on (FleetReportOfficer). nil for every other session.
	Officer *FleetReportOfficer
	// State is the report's own word: "waiting", "active" or "ended"
	// (fleetstate.Groups words and orders them).
	State       string
	First, Last time.Time
	// Current is its latest stored focus; nil draws none.
	Current *FleetReportFocus
	// Worked is its focus titles in the window, oldest first. The current
	// title is drawn once, at the top, never again among them.
	Worked []string
	// PRs are its pull requests in words ("Pull request #12 in acme/widget").
	PRs []string
	// Where is where it ran (a computer's name, a window's address): drawn
	// only in the row's ⓘ. "" draws no ⓘ.
	Where string
}

// FleetReportFocus is a session's latest stored focus: its title, its one to
// three sentences, and when it was written (its age: FocusAgeOf).
type FleetReportFocus struct {
	Title, Description string
	At                 time.Time
}

// FleetReportOtherHeading is the heading of the section of sessions with no
// known repository, drawn last.
const FleetReportOtherHeading = "Other"

// FleetReportOfficer is an officer's session's work items: Now the item its
// instance holds, Last its officer's last finished one (each nil for none).
// The card leads with Now, else Last ("Last: …"), else its focus title.
type FleetReportOfficer struct {
	Now, Last *FleetReportItem
}

// FleetReportItem is one officer item: its title in words and when it was
// picked up (Now) or finished (Last).
type FleetReportItem struct {
	Title string
	At    time.Time
}

// FleetReportOfficersKey is the "Officers" section's key — officers' sessions
// with neither a repository nor a project — and the prefix of an officer
// project's section key (FleetReportOfficersKey + the project, lower case).
// "//" can be neither repository spelling (an <owner>/<name>, or a folder's
// name, which holds no '/'), so no repository's key collides with it.
const FleetReportOfficersKey = "officers//"

// FleetReportOfficersHeading is the "Officers" section's heading: drawn
// after every repository and project, before Other.
const FleetReportOfficersHeading = "Officers"

// fleetReportSectionRank is a section's place: repositories and officer
// projects (0), then the "Officers" section (1), then Other (2).
func fleetReportSectionRank(key string) int {
	switch key {
	case "":
		return 2
	case FleetReportOfficersKey:
		return 1
	}
	return 0
}

// fleetReportStateRank is a state's place in fleetstate.Groups (waiting,
// working, finished); an unknown state sorts after them.
func fleetReportStateRank(state string) int {
	for i, gr := range fleetstate.Groups {
		if gr.State == state {
			return i
		}
	}
	return len(fleetstate.Groups)
}

// FleetReportRepos is sessions grouped by RepoKey, one section per
// repository or officer project: sections with something waiting on the
// owner first, then the rest, each by its most recent activity; then the
// "Officers" section; the "Other" section (no repository) always last. Within a section: waiting, then working, then
// finished, each most recently active first. A section is named by the first
// RepoName its sessions carry, in the order they arrive.
func FleetReportRepos(sessions []FleetReportSession) []FleetReportRepo {
	var out []FleetReportRepo
	at := map[string]int{}
	for _, s := range sessions {
		i, ok := at[s.RepoKey]
		if !ok {
			i = len(out)
			at[s.RepoKey] = i
			out = append(out, FleetReportRepo{Key: s.RepoKey})
		}
		if out[i].Name == "" {
			out[i].Name = s.RepoName
		}
		out[i].Sessions = append(out[i].Sessions, s)
	}
	for i := range out {
		switch {
		case out[i].Key == "":
			out[i].Name = FleetReportOtherHeading
		case out[i].Key == FleetReportOfficersKey:
			out[i].Name = FleetReportOfficersHeading
		case out[i].Name == "":
			out[i].Name = out[i].Key
		}
	}
	waiting := func(r FleetReportRepo) bool {
		for _, s := range r.Sessions {
			if s.State == "waiting" {
				return true
			}
		}
		return false
	}
	latest := func(r FleetReportRepo) time.Time {
		var t time.Time
		for _, s := range r.Sessions {
			if s.Last.After(t) {
				t = s.Last
			}
		}
		return t
	}
	for i := range out {
		ss := out[i].Sessions
		sort.SliceStable(ss, func(a, b int) bool {
			if ra, rb := fleetReportStateRank(ss[a].State), fleetReportStateRank(ss[b].State); ra != rb {
				return ra < rb
			}
			return ss[a].Last.After(ss[b].Last)
		})
	}
	sort.SliceStable(out, func(a, b int) bool {
		if ra, rb := fleetReportSectionRank(out[a].Key), fleetReportSectionRank(out[b].Key); ra != rb {
			return ra < rb // then Officers, then Other, last
		}
		if wa, wb := waiting(out[a]), waiting(out[b]); wa != wb {
			return wa
		}
		return latest(out[a]).After(latest(out[b]))
	})
	return out
}

// The page's test hooks.
const (
	FleetReportTestID         = "fleet-report"
	FleetReportRepoAttr       = "data-fleet-report-repo"
	FleetReportSessionAttr    = "data-fleet-report-session"
	FleetReportStateAttr      = "data-fleet-report-state"
	FleetReportFocusAttr      = "data-fleet-report-focus"
	FleetReportEarlierAttr    = "data-fleet-report-earlier"
	FleetReportOfficerAttr    = "data-fleet-report-officer-item"
	FleetReportCoverageTestID = "fleet-report-coverage"
	FleetReportEmptyTestID    = "fleet-report-empty"
)

// RenderFleetReport writes v's page body (the nav document's main).
func RenderFleetReport(w io.Writer, v FleetReportView) error {
	return fleetReportPage(v).Render(w)
}

func fleetReportPage(v FleetReportView) g.Node {
	var body g.Node
	switch {
	case v.Unavailable != "":
		body = P(Class("text-sm text-fg2 "+proseWidth()), g.Attr("role", "status"), g.Text(v.Unavailable))
	case v.Count == 0:
		body = P(Class("text-sm text-fg2 "+proseWidth()), g.Attr("data-testid", FleetReportEmptyTestID),
			g.Text("No session worked in this time."))
	default:
		repos := make([]g.Node, 0, len(v.Repos))
		for i, r := range v.Repos {
			repos = append(repos, fleetReportRepo(i, r, v.Now))
		}
		body = Div(Class("flex flex-col gap-6"), g.Group(repos))
	}
	return Section(Class("flex w-full min-w-0 flex-col gap-4 py-4"), g.Attr("data-testid", FleetReportTestID),
		Div(Class("flex flex-col gap-1 "+proseWidth()),
			H1(Class("text-balance text-base font-semibold text-fg"), g.Text("Work report")),
			P(Class("text-sm text-fg2"), g.Text("What each of your sessions worked on, and what it is doing now, by repository.")),
		),
		fleetReportPicker(v.Window),
		g.If(v.Unavailable == "", fleetReportCoverage(v)),
		body,
	)
}

// fleetReportPicker is the window choice: a GET form back to this page.
func fleetReportPicker(cur string) g.Node {
	opts := make([]g.Node, 0, len(FleetReportWindows))
	for _, w := range FleetReportWindows {
		opts = append(opts, Option(Value(w.Value), g.If(w.Value == cur, Selected()), g.Text(w.Label)))
	}
	return Form(Method("get"), Action(FleetReportPath), Class("flex flex-wrap items-center gap-2 "+proseWidth()),
		Label(For("fleet-report-window"), Class("text-sm text-fg2"), g.Text("Show")),
		Select(ID("fleet-report-window"), Name(FleetReportWindowParam),
			Class("min-h-[44px] rounded-lg bg-s1 px-3 text-sm text-fg ring-1 ring-inset ring-line"), g.Group(opts)),
		Button(Type("submit"), Class("press min-h-[44px] rounded-lg bg-s2 px-4 text-sm font-medium text-fg transition hover:bg-s3"),
			g.Text("Show report")),
	)
}

// fleetReportCoverage is the one line saying how much the report shows, its
// gaps behind an ⓘ.
func fleetReportCoverage(v FleetReportView) g.Node {
	text := plural(v.Count, "session", "sessions") + " worked in this time."
	if v.Count == 0 {
		text = ""
	}
	if v.Omitted > 0 {
		text += " " + plural(v.Omitted, "more was", "more were") + " left out to keep the report short."
	}
	if text == "" && len(v.Gaps) == 0 {
		return g.Group(nil)
	}
	if text == "" {
		text = "Some sessions may be missing."
	}
	return P(Class("flex min-h-[44px] items-center gap-1 text-sm text-fg2 "+proseWidth()), g.Attr("data-testid", FleetReportCoverageTestID),
		Span(Class("min-w-0 flex-1"), g.Text(strings.TrimSpace(text))),
		g.If(len(v.Gaps) > 0, InfoSheet{ID: "fleet-report-gaps", Label: "What this report could not see", Heading: "What this report could not see",
			Lead: "muster could not see everything for this report:", Code: strings.Join(v.Gaps, "\n"), Multiline: true}.Node()),
	)
}

// fleetReportRepo is one repository's section: its name, its counts — how
// many sessions, and how many of them wait on the owner, work or finished —
// and its cards.
func fleetReportRepo(i int, r FleetReportRepo, now time.Time) g.Node {
	key := r.Key
	if key == "" {
		key = "other"
	}
	cards := make([]g.Node, 0, len(r.Sessions))
	for j, s := range r.Sessions {
		cards = append(cards, fleetReportCard(strconv.Itoa(i)+"-"+strconv.Itoa(j), s, now))
	}
	return Section(Class("flex flex-col gap-2"), g.Attr(FleetReportRepoAttr, key), g.Attr("aria-label", r.Name),
		Div(Class("flex flex-col gap-0.5 "+proseWidth()),
			H2(Class("min-w-0 break-words text-sm font-semibold text-fg"), g.Text(r.Name)),
			P(Class("text-xs text-fg2"), g.Text(FleetReportRepoCounts(r.Sessions))),
		),
		Div(Class(NavCardGridClass), g.Group(cards)))
}

// FleetReportRepoCounts is a section's counts in words: "3 sessions: 1
// waiting on you, 1 working now, 1 finished" — a state with none left out.
func FleetReportRepoCounts(sessions []FleetReportSession) string {
	n := make([]int, len(fleetstate.Groups))
	for _, s := range sessions {
		if r := fleetReportStateRank(s.State); r < len(n) {
			n[r]++
		}
	}
	var parts []string
	for i, gr := range fleetstate.Groups {
		if n[i] > 0 {
			parts = append(parts, strconv.Itoa(n[i])+" "+strings.ToLower(gr.Heading))
		}
	}
	text := plural(len(sessions), "session", "sessions")
	if len(parts) > 0 {
		text += ": " + strings.Join(parts, ", ")
	}
	return text
}

// fleetReportStateLabel is a state in the page's words (fleetstate), "" for
// one it does not know.
func fleetReportStateLabel(state string) string {
	for _, gr := range fleetstate.Groups {
		if gr.State == state {
			return gr.Heading
		}
	}
	return ""
}

// fleetReportFocus is a card's current focus: its title, with its age after
// it once it is a day old and muted once it is stale (FocusAgeOf, the one
// rule), and its description. Focus text is a summarizer's output: both are
// drawn through the title rule (textplain.Title: markdown as its reader would
// see it) as text (escaped), never as markup.
//
// 🔴 NOT TWICE IN A ROW: a session's name is often its first focus title,
// frozen, so while it is still on that title the card's heading (name)
// already says it. When the two read the same (both plained, compared
// case-insensitively: sameCardText) the title is left out here — its age and
// its description are still drawn.
//
// led is true when an officer's item leads the card (fleetReportOfficerLead):
// the item stands in the title's place, so the title is left out and the
// description and age are drawn beneath it.
func fleetReportFocus(f *FleetReportFocus, name string, now time.Time, led bool) g.Node {
	if f == nil {
		return g.Group(nil)
	}
	title, desc := textplain.Title(f.Title), textplain.Title(f.Description)
	if title == "" {
		return g.Group(nil)
	}
	named := led || sameCardText(name, title)
	age := FocusAgeOf(f.At, now)
	cls := "flex min-w-0 flex-col gap-1"
	if age.Stale {
		cls += " " + FocusStaleClass
	}
	return Div(Class(cls), g.Attr(FleetReportFocusAttr, ""), g.If(age.Stale, g.Attr("data-focus-stale", "")),
		g.If(!named || age.Text != "", P(Class("flex min-w-0 items-baseline gap-1 text-sm font-medium text-fg"),
			g.If(!named, Span(Class("min-w-0 break-words"), g.Text(title))),
			g.If(age.Text != "", Span(Class("shrink-0 text-xs font-normal text-muted"), g.Attr("data-focus-age", ""),
				g.Attr("title", FocusAgeTooltip(age)), g.Attr("aria-label", FocusAgeTooltip(age)),
				g.Text(strings.TrimSpace(FocusAgeSuffix(age))))),
		)),
		g.If(desc != "", P(Class("break-words text-sm text-fg2"), g.Text(desc))),
	)
}

// sameCardText reports whether a card's name and its plained focus title
// read the same: name through the title rule too (textplain.Title), both
// trimmed, compared case-insensitively. An empty title is never the name.
func sameCardText(name, plainTitle string) bool {
	t := strings.TrimSpace(plainTitle)
	return t != "" && strings.EqualFold(strings.TrimSpace(textplain.Title(name)), t)
}

// fleetReportOfficerLead is an officer's card's lead line — what it is on:
// the item its instance holds ("Working on: <title>", and when it was
// picked up), else its officer's last finished item ("Last: <title>", and
// when it finished); led false, nothing drawn, for neither, or for a session
// that is no officer's — its card leads with its focus title as before. The
// title is a work item's words (internal/api itemTitle: the officer's own
// headline, else its schedule's or kind's words), drawn through the title
// rule, as text.
func fleetReportOfficerLead(o *FleetReportOfficer, now time.Time) (node g.Node, led bool) {
	if o == nil {
		return g.Group(nil), false
	}
	kind, it, words, when := "now", o.Now, "Working on: ", "Picked up "
	if it == nil || textplain.Title(it.Title) == "" {
		kind, it, words, when = "last", o.Last, "Last: ", "Finished "
	}
	if it == nil {
		return g.Group(nil), false
	}
	title := textplain.Title(it.Title)
	if title == "" {
		return g.Group(nil), false
	}
	return Div(Class("flex min-w-0 flex-col gap-0.5"), g.Attr(FleetReportOfficerAttr, kind),
		P(Class("min-w-0 break-words text-sm font-medium text-fg"), g.Text(words+title)),
		g.If(!it.At.IsZero(), P(Class("text-xs text-muted"), g.Raw(RelativeWhenHTML(when, it.At, now)))),
	), true
}

func fleetReportCard(id string, s FleetReportSession, now time.Time) g.Node {
	name := s.Name
	if name == "" {
		name = "A session muster no longer lists"
	}
	// The window's titles but the one drawn at the top (compared RAW, as
	// stored), behind a closed <details>: no script. Each through the title
	// rule, as the current one is.
	var earlier []g.Node
	for _, t := range s.Worked {
		if s.Current != nil && t == s.Current.Title {
			continue
		}
		if pt := textplain.Title(t); pt != "" {
			earlier = append(earlier, Li(Class("text-sm text-fg"), g.Text(pt)))
		}
	}
	var worked g.Node = g.Group(nil)
	if len(earlier) > 0 {
		worked = Details(g.Attr(FleetReportEarlierAttr, ""),
			Summary(Class("flex min-h-[44px] cursor-pointer items-center text-xs font-medium text-fg2"), g.Text("Earlier in this window")),
			Ul(Class("flex list-disc flex-col gap-1 pl-5"), g.Group(earlier)))
	}
	var prs g.Node = g.Group(nil)
	if len(s.PRs) > 0 {
		items := make([]g.Node, 0, len(s.PRs))
		for _, p := range s.PRs {
			items = append(items, Li(Class("text-sm text-fg"), g.Text(p)))
		}
		prs = Ul(Class("flex flex-col gap-1"), g.Group(items))
	}
	label := fleetReportStateLabel(s.State)
	lead, led := fleetReportOfficerLead(s.Officer, now)
	return Article(Class("flex min-w-0 flex-col gap-2 rounded-2xl bg-s1 p-3 ring-1 ring-inset ring-line"), g.Attr(FleetReportSessionAttr, ""),
		g.Attr(FleetReportStateAttr, s.State),
		Div(Class("flex min-h-[44px] items-start gap-1"),
			Div(Class("flex min-w-0 flex-1 flex-col gap-1"),
				H3(Class("min-w-0 break-words text-sm font-semibold text-fg"), g.Text(name)),
				g.If(label != "", Span(Class("w-fit rounded-full bg-s2 px-2 text-xs font-medium text-fg2"), g.Text(label))),
			),
			g.If(s.Where != "", InfoSheet{ID: "fleet-report-where-" + id, Label: "Where this session ran", Heading: "Where it ran",
				Lead: "This session ran here:", Code: s.Where}.Node()),
		),
		lead,
		fleetReportFocus(s.Current, name, now, led),
		P(Class("text-xs text-muted"),
			g.Raw(RelativeWhenHTML("Started ", s.First, now)), g.Text(" · "), g.Raw(RelativeWhenHTML("last active ", s.Last, now))),
		worked,
		prs,
	)
}
