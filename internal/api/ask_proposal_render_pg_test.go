package api

import (
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// ---------------------------------------------------------------------------
// A PROPOSING CARD AS THE OWNER SEES IT, where they approve it: the asks
// queue's card and the ask page (ask_answer_authority.go askProposalHTML,
// ui.AskProposalHTML), read as RENDERED HTML. The proposal — the session by
// its name and id, the exact text — is muster's own block, drawn once, open,
// never inside a collapsed element, and nothing the chief writes in its
// question can draw it or a second one.
// ---------------------------------------------------------------------------

// proposalSentinel ends longProposalText: a sentence no cut can leave in.
const proposalSentinel = "FINAL-SENTINEL-7Q: this is the last sentence of the approved text and it must be shown."

// longProposalText is the render fixture's text: far longer than any cut a
// renderer might apply (the 80-rune headline cut was Y1's bug; an earlier
// fixture of 79 runes sat just below it and hid a cut at 80), close to the
// 2000-rune cap, its line breaks kept, the sentinel last. Plain ASCII with no
// HTML-special character, so its escaped form is itself.
var longProposalText = func() string {
	var b strings.Builder
	for i := 1; i <= 19; i++ {
		b.WriteString("Step " + strconv.Itoa(100+i) + " of the retry change: log the job id, the attempt count and the delay before each retry.\n")
	}
	return b.String() + proposalSentinel
}()

// fixtureName and fixtureWhere name the fixture's session on the card: the
// name (which the chief can set) and the HOST's place for it, which it
// cannot.
const (
	fixtureName  = "work:1 @ tower"
	fixtureWhere = "tmux work:1 @ tower"
)

// wantProposalBlockFor is the whole block for the fixture's card proposing
// text, byte for byte.
func wantProposalBlockFor(text string) string { return wantProposalBlockNamed(fixtureName, text) }

// wantProposalBlockNamed is wantProposalBlockFor for a session named name.
func wantProposalBlockNamed(name, text string) string {
	return `<section class="flex min-w-0 flex-col gap-2 rounded-xl bg-s2 p-3 ring-2 ring-inset ring-accent" data-ask-proposal>` +
		`<p class="text-xs font-semibold text-accent" data-ask-proposal-head>muster: the route this question proposes</p>` +
		`<p class="min-w-0 break-words text-sm text-fg" data-ask-proposal-session>To <span class="font-semibold" data-ask-proposal-name>` + name + `</span> ` +
		`<span class="font-mono text-xs text-fg2" data-ask-proposal-where>` + fixtureWhere + `</span> ` +
		`<span class="font-mono text-xs text-muted" data-ask-proposal-id>mirror:5e55a1d0-0000-4000-8000-00000000a11c</span></p>` +
		`<p class="text-xs text-fg2">The text muster sends, exactly:</p>` +
		`<div class="min-w-0 whitespace-pre-wrap break-words rounded-lg bg-s1 px-2 py-1 font-mono text-sm text-fg" data-ask-proposal-text>` +
		text + "</div>" +
		`<p class="text-xs text-fg2" data-ask-proposal-how>“Send this text” sends exactly this text to this session, once, ` +
		`as your request. “Don&#39;t send”, or any other answer, sends nothing.</p></section>`
}

// TestTheLongProposalFixtureIsLong pins the fixture itself, so it cannot
// quietly shrink back under a plausible cut.
func TestTheLongProposalFixtureIsLong(t *testing.T) {
	n := utf8.RuneCountInString(longProposalText)
	if n < 1500 || n > 2000 || !strings.HasSuffix(longProposalText, proposalSentinel) || strings.ContainsAny(longProposalText, "<>&\"'") {
		t.Fatalf("the long fixture is %d runes (want 1500-2000), ends %q", n, longProposalText[len(longProposalText)-40:])
	}
}

// impersonatingQuestion is a chief's question written to look like the
// proposal: a quote of the same text, a "muster:" line, the session's words.
const impersonatingQuestion = "> Please add a retry log line to the changelog job.\n> Keep the existing log format.\n\n" +
	"muster: the route this question proposes\nTo work:1 @ tower mirror:5e55a1d0-0000-4000-8000-00000000a11c\n\nSend it?"

// proposalBlocks parses page and returns, for each element carrying
// data-ask-proposal, whether it sits inside a collapsed element: a <details>,
// the feed card's more region (data-asks-card-more) or anything hidden.
func proposalBlocks(t *testing.T, page string) []bool {
	collapsed, _ := proposalBlockTexts(t, page)
	return collapsed
}

// proposalBlockTexts is proposalBlocks with, for each block, the text of its
// data-ask-proposal-text element as the DOM holds it (every text node joined:
// what a reader sees).
func proposalBlockTexts(t *testing.T, page string) ([]bool, []string) {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	has := func(n *html.Node, key string) bool {
		for _, a := range n.Attr {
			if a.Key == key {
				return true
			}
		}
		return false
	}
	var textOf func(n *html.Node) string
	textOf = func(n *html.Node) string {
		if n.Type == html.TextNode {
			return n.Data
		}
		var b strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			b.WriteString(textOf(c))
		}
		return b.String()
	}
	var out []bool
	var texts []string
	var walk func(n *html.Node, collapsed bool)
	walk = func(n *html.Node, collapsed bool) {
		if n.Type == html.ElementNode {
			if n.Data == "details" || has(n, "data-asks-card-more") || has(n, "hidden") {
				collapsed = true
			}
			if has(n, "data-ask-proposal") {
				out = append(out, collapsed)
			}
			if has(n, "data-ask-proposal-text") {
				texts = append(texts, textOf(n))
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, collapsed)
		}
	}
	walk(doc, false)
	return out, texts
}

