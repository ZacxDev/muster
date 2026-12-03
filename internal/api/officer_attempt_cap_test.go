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
	if !isToolErr(out) || !strings.Contains(out, "attempt cap of 2") || !strings.Contains(out, "escalated") {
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
	if !strings.Contains(it.Summary, "max_attempts_per_item = 2") || !strings.Contains(it.Summary, "claim 3") {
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
	if !isToolErr(out) || !strings.Contains(out, "attempt cap of 2") {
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
	if out := r.s.dispatchAgentTool(ctx, j1, officers.ToolClaim, `{"item_id":"`+a+`"}`); !isToolErr(out) || !strings.Contains(out, "attempt cap of 1") {
		t.Fatalf("claim 2 over a cap of 1: %s, want the attempt-cap refusal", out)
	}
	if _, why := r.s.officerRT.llm.ItemCostWhy(offT, officers.TierJudgement, 1, a); why != llmproxy.CostNotHeld {
		t.Fatalf("after the attempt-cap escalation the meter reads %q for %s, want %q: the hold must end", why, a, llmproxy.CostNotHeld)
	}
}
