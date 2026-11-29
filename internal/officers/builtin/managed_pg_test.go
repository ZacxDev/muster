package builtin_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// A TYPE MANAGED IN GIT (managed.go, migration 0195), over Postgres: every
// writer of officer_types is refused a managed type's change, naming its
// source; the reconciler's put and the owner's unmark pass; marking and
// unmarking are audited; identical content keeps the version.

// The fixture's values, pairwise distinct and distinct from every constant
// the code writes.
const (
	mgSource  = "example-org/charters:officers/triage.md"
	mgSource2 = "example-org/charters:officers/triage-v2.md"
	mgCharter = "Triage the queue; label each item; never close one."
)

// managedWorld is newPGWorld with type triage reconciled to mgCharter and
// marked managed at mgSource.
func managedWorld(t *testing.T) *pgWorld {
	t.Helper()
	w := newPGWorld(t, false)
	dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM audit_log WHERE object LIKE 'officer_type:%'`)
	t.Cleanup(func() { dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM audit_log WHERE object LIKE 'officer_type:%'`) })
	got, err := w.store.ReconcileType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter}, mgSource)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Managed || got.ManagedSource != mgSource || got.ManagedBy != 1 || got.ManagedAt == nil || got.CharterVersion != 2 {
		t.Fatalf("control: the reconciler's mark: %+v", got)
	}
	return w
}

// wantManaged fails unless err is the lock's refusal naming key and mgSource.
func wantManaged(t *testing.T, what string, err error) {
	t.Helper()
	var m *builtin.ManagedError
	if !errors.As(err, &m) || !errors.Is(err, builtin.ErrManaged) || m.Key != "triage" || m.Source != mgSource {
		t.Errorf("%s: %v (%T); want the lock's refusal naming triage at %s", what, err, err, mgSource)
		return
	}
	if want := "officer type triage is managed in git at " + mgSource + "; change it there"; err.Error() != want {
		t.Errorf("%s: %q; want %q", what, err.Error(), want)
	}
}

// typeRow is owner 1's type triage as stored.
func typeRow(t *testing.T, w *pgWorld) builtin.TypeInfo {
	t.Helper()
	got, err := w.store.GetType(ctxOp(), 1, "triage")
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// TestAManagedTypeRefusesEveryWriter: each store writer of officer_types —
// PutType (a changed charter, a changed name, a changed policy), SetCharter
// (the page's Save), UpdateDeclared (a declared officer's edit, through
// putTypeTx), DeleteType, and a raw statement no Go method makes (a writer
// added later) — is refused with the lock's error naming the source, and the
// row is unchanged. A write that changes none of the locked columns (the
// charter summary's) and a put of identical content are not refused.
func TestAManagedTypeRefusesEveryWriter(t *testing.T) {
	w := managedWorld(t)
	before := typeRow(t, w)
	pool := w.store.Pool()
	for _, c := range []struct {
		what  string
		write func() error
	}{
		{"PutType, a changed charter", func() error {
			return w.store.PutType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: "A hand edit."})
		}},
		{"PutTypeReturning, a changed charter", func() error {
			_, err := w.store.PutTypeReturning(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: "A hand edit."})
			return err
		}},
		{"PutType, a changed name", func() error {
			return w.store.PutType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Renamed by hand", Charter: mgCharter})
		}},
		{"PutType, a changed policy", func() error {
			return w.store.PutType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter, Policy: json.RawMessage(`{"daily_budget_usd":9}`)})
		}},
		{"SetCharter (the page's Save)", func() error {
			_, _, err := w.store.SetCharter(ctxOp(), 1, backendtest.OfficerA, "A hand edit.")
			return err
		}},
		{"DeleteType", func() error { return w.store.DeleteType(ctxOp(), 1, "triage") }},
		{"a raw UPDATE of the charter (a writer added later)", func() error {
			_, err := pool.Exec(ctxOp(), `UPDATE officer_types SET charter = 'raw', charter_version = charter_version + 1 WHERE owner_id = 1 AND key = 'triage'`)
			return builtin.Classify(err)
		}},
		{"a raw UPDATE of charter_version alone", func() error {
			_, err := pool.Exec(ctxOp(), `UPDATE officer_types SET charter_version = charter_version + 1 WHERE owner_id = 1 AND key = 'triage'`)
			return builtin.Classify(err)
		}},
		{"a raw UPDATE of the key", func() error {
			_, err := pool.Exec(ctxOp(), `UPDATE officer_types SET key = 'triage-moved' WHERE owner_id = 1 AND key = 'triage'`)
			return builtin.Classify(err)
		}},
		{"a raw DELETE", func() error {
			_, err := pool.Exec(ctxOp(), `DELETE FROM officer_types WHERE owner_id = 1 AND key = 'triage'`)
			return builtin.Classify(err)
		}},
	} {
		wantManaged(t, c.what, c.write())
	}
	after := typeRow(t, w)
	if after.Charter != mgCharter || after.Name != "Triage" || after.CharterVersion != before.CharterVersion || string(after.Policy) != string(before.Policy) {
		t.Fatalf("a refused write changed the type: %+v", after)
	}
	// Not refused: identical content, and the summary's own columns.
	if err := w.store.PutType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter}); err != nil {
		t.Fatalf("an identical put of a managed type: %v", err)
	}
	if _, err := w.store.RecordCharterSummary(ctxOp(), 1, "triage", before.CharterVersion, "It triages.", time.Now()); err != nil {
		t.Fatalf("the summary's write on a managed type: %v", err)
	}
	if got := typeRow(t, w); got.CharterVersion != before.CharterVersion {
		t.Fatalf("an identical put moved the version %d -> %d", before.CharterVersion, got.CharterVersion)
	}
}

