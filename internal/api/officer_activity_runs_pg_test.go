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
	// Last run: the newest run, opened as a chat (its owner may chat with
	// it: officer_run_chat.go) — its conversation and a follow-up.
	links := regexp.MustCompile(`<a href="([^"]*)"[^>]*data-last-run-link>`).FindAllStringSubmatch(section(page, "officer-schedules", "</section>"), -1)
	if len(links) != 1 || links[0][1] != "/officers/scout:alpha?tab=chat&amp;run="+id(fired)+"#officer-chat" {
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
	if g := trig[run]; g.Kind != runNowKind || g.SubjectKey != runNowSubject || g.Origin != officers.OriginOwner || g.Schedule != "" || g.Requested {
		t.Errorf("the Run now's record: %+v", g)
	}

	// A SECOND OWNER with an officer of the SAME id. Its rows are written, and
	// every cross-owner read made, as the SYSTEM principal: row-level security
	// lets it see every owner's rows (the operator may write only its own), so
	// only ItemTriggers' owner predicate keeps each owner to its own items.
	sys := authz.System(context.Background())
	// Its id from the sequence (an explicit id would leave the sequence behind
	// it, and the next test's user insert would collide), its rows removed
	// after.
	var two int64
	if err := r.f.pool.QueryRow(sys, `INSERT INTO users (role, display_name) VALUES ('member', 'activity-runs-other') RETURNING id`).Scan(&two); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM officer_items WHERE owner_id = $1`, `DELETE FROM officer_defs WHERE owner_id = $1`,
			`DELETE FROM officer_types WHERE owner_id = $1`, `DELETE FROM users WHERE id = $1`} {
			if _, err := r.f.pool.Exec(sys, q, two); err != nil {
				t.Errorf("clean up the second owner: %s: %v", q, err)
			}
		}
	})
	if err := r.store.PutType(sys, two, builtin.Type{Key: "scout", Name: "Scout", Charter: rdCharter1}); err != nil {
		t.Fatal(err)
	}
	if err := r.store.PutDef(sys, two, builtin.Def{Officer: rdA, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	theirs, _, err := r.store.Enqueue(sys, two, builtin.NewItem{Officer: rdA, Kind: "plugin.reply", SubjectKey: "r-two"}, fire)
	if err != nil {
		t.Fatal(err)
	}
	// Positive control: the second owner's own read sees its item.
	if got, err := r.store.ItemTriggers(sys, two, rdA, []int64{theirs}); err != nil || got[theirs].SubjectKey != "r-two" {
		t.Fatalf("the second owner's own item: %+v, %v", got, err)
	}
	if got, err := r.store.ItemTriggers(sys, 1, rdA, []int64{fired, theirs}); err != nil || len(got) != 1 || got[fired].ID != fired {
		t.Errorf("owner 1 read another owner's item of the same officer id: %+v, %v", got, err)
	}
	if got, err := r.store.ItemTriggers(sys, two, rdA, []int64{fired, run, reply}); err != nil || len(got) != 0 {
		t.Errorf("the second owner read owner 1's items: %+v, %v", got, err)
	}

	// A session's enqueue (its requester recorded) with a reserved kind reads
	// as the session's work on the page, not as a reply.
	sess, _, err := r.store.Enqueue(ctx, 1, builtin.NewItem{Officer: rdA, Kind: "plugin.reply", SubjectKey: "r-from-a-session", Origin: officers.OriginOwner}, fire.Add(30*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if mine, err := r.store.SetItemRequester(ctx, 1, sess, "host-a", "session-a"); err != nil || !mine {
		t.Fatalf("record the requester: %v %v", mine, err)
	}
	if _, err := r.store.ResolveItem(ctx, 1, rdA, sess, "done", "ok", fire.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, err := r.store.ItemTriggers(ctx, 1, rdA, []int64{sess}); err != nil || !got[sess].Requested {
		t.Fatalf("the session's item is not marked requested: %+v, %v", got, err)
	}
	tl = section(r.page(t, 1, http.MethodGet, "/officers/"+rdA, nil).Body.String(), officerTimelineID, `id="officer-instances"`)
	if !regexp.MustCompile(`id="run-` + id(sess) + `" data-run="you-queued"><p [^>]*data-run-head><span [^>]*data-run-trigger>One of your sessions sent it this work</span>`).MatchString(tl) {
		t.Errorf("the session's plugin.reply is not headed as the session's work:\n%s", tl)
	}
}
