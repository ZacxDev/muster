package pages_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/siteroutes"
	"github.com/ZacxDev/muster/internal/ui"
)

// The fleet blocks (fleet.go): session, fleet and officers. Every expected
// value below is a literal written from the block's contract, never read
// back from the renderer.

// fleetNow is the fixed "now" the fleet tests draw times against.
var fleetNow = time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)

// fleetOptions renders as the server does (internal/api pageRenderOptions:
// ui.MarkdownHTML, and ui.RelativeWhen against the request's now), at
// fleetNow.
func fleetOptions() pages.RenderOptions {
	return pages.RenderOptions{Markdown: ui.MarkdownHTML, When: func(t time.Time) string { return ui.RelativeWhen(t, fleetNow) }}
}

// fleetDoc is the content document of raw's blocks.
func fleetDoc(t *testing.T, raw string) string {
	t.Helper()
	blocks, _, err := pages.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return pages.Content(pages.Version{Title: "x", Blocks: blocks}, fleetOptions())
}

// fleetBlocks is the blocks' markup of raw.
func fleetBlocks(t *testing.T, raw string) string {
	t.Helper()
	return blocksOf(t, fleetDoc(t, raw))
}

// sess is a session object of the given name, state and url, with no other
// field.
func sess(name, state, url string) string {
	s := `{"name":"` + name + `","state":"` + state + `"`
	if url != "" {
		s += `,"url":"` + url + `"`
	}
	return s + `}`
}

