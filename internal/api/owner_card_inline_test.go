package api

import (
	"context"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE CHIEF'S OWN QUESTION CARD, ANSWERED WHERE THE CHAT SHOWS IT (an operator
// report): the chief's ask_owner card, named in its reply with [[ask:<id>]],
// was drawn with Open only, and so was answered on the ask page instead of in
// the chat. And an opencode chief's ask_owner card, whose stored result is
// empty, was drawn from the transcript naming no card, so its tap settled
// nothing and the card stayed open in the queue.

// The fixture: owner 1's chief (agent 40, chiefLog's) asked card ocCard in
// its chat "ck-a" with three options. Every question, option and key is
// distinct from every other and from every id.
const (
	ocCard    = int64(731)
	ocOther   = int64(732) // the same chief's older card, another chat
	ocAgents  = int64(733) // another agent's owner card
	ocPlainQ  = int64(734) // the chief's attention_ask (no owner card)
	ocCard2   = int64(735) // a second card, asked after ocCard with no typed line between
	ocSession = "ck-a"
)

// ownerCardAsks is mentionAsks with the agent read ownerCardsFor takes
// (SessionAsks: every row of the agent, as the store's own query, open first).
type ownerCardAsks struct {
	attention.Store
	rows map[int64]attention.Ask
}

func (m ownerCardAsks) Get(_ context.Context, id int64) (attention.Ask, error) {
	if a, ok := m.rows[id]; ok {
		return a, nil
	}
	return attention.Ask{}, attention.ErrNotFound
}

func (m ownerCardAsks) Open(ctx context.Context) ([]attention.Ask, error) {
	return openRowsOf(ctx, m.rows), nil
}

func (m ownerCardAsks) SessionAsks(_ context.Context, q attention.SessionAsksQuery) ([]attention.Ask, error) {
	var out []attention.Ask
	for _, a := range m.rows {
		if q.AgentID > 0 && a.Asker.AgentID == q.AgentID {
			out = append(out, a)
		}
	}
	return out, nil
}

func ownerCardRows(at time.Time) map[int64]attention.Ask {
	card := func(id, agent int64, q, session string, created time.Time, opts ...string) attention.Ask {
		return attention.Ask{ID: id, Kind: attention.KindAsk, Owner: 1, Asker: attention.Asker{AgentID: agent, Label: "chief"},
			Question: q, Options: opts, Status: attention.Open, OwnerCard: true, AskedSession: session,
			CreatedAt: created, ExpiresAt: at.Add(time.Hour)}
	}
	rows := map[int64]attention.Ask{
		ocCard:   card(ocCard, 40, "Which build should ship?", ocSession, at.Add(500*time.Millisecond), "Stable", "Beta", "Hold it"),
		ocOther:  card(ocOther, 40, "Rename the staging bucket?", "ck-old", at.Add(-time.Hour), "Rename", "Keep"),
		ocAgents: card(ocAgents, 41, "Another agent's card?", ocSession, at.Add(400*time.Millisecond), "Yes"),
		ocPlainQ: card(ocPlainQ, 40, "A plain question of the chief's?", ocSession, at.Add(100*time.Millisecond), "Fine"),
		ocCard2:  card(ocCard2, 40, "Which region should host it?", ocSession, at.Add(600*time.Millisecond), "east", "west"),
	}
	p := rows[ocPlainQ]
	p.OwnerCard = false
	rows[ocPlainQ] = p
	return rows
}

func ownerCardServer(t *testing.T, at time.Time) *Server {
	t.Helper()
	s, _ := mentionServer(t)
	ext := s.ext
	ext.Attention = ownerCardAsks{rows: ownerCardRows(at)}
	s.UseExtensions(ext)
	return s
}

// chiefChatLog draws owner 1's chief's chat session key holding lines,
// through withChatLogLive (every renderer of #chat-log's wiring).
func chiefChatLog(t *testing.T, s *Server, key string, lines []ui.ChatLine) string {
	t.Helper()
	v := ui.AgentDetailView{Name: "chief", Status: "running", Messages: lines}
	s.withChatLogLive(cardsAs(1), &v, agents.ChatSession{AgentID: 40, SessionKey: key})
	body, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// withoutPin is html less the chief chat's pinned group (ui askPinGroup).
func withoutPin(html string) string {
	i := strings.Index(html, `<section data-ask-pin=""`)
	if i < 0 {
		return html
	}
	j := strings.Index(html[i:], "</section>")
	if j < 0 {
		return html[:i]
	}
	return html[:i] + html[i+j+len("</section>"):]
}

// optionValueRe is an option button's value (ui askCardControls' markup).
var optionValueRe = regexp.MustCompile(`name="option" value="([^"]+)" data-ask-card-option=""`)

func cardOptions(html string) []string {
	var out []string
	for _, m := range optionValueRe.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestTheChiefsOwnCardNamedInItsChatIsAnsweredThere: the reply naming the
// chief's own ask_owner card draws the card WITH its options, a box and Send
// — never Open alone — and, in the very chat it was asked in, its form is
// marked for the chat to send the answer as the owner's next message
// (ui.AskCardInChatAttr). In another of the chief's chats, or off any chat
// (the live read), the card is answered through the answer route instead. RED
// at origin/main: the card drew Open only (askKindAnswersInline leaves owner
// cards out).
func TestTheChiefsOwnCardNamedInItsChatIsAnsweredThere(t *testing.T) {
	s := ownerCardServer(t, time.Now())
	reply := append(askedRows("call_a", ocCard, ocCardArgs),
		ui.ChatLine{ID: 10, Role: "user", Content: "which one?", Typed: true},
		ui.ChatLine{ID: 11, Role: "assistant", Content: "Pick one: " + askMarker(ocCard)})
	id := strconv.FormatInt(ocCard, 10)
	form := `<form id="akf-` + id + `" method="post" action="/attention/asks/` + id + `/answer" hidden hx-boost="false" data-ask-card-form="` + id + `"`

	// The chat's own cards: the chief's other open asks of ck-a, which no call
	// here draws, are pinned above it (chief_chat_asks_test.go).
	here := withoutPin(chiefChatLog(t, s, ocSession, reply))
	if got := strings.Join(cardOptions(here), "|"); got != "Stable|Beta|Hold it" {
		t.Fatalf("the card's options are %q, want Stable|Beta|Hold it:\n%s", got, here)
	}
	for _, want := range []string{form + ` ` + ui.AskCardInChatAttr + `=""></form>`, `data-ask-card-text=""`, `data-ask-card-send=""`} {
		if !strings.Contains(here, want) {
			t.Errorf("in the chat it was asked in, the card lacks %s:\n%s", want, here)
		}
	}
	if strings.Contains(here, "data-ask-card-open-link") {
		t.Errorf("the card is Open only:\n%s", here)
	}

	// Another of the chief's chats: answered on the card, through the route.
	// It pins the chief's other open asks too, whichever chat asked them
	// (chiefPinnedAsks: every chief chat pins them all).
	full := chiefChatLog(t, s, "ck-b", reply)
	if got := strings.Join(cardOptions(ccPin(full)), "|"); got != "east|west|Fine|Rename|Keep" {
		t.Errorf("in another chat the pin's options are %q", got)
	}
	there := withoutPin(full)
	if got := strings.Join(cardOptions(there), "|"); got != "Stable|Beta|Hold it" {
		t.Errorf("in another chat the card's options are %q", got)
	}
	if !strings.Contains(there, form+`></form>`) || strings.Contains(there, ui.AskCardInChatAttr) {
		t.Errorf("in another chat the card is not the answer route's alone:\n%s", there)
	}

	// Off any chat (the cards' live read, handleAskCards): the route.
	c, ok := s.askMentionCard(cardsAs(1), ocCard)
	if !ok || c.AnswerPath != "/attention/asks/"+id+"/answer" || c.InChat || len(c.Options) != 3 {
		t.Errorf("off any chat: %+v %v", c, ok)
	}
	// Another agent's owner card, asked in a session of the same key: never
	// the chief's chat's to answer as its message.
	// (The chat's drawn set names it, so only the asker check can refuse it.)
	ctx, chat := withAskCardChat(cardsAs(1), agents.ChatSession{AgentID: 40, SessionKey: ocSession})
	chat.once.Do(func() { chat.drawn = map[int64]bool{ocAgents: true} })
	if c, ok := s.askCardOf(ctx, ownerCardRows(time.Now())[ocAgents], askCardOwn); !ok || c.InChat {
		t.Errorf("another agent's card in the chief's chat: %+v %v", c, ok)
	}
}

const (
	ocCardArgs  = `{"question":"Which build should ship?","options":[{"label":"Stable"},{"label":"Beta"},{"label":"Hold it"}]}`
	ocCard2Args = `{"question":"Which region should host it?","options":[{"label":"east"},{"label":"west"}]}`
)

// askedRows is an ask_owner call (tool) whose result names card id.
func askedRows(tool string, id int64, args string) []ui.ChatLine {
	return []ui.ChatLine{
		{Role: "assistant", Kind: "tool_call", ToolID: tool, ToolName: "ask_owner", Content: args},
		{Role: "assistant", Kind: "tool_result", ToolID: tool, ToolName: "ask_owner", ToolOK: true,
			Content: `{"asked":true,"ask_id":` + strconv.FormatInt(id, 10) + `}`},
	}
}

// TestOnlyTheCardTheChatDrawsIsAnsweredAsAMessage (#496's one card per
// answer): two questions since the owner last typed — the chat draws the
// first as its card and the second as its plain row, since one bare answer
// cannot say which it answers. Named in the chief's reply, the first card is
// answered in the chat as the owner's next message, the second through the
// answer route, whose note to the chief names the question. RED at f14e1d6:
// both cards were marked to send a bare message.
func TestOnlyTheCardTheChatDrawsIsAnsweredAsAMessage(t *testing.T) {
	s := ownerCardServer(t, time.Now())
	lines := append(append(askedRows("call_a", ocCard, ocCardArgs), askedRows("call_b", ocCard2, ocCard2Args)...),
		ui.ChatLine{ID: 11, Role: "assistant", Content: "Two questions: " + askMarker(ocCard) + " and " + askMarker(ocCard2)})
	html := chiefChatLog(t, s, ocSession, lines)
	form := func(id int64) string {
		sid := strconv.FormatInt(id, 10)
		return `<form id="akf-` + sid + `" method="post" action="/attention/asks/` + sid + `/answer" hidden hx-boost="false" data-ask-card-form="` + sid + `"`
	}
	if !strings.Contains(html, form(ocCard)+` `+ui.AskCardInChatAttr+`=""></form>`) {
		t.Errorf("the card the chat draws is not answered as a message:\n%s", html)
	}
	if !strings.Contains(html, form(ocCard2)+`></form>`) {
		t.Errorf("the second question, drawn as a row, is answered as a bare message:\n%s", html)
	}
	if n := strings.Count(html, `data-owner-ask-pick="`); n != 3 {
		t.Errorf("%d question-card buttons, want the first card's 3 alone", n)
	}
}

// fakeProposals is a ChiefDispatch whose proposal store knows one card's
// proposal: ask is a chief proposal's card.
type fakeProposals struct {
	plugins.DispatchStore
	proposalStore
	ask int64
}

func (f fakeProposals) ProposalByAsk(_ context.Context, id int64) (plugins.Proposal, error) {
	if id == f.ask {
		return plugins.Proposal{ID: 9, Kind: plugins.ProposalSuccession}, nil
	}
	return plugins.Proposal{}, plugins.ErrProposalNotFound
}

// TestAnOwnerCardThatStartsSomethingIsOpenedOnItsPage is the rule's table
// (ownerCardAnswersInline), one field at a time from the chief's plain card,
// so each refusal is its own field's: a card proposing a route, a chief
// proposal's card, one with files or a step-up, one not open, a notice,
// another owner's, one put to the chief, a task's, a system asker's.
func TestAnOwnerCardThatStartsSomethingIsOpenedOnItsPage(t *testing.T) {
	s := ownerCardServer(t, time.Now())
	base := ownerCardRows(time.Now())[ocCard]
	if !s.ownerCardAnswersInline(cardsAs(1), base, 1) {
		t.Fatal("the chief's plain card is not answered in place")
	}
	for name, f := range map[string]func(*attention.Ask){
		"not an owner card": func(a *attention.Ask) { a.OwnerCard = false },
		"proposes a route":  func(a *attention.Ask) { a.Proposes = &attention.Proposal{Tool: "route_to_session"} },
		"files":             func(a *attention.Ask) { a.Attachments = []attention.Attachment{{ID: "u1", Name: "plan.pdf"}} },
		"step-up":           func(a *attention.Ask) { a.StepUp = &attention.StepUpCard{Title: "x"} },
		"expired":           func(a *attention.Ask) { a.Status = attention.Expired },
		"answered":          func(a *attention.Ask) { a.Status = attention.AnsweredInSession },
		"a notice":          func(a *attention.Ask) { a.Kind = attention.KindNotice },
		"another owner":     func(a *attention.Ask) { a.Owner = 2 },
		"to the chief":      func(a *attention.Ask) { a.ToChief = true },
		"a task's":          func(a *attention.Ask) { a.TaskID = 9 },
		"system asker":      func(a *attention.Ask) { a.Asker = attention.Asker{System: true} },
	} {
		a := base
		f(&a)
		if s.ownerCardAnswersInline(cardsAs(1), a, 1) {
			t.Errorf("%s: answered in place", name)
		}
	}
	// A chief proposal's card (its proposal row): opened on its page, where
	// it is shown whole. The control: the same server answers the plain card.
	ext := s.ext
	ext.ChiefDispatch = fakeProposals{ask: ocCard}
	s.UseExtensions(ext)
	if s.ownerCardAnswersInline(cardsAs(1), base, 1) {
		t.Error("a chief proposal's card is answered in place")
	}
	other := base
	other.ID = ocOther
	if !s.ownerCardAnswersInline(cardsAs(1), other, 1) {
		t.Error("with a proposal store, a card that is no proposal's is not answered in place")
	}
}

// TestAnOpencodeChiefsAskOwnerIsItsStoredCard: an opencode chief's ask_owner
// result is stored EMPTY, so it names no card; the chat draws the call as the
// chief's own owner card asked in this chat with exactly the call's question
// and options — its ask id on the card, so a tap settles THAT card — never
// another of the chief's cards, another agent's, a plain ask of its own, or
// one asked in another chat. RED at origin/main: the card named no ask
// (data-owner-ask-id absent).
func TestAnOpencodeChiefsAskOwnerIsItsStoredCard(t *testing.T) {
	at := time.Now().Add(-time.Minute)
	s := ownerCardServer(t, at)
	end := at.Add(time.Second) // the turn's rows are stored when it ends
	lines := []ui.ChatLine{
		{ID: 1, Role: "user", Content: "Which build?", Typed: true, At: at.Add(-time.Second)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "call_oc1", ToolName: "muster_ask_owner", Content: ocCardArgs, At: end},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "call_oc1", ToolName: "muster_ask_owner", ToolOK: true, Content: "", At: end},
	}
	chat := agents.ChatSession{AgentID: 40, SessionKey: ocSession}
	got := s.ownerCardsFor(cardsAs(1), chat, lines)
	if st, ok := got["call_oc1"]; !ok || st.AskID != ocCard || st.Status != ui.OwnerCardOpen {
		t.Fatalf("the call's card: %+v (all: %+v)", st, got)
	}
	html := chiefChatLog(t, s, ocSession, lines)
	if !strings.Contains(html, `data-owner-ask-state="waiting" data-tool-id="call_oc1" data-owner-ask-id="`+strconv.FormatInt(ocCard, 10)+`"`) {
		t.Errorf("the card does not name its stored ask:\n%s", html)
	}
	// A result that names its card keeps naming it (the gateway chief's).
	named := append([]ui.ChatLine(nil), lines...)
	named[2].Content = `{"asked":true,"ask_id":` + strconv.FormatInt(ocOther, 10) + `}`
	if st := s.ownerCardsFor(cardsAs(1), chat, named)["call_oc1"]; st.AskID != ocOther {
		t.Errorf("a named result's card: %+v", st)
	}
	// Rows stored long after the card was filed: still that card.
	late := append([]ui.ChatLine(nil), lines...)
	late[1].At, late[2].At = at.Add(10*time.Minute), at.Add(10*time.Minute)
	if st := s.ownerCardsFor(cardsAs(1), chat, late)["call_oc1"]; st.AskID != ocCard {
		t.Errorf("rows stored long after: %+v", st)
	}
	// The same question drawn in another chat of the chief's: its card is not
	// that chat's (asked in ck-a); the transcript's card is drawn, bound to none.
	if st, ok := s.ownerCardsFor(cardsAs(1), agents.ChatSession{AgentID: 40, SessionKey: "ck-b"}, lines)["call_oc1"]; ok {
		t.Errorf("another chat took %+v", st)
	}
}
