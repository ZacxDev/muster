package officers_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/hqtest"
)

// ---------------------------------------------------------------------------
// A POOL WHOSE LLM PROXY BUDGET IS SPENT IS NOT WOKEN FOR NEW WORK.
//
// The proxy refuses every request of a pool whose spend today (its store's
// SpentToday) has reached the pool's `llm` daily_budget_usd. The wake loop
// reads the same figure (Config.PoolLLMSpent) and holds the same rule
// (llmproxy.BudgetSpent), so it neither starts nor re-prompts that pool's
// instances for new work until the next UTC midnight — re-prompting one only
// buys a turn the proxy refuses.
//
// Fixture: both pools on the proxy, judgement budget $10, routine $5. The
// judgement pool has spent $10.37 (over), the routine pool $1.37 (under), so
// a rule applied to the wrong pool, or the officer as a whole, fails.
// ---------------------------------------------------------------------------

const poolLLMTiers = `"tiers":{"routine":{"model":"deepseek/deepseek-v4.1-flash-1017","max_instances":1},` +
	`"judgement":{"model":"deepseek/deepseek-v4-pro","max_instances":1,"llm":{"daily_budget_usd":10}}},` +
	`"llm":{"daily_budget_usd":5}`

// promptFleet is poolFleet that records re-prompts.
type promptFleet struct {
	*poolFleet
	pmu      sync.Mutex
	prompted []string
}

func (f *promptFleet) Reprompt(_ context.Context, o officers.Officer, n int, _ string) error {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	f.prompted = append(f.prompted, o.InstanceName(n))
	return nil
}

func (f *promptFleet) takePrompts() []string {
	f.pmu.Lock()
	defer f.pmu.Unlock()
	out := f.prompted
	f.prompted = nil
	sort.Strings(out)
	return out
}

// poolSpend is a PoolLLMSpent over a table of (pool tier, UTC day) -> USD,
// with a failing read per pool.
type poolSpend struct {
	mu    sync.Mutex
	usd   map[string]float64 // "<tier> <YYYY-MM-DD>"
	fail  map[string]bool    // tier
	reads []string
}

func (s *poolSpend) read(_ context.Context, p officers.Officer, day time.Time) (float64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads = append(s.reads, p.ID+"/"+p.Tier+"/"+day.Format("2006-01-02"))
	if s.fail[p.Tier] {
		return 0, errors.New("fixture: the usage store is down")
	}
	return s.usd[p.Tier+" "+day.Format("2006-01-02")], nil
}

func (s *poolSpend) set(tier, day string, usd float64) {
	s.mu.Lock()
	s.usd[tier+" "+day] = usd
	s.mu.Unlock()
}

type poolLLMRig struct {
	hq    *hqtest.Server
	clk   *clock
	fleet *promptFleet
	spend *poolSpend
	rec   *officers.Reconciler
	logs  *bytes.Buffer
}

func newPoolLLMRig(t *testing.T) *poolLLMRig {
	t.Helper()
	hq := hqtest.New(map[string]string{tierTok: tierID})
	t.Cleanup(hq.Close)
	clk := &clock{t: time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)}
	hq.Now = clk.Now
	list, err := officers.Parse(`[{"id":"`+tierID+`","hq_url":"`+hq.BaseURL()+`","idle_scale_to_zero_after":"10m",`+poolLLMTiers+`}]`,
		env(map[string]string{
			officers.TokenEnvPrefix + officers.TokenEnvSuffix(tierID):  tierTok,
			officers.LLMKeyEnvPrefix + officers.TokenEnvSuffix(tierID): llmTestKey,
		}), "muster-agent-")
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	r := &poolLLMRig{hq: hq, clk: clk, fleet: &promptFleet{poolFleet: &poolFleet{up: map[string]bool{}, kickoff: map[string]string{}}},
		spend: &poolSpend{usd: map[string]float64{}, fail: map[string]bool{}}, logs: &bytes.Buffer{}}
	rec, err := officers.NewReconciler(officers.Config{Registry: officers.NewRegistry(list), HQ: officers.NewBackends(nil), Fleet: r.fleet,
		Logger: log.New(r.logs, "", 0), Now: clk.Now, PoolLLMSpent: r.spend.read})
	if err != nil {
		t.Fatal(err)
	}
	r.rec = rec
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(r.logs.String())
		}
	})
	return r
}