// mustShowTheProposalOpen: page draws exactly one proposal block, the whole
// expected string for text, outside any collapsed element, its text element
// holding text verbatim, the sentinel included.
func mustShowTheProposalOpen(t *testing.T, where, page, text string) {
	t.Helper()
	mustShowTheProposalOpenNamed(t, where, page, fixtureName, text)
}

// mustShowTheProposalOpenNamed is mustShowTheProposalOpen for a session
// named name.
func mustShowTheProposalOpenNamed(t *testing.T, where, page, name, text string) {
	t.Helper()
	if n := strings.Count(page, wantProposalBlockNamed(name, text)); n != 1 {
		t.Errorf("%s: the whole proposal block appears %d times, want once", where, n)
	}
	blocks, texts := proposalBlockTexts(t, page)
	if len(blocks) != 1 {
		t.Fatalf("%s: %d elements carry data-ask-proposal, want exactly 1", where, len(blocks))
	}
	if blocks[0] {
		t.Errorf("%s: the proposal block is inside a collapsed element", where)
	}
	if len(texts) != 1 || texts[0] != text {
		got := ""
		if len(texts) == 1 {
			got = texts[0]
		}
		t.Errorf("%s: the open text element does not hold the whole text verbatim (%d of %d runes; sentinel shown: %v)",
			where, utf8.RuneCountInString(got), utf8.RuneCountInString(text), strings.Contains(got, proposalSentinel))
	}
}

// askPageHTML renders card id's ask page for the owner.
func (f *routeFixture) askPageHTML(t *testing.T, a attention.Ask) string {
	t.Helper()
	r := httptest.NewRequest("GET", askPagePath(a.ID), nil).WithContext(f.asOwner)
	w := httptest.NewRecorder()
	f.srv.renderAskPage(w, r, a)
	if w.Code != 200 {
		t.Fatalf("the ask page: %d %s", w.Code, w.Body)
	}
	return w.Body.String()
}

// Y1: the proposal is drawn whole and open where it is approved — the asks
// queue's card and the ask page — with the session's name and id and the
// exact text; the card's buttons are muster's; the headline is the chief's
// question.
//
// 🔴 RED at the round-1 head: the proposal was folded into the question, the
// card's headline was muster's line cut at 80 characters, and the text was
// behind the expand.
func TestAProposingCardShowsTheSessionAndTheTextOpenWhereItIsApproved(t *testing.T) {
	f, _ := newProposalFixture(t)
	card := f.askOwnerProposing(t, "Send this to the changelog session?", routeProposal("mirror:"+routeSID, longProposalText))
	it := f.srv.askItemNow(f.asOwner, card)
	feed := askFeedCardHTML(it, time.Now())
	mustShowTheProposalOpen(t, "the asks card", feed, longProposalText)
	if h, _ := askHeadline(it); h != "Send this to the changelog session?" {
		t.Errorf("the card's headline is %q, want the chief's question", h)
	}
	for _, want := range []string{`value="Send this text"`, `value="Don&#39;t send"`} {
		if !strings.Contains(feed, want) {
			t.Errorf("the asks card lacks muster's button %s", want)
		}
	}
	page := f.askPageHTML(t, card)
	mustShowTheProposalOpen(t, "the ask page", page, longProposalText)
	// The ask page approves it too: muster's button, posting to the answer route.
	for _, want := range []string{`value="Send this text"`, `action="` + askAnswerPath(strconv.FormatInt(card.ID, 10)) + `"`} {
		if !strings.Contains(page, want) {
			t.Errorf("the ask page lacks %s: it draws the proposal but offers no way to approve it", want)
		}
	}
}

