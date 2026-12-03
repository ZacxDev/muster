package api

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/notes"
)

// AN OFFICER HANDS ITS TASK TO THE CHIEF (officer_task_handoff.go, migration
// 0208) over real Postgres: officer_task_handoff's scope, dedupe and cap; the
// turn the chief gets, exactly once; and — the operator's rule — that the
// only way from there to an agent is the chief's EXISTING approval card,
// which "Don't start" declines with the task left on the board. The tool's
// name is a literal here (the contract).

// handoffChief is a chief of user 1's for the outbound world, the only agent
// labelled chief among user 1's (any other is set aside, as chief_ask's
// fixture does), and the turns muster put to it.
type handoffChief struct {
	agent agents.Agent
	mu    sync.Mutex
	turns []string
}

func (c *handoffChief) record(_ context.Context, _ agents.Agent, _ agents.ChatSession, text string, _ agents.StreamEmit) ([]agents.TurnPart, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.turns = append(c.turns, text)
	return nil, nil
}

func (c *handoffChief) seen() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.turns...)
}

// withHandoffChief gives the world's owner a running chief whose turns are
// recorded (s.answerTurn), and wipes the hand-offs before and after.
func (w *outboundWorld) withHandoffChief(t *testing.T) *handoffChief {
	t.Helper()
	sys := authz.System(context.Background())
	dsn := dbtest.DSN(t)
	wipe := func() { dbtest.OwnerExec(t, dsn, `DELETE FROM officer_task_handoffs`) }
	wipe()
	t.Cleanup(wipe)
	list, err := w.srv.ext.Agents.List(asUser(1))
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range list {
		if a.OwnerID != 1 || !strings.EqualFold(strings.TrimSpace(a.DisplayName), ChiefDisplayName) {
			continue
		}
		id, label := a.ID, a.DisplayName
		if _, err := w.f.pool.Exec(sys, `UPDATE agents SET display_name = $2 WHERE id = $1`, id, label+" (set aside by a hand-off test)"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = w.f.pool.Exec(sys, `UPDATE agents SET display_name = $2 WHERE id = $1`, id, label) })
	}
	a, err := agents.NewPG(w.f.pool).Create(asUser(1), agents.Agent{Name: "handoff-chief-fixture", Namespace: "devpod-handoff-chief-fixture",
		DisplayName: ChiefDisplayName, Status: agents.StatusRunning, HooksToken: "handoff-chief-fixture-token"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = w.f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, a.ID) })
	if c, err := w.srv.chiefAgent(asUser(1)); err != nil || c.ID != a.ID {
		t.Fatalf("the fixture's chief %d is not user 1's chief (%d, %v)", a.ID, c.ID, err)
	}
	c := &handoffChief{agent: a}
	w.srv.answerTurn = c.record
	return c
}

// handoff runs officer_task_handoff as the world's instance.
func (w *outboundWorld) handoff(task int64, why string) string {
	w.t.Helper()
	b, _ := json.Marshal(map[string]any{"task_id": task, "why": why})
	out := w.call("officer_task_handoff", string(b))
	w.srv.attention.deliveries.Wait()
	return out
}

