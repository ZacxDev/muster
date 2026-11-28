package builtin_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// THE OFFICER PAGE'S READS (activity.go): item events a page at a time,
// charter edits (0194's trigger), and where an officer's items came from.

// finishAt enqueues an item of kind and subject for officer A at at and
// finishes it at at+1s with summary.
func finishAt(t *testing.T, w *pgWorld, kind, subject, summary string, at time.Time) int64 {
	t.Helper()
	id, _, err := w.store.Enqueue(ctxOp(), 1, builtin.NewItem{Officer: backendtest.OfficerA, Kind: kind, SubjectKey: subject}, at)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.ResolveItem(ctxOp(), 1, backendtest.OfficerA, id, "done", summary, at.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	return id
}

// TestActivityItemsPagesNewestFirstByEvent: finished items come newest first
// at their finish, a page at a time strictly before the cursor; an item a
// schedule's fire queued names that schedule, and a look-alike of the same
// kind and subject does not; scheduledOnly reads only the schedule's.
func TestActivityItemsPagesNewestFirstByEvent(t *testing.T) {
	w := newPGWorld(t, false)
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	putSchedule(t, w, builtin.Schedule{Name: "pass", Cron: "10 9 * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-pass", SkipIfLive: true, Enabled: true}, t0)
	var ids []int64
	for i := 0; i < 5; i++ {
		ids = append(ids, finishAt(t, w, "plugin.note", fmt.Sprintf("n-%d", i), fmt.Sprintf("note %d read", i), t0.Add(time.Duration(i)*time.Minute)))
	}
	fires := fireDue(t, w, t0.Add(10*time.Minute))
	if len(fires) != 1 {
		t.Fatalf("the fire queued %v", fires)
	}
	fired := fires[0]
	if _, err := w.store.ResolveItem(ctxOp(), 1, backendtest.OfficerA, fired, "done", "the pass found nothing", t0.Add(10*time.Minute+time.Second)); err != nil {
		t.Fatal(err)
	}
	lookalike := finishAt(t, w, "scheduled.pass", "scheduled-pass", "not the schedule's", t0.Add(11*time.Minute))
	far := time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)
	both := []string{builtin.EventFinished, builtin.EventWorking}
	ids2 := func(as []builtin.ActivityItem) string {
		var out []string
		for _, a := range as {
			out = append(out, fmt.Sprintf("%s:%d:%s", a.Event, a.ID, a.Schedule))
		}
		return strings.Join(out, " ")
	}

	all, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, both, false, far, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids2(all), fmt.Sprintf("finished:%d: finished:%d:pass finished:%d:", lookalike, fired, ids[4]); got != want {
		t.Fatalf("the first page: %s, want %s", got, want)
	}
	next, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, both, false, all[2].At, 3)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids2(next), fmt.Sprintf("finished:%d: finished:%d: finished:%d:", ids[3], ids[2], ids[1]); got != want {
		t.Fatalf("the second page: %s, want %s", got, want)
	}
	only, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, both, true, far, 10)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ids2(only), fmt.Sprintf("finished:%d:pass", fired); got != want {
		t.Fatalf("scheduled only: %s, want %s", got, want)
	}
}

