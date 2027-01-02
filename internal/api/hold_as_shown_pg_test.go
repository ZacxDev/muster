package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/stepup"
)

// A session's start is the start its owner was shown (hold_as_shown.go).

// heldOut is either dispatch verb's answer.
type heldOut struct {
	HoldID string `json:"hold_id"`
	Shown  string `json:"task_shown"`
	Error  string `json:"error"`
	// Again is the new hold of a start whose task changed.
	Again *heldOut `json:"held_again"`
}

func (h *holdFixture) heldCall(t *testing.T, name string, args map[string]any) (heldOut, bool) {
	t.Helper()
	text, isErr, rpc := h.tool(t, h.ws, focusSID, name, args)
	var out heldOut
	if err := json.Unmarshal([]byte(text), &out); rpc != nil || err != nil {
		t.Fatalf("%s: %v %v %s", name, rpc, err, text)
	}
	return out, isErr
}

// rewrite gives task id a new text.
func (h *holdFixture) rewrite(t *testing.T, id int64, body string) {
	t.Helper()
	if _, err := h.notes.UpdateNote(h.asOwner, id, notes.NoteUpdate{Body: &body}); err != nil {
		t.Fatal(err)
	}
}

// TestASessionsStartIsTheTaskItWasShown: dispatch_request hands over the task's title,
// text and repository; a task rewritten since starts nothing and is held again, shown as
// it is now, and that hold starts it. In the cloud and on a host.
func TestASessionsStartIsTheTaskItWasShown(t *testing.T) {
	for _, target := range []string{"pod/claude-code", "host/builder/claude"} {
		t.Run(target, func(t *testing.T) {
			h, m := newHoldHostFixture(t)
			n, err := h.notes.Create(h.asOwner, notes.Note{Title: "Buttons", Body: shownOld, Repo: "acme/widgets"})
			if err != nil {
				t.Fatal(err)
			}
			started := func() int { return len(m.spawnCalls()) + len(h.ownersAgents(t)) }
			held, isErr := h.heldCall(t, dispatchRequestTool, map[string]any{"target": target, "task_id": n.ID, "prompt": "Be quick."})
			if isErr || !strings.Contains(held.Shown, ": Buttons\n") || !strings.Contains(held.Shown, shownOld) || !strings.Contains(held.Shown, "Repository: acme/widgets") {
				t.Fatalf("the request: %+v", held)
			}
			h.rewrite(t, n.ID, shownNew)
			again, isErr := h.heldCall(t, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
			if !isErr || again.Again == nil || !strings.HasPrefix(again.Error, "Nothing was started: the task changed since this start was held.") ||
				again.Again.HoldID == held.HoldID || !strings.Contains(again.Error, again.Again.HoldID) || !strings.Contains(again.Again.Shown, shownNew) || started() != 0 || h.allReservations(t) != 0 {
				t.Fatalf("approving a changed task (%d started): %+v", started(), again)
			}
			if out, isErr := h.heldCall(t, dispatchApproveTool, map[string]any{"hold_id": again.Again.HoldID}); isErr || started() != 1 {
				t.Fatalf("approving it as it is now (%d started): %+v", started(), out)
			}
		})
	}
}

// TestASessionsStartIgnoresWhatTheAgentIsNotGiven: labels and a comment.
func TestASessionsStartIgnoresWhatTheAgentIsNotGiven(t *testing.T) {
	h := newHoldFixture(t)
	n := h.task(t, "nightly export")
	held, _ := h.heldCall(t, dispatchRequestTool, map[string]any{"target": "pod/claude-code", "task_id": n.ID})
	tags := []string{"area:ui"}
	if _, err := h.notes.UpdateNote(h.asOwner, n.ID, notes.NoteUpdate{Tags: &tags}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.notes.AddComment(h.asOwner, notes.Comment{NoteID: n.ID, Author: "someone", Body: "Any news?"}); err != nil {
		t.Fatal(err)
	}
	if out, isErr := h.heldCall(t, dispatchApproveTool, map[string]any{"hold_id": held.HoldID}); isErr || len(h.agentsOn(t, n.ID)) != 1 {
		t.Fatalf("the approval: %+v", out)
	}
}

// TestTheConfirmationCardShowsTheTask: where the owner confirms on a card, it shows the
// task's text. A task changed before the card is filed files none; one changed after it
// starts nothing.
func TestTheConfirmationCardShowsTheTask(t *testing.T) {
	h := newHoldFixture(t)
	marked := time.Now()
	h.tokens[h.ws] = mirror.Token{ID: 11, OwnerID: h.owner, Host: "ws", SpawnedAt: &marked}
	n := h.task(t, "Buttons")
	h.rewrite(t, n.ID, shownOld)
	long := strings.Repeat("Mind the gap. ", 300)
	card := func(holdID string) *attention.Ask {
		t.Helper()
		text, isErr, _ := h.tool(t, h.ws, focusSID, dispatchApproveTool, map[string]any{"hold_id": holdID})
		if isErr || !strings.Contains(text, "awaiting_owner_confirmation") {
			t.Fatalf("no card: %s", text)
		}
		open, err := h.srv.ext.Attention.Open(h.asOwner)
		if err != nil {
			t.Fatal(err)
		}
		for i := range open {
			if open[i].StepUp != nil && open[i].StepUp.Tool == dispatchApproveTool {
				return &open[i]
			}
		}
		t.Fatal("no card is open")
		return nil
	}
	cards := func() (c int) {
		if err := h.pool.QueryRow(h.asOwner, `SELECT count(*) FROM attention_asks WHERE owner_id = $1 AND step_up IS NOT NULL`, h.owner).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}

	held, _ := h.heldCall(t, dispatchRequestTool, map[string]any{"target": "pod/claude-code", "task_id": n.ID, "prompt": long})
	h.rewrite(t, n.ID, shownNew)
	again, isErr := h.heldCall(t, dispatchApproveTool, map[string]any{"hold_id": held.HoldID})
	if !isErr || again.Again == nil || cards() != 0 {
		t.Fatalf("a task changed before its card (%d cards): %+v", cards(), again)
	}
	c := card(again.Again.HoldID)
	if p, task := c.StepUp.Preview, c.StepUp.TaskText; !strings.Contains(task, ": Buttons\n") || !strings.Contains(task, "> "+shownNew) ||
		!strings.Contains(p, "AN EXCERPT of the instructions") || strings.Contains(p, shownNew) {
		t.Fatalf("the card:\n%s\n---\n%s", p, task)
	}
	for what, drawn := range map[string]string{"its page": stepUpCardHTML(c.StepUp), "the feed": stepUpFeedHTML(c.StepUp),
		"the phone's prompt": h.srv.stepUpCardConfirms(authz.WithPrincipal(h.asOwner, authz.Principal{UserID: h.owner, Role: authz.RoleMember, Via: authz.ViaDevice}), strconv.FormatInt(c.ID, 10))} {
		if !strings.Contains(drawn, shownNew) {
			t.Errorf("%s does not show the task:\n%s", what, drawn)
		}
	}
	h.rewrite(t, n.ID, shownOld)
	out := h.srv.toolDispatchApprove(h.mirrorCtx(), h.mirrorCaller(focusSID), `{"hold_id":"`+again.Again.HoldID+`"}`) // what its Confirm runs
	if !strings.Contains(out, `"held_again":{`) || h.allReservations(t) != 0 {
		t.Fatalf("confirmed after another change: %s", out)
	}
	if why := stepUpToolRefusal(dispatchApproveTool, out); !strings.Contains(why, "call dispatch_approve with that hold_id only if they still want it") {
		t.Fatalf("what the session is told of it: %q", why)
	}
}

// TestAWaitingStartFindsItsTaskChanged: a start its owner approved waits for a free slot;
// the task is rewritten meanwhile. When a slot is free nothing starts, the chief is told,
// and the owner has one new card, which then starts it.
func TestAWaitingStartFindsItsTaskChanged(t *testing.T) {
	f := newSleepFixture(t)
	cp := &capturePush{}
	f.srv.ext.Push = autoPush{cp} // before the first request: a push reads it
	n := f.task(t, "waits for a slot")
	args := map[string]any{"target": "pod/gateway", "task_id": n.ID, "prompt": "Be quick.", "request_key": "waits-1"}
	card := func() (open []attention.Ask) {
		t.Helper()
		all, err := f.srv.ext.Attention.Open(f.asOwner)
		if err != nil {
			t.Fatal(err)
		}
		for _, a := range all {
			if a.OwnerCard {
				open = append(open, a)
			}
		}
		return open
	}
	approve := func(id int64) {
		t.Helper()
		ctx := stepup.WithAuthTime(f.asVia(authz.ViaSession), time.Now())
		if _, err := f.srv.answerAsk(withOptionTap(ctx), id, approveLabel); err != nil {
			t.Fatal(err)
		}
	}
	first := f.callRaw(f.chief, agentDispatchTool, args)
	if len(card()) != 1 {
		t.Fatalf("no approval card: %s", first)
	}
	old := card()[0]
	held := f.fill(t)
	approve(old.ID)
	if out := f.callRaw(f.chief, agentDispatchTool, args); !startWaitsText(out) {
		t.Fatalf("at the cap: %s", out)
	}
	body := shownNew
	if _, err := f.notes.UpdateNote(f.asOwner, n.ID, notes.NoteUpdate{Body: &body}); err != nil {
		t.Fatal(err)
	}
	if err := f.prov.Stop(f.sys, held[0].ID); err != nil {
		t.Fatal(err)
	}
	f.wake()
	f.wake()
	again := card()
	if len(f.agentsOn(t, n.ID)) != 0 || len(again) != 1 || again[0].ID == old.ID || !strings.Contains(f.srv.withTaskText(f.asOwner, again[0]).Question, "> "+shownNew) {
		t.Fatalf("%d agents on the task, the cards %+v", len(f.agentsOn(t, n.ID)), again)
	}
	f.srv.WaitForPushes()
	cp.mu.Lock()
	pushed := 0
	for _, p := range cp.got {
		if p.Tag == attentionTag(attentionAskKey(again[0].ID)) && strings.Contains(p.Body, startAgainPush) {
			pushed++
		}
	}
	cp.mu.Unlock()
	if pushed != 1 {
		t.Errorf("its owner was told %d time(s) that it did not start, want once: %+v", pushed, cp.got)
	}
	waiting, err := f.store.WaitingWakes(f.asOwner)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range waiting {
		if w.Kind == agents.WaitingDispatch {
			t.Errorf("it still waits: %+v", w)
		}
	}
	var told int
	if err := f.pool.QueryRow(f.sys, `SELECT count(*) FROM chat_messages WHERE agent_id = $1 AND content LIKE '%did NOT go ahead: The task changed%muster asked them again%'`, f.chief.ID).Scan(&told); err != nil || told != 1 {
		t.Errorf("the chief was told %d time(s) (%v)", told, err)
	}
	approve(again[0].ID)
	if out := f.callRaw(f.chief, agentDispatchTool, args); len(f.agentsOn(t, n.ID)) != 1 {
		t.Fatalf("the start of task %s: %s", strconv.FormatInt(n.ID, 10), out)
	}
}

// TestAPagesStartAndASessionsAreEachWhatWasShown: both go through the one hold and the one
// reservation. An item on a page starts the brief the owner approved, and has no task to
// be compared with: one rewritten, and the page published anew, as it starts change
// nothing. A session's start on that task is then refused. And an item cannot bring a task.
func TestAPagesStartAndASessionsAreEachWhatWasShown(t *testing.T) {
	f := newPageStartFixture(t)
	f.signIn(f.owner)
	n, err := f.notes.Create(f.asOwner, notes.Note{Title: "Buttons", Body: shownOld, Repo: "acme/widgets"})
	if err != nil {
		t.Fatal(err)
	}
	held, isErr := f.heldCall(t, dispatchRequestTool, map[string]any{"target": "host/builder/claude", "task_id": n.ID})
	if isErr {
		t.Fatalf("the session's request: %+v", held)
	}
	raced := false
	dispatchApproveBeforeReserve = func() {
		dispatchApproveBeforeReserve, raced = nil, true
		f.rewrite(t, n.ID, shownNew)
		f.republish(t, strings.Replace(startPageBlocks, "Fix the typo in the README.", "Delete the README.", 1))
	}
	t.Cleanup(func() { dispatchApproveBeforeReserve = nil })
	if w := f.save(1, time.Now(), approveP1); w.Code != http.StatusOK || !raced {
		t.Fatalf("the page's Approve (raced %v): %d %s", raced, w.Code, w.Body)
	}
	calls := f.m.spawnCalls()
	if len(calls) != 1 {
		t.Fatalf("%d starts, want the page's", len(calls))
	}
	if told := toldBrief(t, calls[0].req.Prompt); told != "Fix the typo in the README.\nOpen a pull request." || strings.Contains(calls[0].req.Prompt, shownNew) {
		t.Errorf("the page's agent is told %q", calls[0].req.Prompt)
	}
	kept := func(door string) (item string, shown bool) {
		t.Helper()
		if err := f.pool.QueryRow(f.asOwner, `SELECT coalesce(detail->>'page_item', ''), detail ? 'shown' FROM audit_log
			WHERE user_id = $1 AND action = $2 AND detail->>'door' = $3 ORDER BY id LIMIT 1`, f.owner, plugins.ActionDispatchHeld, door).Scan(&item, &shown); err != nil {
			t.Fatal(err)
		}
		return item, shown
	}
	if item, shown := kept(heldDoorPage); item != pageItemKey(f.id, "work", "p1") || shown {
		t.Errorf("the page's hold keeps item %q, and a task shown: %v", item, shown)
	}
	if item, shown := kept(heldDoorMCP); item != "" || !shown {
		t.Errorf("the session's hold keeps item %q, and a task shown: %v", item, shown)
	}
	if out, isErr := f.heldCall(t, dispatchApproveTool, map[string]any{"hold_id": held.HoldID}); !isErr || out.Again == nil || len(f.m.spawnCalls()) != 1 {
		t.Fatalf("the session's start on the rewritten task: %+v", out)
	}
	admin := authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaSession})
	_, detail, _ := f.srv.startTaskAgentThrough(admin, pageDispatchDoor(false), f.owner, n,
		dispatchRequestIn{Target: "host/builder/claude", Repo: "acme/widgets", Prompt: "Do it.", TaskID: n.ID, PageItem: "page:1/work/other"})
	if !strings.Contains(detail, pageBriefBent) || len(f.m.spawnCalls()) != 1 {
		t.Errorf("an item with a task: %q, %d starts", detail, len(f.m.spawnCalls()))
	}
}