func (r *poolLLMRig) check(t *testing.T) {
	t.Helper()
	if res := r.rec.Check(context.Background(), tierID, true); res.Err != nil {
		t.Fatalf("pass: %v", res.Err)
	}
}

// up marks the named instances up (idle: no claim, no prompt pending).
func (r *poolLLMRig) up(names ...string) {
	r.fleet.mu.Lock()
	defer r.fleet.mu.Unlock()
	for _, n := range names {
		r.fleet.up[n] = true
	}
}

const spentLine = "(judgement pool): its LLM budget is spent ($10.37 of $10.00, UTC day 2000-01-01); not waking it for new work until 2000-01-02T00:00:00Z; 1 item(s) held back"

// TestAPoolOverItsLLMBudgetIsNotRepromptedAndTheOtherPoolIs: both pools'
// instances are up and idle, each with one claimable item. The judgement
// pool, over its proxy budget, is not re-prompted on this pass or the next
// (past RepromptAfter); the routine pool, under its own, is re-prompted as
// before. The spent budget is logged once that UTC day, naming the pool,
// the spend, the budget and the item held back.
func TestAPoolOverItsLLMBudgetIsNotRepromptedAndTheOtherPoolIs(t *testing.T) {
	r := newPoolLLMRig(t)
	r.spend.set(officers.TierJudgement, "2000-01-01", 10.37)
	r.spend.set(officers.TierRoutine, "2000-01-01", 1.37)
	r.hq.AddTieredItem(tierID, "gpu.alert", "node-j", officers.TierJudgement)
	r.hq.AddTieredItem(tierID, "gpu.check", "node-r", officers.TierRoutine)
	r.up(judgeStem+"1", routineStem+"1")

	r.check(t)
	if got := r.fleet.takePrompts(); fmt.Sprint(got) != fmt.Sprint([]string{routineStem + "1"}) {
		t.Fatalf("re-prompted %v, want routine r1 only (judgement is over its LLM budget)", got)
	}
	r.clk.Advance(officers.RepromptAfter + time.Minute)
	r.check(t)
	if got := r.fleet.takePrompts(); fmt.Sprint(got) != fmt.Sprint([]string{routineStem + "1"}) {
		t.Fatalf("second pass re-prompted %v, want routine r1 only", got)
	}
	if n := strings.Count(r.logs.String(), spentLine); n != 1 {
		t.Fatalf("the spent-budget line was logged %d times over two passes, want once:\n%s", n, r.logs.String())
	}
	if strings.Contains(r.logs.String(), "(routine pool): its LLM budget is spent") {
		t.Fatalf("the routine pool, under its budget, was logged as spent:\n%s", r.logs.String())
	}
	if starts, _ := r.fleet.take(); len(starts) != 0 {
		t.Fatalf("started %v, want nothing (both pools were up)", starts)
	}
}

// TestAPoolOverItsLLMBudgetIsNotStartedUntilTheNextUTCDay: the judgement
// pool is down with a claimable item and its budget spent: it is not started.
// At the next UTC midnight its spend for the new day is $0, and it is.
func TestAPoolOverItsLLMBudgetIsNotStartedUntilTheNextUTCDay(t *testing.T) {
	r := newPoolLLMRig(t)
	r.spend.set(officers.TierJudgement, "2000-01-01", 10.37)
	r.hq.AddTieredItem(tierID, "gpu.alert", "node-j", officers.TierJudgement)
	r.check(t)
	if starts, _ := r.fleet.take(); len(starts) != 0 {
		t.Fatalf("started %v with the judgement pool over its LLM budget, want nothing", starts)
	}
	r.clk.Advance(15*time.Hour + time.Minute) // 00:01 UTC on the next day
	r.check(t)
	if starts, _ := r.fleet.take(); fmt.Sprint(starts) != fmt.Sprint([]string{judgeStem + "1"}) {
		t.Fatalf("on the next UTC day started %v, want judgement 1", starts)
	}
	r.spend.mu.Lock()
	reads := fmt.Sprint(r.spend.reads)
	r.spend.mu.Unlock()
	for _, want := range []string{tierID + "/judgement/2000-01-01", tierID + "/judgement/2000-01-02", tierID + "/routine/2000-01-02"} {
		if !strings.Contains(reads, want) {
			t.Errorf("spend reads %s lack %s (officer id / pool tier / the pass's UTC day)", reads, want)
		}
	}
}

