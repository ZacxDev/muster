package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE ATTEMPT CAP: tiers.judgement.max_attempts_per_item. HQ counts every
// claim of an item (`attempts` in the claim answer); a claim whose number is
// over the judgement pool's cap is not worked. muster completes the item
// escalated as the claimer at once and tells the instance to move on, so an
// item that keeps failing stops costing a fresh session per claim.
//
// Fixture: the cap is 2. Claims 1 and 2 (at the cap) are worked as before;
// claim 3 is escalated. The routine pool and an untiered officer have no cap
// and claim the same item a third time untouched.
// ---------------------------------------------------------------------------

func newAttemptCapOfficerRig(t *testing.T) *officerRig {
	t.Helper()
	return newOfficerRigWith(t, map[string]string{offATok: offA, offTTok: offT}, func(hqURL string) []officers.Officer {
		raw := `[{"id":"` + offA + `","hq_url":"` + hqURL + `","max_instances":2},` +
			`{"id":"` + offT + `","hq_url":"` + hqURL + `","tiers":{"routine":{"model":"haiku","max_instances":2},` +
			`"judgement":{"model":"opus","max_instances":3,"max_attempts_per_item":2}}}]`
		list, err := officers.Parse(raw, func(k string) string {
			return map[string]string{
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offA): offATok,
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offT): offTTok,
			}[k]
		}, "muster-agent-")
		if err != nil {
			t.Fatalf("parse the attempt-cap rig's officers: %v", err)
		}
		return list
	})
}

// attemptCapCompletes is the complete requests HQ saw, as "item:instance:outcome".
func attemptCapCompletes(r *officerRig) []string {
	var out []string
	for _, q := range r.hq.Requests() {
		if q.Method == http.MethodPost && strings.HasSuffix(q.Path, "/complete") {
			parts := strings.Split(q.Path, "/")
			inst, _ := q.Body["instance"].(string)
			oc, _ := q.Body["outcome"].(string)
			out = append(out, parts[len(parts)-2]+":"+inst+":"+oc)
		}
	}
	return out
}

// TestAClaimPastTheAttemptCapIsEscalatedNotWorked: claims 1 and 2 of a
// judgement item (2 is AT the cap) hand it to the instance as before; claim 3
// is answered with a refusal that names the cap and says it was escalated, not
// with the item, and the item is completed escalated, as the claimer, with a
// low-confidence investigation block naming the cap.
func TestAClaimPastTheAttemptCapIsEscalatedNotWorked(t *testing.T) {
	r := newAttemptCapOfficerRig(t)
	ctx := context.Background()
	j1 := r.addNamed(offTJudge+"1", 971)
	j2 := r.addNamed(offTJudge+"2", 972)
	j3 := r.addNamed(offTJudge+"3", 973)
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-a-subject", officers.TierJudgement)
	call := func(ag agents.Agent, tool, args string) string {
		t.Helper()
		return r.s.dispatchAgentTool(ctx, ag, tool, args)
	}
	for i, who := range []agents.Agent{j1, j2} {
		out := call(who, officers.ToolClaim, `{"item_id":"`+a+`"}`)
		if isToolErr(out) || !strings.Contains(out, "node-a-subject") {
			t.Fatalf("claim %d (within the cap of 2): %s, want the item handed over", i+1, out)
		}
		if out := call(who, officers.ToolRelease, `{"item_id":"`+a+`"}`); isToolErr(out) {
			t.Fatalf("release after claim %d: %s", i+1, out)
		}
	}
	if got := attemptCapCompletes(r); len(got) != 0 {
		t.Fatalf("claims within the cap completed the item: %v", got)
	}
	out := call(j3, officers.ToolClaim, `{"item_id":"`+a+`"}`)
	if !isToolErr(out) || !strings.Contains(out, "cap of 2 claims") || !strings.Contains(out, "escalated") {
		t.Fatalf("claim 3 over a cap of 2: %s, want a refusal naming the cap and the escalation", out)
	}
	if strings.Contains(out, "node-a-subject") {
		t.Fatalf("claim 3 over the cap handed the item's content to the instance: %s", out)
	}
	it := r.hq.Item(a)
	if it.Status != "escalated" || it.Outcome != "escalated" {
		t.Fatalf("the item past its attempt cap is status %q outcome %q, want escalated", it.Status, it.Outcome)
	}
	if got := attemptCapCompletes(r); len(got) != 1 || got[0] != a+":"+offTJudge+"3:escalated" {
		t.Fatalf("complete requests %v, want exactly one, as the claimer (judgement 3), escalated", got)
	}
	if !strings.Contains(it.Summary, "claimed 3 times, over its cap of 2 claims") || !strings.Contains(it.Summary, "max_attempts_per_item") {
		t.Errorf("the escalation summary does not name the cap and the claim:\n%s", it.Summary)
	}
	if c, _ := it.Investigation["confidence"].(string); c != string(officers.ConfidenceLow) {
		t.Errorf("the escalation's investigation is %v, want confidence low", it.Investigation)
	}
}

