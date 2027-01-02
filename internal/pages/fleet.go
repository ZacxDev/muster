package pages

import (
	"html"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/siteroutes"
)

// ---------------------------------------------------------------------------
// THE FLEET BLOCKS (docs/pages.md "Sessions and officers"): read-only cards a
// fleet report is made of, drawn for a phone first.
//
//   - session: ONE session's card (Block.Session): its name, a chip for its
//     state (waiting on you, busy, idle), its host, a one-line status, when
//     it was last active, an "Open session" link, and its owner's latest
//     message — a native <details> whose summary is that message; opened, it
//     is every message, newest first, in a list that scrolls on its own, a
//     nudge dimmed and tagged "Nudge", and the summary turns into "Close".
//   - fleet: sessions (Block.Sessions) grouped by state in a fixed order —
//     waiting on you, busy, idle — each group headed by its count, each
//     session drawn by THE SAME card as a session block (sessionCard). A
//     group with no sessions is left out; a fleet with none says "No
//     sessions".
//   - officers: officer cards (Block.Officers), in order: its name, a chip
//     for its mode (live, shadow) and one for whether it runs (Running,
//     Held), its model, today's spend against its daily budget as a bar
//     (over budget: full, the bad colour and the words "Over budget"), its
//     24-hour and 7-day cost and 24-hour tokens, and a link.
//
// Like the display blocks they take no id, send nothing and run no script
// (HasHTML false). Every word on them is plain text, escaped; a session's
// messages keep their line breaks (CSS). A state, a mode and running are
// told in words on their chip, never by colour alone. A card's url is a path
// naming one of muster's screens or an http(s) address (cardURL), as the
// shell opens a link (pageOpenJS).
// ---------------------------------------------------------------------------

// A session's states (SessionCard.State), in the order a fleet groups them.
const (
	SessionWaiting = "waiting"
	SessionBusy    = "busy"
	SessionIdle    = "idle"
)

// sessionStates is every state, in a fleet's order.
var sessionStates = []string{SessionWaiting, SessionBusy, SessionIdle}

// sessionStateWords is each state's words: its chip and its fleet group.
var sessionStateWords = map[string]string{SessionWaiting: "Waiting on you", SessionBusy: "Busy", SessionIdle: "Idle"}

// An officer's modes (OfficerCard.Mode).
const (
	OfficerLive   = "live"
	OfficerShadow = "shadow"
)

// SessionCard is one session of a session block (Block.Session) or of a
// fleet (Block.Sessions).
type SessionCard struct {
	// Name is required: one line.
	Name string `json:"name"`
	// State is required: SessionWaiting, SessionBusy or SessionIdle.
	State string `json:"state"`
	// Host is the computer it runs on (one line).
	Host string `json:"host,omitempty"`
	// Status is one line of what it is doing.
	Status string `json:"status,omitempty"`
	// LastActive is when it last did anything (RFC 3339).
	LastActive string `json:"last_active,omitempty"`
	// URL is where "Open session" goes (cardURL).
	URL string `json:"url,omitempty"`
	// Messages are its owner's messages, in any order: drawn newest first.
	Messages []SessionMessage `json:"messages,omitempty"`
}

// SessionMessage is one message of a session's owner: its text (plain words,
// line breaks kept), when it was sent (RFC 3339), and whether it was a nudge
// (an automatic "Continue"), drawn dimmed.
type SessionMessage struct {
	Text  string `json:"text"`
	At    string `json:"at"`
	Nudge bool   `json:"nudge,omitempty"`
}

// OfficerCard is one officer of an officers block (Block.Officers). Running
// is a pointer so a card that leaves it out is refused rather than drawn
// "Held"; the money and tokens are pointers so 0 is told from "not given".
type OfficerCard struct {
	Name        string   `json:"name"`
	Mode        string   `json:"mode"`
	Running     *bool    `json:"running,omitempty"`
	SpendToday  *float64 `json:"spend_today,omitempty"`
	BudgetDaily *float64 `json:"budget_daily,omitempty"`
	Cost24h     *float64 `json:"cost_24h,omitempty"`
	Cost7d      *float64 `json:"cost_7d,omitempty"`
	Tokens24h   *int64   `json:"tokens_24h,omitempty"`
	Model       string   `json:"model,omitempty"`
	URL         string   `json:"url,omitempty"`
}