// TestAPoolUnderItsLLMBudgetIsRepromptedAsBefore: $9.99 of $10 is under: the
// judgement instance is re-prompted, and nothing is logged as spent.
func TestAPoolUnderItsLLMBudgetIsRepromptedAsBefore(t *testing.T) {
	r := newPoolLLMRig(t)
	r.spend.set(officers.TierJudgement, "2000-01-01", 9.99)
	r.hq.AddTieredItem(tierID, "gpu.alert", "node-j", officers.TierJudgement)
	r.up(judgeStem + "1")
	r.check(t)
	if got := r.fleet.takePrompts(); fmt.Sprint(got) != fmt.Sprint([]string{judgeStem + "1"}) {
		t.Fatalf("re-prompted %v, want judgement 1 (under its LLM budget)", got)
	}
	if strings.Contains(r.logs.String(), "its LLM budget is spent") {
		t.Fatalf("logged as spent under budget:\n%s", r.logs.String())
	}
}

// TestAnUnreadablePoolLLMSpendHoldsThatPoolOnly: the judgement pool's spend
// read fails: it is not re-prompted (fail closed) and the failure is logged;
// the routine pool is re-prompted as before.
func TestAnUnreadablePoolLLMSpendHoldsThatPoolOnly(t *testing.T) {
	r := newPoolLLMRig(t)
	r.spend.fail[officers.TierJudgement] = true
	r.hq.AddTieredItem(tierID, "gpu.alert", "node-j", officers.TierJudgement)
	r.hq.AddTieredItem(tierID, "gpu.check", "node-r", officers.TierRoutine)
	r.up(judgeStem+"1", routineStem+"1")
	r.check(t)
	if got := r.fleet.takePrompts(); fmt.Sprint(got) != fmt.Sprint([]string{routineStem + "1"}) {
		t.Fatalf("re-prompted %v, want routine r1 only (judgement's spend is unreadable)", got)
	}
	if !strings.Contains(r.logs.String(), "(judgement pool): reading its LLM proxy spend") {
		t.Fatalf("the unreadable spend was not logged:\n%s", r.logs.String())
	}
}

// TestNothingBypassesAPoolsSpentLLMBudget: an item that bypasses the
// officer's own daily budget (its owner's, not routine) is still held back by
// a pool's spent LLM budget: the proxy refuses the pool whatever the item.
func TestNothingBypassesAPoolsSpentLLMBudget(t *testing.T) {
	o := officers.Officer{ID: "x:y", MaxInstances: 1}
	it := officers.Item{ID: "i1", Origin: officers.OriginOwner, Status: officers.StatusOpen}
	if !o.BypassesBudget(it) {
		t.Fatal("fixture: the item should bypass the officer's budget")
	}
	now := time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)
	d := officers.Decide(o, officers.Observation{Open: []officers.Item{it}, OverBudget: true}, time.Time{}, now, nil)
	if d.Claimable != 1 {
		t.Fatalf("over the officer's budget, the owner's item: claimable %d, want 1 (it bypasses)", d.Claimable)
	}
	d = officers.Decide(o, officers.Observation{Open: []officers.Item{it}, LLMOverBudget: true}, time.Time{}, now, nil)
	if d.Claimable != 0 || d.BudgetWaiting != 1 || len(d.Start) != 0 {
		t.Fatalf("over the pool's LLM budget: claimable %d waiting %d start %v, want 0, 1, none", d.Claimable, d.BudgetWaiting, d.Start)
	}
}