func TestTheFleetBlocksValidate(t *testing.T) {
	// The route set the shell opens paths of (page_open_test.go installs the
	// same one; set here too so this test does not lean on another file).
	siteroutes.Set([]string{"agents", "attention", "pages", "s", "tasks"})
	at := `"2026-12-06T11:00:00Z"`
	msg := `{"text":"hi","at":` + at + `}`
	one := sess("A", "busy", "")
	officer := `{"name":"Ops","mode":"live","running":true}`
	r121 := strings.Repeat("n", 121)
	cases := []struct{ name, raw, want string }{
		// Session.
		{"a session", `[{"type":"session","session":` + one + `}]`, ""},
		{"a whole session", `[{"type":"session","session":{"name":"api","state":"waiting","host":"laptop","status":"Needs you","last_active":` + at +
			`,"url":"/agents/12","messages":[` + msg + `,{"text":"Continue","at":` + at + `,"nudge":true}]}}]`, ""},
		{"every state", `[{"type":"session","session":` + sess("A", "waiting", "") + `},{"type":"session","session":` + sess("B", "busy", "") +
			`},{"type":"session","session":` + sess("C", "idle", "") + `}]`, ""},
		{"an http url", `[{"type":"session","session":` + sess("A", "idle", "https://example.com/a?b=1") + `}]`, ""},
		{"no session", `[{"type":"session"}]`, "block 1 (session): a session block needs session: {name, state, host?, status?, last_active?, url?, messages?}"},
		{"no name", `[{"type":"session","session":{"state":"busy"}}]`, "block 1 (session): the session needs a name"},
		{"a blank name", `[{"type":"session","session":{"name":"  ","state":"busy"}}]`, "block 1 (session): the session needs a name"},
		{"no state", `[{"type":"session","session":{"name":"A"}}]`, "block 1 (session): the session needs a state: waiting, busy or idle"},
		{"an unknown state", `[{"type":"session","session":{"name":"A","state":"sleeping"}}]`, `block 1 (session): the session: state "sleeping" is not waiting, busy or idle`},
		{"an oversize name", `[{"type":"session","session":{"name":"` + r121 + `","state":"busy"}}]`, "block 1 (session): the session: the name is longer than 120 characters"},
		{"a two-line status", `[{"type":"session","session":{"name":"A","state":"busy","status":"a\nb"}}]`,
			"block 1 (session): the session: the status holds a control or text-direction character (it is one line of plain text)"},
		{"a bad last_active", `[{"type":"session","session":{"name":"A","state":"busy","last_active":"5 min ago"}}]`,
			`block 1 (session): the session: last_active "5 min ago" is not an RFC 3339 time (such as 2026-12-06T14:05:00Z)`},
		{"a message without text", `[{"type":"session","session":{"name":"A","state":"busy","messages":[{"at":` + at + `}]}}]`, "block 1 (session): the session: message 1 needs text"},
		{"a message without at", `[{"type":"session","session":{"name":"A","state":"busy","messages":[` + msg + `,{"text":"x"}]}}]`,
			"block 1 (session): the session: message 2 needs at: when it was sent (RFC 3339)"},
		{"a bad at", `[{"type":"session","session":{"name":"A","state":"busy","messages":[{"text":"x","at":"yesterday"}]}}]`,
			`block 1 (session): the session: message 1: at "yesterday" is not an RFC 3339 time (such as 2026-12-06T14:05:00Z)`},
		{"a message of an unknown field", `[{"type":"session","session":{"name":"A","state":"busy","messages":[{"text":"x","at":` + at + `,"from":"us"}]}}]`,
			`blocks is not a list of blocks: json: unknown field "from"`},
		{"a session of an unknown field", `[{"type":"session","session":{"name":"A","state":"busy","colour":"red"}}]`, `blocks is not a list of blocks: json: unknown field "colour"`},
		{"201 messages", `[{"type":"session","session":{"name":"A","state":"busy","messages":[` + strings.Repeat(msg+",", 200) + msg + `]}}]`,
			"block 1 (session): the session has 201 messages; a session holds at most 200 (keep the newest)"},
		{"a session block with a label", `[{"type":"session","label":"L","session":` + one + `}]`, "block 1 (session): a session block does not take label"},
		{"a session block with sessions", `[{"type":"session","session":` + one + `,"sessions":[` + one + `]}]`, "block 1 (session): a session block does not take sessions"},
		// A card's url.
		{"a javascript: url", `[{"type":"session","session":` + sess("A", "busy", "javascript:alert(1)") + `}]`,
			`block 1 (session): the session: the url "javascript:alert(1)" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a JaVaScRiPt: url", `[{"type":"session","session":` + sess("A", "busy", "JaVaScRiPt:alert(1)") + `}]`,
			`block 1 (session): the session: the url "JaVaScRiPt:alert(1)" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a data: url", `[{"type":"session","session":` + sess("A", "busy", "data:text/html,hi") + `}]`,
			`block 1 (session): the session: the url "data:text/html,hi" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a //host url", `[{"type":"session","session":` + sess("A", "busy", "//evil.example/x") + `}]`,
			`block 1 (session): the session: the url "//evil.example/x" is not a path of this server (such as /agents/12) or an http(s) address`},
		{`a /\host url`, `[{"type":"session","session":` + sess("A", "busy", `/\\evil.example`) + `}]`,
			`block 1 (session): the session: the url "/\\evil.example" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a relative url", `[{"type":"session","session":` + sess("A", "busy", "agents/12") + `}]`,
			`block 1 (session): the session: the url "agents/12" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a url of no route", `[{"type":"session","session":` + sess("A", "busy", "/usr/src/x") + `}]`,
			`block 1 (session): the session: the url "/usr/src/x" names no screen of this server (a path such as /agents/12, or an http(s) address)`},
		{"a url with a space", `[{"type":"session","session":` + sess("A", "busy", "/agents/a b") + `}]`, "block 1 (session): the session: the url holds a space or a control character"},
		{"an http url without a host", `[{"type":"session","session":` + sess("A", "busy", "https:///x") + `}]`, `block 1 (session): the session: the url "https:///x" is not an http(s) address`},
		// Fleet.
		{"an empty fleet", `[{"type":"fleet"}]`, ""},
		{"a fleet of an empty list", `[{"type":"fleet","label":"Sessions","sessions":[]}]`, ""},
		{"a fleet of 200", `[{"type":"fleet","sessions":[` + strings.Repeat(one+",", 199) + one + `]}]`, ""},
		{"a fleet of 201", `[{"type":"fleet","sessions":[` + strings.Repeat(one+",", 200) + one + `]}]`, "block 1 (fleet): a fleet has at most 200 sessions (this one has 201)"},
		{"a fleet session without a name", `[{"type":"fleet","sessions":[` + one + `,{"state":"idle"}]}]`, "block 1 (fleet): session 2 needs a name"},
		{"a fleet session without a state", `[{"type":"fleet","sessions":[{"name":"A"}]}]`, "block 1 (fleet): session 1 needs a state: waiting, busy or idle"},
		{"a fleet session of an unknown state", `[{"type":"fleet","sessions":[` + one + `,{"name":"B","state":"done"}]}]`, `block 1 (fleet): session 2: state "done" is not waiting, busy or idle`},
		{"a fleet session of a bad url", `[{"type":"fleet","sessions":[` + sess("A", "busy", "javascript:x") + `]}]`,
			`block 1 (fleet): session 1: the url "javascript:x" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"a fleet with a session", `[{"type":"fleet","session":` + one + `}]`, "block 1 (fleet): a fleet block does not take session"},
		{"a fleet with an id", `[{"type":"fleet","id":"f","sessions":[` + one + `]}]`, "block 1 (fleet): a fleet block takes no id"},
		{"an oversize fleet label", `[{"type":"fleet","label":"` + r121 + `"}]`, "block 1 (fleet): the label is longer than 120 characters"},
		// Officers.
		{"officers", `[{"type":"officers","label":"Officers","officers":[{"name":"Ops","mode":"live","running":true,"spend_today":2.1,"budget_daily":5,` +
			`"cost_24h":3.1,"cost_7d":18.4,"tokens_24h":1200000,"model":"m","url":"/agents/3"},{"name":"Scout","mode":"shadow","running":false}]}]`, ""},
		{"no officers", `[{"type":"officers"}]`, ""},
		{"50 officers", `[{"type":"officers","officers":[` + strings.Repeat(officer+",", 49) + officer + `]}]`, ""},
		{"51 officers", `[{"type":"officers","officers":[` + strings.Repeat(officer+",", 50) + officer + `]}]`, "block 1 (officers): an officers block has at most 50 officers (this one has 51)"},
		{"an officer without a name", `[{"type":"officers","officers":[{"mode":"live","running":true}]}]`, "block 1 (officers): officer 1 needs a name"},
		{"an officer without a mode", `[{"type":"officers","officers":[` + officer + `,{"name":"B","running":true}]}]`, "block 1 (officers): officer 2 needs a mode: live or shadow"},
		{"an officer of an unknown mode", `[{"type":"officers","officers":[{"name":"B","mode":"auto","running":true}]}]`, `block 1 (officers): officer 1: mode "auto" is not live or shadow`},
		{"an officer without running", `[{"type":"officers","officers":[{"name":"B","mode":"shadow"}]}]`, "block 1 (officers): officer 1 needs running: true (Running) or false (Held)"},
		{"a negative spend", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"spend_today":-1}]}]`, "block 1 (officers): officer 1: spend_today is negative"},
		{"a negative budget", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"budget_daily":-0.5}]}]`, "block 1 (officers): officer 1: budget_daily is negative"},
		{"an absurd cost", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"cost_7d":1e12}]}]`, "block 1 (officers): officer 1: cost_7d is larger than 1000000000"},
		{"negative tokens", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"tokens_24h":-3}]}]`, "block 1 (officers): officer 1: tokens_24h is negative"},
		{"an officer of a bad url", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"url":"javascript:x"}]}]`,
			`block 1 (officers): officer 1: the url "javascript:x" is not a path of this server (such as /agents/12) or an http(s) address`},
		{"an officer of an unknown field", `[{"type":"officers","officers":[{"name":"B","mode":"live","running":true,"state":"busy"}]}]`, `blocks is not a list of blocks: json: unknown field "state"`},
		{"officers with items", `[{"type":"officers","items":[{"value":"1","label":"L"}]}]`, "block 1 (officers): a officers block does not take items"},
		// The other blocks refuse the fleet blocks' fields.
		{"a markdown block with sessions", `[{"type":"markdown","text":"x","sessions":[` + one + `]}]`, "block 1 (markdown): a markdown block does not take sessions"},
		{"a stats block with officers", `[{"type":"stats","items":[{"value":"1","label":"L"}],"officers":[` + officer + `]}]`, "block 1 (stats): a stats block does not take officers"},
		{"an unknown type names the new ones", `[{"type":"marquee"}]`,
			`block 1 (marquee): unknown block type "marquee" (want markdown, callout, stats, sections, session, fleet, officers, page, question, choice, form, upload, approval, html, gallery, review or chat)`},
	}
	for _, c := range cases {
		if got := parseErr(c.raw); got != c.want {
			t.Errorf("%s:\n got  %q\n want %q", c.name, got, c.want)
		}
	}
}

// TestASessionIsOneCard: a session block is one card — its name (cut with an
// ellipsis, whole in its title), its state's chip in words, its host and
// when it was last active, its status, its owner's latest message as the
// summary of a native <details> that holds every message newest first (a
// nudge dimmed and tagged), and "Open session" at exactly its url. Every
// word is escaped.
func TestASessionIsOneCard(t *testing.T) {
	got := fleetBlocks(t, `[{"type":"session","session":{"name":"api <refactor>","state":"waiting","host":"lap<top>","status":"Needs <b>you</b>",`+
		`"last_active":"2026-12-06T11:55:00Z","url":"/agents/12?x=1&y=2","messages":[`+
		`{"text":"first <i>","at":"2026-12-06T10:00:00Z"},`+
		`{"text":"Continue","at":"2026-12-06T11:00:00Z","nudge":true},`+
		`{"text":"ship it\nnow","at":"2026-12-06T10:30:00Z"}]}}]`)
	want := `<section class="mp-block mp-session-block">` +
		`<article class="mp-card mp-session mp-state-waiting" aria-label="api &lt;refactor&gt;">` +
		`<div class="mp-card-head"><p class="mp-card-name mp-trunc" title="api &lt;refactor&gt;">api &lt;refactor&gt;</p><span class="mp-chip mp-chip-waiting">Waiting on you</span></div>` +
		`<p class="mp-card-meta mp-trunc"><span class="mp-session-host">lap&lt;top&gt;</span><span aria-hidden="true"> · </span>Active <time datetime="2026-12-06T11:55:00Z">5 min ago</time></p>` +
		`<p class="mp-session-status mp-clamp">Needs &lt;b&gt;you&lt;/b&gt;</p>` +
		// The card's message is the newest that is not a nudge ("ship it"),
		// though the nudge at 11:00 is newer.
		`<details class="mp-session-history"><summary><span class="mp-session-latest"><span class="mp-sr">Latest message: </span>` +
		`<span class="mp-msg-text mp-clamp">ship it` + "\n" + `now</span><span class="mp-msg-when"><time datetime="2026-12-06T10:30:00Z">1 h ago</time> · All 3 messages</span></span>` +
		`<span class="mp-session-close">Close</span></summary>` +
		`<ol class="mp-session-msgs" tabindex="0" aria-label="Messages, newest first">` +
		`<li class="mp-msg mp-msg-nudge"><p class="mp-msg-text mp-wrap">Continue</p><p class="mp-msg-when"><span class="mp-msg-tag">Nudge</span> <time datetime="2026-12-06T11:00:00Z">1 h ago</time></p></li>` +
		`<li class="mp-msg"><p class="mp-msg-text mp-wrap">ship it` + "\n" + `now</p><p class="mp-msg-when"><time datetime="2026-12-06T10:30:00Z">1 h ago</time></p></li>` +
		`<li class="mp-msg"><p class="mp-msg-text mp-wrap">first &lt;i&gt;</p><p class="mp-msg-when"><time datetime="2026-12-06T10:00:00Z">2 h ago</time></p></li>` +
		`</ol></details>` +
		`<a class="mp-card-open" href="/agents/12?x=1&amp;y=2">Open session<span class="mp-sr">: api &lt;refactor&gt;</span></a>` +
		`</article></section>` + "\n"
	if got != want {
		t.Errorf("the session\n got  %q\n want %q", got, want)
	}

	// Only what it has: no host, time, status, messages or url.
	got = fleetBlocks(t, `[{"type":"session","session":{"name":"bare","state":"idle"}}]`)
	want = `<section class="mp-block mp-session-block"><article class="mp-card mp-session mp-state-idle" aria-label="bare">` +
		`<div class="mp-card-head"><p class="mp-card-name mp-trunc" title="bare">bare</p><span class="mp-chip mp-chip-idle">Idle</span></div>` +
		`<p class="mp-session-none">No messages yet</p></article></section>` + "\n"
	if got != want {
		t.Errorf("a bare session\n got  %q\n want %q", got, want)
	}

	// Each state's chip, in words.
	for state, words := range map[string]string{"waiting": "Waiting on you", "busy": "Busy", "idle": "Idle"} {
		got := fleetBlocks(t, `[{"type":"session","session":`+sess("S", state, "")+`}]`)
		if !strings.Contains(got, `<span class="mp-chip mp-chip-`+state+`">`+words+`</span>`) || !strings.Contains(got, ` mp-state-`+state+`"`) {
			t.Errorf("a %s session's chip: %q", state, got)
		}
	}
}

