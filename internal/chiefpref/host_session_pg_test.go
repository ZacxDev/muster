package chiefpref

import (
	"context"
	"errors"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// PR 5b's two reads and writes of the host chief's record on Postgres: the
// conversation followed after a /clear, and the sweep's list. Sessions,
// windows and hosts are pairwise distinct and distinct from host_pg_test.go's.
const (
	pgFollowHost   = "host-sorrel"
	pgFollowOther  = "host-tamarack"
	pgFollowWindow = "@52"
	pgFollowSess1  = "7d2e3f40-5162-4374-8859-6a7b8c9daebf"
	pgFollowSess2  = "8e3f4051-6273-4485-996a-7b8c9daebfc0"
)

// TestTheHostChiefsConversationFollowsOnlyItsOwnRecordedWindow: the recorded
// session moves to a new one only for the CURRENT spawn id, on its host, in
// the window its reply named, never for a refused spawn or a spawn with no
// window yet, and only to a different session; another user cannot move it.
func TestTheHostChiefsConversationFollowsOnlyItsOwnRecordedWindow(t *testing.T) {
	p := pgStore(t)
	rec, err := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "claude")
	if err != nil {
		t.Fatal(err)
	}
	// No window yet: nothing to follow.
	if ok, err := p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowHost, "", pgFollowSess2); err != nil || ok {
		t.Fatalf("a spawn with no window moved: %v %v", ok, err)
	}
	if ok, err := p.RecordChiefSpawnWindow(asUser(3), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, pgFollowSess1); err != nil || !ok {
		t.Fatalf("the reply: %v %v", ok, err)
	}
	for name, try := range map[string]func() (bool, error){
		"an earlier spawn id": func() (bool, error) {
			return p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID-1, pgFollowHost, pgFollowWindow, pgFollowSess2)
		},
		"another host": func() (bool, error) {
			return p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowOther, pgFollowWindow, pgFollowSess2)
		},
		"another window": func() (bool, error) {
			return p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowHost, "@53", pgFollowSess2)
		},
		"the same session": func() (bool, error) {
			return p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, pgFollowSess1)
		},
		"another user": func() (bool, error) {
			return p.RecordChiefSpawnSession(asUser(2), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, pgFollowSess2)
		},
	} {
		if ok, _ := try(); ok {
			t.Errorf("%s moved the conversation", name)
		}
	}
	if got, _ := p.HostChief(asUser(3), 3); got.Session != pgFollowSess1 {
		t.Fatalf("the conversation moved to %q", got.Session)
	}
	if ok, err := p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, pgFollowSess2); err != nil || !ok {
		t.Fatalf("the recorded window's new conversation: %v %v", ok, err)
	}
	got, _ := p.HostChief(asUser(3), 3)
	if got.Session != pgFollowSess2 || got.Window != pgFollowWindow || got.SpawnID != rec.SpawnID {
		t.Fatalf("after following: %+v", got)
	}
	// A refused spawn has no window to follow.
	refused, _ := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "claude")
	_, _ = p.RecordChiefSpawnRefusal(asUser(3), 3, refused.SpawnID, pgFollowHost, "failed: no tmux server")
	if ok, _ := p.RecordChiefSpawnSession(asUser(3), 3, refused.SpawnID, pgFollowHost, "", pgFollowSess1); ok {
		t.Fatal("a refused spawn moved")
	}
}

