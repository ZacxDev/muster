package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/stepup"
)

// YOUR ANSWER COUNTS AS YOUR SAY-SO, CHAINED FROM YOUR TYPED MESSAGE
// (chief_say_so.go), on a real Postgres, through agent_dispatch's owner_asked
// gate release (dispatchTurnFor: the one check agent_dispatch, its gate
// release and a host dispatch share). Each turn is set up the way its door
// starts it: what started it (the turn record's trigger, chatTurn), the chat
// it runs in (turnSessions), the owner's marker and fresh sign-in for a typed
// turn (markOwnerTurn: ownerTurn), and for an answer's delivery its session
// claim and the lane ccd named (deliverAnswer). The incident: the owner typed
// "dispatch an agent … ask clarifying questions first", answered both of the
// chief's questions, and the chief still could not start the agent until the
// owner typed "Dispatch now.". RED at origin/main: every chained answer was
// refused chiefReleaseNoOwnerTurn.

// sayFixture is the release fixture with the chief's chat and no delivery of
// its own: the spec plays every turn.
type sayFixture struct {
	*releaseFixture
	sess agents.ChatSession
}

func newSayFixture(t *testing.T, extra ...func(ext *Extensions)) *sayFixture {
	t.Helper()
	f := newReleaseFixture(t, extra...)
	// The fixture plays the deliveries itself: none starts on its own.
	long := time.Hour
	f.srv.attention.graceOverride = &long
	sess, err := agents.NewPG(f.pool).LatestOrCreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	return &sayFixture{releaseFixture: f, sess: sess}
}

// running begins a turn of the chief's in chat key, started as trig says,
// until the returned func ends it.
func (f *sayFixture) running(key string, trig chiefusage.Trigger) func() {
	_, endRec := f.srv.beginTurnRecord(chiefusage.WithTrigger(f.asOwner, trig), f.chief.ID)
	endSess := f.srv.turnSessions.begin(f.chief.ID, key)
	return func() { endRec(); endSess() }
}

