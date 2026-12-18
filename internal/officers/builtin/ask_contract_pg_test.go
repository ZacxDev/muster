package builtin_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// THE ASK CONTRACT IN THE STORE (migration 0247): what an expired contract
// ask does to its item (officers.PlanAskExpiry, applied by ResolveAsk), the
// no-answer policy switch, and the per-officer rollout state.
// ---------------------------------------------------------------------------

// contractAsk is a decision ask that met the contract, its no-answer default
// onExpiry.
func contractAsk(kind, onExpiry string) *officers.AskContract {
	in := officers.AskContractInput{Kind: kind, Decision: "Move the launch post to Friday?", WhyNow: "The venue moved its opening this morning.",
		IfNoAnswer: "It posts Thursday as planned.", OnExpiry: onExpiry}
	if kind == officers.AskKindDecision {
		in.Options = []officers.AskOption{{Label: "Move it", Effect: "I reschedule the post."}, {Label: "Keep Thursday", Effect: "It posts with the old opening."}}
		in.Recommend, in.RecommendWhy = "Move it", "The old opening would be wrong."
	} else {
		in.UsedFor = "Whether I reschedule it."
	}
	c, probs := officers.CheckAskContract(in)
	if len(probs) != 0 {
		panic(probs)
	}
	return &c
}

// expireContractAsk files ask c on a fresh item of officer A, with the policy
// switch apply, expires it and answers the settlement and the item's row.
func expireContractAsk(t *testing.T, c *officers.AskContract, apply bool) (builtin.Settlement, string, []map[string]any, *officers.EscalationAsk) {
	t.Helper()
	w, b, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, &apply); err != nil {
		t.Fatal(err)
	}
	id := w.AddItem(backendtest.OfficerA, "k", "contract-"+c.Kind+"-"+c.OnExpiry, officers.TierJudgement, "")
	claimed(t, b, id)
	ask := askID(t, must(b.CreateAsk(context.Background(), id, "i1", officers.Ask{Question: c.Decision, Headline: c.Decision, Options: c.Labels(), Contract: c})))
	got, err := w.store.ResolveAsk(ctxOp(), 1, mustInt(id), ask, builtin.AskExpired, "", w.clock())
	if err != nil {
		t.Fatal(err)
	}
	status, asks, _ := w.item(id)
	var raw []byte
	if err := w.store.Pool().QueryRow(ctxOp(), `SELECT escalation FROM officer_items WHERE id = $1`, string(id)).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var esc *officers.EscalationAsk
	if len(raw) > 0 {
		esc = &officers.EscalationAsk{}
		if err := json.Unmarshal(raw, esc); err != nil {
			t.Fatal(err)
		}
	}
	return got, status, asks, esc
}

// TestAnExpiredDecisionComesBackWithEveryField: the switch off (the
// default), an expired decision escalates with its decision line, labels and
// every contract field, its why led by when the deadline passed — and the
// escalation's notice carries it (DueNotices).
func TestAnExpiredDecisionComesBackWithEveryField(t *testing.T) {
	c := contractAsk(officers.AskKindDecision, "Keep Thursday")
	got, status, _, esc := expireContractAsk(t, c, false)
	if got != builtin.Escalated || status != officers.StatusEscalated || esc == nil || esc.Contract == nil {
		t.Fatalf("expired decision: %s %s %+v", got, status, esc)
	}
	if esc.Question != "Move the launch post to Friday?" || esc.Contract.Recommend != "Move it" || esc.Contract.IfNoAnswer != "It posts Thursday as planned." ||
		esc.Contract.Options[1].Effect != "It posts with the old opening." || esc.Why != esc.Contract.WhyNow || len(esc.Why) < len("No answer by ") || esc.Why[:len("No answer by ")] != "No answer by " {
		t.Fatalf("the re-ask lost a field: %+v / %+v", esc, esc.Contract)
	}
}

// TestAnExpiredOpinionIsNotReasked: an unanswered opinion re-opens its item
// with no escalation, the switch on or off.
func TestAnExpiredOpinionIsNotReasked(t *testing.T) {
	for _, apply := range []bool{false, true} {
		got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindOpinion, ""), apply)
		if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskExpired {
			t.Fatalf("switch %t: %s %s %v %+v; want re-opened, the ask expired, no escalation", apply, got, status, asks, esc)
		}
	}
}

// TestTheNoAnswerSwitchAppliesTheDefault: the switch ON settles an expired
// decision with the option its on_expiry names (re-opened, marked defaulted)
// and drops the item on "drop"; with "wait" it still comes back.
func TestTheNoAnswerSwitchAppliesTheDefault(t *testing.T) {
	got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision, "Keep Thursday"), true)
	if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskAnswered ||
		asks[0]["answer"] != "Keep Thursday" || asks[0]["defaulted"] != true {
		t.Fatalf("apply: %s %s %v", got, status, asks)
	}
	if got, status, _, _ := expireContractAsk(t, contractAsk(officers.AskKindDecision, "drop"), true); got != builtin.Dropped || status != officers.StatusDone {
		t.Fatalf("drop: %s %s", got, status)
	}
	if got, _, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision, "wait"), true); got != builtin.Escalated || esc == nil || esc.Contract == nil {
		t.Fatalf("wait: %s %+v", got, esc)
	}
}

// TestTheAskContractGateFlipsAndIsSet: the gate counts an officer's asks and
// flips it to refuse after three clean days; SetAskContractPolicy moves it
// back to warn (the count restarts) and sets the switch; an officer with no
// row is judged under warn.
func TestTheAskContractGateFlipsAndIsSet(t *testing.T) {
	w, _, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	ctx := authz.System(context.Background())
	day := func(d int) time.Time {
		return time.Now().UTC().Truncate(24 * time.Hour).Add(time.Duration(d)*24*time.Hour + time.Hour)
	}
	var modes []string
	for _, d := range []int{0, 1, 2, 3} {
		m, until, err := w.store.AskContractGate(ctx, 1, backendtest.OfficerA, day(d), false)
		if err != nil || until.IsZero() {
			t.Fatalf("gate: %v (warn_until %v)", err, until)
		}
		modes = append(modes, m)
	}
	if want := []string{"warn", "warn", "warn", "refuse"}; !reflect.DeepEqual(modes, want) {
		t.Fatalf("modes %q; want %q", modes, want)
	}
	warn, on := officers.AskContractWarn, true
	p, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, &warn, &on)
	if err != nil || p.Mode != "warn" || p.CleanDays != 0 || !p.ApplyNoAnswerDefault {
		t.Fatalf("set: %+v %v", p, err)
	}
	if m, _, err := w.store.AskContractGate(ctx, 1, "triage:no-such-row", day(0), true); err != nil || m != "warn" {
		t.Fatalf("an officer with no row: %s %v", m, err)
	}
	bad := "enforce"
	if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, &bad, nil); err == nil {
		t.Fatal("mode enforce was set")
	}
}