// TestASessionsHistoryIsNewestFirst: the history lists every message by its
// time, newest first, whatever order they were written in; two of the same
// time keep the later-written first; a message that is only a nudge is the
// card's message only when every one is a nudge.
func TestASessionsHistoryIsNewestFirst(t *testing.T) {
	got := fleetBlocks(t, `[{"type":"session","session":{"name":"A","state":"busy","messages":[`+
		`{"text":"m-b","at":"2026-12-06T09:00:00Z"},{"text":"m-d","at":"2026-12-06T11:00:00+01:00"},`+
		`{"text":"m-a","at":"2026-12-05T23:00:00Z"},{"text":"m-e","at":"2026-12-06T11:30:00Z"},{"text":"m-c","at":"2026-12-06T09:00:00Z"}]}}]`)
	// 11:00+01:00 is 10:00Z, so: m-e 11:30, m-d 10:00, m-c and m-b 09:00
	// (m-c written later, so first), m-a yesterday.
	order := regexp.MustCompile(`<p class="mp-msg-text mp-wrap">(m-[a-e])</p>`).FindAllStringSubmatch(got, -1)
	var seen []string
	for _, m := range order {
		seen = append(seen, m[1])
	}
	if strings.Join(seen, ",") != "m-e,m-d,m-c,m-b,m-a" {
		t.Errorf("the history's order: %q, want m-e,m-d,m-c,m-b,m-a", seen)
	}
	if !strings.Contains(got, `<span class="mp-msg-text mp-clamp">m-e</span>`) {
		t.Errorf("the card's message is not the newest: %q", got)
	}

	// Every one a nudge: the newest nudge, dimmed on the card too.
	got = fleetBlocks(t, `[{"type":"session","session":{"name":"A","state":"busy","messages":[`+
		`{"text":"Continue 1","at":"2026-12-06T09:00:00Z","nudge":true},{"text":"Continue 2","at":"2026-12-06T10:00:00Z","nudge":true}]}}]`)
	if !strings.Contains(got, `<span class="mp-session-latest mp-msg-nudge"><span class="mp-sr">Latest message: </span><span class="mp-msg-text mp-clamp">Continue 2</span>`) {
		t.Errorf("an all-nudge session's card: %q", got)
	}
	if n := strings.Count(got, `<li class="mp-msg mp-msg-nudge">`); n != 2 {
		t.Errorf("%d nudges dimmed in the history, want 2", n)
	}
	if !strings.Contains(got, "All 2 messages") {
		t.Errorf("the summary does not count the messages: %q", got)
	}
	got = fleetBlocks(t, `[{"type":"session","session":{"name":"A","state":"busy","messages":[{"text":"x","at":"2026-12-06T09:00:00Z"}]}}]`)
	if !strings.Contains(got, `· 1 message</span>`) {
		t.Errorf("one message: %q", got)
	}
}