// typed is the owner's typed turn in the chief's chat: their row, typed by
// them (runEnteredTurn writes typed_by), its marker and fresh sign-in (what
// markOwnerTurn records: ownerTurn's), started by the owner's chat door.
func (f *sayFixture) typed(t *testing.T, text string) (agents.ChatMessage, func()) {
	t.Helper()
	st := agents.NewPG(f.pool)
	m, err := st.AddChatMessage(f.asOwner, agents.ChatMessage{AgentID: f.chief.ID, SessionID: f.sess.ID, Role: "user", Content: text, TypedBy: f.owner})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnerTurn(f.asOwner, f.chief.ID, f.owner, m.ID, ownerLane, time.Minute); err != nil {
		t.Fatal(err)
	}
	f.srv.freshTurns.note(m.ID, time.Now().Add(time.Minute))
	end := f.running(f.sess.SessionKey, chiefusage.Trigger{Kind: chiefusage.TriggerOwnerChat})
	return m, func() {
		end()
		if err := agents.NewPG(f.pool).ClearOwnerTurn(f.asOwner, f.chief.ID, m.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// marked is the owner's typed row in chat sess with its live marker and fresh
// sign-in, and NO turn record: what is left in flight beside a turn another
// door started.
func (f *sayFixture) marked(t *testing.T, sess agents.ChatSession, text string) agents.ChatMessage {
	t.Helper()
	st := agents.NewPG(f.pool)
	m, err := st.AddChatMessage(f.asOwner, agents.ChatMessage{AgentID: f.chief.ID, SessionID: sess.ID, Role: "user", Content: text, TypedBy: f.owner})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetOwnerTurn(f.asOwner, f.chief.ID, f.owner, m.ID, ownerLane, time.Minute); err != nil {
		t.Fatal(err)
	}
	f.srv.freshTurns.note(m.ID, time.Now().Add(time.Minute))
	return m
}

// ask is the chief's attention_ask in its running turn: the ask's id.
func (f *sayFixture) ask(t *testing.T, question string) int64 {
	t.Helper()
	text := f.call(f.chief, attentionAskTool, map[string]any{"question": question, "headline": "A choice", "options": []string{"Yes", "No"}})
	var out struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.ID <= 0 {
		t.Fatalf("attention_ask: %s", text)
	}
	return out.ID
}

// answer is the owner's answer to ask id from their signed-in browser, on a
// fresh sign-in or not.
func (f *sayFixture) answer(t *testing.T, id int64, fresh bool) {
	t.Helper()
	ctx := f.asOwner
	if fresh {
		ctx = stepup.WithAuthTime(ctx, time.Now())
	}
	if _, err := f.srv.answerAsk(ctx, id, "Yes"); err != nil {
		t.Fatal(err)
	}
}

// delivering is the delivery of the answer to ask id: a turn in chat key that
// the answer started, holding the chief's session claim as a delivery does,
// in the lane ccd named for it (the owner's lane: only it works).
func (f *sayFixture) delivering(t *testing.T, id int64, key string) func() {
	t.Helper()
	st := agents.NewPG(f.pool)
	by := f.srv.deliveryOwner()
	if won, err := st.ClaimKickoff(f.asOwner, f.chief.ID, by, time.Minute); err != nil || !won {
		t.Fatalf("control: the delivery could not take the chief's claim: %v %v", won, err)
	}
	f.srv.answerLanes.set(id, ownerLane)
	end := f.running(key, chiefusage.Trigger{Kind: chiefusage.TriggerAnswer, AskID: id})
	return func() {
		end()
		f.srv.answerLanes.clear(id)
		if err := st.ReleaseKickoffClaim(f.asOwner, f.chief.ID, by); err != nil {
			t.Fatal(err)
		}
	}
}

// chained is typed → ask → answered (fresh) → its delivery running: the ask's
// id, the typed message, and the func ending the delivery.
func (f *sayFixture) chained(t *testing.T) (int64, agents.ChatMessage, func()) {
	t.Helper()
	said, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	f.answer(t, id, true)
	return id, said, f.delivering(t, id, f.sess.SessionKey)
}

// TestAnAnswerToTheChiefsQuestionFromTheOwnersTypedTurnIsTheirSaySo: typed →
// ask → answer counts: the gate is released and the agent starts, on the
// owner's typed message — and the start's record (the reservation's audit
// row, the result, the task's comment, the push) names the ASK whose answer
// started it, and that answer, beside the message it followed from.
func TestAnAnswerToTheChiefsQuestionFromTheOwnersTypedTurnIsTheirSaySo(t *testing.T) {
	pusher, store := &payloadPusher{}, &memPush{}
	f := newSayFixture(t, withPush(pusher, store))
	claim(t, store, f.owner, ep("say-so-release"))
	n := f.fileGated(t, "chained once")
	// The control: with no typed turn and no delivery, refused.
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseNoOwnerTurn, n)
	id, said, end := f.chained(t)
	defer end()
	text := f.call(f.chief, agentDispatchTool, ownerAsked(n.ID))
	f.startedOne(t, text, n.ID)
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil || out[DetailOwnerAnswerAsk] != float64(id) || out[DetailOwnerAnswer] != "Yes" {
		t.Errorf("the result does not name ask %d and its answer: %s", id, text)
	}
	d := f.reservationDetail(t, n.ID)
	if d["gate_released_by_owner_message"] != float64(said.ID) || d["owner_message"] != float64(said.ID) {
		t.Errorf("the release does not rest on the owner's typed message %d: %v", said.ID, d)
	}
	if d[DetailOwnerAnswerAsk] != float64(id) || d[DetailOwnerAnswer] != "Yes" {
		t.Errorf("the reservation's audit row does not name ask %d and its answer: %v", id, d)
	}
	cs := f.releaseComments(t, n.ID)
	ask := "ask #" + strconv.FormatInt(id, 10)
	if len(cs) != 1 || !strings.Contains(cs[0].Body, "on your answer to its question ("+ask+"), which followed from your own message #"+
		strconv.FormatInt(said.ID, 10)) || !strings.Contains(cs[0].Body, "Your answer to "+ask+":\n\n> Yes") {
		t.Errorf("the release comment does not name %s and its answer: %+v", ask, cs)
	}
	eventuallyAPI(t, "the release push names the ask", func() bool {
		for _, p := range pusher.to(ep("say-so-release")) {
			raw, _ := json.Marshal(p)
			if strings.Contains(string(raw), "on your answer to "+ask+": Yes") {
				return true
			}
		}
		return false
	})
}

// TestASecondAnswerInTheChainIsTheirSaySoToo: typed → ask → answer → ask →
// answer counts.
func TestASecondAnswerInTheChainIsTheirSaySoToo(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "chained twice")
	first, said, end := f.chained(t)
	second := f.ask(t, "And which branch?") // asked while the first answer's delivery runs
	end()
	f.answer(t, second, true)
	defer f.delivering(t, second, f.sess.SessionKey)()
	f.startedOne(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), n.ID)
	a, err := attention.NewPG(f.pool).Get(f.asOwner, second)
	if err != nil || a.SaySoMessageID != said.ID {
		t.Errorf("the second ask's say-so: %d %v; want the typed message %d (first ask %d)", a.SaySoMessageID, err, said.ID, first)
	}
}