// ---------------------------------------------------------------------------
// max_usd_per_item, in an `llm` block (either pool's).
// ---------------------------------------------------------------------------

// TestMaxUSDPerItemParsesInEitherLLMBlockAndIsBounded: absent is no cap (0,
// an existing config unchanged); set, it is read from its own block and shown
// on the boot line; out of range is refused naming the field; an unknown key
// is still refused, the refusal listing the keys.
func TestMaxUSDPerItemParsesInEitherLLMBlockAndIsBounded(t *testing.T) {
	tiers := func(routine, judgement string) string {
		return `,"tiers":{"routine":{"model":"deepseek/deepseek-v4.1-flash-1017"},"judgement":{"model":"deepseek/deepseek-v4-pro","llm":` + judgement + `}},"llm":` + routine
	}
	list, err := officers.Parse(llmDecl(tiers(`{"daily_budget_usd":5}`, `{"daily_budget_usd":20}`)), ownKey(), "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	if r, j := list[0].LLM, list[0].Tiers.Judgement.LLM; r.MaxUSDPerItem != 0 || j.MaxUSDPerItem != 0 {
		t.Fatalf("absent max_usd_per_item: routine %v judgement %v, want 0 (no cap)", r.MaxUSDPerItem, j.MaxUSDPerItem)
	}
	if s := list[0].LLM.String(); s != "llm budget $5.00/day, 400000 tokens/item" {
		t.Fatalf("an uncapped block's boot line changed: %q", s)
	}
	list, err = officers.Parse(llmDecl(tiers(`{"daily_budget_usd":5,"max_usd_per_item":0.75}`, `{"daily_budget_usd":20,"max_usd_per_item":3}`)), ownKey(), "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	if r, j := list[0].LLM, list[0].Tiers.Judgement.LLM; r.MaxUSDPerItem != 0.75 || j.MaxUSDPerItem != 3 {
		t.Fatalf("max_usd_per_item: routine %v judgement %v, want 0.75 and 3", r.MaxUSDPerItem, j.MaxUSDPerItem)
	}
	if s := list[0].Tiers.Judgement.LLM.String(); s != "llm budget $20.00/day, 400000 tokens/item, $3.00/item" {
		t.Fatalf("the boot line = %q, want it to show the per-item USD cap", s)
	}
	for _, tc := range []struct{ name, routine, judgement, want string }{
		{"negative, judgement", `{"daily_budget_usd":5}`, `{"daily_budget_usd":20,"max_usd_per_item":-1}`, "tiers.judgement.llm.max_usd_per_item -1 is not in (0, 1000]"},
		{"over the bound, routine", `{"daily_budget_usd":5,"max_usd_per_item":1000.5}`, `{"daily_budget_usd":20}`, "llm.max_usd_per_item 1000.5 is not in (0, 1000]"},
		{"unknown key", `{"daily_budget_usd":5,"max_usd_per_itme":2}`, `{"daily_budget_usd":20}`, `"max_usd_per_item"?}`},
	} {
		_, err := officers.Parse(llmDecl(tiers(tc.routine, tc.judgement)), ownKey(), "muster-agent-")
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", tc.name, err, tc.want)
		}
	}
}

// ---------------------------------------------------------------------------
// tiers.judgement.max_attempts_per_item.
// ---------------------------------------------------------------------------