// maxCardMoney bounds a card's dollar amount: a larger one is a mistake, not
// a spend.
const maxCardMoney = 1e9

// cardURL checks a card's url: trimmed, at most MaxCardURLBytes, no space or
// control character, and either an absolute http(s) address with a host, or
// a path of this server — one "/", then neither "/" nor "\" — whose first
// segment names one of muster's screens (siteroutes.IsPath, the very check
// the shell makes before it opens a link: pageOpenJS). Where the routes are
// not known (siteroutes unset: a host checking a file), the path's shape is
// checked alone. javascript:, data:, //host and a relative name are refused.
func cardURL(s *string, what string) error {
	*s = strings.TrimSpace(*s)
	u := *s
	if u == "" {
		return nil
	}
	if len(u) > MaxCardURLBytes {
		return invalid("%s is longer than %d bytes", what, MaxCardURLBytes)
	}
	for i := 0; i < len(u); i++ {
		if c := u[i]; c <= 0x20 || c == 0x7f {
			return invalid("%s holds a space or a control character", what)
		}
	}
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "http://") || strings.HasPrefix(low, "https://") {
		p, err := url.Parse(u)
		if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			return invalid("%s %q is not an http(s) address", what, cutRunes(u, 60))
		}
		return nil
	}
	if len(u) < 2 || u[0] != '/' || u[1] == '/' || u[1] == '\\' {
		return invalid("%s %q is not a path of this server (such as /agents/12) or an http(s) address", what, cutRunes(u, 60))
	}
	if siteroutes.Segments() != nil && !siteroutes.IsPath(u) {
		return invalid("%s %q names no screen of this server (a path such as /agents/12, or an http(s) address)", what, cutRunes(u, 60))
	}
	return nil
}

// cardTime checks an RFC 3339 time of a card (trimmed; "" when optional).
func cardTime(s *string, what string) error {
	*s = strings.TrimSpace(*s)
	if *s == "" {
		return nil
	}
	if _, err := time.Parse(time.RFC3339, *s); err != nil {
		return invalid("%s %q is not an RFC 3339 time (such as 2026-12-06T14:05:00Z)", what, cutRunes(*s, 40))
	}
	return nil
}

// cardMoney checks a dollar amount of a card: not negative, not absurd.
func cardMoney(v *float64, what string) error {
	switch {
	case v == nil:
		return nil
	case *v < 0:
		return invalid("%s is negative", what)
	case *v > maxCardMoney:
		return invalid("%s is larger than %d", what, int64(maxCardMoney))
	}
	return nil
}

// validateSession checks and cleans one session; where names it in a
// refusal ("the session", "session 3").
func validateSession(c *SessionCard, where string) error {
	if err := plainText(&c.Name, MaxDisplayTitleRunes, where+": the name"); err != nil {
		return err
	}
	if c.Name == "" {
		return invalid("%s needs a name", where)
	}
	switch {
	case c.State == "":
		return invalid("%s needs a state: waiting, busy or idle", where)
	case !contains(sessionStates, c.State):
		return invalid("%s: state %q is not waiting, busy or idle", where, cutRunes(c.State, 40))
	}
	if err := plainText(&c.Host, maxCardShortRunes, where+": the host"); err != nil {
		return err
	}
	if err := plainText(&c.Status, MaxCardLineRunes, where+": the status"); err != nil {
		return err
	}
	if err := cardTime(&c.LastActive, where+": last_active"); err != nil {
		return err
	}
	if err := cardURL(&c.URL, where+": the url"); err != nil {
		return err
	}
	if len(c.Messages) > MaxSessionMessages {
		return invalid("%s has %d messages; a session holds at most %d (keep the newest)", where, len(c.Messages), MaxSessionMessages)
	}
	for i := range c.Messages {
		m := &c.Messages[i]
		at := where + ": message " + strconv.Itoa(i+1)
		text, err := chatText(at+": the text", m.Text)
		if err != nil {
			return err
		}
		m.Text = text
		switch {
		case m.Text == "":
			return invalid("%s needs text", at)
		case strings.TrimSpace(m.At) == "":
			return invalid("%s needs at: when it was sent (RFC 3339)", at)
		}
		if err := cardTime(&m.At, at+": at"); err != nil {
			return err
		}
	}
	return nil
}

