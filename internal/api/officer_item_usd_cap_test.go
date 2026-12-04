package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// max_usd_per_item ESCALATES the capped item. Refused and left held, a capped
// item's lease lapses, it is claimed again, and every new hold is refused at
// once: a loop that frees nothing. So the first refused request of a hold
// completes the item escalated as its holder (the shared escalation,
// officers.EscalateHeld) and ends the hold; the instance is told to stop and
// move on.
//
// Fixture: every request costs $0.40 and the cap is $1.00: three requests
// ($1.20) are admitted, since the third starts at $0.80, and the fourth is
// refused. No total lands on the boundary.
// ---------------------------------------------------------------------------

const usdCapFields = `"tiers":{"routine":{"model":"vendor/pinned-model","max_instances":2},"judgement":{"model":"opus","max_instances":1}},` +
	`"llm":{"daily_budget_usd":5,"max_usd_per_item":1}`

// llmAs is itemCostRig.llm answering with the response whatever its status.
func (r *itemCostRig) llmAs(a agents.Agent, cost float64) *httptest.ResponseRecorder {
	return r.llmAsLane(a, cost, "", "")
}

// llmAsLane is llmAs with a chat lane's headers (none when key is "").
func (r *itemCostRig) llmAsLane(a agents.Agent, cost float64, key, secret string) *httptest.ResponseRecorder {
	r.up.queue(cost)
	req := httptest.NewRequest(http.MethodPost, "/llm/v1/messages?beta=true", strings.NewReader(llmClientBody))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set(agents.HeaderCCSession, key)
		req.Header.Set(agents.HeaderCCLaneSecret, secret)
	}
	req = req.WithContext(context.WithValue(req.Context(), agentCtxKey{}, a))
	w := httptest.NewRecorder()
	r.s.serveLLMMessages(w, req)
	r.s.flushHoldCosts()
	return w
}

// usdCapCompletes is the complete requests HQ saw, "item:instance:outcome".
func usdCapCompletes(r *itemCostRig) []string {
	var out []string
	for _, q := range completeRequests(r.hq) {
		parts := strings.Split(q.Path, "/")
		inst, _ := q.Body["instance"].(string)
		oc, _ := q.Body["outcome"].(string)
		out = append(out, parts[len(parts)-2]+":"+inst+":"+oc)
	}
	return out
}

// TestAnItemAtItsUSDCapIsEscalatedOnceAndItsHoldEnds: r1's fourth request on
// the item is refused, and the item is completed escalated as r1 with a
// summary naming the spend and the cap; the refusal tells r1 to stop and move
// on. The hold has ended: r1's next request (holding nothing) is served, no
// second escalation is sent, and the ended hold's whole cost ($1.20) reached
// HQ's per-hold record.
func TestAnItemAtItsUSDCapIsEscalatedOnceAndItsHoldEnds(t *testing.T) {
	r := newItemCostRigWith(t, usdCapFields)
	r1 := r.agent(t, costRoutine+"1")
	item := r.hq.AddTieredItem(costOff, "gpu.check", "node-usd", officers.TierRoutine)
	r.claim(t, r1, item)
	for i := 0; i < 3; i++ {
		if w := r.llmAs(r1, 0.40); w.Code != http.StatusOK {
			t.Fatalf("request %d under the cap: %d %s", i+1, w.Code, w.Body)
		}
	}
	r.hq.ResetRequests()
	w := r.llmAs(r1, 0.40)
	it := r.hq.Item(item)
	if it.Status != "escalated" || it.Outcome != "escalated" {
		t.Fatalf("the capped item is status %q outcome %q, want escalated (not left claimed to lapse)", it.Status, it.Outcome)
	}
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "max_usd_per_item") ||
		!strings.Contains(w.Body.String(), "escalated the item to a human and your hold on it has ENDED") {
		t.Fatalf("request 4 at the cap: %d %s, want a 400 saying the item was escalated and to move on", w.Code, w.Body)
	}
	if !strings.Contains(it.Summary, "spent $1.20 of its $1.00 per-item cap") {
		t.Errorf("the escalation summary does not name the spend and the cap:\n%s", it.Summary)
	}
	if got := usdCapCompletes(r); len(got) != 1 || got[0] != item+":"+costRoutine+"1:escalated" {
		t.Fatalf("complete requests %v, want one, as the holder r1, escalated", got)
	}
	if w := r.llmAs(r1, 0.40); w.Code != http.StatusOK {
		t.Fatalf("r1's next request, its hold ended: %d %s, want served (a turn holding no item)", w.Code, w.Body)
	}
	if got := usdCapCompletes(r); len(got) != 1 {
		t.Fatalf("complete requests %v after the hold ended, want still one (escalated once)", got)
	}
	holds, _ := r.hq.HoldCosts()
	if len(holds) != 1 || holds[0].Item != item || holds[0].Instance != costRoutine+"1" || holds[0].USD < 1.1999 || holds[0].USD > 1.2001 {
		t.Fatalf("per-hold costs %+v, want r1's hold of %s at $1.20 (the escalated hold's whole cost)", holds, item)
	}
}

