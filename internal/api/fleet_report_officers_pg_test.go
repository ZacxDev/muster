package api

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestTheReportTiesAnOfficersSessionToItsDeclarationAndItsItems: the
// collector's seam, through the real server against a real Postgres. An
// officer instance's agent (named as its declared built-in officer's, of the
// officer's owner) with focus activity in the window is reported with its
// officer's project (and no `repository`: it has no checkout), by the
// chief's tool and by the owner's read; the owner's read adds the item THIS
// instance holds (not the one its sibling holds) and the officer's newest
// finished item, read from officer_items. Invented placeholder names.
func TestTheReportTiesAnOfficersSessionToItsDeclarationAndItsItems(t *testing.T) {
	f := newFleetReportFixture(t)
	sfx := strconv.FormatInt(time.Now().UnixNano(), 36)
	// The type key (the id's part before the colon) is per test run: an
	// officer_defs row needs its owner's officer_types row of that key
	// (officer_defs_type_fkey), and a shared key would rewrite another test's.
	o := officers.Officer{ID: "inbox-" + sfx + ":quibble", Owner: f.owner, MaxInstances: 2,
		Backend: officers.BackendBuiltin}
	f.srv.officerRT = &officerRuntime{reg: officers.NewRegistry([]officers.Officer{o})}
	store := builtin.NewStore(f.pool)
	f.srv.EnableOfficerStore(store)
	me := f.newAgent(t, f.owner, o.InstanceName(1), "officer "+o.ID+" #1", "frofc-tok-"+sfx)
	f.set(t, f.asOwner, focus.AgentSubject(me.ID), "Inbox Quibble Queue Work")

	sys := authz.System(t.Context())
	t.Cleanup(func() {
		ctx := authz.System(context.Background())
		_, _ = f.pool.Exec(ctx, `DELETE FROM officer_items WHERE officer = $1`, o.ID)
		_, _ = f.pool.Exec(ctx, `DELETE FROM officer_defs WHERE officer = $1`, o.ID)
		_, _ = f.pool.Exec(ctx, `DELETE FROM officer_types WHERE owner_id = $1 AND key = $2`, f.owner, o.Type())
	})
	if err := store.PutType(sys, f.owner, builtin.Type{Key: o.Type(), Name: "Example", Charter: "neutral fixture charter"}); err != nil {
		t.Fatal(err)
	}
	if err := store.PutDef(sys, f.owner, builtin.Def{Officer: o.ID, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC().Truncate(time.Second)
	ago := func(m int) time.Time { return base.Add(-time.Duration(m) * time.Minute) }
	for _, it := range []struct {
		kind, status, by string
		claimed, updated time.Time
		headline         string
	}{
		{"quibble.mine", "claimed", me.Name, ago(20), ago(20), ""},
		{"quibble.sibling", "claimed", o.InstanceName(2), ago(5), ago(5), ""},
		{"quibble.old", "done", "", ago(90), ago(40), "Swept the quibble backlog"},
		{"quibble.older", "done", "", ago(120), ago(100), "An older sweep"},
	} {
		var by any
		if it.by != "" {
			by = it.by
		}
		if _, err := f.pool.Exec(sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, status, outcome, claimed_by, claimed_at,
				lease_expires_at, updated_at, headline)
			VALUES ($1, $2, $3, $3, $4::text, CASE WHEN $4::text = 'done' THEN 'done' END, $5::text, $6,
				CASE WHEN $4::text = 'claimed' THEN now() + interval '1 hour' END, $7, NULLIF($8::text, ''))`,
			f.owner, o.ID, it.kind, it.status, by, it.claimed, it.updated, it.headline); err != nil {
			t.Fatal(err)
		}
	}

	find := func(raw string) fleetSession {
		t.Helper()
		var rep fleetReport
		if err := json.Unmarshal([]byte(raw), &rep); err != nil {
			t.Fatalf("%v: %s", err, raw)
		}
		for _, s := range rep.Sessions {
			if s.ID == focus.AgentSubject(me.ID).String() {
				return s
			}
		}
		t.Fatalf("the officer's session is not in the report: %s", raw)
		return fleetSession{}
	}
	tool := find(f.goldTool(t))
	if tool.Officer == nil || tool.Officer.Project != "quibble" || tool.Officer.Now != nil || tool.Officer.Last != nil ||
		tool.Repository != nil {
		t.Errorf("the tool's officer session: %s", frJSON(t, tool))
	}
	out, err := f.srv.ownerFleetReport(f.asOwner, time.Now().Add(-time.Hour), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	read := find(out)
	if read.Officer == nil || read.Officer.Now == nil || read.Officer.Now.Title != "Quibble mine" ||
		read.Officer.Now.At != ago(20).Format(time.RFC3339) ||
		read.Officer.Last == nil || read.Officer.Last.Title != "Swept the quibble backlog" || read.Officer.Last.At != ago(40).Format(time.RFC3339) {
		t.Errorf("the owner's read of the officer session: %s", frJSON(t, read))
	}
}