func validateSessionBlock(b *Block) error {
	if b.Session == nil {
		return invalid("a session block needs session: {name, state, host?, status?, last_active?, url?, messages?}")
	}
	return validateSession(b.Session, "the session")
}

func validateFleet(b *Block) error {
	if len(b.Sessions) > MaxFleetSessions {
		return invalid("a fleet has at most %d sessions (this one has %d)", MaxFleetSessions, len(b.Sessions))
	}
	if err := plainText(&b.Label, MaxDisplayTitleRunes, "the label"); err != nil {
		return err
	}
	for i := range b.Sessions {
		if err := validateSession(&b.Sessions[i], "session "+strconv.Itoa(i+1)); err != nil {
			return err
		}
	}
	return nil
}

func validateOfficers(b *Block) error {
	if len(b.Officers) > MaxOfficers {
		return invalid("an officers block has at most %d officers (this one has %d)", MaxOfficers, len(b.Officers))
	}
	if err := plainText(&b.Label, MaxDisplayTitleRunes, "the label"); err != nil {
		return err
	}
	for i := range b.Officers {
		o := &b.Officers[i]
		where := "officer " + strconv.Itoa(i+1)
		if err := plainText(&o.Name, MaxDisplayTitleRunes, where+": the name"); err != nil {
			return err
		}
		switch {
		case o.Name == "":
			return invalid("%s needs a name", where)
		case o.Mode == "":
			return invalid("%s needs a mode: live or shadow", where)
		case o.Mode != OfficerLive && o.Mode != OfficerShadow:
			return invalid("%s: mode %q is not live or shadow", where, cutRunes(o.Mode, 40))
		case o.Running == nil:
			return invalid("%s needs running: true (Running) or false (Held)", where)
		case o.Tokens24h != nil && *o.Tokens24h < 0:
			return invalid("%s: tokens_24h is negative", where)
		}
		for _, m := range []struct {
			v    *float64
			name string
		}{{o.SpendToday, "spend_today"}, {o.BudgetDaily, "budget_daily"}, {o.Cost24h, "cost_24h"}, {o.Cost7d, "cost_7d"}} {
			if err := cardMoney(m.v, where+": "+m.name); err != nil {
				return err
			}
		}
		if err := plainText(&o.Model, maxCardShortRunes, where+": the model"); err != nil {
			return err
		}
		if err := cardURL(&o.URL, where+": the url"); err != nil {
			return err
		}
	}
	return nil
}

// HasFleet reports whether blocks hold a fleet block (so the content
// document carries fleetCSS).
func HasFleet(blocks []Block) bool {
	for _, b := range blocks {
		switch b.Type {
		case BlockSession, BlockFleet, BlockOfficers:
			return true
		}
	}
	return false
}

// cardWhen is t in words through o.When (the server's ui.RelativeWhen
// against the request's now: "5 min ago"), in a <time> whose datetime is the
// exact instant; without o.When, the day ("on Dec 6, 2026"). s was checked
// (cardTime).
func cardWhen(s string, o RenderOptions) string {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return ""
	}
	words := "on " + t.UTC().Format("Jan 2, 2006")
	if o.When != nil {
		words = o.When(t)
	}
	return `<time datetime="` + t.UTC().Format(time.RFC3339) + `">` + html.EscapeString(words) + `</time>`
}

// sessionMessagesNewestFirst is c's messages, newest first; two of the same
// time keep the later-written first (a list is written oldest first).
func sessionMessagesNewestFirst(c SessionCard) []SessionMessage {
	type m struct {
		SessionMessage
		t time.Time
		i int
	}
	ms := make([]m, 0, len(c.Messages))
	for i, x := range c.Messages {
		t, _ := time.Parse(time.RFC3339, x.At)
		ms = append(ms, m{x, t, i})
	}
	sort.SliceStable(ms, func(a, b int) bool {
		if !ms[a].t.Equal(ms[b].t) {
			return ms[a].t.After(ms[b].t)
		}
		return ms[a].i > ms[b].i
	})
	out := make([]SessionMessage, len(ms))
	for i := range ms {
		out[i] = ms[i].SessionMessage
	}
	return out
}

