package api

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/ui"
)

// "CHIEF: NEVER CLOSE", ITS EDGES (round 1 of #1343): a forged card id, the
// chief predicate's label comparison and an unreadable agent list, and the
// chief's own pool of open asks.

// recordingCards is the attention store with AnswerCardInSession RECORDED and
// NOT run: what the server-side check (chiefCardAnswered) lets reach the
// store, with the store's own SQL guard out of the way.
type recordingCards struct {
	attention.Store
	mu  sync.Mutex
	ids []int64
}

func (r *recordingCards) AnswerCardInSession(_ context.Context, _ attention.Asker, id int64, _ string) (attention.Ask, error) {
	r.mu.Lock()
	r.ids = append(r.ids, id)
	r.mu.Unlock()
	return attention.Ask{}, attention.ErrNotOpen
}

// forgedCards is the chief's plain ask, its task gate and a DISPATCHED
// agent's owner card, by name: none of them is this chief's ask_owner card.
func forgedCards(t *testing.T, f *attnFixture, chief agents.Agent) map[string]int64 {
	t.Helper()
	task, err := f.notes.Create(asUser(1), notes.Note{Body: "Ship the export fix", Status: notes.StatusOpen})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := f.attn.Create(asUser(1), attention.New{Asker: attention.Asker{AgentID: chief.ID}, Question: "Which week?", Options: []string{"This", "Next"}})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := f.attn.Create(asUser(1), attention.New{Asker: attention.Asker{AgentID: chief.ID, Label: "chief"}, Question: "Task needs you", TaskID: task.ID, Options: []string{"Release"}})
	if err != nil {
		t.Fatal(err)
	}
	theirs, err := f.srv.raiseOwnerCard(asUser(1), f.op, "The worker's card?", []string{"a", "b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	return map[string]int64{"the chief's plain ask": plain.ID, "its task gate": gate.ID, "a dispatched agent's card": theirs.ID}
}

// sendNaming posts text to agent name's chat as a card's answer, naming card.
func sendNaming(t *testing.T, f *attnFixture, name, text string, card int64) {
	t.Helper()
	rd, hdr := form(url.Values{"text": {text}, ui.OwnerCardField: {strconv.FormatInt(card, 10)}})
	if w := f.call(t, http.MethodPost, "/agents/"+name+"/send", rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
		t.Fatalf("send to %s: %d %s", name, w.Code, w.Body)
	}
}

// TestAForgedCardIdClosesNothing: a chief-chat send that names, as the card it
// answers, the chief's plain ask, its task gate or a dispatched agent's card —
// none of them this chief's ask_owner card — leaves all three open, through
// the real route and the real store (both layers).
func TestAForgedCardIdClosesNothing(t *testing.T) {
	f := newAttnFixture(t, func(ext *Extensions, _ *pgxpool.Pool) { ext.Gateway = &turnGateway{} })
	chief := f.agentFor(t, 1, "forgechief-"+strconv.FormatInt(time.Now().UnixNano(), 36), "chief", "forge-chief-tok-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	for name, id := range forgedCards(t, f, chief) {
		sendNaming(t, f, chief.Name, "yes, go", id)
		if a := f.askStatus(t, id); a.Status != attention.Open {
			t.Errorf("%s after a send naming it: %s; want open", name, a.Status)
		}
	}
}

// TestTheServerRefusesAForgedCardIdBeforeTheStore is the SERVER layer alone
// (chiefCardAnswered's check): with the store's AnswerCardInSession recorded
// and not run, a forged id never reaches it. The control: the chief's own
// card does.
func TestTheServerRefusesAForgedCardIdBeforeTheStore(t *testing.T) {
	rec := &recordingCards{}
	f := newAttnFixture(t, func(ext *Extensions, _ *pgxpool.Pool) {
		ext.Gateway = &turnGateway{}
		rec.Store = ext.Attention
		ext.Attention = rec
	})
	chief := f.agentFor(t, 1, "forgechief2-"+strconv.FormatInt(time.Now().UnixNano(), 36), "chief", "forge-chief2-tok-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	ids := forgedCards(t, f, chief)
	for _, id := range ids {
		f.srv.askerAddressedCard(asUser(1), attention.Asker{AgentID: chief.ID}, "yes, go", id)
	}
	rec.mu.Lock()
	reached := append([]int64(nil), rec.ids...)
	rec.mu.Unlock()
	if len(reached) != 0 {
		t.Errorf("forged ids reached the store: %v (of %v)", reached, ids)
	}
	own, err := f.srv.raiseOwnerCard(asUser(1), chief, "Its own card?", []string{"a", "b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	f.srv.askerAddressedCard(asUser(1), attention.Asker{AgentID: chief.ID}, "a", own.ID)
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.ids) != 1 || rec.ids[0] != own.ID {
		t.Errorf("control: the chief's own card reached the store as %v; want [%d]", rec.ids, own.ID)
	}
}

// TestTheStoreRefusesAForgedCardId is the STORE layer alone (the SQL guard of
// attention.AnswerCardInSession), called with no server check in front: each
// forged id is refused (ErrNotOpen) and stays open. The control: the chief's
// own card is settled.
func TestTheStoreRefusesAForgedCardId(t *testing.T) {
	f := newAttnFixture(t)
	chief := f.agentFor(t, 1, "forgechief3-"+strconv.FormatInt(time.Now().UnixNano(), 36), "chief", "forge-chief3-tok-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	asker := attention.Asker{AgentID: chief.ID}
	for name, id := range forgedCards(t, f, chief) {
		if _, err := f.attn.AnswerCardInSession(asUser(1), asker, id, "yes, go"); !errors.Is(err, attention.ErrNotOpen) {
			t.Errorf("%s: the store answered %v; want ErrNotOpen", name, err)
		}
		if a := f.askStatus(t, id); a.Status != attention.Open {
			t.Errorf("%s: %s; want open", name, a.Status)
		}
	}
	own, err := f.srv.raiseOwnerCard(asUser(1), chief, "Its own card?", []string{"a", "b"}, "")
	if err != nil {
		t.Fatal(err)
	}
	if a, err := f.attn.AnswerCardInSession(asUser(1), asker, own.ID, "a"); err != nil || a.Status != attention.AnsweredInSession {
		t.Fatalf("control: the chief's own card: %+v %v", a.Status, err)
	}
}

// flakyAgents is the agent store whose List fails while fail is set.
type flakyAgents struct {
	agents.Store
	fail *atomic.Bool
}

func (f flakyAgents) List(ctx context.Context) ([]agents.Agent, error) {
	if f.fail.Load() {
		return nil, errors.New("agents: read failed")
	}
	return f.Store.List(ctx)
}

// TestTheChiefPredicateFailsClosedAndReadsTheLabelAsResolveChiefDoes: an
// agent list that cannot be read makes every asker a chief (a message closes
// none of its asks); a SECOND agent labelled " Chief " (another case, spaces
// around — resolveChief's own comparison) is a chief's chat too. CONTROL: a
// dispatched agent's ask is answered by a message to it. RED at ff70aa41: an
// unreadable list closed the ask; " Chief " (== "chief" failing) was swept.
func TestTheChiefPredicateFailsClosedAndReadsTheLabelAsResolveChiefDoes(t *testing.T) {
	fail := &atomic.Bool{}
	f := newAttnFixture(t, func(ext *Extensions, _ *pgxpool.Pool) { ext.Agents = flakyAgents{Store: ext.Agents, fail: fail} })
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	first := f.agentFor(t, 1, "firstchief-"+stamp, "chief", "first-chief-tok-"+stamp)
	second := f.agentFor(t, 1, "secondchief-"+stamp, " Chief ", "second-chief-tok-"+stamp)
	if !strings.Contains(second.DisplayName, "Chief") || second.ID < first.ID {
		t.Fatalf("fixture: the second chief row %+v", second)
	}
	ask := func(a agents.Agent, q string) int64 {
		t.Helper()
		got, err := f.attn.Create(asUser(1), attention.New{Asker: attention.Asker{AgentID: a.ID}, Question: q})
		if err != nil {
			t.Fatal(err)
		}
		return got.ID
	}
	labelled := ask(second, "Ship it?")
	f.srv.askerAddressedCard(asUser(1), attention.Asker{AgentID: second.ID}, "unrelated", 0)
	if a := f.askStatus(t, labelled); a.Status != attention.Open {
		t.Errorf(`the " Chief " agent's ask after a typed line: %s; want open`, a.Status)
	}
	unread := ask(f.op, "Which branch?")
	fail.Store(true)
	f.srv.askerAddressedCard(asUser(1), attention.Asker{AgentID: f.op.ID}, "use main", 0)
	fail.Store(false)
	if a := f.askStatus(t, unread); a.Status != attention.Open {
		t.Errorf("with the agent list unreadable a message closed the ask: %s; want open", a.Status)
	}
	// CONTROL: readable again, the dispatched agent's message answers it.
	f.srv.askerAddressedCard(asUser(1), attention.Asker{AgentID: f.op.ID}, "use main", 0)
	if a := f.askStatus(t, unread); a.Status != attention.AnsweredInSession {
		t.Fatalf("control: the dispatched agent's ask after its message: %s", a.Status)
	}
}

// TestTheChiefsOpenAsksCannotRefuseAnotherAsker: the chief's own open asks are
// a pool of their own (attention.MaxOpenPerChief): with the chief's pool FULL,
// another asker still files every ask up to the owner's whole cap
// (attention.MaxOpenPerOwner), and the chief's next is refused with its own
// error. RED at ff70aa41: the chief's asks counted toward the owner's cap, so
// the other asker was refused at MaxOpenPerOwner - MaxOpenPerChief.
func TestTheChiefsOpenAsksCannotRefuseAnotherAsker(t *testing.T) {
	f := newAttnFixture(t)
	owner := f.newMember(t)
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
	chief := f.agentFor(t, owner, "capchief-"+stamp, "chief", "cap-chief-tok-"+stamp)
	worker := f.agentFor(t, owner, "capworker-"+stamp, "", "cap-worker-tok-"+stamp)
	create := func(a agents.Agent, i int) error {
		_, err := f.srv.ext.Attention.Create(asUser(owner), attention.New{Asker: attention.Asker{AgentID: a.ID}, Question: "Q " + strconv.Itoa(i) + "?"})
		return err
	}
	for i := 0; i < attention.MaxOpenPerChief; i++ {
		if err := create(chief, i); err != nil {
			t.Fatalf("the chief's ask %d: %v", i, err)
		}
	}
	if err := create(chief, -1); !errors.Is(err, attention.ErrTooManyForChief) {
		t.Fatalf("the chief past its pool: %v; want ErrTooManyForChief", err)
	}
	for i := 0; i < attention.MaxOpenPerOwner; i++ {
		if err := create(worker, i); err != nil {
			t.Fatalf("the worker's ask %d with the chief's pool full: %v", i, err)
		}
	}
	if err := create(worker, -1); !errors.Is(err, attention.ErrTooMany) {
		t.Fatalf("the worker past the owner's cap: %v; want ErrTooMany", err)
	}
}
