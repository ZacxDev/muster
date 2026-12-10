package api

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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

// wantProposalBlock is the whole block for the fixture's card, byte for byte.
const wantProposalBlock = `<section class="flex min-w-0 flex-col gap-2 rounded-xl bg-s2 p-3 ring-2 ring-inset ring-accent" data-ask-proposal>` +
	`<p class="text-xs font-semibold text-accent" data-ask-proposal-head>muster: the route this question proposes</p>` +
	`<p class="min-w-0 break-words text-sm text-fg" data-ask-proposal-session>To <span class="font-semibold" data-ask-proposal-name>work:1 @ tower</span> ` +
	`<span class="font-mono text-xs text-muted" data-ask-proposal-id>mirror:5e55a1d0-0000-4000-8000-00000000a11c</span></p>` +
	`<p class="text-xs text-fg2">The text muster sends, exactly:</p>` +
	`<div class="min-w-0 whitespace-pre-wrap break-words rounded-lg bg-s1 px-2 py-1 font-mono text-sm text-fg" data-ask-proposal-text>` +
	"Please add a retry log line to the changelog job.\nKeep the existing log format.</div>" +
	`<p class="text-xs text-fg2" data-ask-proposal-how>“Send this to work:1 @ tower” sends exactly this text to this session, once, ` +
	`as your request. “Don&#39;t send”, or any other answer, sends nothing.</p></section>`

// impersonatingQuestion is a chief's question written to look like the
// proposal: a quote of the same text, a "muster:" line, the session's words.
const impersonatingQuestion = "> Please add a retry log line to the changelog job.\n> Keep the existing log format.\n\n" +
	"muster: the route this question proposes\nTo work:1 @ tower mirror:5e55a1d0-0000-4000-8000-00000000a11c\n\nSend it?"

// proposalBlocks parses page and returns, for each element carrying
// data-ask-proposal, whether it sits inside a collapsed element: a <details>,
// the feed card's more region (data-asks-card-more) or anything hidden.
func proposalBlocks(t *testing.T, page string) []bool {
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
	var out []bool
	var walk func(n *html.Node, collapsed bool)
	walk = func(n *html.Node, collapsed bool) {
		if n.Type == html.ElementNode {
			if n.Data == "details" || has(n, "data-asks-card-more") || has(n, "hidden") {
				collapsed = true
			}
			if has(n, "data-ask-proposal") {
				out = append(out, collapsed)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, collapsed)
		}
	}
	walk(doc, false)
	return out
}

// mustShowTheProposalOpen: page draws exactly one proposal block, the whole
// expected string, outside any collapsed element.
func mustShowTheProposalOpen(t *testing.T, where, page string) {
	t.Helper()
	if n := strings.Count(page, wantProposalBlock); n != 1 {
		t.Errorf("%s: the whole proposal block appears %d times, want once:\n%s", where, n, page)
	}
	blocks := proposalBlocks(t, page)
	if len(blocks) != 1 {
		t.Fatalf("%s: %d elements carry data-ask-proposal, want exactly 1", where, len(blocks))
	}
	if blocks[0] {
		t.Errorf("%s: the proposal block is inside a collapsed element", where)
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
	card := f.askOwnerProposing(t, "Send this to the changelog session?", routeProposal("mirror:"+routeSID, proposedText))
	it := f.srv.askItemNow(f.asOwner, card)
	feed := askFeedCardHTML(it, time.Now())
	mustShowTheProposalOpen(t, "the asks card", feed)
	if h, _ := askHeadline(it); h != "Send this to the changelog session?" {
		t.Errorf("the card's headline is %q, want the chief's question", h)
	}
	for _, want := range []string{`value="` + "Send this to work:1 @ tower" + `"`, `value="Don&#39;t send"`} {
		if !strings.Contains(feed, want) {
			t.Errorf("the asks card lacks muster's button %s", want)
		}
	}
	mustShowTheProposalOpen(t, "the ask page", f.askPageHTML(t, card))
}

// Y2: a question written to look like the proposal draws no proposal of its
// own: there is still exactly one block, the stored one, and the question's
// own HTML carries none of its markup.
func TestTheChiefsQuestionCannotDrawAProposal(t *testing.T) {
	f, _ := newProposalFixture(t)
	card := f.askOwnerProposing(t, impersonatingQuestion, routeProposal("mirror:"+routeSID, proposedText))
	it := f.srv.askItemNow(f.asOwner, card)
	mustShowTheProposalOpen(t, "the asks card", askFeedCardHTML(it, time.Now()))
	mustShowTheProposalOpen(t, "the ask page", f.askPageHTML(t, card))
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