// latestMessage is the message a card shows: the newest that is not a nudge,
// or, when every one is a nudge, the newest nudge. msgs are newest first.
func latestMessage(msgs []SessionMessage) SessionMessage {
	for _, m := range msgs {
		if !m.Nudge {
			return m
		}
	}
	return msgs[0]
}

// chip is a chip of kind (its colour role) saying words.
func chip(kind, words string) string {
	return `<span class="mp-chip mp-chip-` + kind + `">` + html.EscapeString(words) + `</span>`
}

// cardOpen is a card's link, "Open session" or "Open officer", or "".
func cardOpen(href, words, name string) string {
	if href == "" {
		return ""
	}
	return `<a class="mp-card-open" href="` + html.EscapeString(href) + `">` + words + `<span class="mp-sr">: ` + html.EscapeString(name) + `</span></a>`
}

// sessionCard is ONE session's card: a session block's and every item of a
// fleet's (there is no other).
func sessionCard(c SessionCard, o RenderOptions) string {
	esc := html.EscapeString
	var out strings.Builder
	out.WriteString(`<article class="mp-card mp-session mp-state-` + c.State + `" aria-label="` + esc(c.Name) + `">`)
	out.WriteString(`<div class="mp-card-head"><p class="mp-card-name mp-trunc" title="` + esc(c.Name) + `">` + esc(c.Name) + `</p>` +
		chip(c.State, sessionStateWords[c.State]) + `</div>`)
	var meta []string
	if c.Host != "" {
		meta = append(meta, `<span class="mp-session-host">`+esc(c.Host)+`</span>`)
	}
	if c.LastActive != "" {
		meta = append(meta, `Active `+cardWhen(c.LastActive, o))
	}
	if len(meta) > 0 {
		out.WriteString(`<p class="mp-card-meta mp-trunc">` + strings.Join(meta, `<span aria-hidden="true"> · </span>`) + `</p>`)
	}
	if c.Status != "" {
		out.WriteString(`<p class="mp-session-status mp-clamp">` + esc(c.Status) + `</p>`)
	}
	if len(c.Messages) == 0 {
		out.WriteString(`<p class="mp-session-none">No messages yet</p>`)
	} else {
		msgs := sessionMessagesNewestFirst(c)
		last := latestMessage(msgs)
		nudge := ""
		if last.Nudge {
			nudge = " mp-msg-nudge"
		}
		n := strconv.Itoa(len(msgs))
		all := "1 message"
		if len(msgs) != 1 {
			all = "All " + n + " messages"
		}
		out.WriteString(`<details class="mp-session-history"><summary>` +
			`<span class="mp-session-latest` + nudge + `"><span class="mp-sr">Latest message: </span>` +
			`<span class="mp-msg-text mp-clamp">` + esc(last.Text) + `</span>` +
			`<span class="mp-msg-when">` + cardWhen(last.At, o) + ` · ` + all + `</span></span>` +
			`<span class="mp-session-close">Close</span></summary>` +
			`<ol class="mp-session-msgs" tabindex="0" aria-label="Messages, newest first">`)
		for _, m := range msgs {
			cls, tag := "mp-msg", ""
			if m.Nudge {
				cls += " mp-msg-nudge"
				tag = `<span class="mp-msg-tag">Nudge</span> `
			}
			out.WriteString(`<li class="` + cls + `"><p class="mp-msg-text mp-wrap">` + esc(m.Text) + `</p>` +
				`<p class="mp-msg-when">` + tag + cardWhen(m.At, o) + `</p></li>`)
		}
		out.WriteString(`</ol></details>`)
	}
	out.WriteString(cardOpen(c.URL, "Open session", c.Name))
	out.WriteString(`</article>`)
	return out.String()
}

