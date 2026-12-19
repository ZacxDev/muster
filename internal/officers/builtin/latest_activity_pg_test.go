package builtin_test

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestLatestActivityReadsEveryRowInOneQuery (the Officers list's rows):
// LatestActivity answers, for two officers of each of two owners, each
// officer's OWN newest finished item and whether one of its items is held —
// never another owner's same-named officer's, never an older item.
func TestLatestActivityReadsEveryRowInOneQuery(t *testing.T) {
	w := newPGWorld(t, false)
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (2, 'member') ON CONFLICT DO NOTHING`)
	if err := w.store.PutType(ctxOp(), 2, builtin.Type{Key: "triage", Name: "Triage"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{backendtest.OfficerA, backendtest.OfficerB} {
		if err := w.store.PutDef(ctxOp(), 2, builtin.Def{Officer: id, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2001, 2, 3, 9, 0, 0, 0, time.UTC)
	finish := func(owner int64, officer, subject string, at time.Time) int64 {
		t.Helper()
		id, _, err := w.store.Enqueue(ctxOp(), owner, builtin.NewItem{Officer: officer, Kind: "plugin.note", SubjectKey: subject}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.ResolveItem(ctxOp(), owner, officer, id, "done", "read "+subject, at.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish(1, backendtest.OfficerA, "a-old", t0)
	newestA1 := finish(1, backendtest.OfficerA, "a-new", t0.Add(time.Hour))
	onlyA2 := finish(2, backendtest.OfficerA, "a-two", t0.Add(30*time.Minute))
	// Owner 1's officer B: nothing finished, one item held now.
	held := w.AddItem(backendtest.OfficerB, "plugin.note", "b-held", officers.TierJudgement, "")
	if _, err := w.Backend(backendtest.OfficerB).Claim(ctxOp(), held, "inst-1", 600, ""); err != nil {
		t.Fatal(err)
	}
	refs := []builtin.OfficerRef{
		{Owner: 1, Officer: backendtest.OfficerA}, {Owner: 1, Officer: backendtest.OfficerB},
		{Owner: 2, Officer: backendtest.OfficerA}, {Owner: 2, Officer: backendtest.OfficerB},
	}
	got, err := w.store.LatestActivity(ctxOp(), refs)
	if err != nil {
		t.Fatal(err)
	}
	a1 := got[refs[0]]
	if a1.Finished == nil || a1.Finished.ID != newestA1 || !a1.Finished.At.Equal(t0.Add(time.Hour+time.Second)) || a1.Finished.Event != builtin.EventFinished || a1.Working {
		t.Errorf("owner 1's A: %+v (finished %+v), want item %d finished at %s, not working", a1, a1.Finished, newestA1, t0.Add(time.Hour+time.Second))
	}
	if b1 := got[refs[1]]; b1.Finished != nil || !b1.Working {
		t.Errorf("owner 1's B: %+v, want nothing finished and working", b1)
	}
	a2 := got[refs[2]]
	if a2.Finished == nil || a2.Finished.ID != onlyA2 || a2.Working {
		t.Errorf("owner 2's A: %+v (finished %+v), want item %d, not working", a2, a2.Finished, onlyA2)
	}
	if _, ok := got[refs[3]]; ok || len(got) != 3 {
		t.Errorf("owner 2's B (no items) is in the map, or the map has %d entries, want 3: %+v", len(got), got)
	}
	if none, err := w.store.LatestActivity(ctxOp(), nil); err != nil || len(none) != 0 {
		t.Errorf("no refs: %+v, %v", none, err)
	}
}