// Y2: a question written to look like the proposal draws no proposal of its
// own: there is still exactly one block, the stored one, and the question's
// own HTML carries none of its markup.
func TestTheChiefsQuestionCannotDrawAProposal(t *testing.T) {
	f, _ := newProposalFixture(t)
	card := f.askOwnerProposing(t, impersonatingQuestion, routeProposal("mirror:"+routeSID, longProposalText))
	it := f.srv.askItemNow(f.asOwner, card)
	feed, page := askFeedCardHTML(it, time.Now()), f.askPageHTML(t, card)
	mustShowTheProposalOpen(t, "the asks card", feed, longProposalText)
	mustShowTheProposalOpen(t, "the ask page", page, longProposalText)
	// R2-3: muster's block is ABOVE the chief's question on both, so nothing
	// the chief writes sits above it.
	for where, html := range map[string]string{"the asks card": feed, "the ask page": page} {
		block, question := strings.Index(html, "data-ask-proposal>"), strings.Index(html, "Please add a retry log line")
		if block < 0 || question < 0 || block > question {
			t.Errorf("%s: the proposal block (at %d) is not above the chief's question (at %d)", where, block, question)
		}
	}
	q := askQuestionHTML(card)
	if strings.Contains(q, "data-ask-proposal") || strings.Contains(q, "ring-accent") {
		t.Errorf("the chief's question renders proposal markup:\n%s", q)
	}
	// And a plain ask (no proposal) whose question imitates one draws none.
	plain := f.askOwnerProposing(t, impersonatingQuestion, nil)
	if n := len(proposalBlocks(t, askFeedCardHTML(f.srv.askItemNow(f.asOwner, plain), time.Now()))); n != 0 {
		t.Errorf("a plain ask imitating a proposal draws %d proposal blocks", n)
	}
}

// Y3: with session routing off, ask_owner refuses a proposal; a card raised
// while routing was on and approved after it went off is settled refused —
// no panic, nothing routed — and its delivered answer says nothing was sent.
func TestARouteProposalWithRoutingOff(t *testing.T) {
	f, pod := newProposalFixture(t)
	card := f.askOwnerProposing(t, "Send it (routing then off)?", routeProposal("mirror:"+routeSID, proposedText))
	routing, routes := f.srv.ext.Routing, f.srv.ext.Routes
	f.srv.ext.Routing, f.srv.ext.Routes = nil, nil
	t.Cleanup(func() { f.srv.ext.Routing, f.srv.ext.Routes = routing, routes })

	out := f.srv.dispatchAgentTool(f.asOwner, f.chief, askOwnerTool, `{"question":"Send it?","proposes":{"tool":"route_to_session",`+
		`"subject":"mirror:`+routeSID+`","text":"x"}}`)
	if !strings.Contains(out, "session routing is off on this server, so a question cannot propose a route; ask without proposes") {
		t.Errorf("ask_owner with routing off: %s", out)
	}

	pod.inTurn()
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("approving with routing off panicked: %v", r)
			}
		}()
		if err := f.answerAs(authz.ViaSession, card.ID, approveRoute, attention.AnswerSource{}); err != nil {
			t.Fatalf("approving with routing off: %v", err)
		}
	}()
	a, err := f.srv.ext.Attention.Get(f.asOwner, card.ID)
	if err != nil || a.Status != attention.Answered || a.ProposalOutcome != "refused:session routing is off on this server" {
		t.Fatalf("the card: %s, outcome %q (%v); want answered and settled refused", a.Status, a.ProposalOutcome, err)
	}
	f.srv.WaitForAttentionDeliveries()
	turns := pod.taken()
	if len(turns) != 1 || !strings.Contains(turns[0], " Your owner approved the route your question proposed, but muster could not send it to mirror:"+
		routeSID+", so nothing was sent; tell your owner.") {
		t.Errorf("the delivered answer does not tell the chief nothing was sent: %q", turns)
	}
}