// TestAnAskFromARelayedMessagesTurnNeverCounts: the owner typed in this chat
// earlier (that turn is over), then the chief asked while handling a plugin
// message (a relay's turn: no owner marker), and the owner answered it on a
// fresh sign-in — refused: the ask was not filed during a turn that counted.
func TestAnAskFromARelayedMessagesTurnNeverCounts(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "relay asked")
	_, done := f.typed(t, "Morning. Anything from the mail?")
	done()
	end := f.running(f.sess.SessionKey, chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, Plugin: "mail", MessageID: 41})
	id := f.ask(t, "Shall I start the work the mail asks for?")
	end()
	f.answer(t, id, true)
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
}

// TestARelayedTurnNeverRootsAChainEvenBesideTheOwnersMarker: a relay's turn
// that runs while the owner's typed marker is live (and only the owner's lane
// works, so ownerTurnFor itself would pass) still roots nothing: what started
// THIS turn is a relay. Reaches the trigger check in recordAskSaySo alone.
func TestARelayedTurnNeverRootsAChainEvenBesideTheOwnersMarker(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "relay beside the marker")
	said := f.marked(t, f.sess, "Dispatch an agent to do it.")
	end := f.running(f.sess.SessionKey, chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, Plugin: "mail", MessageID: 42})
	id := f.ask(t, "Shall I start the work the mail asks for?")
	end()
	if err := agents.NewPG(f.pool).ClearOwnerTurn(f.asOwner, f.chief.ID, said.ID); err != nil {
		t.Fatal(err)
	}
	f.answer(t, id, true)
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
}