// renderSessionBlock is a session block: its one card.
func renderSessionBlock(b Block, o RenderOptions) string {
	return `<section class="mp-block mp-session-block">` + sessionCard(*b.Session, o) + `</section>`
}

// renderFleet is a fleet: its label, then per state in sessionStates'
// order that has any sessions, a heading of the state's words and its count,
// and its sessions' cards in the order given; "No sessions" for none.
func renderFleet(b Block, o RenderOptions) string {
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-fleet" aria-label="` + html.EscapeString(cmpLabel(b.Label, "Sessions")) + `">`)
	if b.Label != "" {
		out.WriteString(`<p class="mp-label">` + html.EscapeString(b.Label) + `</p>`)
	}
	if len(b.Sessions) == 0 {
		out.WriteString(`<p class="mp-empty">No sessions</p>`)
	}
	for _, state := range sessionStates {
		var group []SessionCard
		for _, c := range b.Sessions {
			if c.State == state {
				group = append(group, c)
			}
		}
		if len(group) == 0 {
			continue
		}
		out.WriteString(`<h3 class="mp-fleet-group mp-state-` + state + `">` + sessionStateWords[state] +
			` <span class="mp-count">` + strconv.Itoa(len(group)) + `</span></h3><ul class="mp-cards" role="list">`)
		for _, c := range group {
			out.WriteString(`<li>` + sessionCard(c, o) + `</li>`)
		}
		out.WriteString(`</ul>`)
	}
	out.WriteString(`</section>`)
	return out.String()
}

// cmpLabel is label, or def when it is "".
func cmpLabel(label, def string) string {
	if label != "" {
		return label
	}
	return def
}

// money is a dollar amount: "$1,234.50".
func money(v float64) string {
	s := strconv.FormatFloat(math.Round(v*100)/100, 'f', 2, 64)
	whole, frac, _ := strings.Cut(s, ".")
	var b strings.Builder
	for i, r := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return "$" + b.String() + "." + frac
}

// tokens is a token count in short words: "950", "12.3k", "1.2M".
func tokens(n int64) string {
	short := func(v float64, unit string) string {
		return strings.TrimSuffix(strconv.FormatFloat(math.Round(v*10)/10, 'f', 1, 64), ".0") + unit
	}
	switch {
	case n < 1000:
		return strconv.FormatInt(n, 10)
	case n < 999_950:
		return short(float64(n)/1e3, "k")
	}
	return short(float64(n)/1e6, "M")
}

// budgetBar is an officer's spend today against its daily budget:
//   - a budget over 0 and a spend: a bar filled to spend/budget (at most
//     full) and "$2.10 of $5.00 today"; spent past the budget, the bar is
//     full in the over colour (mp-budget-over) and says "Over budget";
//   - a spend and no budget (absent or 0): "$2.10 today · no daily budget",
//     no bar;
//   - a budget and no spend: "Budget $5.00 a day", no bar;
//   - neither: "".
//
// The bar is decorative (aria-hidden): the words say it.
func budgetBar(o OfficerCard) string {
	hasBudget := o.BudgetDaily != nil && *o.BudgetDaily > 0
	switch {
	case o.SpendToday == nil && !hasBudget:
		return ""
	case o.SpendToday == nil:
		return `<div class="mp-budget mp-budget-none"><p class="mp-budget-text">Budget ` + money(*o.BudgetDaily) + ` a day</p></div>`
	case !hasBudget:
		return `<div class="mp-budget mp-budget-none"><p class="mp-budget-text">` + money(*o.SpendToday) + ` today · no daily budget</p></div>`
	}
	spend, budget := *o.SpendToday, *o.BudgetDaily
	pct := int(math.Round(spend / budget * 100))
	cls, flag := "mp-budget", ""
	if spend > budget {
		cls += " mp-budget-over"
		flag = ` <strong class="mp-budget-flag">Over budget</strong>`
	}
	if pct > 100 {
		pct = 100
	}
	return `<div class="` + cls + `"><div class="mp-budget-bar" aria-hidden="true"><span class="mp-budget-fill" style="width:` + strconv.Itoa(pct) + `%"></span></div>` +
		`<p class="mp-budget-text">` + money(spend) + ` of ` + money(budget) + ` today` + flag + `</p></div>`
}