// articles is every card (<article>…</article>) of markup, in order.
func articles(markup string) []string {
	return regexp.MustCompile(`<article .*?</article>`).FindAllString(markup, -1)
}

// TestAFleetGroupsSessionsByState: a fleet draws its sessions under a heading
// per state that has any — waiting on you, busy, idle, in that order — with
// its count, each session the SAME card a session block draws, linked to its
// own url; none draws "No sessions".
func TestAFleetGroupsSessionsByState(t *testing.T) {
	if got, want := fleetBlocks(t, `[{"type":"fleet"}]`), `<section class="mp-block mp-fleet" aria-label="Sessions"><p class="mp-empty">No sessions</p></section>`+"\n"; got != want {
		t.Errorf("an empty fleet\n got  %q\n want %q", got, want)
	}

	// One session: its group only.
	got := fleetBlocks(t, `[{"type":"fleet","label":"Today","sessions":[`+sess("Only", "busy", "/agents/7")+`]}]`)
	want := `<section class="mp-block mp-fleet" aria-label="Today"><p class="mp-label">Today</p>` +
		`<h3 class="mp-fleet-group mp-state-busy">Busy <span class="mp-count">1</span></h3><ul class="mp-cards" role="list"><li>` +
		`<article class="mp-card mp-session mp-state-busy" aria-label="Only"><div class="mp-card-head"><p class="mp-card-name mp-trunc" title="Only">Only</p>` +
		`<span class="mp-chip mp-chip-busy">Busy</span></div><p class="mp-session-none">No messages yet</p>` +
		`<a class="mp-card-open" href="/agents/7">Open session<span class="mp-sr">: Only</span></a></article></li></ul></section>` + "\n"
	if got != want {
		t.Errorf("a fleet of one\n got  %q\n want %q", got, want)
	}

	// Many, written out of order: grouped waiting, busy, idle, each group in
	// the order written; an empty group left out.
	got = fleetBlocks(t, `[{"type":"fleet","sessions":[`+sess("I1", "idle", "/agents/1")+`,`+sess("W1", "waiting", "/agents/2")+`,`+
		sess("W2", "waiting", "/agents/3")+`,`+sess("I2", "idle", "/agents/4")+`]}]`)
	heads := regexp.MustCompile(`<h3 class="mp-fleet-group mp-state-([a-z]+)">([^<]+) <span class="mp-count">(\d+)</span></h3>`).FindAllStringSubmatch(got, -1)
	var hs []string
	for _, h := range heads {
		hs = append(hs, h[1]+"="+h[2]+"/"+h[3])
	}
	if strings.Join(hs, " ") != "waiting=Waiting on you/2 idle=Idle/2" {
		t.Errorf("the groups: %q, want waiting (2) then idle (2), no busy", hs)
	}
	cards := articles(got)
	var names []string
	for _, c := range cards {
		names = append(names, regexp.MustCompile(`aria-label="([^"]+)"`).FindStringSubmatch(c)[1])
	}
	if strings.Join(names, ",") != "W1,W2,I1,I2" {
		t.Errorf("the cards' order: %q, want W1,W2,I1,I2", names)
	}
	// Each card opens its OWN session.
	for name, href := range map[string]string{"W1": "/agents/2", "W2": "/agents/3", "I1": "/agents/1", "I2": "/agents/4"} {
		found := false
		for _, c := range cards {
			if strings.Contains(c, `aria-label="`+name+`"`) {
				found = true
				if links := regexp.MustCompile(`<a class="mp-card-open" href="([^"]+)">`).FindAllStringSubmatch(c, -1); len(links) != 1 || links[0][1] != href {
					t.Errorf("%s's card links %q, want exactly %q", name, links, href)
				}
			}
		}
		if !found {
			t.Errorf("no card for %s", name)
		}
	}

	// ONE RENDERER: a fleet's card is byte for byte a session block's card
	// of the same session.
	full := `{"name":"api","state":"waiting","host":"laptop","status":"s","last_active":"2026-12-06T11:00:00Z","url":"/agents/9","messages":[{"text":"hi","at":"2026-12-06T10:00:00Z"},{"text":"Continue","at":"2026-12-06T10:05:00Z","nudge":true}]}`
	alone := articles(fleetBlocks(t, `[{"type":"session","session":`+full+`}]`))
	inFleet := articles(fleetBlocks(t, `[{"type":"fleet","sessions":[`+sess("other", "busy", "/agents/8")+`,`+full+`]}]`))
	if len(alone) != 1 || len(inFleet) != 2 || alone[0] != inFleet[0] {
		t.Errorf("a fleet's card is not a session block's:\n alone %q\n fleet %q", alone, inFleet)
	}
}