// TestClaimNextPastTheAttemptCapIsEscalatedToo: the cap holds for claim-next,
// where HQ picks the item: the third claim of it is escalated.
func TestClaimNextPastTheAttemptCapIsEscalatedToo(t *testing.T) {
	r := newAttemptCapOfficerRig(t)
	r.hq.ClaimNext = true
	ctx := context.Background()
	j1 := r.addNamed(offTJudge+"1", 981)
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-b-subject", officers.TierJudgement)
	for i := 0; i < 2; i++ {
		if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{}`); isToolErr(out) || !strings.Contains(out, "node-b-subject") {
			t.Fatalf("claim-next %d (within the cap): %s", i+1, out)
		}
		if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolRelease, `{"item_id":"`+a+`"}`); isToolErr(out) {
			t.Fatalf("release %d: %s", i+1, out)
		}
	}
	out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{}`)
	if !isToolErr(out) || !strings.Contains(out, "cap of 2 claims") {
		t.Fatalf("claim-next 3 over a cap of 2: %s, want the attempt-cap refusal", out)
	}
	if st := r.hq.Item(a).Status; st != "escalated" {
		t.Fatalf("the item is %q after claim-next past the cap, want escalated", st)
	}
}

// TestNoAttemptCapLeavesAThirdClaimAlone is an INVARIANT GUARD (green on the
// base too): the routine pool (the cap is the judgement pool's) and an
// untiered officer claim an item a third time and get it.
func TestNoAttemptCapLeavesAThirdClaimAlone(t *testing.T) {
	r := newAttemptCapOfficerRig(t)
	ctx := context.Background()
	routine := r.addNamed(offTRoutine+"1", 991)
	flat := r.addNamed(officers.InstanceName(offA, 1), 992)
	ri := r.hq.AddTieredItem(offT, "gpu.check", "node-r-subject", officers.TierRoutine)
	fi := r.hq.AddItem(offA, "release.evaluate", "svc-subject")
	for _, tc := range []struct {
		who     agents.Agent
		item    string
		subject string
	}{{routine, ri, "node-r-subject"}, {flat, fi, "svc-subject"}} {
		for i := 1; i <= 3; i++ {
			out := r.s.dispatchAgentTool(ctx, tc.who, officers.ToolClaim, `{"item_id":"`+tc.item+`"}`)
			if isToolErr(out) || !strings.Contains(out, tc.subject) {
				t.Fatalf("%s claim %d (no cap on its pool): %s", tc.who.Name, i, out)
			}
			if i < 3 {
				if out := r.s.dispatchAgentTool(ctx, tc.who, officers.ToolRelease, `{"item_id":"`+tc.item+`"}`); isToolErr(out) {
					t.Fatalf("release: %s", out)
				}
			}
		}
	}
	if got := attemptCapCompletes(r); len(got) != 0 {
		t.Fatalf("an uncapped pool's claims completed an item: %v", got)
	}
}

// TestAFailedAttemptCapEscalationStillKeepsTheItemFromTheInstance: HQ refuses
// the escalation (with and without the investigation block); the instance is
// still told not to work the item, and why.
func TestAFailedAttemptCapEscalationStillKeepsTheItemFromTheInstance(t *testing.T) {
	r := newAttemptCapOfficerRig(t)
	ctx := context.Background()
	j1 := r.addNamed(offTJudge+"1", 975)
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-f-subject", officers.TierJudgement)
	for i := 0; i < 2; i++ {
		r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`)
		r.s.dispatchAgentTool(ctx, j1, officers.ToolRelease, `{"item_id":"`+a+`"}`)
	}
	r.hq.RefuseCompletes(http.StatusBadGateway, "upstream", "hq is down")
	out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`)
	if !isToolErr(out) || !strings.Contains(out, "must not work it") || strings.Contains(out, "node-f-subject") {
		t.Fatalf("claim 3 with the escalation refused: %s, want the instance told not to work it", out)
	}
}

