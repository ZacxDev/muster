package api

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/notes"
)

// CHIEF: NEVER CLOSE (operator decision; askerAddressedCard). A line the owner
// types to the chief is not an answer to whatever the chief asked: the chief's
// open asks stay open — a plain question and a task's release gate alike — and
// close only when answered on their card or in the queue, dismissed, or
// expired. A message to a dispatched agent's chat still answers that agent's
// asks (answered_in_session), unchanged.

// TestAChiefChatMessageLeavesTheChiefsAsksOpen goes through the chat's own
// send route (POST /agents/{name}/send, the composer's post). RED at
// origin/main: the one message closed both of the chief's asks as
// answered_in_session. CONTROL: the same route to a dispatched agent closes
// that agent's ask, so the instrument closes when it may.
func TestAChiefChatMessageLeavesTheChiefsAsksOpen(t *testing.T) {
	f := newDeliveryFixture(t)
	task, err := f.notes.Create(asUser(1), notes.Note{Body: "Ship the export fix", Status: notes.StatusOpen})
	if err != nil {
		t.Fatal(err)
	}
	plain, err := f.attn.Create(asUser(1), attention.New{Asker: callerOfAgent(f.chief).asker, Question: "Which week for the launch?", Options: []string{"This week", "Next week"}})
	if err != nil {
		t.Fatal(err)
	}
	gate, err := f.attn.Create(asUser(1), attention.New{Asker: attention.Asker{AgentID: f.chief.ID, Label: "chief"}, Question: "Task needs you", TaskID: task.ID, Options: []string{"Release"}})
	if err != nil {
		t.Fatal(err)
	}
	worker := f.ask(t, f.opTok, "Which branch?")

	send := func(name, text string) {
		t.Helper()
		rd, hdr := form(url.Values{"text": {text}})
		if w := f.call(t, http.MethodPost, "/agents/"+name+"/send", rd, merge(f.operator(), hdr)); w.Code != http.StatusNoContent {
			t.Fatalf("send to %s: %d %s", name, w.Code, w.Body)
		}
	}
	send(f.chief.Name, "unrelated: what is on my plate today?")
	for name, id := range map[string]int64{"the chief's plain ask": plain.ID, "the chief's task gate": gate.ID} {
		if a := f.askStatus(t, id); a.Status != attention.Open {
			t.Errorf("%s after a typed chief-chat message: %s (answer %q); want open", name, a.Status, a.Answer)
		}
	}
	// Still in the queue.
	queue := f.page(t, "/attention")
	for _, id := range []int64{plain.ID, gate.ID} {
		if !containsAskItem(queue, id) {
			t.Errorf("ask %d left the queue", id)
		}
	}
	// CONTROL: a dispatched agent's chat message answers its ask, as before.
	send(f.op.Name, "use main")
	if a := f.askStatus(t, worker); a.Status != attention.AnsweredInSession || a.Answer != "use main" {
		t.Fatalf("control: the dispatched agent's ask after its chat message: %+v", a)
	}
	// And the chief's ask closes when it is answered on its card: the queue's
	// own answer route.
	f.answerForm(t, plain.ID, "Next week")
	if a := f.askStatus(t, plain.ID); a.Status != attention.Answered {
		t.Fatalf("the chief's ask answered on its card: %s", a.Status)
	}
}

// containsAskItem reports whether the Asks page lists ask id.
func containsAskItem(page string, id int64) bool {
	return strings.Contains(page, `id="ask-`+strconv.FormatInt(id, 10)+`"`)
}