// TestMarkingIsTheReconcilersOnly: a statement that marks, re-points or
// unmarks a type without the unlock — an UPDATE of managed_source, an
// INSERT of a type already marked — is refused ErrManageRefused, whether the
// type is managed or not.
func TestMarkingIsTheReconcilersOnly(t *testing.T) {
	w := managedWorld(t)
	pool := w.store.Pool()
	if err := w.store.PutType(ctxOp(), 1, builtin.Type{Key: "plain", Name: "Plain", Charter: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ what, sql string }{
		{"mark an unmanaged type", `UPDATE officer_types SET managed_source = 'elsewhere', managed_at = now(), managed_by = 1 WHERE owner_id = 1 AND key = 'plain'`},
		{"re-point a managed type", `UPDATE officer_types SET managed_source = 'elsewhere' WHERE owner_id = 1 AND key = 'triage'`},
		{"unmark a managed type", `UPDATE officer_types SET managed_source = NULL, managed_at = NULL, managed_by = NULL WHERE owner_id = 1 AND key = 'triage'`},
		{"insert a type marked managed", `INSERT INTO officer_types (owner_id, key, managed_source, managed_at, managed_by) VALUES (1, 'born-managed', 'elsewhere', now(), 1)`},
	} {
		_, err := pool.Exec(ctxOp(), c.sql)
		if err = builtin.Classify(err); !errors.Is(err, builtin.ErrManageRefused) {
			t.Errorf("%s: %v; want ErrManageRefused", c.what, err)
		}
	}
	if got := typeRow(t, w); got.ManagedSource != mgSource {
		t.Fatalf("a refused mark moved the source to %q", got.ManagedSource)
	}
}

// TestAManagedTypeOutlivesItsDeclaredOfficer: deleting the DB-declared
// officer whose own type is managed deletes the officer and KEEPS the type
// (its reconciler's); a declared officer's edit of a managed type is refused.
// CONTROL: the same delete with the type unmanaged removes it.
func TestAManagedTypeOutlivesItsDeclaredOfficer(t *testing.T) {
	w := managedWorld(t)
	ctx := ctxOp()
	decl := builtin.DeclaredWrite{TypeName: "Lock", Charter: "Own charter.", Enabled: true,
		Fields: officers.Declaration{ID: "lock:main", Owner: 1, Runtime: officers.RuntimePod}}
	for _, slug := range []string{"lock-main", "lock-other"} {
		decl.Fields.ID = strings.Replace(slug, "-", ":", 1)
		if _, err := w.store.CreateDeclared(ctx, 1, decl, []string{slug}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.store.ReconcileType(ctx, 1, builtin.Type{Key: "lock-main", Name: "Lock", Charter: "Own charter."}, mgSource); err != nil {
		t.Fatal(err)
	}
	decl.Fields.ID = "lock:main"
	decl.Charter = "A hand edit."
	_, err := w.store.UpdateDeclared(ctx, 1, "lock:main", decl)
	var m *builtin.ManagedError
	if !errors.As(err, &m) || m.Key != "lock-main" || m.Source != mgSource {
		t.Fatalf("UpdateDeclared of a managed type: %v; want the lock's refusal", err)
	}
	for _, id := range []string{"lock:main", "lock:other"} {
		if _, err := w.store.DeleteDeclared(ctx, 1, id); err != nil {
			t.Fatalf("DeleteDeclared %s: %v", id, err)
		}
	}
	if got, err := w.store.GetType(ctx, 1, "lock-main"); err != nil || !got.Managed {
		t.Fatalf("the managed type after its officer's delete: %+v, %v; want it kept", got, err)
	}
	if _, err := w.store.GetType(ctx, 1, "lock-other"); !errors.Is(err, builtin.ErrNotFound) {
		t.Fatalf("CONTROL: the unmanaged type after its officer's delete: %v; want it gone", err)
	}
}

// TestTheReconcilerWritesAManagedType (the positive controls): the
// reconciler's put changes a managed type (version up by one on a changed
// charter, kept on identical content, kept on a change of name only); an
// unmanaged type stays writable by PutType; after UnmanageType an ordinary
// put lands.
func TestTheReconcilerWritesAManagedType(t *testing.T) {
	w := managedWorld(t)
	ctx := ctxOp()
	v := typeRow(t, w).CharterVersion
	got, err := w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter + " Also tag it."}, "")
	if err != nil || got.CharterVersion != v+1 || !got.Managed || got.ManagedSource != mgSource {
		t.Fatalf("the reconciler's changed charter: %+v, %v; want version %d, still managed", got, err, v+1)
	}
	got, err = w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter + " Also tag it."}, mgSource)
	if err != nil || got.CharterVersion != v+1 {
		t.Fatalf("the reconciler's identical put: %+v, %v; want version %d kept", got, err, v+1)
	}
	got, err = w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Name: "Triage (git)", Charter: mgCharter + " Also tag it."}, "")
	if err != nil || got.CharterVersion != v+1 || got.Name != "Triage (git)" {
		t.Fatalf("the reconciler's rename: %+v, %v", got, err)
	}
	if _, err := w.store.PutTypeReturning(ctx, 1, builtin.Type{Key: "plain", Name: "Plain", Charter: "one"}); err != nil {
		t.Fatalf("an unmanaged type's first put: %v", err)
	}
	if p, err := w.store.PutTypeReturning(ctx, 1, builtin.Type{Key: "plain", Name: "Plain", Charter: "two"}); err != nil || p.CharterVersion != 2 || p.Managed {
		t.Fatalf("an unmanaged type's change: %+v, %v", p, err)
	}
	if got, err := w.store.UnmanageType(ctx, 1, "triage"); err != nil || got.Managed || got.ManagedSource != "" || got.ManagedAt != nil {
		t.Fatalf("UnmanageType: %+v, %v", got, err)
	}
	if got, err := w.store.PutTypeReturning(ctx, 1, builtin.Type{Key: "triage", Name: "Triage", Charter: "Edited by hand."}); err != nil || got.Charter != "Edited by hand." {
		t.Fatalf("an ordinary put after the unmark: %+v, %v", got, err)
	}
	if _, err := w.store.UnmanageType(ctx, 1, "no-such-type"); !errors.Is(err, builtin.ErrNotFound) {
		t.Fatalf("UnmanageType of a missing type: %v; want ErrNotFound", err)
	}
	if _, err := w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Charter: "x"}, "  "); !errors.Is(err, builtin.ErrInvalid) {
		t.Fatalf("a blank managed_source: %v; want ErrInvalid", err)
	}
}