// TestAnOfficerHandsItsOwnTaskToTheChiefOnce: a task the officer filed is
// handed to the chief, which gets ONE turn naming it, saying a person must
// approve (propose a dispatch: the approval card; or ask the owner when it is
// unclear; "Don't start" leaves the task), with the officer's why fenced; the
// sweep puts nothing more; a second hand-off of it is refused; and it is
// audited with the instance.
func TestAnOfficerHandsItsOwnTaskToTheChiefOnce(t *testing.T) {
	w := officerTaskWorld(t, false)
	chief := w.withHandoffChief(t)
	task := w.fileTask(w.workItem("officer-handoff-once"), "officer-task-fixture captures", "take four captures").TaskID
	out := w.handoff(task, "needs a shell on a host with the recall tool")
	if isToolErr(out) || !strings.Contains(out, `"status":"handed to the chief"`) {
		t.Fatalf("the hand-off: %s", out)
	}
	turns := chief.seen()
	if len(turns) != 1 {
		t.Fatalf("the chief got %d turns, want 1: %q", len(turns), turns)
	}
	turn := turns[0]
	for _, want := range []string{
		"hands you task_id " + strconv.FormatInt(task, 10) + ", a task it filed on your owner's board",
		"A person must approve any agent you start for it. If the task needs a shell or a host, propose a dispatch: agent_dispatch(task_id, target, prompt, request_key)",
		"\"Don't start\" leaves the task on the board. If the task is unclear, or you cannot dispatch, put it to your owner instead with task_route_attention(task_id, note).",
		"needs a shell on a host with the recall tool",
	} {
		if !strings.Contains(turn, want) {
			t.Errorf("the chief's turn lacks %q:\n%s", want, turn)
		}
	}
	if i, j := strings.Index(turn, "needs a shell on a host"), strings.Index(turn, "<<<officer-task-handoff untrusted"); j < 0 || i < j {
		t.Errorf("the officer's why is not inside the fence:\n%s", turn)
	}
	w.srv.putDueHandoffs(context.Background())
	w.srv.attention.deliveries.Wait()
	if n := len(chief.seen()); n != 1 {
		t.Fatalf("after the sweep the chief has %d turns, want still 1", n)
	}
	if out := w.handoff(task, "again"); !isToolErr(out) || !strings.Contains(out, "was already handed to the chief") {
		t.Fatalf("a second hand-off: %s", out)
	}
	var instance string
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT detail->>'instance' FROM audit_log
		WHERE action = 'officer.task.handoff' AND object = $1 AND user_id = 1`, "task:"+strconv.FormatInt(task, 10)).Scan(&instance); err != nil || instance != w.agent.Name {
		t.Fatalf("the hand-off's audit row names %q (%v), want %q", instance, err, w.agent.Name)
	}
}

// TestAHandOffIsTheOfficersOwnOpenTaskAndCapped: the owner's own task and
// another officer's read "no such task"; a complete one is refused; the
// fourth hand-off in a day is refused (3 a day) — and none of the refusals
// reaches the chief.
func TestAHandOffIsTheOfficersOwnOpenTaskAndCapped(t *testing.T) {
	w := officerTaskWorld(t, false)
	chief := w.withHandoffChief(t)
	item := w.workItem("officer-handoff-scope")
	owners := w.ownersOwnTask("officer-task-fixture owners")
	var others int64
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `INSERT INTO notes (owner_id, title, body, created_by)
		VALUES (1, 'officer-task-fixture others', 'b', 'officer:marketing:another') RETURNING id`).Scan(&others); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{owners, others} {
		if out := w.handoff(id, "needs a shell"); out != toolErr("no such task: %d", id) {
			t.Errorf("handing off task %d: %s; want no such task", id, out)
		}
	}
	done := w.fileTask(item, "officer-task-fixture done", "done").TaskID
	if _, err := w.srv.setNoteStatus(ownerSession(), writerHumanUI, done, notes.StatusComplete); err != nil {
		t.Fatal(err)
	}
	if out := w.handoff(done, "needs a shell"); !isToolErr(out) || !strings.Contains(out, "is complete") {
		t.Errorf("handing off a complete task: %s", out)
	}
	for i := 1; i <= 3; i++ {
		id := w.fileTask(item, "officer-task-fixture cap "+strconv.Itoa(i), "cap "+strconv.Itoa(i)).TaskID
		if out := w.handoff(id, "needs a shell"); isToolErr(out) {
			t.Fatalf("hand-off %d: %s", i, out)
		}
	}
	fourth := w.fileTask(item, "officer-task-fixture cap 4", "cap 4").TaskID
	if out := w.handoff(fourth, "needs a shell"); !isToolErr(out) || !strings.Contains(out, "you have handed 3 tasks to the chief in the last 24 hours") {
		t.Fatalf("the fourth hand-off in a day: %s", out)
	}
	if n := len(chief.seen()); n != 3 {
		t.Fatalf("the chief got %d turns, want 3 (the refusals reach it never)", n)
	}
}

// TestAHandOffTheChiefCouldNotTakeIsPutOnceBySweep: while the chief cannot
// take a turn the hand-off stays due; the sweep then puts it exactly once,
// however often it runs.
func TestAHandOffTheChiefCouldNotTakeIsPutOnceBySweep(t *testing.T) {
	w := officerTaskWorld(t, false)
	chief := w.withHandoffChief(t)
	task := w.fileTask(w.workItem("officer-handoff-sweep"), "officer-task-fixture later", "later").TaskID
	w.srv.answerTurn = nil // the chief cannot take a turn now
	if out := w.handoff(task, "needs a shell"); isToolErr(out) {
		t.Fatalf("the hand-off: %s", out)
	}
	var due bool
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT chief_turn_at IS NULL FROM officer_task_handoffs WHERE task_id = $1`, task).Scan(&due); err != nil || !due {
		t.Fatalf("the hand-off is not left due (%v)", err)
	}
	w.srv.answerTurn = chief.record
	for i := 0; i < 3; i++ {
		w.srv.putDueHandoffs(context.Background())
		w.srv.attention.deliveries.Wait()
	}
	if turns := chief.seen(); len(turns) != 1 || !strings.Contains(turns[0], "hands you task_id "+strconv.FormatInt(task, 10)) {
		t.Fatalf("after three sweeps the chief got %d turns, want 1: %q", len(turns), turns)
	}
}

// TestAnOfficersTaskStartsOnlyFromTheApprovalCard (an INVARIANT GUARD of the
// existing path, green before this change too): what the hand-off tells the
// chief to do — agent_dispatch on the officer's task, in a turn its owner did
// not type — raises the existing approval card and reserves nothing; "Don't
// start" on it refuses the start, starts no agent, and leaves the task open
// on the board.
func TestAnOfficersTaskStartsOnlyFromTheApprovalCard(t *testing.T) {
	f := newApprovalFixture(t)
	n, err := f.notes.Create(f.asOwner, notes.Note{Title: "officer-task-fixture captures", Body: "take four captures",
		CreatedBy: notes.CreatedByOfficer("marketing:example")})
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"target": "pod/claude-code", "prompt": apBrief, "task_id": n.ID, "request_key": "officer-handoff-1"}
	f.untypedTurn(t)
	before := f.allReservations(t)
	text := f.callRaw(f.chief, agentDispatchTool, args)
	if !strings.Contains(text, `"blanks":["approve"]`) || f.allReservations(t) != before {
		t.Fatalf("agent_dispatch on the officer's task outside a typed turn: %s; want the approval card and nothing reserved", text)
	}
	card := f.newestCard(t)
	if strings.Join(card.Options, "|") != approveLabel+"|"+changeRepoLabel+"|"+declineLabel {
		t.Fatalf("the approval card's options: %q", card.Options)
	}
	f.tap(t, card.ID, declineLabel, authz.ViaSession)
	f.untypedTurn(t)
	if got := errorText(t, f.callRaw(f.chief, agentDispatchTool, args)); got != agentDispatchHeldDeclined {
		t.Fatalf("after Don't start: %q", got)
	}
	if f.allReservations(t) != before {
		t.Fatal("a declined card reserved a start")
	}
	if cur, err := f.notes.Get(f.asOwner, n.ID); err != nil || cur.Status != notes.StatusOpen {
		t.Fatalf("the task after Don't start: %+v (%v); want it open on the board", cur.Status, err)
	}
}