// officerCard is one officer's card.
func officerCard(c OfficerCard) string {
	esc := html.EscapeString
	var out strings.Builder
	run, runWords := "held", "Held"
	if c.Running != nil && *c.Running {
		run, runWords = "running", "Running"
	}
	modeWords := "Live"
	if c.Mode == OfficerShadow {
		modeWords = "Shadow"
	}
	out.WriteString(`<article class="mp-card mp-officer" aria-label="` + esc(c.Name) + `">`)
	out.WriteString(`<div class="mp-card-head"><p class="mp-card-name mp-trunc" title="` + esc(c.Name) + `">` + esc(c.Name) + `</p>` +
		chip(c.Mode, modeWords) + chip(run, runWords) + `</div>`)
	if c.Model != "" {
		out.WriteString(`<p class="mp-card-meta mp-trunc">` + esc(c.Model) + `</p>`)
	}
	out.WriteString(budgetBar(c))
	var costs []string
	if c.Cost24h != nil {
		costs = append(costs, `24h `+money(*c.Cost24h))
	}
	if c.Cost7d != nil {
		costs = append(costs, `7d `+money(*c.Cost7d))
	}
	if c.Tokens24h != nil {
		costs = append(costs, tokens(*c.Tokens24h)+` tokens (24h)`)
	}
	if len(costs) > 0 {
		out.WriteString(`<p class="mp-card-meta">` + strings.Join(costs, ` · `) + `</p>`)
	}
	out.WriteString(cardOpen(c.URL, "Open officer", c.Name))
	out.WriteString(`</article>`)
	return out.String()
}

// renderOfficers is an officers block: its label, then each officer's card
// in order; "No officers" for none.
func renderOfficers(b Block) string {
	var out strings.Builder
	out.WriteString(`<section class="mp-block mp-officers" aria-label="` + html.EscapeString(cmpLabel(b.Label, "Officers")) + `">`)
	if b.Label != "" {
		out.WriteString(`<p class="mp-label">` + html.EscapeString(b.Label) + `</p>`)
	}
	if len(b.Officers) == 0 {
		out.WriteString(`<p class="mp-empty">No officers</p>`)
	} else {
		out.WriteString(`<ul class="mp-cards" role="list">`)
		for _, c := range b.Officers {
			out.WriteString(`<li>` + officerCard(c) + `</li>`)
		}
		out.WriteString(`</ul>`)
	}
	out.WriteString(`</section>`)
	return out.String()
}