// TestMaxAttemptsPerItemIsJudgementOnlyBoundedAndHQOnly: read on the
// judgement pool (AttemptCap), 0 elsewhere; refused on the routine pool, out
// of 1..100, and on a builtin officer.
func TestMaxAttemptsPerItemIsJudgementOnlyBoundedAndHQOnly(t *testing.T) {
	list, err := parseOfficer(t, `,"tiers":{"routine":{"model":"haiku"},"judgement":{"model":"opus","max_attempts_per_item":3}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := list[0].Pool(officers.TierJudgement).AttemptCap(); got != 3 {
		t.Fatalf("judgement AttemptCap = %d, want 3", got)
	}
	if got := list[0].Pool(officers.TierRoutine).AttemptCap(); got != 0 {
		t.Fatalf("routine AttemptCap = %d, want 0", got)
	}
	list, err = parseOfficer(t, `,"tiers":{"routine":{"model":"haiku"},"judgement":{"model":"opus"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := list[0].Pool(officers.TierJudgement).AttemptCap(); got != 0 {
		t.Fatalf("absent: AttemptCap = %d, want 0 (no cap)", got)
	}
	for _, tc := range []struct{ name, judgement, routine, want string }{
		{"on the routine pool", `{"model":"opus"}`, `{"model":"haiku","max_attempts_per_item":3}`, "tiers.routine: max_attempts_per_item caps the judgement pool only"},
		{"over 100", `{"model":"opus","max_attempts_per_item":101}`, `{"model":"haiku"}`, "tiers.judgement: max_attempts_per_item 101 is not 1..100"},
		{"negative", `{"model":"opus","max_attempts_per_item":-1}`, `{"model":"haiku"}`, "tiers.judgement: max_attempts_per_item -1 is not 1..100"},
	} {
		_, err := parseOfficer(t, `,"tiers":{"routine":`+tc.routine+`,"judgement":`+tc.judgement+`}`)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want a refusal containing %q", tc.name, err, tc.want)
		}
	}
	builtin := `[{"id":"marketing:example","backend":"builtin","tiers":{"routine":{"model":"haiku"},"judgement":{"model":"opus"%s}}}]`
	if _, err := officers.Parse(fmt.Sprintf(builtin, ""), env(nil), "muster-agent-"); err != nil {
		t.Fatalf("fixture: a tiered builtin officer without the cap: %v", err)
	}
	if _, err := officers.Parse(fmt.Sprintf(builtin, `,"max_attempts_per_item":3`), env(nil), "muster-agent-"); err == nil ||
		!strings.Contains(err.Error(), "max_attempts_per_item is served for an HQ officer only") {
		t.Errorf("a builtin officer with max_attempts_per_item: err = %v, want the HQ-only refusal", err)
	}
}

// An officer whose containers run Codex shares its owner's one limit there: at it, it is not
// woken, and an unreadable spending holds it as well.
func TestAnOfficerInCodexIsNotWokenAtTheLimit(t *testing.T) {
	for name, c := range map[string]struct {
		cli   string
		spent float64
		err   error
		wake  bool
	}{
		"room left":              {"codex", 19.99, nil, true},
		"at the limit":           {"codex", 20, nil, false},
		"spending not readable":  {"codex", 0, errors.New("down"), false},
		"Claude Code, unchanged": {"claude", 999, errors.New("down"), true},
	} {
		hq := hqtest.New(map[string]string{tierTok: tierID})
		clk := &clock{t: time.Date(2000, 1, 1, 9, 0, 0, 0, time.UTC)}
		hq.Now = clk.Now
		list, err := officers.Parse(`[{"id":"`+tierID+`","hq_url":"`+hq.BaseURL()+`","agent_cli":"`+c.cli+`"}]`,
			env(map[string]string{officers.TokenEnvPrefix + officers.TokenEnvSuffix(tierID): tierTok}), "muster-agent-")
		if err != nil {
			t.Fatal(err)
		}
		hq.AddTieredItem(tierID, "gpu.alert", "node-j", "")
		fleet := &promptFleet{poolFleet: &poolFleet{up: map[string]bool{}, kickoff: map[string]string{}}}
		rec, err := officers.NewReconciler(officers.Config{Registry: officers.NewRegistry(list), HQ: officers.NewBackends(nil), Fleet: fleet,
			Logger: log.New(&bytes.Buffer{}, "", 0), Now: clk.Now,
			CodexSpent: func(context.Context, officers.Officer, time.Time) (float64, float64, error) {
				return c.spent, 20, c.err
			}})
		if err != nil {
			t.Fatal(err)
		}
		if res := rec.Check(context.Background(), tierID, true); res.Err != nil {
			t.Fatalf("%s: %v", name, res.Err)
		}
		if started, _ := fleet.take(); (len(started) > 0) != c.wake {
			woken := len(started) > 0
			t.Errorf("%s: woken %v", name, woken)
		}
		hq.Close()
	}
}
