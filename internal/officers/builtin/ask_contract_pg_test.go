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
// THE ASK CONTRACT IN THE STORE (migration 0250): what an expired contract
// ask does to its item (officers.PlanAskExpiry, applied by ResolveAsk), the
// no-answer policy switch, and the per-officer rollout state.
// ---------------------------------------------------------------------------

// contractAsk is an ask of kind that met the contract (a decision's
// no-answer default: "Keep Thursday").
func contractAsk(kind string) *officers.AskContract {
	in := officers.AskContractInput{Kind: kind, Decision: "Move the launch post to Friday?", WhyNow: "The venue moved its opening this morning.",
		IfNoAnswer: "It posts Thursday as planned."}
	if kind == officers.AskKindDecision {
		in.Options = []officers.AskOption{{Label: "Move it", Effect: "I reschedule the post."}, {Label: "Keep Thursday", Effect: "It posts with the old opening."}}
		in.Recommend, in.RecommendWhy, in.OnExpiry = "Move it", "The old opening would be wrong.", "Keep Thursday"
	} else {
		in.UsedFor = "Whether I reschedule it."
	}
	c, probs := officers.CheckAskContract(in)
	if len(probs) != 0 {
		panic(probs)
	}
	return &c
}

// expireContractAsk files ask c on a fresh item of officer A, its first
// contract ask shown shownAgo before the expiry (0: never) and its override
// override (nil: automatic), expires it and answers the settlement and the
// item's row.
func expireContractAsk(t *testing.T, c *officers.AskContract, shownAgo time.Duration, override *string) (builtin.Settlement, string, []map[string]any, *officers.EscalationAsk) {
	t.Helper()
	w, b, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	if override != nil {
		if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, override); err != nil {
			t.Fatal(err)
		}
	}
	if shownAgo > 0 {
		if _, _, err := w.store.ContractShown(ctxOp(), 1, backendtest.OfficerA, w.clock().Add(-shownAgo)); err != nil {
			t.Fatal(err)
		}
	}
	id := w.AddItem(backendtest.OfficerA, "k", "contract-"+c.Kind, officers.TierJudgement, "")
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

const day = 24 * time.Hour

// TestAnExpiredDecisionComesBackWithEveryField: while its officer's defaults
// are shown only (day 13 of 14), an expired decision escalates with its
// decision line, labels and every contract field, its why led by when the
// deadline passed.
func TestAnExpiredDecisionComesBackWithEveryField(t *testing.T) {
	got, status, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), 13*day, nil)
	if got != builtin.Escalated || status != officers.StatusEscalated || esc == nil || esc.Contract == nil {
		t.Fatalf("expired decision: %s %s %+v", got, status, esc)
	}
	if esc.Question != "Move the launch post to Friday?" || esc.Contract.Recommend != "Move it" || esc.Contract.OnExpiry != "Keep Thursday" ||
		esc.Contract.Options[1].Effect != "It posts with the old opening." || esc.Why != esc.Contract.WhyNow || len(esc.Why) < len("No answer by ") || esc.Why[:len("No answer by ")] != "No answer by " {
		t.Fatalf("the re-ask lost a field: %+v / %+v", esc, esc.Contract)
	}
}

// TestAnExpiredOpinionIsNotReasked: an unanswered opinion re-opens its item
// with no escalation, whether defaults apply or not.
func TestAnExpiredOpinionIsNotReasked(t *testing.T) {
	for _, ago := range []time.Duration{0, 20 * day} {
		got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindOpinion), ago, nil)
		if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskExpired {
			t.Fatalf("shown %v ago: %s %s %v %+v; want re-opened, the ask expired, no escalation", ago, got, status, asks, esc)
		}
	}
}

// TestTheNoAnswerDefaultAppliesAfterFourteenDays: from 14 days after the
// officer's first contract ask, an expired decision is settled with its
// on_expiry option (re-opened, marked defaulted) — with no PUT; the override
// off keeps it coming back, the override on applies it at once.
func TestTheNoAnswerDefaultAppliesAfterFourteenDays(t *testing.T) {
	got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), 14*day, nil)
	if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskAnswered ||
		asks[0]["answer"] != "Keep Thursday" || asks[0]["defaulted"] != true {
		t.Fatalf("day 14: %s %s %v", got, status, asks)
	}
	off, on := builtin.NoAnswerDefaultOff, builtin.NoAnswerDefaultOn
	if got, _, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), 30*day, &off); got != builtin.Escalated || esc == nil {
		t.Fatalf("forced off at day 30: %s %+v", got, esc)
	}
	if got, _, asks, _ := expireContractAsk(t, contractAsk(officers.AskKindDecision), 0, &on); got != builtin.Reopened || asks[0]["answer"] != "Keep Thursday" {
		t.Fatalf("forced on, never shown: %s %v", got, asks)
	}
}

// TestContractShownStartsTheShowOnlyPeriodOnce: the first contract ask sets
// when the officer's defaults apply (14 days on); a later one never moves it.
func TestContractShownStartsTheShowOnlyPeriodOnce(t *testing.T) {
	w, _, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	from, never, err := w.store.ContractShown(ctxOp(), 1, backendtest.OfficerA, t0)
	if err != nil || never || !from.Equal(t0.Add(14*day)) {
		t.Fatalf("first: %v %t %v", from, never, err)
	}
	if again, _, _ := w.store.ContractShown(ctxOp(), 1, backendtest.OfficerA, t0.Add(5*day)); !again.Equal(from) {
		t.Fatalf("a later contract ask moved it: %v", again)
	}
	if _, never, err := w.store.ContractShown(ctxOp(), 1, "triage:no-such-row", t0); err != nil || !never {
		t.Fatalf("an officer with no row: %t %v", never, err)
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
	warn, on, auto := officers.AskContractWarn, builtin.NoAnswerDefaultOn, builtin.NoAnswerDefaultAuto
	p, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, &warn, &on)
	if err != nil || p.Mode != "warn" || p.CleanDays != 0 || p.NoAnswerDefault != "on" || p.DefaultsNever {
		t.Fatalf("set: %+v %v", p, err)
	}
	if p, err = w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, &auto); err != nil || p.NoAnswerDefault != "auto" || p.Mode != "warn" {
		t.Fatalf("set: %+v %v", p, err)
	}
	if m, _, err := w.store.AskContractGate(ctx, 1, "triage:no-such-row", day(0), true); err != nil || m != "warn" {
		t.Fatalf("an officer with no row: %s %v", m, err)
	}
	bad := "enforce"
	if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, &bad, nil); err == nil {
		t.Fatal("mode enforce was set")
	}
	if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, &bad); err == nil {
		t.Fatal("no_answer_default enforce was set")
	}
}