// fleetCSS is the fleet blocks' styles, in the theme's tokens only
// (contentCSS's short names over the palette's --mu-* roles, light and dark
// both), so the instance's theme recolours them as every block. A state's,
// a mode's and running's chip are the palette's status roles. Nothing on a
// card is wider than the card: every flex child may shrink (min-width:0), a
// name or a meta line ends in an ellipsis (mp-trunc), a status or the latest
// message stops at two lines (mp-clamp), and a message in the history wraps
// anywhere (mp-wrap).
const fleetCSS = `.mp-cards{list-style:none;margin:0;padding:0;display:grid;grid-template-columns:repeat(auto-fill,minmax(min(100%,20rem),1fr));gap:12px}
.mp-cards>li{min-width:0}
.mp-card{min-width:0;box-sizing:border-box;display:flex;flex-direction:column;gap:6px;padding:12px 14px;border:1px solid var(--line);border-left:4px solid var(--mp-chip-fg,var(--line));border-radius:12px;background:var(--s1);color:var(--fg)}
.mp-card-head{display:flex;align-items:center;gap:8px;min-width:0}
.mp-card-name{flex:1 1 auto;min-width:0;margin:0;font-weight:600}
.mp-card-meta{margin:0;min-width:0;font-size:14px;color:var(--fg2)}
.mp-trunc{overflow:hidden;text-overflow:ellipsis;white-space:nowrap}
.mp-clamp{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:2;overflow:hidden;overflow-wrap:anywhere}
.mp-wrap{white-space:pre-wrap;overflow-wrap:anywhere}
.mp-chip{flex:none;display:inline-flex;align-items:center;padding:2px 8px;border-radius:999px;font-size:12px;font-weight:600;line-height:1.5;white-space:nowrap;color:var(--mp-chip-fg);background:var(--mp-chip-bg)}
.mp-state-waiting,.mp-chip-waiting{--mp-chip-fg:rgb(var(--mu-st-warning-fg));--mp-chip-bg:rgb(var(--mu-st-warning-bg))}
.mp-state-busy,.mp-chip-busy{--mp-chip-fg:rgb(var(--mu-st-progress-fg));--mp-chip-bg:rgb(var(--mu-st-progress-bg))}
.mp-state-idle,.mp-chip-idle{--mp-chip-fg:rgb(var(--mu-st-open-fg));--mp-chip-bg:rgb(var(--mu-st-open-bg))}
.mp-chip-live{--mp-chip-fg:rgb(var(--mu-st-running-fg));--mp-chip-bg:rgb(var(--mu-st-running-bg))}
.mp-chip-shadow{--mp-chip-fg:rgb(var(--mu-st-review-fg));--mp-chip-bg:rgb(var(--mu-st-review-bg))}
.mp-chip-running{--mp-chip-fg:rgb(var(--mu-st-complete-fg));--mp-chip-bg:rgb(var(--mu-st-complete-bg))}
.mp-chip-held{--mp-chip-fg:rgb(var(--mu-st-warning-fg));--mp-chip-bg:rgb(var(--mu-st-warning-bg))}
.mp-officer{--mp-chip-fg:var(--accent)}
.mp-session-status{margin:0;min-width:0}
.mp-session-none{margin:0;font-size:14px;color:var(--fg2)}
.mp-session-history{min-width:0;border:1px solid var(--line);border-radius:10px;background:var(--bg)}
.mp-session-history>summary{display:block;min-height:44px;box-sizing:border-box;padding:8px 12px;cursor:pointer;list-style:none;border-radius:9px}
.mp-session-history>summary::-webkit-details-marker{display:none}
.mp-session-history>summary:focus-visible{outline:2px solid var(--accent);outline-offset:-2px}
.mp-session-latest{display:flex;flex-direction:column;gap:2px;min-width:0}
.mp-session-close{display:none;font-weight:600;color:var(--accent)}
.mp-session-history[open]>summary .mp-session-latest{display:none}
.mp-session-history[open]>summary .mp-session-close{display:block}
.mp-session-msgs{list-style:none;margin:0;padding:0 12px 8px;max-height:min(60vh,28rem);overflow-y:auto;overscroll-behavior:contain}
.mp-msg{padding:8px 0;min-width:0}.mp-msg+.mp-msg{border-top:1px solid var(--line)}
.mp-msg-text{margin:0;min-width:0}
.mp-msg-when{margin:0;font-size:12px;color:var(--fg2)}
.mp-msg-nudge{opacity:.55}
.mp-msg-tag{display:inline-block;padding:0 6px;border:1px solid var(--line);border-radius:999px}
.mp-card-open{align-self:flex-start;display:inline-flex;align-items:center;min-height:44px;font-weight:600;color:var(--accent)}
.mp-fleet-group{display:flex;align-items:center;gap:8px;margin:16px 0 8px;font-size:15px}
.mp-fleet-group:first-of-type{margin-top:0}
.mp-count{padding:0 8px;border-radius:999px;font-size:12px;color:var(--mp-chip-fg);background:var(--mp-chip-bg)}
.mp-empty{margin:0;color:var(--fg2)}
.mp-budget{display:flex;flex-direction:column;gap:4px;min-width:0}
.mp-budget-bar{height:8px;border-radius:999px;background:var(--s2);overflow:hidden}
.mp-budget-fill{display:block;height:100%;border-radius:999px;background:var(--accent)}
.mp-budget-over .mp-budget-fill{background:var(--bad)}
.mp-budget-text{margin:0;font-size:14px;color:var(--fg2)}
.mp-budget-flag{color:var(--bad)}`
