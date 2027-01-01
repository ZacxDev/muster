package api

import (
	"context"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE USAGE PAGE (docs/usage.md): what the owner's chief cost over the last 7
// or 30 days and what muster spared it — daily totals, the messages by source
// and by who handled them (a routing rule, one of muster's own paths, or a
// chief turn), the chief's tokens by what started its turns, the costliest
// senders, and each rule's hits with an estimate of the tokens it saved
// (chiefusage.RuleImpact). Server-rendered, read-only, the owner's own rows.

const usagePath = "/usage"

// usageWindows are the windows the page offers, in days; the first is the
// default.
var usageWindows = []int{7, 30}

func (s *Server) registerUsageRoutes(mux Mux) {
	mux.HandleFunc("GET "+usagePath, s.requireSession(s.handleUsagePage))
}

// usageDays is the request's window (?days=7|30), the default for anything else.
func usageDays(r *http.Request) int {
	n, _ := strconv.Atoi(r.URL.Query().Get("days"))
	for _, d := range usageWindows {
		if n == d {
			return d
		}
	}
	return usageWindows[0]
}

// num is n with thousands separators ("12,345").
// UsageTokensNote is what the totals' ⓘ says about the token counts: the
// footnote the page used to end with (the jargon audit's F070).
const UsageTokensNote = "A token total is a count, not a cost: a cache read costs far less than an input token. " +
	"\"Estimated tokens avoided\" is an estimate, not a measurement: it multiplies a rule's hits by the average of your chief's turns " +
	"for the same plugin and sender before the rule was approved."

// replyWord and messageWord are "reply"/"replies" and "message"/"messages"
// for n.
func replyWord(n int64) string {
	if n == 1 {
		return "reply"
	}
	return "replies"
}

func messageWord(n int64) string {
	if n == 1 {
		return "message"
	}
	return "messages"
}

func num(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// usageTriggerText names a turn trigger for the page.
func usageTriggerText(row chiefusage.TokenRow) string {
	switch row.Trigger {
	case chiefusage.TriggerPlugin:
		return "plugin " + row.Plugin
	case chiefusage.TriggerTaskEvent:
		return "task events (" + row.Plugin + ")"
	case chiefusage.TriggerOwnerChat:
		return "your chat lines"
	case chiefusage.TriggerView:
		return "your lines on a session's view"
	case chiefusage.TriggerAnswer:
		return "your answers to its questions"
	case chiefusage.TriggerHandBack:
		return "routes handed back"
	case chiefusage.TriggerSessionQuestion:
		return "your sessions' questions"
	case chiefusage.TriggerMachine:
		return "the machine message door"
	case chiefusage.TriggerKickoff:
		return "its first turn"
	case chiefusage.TriggerNudgeCheck:
		return "stall checks"
	}
	return "other"
}

// tokensText is t as one line.
func tokensText(t chiefusage.Tokens) string {
	return num(t.Total()) + " tokens (in " + num(t.Input) + " · out " + num(t.Output) + " · cache read " + num(t.CacheRead) +
		" · cache write " + num(t.CacheCreation) + ")"
}

// usageRangeClass and usageRangeSegClass are the range switch and each of its
// segments, in the session view's Chat | Terminal switch's look (ui
// viewToggle): one rounded track, the shown window filled, 44px tall.
const (
	usageRangeClass    = "inline-flex self-start overflow-hidden rounded-lg bg-s2 ring-1 ring-inset ring-line"
	usageRangeSegClass = "press inline-flex min-h-[44px] items-center px-3 text-sm font-semibold transition "
)

func (s *Server) handleUsagePage(w http.ResponseWriter, r *http.Request) {
	if s.ext.ChiefUsage == nil {
		http.NotFound(w, r)
		return
	}
	days := usageDays(r)
	since := time.Now().UTC().AddDate(0, 0, -(days - 1))
	since = time.Date(since.Year(), since.Month(), since.Day(), 0, 0, 0, 0, time.UTC)
	rep, err := s.ext.ChiefUsage.Report(r.Context(), since)
	problem := ""
	if err != nil {
		s.logger.Printf("usage: report: %v", err)
		problem = "The usage could not be read."
	}
	esc := html.EscapeString
	var b strings.Builder
	// The page is CARDS in the card grid (ui.NavCardGridClass): the window
	// and its totals first, then one card per breakdown, so a wide screen
	// shows them side by side instead of one long column.
	b.WriteString(`<div class="flex min-w-0 flex-col gap-4" data-testid="usage-page" data-days="` + strconv.Itoa(days) + `"><div class="` + ui.NavCardGridClass + `">
<section class="` + usageCardClass + `">
<h1 class="text-balance text-base font-semibold text-fg">Usage</h1>
<p class="text-sm text-fg2">What your chief cost.</p>
<nav class="` + usageRangeClass + `" aria-label="Window">
`)
	// THE RANGE IS ONE SEGMENTED SWITCH (UI audit B30): two underlined links,
	// neither marked as the one shown, became the session view's Chat |
	// Terminal look — the shown window filled, aria-current="page".
	for _, d := range usageWindows {
		cur, cls := "", usageRangeSegClass+"text-fg2 hover:bg-s3"
		if d == days {
			cur, cls = ` aria-current="page"`, usageRangeSegClass+"bg-accent text-on-accent"
		}
		b.WriteString(`<a href="` + usagePath + `?days=` + strconv.Itoa(d) + `"` + cur + ` class="` + cls + `" data-usage-window="` +
			strconv.Itoa(d) + `">Last ` + strconv.Itoa(d) + ` days</a>
`)
	}
	b.WriteString("</nav>\n")
	b.WriteString(problemNode(problem))
	t := rep.Totals
	b.WriteString(`<div class="` + flowsCardClass + `" data-testid="usage-totals" data-messages="` + strconv.FormatInt(t.Messages, 10) +
		`" data-by-rule="` + strconv.FormatInt(t.ByRule, 10) + `" data-by-muster="` + strconv.FormatInt(t.ByMuster, 10) +
		`" data-by-chief="` + strconv.FormatInt(t.ByChief, 10) + `" data-turns="` + strconv.FormatInt(t.Turns, 10) +
		`" data-tokens="` + strconv.FormatInt(t.Tokens.Total(), 10) + `">
<div class="flex items-center gap-1"><span class="text-sm font-semibold text-fg">` + num(t.Messages) + ` plugin messages · ` + strconv.FormatInt(t.WithoutChiefPercent(), 10) + `% without your chief</span>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "usage-placed", Label: "How the plugin messages were placed", Heading: "How they were placed",
			Lead: num(t.ByRule) + ` by a rule · ` + num(t.ByMuster) + ` by muster's own paths · ` + num(t.ByChief) + ` by a chief turn` + ruleFallbackText(t.Fallbacks), Inline: true}) + `</div>
<div class="flex items-center gap-1"><span class="text-sm text-fg" data-usage-replies>` + num(t.Turns) + ` chief ` + replyWord(t.Turns) + `</span>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "usage-tokens", Label: "Your chief's token counts", Heading: "Token counts",
			Lead: UsageTokensNote, Code: num(t.Turns) + " chief " + replyWord(t.Turns) + " · " + tokensText(t.Tokens), Inline: true}) + `</div>
`)
	if t.UnknownTurns > 0 {
		b.WriteString(`<span class="text-xs text-fg2">` + num(t.UnknownTurns) + ` of those turns reported no usage (counted as unknown, not free).</span>
`)
	}
	b.WriteString("</div>\n</section>\n")
	s.writeMessageOutcomes(r, &b, since)

	section := func(title, testid string) {
		b.WriteString(`<section class="` + usageCardClass + `"><h2 class="text-sm font-semibold text-fg">` + title + `</h2>
<ul class="flex flex-col gap-2" data-testid="` + testid + `">
`)
	}
	empty := func(n int, what string) {
		if n == 0 {
			b.WriteString(`<li class="text-sm text-fg2">` + what + `</li>`)
		}
	}

	section("By day", "usage-days")
	// A WINDOW WITH NOTHING IN IT IS ONE LINE (UI audit B11), not a card per
	// empty day.
	quiet := true
	for _, d := range rep.Days {
		quiet = quiet && d.Messages == 0 && d.Turns == 0
	}
	if quiet {
		b.WriteString(`<li class="text-sm text-fg2" data-usage-days-empty>Nothing in the last ` + strconv.Itoa(days) + ` days.</li>`)
	}
	for i := len(rep.Days) - 1; i >= 0 && !quiet; i-- {
		d := rep.Days[i]
		b.WriteString(`<li class="` + flowsCardClass + `" data-usage-day="` + d.Day.Format("2006-01-02") + `">
<span class="text-sm font-semibold text-fg">` + d.Day.Format("Mon 2 Jan") + `</span>
<div class="flex items-center gap-1"><span class="text-xs text-fg2" data-usage-day-messages>` + num(d.Messages) + ` ` + messageWord(d.Messages) + `</span>` +
			ui.InfoSheetHTML(ui.InfoSheet{ID: "usage-day-" + d.Day.Format("2006-01-02"), Label: "Breakdown of " + d.Day.Format("Mon 2 Jan"), Heading: d.Day.Format("Mon 2 Jan"),
				Lead: "Placed by a rule, by muster's own paths and by your chief; your chief's replies and their tokens:",
				Code: num(d.ByRule) + " rule · " + num(d.ByMuster) + " muster · " + num(d.ByChief) + " chief · " + num(d.Turns) + " " + replyWord(d.Turns) + " · " + num(d.Tokens.Total()) + " tokens", Inline: true}) + `</div>
</li>
`)
	}
	b.WriteString("</ul></section>\n")

	section("Messages by source", "usage-sources")
	empty(len(rep.Sources), "No plugin messages in this window.")
	for _, src := range rep.Sources {
		b.WriteString(`<li class="` + flowsCardClass + `" data-usage-source="` + esc(src.Plugin) + `">
<span class="break-words text-sm font-semibold text-fg">` + esc(src.Plugin) + ` · ` + num(src.Messages) + `</span>
<span class="text-xs text-fg2">` + num(src.ByRule) + ` by a rule · ` + num(src.ByMuster) + ` by muster · ` + num(src.ByChief) + ` by a chief turn</span>
</li>
`)
	}
	b.WriteString("</ul></section>\n")

	section("Chief tokens by source", "usage-by-source")
	empty(len(rep.BySource), "No chief turns in this window.")
	for _, row := range rep.BySource {
		b.WriteString(`<li class="` + flowsCardClass + `" data-usage-trigger="` + esc(row.Trigger) + `" data-usage-plugin="` + esc(row.Plugin) + `">
<span class="break-words text-sm font-semibold text-fg">` + esc(usageTriggerText(row)) + ` · ` + num(row.Turns) + ` turns</span>
<span class="text-xs text-fg2">` + esc(tokensText(row.Tokens)) + `</span>
</li>
`)
	}
	b.WriteString("</ul></section>\n")

	section("Costliest senders", "usage-senders")
	empty(len(rep.TopSenders), "No plugin message reached your chief in this window.")
	for _, row := range rep.TopSenders {
		b.WriteString(`<li class="` + flowsCardClass + `" data-usage-sender="` + esc(row.Sender) + `">
<span class="break-words text-sm font-semibold text-fg">` + esc(row.Sender) + ` <span class="font-mono text-xs text-fg2">` + esc(row.Plugin) + `</span></span>
<span class="text-xs text-fg2">` + num(row.Turns) + ` turns · ` + esc(tokensText(row.Tokens)) + `</span>
</li>
`)
	}
	b.WriteString("</ul></section>\n")

	section("Rules", "usage-rules")
	empty(len(rep.Rules), "No approved routing rules.")
	for _, ri := range rep.Rules {
		est := "estimated tokens avoided: none to estimate from (no chief turn for these messages before the rule)"
		if ri.BeforeTurns > 0 {
			est = "estimated tokens avoided: about " + num(ri.Avoided) + " (an estimate, not a measurement: " + num(ri.AvgBefore) +
				" a turn, averaged over " + num(ri.BeforeTurns) + " turns before it)"
		}
		b.WriteString(`<li class="` + flowsCardClass + `" data-usage-rule="` + strconv.FormatInt(ri.RuleID, 10) + `" data-avoided="` + strconv.FormatInt(ri.Avoided, 10) + `">
<span class="break-words text-sm font-semibold text-fg">Rule #` + strconv.FormatInt(ri.RuleID, 10) + ` <span class="font-mono text-xs text-fg2">` + esc(ri.Plugin) + `</span> · ` + esc(ri.State) + `</span>
<span class="text-xs text-fg2">` + num(ri.Hits) + hitWord(ri.Hits) + ` in this window (` + num(ri.HitsAll) + ` in all) · ` + esc(est) + `</span>
</li>
`)
	}
	b.WriteString("</ul></section>\n")
	s.writeChiefSessionsUsage(r, &b, since)
	b.WriteString(`</div><div class="flex flex-wrap gap-4">
<a href="` + routingRulesPath + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Routing rules</a>
<a href="` + answersPath + `" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Answers</a>
</div></div>`)
	s.writeNavDocument(w, r, http.StatusOK, "Usage", "", false, b.String())
}

// messageOutcomeStore counts what came of the owner's messages (plugins.PGStore).
type messageOutcomeStore interface {
	MessageOutcomes(ctx context.Context, since time.Time) (plugins.MessageOutcomes, error)
}

// writeMessageOutcomes writes what came of the window's plugin messages: one count each.
func (s *Server) writeMessageOutcomes(r *http.Request, b *strings.Builder, since time.Time) {
	st, ok := s.ext.Plugins.(messageOutcomeStore)
	if !ok {
		return
	}
	o, err := st.MessageOutcomes(r.Context(), since)
	b.WriteString(`<section class="` + usageCardClass + `" data-testid="usage-outcomes"><h2 class="text-sm font-semibold text-fg">What came of your messages</h2>
`)
	if err != nil {
		s.logger.Printf("usage: what came of the messages: %v", err)
		b.WriteString(problemNode("What came of your messages could not be read.") + "</section>\n")
		return
	}
	b.WriteString(`<ul class="flex flex-col gap-2">
`)
	for _, l := range []struct {
		key, text string
		n         int64
	}{
		{"straight", "Went straight to a session", o.Straight},
		{"placed", "Placed by a rule or by muster", o.Placed},
		{"chief", "Dealt with by your chief", o.Chief},
		{"settled", "Needed nothing", o.Settled},
		{"unhandled", "Not dealt with", o.Unhandled},
		{"waiting", "Still waiting", o.Waiting},
	} {
		b.WriteString(`<li class="flex items-center justify-between gap-3 text-sm text-fg" data-outcome="` + l.key + `" data-count="` +
			strconv.FormatInt(l.n, 10) + `"><span>` + l.text + `</span><span class="font-semibold">` + num(l.n) + `</span></li>
`)
	}
	b.WriteString("</ul></section>\n")
}