// officerCard is the officers block of one officer (its JSON fields after
// name and mode), rendered.
func officerCard(t *testing.T, fields string) string {
	t.Helper()
	return fleetBlocks(t, `[{"type":"officers","officers":[{"name":"Ops","mode":"live",`+fields+`}]}]`)
}

// TestAnOfficerIsACardWithItsBudget: an officer's card says its mode and
// whether it runs in words, its model, its spend against its budget as a
// bar (filled to the share spent, full and "Over budget" past it; no bar
// with no budget), its costs and tokens, and its link.
func TestAnOfficerIsACardWithItsBudget(t *testing.T) {
	got := fleetBlocks(t, `[{"type":"officers","label":"Officers","officers":[{"name":"Ops <1>","mode":"live","running":true,"spend_today":2.1,"budget_daily":5,`+
		`"cost_24h":3.1,"cost_7d":1234.5,"tokens_24h":1234567,"model":"model <x>","url":"/agents/3"}]}]`)
	want := `<section class="mp-block mp-officers" aria-label="Officers"><p class="mp-label">Officers</p><ul class="mp-cards" role="list"><li>` +
		`<article class="mp-card mp-officer" aria-label="Ops &lt;1&gt;"><div class="mp-card-head"><p class="mp-card-name mp-trunc" title="Ops &lt;1&gt;">Ops &lt;1&gt;</p>` +
		`<span class="mp-chip mp-chip-live">Live</span><span class="mp-chip mp-chip-running">Running</span></div>` +
		`<p class="mp-card-meta mp-trunc">model &lt;x&gt;</p>` +
		`<div class="mp-budget"><div class="mp-budget-bar" aria-hidden="true"><span class="mp-budget-fill" style="width:42%"></span></div>` +
		`<p class="mp-budget-text">$2.10 of $5.00 today</p></div>` +
		`<p class="mp-card-meta">24h $3.10 · 7d $1,234.50 · 1.2M tokens (24h)</p>` +
		`<a class="mp-card-open" href="/agents/3">Open officer<span class="mp-sr">: Ops &lt;1&gt;</span></a></article></li></ul></section>` + "\n"
	if got != want {
		t.Errorf("the officer\n got  %q\n want %q", got, want)
	}

	// Mode and running, each in words.
	for _, c := range []struct{ fields, mode, run string }{
		{`"running":true`, `<span class="mp-chip mp-chip-live">Live</span>`, `<span class="mp-chip mp-chip-running">Running</span>`},
		{`"running":false`, `<span class="mp-chip mp-chip-live">Live</span>`, `<span class="mp-chip mp-chip-held">Held</span>`},
	} {
		if got := officerCard(t, c.fields); !strings.Contains(got, c.mode+c.run) {
			t.Errorf("%s: %q", c.fields, got)
		}
	}
	shadow := fleetBlocks(t, `[{"type":"officers","officers":[{"name":"S","mode":"shadow","running":false}]}]`)
	if !strings.Contains(shadow, `<span class="mp-chip mp-chip-shadow">Shadow</span><span class="mp-chip mp-chip-held">Held</span></div></article>`) {
		t.Errorf("a held shadow officer with nothing else: %q", shadow)
	}

	// The budget bar.
	bar := func(pct string) string {
		return `<div class="mp-budget-bar" aria-hidden="true"><span class="mp-budget-fill" style="width:` + pct + `"></span></div>`
	}
	for _, c := range []struct{ name, fields, want string }{
		{"nothing spent", `"running":true,"spend_today":0,"budget_daily":5`, `<div class="mp-budget">` + bar("0%") + `<p class="mp-budget-text">$0.00 of $5.00 today</p></div>`},
		{"half spent", `"running":true,"spend_today":3,"budget_daily":6`, `<div class="mp-budget">` + bar("50%") + `<p class="mp-budget-text">$3.00 of $6.00 today</p></div>`},
		{"all of it", `"running":true,"spend_today":5,"budget_daily":5`, `<div class="mp-budget">` + bar("100%") + `<p class="mp-budget-text">$5.00 of $5.00 today</p></div>`},
		{"over budget", `"running":true,"spend_today":7.5,"budget_daily":5`,
			`<div class="mp-budget mp-budget-over">` + bar("100%") + `<p class="mp-budget-text">$7.50 of $5.00 today <strong class="mp-budget-flag">Over budget</strong></p></div>`},
		{"no budget", `"running":true,"spend_today":2`, `<div class="mp-budget mp-budget-none"><p class="mp-budget-text">$2.00 today · no daily budget</p></div>`},
		{"a budget of 0", `"running":true,"spend_today":2,"budget_daily":0`, `<div class="mp-budget mp-budget-none"><p class="mp-budget-text">$2.00 today · no daily budget</p></div>`},
		{"a budget and no spend", `"running":true,"budget_daily":5`, `<div class="mp-budget mp-budget-none"><p class="mp-budget-text">Budget $5.00 a day</p></div>`},
	} {
		got := officerCard(t, c.fields)
		if !strings.Contains(got, c.want) {
			t.Errorf("%s:\n got  %q\n want it to hold %q", c.name, got, c.want)
		}
		if n := len(regexp.MustCompile(`class="mp-budget[" ]`).FindAllString(got, -1)); n != 1 {
			t.Errorf("%s: not exactly one budget: %q", c.name, got)
		}
		if c.name == "no budget" || c.name == "a budget of 0" || c.name == "a budget and no spend" {
			if strings.Contains(got, "mp-budget-bar") {
				t.Errorf("%s draws a bar: %q", c.name, got)
			}
		}
	}
	if got := officerCard(t, `"running":true`); strings.Contains(got, "mp-budget") {
		t.Errorf("neither spend nor budget draws a budget: %q", got)
	}

	// Tokens in short words.
	for n, want := range map[int64]string{0: "0 tokens", 950: "950 tokens", 12345: "12.3k tokens", 999_999: "1M tokens", 2_000_000: "2M tokens"} {
		if got := officerCard(t, `"running":true,"tokens_24h":`+strconv.FormatInt(n, 10)); !strings.Contains(got, `<p class="mp-card-meta">`+want+` (24h)</p>`) {
			t.Errorf("%d tokens: %q, want %q", n, got, want)
		}
	}

	if got, want := fleetBlocks(t, `[{"type":"officers"}]`), `<section class="mp-block mp-officers" aria-label="Officers"><p class="mp-empty">No officers</p></section>`+"\n"; got != want {
		t.Errorf("no officers\n got  %q\n want %q", got, want)
	}
}

