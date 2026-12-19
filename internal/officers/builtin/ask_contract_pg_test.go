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
// THE ASK CONTRACT IN THE STORE (migration 0251): what an expired contract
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

// expireContractAsk files ask c on a fresh item of officer A — its filing
// snapshot saying its default applies (applies) — sets the officer's
// override (nil: automatic) AFTER the filing, expires the ask and answers
// the settlement and the item's row.
func expireContractAsk(t *testing.T, c *officers.AskContract, applies bool, override *string) (builtin.Settlement, string, []map[string]any, *officers.EscalationAsk) {
	t.Helper()
	w, b, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	c.DefaultApplies = applies
	id := w.AddItem(backendtest.OfficerA, "k", "contract-"+c.Kind, officers.TierJudgement, "")
	claimed(t, b, id)
	ask := askID(t, must(b.CreateAsk(context.Background(), id, "i1", officers.Ask{Question: c.Decision, Headline: c.Decision, Options: c.Labels(), Contract: c})))
	if override != nil {
		if _, err := w.store.SetAskContractPolicy(ctxOp(), 1, backendtest.OfficerA, nil, override); err != nil {
			t.Fatal(err)
		}
	}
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

// TestAnExpiredDecisionComesBackWithEveryField: an expired decision whose
// filing snapshot did not apply its default (shown only) escalates with its
// decision line, labels and every contract field, its why led by when the
// deadline passed.
func TestAnExpiredDecisionComesBackWithEveryField(t *testing.T) {
	got, status, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), false, nil)
	if got != builtin.Escalated || status != officers.StatusEscalated || esc == nil || esc.Contract == nil {
		t.Fatalf("expired decision: %s %s %+v", got, status, esc)
	}
	if esc.Question != "Move the launch post to Friday?" || esc.Contract.Recommend != "Move it" || esc.Contract.OnExpiry != "Keep Thursday" ||
		esc.Contract.Options[1].Effect != "It posts with the old opening." || esc.Why != esc.Contract.WhyNow || len(esc.Why) < len("No answer by ") || esc.Why[:len("No answer by ")] != "No answer by " {
		t.Fatalf("the re-ask lost a field: %+v / %+v", esc, esc.Contract)
	}
	if esc.Contract.DefaultApplies || esc.Contract.DefaultFrom != nil {
		t.Fatalf("the re-ask carries the old ask's snapshot: %+v", esc.Contract)
	}
}

// TestAnExpiredOpinionIsNotReasked: an unanswered opinion re-opens its item
// with no escalation.
func TestAnExpiredOpinionIsNotReasked(t *testing.T) {
	got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindOpinion), false, nil)
	if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskExpired {
		t.Fatalf("%s %s %v %+v; want re-opened, the ask expired, no escalation", got, status, asks, esc)
	}
}

// TestTheAsksSnapshotDecidesItsDefault: an expired decision whose filing
// snapshot applies its default is settled with its on_expiry option
// (re-opened, marked defaulted); the override turned OFF after the filing
// keeps it coming back; turned ON after a filing that did not apply never
// applies it (a default the owner was not shown).
func TestTheAsksSnapshotDecidesItsDefault(t *testing.T) {
	got, status, asks, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), true, nil)
	if got != builtin.Reopened || status != officers.StatusOpen || esc != nil || asks[0]["status"] != builtin.AskAnswered ||
		asks[0]["answer"] != "Keep Thursday" || asks[0]["defaulted"] != true {
		t.Fatalf("snapshot applies: %s %s %v", got, status, asks)
	}
	off, on := builtin.NoAnswerDefaultOff, builtin.NoAnswerDefaultOn
	if got, _, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), true, &off); got != builtin.Escalated || esc == nil {
		t.Fatalf("snapshot applies, override off since: %s %+v", got, esc)
	}
	if got, _, _, esc := expireContractAsk(t, contractAsk(officers.AskKindDecision), false, &on); got != builtin.Escalated || esc == nil {
		t.Fatalf("snapshot shown only, override on since: %s %+v; want it back to the owner", got, esc)
	}
}

// TestContractShownStartsTheShowOnlyPeriodOnce: the first contract ask sets
// the officer's first-shown time; a later one never moves it; the override
// comes back as it is; an officer with no row reads as switched off.
func TestContractShownStartsTheShowOnlyPeriodOnce(t *testing.T) {
	w, _, _ := asksWorld(t)
	if err := w.store.PutDef(ctxOp(), 1, builtin.Def{Officer: backendtest.OfficerA, Enabled: true, Mode: "live"}); err != nil {
		t.Fatal(err)
	}
	t0 := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	ov, first, err := w.store.ContractShown(ctxOp(), 1, backendtest.OfficerA, t0)
	if err != nil || ov != nil || !first.Equal(t0) {
		t.Fatalf("first: %v %v %v", ov, first, err)
	}
	if _, again, _ := w.store.ContractShown(ctxOp(), 1, backendtest.OfficerA, t0.Add(5*day)); !again.Equal(t0) {
		t.Fatalf("a later contract ask moved it: %v", again)
	}
	if ov, _, err := w.store.ContractShown(ctxOp(), 1, "triage:no-such-row", t0); err != nil || ov == nil || *ov {
		t.Fatalf("an officer with no row: %v %v", ov, err)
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
	// back to warn is a new window: it does not flip straight back
	if p.WarnUntil.Before(time.Now().Add(13 * 24 * time.Hour)) {
		t.Fatalf("back to warn kept warn_until %v; want a new 14-day window", p.WarnUntil)
	}
	if m, _, err := w.store.AskContractGate(ctx, 1, backendtest.OfficerA, time.Now(), false); err != nil || m != "warn" {
		t.Fatalf("an ask after moving back to warn: %s %v", m, err)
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