// TestAnItemEscalatedAtTheAttemptCapEndsTheProxiedHold: on a judgement pool
// on the LLM proxy, the escalation ends the claimer's hold in the proxy's
// per-item meter, as a complete by the instance would (officerItemEnded):
// the meter no longer shows the instance holding the item.
func TestAnItemEscalatedAtTheAttemptCapEndsTheProxiedHold(t *testing.T) {
	r := newProxyOfficerServer(t, `"tiers":{"routine":{"model":"haiku"},`+
		`"judgement":{"model":"deepseek/deepseek-v4-pro","max_attempts_per_item":1,"llm":{"daily_budget_usd":20}}}`)
	ctx := context.Background()
	j1 := agents.Agent{ID: 961, Name: offTJudge + "1", DisplayName: "officer", Kind: agents.KindClaudeCode, Status: agents.StatusRunning, OwnerID: 1, Namespace: "ns"}
	r.store.mu.Lock()
	r.store.rows = append(r.store.rows, j1)
	r.store.mu.Unlock()
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-p-subject", officers.TierJudgement)
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`); isToolErr(out) {
		t.Fatalf("claim 1 (at the cap of 1): %s", out)
	}
	if _, why := r.s.officerRT.llm.ItemCostWhy(offT, officers.TierJudgement, 1, a); why == llmproxy.CostNotHeld {
		t.Fatalf("fixture: the meter does not show judgement 1 holding %s after its claim", a)
	}
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolRelease, `{"item_id":"`+a+`"}`); isToolErr(out) {
		t.Fatalf("release: %s", out)
	}
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`); !isToolErr(out) || !strings.Contains(out, "cap of 1 claims") {
		t.Fatalf("claim 2 over a cap of 1: %s, want the attempt-cap refusal", out)
	}
	if _, why := r.s.officerRT.llm.ItemCostWhy(offT, officers.TierJudgement, 1, a); why != llmproxy.CostNotHeld {
		t.Fatalf("after the attempt-cap escalation the meter reads %q for %s, want %q: the hold must end", why, a, llmproxy.CostNotHeld)
	}
}

