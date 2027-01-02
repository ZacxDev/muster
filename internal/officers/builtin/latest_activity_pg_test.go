package builtin_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// latestCountingTracer counts the statements a pool sends on behalf of a
// context marked latestCountedKey: one LatestActivity call's, never the
// pool's own housekeeping on another context.
type latestCountingTracer struct{ n atomic.Int64 }

type latestCountedKey struct{}

func (c *latestCountingTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if ctx.Value(latestCountedKey{}) != nil {
		c.n.Add(1)
	}
	return ctx
}
func (c *latestCountingTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestLatestActivityReadsEveryRowInOneQuery (the Officers list's rows):
// LatestActivity answers, for two officers of each of two owners, each
// officer's OWN newest finished item and whether one of its items is held —
// never another owner's same-named officer's, never an older item — and it
// sends the same number of statements for one officer as for four: every row
// is one read, never a read per officer.
//
// Owner 2's rows are written, and the read is made, as the system principal
// (row-level security would hide owner 2's rows from the operator), so the
// query's own owner filter is what keeps the owners apart.
func TestLatestActivityReadsEveryRowInOneQuery(t *testing.T) {
	w := newPGWorld(t, false)
	sys := authz.System(context.Background())
	addUser2(t)
	if err := w.store.PutType(sys, 2, builtin.Type{Key: "triage", Name: "Triage"}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{backendtest.OfficerA, backendtest.OfficerB} {
		if err := w.store.PutDef(sys, 2, builtin.Def{Officer: id, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	t0 := time.Date(2001, 2, 3, 9, 0, 0, 0, time.UTC)
	finish := func(ctx context.Context, owner int64, officer, subject string, at time.Time) int64 {
		t.Helper()
		id, _, err := w.store.Enqueue(ctx, owner, builtin.NewItem{Officer: officer, Kind: "plugin.note", SubjectKey: subject}, at)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.store.ResolveItem(ctx, owner, officer, id, "done", "read "+subject, at.Add(time.Second)); err != nil {
			t.Fatal(err)
		}
		return id
	}
	finish(ctxOp(), 1, backendtest.OfficerA, "a-old", t0)
	newestA1 := finish(ctxOp(), 1, backendtest.OfficerA, "a-new", t0.Add(time.Hour))
	onlyA2 := finish(sys, 2, backendtest.OfficerA, "a-two", t0.Add(30*time.Minute))
	// Owner 1's officer B: nothing finished, one item held now.
	held := w.AddItem(backendtest.OfficerB, "plugin.note", "b-held", officers.TierJudgement, "")
	if _, err := w.Backend(backendtest.OfficerB).Claim(ctxOp(), held, "inst-1", 600, ""); err != nil {
		t.Fatal(err)
	}

	// A store over a pool that counts the statements each read sends.
	base, err := db.Connect(context.Background(), dbtest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(base.Close)
	tr := &latestCountingTracer{}
	cfg := base.Config()
	cfg.ConnConfig.Tracer = tr
	traced, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(traced.Close)
	store := builtin.NewStore(traced)
	counted := context.WithValue(sys, latestCountedKey{}, true)
	read := func(refs []builtin.OfficerRef) (map[builtin.OfficerRef]builtin.LatestRun, int64) {
		t.Helper()
		tr.n.Store(0)
		got, err := store.LatestActivity(counted, refs)
		if err != nil {
			t.Fatal(err)
		}
		return got, tr.n.Load()
	}

	refs := []builtin.OfficerRef{
		{Owner: 1, Officer: backendtest.OfficerA}, {Owner: 1, Officer: backendtest.OfficerB},
		{Owner: 2, Officer: backendtest.OfficerA}, {Owner: 2, Officer: backendtest.OfficerB},
	}
	_, one := read(refs[:1])
	got, four := read(refs)
	if one == 0 {
		t.Fatal("control: reading one officer counted no statements, so the count sees nothing")
	}
	if four != one {
		t.Errorf("reading four officers sent %d statements, one officer %d: the read is per officer, want the same for both", four, one)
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
	if none, err := store.LatestActivity(sys, nil); err != nil || len(none) != 0 {
		t.Errorf("no refs: %+v, %v", none, err)
	}
}