// TestLongWordsStayInTheirCard: a name, a status and a message as long as
// they may be — one unbroken word each — are cut or wrapped inside their
// card: the markup carries the classes, and the classes' rules do it. No
// markup that cannot wrap (<pre>, &nbsp;) is written.
func TestLongWordsStayInTheirCard(t *testing.T) {
	name := strings.Repeat("N", 120)
	status := strings.Repeat("S", 200)
	text := strings.Repeat("M", 4000)
	doc := fleetDoc(t, `[{"type":"fleet","sessions":[{"name":"`+name+`","state":"waiting","host":"`+strings.Repeat("H", 80)+`","status":"`+status+
		`","messages":[{"text":"`+text+`","at":"2026-12-06T10:00:00Z"}]}]},{"type":"officers","officers":[{"name":"`+name+`","mode":"live","running":true,"model":"`+strings.Repeat("o", 80)+`"}]}]`)
	got := blocksOf(t, doc)
	for _, want := range []string{
		`<p class="mp-card-name mp-trunc" title="` + name + `">` + name + `</p>`,
		`<p class="mp-session-status mp-clamp">` + status + `</p>`,
		`<span class="mp-msg-text mp-clamp">` + text + `</span>`,
		`<p class="mp-msg-text mp-wrap">` + text + `</p>`,
		`<p class="mp-card-meta mp-trunc"><span class="mp-session-host">`,
		`<p class="mp-card-meta mp-trunc">` + strings.Repeat("o", 80) + `</p>`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the long card lacks %.120q", want)
		}
	}
	for _, bad := range []string{"<pre", "&nbsp;", " style=\"white-space", "<table"} {
		if strings.Contains(got, bad) {
			t.Errorf("the cards hold %q, which does not wrap", bad)
		}
	}
	rules := cssRules(styleOf(t, doc))
	for _, c := range []struct{ sel, prop, want string }{
		{".mp-trunc", "overflow", "hidden"}, {".mp-trunc", "text-overflow", "ellipsis"}, {".mp-trunc", "white-space", "nowrap"},
		{".mp-clamp", "overflow", "hidden"}, {".mp-clamp", "overflow-wrap", "anywhere"}, {".mp-clamp", "-webkit-line-clamp", "2"},
		{".mp-wrap", "overflow-wrap", "anywhere"}, {".mp-wrap", "white-space", "pre-wrap"},
		{".mp-card", "min-width", "0"}, {".mp-card-name", "min-width", "0"}, {".mp-card-meta", "min-width", "0"}, {".mp-cards>li", "min-width", "0"},
		{".mp-session-msgs", "overflow-y", "auto"},
	} {
		if got := declOf(t, rules, c.sel, c.prop); got != c.want {
			t.Errorf("%s{%s} = %q, want %q", c.sel, c.prop, got, c.want)
		}
	}
	// The cards' grid never asks for more than the screen: its column is at
	// most 100% wide.
	if got := declOf(t, rules, ".mp-cards", "grid-template-columns"); !strings.Contains(got, "min(100%,") {
		t.Errorf(".mp-cards columns %q can be wider than the screen", got)
	}
	// A nudge is dimmed.
	if got := declOf(t, rules, ".mp-msg-nudge", "opacity"); got != ".55" {
		t.Errorf(".mp-msg-nudge opacity = %q, want .55", got)
	}
}

