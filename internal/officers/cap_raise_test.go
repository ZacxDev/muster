package officers_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
)

// THE OWNER'S RAISE OF A DAILY BUDGET FOR ONE UTC DAY, AND THE LIMIT SET ON
// ITS PAGE, as the wake loop reads them (Officer.DailyBudget;
// Reconciler.observe through Backends' DailyCapToday).

// raisingHQ is budgetHQ that also answers what its owner stored over the
// declared budget (dailyCapReader): today's raise, and the page's limit.
type raisingHQ struct {
	*budgetHQ
	mu       sync.Mutex
	raised   map[string]float64 // by UTC day
	limit    *float64
	raiseErr error
}

func (h *raisingHQ) DailyCapToday(_ context.Context, _ officers.Officer, now time.Time) (officers.DailyCap, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return officers.DailyCap{Limit: h.limit, Raise: h.raised[now.UTC().Format("2006-01-02")]}, h.raiseErr
}

func (h *raisingHQ) setLimit(v *float64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.limit = v
}

func (h *raisingHQ) set(day time.Time, usd float64, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.raised[day.UTC().Format("2006-01-02")] = usd
	h.raiseErr = err
}

// TestARaiseIsOnlyEverARaise pins DailyBudget's raise rule with values the
// declared budget cannot equal: a raise above it is the day's budget; one at
// or below it changes nothing; an officer with no budget is never given one.
func TestARaiseIsOnlyEverARaise(t *testing.T) {
	o := parseBudgetOfficer(t, budgetDecl) // $10
	for _, c := range []struct {
		usd, want float64
	}{{23.5, 23.5}, {10, 10}, {7, 10}, {0, 10}} {
		if got := o.DailyBudget(officers.DailyCap{Raise: c.usd}); got != c.want {
			t.Errorf("$10 budget raised to $%v: $%v, want $%v", c.usd, got, c.want)
		}
	}
	none := o
	none.Budget.DeclaredUSD = 0
	if got := none.DailyBudget(officers.DailyCap{Raise: 23.5}); got != 0 {
		t.Errorf("an officer with no budget, raised to $23.5: $%v, want 0 (no budget given)", got)
	}
}

// TestThePageLimitTakesPrecedence pins DailyBudget's limit rule with values
// the declared $10 cannot equal: a limit set on the page is the cap, lower or
// higher; 0 is no cap; a raise lifts the page's limit, never lowers it; and
// one raise's worth is the page's limit (RaiseStep). nil is the declared one.
func TestThePageLimitTakesPrecedence(t *testing.T) {
	o := parseBudgetOfficer(t, budgetDecl) // $10
	f := func(v float64) *float64 { return &v }
	for _, c := range []struct {
		cap        officers.DailyCap
		want, step float64
	}{
		{officers.DailyCap{}, 10, 10},
		{officers.DailyCap{Limit: f(4.25)}, 4.25, 4.25},
		{officers.DailyCap{Limit: f(31.5)}, 31.5, 31.5},
		{officers.DailyCap{Limit: f(0)}, 0, 0},
		{officers.DailyCap{Limit: f(0), Raise: 17}, 0, 0},
		{officers.DailyCap{Limit: f(4.25), Raise: 8.5}, 8.5, 4.25},
		{officers.DailyCap{Limit: f(4.25), Raise: 3}, 4.25, 4.25},
	} {
		if got := o.DailyBudget(c.cap); got != c.want {
			t.Errorf("DailyBudget(%+v) = %v, want %v", c.cap, got, c.want)
		}
		if got := o.RaiseStep(c.cap); got != c.step {
			t.Errorf("RaiseStep(%+v) = %v, want %v", c.cap, got, c.step)
		}
	}
	if o.OverBudget(officers.DailyCap{Limit: f(4.25)}, 4.3) != true || o.OverBudget(officers.DailyCap{Limit: f(0)}, 1e6) != false {
		t.Error("OverBudget does not read the page's limit")
	}
}

