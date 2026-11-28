package builtin_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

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
// at their finish, a page at a time strictly before the cursor; a schedule's
// item is ALSO a "fired" event at its creation; the event filter reads only
// what it names.
func TestActivityItemsPagesNewestFirstByEvent(t *testing.T) {
	w := newPGWorld(t, false)
	t0 := time.Date(2026, 11, 20, 9, 0, 0, 0, time.UTC)
	putSchedule(t, w, builtin.Schedule{Name: "pass", Cron: "0 9 * * *", Kind: "scheduled.pass", SubjectKey: "scheduled-pass", SkipIfLive: true, Enabled: true}, t0)
	var ids []int64
	for i := 0; i < 5; i++ {
		ids = append(ids, finishAt(t, w, "plugin.note", fmt.Sprintf("n-%d", i), fmt.Sprintf("note %d read", i), t0.Add(time.Duration(i)*time.Minute)))
	}
	fired := finishAt(t, w, "scheduled.pass", "scheduled-pass", "the pass found nothing", t0.Add(10*time.Minute))

	all, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, []string{builtin.EventFinished, builtin.EventFired}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), 3)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, a := range all {
		got = append(got, fmt.Sprintf("%s:%d", a.Event, a.ID))
	}
	want := []string{fmt.Sprintf("finished:%d", fired), fmt.Sprintf("fired:%d", fired), fmt.Sprintf("finished:%d", ids[4])}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the first page: %v, want %v", got, want)
	}
	if !all[1].Scheduled || all[1].Schedule != "pass" || all[2].Scheduled {
		t.Fatalf("the schedule's item is not marked as the schedule's, or another is: %+v", all)
	}
	// The next page: strictly before the last one shown.
	next, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, []string{builtin.EventFinished, builtin.EventFired}, all[2].At, 3)
	if err != nil {
		t.Fatal(err)
	}
	got = got[:0]
	for _, a := range next {
		got = append(got, fmt.Sprintf("%s:%d", a.Event, a.ID))
	}
	want = []string{fmt.Sprintf("finished:%d", ids[3]), fmt.Sprintf("finished:%d", ids[2]), fmt.Sprintf("finished:%d", ids[1])}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("the second page: %v, want %v", got, want)
	}
	// Fired only.
	only, err := w.store.ActivityItems(ctxOp(), 1, backendtest.OfficerA, []string{builtin.EventFired}, time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC), 10)
	if err != nil || len(only) != 1 || only[0].ID != fired || !only[0].At.Equal(t0.Add(10*time.Minute)) {
		t.Fatalf("fired only: %+v, %v", only, err)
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
// item older than the window is not counted; an owner's item of a
// schedule's kind and subject is NOT the schedule's.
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
		"digest||true|":                   2,
		"digest|owner|false|":             1,
		"manual.run|owner|false|run-now":  1,
		"manual.run||false|chief-run-now": 1,
		"plugin.reply||false|":            2,
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("groups: %v\nwant    %v", got, want)
	}
}