// ruleWith is the declarations of the first rule whose selector list holds
// sel exactly.
func ruleWith(t *testing.T, rules []cssRule, sel string) map[string]string {
	t.Helper()
	for _, r := range rules {
		for _, s := range strings.Split(r.sel, ",") {
			if strings.TrimSpace(s) != sel {
				continue
			}
			out := map[string]string{}
			for _, d := range strings.Split(r.body, ";") {
				if k, v, ok := strings.Cut(d, ":"); ok {
					out[strings.TrimSpace(k)] = strings.TrimSpace(v)
				}
			}
			return out
		}
	}
	t.Fatalf("no rule selects %s", sel)
	return nil
}

// TestTheFleetColoursAreTheThemes: every colour the fleet blocks draw — each
// chip's text and ground, the bar, its over state — is the palette's, by its
// tokens, in the dark palette (the app's) and the light one alike, and no
// colour is written as a literal.
//
// The dark values are the palette's own, copied by hand from
// web/css/tokens.css (as TestTheContentDocumentIsTheAppsTheme's are).
func TestTheFleetColoursAreTheThemes(t *testing.T) {
	doc := fleetDoc(t, `[{"type":"fleet","sessions":[`+sess("A", "waiting", "")+`]},{"type":"officers","officers":[{"name":"O","mode":"live","running":true,"spend_today":9,"budget_daily":5}]}]`)
	css := styleOf(t, doc)
	rules := cssRules(css)
	dark := shortNames(rules, rootTokens(t, css, true))
	light := shortNames(rules, rootTokens(t, css, false))
	for _, c := range []struct{ sel, fg, bg string }{
		{".mp-chip-waiting", "rgb(255 174 94)", "rgb(58 38 21)"},
		{".mp-chip-busy", "rgb(143 184 255)", "rgb(27 37 71)"},
		{".mp-chip-idle", "rgb(185 179 211)", "rgb(36 32 58)"},
		{".mp-chip-live", "rgb(95 224 192)", "rgb(18 51 47)"},
		{".mp-chip-shadow", "rgb(215 166 255)", "rgb(46 31 69)"},
		{".mp-chip-running", "rgb(127 214 164)", "rgb(22 52 40)"},
		{".mp-chip-held", "rgb(255 174 94)", "rgb(58 38 21)"},
	} {
		r := ruleWith(t, rules, c.sel)
		for _, p := range []struct{ prop, want string }{{"--mp-chip-fg", c.fg}, {"--mp-chip-bg", c.bg}} {
			expr := r[p.prop]
			if !strings.HasPrefix(expr, "rgb(var(--mu-") {
				t.Errorf("%s %s = %q: not a palette token", c.sel, p.prop, expr)
				continue
			}
			if got := resolveColour(t, dark, expr); got != p.want {
				t.Errorf("dark: %s %s = %q, want %q", c.sel, p.prop, got, p.want)
			}
			l := resolveColour(t, light, expr)
			if !regexp.MustCompile(`^rgb\(\d+ \d+ \d+\)$`).MatchString(l) || l == p.want {
				t.Errorf("light: %s %s = %q: not a light palette colour of its own", c.sel, p.prop, l)
			}
		}
	}
	// The chip draws its own two.
	chip := ruleWith(t, rules, ".mp-chip")
	if chip["color"] != "var(--mp-chip-fg)" || chip["background"] != "var(--mp-chip-bg)" {
		t.Errorf(".mp-chip draws %q on %q", chip["color"], chip["background"])
	}
	// The bar: its fill the accent, over budget the bad colour, its track a
	// surface.
	for _, c := range []struct{ sel, prop, want string }{
		{".mp-budget-fill", "background", "rgb(228 181 86)"},
		{".mp-budget-over .mp-budget-fill", "background", "rgb(255 143 143)"},
		{".mp-budget-bar", "background", "rgb(34 30 55)"},
		{".mp-budget-flag", "color", "rgb(255 143 143)"},
	} {
		if got := resolveColour(t, dark, declOf(t, rules, c.sel, c.prop)); got != c.want {
			t.Errorf("dark: %s{%s} = %q, want %q", c.sel, c.prop, got, c.want)
		}
	}
	// No literal colour anywhere in the fleet blocks' rules.
	lit := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|rgba?\(\s*\d|hsla?\(|[:\s,](white|black|red|green|blue|gray|grey|orange|yellow|purple)\s*(;|$)`)
	start := strings.Index(css, ".mp-cards{")
	if start < 0 {
		t.Fatal("the fleet blocks' styles are not in the document")
	}
	for _, r := range cssRules(css[start:]) {
		if lit.MatchString(r.body) {
			t.Errorf("%s{%s} writes a literal colour", r.sel, r.body)
		}
	}
	// The control: the literal check sees one.
	if !lit.MatchString("color:#fff") || !lit.MatchString("background:rgb(1 2 3)") || !lit.MatchString("color:white") || lit.MatchString("white-space:nowrap") {
		t.Error("the literal-colour check cannot see a literal")
	}
}

// TestTheFleetBlocksAreScriptFreeAndKeepNothing: a version of fleet blocks
// holds no html (its owner's view is script-free), keeps nothing, refers to
// no asset and has no theme notes; it carries the fleet styles (and the
// display ones, for .mp-sr), and a page without them carries neither.
func TestTheFleetBlocksAreScriptFreeAndKeepNothing(t *testing.T) {
	blocks, _, err := pages.Parse([]byte(`[{"type":"session","session":` + sess("A", "busy", "/agents/1") + `},{"type":"fleet"},` +
		`{"type":"officers","officers":[{"name":"O","mode":"live","running":true}]}]`))
	if err != nil {
		t.Fatal(err)
	}
	if pages.HasHTML(blocks) || pages.UploadTarget(blocks, pages.CustomComponent) {
		t.Error("fleet blocks count as html")
	}
	if keys := pages.KeepKeys(pages.Version{Version: 1, Blocks: blocks}); len(keys) != 0 {
		t.Errorf("fleet blocks keep %q", keys)
	}
	if refs := pages.AssetRefs(blocks); len(refs) != 0 {
		t.Errorf("fleet blocks refer to %q", refs)
	}
	if notes := pages.ThemeNotes(blocks); notes != nil {
		t.Errorf("fleet blocks have theme notes: %q", notes)
	}
	if !pages.HasFleet(blocks) || pages.HasFleet([]pages.Block{{Type: pages.BlockMarkdown, Text: "x"}}) {
		t.Error("HasFleet")
	}
	doc := pages.Content(pages.Version{Title: "x", Blocks: blocks}, fleetOptions())
	if !strings.Contains(doc, ".mp-card{") || !strings.Contains(doc, ".mp-sr{") {
		t.Error("a page of fleet blocks lacks the fleet styles or .mp-sr")
	}
	// Without the server's words for a time, a card still says the day.
	plain := pages.Content(pages.Version{Title: "x", Blocks: []pages.Block{{Type: pages.BlockSession, Session: &pages.SessionCard{Name: "A", State: "busy", LastActive: "2026-12-06T11:00:00Z"}}}},
		pages.RenderOptions{Markdown: ui.MarkdownHTML})
	if !strings.Contains(blocksOf(t, plain), `Active <time datetime="2026-12-06T11:00:00Z">on Dec 6, 2026</time>`) {
		t.Errorf("a time without When: %q", blocksOf(t, plain))
	}
}

// TestAPageWithoutFleetBlocksIsDrawnAsBefore: a page of markdown, sections
// and stats — what a fleet report was before these blocks — is drawn exactly
// as it was: the same blocks' markup (literal, as display_test.go pins each)
// and no fleet styles.
func TestAPageWithoutFleetBlocksIsDrawnAsBefore(t *testing.T) {
	raw := `[{"type":"markdown","text":"## Fleet"},` +
		`{"type":"stats","items":[{"value":"3","label":"Sessions"}]},` +
		`{"type":"sections","items":[{"title":"api","text":"- busy","open":true}]}]`
	doc := fleetDoc(t, raw)
	want := `<section class="mp-block mp-markdown"><h2>Fleet</h2></section>` + "\n" +
		`<section class="mp-block mp-stats mp-stats-grid"><dl class="mp-stats-tiles"><div class="mp-stat"><dt>Sessions</dt><dd class="mp-stat-value">3</dd></div></dl></section>` + "\n" +
		`<section class="mp-block mp-sections"><details class="mp-section" open><summary>api</summary><div class="mp-section-body"><div class="mp-markdown">` +
		`<ul class="my-1 list-disc space-y-0.5 pl-5"><li>busy</li></ul></div></div></details></section>` + "\n"
	if got := blocksOf(t, doc); got != want {
		t.Errorf("the old page's blocks\n got  %q\n want %q", got, want)
	}
	for _, bad := range []string{".mp-card{", ".mp-chip{", ".mp-budget", ".mp-session"} {
		if strings.Contains(doc, bad) {
			t.Errorf("a page without fleet blocks carries %q", bad)
		}
	}
	if !strings.Contains(doc, ".mp-callout{") {
		t.Error("the page lost its display styles")
	}
}