// TestAReClaimAfterAnAnsweredAskIsNotCountedTowardTheClaimCap: the item was
// claimed twice (the cap), then an ask on it was answered (HQ's claim answer
// carries the ask in asks[]); the third claim is the second that counts, so
// it is handed over, not escalated. A fourth claim with that one ask is the
// third that counts, and is escalated, its summary naming both counts.
func TestAReClaimAfterAnAnsweredAskIsNotCountedTowardTheClaimCap(t *testing.T) {
	r := newAttemptCapOfficerRig(t)
	ctx := context.Background()
	j1 := r.addNamed(offTJudge+"1", 976)
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-ask-subject", officers.TierJudgement)
	cycle := func(i int) string {
		t.Helper()
		out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`)
		if !isToolErr(out) {
			if rel := r.s.dispatchAgentTool(ctx, j1, officers.ToolRelease, `{"item_id":"`+a+`"}`); isToolErr(rel) {
				t.Fatalf("release after claim %d: %s", i, rel)
			}
		}
		return out
	}
	cycle(1)
	cycle(2)
	r.hq.SetAsks(a, `[{"id":"ask-1","status":"answered","answer":"yes"}]`)
	if out := cycle(3); isToolErr(out) || !strings.Contains(out, "node-ask-subject") {
		t.Fatalf("claim 3 after an answered ask (2 counted, the cap): %s, want the item handed over", out)
	}
	if st := r.hq.Item(a).Status; st == "escalated" {
		t.Fatal("claim 3 after an answered ask escalated the item")
	}
	if out := cycle(4); !isToolErr(out) || !strings.Contains(out, "claimed 3 times, over this pool's cap of 2 claims") {
		t.Fatalf("claim 4 (3 counted): %s, want the claim-cap escalation", out)
	}
	if s := r.hq.Item(a).Summary; !strings.Contains(s, "claimed 3 times (4 claims in all;") {
		t.Errorf("the summary does not give both counts:\n%s", s)
	}
}

// TestTheRoutineClaimBeforeAHandOnIsNotCountedTowardTheClaimCap: a routine
// instance claims the item and hands it to judgement (needs_judgement); with
// a cap of 1 claim, the judgement instance's claim (HQ's attempt 2) is the
// first that counts and is handed over.
func TestTheRoutineClaimBeforeAHandOnIsNotCountedTowardTheClaimCap(t *testing.T) {
	r := newOfficerRigWith(t, map[string]string{offATok: offA, offTTok: offT}, func(hqURL string) []officers.Officer {
		raw := `[{"id":"` + offA + `","hq_url":"` + hqURL + `"},` +
			`{"id":"` + offT + `","hq_url":"` + hqURL + `","tiers":{"routine":{"model":"haiku"},` +
			`"judgement":{"model":"opus","max_attempts_per_item":1}}}]`
		list, err := officers.Parse(raw, func(k string) string {
			return map[string]string{
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offA): offATok,
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offT): offTTok,
			}[k]
		}, "muster-agent-")
		if err != nil {
			t.Fatal(err)
		}
		return list
	})
	ctx := context.Background()
	ro := r.addNamed(offTRoutine+"1", 977)
	j1 := r.addNamed(offTJudge+"1", 978)
	it := r.hq.AddTieredItem(offT, "gpu.check", "node-handon-subject", officers.TierRoutine)
	if out := r.s.dispatchAgentTool(ctx, ro, officers.ToolClaim, `{"item_id":"`+it+`"}`); isToolErr(out) {
		t.Fatalf("routine claim: %s", out)
	}
	if out := r.s.dispatchAgentTool(ctx, ro, officers.ToolComplete, `{"item_id":"`+it+`","outcome":"needs_judgement","summary":"needs a closer look"}`); isToolErr(out) {
		t.Fatalf("routine hand-on: %s", out)
	}
	out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+it+`"}`)
	if isToolErr(out) || !strings.Contains(out, "node-handon-subject") {
		t.Fatalf("the judgement claim after a routine hand-on (attempt 2, 1 counted, cap 1): %s, want the item handed over", out)
	}
}

// TestAFreshPoolsConversationMayClaimAgainAfterAClaimCapEscalation: on a
// fresh_session_per_item pool, a claim escalated at the cap was never handed
// over, so the conversation's next claim (of another item) is not refused by
// the one-item-per-conversation rule, as the escalation's result says.
func TestAFreshPoolsConversationMayClaimAgainAfterAClaimCapEscalation(t *testing.T) {
	r := newOfficerRigWith(t, map[string]string{offATok: offA, offTTok: offT}, func(hqURL string) []officers.Officer {
		raw := `[{"id":"` + offA + `","hq_url":"` + hqURL + `"},` +
			`{"id":"` + offT + `","hq_url":"` + hqURL + `","tiers":{"routine":{"model":"haiku"},` +
			`"judgement":{"model":"opus","max_instances":2,"fresh_session_per_item":true,"max_attempts_per_item":1}}}]`
		list, err := officers.Parse(raw, func(k string) string {
			return map[string]string{
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offA): offATok,
				officers.TokenEnvPrefix + officers.TokenEnvSuffix(offT): offTTok,
			}[k]
		}, "muster-agent-")
		if err != nil {
			t.Fatal(err)
		}
		return list
	})
	ctx := context.Background()
	j1 := r.addNamed(offTJudge+"1", 979)
	j2 := r.addNamed(offTJudge+"2", 980)
	a := r.hq.AddTieredItem(offT, "gpu.alert", "node-fresh-a", officers.TierJudgement)
	b := r.hq.AddTieredItem(offT, "gpu.alert", "node-fresh-b", officers.TierJudgement)
	// a's first claim, by another instance, then released: a is at its cap.
	if out := r.s.dispatchAgentTool(ctx, j2, officers.ToolClaim, `{"item_id":"`+a+`"}`); isToolErr(out) {
		t.Fatalf("j2's claim of a: %s", out)
	}
	r.s.dispatchAgentTool(ctx, j2, officers.ToolRelease, `{"item_id":"`+a+`"}`)
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`); !isToolErr(out) || !strings.Contains(out, "claim the next item") {
		t.Fatalf("j1's claim of a over its cap: %s, want the escalation telling it to claim the next item", out)
	}
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+b+`"}`); isToolErr(out) || !strings.Contains(out, "node-fresh-b") {
		t.Fatalf("j1's next claim in the same conversation: %s, want b handed over", out)
	}
}