// writeChiefSessionsUsage writes the "Chief sessions on OpenRouter" section
// (docs/usage.md): today's spend against the daily cap, the window by day, and
// each session's model, turns, tokens and USD — from chief_session_llm_usage,
// the proxy's own booking of the provider-reported cost. Nothing when the
// server does not serve those sessions.
func (s *Server) writeChiefSessionsUsage(r *http.Request, b *strings.Builder, since time.Time) {
	cs := s.chiefSessions
	if cs == nil {
		return
	}
	rep, err := cs.store.SessionLLMReport(r.Context(), since)
	b.WriteString(`<section class="` + usageCardClass + `"><h2 class="text-sm font-semibold text-fg">Chief sessions on OpenRouter</h2>
<div class="flex flex-col gap-2" data-testid="usage-chief-sessions">
`)
	if err != nil {
		s.logger.Printf("usage: chief sessions report: %v", err)
		b.WriteString(problemNode("The chief sessions' spend could not be read."))
		b.WriteString("</div></section>\n")
		return
	}
	capText := "no per-session cap"
	if cs.sessionUSD > 0 {
		capText = "a session may spend " + usd(cs.sessionUSD)
	}
	b.WriteString(`<div class="` + flowsCardClass + `" data-testid="usage-chief-sessions-today" data-spent="` + strconv.FormatFloat(rep.Today, 'f', 6, 64) +
		`" data-cap="` + strconv.FormatFloat(cs.dailyUSD, 'f', 2, 64) + `">
<span class="text-sm font-semibold text-fg">Today ` + usd(rep.Today) + ` of ` + usd(cs.dailyUSD) + ` (UTC day; resets at 00:00 UTC)</span>
<span class="text-xs text-fg2">` + capText + `. Booked from the cost OpenRouter reported for each request.</span>
</div>
<ul class="flex flex-col gap-2" data-testid="usage-chief-sessions-days">
`)
	for i := len(rep.Days) - 1; i >= 0; i-- {
		d := rep.Days[i]
		b.WriteString(`<li class="` + flowsCardClass + `" data-chief-sessions-day="` + d.Day.Format("2006-01-02") + `" data-usd="` +
			strconv.FormatFloat(d.CostUSD, 'f', 6, 64) + `">
<span class="text-sm text-fg">` + d.Day.Format("Mon 2 Jan") + ` · ` + usd(d.CostUSD) + ` · ` + num(d.Requests) + ` requests</span>
</li>
`)
	}
	b.WriteString(`</ul>
<ul class="flex flex-col gap-2" data-testid="usage-chief-sessions-list">
`)
	if len(rep.Sessions) == 0 {
		b.WriteString(`<li class="text-sm text-fg2">No chief session spent on OpenRouter in this window.</li>`)
	}
	esc := html.EscapeString
	for _, row := range rep.Sessions {
		b.WriteString(`<li class="` + flowsCardClass + `" data-chief-session="` + strconv.FormatInt(row.SessionID, 10) + `" data-usd="` +
			strconv.FormatFloat(row.CostUSD, 'f', 6, 64) + `" data-turns="` + strconv.FormatInt(row.Turns, 10) + `">
<span class="break-words text-sm font-semibold text-fg">Session #` + strconv.FormatInt(row.SessionID, 10) + ` <span class="font-mono text-xs text-fg2">` +
			esc(row.Model) + `</span> · ` + usd(row.CostUSD) + `</span>
<span class="text-xs text-fg2">` + num(row.Turns) + ` turns · ` + num(row.Requests) + ` requests · ` + esc(tokensText(row.Tokens)) + `</span>
</li>
`)
	}
	b.WriteString("</ul>\n</div></section>\n")
}

// usageCardClass is one card of the Usage page.
const usageCardClass = "flex min-w-0 flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line"

// usd is a dollar amount for the page: cents, or four places under a dollar.
func usd(v float64) string {
	if v < 1 {
		return "$" + strconv.FormatFloat(v, 'f', 4, 64)
	}
	return "$" + strconv.FormatFloat(v, 'f', 2, 64)
}

// ruleFallbackText is the totals line's note on rule fallbacks ("" for none).
func ruleFallbackText(n int64) string {
	if n == 0 {
		return ""
	}
	return " (" + num(n) + " matched a rule whose session was unavailable)"
}

// hitWord is " hit" for one, " hits" for any other count.
func hitWord(n int64) string {
	if n == 1 {
		return " hit"
	}
	return " hits"
}