// TestAFailedUSDCapEscalationIsRetriedOnTheNextRefusal: HQ refuses the
// escalation; the request is refused saying the item will be handed on when
// its lease lapses. Once HQ takes completes again, the hold's next refused
// request escalates it.
func TestAFailedUSDCapEscalationIsRetriedOnTheNextRefusal(t *testing.T) {
	r := newItemCostRigWith(t, usdCapFields)
	r1 := r.agent(t, costRoutine+"1")
	item := r.hq.AddTieredItem(costOff, "gpu.check", "node-usd-retry", officers.TierRoutine)
	r.claim(t, r1, item)
	for i := 0; i < 3; i++ {
		r.llmAs(r1, 0.40)
	}
	r.hq.RefuseCompletes(http.StatusConflict, "lease_lost", "fixture refusal")
	if w := r.llmAs(r1, 0.40); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "handed on when its lease lapses") {
		t.Fatalf("at the cap with the escalation refused: %d %s", w.Code, w.Body)
	}
	if st := r.hq.Item(item).Status; st != "claimed" {
		t.Fatalf("item is %q after a refused escalation, want still claimed", st)
	}
	r.hq.RefuseCompletes(0, "", "")
	if w := r.llmAs(r1, 0.40); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "ENDED") {
		t.Fatalf("the next refused request: %d %s, want the escalation retried and landed", w.Code, w.Body)
	}
	if st := r.hq.Item(item).Status; st != "escalated" {
		t.Fatalf("item is %q after the retried escalation, want escalated", st)
	}
}

// TestMaxUSDPerItemIsRefusedOnABuiltinOfficer: the built-in backend's retry
// re-opens the item with its spend still over the cap.
func TestMaxUSDPerItemIsRefusedOnABuiltinOfficer(t *testing.T) {
	decl := `[{"id":"marketing:example","backend":"builtin","tiers":{"routine":{"model":"vendor/pinned-model"},"judgement":{"model":"opus"}},` +
		`"llm":{"daily_budget_usd":5%s}}]`
	getenv := func(k string) string {
		if strings.HasPrefix(k, officers.LLMKeyEnvPrefix) {
			return "fixture-" + k
		}
		return ""
	}
	if _, err := officers.Parse(strings.Replace(decl, "%s", "", 1), getenv, "muster-agent-"); err != nil {
		t.Fatalf("fixture: a builtin officer with llm and no per-item USD cap: %v", err)
	}
	_, err := officers.Parse(strings.Replace(decl, "%s", `,"max_usd_per_item":2`, 1), getenv, "muster-agent-")
	if err == nil || !strings.Contains(err.Error(), "max_usd_per_item is served for an HQ officer only") {
		t.Fatalf("builtin with max_usd_per_item: err = %v, want the HQ-only refusal", err)
	}
}

// TestAChatLanesModelRequestIsNotChargedToTheHeldItem: r1's primary holds an
// item at $1.20 of its $1.00 cap. A request carrying r1's chat lane headers
// with that lane's secret is served and does not escalate the item; one
// naming the lane with a wrong secret is refused 403 and nothing is sent;
// the primary's own request is refused and escalates the item.
func TestAChatLanesModelRequestIsNotChargedToTheHeldItem(t *testing.T) {
	r := newItemCostRigWith(t, usdCapFields)
	r1 := r.agent(t, costRoutine+"1")
	key := officers.ChatSessionKey("c-77")
	r.store.mu.Lock()
	r.store.laneSecrets = map[string]string{strconv.FormatInt(r1.ID, 10) + " " + key: "fixture-lane-secret-77"}
	r.store.mu.Unlock()
	item := r.hq.AddTieredItem(costOff, "gpu.check", "node-usd-lane", officers.TierRoutine)
	r.claim(t, r1, item)
	for i := 0; i < 3; i++ {
		r.llmAs(r1, 0.40)
	}
	done := r.s.officerRT.laneTurns.begin(r1.ID, key) // the lane's chat turn is in flight
	if w := r.llmAsLane(r1, 0.40, key, "fixture-lane-secret-77"); w.Code != http.StatusOK {
		t.Fatalf("r1's chat lane with the item over its cap: %d %s, want served", w.Code, w.Body)
	}
	done()
	if st := r.hq.Item(item).Status; st != "claimed" {
		t.Fatalf("a chat lane's request left the item %q, want still claimed (not escalated by a chat turn)", st)
	}
	if w := r.llmAsLane(r1, 0.40, key, "not-the-secret"); w.Code != http.StatusForbidden {
		t.Fatalf("a request naming the lane with a wrong secret: %d %s, want 403", w.Code, w.Body)
	}
	if w := r.llmAs(r1, 0.40); w.Code != http.StatusBadRequest || r.hq.Item(item).Status != "escalated" {
		t.Fatalf("r1's primary request: %d, item %q; want refused and the item escalated", w.Code, r.hq.Item(item).Status)
	}
}