// auditRow is one audit_log row of a type's managed state.
type auditRow struct {
	UserID int64
	Action string
	Detail map[string]any
}

func managedAudit(t *testing.T, w *pgWorld) []auditRow {
	t.Helper()
	rows, err := w.store.Pool().Query(dbtest.AsOperator(context.Background()),
		`SELECT coalesce(user_id, 0), action, detail FROM audit_log WHERE object = 'officer_type:triage' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []auditRow
	for rows.Next() {
		var r auditRow
		if err := rows.Scan(&r.UserID, &r.Action, &r.Detail); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// TestMarkingAndUnmarkingAreAudited: the mark is one officer.type.manage row
// naming the source and the acting user; a put at the same source records
// nothing; re-pointing records the new and previous source; the unmark is one
// officer.type.unmanage row naming the source it was managed at; an unmark of
// an unmanaged type records nothing.
func TestMarkingAndUnmarkingAreAudited(t *testing.T) {
	w := managedWorld(t)
	ctx := ctxOp()
	if _, err := w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter}, mgSource); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.ReconcileType(ctx, 1, builtin.Type{Key: "triage", Name: "Triage", Charter: mgCharter}, mgSource2); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.UnmanageType(ctx, 1, "triage"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.store.UnmanageType(ctx, 1, "triage"); err != nil {
		t.Fatal(err)
	}
	got := managedAudit(t, w)
	want := []struct {
		action string
		detail map[string]any
	}{
		{builtin.AuditTypeManage, map[string]any{"key": "triage", "owner": float64(1), "source": mgSource}},
		{builtin.AuditTypeManage, map[string]any{"key": "triage", "owner": float64(1), "source": mgSource2, "previous_source": mgSource}},
		{builtin.AuditTypeUnmanage, map[string]any{"key": "triage", "owner": float64(1), "source": mgSource2}},
	}
	if len(got) != len(want) {
		t.Fatalf("audit rows: %+v; want %d", got, len(want))
	}
	for i, wnt := range want {
		g := got[i]
		gb, _ := json.Marshal(g.Detail)
		wb, _ := json.Marshal(wnt.detail)
		if g.Action != wnt.action || g.UserID != 1 || string(gb) != string(wb) {
			t.Errorf("audit row %d: %s by %d %s; want %s by 1 %s", i, g.Action, g.UserID, gb, wnt.action, wb)
		}
	}
	if builtin.AuditTypeManage != "officer.type.manage" || builtin.AuditTypeUnmanage != "officer.type.unmanage" {
		t.Errorf("the audit actions are %q and %q", builtin.AuditTypeManage, builtin.AuditTypeUnmanage)
	}
}

// TestTheCharterSHA256IsTheFilesBytes: ListTypes and GetType carry the
// charter's sha256 — the sha256 of exactly the bytes the CLI sends from a
// charter file (multi-byte text included) — and the managed state, and the
// list carries no charter or policy.
func TestTheCharterSHA256IsTheFilesBytes(t *testing.T) {
	w := managedWorld(t)
	file := "Triage — étiquettes, 漢字.\nLine two.\n"
	if _, err := w.store.ReconcileType(ctxOp(), 1, builtin.Type{Key: "triage", Name: "Triage", Charter: file, Policy: json.RawMessage(`{"daily_budget_usd":3}`)}, ""); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(file))
	want := hex.EncodeToString(sum[:])
	got := typeRow(t, w)
	if got.CharterSHA256 != want {
		t.Fatalf("GetType's charter_sha256 = %s; want %s", got.CharterSHA256, want)
	}
	list, err := w.store.ListTypes(ctxOp(), 1)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListTypes: %+v, %v", list, err)
	}
	l := list[0]
	if l.CharterSHA256 != want || !l.Managed || l.ManagedSource != mgSource || l.Charter != "" || l.Policy != nil || l.CharterVersion != got.CharterVersion {
		t.Fatalf("ListTypes' row: %+v; want the sha, managed at %s, no charter or policy", l, mgSource)
	}
	raw, _ := json.Marshal(l)
	for _, key := range []string{`"managed":true`, `"managed_source":"` + mgSource + `"`, `"charter_sha256":"` + want + `"`} {
		if !strings.Contains(string(raw), key) {
			t.Errorf("the list's JSON lacks %s: %s", key, raw)
		}
	}
	if strings.Contains(string(raw), `"charter":`) {
		t.Errorf("the list's JSON carries a charter: %s", raw)
	}
}
