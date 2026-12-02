package api

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/cronspec"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// HOW IT RUNS GROUPS THE SCHEDULES THAT SHARE A TIME AND SAYS WHAT EACH DOES
// (officer_how_it_runs.go): two posting passes at 17:30 (to Facebook and to
// Instagram) used to be two rows reading the same "Every day at 17:30 UTC" —
// duplicates to the eye. They are ONE time line naming each, and a schedule at
// another time is its own line.
func TestHowItRunsGroupsSameTimeSchedulesAndNamesEach(t *testing.T) {
	r := rdRig(t)
	ctx := authz.System(context.Background())
	now := time.Now()
	for _, sc := range []builtin.Schedule{
		{Name: "pass-facebook", Cron: "30 17 * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-pass-facebook", SkipIfLive: true, Enabled: true},
		{Name: "pass-instagram", Cron: "30 17 * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-pass-instagram", SkipIfLive: true, Enabled: true},
		{Name: "weekly-digest", Cron: "0 9 * * 1", Kind: "scheduled.pass", SubjectKey: "scheduled-weekly-digest", SkipIfLive: true, Enabled: true},
	} {
		if _, err := r.store.PutSchedule(ctx, 1, rdA, sc, now); err != nil {
			t.Fatal(err)
		}
	}
	page := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	sec := regexp.MustCompile(`(?s)<section [^>]*id="officer-schedules".*?</section>`).FindString(page)
	if sec == "" {
		t.Fatalf("no How it runs section:\n%.3000s", page)
	}
	evening, monday := cronspec.Describe("30 17 * * *"), cronspec.Describe("0 9 * * 1")
	if n := strings.Count(sec, evening); n != 1 {
		t.Errorf("%q is drawn %d times; want once, over both 17:30 schedules:\n%s", evening, n, sec)
	}
	groups := regexp.MustCompile(`(?s)<li [^>]*data-schedule-time="([^"]*)".*?</ul></li>`).FindAllStringSubmatch(sec, -1)
	if len(groups) != 2 {
		t.Fatalf("%d time lines, want 2 (17:30 daily, Monday 09:00):\n%s", len(groups), sec)
	}
	var at1730 string
	for _, g := range groups {
		if g[1] == "30 17 * * *" {
			at1730 = g[0]
		}
	}
	for _, want := range []string{`data-schedule="pass-facebook"`, `data-schedule="pass-instagram"`, "Posts to Facebook", "Posts to Instagram"} {
		if !strings.Contains(at1730, want) {
			t.Errorf("the 17:30 line lacks %q:\n%s", want, at1730)
		}
	}
	if strings.Contains(at1730, "weekly-digest") || !strings.Contains(sec, monday) {
		t.Errorf("the Monday schedule is not its own line:\n%s", sec)
	}
}