// TestTheWakeLoopHoldsAnOfficerToItsPageLimit: $7.30 of the declared $10
// wakes it for a plugin's item (control); with a $5.25 limit set on its page
// the next pass holds it, and the alert names $5.25; an unreadable limit
// holds it too (fail closed: a lower limit may be in it).
func TestTheWakeLoopHoldsAnOfficerToItsPageLimit(t *testing.T) {
	o := parseBudgetOfficer(t, budgetDecl)
	hq := &raisingHQ{budgetHQ: &budgetHQ{spent: map[string]float64{}}, raised: map[string]float64{}}
	clk := &clock{t: time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)}
	fleet := newFleet()
	var alerts []officers.BudgetAlert
	rec, err := officers.NewReconciler(officers.Config{Registry: officers.NewRegistry([]officers.Officer{o}), HQ: hq, Fleet: fleet,
		Logger: log.New(&bytes.Buffer{}, "", 0), Now: clk.Now, BudgetAlert: func(_ officers.Officer, a officers.BudgetAlert) { alerts = append(alerts, a) }})
	if err != nil {
		t.Fatal(err)
	}
	check := func() officers.Decision {
		t.Helper()
		res := rec.Check(context.Background(), budgetID, true)
		if res.Err != nil {
			t.Fatalf("pass: %v", res.Err)
		}
		return res.Decision
	}
	hq.setSpent(clk.Now(), 7.30)
	hq.add("1", "plugin.reply", "")
	if d := check(); len(d.Start) != 1 {
		t.Fatalf("control: $7.30 of the declared $10 did not wake it: %+v", d)
	}
	fleet.Stop(context.Background(), officers.Officer{}, 1)
	limit := 5.25
	hq.setLimit(&limit)
	clk.Advance(time.Minute)
	if d := check(); len(d.Start) != 0 || d.BudgetWaiting != 1 {
		t.Fatalf("with a $5.25 limit set on its page, $7.30 woke it: %+v", d)
	}
	if len(alerts) != 1 || alerts[0].Budget != 5.25 {
		t.Fatalf("the alert: %+v, want one naming the page's $5.25", alerts)
	}
	hq.setLimit(nil)
	hq.set(clk.Now(), 0, errors.New("fixture: the cap read failed"))
	clk.Advance(time.Minute)
	if d := check(); len(d.Start) != 0 || d.BudgetWaiting != 1 {
		t.Fatalf("an unreadable stored cap woke it: %+v (want held, fail closed)", d)
	}
}

// TestTheWakeLoopWakesARaisedOfficerOnItsDayOnly: $12 of $10 holds a plugin's
// item back; with the owner's raise to $20 for that day the next pass wakes
// the officer for it; an unreadable raise holds it to the declared $10 (fail
// closed); the next UTC day, $12 holds it again — the raise was the day
// before's. The alert names the budget the pass held it to.
func TestTheWakeLoopWakesARaisedOfficerOnItsDayOnly(t *testing.T) {
	o := parseBudgetOfficer(t, budgetDecl)
	hq := &raisingHQ{budgetHQ: &budgetHQ{spent: map[string]float64{}}, raised: map[string]float64{}}
	clk := &clock{t: time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)}
	fleet := newFleet()
	logs := &bytes.Buffer{}
	var alerts []officers.BudgetAlert
	rec, err := officers.NewReconciler(officers.Config{Registry: officers.NewRegistry([]officers.Officer{o}), HQ: hq, Fleet: fleet,
		Logger: log.New(logs, "", 0), Now: clk.Now, BudgetAlert: func(_ officers.Officer, a officers.BudgetAlert) { alerts = append(alerts, a) }})
	if err != nil {
		t.Fatal(err)
	}
	check := func() officers.Decision {
		t.Helper()
		res := rec.Check(context.Background(), budgetID, true)
		if res.Err != nil {
			t.Fatalf("pass: %v", res.Err)
		}
		return res.Decision
	}
	day1 := clk.Now()
	hq.setSpent(day1, 12)
	hq.add("1", "plugin.reply", "")
	if d := check(); len(d.Start) != 0 || d.BudgetWaiting != 1 {
		t.Fatalf("control: $12 of $10 woke it: %+v", d)
	}
	if len(alerts) != 1 || alerts[0].Budget != 10 {
		t.Fatalf("the first alert: %+v, want one naming the $10 budget", alerts)
	}

	hq.set(day1, 20, errors.New("fixture: the raise read failed"))
	clk.Advance(time.Minute)
	if d := check(); len(d.Start) != 0 || d.BudgetWaiting != 1 {
		t.Fatalf("an unreadable raise woke it: %+v (want held, fail closed)", d)
	}
	if !strings.Contains(logs.String(), "reading its daily limit and today's raise") {
		t.Fatalf("an unreadable raise was not logged:\n%s", logs)
	}

	hq.set(day1, 20, nil)
	clk.Advance(time.Minute)
	if d := check(); len(d.Start) != 1 || d.Claimable != 1 || d.BudgetWaiting != 0 {
		t.Fatalf("raised to $20 at $12, the pass did not wake it for the item: %+v", d)
	}

	fleet.Stop(context.Background(), officers.Officer{}, 1)
	clk.Advance(24 * time.Hour) // the next UTC day; the raise was day1's
	hq.setSpent(clk.Now(), 12)
	if d := check(); len(d.Start) != 0 || d.BudgetWaiting != 1 {
		t.Fatalf("the next UTC day at $12, it was woken: %+v (the $10 budget is back)", d)
	}
	// Between them, the unreadable read was told once (fail closed), naming
	// the declared $10.
	if n := len(alerts); n != 3 || !alerts[1].Unreadable || alerts[1].Budget != 10 || alerts[2].Budget != 10 || alerts[2].Unreadable {
		t.Fatalf("the alerts: %+v, want the unreadable one, then the next day's naming $10", alerts)
	}
}