// TestTheHostChiefSweepListsEveryChosenHostToTheSystemOnly: HostChiefs names
// each owner with a host chosen, and only to a context that sees every row.
func TestTheHostChiefSweepListsEveryChosenHostToTheSystemOnly(t *testing.T) {
	p := pgStore(t)
	if _, err := p.BeginChiefSpawn(asUser(2), 2, pgFollowOther, "claude"); err != nil {
		t.Fatal(err)
	}
	// User 9 has a row (the switch) and no machine chosen.
	dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO users (id, role) OVERRIDING SYSTEM VALUE VALUES (9, 'member') ON CONFLICT (id) DO NOTHING`)
	if err := p.SetEnabled(asUser(9), 9, true); err != nil {
		t.Fatal(err)
	}
	if h, err := p.HostChief(asUser(9), 9); err != nil || h.Host != "" {
		t.Fatalf("user 9's row %+v %v; want no host", h, err)
	}
	got, err := p.HostChiefs(authz.System(context.Background()))
	if err != nil || got[2] != pgFollowOther {
		t.Fatalf("HostChiefs = %v %v; want user 2 on %s", got, err, pgFollowOther)
	}
	if _, listed := got[9]; listed {
		t.Fatal("a row with no machine chosen is listed")
	}
	for owner, host := range got {
		if host == "" {
			t.Errorf("owner %d listed with no host", owner)
		}
	}
	if _, err := p.HostChiefs(asUser(2)); !errors.Is(err, ErrNotOwnerHost) {
		t.Fatalf("a user's context listed every host chief: %v", err)
	}
}

// TestWhatTheHostChiefRunsAsIsRecorded: beside the machine, replaced with it and gone with
// it; the session column holds any runtime's key, and takes a first one after the window.
func TestWhatTheHostChiefRunsAsIsRecorded(t *testing.T) {
	const key = "codex:" + pgFollowSess1
	p := pgStore(t)
	rec, err := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "codex")
	if err != nil || rec.Runtime != "codex" {
		t.Fatalf("%+v, %v", rec, err)
	}
	if ok, err := p.RecordChiefSpawnWindow(asUser(3), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, ""); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if ok, err := p.RecordChiefSpawnSession(asUser(3), 3, rec.SpawnID, pgFollowHost, pgFollowWindow, key); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if h, err := p.HostChief(asUser(3), 3); err != nil || h.Runtime != "codex" || h.Session != key {
		t.Fatalf("%+v, %v", h, err)
	}
	if _, err := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "opencode"); err == nil {
		t.Error("the chief was recorded as a runtime it cannot run as")
	}
	next, err := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "claude")
	if h, _ := p.HostChief(asUser(3), 3); err != nil || h.Runtime != "claude" || h.Session != "" {
		t.Fatalf("%+v, %v", h, err)
	}
	if ok, err := p.ClearHostChief(asUser(3), 3, next.SpawnID); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if h, err := p.HostChief(asUser(3), 3); err != nil || h != (HostChief{}) {
		t.Fatalf("cleared: %+v, %v", h, err)
	}
}

// TestAChiefStartedByAnEarlierServerIsWhatItsConversationIs: a server rolled back to one
// from before migration 0268 starts a Codex chief again as Claude Code, and writes every
// column but spawn_runtime. After the upgrade the chief is read as what runs there.
func TestAChiefStartedByAnEarlierServerIsWhatItsConversationIs(t *testing.T) {
	p, mem := pgStore(t), NewMemHost()
	rec, err := p.BeginChiefSpawn(asUser(3), 3, pgFollowHost, "codex")
	if err != nil {
		t.Fatal(err)
	}
	// What that server's own statements leave.
	if _, err := p.pool.Exec(asUser(3), `UPDATE chief_preferences SET spawn_id = spawn_id + 1, spawn_window = $2, spawn_session = $3 WHERE owner_id = $1`,
		int64(3), pgFollowWindow, pgFollowSess1); err != nil {
		t.Fatal(err)
	}
	h, err := p.HostChief(asUser(3), 3)
	if err != nil || h.SpawnID != rec.SpawnID+1 || h.Session != pgFollowSess1 || h.Runtime != "claude" {
		t.Fatalf("%+v, %v, want Claude Code", h, err)
	}
	mem.rows[3] = HostChief{Host: pgFollowHost, Runtime: "codex", SpawnID: 1, Window: pgFollowWindow, Session: pgFollowSess1}
	if h, err := mem.HostChief(asUser(3), 3); err != nil || h.Runtime != "claude" {
		t.Fatalf("in memory: %+v, %v", h, err)
	}
	if ok, err := p.ClearHostChief(asUser(3), 3, rec.SpawnID+1); err != nil || !ok {
		t.Fatal(ok, err)
	}
}