// usdCapLaneRig is r1 holding an item at $1.20 of its $1.00 cap, with chat
// lane key laneKey's secret recorded for r1 and laneKey2's for r2.
func usdCapLaneRig(t *testing.T) (*itemCostRig, agents.Agent, agents.Agent, string) {
	t.Helper()
	r := newItemCostRigWith(t, usdCapFields)
	r1, r2 := r.agent(t, costRoutine+"1"), r.agent(t, costRoutine+"2")
	r.store.mu.Lock()
	r.store.laneSecrets = map[string]string{
		strconv.FormatInt(r1.ID, 10) + " " + officers.ChatSessionKey("c-71"): "fixture-lane-secret-r1",
		strconv.FormatInt(r2.ID, 10) + " " + officers.ChatSessionKey("c-72"): "fixture-lane-secret-r2",
	}
	r.store.mu.Unlock()
	item := r.hq.AddTieredItem(costOff, "gpu.check", "node-usd-forge", officers.TierRoutine)
	r.claim(t, r1, item)
	for i := 0; i < 3; i++ {
		r.llmAs(r1, 0.40)
	}
	return r, r1, r2, item
}

// TestAVerifiedLaneHeaderWithNoTurnInFlightIsChargedToTheItem: r1 sends its
// own chat lane's key and correct secret, but that lane has no turn in flight
// (a forged lane request from the pod's primary). It is the primary's: charged
// to r1's item, so refused at the cap, and the item escalated.
func TestAVerifiedLaneHeaderWithNoTurnInFlightIsChargedToTheItem(t *testing.T) {
	r, r1, _, item := usdCapLaneRig(t)
	w := r.llmAsLane(r1, 0.40, officers.ChatSessionKey("c-71"), "fixture-lane-secret-r1")
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "max_usd_per_item") {
		t.Fatalf("a lane header with no lane turn in flight: %d %s, want the item cap's 400 (charged as the primary)", w.Code, w.Body)
	}
	if st := r.hq.Item(item).Status; st != "escalated" {
		t.Fatalf("the item is %q, want escalated: the request was the primary's", st)
	}
}

// TestTheLLMRouteReadsLaneHeadersAsMCPDoes: each case while r1's own lane
// c-71 HAS a turn in flight, so only the header's validity decides.
//   - a session key that is not an officer chat lane's: IGNORED (the
//     request is the primary's: charged, refused at the cap);
//   - another agent's lane key, even with that agent's secret: 403;
//   - r1's lane key with no secret: 403.
func TestTheLLMRouteReadsLaneHeadersAsMCPDoes(t *testing.T) {
	r, r1, _, _ := usdCapLaneRig(t)
	defer r.s.officerRT.laneTurns.begin(r1.ID, officers.ChatSessionKey("c-71"))()
	if w := r.llmAsLane(r1, 0.40, "agent:chief:webchat:1", "fixture-lane-secret-r1"); w.Code != http.StatusBadRequest ||
		!strings.Contains(w.Body.String(), "max_usd_per_item") {
		t.Fatalf("a non-chat session key: %d %s, want it ignored (the primary's request, refused at the item cap)", w.Code, w.Body)
	}
	r2key := officers.ChatSessionKey("c-72")
	if w := r.llmAsLane(r1, 0.40, r2key, "fixture-lane-secret-r2"); w.Code != http.StatusForbidden {
		t.Fatalf("another agent's lane key with its secret: %d %s, want 403", w.Code, w.Body)
	}
	if w := r.llmAsLane(r1, 0.40, officers.ChatSessionKey("c-71"), ""); w.Code != http.StatusForbidden {
		t.Fatalf("r1's lane key without its secret: %d %s, want 403", w.Code, w.Body)
	}
}
