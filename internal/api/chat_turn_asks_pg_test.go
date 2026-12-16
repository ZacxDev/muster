package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// AN ASK OF THE TURN STILL RUNNING IS IN ITS CHAT NOW (chat_turn_asks.go), on
// a real Postgres. The repro: the chief's turn began with the owner's typed
// line, the chief filed a question in this chat and is still waiting on it, so
// the turn's rows — the call that raised it among them — are not stored yet.
// At origin/main the chat drew no card for it at its end: there was no call
// to draw it under, and an open owner card was at best pinned at the top of
// the chat, out of sight (the browser spec chief-turn-asks.spec.ts is the
// red-before-green repro; here the slot itself is pinned).

// turnAskIDs is the asks of v's running-turn slot.
func turnAskIDs(v ui.AgentDetailView) []int64 {
	var out []int64
	for _, c := range v.TurnAsks {
		out = append(out, c.ID)
	}
	return out
}

func TestAnAskOfTheRunningTurnIsDrawnAtTheChatsEnd(t *testing.T) {
	f := newMatchFixture(t)
	f.begin(t)
	card := f.raise(t, true, "Which build should ship?", "Stable", "Beta")
	plain, err := f.attn.Create(asUser(f.member), attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Which week is the launch?", Options: []string{"This week", "Next week"}, AskedSession: f.sess.SessionKey})
	if err != nil {
		t.Fatal(err)
	}
	// Another chat's ask (a side chat's key), filed now too: never this chat's.
	elsewhere, err := f.attn.Create(asUser(f.member), attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Which venue should we book?", Options: []string{"Hall", "Roof"}, OwnerCard: true, AskedSession: f.sess.SessionKey + ":side"})
	if err != nil {
		t.Fatal(err)
	}

	// While the turn runs: no row of it is stored yet.
	running := f.srv.countSessionTurn(f.chief, f.sess.SessionKey)
	v := f.drawn(t)
	if !v.TurnAsksLive {
		t.Fatal("the chief's chat draws no slot for its running turn's asks")
	}
	if got := turnAskIDs(v); len(got) != 2 || got[0] != card || got[1] != plain.ID {
		t.Fatalf("the running turn's asks are %v, want [%d %d] (another chat's is %d)", got, card, plain.ID, elsewhere.ID)
	}
	for _, c := range v.PinnedAsks {
		if c.ID == card || c.ID == plain.ID {
			t.Errorf("ask %d is pinned as well as drawn at the chat's end", c.ID)
		}
	}
	raw, _, err := ui.ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	slot := strings.Index(body, `id="`+ui.TurnAsksID+`"`)
	row := strings.Index(body, `id="ask-card-`+strconv.FormatInt(card, 10)+`"`)
	working := strings.Index(body, `id="chat-working"`)
	if slot < 0 || row < slot || working < row {
		t.Errorf("the card is not in the slot at the chat's end (slot %d, card %d, working %d)", slot, row, working)
	}
	tag := body[slot:]
	tag = tag[:strings.IndexByte(tag, '>')]
	if !strings.Contains(tag, `hx-trigger="`+ui.TurnAsksTrigger+`"`) {
		t.Error("the slot is not re-read when an ask changes")
	}
	// Its own target: #chat-log's inherited hx-target="this" would swap the
	// whole log for the slot's cards (seen in the browser before this line).
	if !strings.Contains(tag, `hx-target="this"`) || !strings.Contains(tag, `hx-swap="innerHTML"`) {
		t.Errorf("the slot does not swap only itself: %s", tag)
	}

	// Its re-read (the slot's own request) draws the same two cards.
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/ui/agents/"+f.chief.Name+"/chat-log?part="+ui.TurnAsksPart, nil).WithContext(asUser(f.member))
	f.srv.serveChatTurnAsks(w, r, f.chief, f.sess)
	for _, id := range []int64{card, plain.ID} {
		if !strings.Contains(w.Body.String(), `id="ask-card-`+strconv.FormatInt(id, 10)+`"`) {
			t.Errorf("the slot's re-read lacks ask %d:\n%s", id, w.Body.String())
		}
	}
	if strings.Contains(w.Body.String(), `data-ask-card-row="`+strconv.FormatInt(elsewhere.ID, 10)+`"`) {
		t.Error("the slot's re-read draws another chat's ask")
	}

	running()
	// The turn's count has ended and its rows are not stored yet (every door
	// stores them after its count ends: "THE ROWS DECIDE"). The asks stay in
	// the slot, at the chat's end — never only the pin's, at the top, out of
	// view — and the slot's re-read still draws them.
	v = f.drawn(t)
	if got := turnAskIDs(v); len(got) != 2 || got[0] != card || got[1] != plain.ID {
		t.Errorf("between the turn's end and its rows the slot draws %v, want [%d %d]", got, card, plain.ID)
	}
	for _, c := range v.PinnedAsks {
		if c.ID == card || c.ID == plain.ID {
			t.Errorf("between the turn's end and its rows ask %d is pinned", c.ID)
		}
	}
	w = httptest.NewRecorder()
	f.srv.serveChatTurnAsks(w, r, f.chief, f.sess)
	for _, id := range []int64{card, plain.ID} {
		if !strings.Contains(w.Body.String(), `id="ask-card-`+strconv.FormatInt(id, 10)+`"`) {
			t.Errorf("between the turn's end and its rows the slot's re-read lacks ask %d:\n%s", id, w.Body.String())
		}
	}
	// The turn ends: its rows are stored, its calls draw the cards, and the
	// slot is empty.
	v = f.drawn(t, append(emptyCall(askOwnerTool, "c_build", mBuildArgs),
		emptyCall(attentionAskTool, "c_week", `{"question":"Which week is the launch?","options":["This week","Next week"]}`)...)...)
	if got := turnAskIDs(v); len(got) != 0 {
		t.Errorf("after the turn the slot still draws %v", got)
	}
	if got := v.OwnerCards["c_build"].AskID; got != card {
		t.Errorf("after the turn the question's call draws ask %d, want %d", got, card)
	}
	if got := v.AskCards["c_week"].ID; got != plain.ID {
		t.Errorf("after the turn the attention_ask call draws ask %d, want %d", got, plain.ID)
	}
}

// TestTheTurnAsksSlotListensForTheEventTheServerSends: the slot re-reads on
// the event attentionChanged broadcasts; a rename on one side alone would
// leave it never re-read (no DB needed).
func TestTheTurnAsksSlotListensForTheEventTheServerSends(t *testing.T) {
	if ui.AttentionChangedEvent != EventAttentionChanged {
		t.Fatalf("the slot listens for %q; the server sends %q", ui.AttentionChangedEvent, EventAttentionChanged)
	}
}