// TestCharterEditsAreRecordedByTheTrigger: every version change of the
// type's charter — by PutType or by SetCharter, the page's — is an edit,
// newest first; a re-put of the same text is none.
func TestCharterEditsAreRecordedByTheTrigger(t *testing.T) {
	w := newPGWorld(t, false) // triage put with no charter: no edit
	w.SetCharter("", "Version two of the charter.")
	w.SetCharter("", "Version two of the charter.") // unchanged
	if _, _, err := w.store.SetCharter(ctxOp(), 1, backendtest.OfficerA, "Version three, from the page."); err != nil {
		t.Fatal(err)
	}
	edits, err := w.store.CharterEditsOf(ctxOp(), 1, backendtest.OfficerB, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(edits) != 2 || edits[0].Version != 3 || edits[1].Version != 2 || edits[0].At.Before(edits[1].At) {
		t.Fatalf("the edits officer B reads (its type's): %+v; want versions 3 then 2", edits)
	}
	older, err := w.store.CharterEditsOf(ctxOp(), 1, backendtest.OfficerA, edits[0].At, 10)
	if err != nil || len(older) != 1 || older[0].Version != 2 {
		t.Fatalf("before the newest: %+v, %v", older, err)
	}
}

// TestTriggerGroupsCountWhereItemsCameFrom: items of the window counted by
// kind, origin, whether a schedule queued them and a Run now's subject; an
// item older than the window is not counted; items of a schedule's kind and
// subject that no fire queued — anyone's — are NOT the schedule's (the
// fires themselves: TestOnlyAScheduleFireCountsAsTheSchedules).
func TestTriggerGroupsCountWhereItemsCameFrom(t *testing.T) {
	w := newPGWorld(t, false)
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	putSchedule(t, w, builtin.Schedule{Name: "digest", Cron: "0 6 * * *", Kind: "digest", SubjectKey: "daily", SkipIfLive: false, Enabled: true}, t0)
	enqueue := func(kind, subject, origin string, at time.Time) {
		t.Helper()
		id, _, err := w.store.Enqueue(ctxOp(), 1, builtin.NewItem{Officer: backendtest.OfficerA, Kind: kind, SubjectKey: subject, Origin: origin}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.ResolveItem(ctxOp(), 1, backendtest.OfficerA, id, "done", "ok", at); err != nil {
			t.Fatal(err)
		}
	}
	enqueue("digest", "daily@2026-11-19T06:00Z", "", t0.Add(-time.Hour))
	enqueue("digest", "daily@2026-11-20T06:00Z", "", t0)
	enqueue("digest", "daily", officers.OriginOwner, t0) // an owner's, not the schedule's
	enqueue("manual.run", "run-now", officers.OriginOwner, t0)
	enqueue("manual.run", "chief-run-now", "", t0)
	enqueue("plugin.reply", "r-1", "", t0)
	enqueue("plugin.reply", "r-2", "", t0)
	enqueue("plugin.reply", "r-old", "", t0.Add(-40*24*time.Hour)) // outside the window
	groups, err := w.store.TriggerGroups(ctxOp(), 1, backendtest.OfficerA, t0.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int{}
	for _, g := range groups {
		got[fmt.Sprintf("%s|%s|%v|%s", g.Kind, g.Origin, g.Scheduled, g.RunSubject)] = g.N
	}
	want := map[string]int{
		"digest||false|":                  2, // a schedule's kind and subject, not its fire
		"digest|owner|false|":             1,
		"manual.run|owner|false|run-now":  1,
		"manual.run||false|chief-run-now": 1,
		"plugin.reply||false|":            2,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("groups: %v\nwant    %v", got, want)
	}
}

// fireDue fires officer A's schedules due at at and answers the items they
// queued.
func fireDue(t *testing.T, w *pgWorld, at time.Time) []int64 {
	t.Helper()
	fires, err := w.store.FireDue(authz.System(context.Background()), at, 100)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, f := range fires {
		if f.Item != 0 {
			ids = append(ids, f.Item)
		}
	}
	return ids
}

// scheduledCount is how many of officer A's items since since TriggerGroups
// counts as queued by a schedule.
func scheduledCount(t *testing.T, w *pgWorld, since time.Time) int {
	t.Helper()
	groups, err := w.store.TriggerGroups(ctxOp(), 1, backendtest.OfficerA, since)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, g := range groups {
		if g.Scheduled {
			n += g.N
		}
	}
	return n
}

// TestOnlyAScheduleFireCountsAsTheSchedules: an item that carries a
// schedule's kind and subject but was NOT queued by it — one a plugin or
// muster queued (no owner origin), and one the owner queued — is not counted
// as the schedule's; the schedule's own fire is, and names its schedule.
//
// 🔴 RED at d97eaa76b/7af563719 (kind+subject matching): the no-origin item
// was counted as a schedule run. (The owner-queued case was already excluded
// there by origin: an invariant guard, not regression coverage.)
func TestOnlyAScheduleFireCountsAsTheSchedules(t *testing.T) {
	w := newPGWorld(t, false)
	t0 := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	putSchedule(t, w, builtin.Schedule{Name: "digest", Cron: "0 9 * * *", Kind: "digest", SubjectKey: "daily", SkipIfLive: false, Enabled: true}, t0)
	fired := fireDue(t, w, t0.Add(time.Hour+time.Second))
	if len(fired) != 1 {
		t.Fatalf("the fire queued %v, want one item", fired)
	}
	// Look-alikes: the same kind, the subject a fire would have.
	for _, origin := range []string{"", officers.OriginOwner} {
		if _, _, err := w.store.Enqueue(ctxOp(), 1, builtin.NewItem{Officer: backendtest.OfficerA, Kind: "digest",
			SubjectKey: "daily@2026-11-21T09:00Z", Origin: origin}, t0.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, _, err := w.store.Enqueue(ctxOp(), 1, builtin.NewItem{Officer: backendtest.OfficerA, Kind: "digest",
			SubjectKey: "daily", Origin: origin}, t0.Add(2*time.Hour)); err != nil {
			t.Fatal(err)
		}
		// finish them so the next pair's subjects are free again
		dbtest.OwnerExec(t, dbtest.DSN(t), `UPDATE officer_items SET status = 'done', outcome = 'done' WHERE kind = 'digest' AND id <> $1`, fired[0])
	}
	if n := scheduledCount(t, w, t0.Add(-time.Hour)); n != 1 {
		t.Fatalf("%d items count as the schedule's; want its one fire", n)
	}
	if name, err := w.store.ScheduleOf(ctxOp(), 1, backendtest.OfficerA, fired[0]); err != nil || name != "digest" {
		t.Fatalf("the fire's schedule: %q, %v", name, err)
	}
}

// TestADeletedSchedulesFiresStillCount: a schedule deleted after it fired —
// its item still counts as a schedule run, under the schedule's name.
//
// 🔴 RED at d97eaa76b/7af563719: the match needed the schedule row, so a
// deleted schedule's fires (of any kind but scheduled.pass) stopped counting.
func TestADeletedSchedulesFiresStillCount(t *testing.T) {
	w := newPGWorld(t, false)
	t0 := time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)
	putSchedule(t, w, builtin.Schedule{Name: "nightly", Cron: "0 9 * * *", Kind: "report", SubjectKey: "nightly", SkipIfLive: true, Enabled: true}, t0)
	fired := fireDue(t, w, t0.Add(time.Hour+time.Second))
	if len(fired) != 1 {
		t.Fatalf("the fire queued %v", fired)
	}
	if err := w.store.DeleteSchedule(ctxOp(), 1, backendtest.OfficerA, "nightly"); err != nil {
		t.Fatal(err)
	}
	if n := scheduledCount(t, w, t0.Add(-time.Hour)); n != 1 {
		t.Fatalf("after the delete %d items count as a schedule's, want 1", n)
	}
	if name, err := w.store.ScheduleOf(ctxOp(), 1, backendtest.OfficerA, fired[0]); err != nil || name != "nightly" {
		t.Fatalf("the deleted schedule's fire names %q, %v", name, err)
	}
}
