package api

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestActivityRunsThroughTheStore: through the real server and store, the
// Activity tab draws each item under its run, newest first, each run's heading
// saying what woke it from what the item RECORDS (a schedule's fire writes
// schedule_name, a Run now its subject and origin, a plugin its kind); the
// Overview's Last run links to the newest run's anchor; and ItemTriggers
// answers exactly the officer's own items asked for, with when each was
// queued.
//
// 🔴 RED at origin/main: no runs, no headings, Last run linked the tab's top,
// and ItemTriggers did not exist.
func TestActivityRunsThroughTheStore(t *testing.T) {
	r := rdRig(t)
	ctx := dbtest.AsOperator(context.Background())
	sch, err := r.store.PutSchedule(ctx, 1, rdA, builtin.Schedule{Name: "morning", Cron: "0 9 * * *", Kind: "acme.daily-check", SubjectKey: "daily", SkipIfLive: true, Enabled: true},
		time.Now().Add(-26*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	fire := *sch.NextFireAt
	fires, err := r.store.FireDue(authz.System(context.Background()), fire, 10)
	if err != nil || len(fires) != 1 || fires[0].Item == 0 {
		t.Fatalf("the fire: %+v, %v", fires, err)
	}
	fired := fires[0].Item
	if _, err := r.store.ResolveItem(ctx, 1, rdA, fired, "done", "the morning check", fire.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	finish := func(kind, subject, origin string, at time.Time) int64 {
		t.Helper()
		id, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdA, Kind: kind, SubjectKey: subject, Origin: origin}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.store.ResolveItem(ctx, 1, rdA, id, "done", "ok", at.Add(time.Minute)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	reply := finish("plugin.reply", "r-1", "", fire.Add(-time.Hour))
	run := finish(runNowKind, runNowSubject, officers.OriginOwner, fire.Add(-2*time.Hour))

	page := r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String()
	tl := section(page, officerTimelineID, `id="officer-instances"`)
	var got []string
	for _, m := range regexp.MustCompile(`id="(run-[0-9]+)" data-run="([a-z-]+)"><p [^>]*data-run-head>.*?data-run-trigger>([^<]*)<`).FindAllStringSubmatch(tl, -1) {
		got = append(got, m[1]+"|"+m[2]+"|"+m[3])
	}
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	want := []string{
		"run-" + id(fired) + "|schedule|From its morning schedule",
		"run-" + id(reply) + "|replies|Someone replied to one of its posts",
		"run-" + id(run) + "|run-now|You pressed Run now",
	}
	// Its instructions' entries (the type's put, stamped by the database: the
	// newest) are runs of their own with no anchor, which this reads past.
	if len(got) < 3 || strings.Join(got[:3], " ") != strings.Join(want, " ") {
		t.Fatalf("the runs:\n got %v\nwant %v", got, want)
	}
	// Each run holds its own item's card.
	for _, n := range []int64{fired, reply, run} {
		if !regexp.MustCompile(`(?s)id="run-` + id(n) + `".*?</p><ol [^>]*data-run-entries><li [^>]*data-timeline-item="` + id(n) + `"`).MatchString(tl) {
			t.Errorf("run %d does not hold its item's card", n)
		}
	}
	// The schedule's trigger links to How it runs.
	if !strings.Contains(tl, `<a href="/officers/scout:alpha?tab=overview#officer-schedules" class="`) {
		t.Errorf("the schedule's trigger does not link to How it runs")
	}
	// Last run: the newest run, at its anchor.
	links := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-last-run-link>`).FindAllStringSubmatch(section(page, "officer-schedules", "</section>"), -1)
	if len(links) != 1 || links[0][1] != "/officers/scout:alpha?tab=activity#run-"+id(fired) {
		t.Errorf("Last run links %v, want the run of item %d", links, fired)
	}

	// ItemTriggers: the officer's own items asked for, by id; another
	// officer's item and an unknown id are left out.
	other, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdB, Kind: "plugin.reply", SubjectKey: "r-b"}, fire)
	if err != nil {
		t.Fatal(err)
	}
	trig, err := r.store.ItemTriggers(ctx, 1, rdA, []int64{fired, run, other, 987654321})
	if err != nil {
		t.Fatal(err)
	}
	if len(trig) != 2 {
		t.Fatalf("ItemTriggers answered %d items, want 2: %+v", len(trig), trig)
	}
	if f := trig[fired]; f.Schedule != "morning" || f.Kind != "acme.daily-check" || !f.CreatedAt.Equal(fire) {
		t.Errorf("the fired item's record: %+v (want schedule morning, kind acme.daily-check, queued %v)", f, fire)
	}
	if g := trig[run]; g.Kind != runNowKind || g.SubjectKey != runNowSubject || g.Origin != officers.OriginOwner || g.Schedule != "" {
		t.Errorf("the Run now's record: %+v", g)
	}
}