// TestAnAnswerSomeoneElseGaveIsNotTheOwnersSaySo: the ask's answer recorded
// as another person's — refused with its own sentence.
func TestAnAnswerSomeoneElseGaveIsNotTheOwnersSaySo(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "someone else answered")
	id, _, end := f.chained(t)
	defer end()
	// A person's ask is the owner's alone to answer (row-level security), so
	// another person's answer is simulated as ask_answer_authority's test
	// does: the answerer rewritten by the login role (the actor trigger
	// allows it), the fresh note left as it was.
	other := f.newMember(t)
	dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE attention_asks SET answered_by_user = $2 WHERE id = $1`, id, other)
	if a, err := f.srv.ext.Attention.Get(f.asOwner, id); err != nil || a.AnsweredByUser != other {
		t.Fatalf("control: the rewritten answerer %+v (%v)", a, err)
	}
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotOwners, n)
}

// TestAStaleSignInConfirmsBeforeASaySoAnswerThenItCounts (operator decision
// "Prompt on say-so asks only"): the owner answers the chief's chained
// question from a browser whose sign-in is outside the step-up window — the
// answer is refused with the step-up before anything is recorded (the ask
// stays open), and its card draws "Confirm it's you"; once they confirm (a
// fresh sign-in) the same answer is recorded and counts. On a fresh sign-in
// the card draws nothing new.
func TestAStaleSignInConfirmsBeforeASaySoAnswerThenItCounts(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "stale answer")
	_, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	a, err := f.srv.ext.Attention.Get(f.asOwner, id)
	if err != nil || a.SaySoMessageID <= 0 {
		t.Fatalf("control: the ask is not stamped: %+v %v", a, err)
	}
	if c, ok := f.srv.askCardOf(f.asOwner, a, askCardOwn); !ok || c.StepUpWhy != SaySoAskStepUpWhy() {
		t.Errorf("on a stale sign-in the card does not ask to confirm first: %q", c.StepUpWhy)
	}
	if c, ok := f.srv.askCardOf(stepup.WithAuthTime(f.asOwner, time.Now()), a, askCardOwn); !ok || c.StepUpWhy != "" {
		t.Errorf("on a fresh sign-in the card asks to confirm: %q", c.StepUpWhy)
	}
	// Its row on the Asks page too (withAskBoxes, from the stamp the item
	// carries): the prompt on a stale sign-in, none on a fresh one.
	rows := []attentionItem{askItem(a)}
	f.srv.withAskBoxes(f.asOwner, rows, false)
	if rows[0].stepUpWhy != SaySoAskStepUpWhy() {
		t.Errorf("on a stale sign-in the Asks row does not ask to confirm first: %q", rows[0].stepUpWhy)
	}
	rows = []attentionItem{askItem(a)}
	f.srv.withAskBoxes(stepup.WithAuthTime(f.asOwner, time.Now()), rows, false)
	if rows[0].stepUpWhy != "" {
		t.Errorf("on a fresh sign-in the Asks row asks to confirm: %q", rows[0].stepUpWhy)
	}
	if _, err := f.srv.answerAsk(f.asOwner, id, "Yes"); !isStepUpRefusal(err) || !strings.Contains(err.Error(), SaySoAskStepUp) {
		t.Fatalf("a stale browser answer to a say-so ask: %v; want the step-up refusal", err)
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, id); a.Status != attention.Open {
		t.Fatalf("the refused answer was recorded: %s", a.Status)
	}
	f.answer(t, id, true) // confirmed: a fresh sign-in
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.startedOne(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), n.ID)
}

// TestAStaleSignInAnswersAnAskWithNoSaySoInOneTap: an ask that carries no
// say-so (asked while handling a plugin message) is answered from a stale
// browser sign-in as before: no step-up, no prompt on its card.
func TestAStaleSignInAnswersAnAskWithNoSaySoInOneTap(t *testing.T) {
	f := newSayFixture(t)
	end := f.running(f.sess.SessionKey, chiefusage.Trigger{Kind: chiefusage.TriggerPlugin, Plugin: "mail", MessageID: 43})
	id := f.ask(t, "Reply to the mail now?")
	end()
	a, err := f.srv.ext.Attention.Get(f.asOwner, id)
	if err != nil || a.SaySoMessageID != 0 {
		t.Fatalf("control: the relay turn's ask is stamped: %+v %v", a, err)
	}
	if c, ok := f.srv.askCardOf(f.asOwner, a, askCardOwn); !ok || c.StepUpWhy != "" {
		t.Errorf("a plain ask's card asks to confirm: %q", c.StepUpWhy)
	}
	rows := []attentionItem{askItem(a)}
	f.srv.withAskBoxes(f.asOwner, rows, false)
	if rows[0].stepUpWhy != "" {
		t.Errorf("a plain ask's Asks row asks to confirm: %q", rows[0].stepUpWhy)
	}
	f.answer(t, id, false)
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, id); a.Status != attention.Answered {
		t.Errorf("the stale answer to a plain ask was not recorded: %s", a.Status)
	}
}

// TestAnAnswerFromADoorThatCannotStepUpIsRecordedButNeverCounts: the owner's
// answer to a say-so ask from their paired phone's action — carrying a fresh
// authentication time all the same — is recorded (it is never blocked), but it
// is no browser sign-in, so it is not their say-so. Only noteFreshAnswer's
// door check refuses it.
func TestAnAnswerFromADoorThatCannotStepUpIsRecordedButNeverCounts(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "phone answer")
	_, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	phone := stepup.WithAuthTime(authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaDevice}), time.Now())
	if _, err := f.srv.answerAsk(phone, id, "Yes"); err != nil {
		t.Fatalf("the phone's answer was refused: %v", err)
	}
	if a, _ := f.srv.ext.Attention.Get(f.asOwner, id); a.Status != attention.Answered || a.AnsweredByUser != f.owner {
		t.Fatalf("control: the phone's answer is not the owner's recorded answer: %+v", a)
	}
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotFresh, n)
}

// TestOnlyTheAnswerersOwnFreshSignInIsNoted: noteFreshAnswer notes an answer
// only when the browser that gave it is the very person recorded as its
// answerer (no DB: the rule alone).
func TestOnlyTheAnswerersOwnFreshSignInIsNoted(t *testing.T) {
	s := &Server{}
	ctx := stepup.WithAuthTime(authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7, Role: authz.RoleMember, Via: authz.ViaSession}), time.Now())
	s.noteFreshAnswer(ctx, attention.Ask{ID: 901, AnsweredByUser: 8})
	if s.freshAnswers.fresh(901, time.Now()) {
		t.Error("an answer recorded as another person's was noted fresh for this browser")
	}
	s.noteFreshAnswer(ctx, attention.Ask{ID: 902, AnsweredByUser: 7})
	if !s.freshAnswers.fresh(902, time.Now()) {
		t.Error("control: the answerer's own fresh browser answer was not noted")
	}
}

// TestAnAnswerWhoseRootIsInAnotherChatIsNotThisChatsSaySo: an ask asked in
// this chat whose stamp names a message the owner typed in ANOTHER chat,
// delivered here — only the root's own chat check refuses it.
func TestAnAnswerWhoseRootIsInAnotherChatIsNotThisChatsSaySo(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "root elsewhere")
	other, err := agents.NewPG(f.pool).CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	there := f.marked(t, other, "Dispatch it from there.")
	if err := agents.NewPG(f.pool).ClearOwnerTurn(f.asOwner, f.chief.ID, there.ID); err != nil {
		t.Fatal(err)
	}
	a, err := attention.NewPG(f.pool).Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Which branch?", Options: []string{"Yes", "No"}, AskedSession: f.sess.SessionKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := attention.NewPG(f.pool).RecordSaySo(f.asOwner, a.ID, attention.SaySo{RootMessageID: there.ID}); err != nil {
		t.Fatal(err)
	}
	f.answer(t, a.ID, true)
	defer f.delivering(t, a.ID, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
}

// TestACallFromAnotherChatsCLIIsNotTheDeliverysSaySo: the answer to the chief's
// question is being delivered in ANOTHER chat than the one that asked, and the
// call that acts on it names the asking chat's own CLI, in which no turn runs
// (withCallLane). A call's CLI names its own chat, turn or not (laneSession),
// but the say-so is a RUNNING turn's: refused. RED without the open-turn check
// in ownerSaySo: the asking chat matched the ask and the start counted.
func TestACallFromAnotherChatsCLIIsNotTheDeliverysSaySo(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "another chat's CLI")
	other, err := agents.NewPG(f.pool).CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	_, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	f.answer(t, id, true)
	raw, _ := json.Marshal(f.withTarget(agentDispatchTool, ownerAsked(n.ID)))
	fromAsker := withCallLane(f.asOwner, agents.CCLaneID(f.sess.SessionKey))
	endOther := f.delivering(t, id, other.SessionKey)
	f.mustRefuseRelease(t, f.srv.dispatchAgentTool(fromAsker, f.chief, agentDispatchTool, string(raw)), chiefReleaseAnswerNotChained, n)
	endOther()
	// The control: delivered in the chat that asked, the same call counts.
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.startedOne(t, f.srv.dispatchAgentTool(fromAsker, f.chief, agentDispatchTool, string(raw)), n.ID)
}

// TestAnAskSettledInTheChatIsNoAnswerToActOn: the chief's say-so ask settled
// as answered IN the session (the owner wrote to the chief directly:
// answered_in_session, recorded as theirs, noted fresh) — the delivery turn
// acting on it is not an answer's: only the status check refuses it.
func TestAnAskSettledInTheChatIsNoAnswerToActOn(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "settled in session")
	_, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	settled, err := attention.NewPG(f.pool).AnswerInSession(f.asOwner, callerOfAgent(f.chief).asker, "the main one", 0,
		func(a attention.Ask) bool { return a.ID != id }) // keep: every OTHER ask stays open
	if err != nil || len(settled) != 1 || settled[0].Status != attention.AnsweredInSession || settled[0].AnsweredByUser != f.owner {
		t.Fatalf("control: the in-session settle: %+v %v", settled, err)
	}
	f.srv.freshAnswers.note(id, time.Now().Add(time.Minute))
	defer f.delivering(t, id, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
}

// TestATeamChiefsAnswerByTheTeamItselfIsNobodysSaySo: on a TEAM's chief an
// answer recorded as the team's own id (a team acting principal, never a
// person) is not the say-so of anyone: the owner shortcut is a person's
// chief's only. The member who typed the root is (control).
func TestATeamChiefsAnswerByTheTeamItselfIsNobodysSaySo(t *testing.T) {
	td := newTeamDispatchWorld(t)
	root := agents.ChatMessage{ID: 1, AgentID: td.chief.ID, Role: "user", TypedBy: td.w.b.uid}
	now := time.Now()
	if why := td.w.srv.chainAnswererRefusal(td.w.sys, td.chief, attention.Ask{ID: 1, AnsweredByUser: td.team, ResolvedAt: now}, root); why != chiefReleaseAnswerNotOwners {
		t.Errorf("an answer recorded as the team itself: %q, want %q", why, chiefReleaseAnswerNotOwners)
	}
	if why := td.w.srv.chainAnswererRefusal(td.w.sys, td.chief, attention.Ask{ID: 1, AnsweredByUser: td.w.b.uid, ResolvedAt: now}, root); why != "" {
		t.Errorf("control: the operator who typed the root: %q", why)
	}
}

// TestAnAnswerDeliveredIntoAnotherChatIsNotThisChatsSaySo: the chief asked in
// one chat, and the answer's delivery runs in ANOTHER of its chats — refused.
// And an ask another agent of the owner's filed, delivered to the chief's
// turn, is not the chief's — refused.
func TestAnAnswerFromAnotherChatOrAgentIsNotTheChiefsSaySo(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "another chat")
	id, said, end := f.chained(t)
	end()
	other, err := agents.NewPG(f.pool).CreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	stop := f.delivering(t, id, other.SessionKey)
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
	stop()
	// The asking chat's own check, reached alone: an ask naming the first chat
	// whose stamp names a message the owner typed in the OTHER chat, delivered
	// there — only "asked in this chat" refuses it.
	there := f.marked(t, other, "Dispatch it from here.")
	if err := agents.NewPG(f.pool).ClearOwnerTurn(f.asOwner, f.chief.ID, there.ID); err != nil {
		t.Fatal(err)
	}
	crossed, err := attention.NewPG(f.pool).Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Which branch?", Options: []string{"Yes", "No"}, AskedSession: f.sess.SessionKey})
	if err != nil {
		t.Fatal(err)
	}
	if err := attention.NewPG(f.pool).RecordSaySo(f.asOwner, crossed.ID, attention.SaySo{RootMessageID: there.ID}); err != nil {
		t.Fatal(err)
	}
	f.answer(t, crossed.ID, true)
	stop = f.delivering(t, crossed.ID, other.SessionKey)
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
	stop()

	theirs, err := attention.NewPG(f.pool).Create(f.asOwner, attention.New{Asker: callerOfAgent(f.worker).asker,
		Question: "Which repository should it work in?", Options: []string{"Yes", "No"}, AskedSession: f.sess.SessionKey})
	if err != nil {
		t.Fatal(err)
	}
	// Stamped as if it rested on the owner's typed message too, so only its
	// asker (not the chief) refuses it.
	if err := attention.NewPG(f.pool).RecordSaySo(f.asOwner, theirs.ID, attention.SaySo{RootMessageID: said.ID}); err != nil {
		t.Fatal(err)
	}
	f.answer(t, theirs.ID, true)
	defer f.delivering(t, theirs.ID, f.sess.SessionKey)()
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseAnswerNotChained, n)
}

// TestTheChainKeepsEveryOtherRefusal: a chained answer's delivery still meets
// ownerTurnFor's other checks — another lane working, another turn holding
// the session claim, a call muster made in its own process — and an officer's
// task still starts only from its card (agent_dispatch's own rule, before the
// say-so is read).
func TestTheChainKeepsEveryOtherRefusal(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "other refusals")
	_, _, end := f.chained(t)
	defer end()
	f.pod.only(agents.CLIState{Lane: "agent:chief:webchat:zombie", Known: true, SessionID: "z", Status: "busy"})
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseOtherCLIBusy, n)
	f.pod.only()
	st := agents.NewPG(f.pool)
	if err := st.ReleaseKickoffClaim(f.asOwner, f.chief.ID, f.srv.deliveryOwner()); err != nil {
		t.Fatal(err)
	}
	if won, err := st.ClaimKickoff(f.asOwner, f.chief.ID, "plugin-delivery/test", time.Minute); err != nil || !won {
		t.Fatalf("control: %v %v", won, err)
	}
	f.mustRefuseRelease(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), chiefReleaseOutsideTurn, n)
	if err := st.ReleaseKickoffClaim(f.asOwner, f.chief.ID, "plugin-delivery/test"); err != nil {
		t.Fatal(err)
	}
	if won, err := st.ClaimKickoff(f.asOwner, f.chief.ID, f.srv.deliveryOwner(), time.Minute); err != nil || !won {
		t.Fatalf("control: %v %v", won, err)
	}
	raw, _ := json.Marshal(f.withTarget(agentDispatchTool, ownerAsked(n.ID)))
	f.mustRefuseRelease(t, f.srv.AgentToolDispatch(f.asOwner, f.chief)(agentDispatchTool, string(raw)), chiefReleaseNotOverMCP, n)
	// The control: the same delivery, nothing else running, releases.
	f.startedOne(t, f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)), n.ID)
	if after, err := f.notes.Get(f.asOwner, n.ID); err != nil || notes.IsGated(after.Tags) {
		t.Errorf("the gate is still on after the chained start: %v %v", after.Tags, err)
	}
}

// chainRuntime is the chief's runtime for one delivered answer: ccd takes the
// turn in the owner's lane (its 103), and the chief's CLI then calls
// agent_dispatch over MCP — a request of its own, carrying none of the turn's
// context, as a real CLI's does.
type chainRuntime struct {
	*podLanes
	call func() string
	mu   sync.Mutex
	out  []string
}

func (r *chainRuntime) ChatWithTools(ctx context.Context, _ agents.Agent, _, _, _ string, _ []agents.ToolDef, _ agents.ToolDispatch, _ agents.StreamEmit) (string, error) {
	agents.MarkTurnAccepted(ctx, agents.TurnAcceptance{Lane: ownerLane})
	out := r.call()
	r.mu.Lock()
	r.out = append(r.out, out)
	r.mu.Unlock()
	return "started it", nil
}

// TestAChainedAnswerDeliveredForRealReleasesTheGate is the seam: the owner's
// fresh answer is delivered by muster's own delivery (deliverAnswer → the
// chief's turn), whose lane comes from the runtime's acceptance, and the
// chief's CLI acts on it over MCP. RED with deliverAnswer's lane record
// removed (chiefReleaseCLIsUnknown).
func TestAChainedAnswerDeliveredForRealReleasesTheGate(t *testing.T) {
	f := newSayFixture(t)
	n := f.fileGated(t, "delivered for real")
	rt := &chainRuntime{podLanes: f.pod}
	rt.call = func() string { return f.call(f.chief, agentDispatchTool, ownerAsked(n.ID)) }
	f.srv.ext.Gateway = rt
	f.srv.answerTurn = f.srv.runDeliveredTurn
	_, end := f.typed(t, "Dispatch an agent to do it. Ask clarifying questions first.")
	id := f.ask(t, "Which repository should it work in?")
	end()
	none := time.Duration(0)
	f.srv.attention.graceOverride = &none
	f.answer(t, id, true)
	f.srv.WaitForAttentionDeliveries()
	rt.mu.Lock()
	outs := append([]string(nil), rt.out...)
	rt.mu.Unlock()
	if len(outs) != 1 {
		t.Fatalf("the delivered answer ran %d chief turns calling agent_dispatch, want 1", len(outs))
	}
	f.startedOne(t, outs[0], n.ID)
}
