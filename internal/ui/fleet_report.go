package ui

import (
	"io"
	"strconv"
	"strings"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"
)

// ---------------------------------------------------------------------------
// THE WORK REPORT'S PAGE (internal/api fleet_report_read.go; docs/cli.md
// "The fleet report with no chief turn"): the report the chief's fleet_report tool answers, for a
// window the owner picks, drawn by muster with no chief turn — every session
// that worked in the window, grouped by what it is doing now, most recently
// active first.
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
	// Groups are the sessions by state: waiting on the owner, working now,
	// finished — each most recently active first. An empty group is not drawn.
	Groups []FleetReportGroup
	// Count is how many sessions are drawn; Omitted how many more the report
	// left out.
	Count, Omitted int
	// Gaps are what the report could not see, in its own words: drawn only
	// inside the coverage ⓘ.
	Gaps []string
	// Now is when the report was read: the relative times' fallback.
	Now time.Time
}

// FleetReportGroup is one state's sessions.
type FleetReportGroup struct {
	Key, Heading string
	Sessions     []FleetReportSession
}

// FleetReportSession is one session's card.
type FleetReportSession struct {
	Name, Project string
	First, Last   time.Time
	// Worked is its focus titles in the window, oldest first.
	Worked []string
	// PRs are its pull requests in words ("Pull request #12 in acme/widget").
	PRs []string
	// Where is where it ran (a computer's name, a window's address): drawn
	// only in the row's ⓘ. "" draws no ⓘ.
	Where string
}

// The page's test hooks.
const (
	FleetReportTestID         = "fleet-report"
	FleetReportGroupAttr      = "data-fleet-report-group"
	FleetReportSessionAttr    = "data-fleet-report-session"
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
		groups := make([]g.Node, 0, len(v.Groups))
		for _, gr := range v.Groups {
			groups = append(groups, fleetReportGroup(gr, v.Now))
		}
		body = Div(Class("flex flex-col gap-4"), g.Group(groups))
	}
	return Section(Class("flex w-full min-w-0 flex-col gap-4 py-4"), g.Attr("data-testid", FleetReportTestID),
		Div(Class("flex flex-col gap-1 "+proseWidth()),
			H1(Class("text-balance text-base font-semibold text-fg"), g.Text("Work report")),
			P(Class("text-sm text-fg2"), g.Text("What each of your sessions worked on, and what it is doing now.")),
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

func fleetReportGroup(gr FleetReportGroup, now time.Time) g.Node {
	cards := make([]g.Node, 0, len(gr.Sessions))
	for i, s := range gr.Sessions {
		cards = append(cards, fleetReportCard(gr.Key+"-"+strconv.Itoa(i), s, now))
	}
	return Section(Class("flex flex-col gap-2"), g.Attr(FleetReportGroupAttr, gr.Key), g.Attr("aria-label", gr.Heading),
		morningHeading(gr.Heading, len(gr.Sessions)),
		Div(Class(NavCardGridClass), g.Group(cards)))
}

func fleetReportCard(id string, s FleetReportSession, now time.Time) g.Node {
	name := s.Name
	if name == "" {
		name = "A session muster no longer lists"
	}
	var worked g.Node = g.Group(nil)
	if len(s.Worked) > 0 {
		items := make([]g.Node, 0, len(s.Worked))
		for _, t := range s.Worked {
			items = append(items, Li(Class("text-sm text-fg"), g.Text(t)))
		}
		worked = Div(Class("flex flex-col gap-1"),
			P(Class("text-xs font-medium text-fg2"), g.Text("Worked on")),
			Ul(Class("flex list-disc flex-col gap-1 pl-5"), g.Group(items)))
	}
	var prs g.Node = g.Group(nil)
	if len(s.PRs) > 0 {
		items := make([]g.Node, 0, len(s.PRs))
		for _, p := range s.PRs {
			items = append(items, Li(Class("text-sm text-fg"), g.Text(p)))
		}
		prs = Ul(Class("flex flex-col gap-1"), g.Group(items))
	}
	return Article(Class("flex min-w-0 flex-col gap-2 rounded-2xl bg-s1 p-3 ring-1 ring-inset ring-line"), g.Attr(FleetReportSessionAttr, ""),
		Div(Class("flex min-h-[44px] items-start gap-1"),
			Div(Class("flex min-w-0 flex-1 flex-col"),
				H3(Class("min-w-0 break-words text-sm font-semibold text-fg"), g.Text(name)),
				g.If(s.Project != "", P(Class("min-w-0 truncate text-xs text-fg2"), g.Text("Project: "+s.Project))),
			),
			g.If(s.Where != "", InfoSheet{ID: "fleet-report-where-" + id, Label: "Where this session ran", Heading: "Where it ran",
				Lead: "This session ran here:", Code: s.Where}.Node()),
		),
		P(Class("text-xs text-muted"),
			g.Raw(RelativeWhenHTML("Started ", s.First, now)), g.Text(" · "), g.Raw(RelativeWhenHTML("last active ", s.Last, now))),
		worked,
		prs,
	)
}