// TestAnUnreadableLimitDoesNotHoldAnOfficerWithNoBudget: an officer declared
// with no budget (0), whose stored limit and raise cannot be read, is still
// woken for a plugin's item, and nobody is told its spend is unreadable — the
// read failing says nothing about a budget that was never declared. Control:
// the same failure on the declared $10 officer holds it (fail closed).
func TestAnUnreadableLimitDoesNotHoldAnOfficerWithNoBudget(t *testing.T) {
	for _, c := range []struct {
		name     string
		declared float64
		held     bool
	}{{"no budget", 0, false}, {"control: declared $10", 10, true}} {
		t.Run(c.name, func(t *testing.T) {
			o := parseBudgetOfficer(t, budgetDecl)
			o.Budget.DeclaredUSD = c.declared
			hq := &raisingHQ{budgetHQ: &budgetHQ{spent: map[string]float64{}}, raised: map[string]float64{}}
			clk := &clock{t: time.Date(2000, 3, 4, 12, 0, 0, 0, time.UTC)}
			var alerts []officers.BudgetAlert
			rec, err := officers.NewReconciler(officers.Config{Registry: officers.NewRegistry([]officers.Officer{o}), HQ: hq, Fleet: newFleet(),
				Logger: log.New(&bytes.Buffer{}, "", 0), Now: clk.Now, BudgetAlert: func(_ officers.Officer, a officers.BudgetAlert) { alerts = append(alerts, a) }})
			if err != nil {
				t.Fatal(err)
			}
			hq.setSpent(clk.Now(), 3.10)
			hq.add("1", "plugin.reply", "")
			hq.set(clk.Now(), 0, errors.New("fixture: the cap read failed"))
			res := rec.Check(context.Background(), budgetID, true)
			if res.Err != nil {
				t.Fatalf("pass: %v", res.Err)
			}
			d := res.Decision
			if c.held {
				if len(d.Start) != 0 || d.BudgetWaiting != 1 || len(alerts) != 1 || !alerts[0].Unreadable || alerts[0].Budget != 10 {
					t.Fatalf("declared $10, an unreadable cap: %+v, alerts %+v (want held, one unreadable alert naming $10)", d, alerts)
				}
				return
			}
			if len(d.Start) != 1 || d.BudgetWaiting != 0 || len(alerts) != 0 {
				t.Fatalf("no budget, an unreadable cap held it: %+v, alerts %+v (want woken, no alert)", d, alerts)
			}
		})
	}
}
