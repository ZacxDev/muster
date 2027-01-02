package chiefpref

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// The host chief's record on Postgres (migration 0207): the SQL rules the
// binding in internal/api stands on. Hosts, windows and sessions are pairwise
// distinct and distinct from every constant the code names.
const (
	pgHostA  = "host-quince"
	pgHostB  = "host-rowan"
	pgSessA  = "5b0c1d2e-3f40-4152-8637-48596a7b8c9d"
	pgSessB  = "6c1d2e3f-4051-4263-8748-596a7b8c9dae"
	pgWindow = "@41"
)

// TestTheHostChiefRecordIsWrittenOnlyByItsOwnSpawn: a new spawn gets a fresh
// id from the host-dispatch sequence (never 0, and the next one differs) and
// turns a user with no row on; its reply is recorded only for THAT spawn id,
// on THAT host, once — a reply for an earlier spawn, from another host, or a
// second reply changes nothing; another user can neither read nor write it.
func TestTheHostChiefRecordIsWrittenOnlyByItsOwnSpawn(t *testing.T) {
	p := pgStore(t)
	if h, err := p.HostChief(asUser(2), 2); err != nil || h != (HostChief{}) {
		t.Fatalf("no row: %+v %v; want the zero value", h, err)
	}
	first, err := p.BeginChiefSpawn(asUser(2), 2, pgHostA, "claude")
	if err != nil || first.SpawnID <= 0 || first.Host != pgHostA || first.SpawnedAt.IsZero() {
		t.Fatalf("first spawn %+v %v", first, err)
	}
	if chose, on, _ := p.Choice(asUser(2), 2); !chose || !on {
		t.Fatalf("choosing a machine did not turn the chief on: chose=%v on=%v", chose, on)
	}
	second, err := p.BeginChiefSpawn(asUser(2), 2, pgHostA, "claude")
	if err != nil || second.SpawnID == first.SpawnID {
		t.Fatalf("second spawn %+v %v; want a new id", second, err)
	}
	// A late reply for the first spawn: not the record any more.
	if ok, err := p.RecordChiefSpawnWindow(asUser(2), 2, first.SpawnID, pgHostA, pgWindow, pgSessA); err != nil || ok {
		t.Fatalf("a reply for the replaced spawn wrote: %v %v", ok, err)
	}
	// The right id from another host.
	if ok, _ := p.RecordChiefSpawnWindow(asUser(2), 2, second.SpawnID, pgHostB, pgWindow, pgSessA); ok {
		t.Fatal("a reply from another host wrote the record")
	}
	// Another user, naming user 2's row: row-level security hides it.
	if ok, _ := p.RecordChiefSpawnWindow(asUser(3), 2, second.SpawnID, pgHostA, pgWindow, pgSessA); ok {
		t.Fatal("user 3 wrote user 2's record")
	}
	if _, err := p.HostChief(asUser(3), 2); !errors.Is(err, ErrNotOwnerHost) {
		t.Fatalf("user 3 read user 2's record: %v", err)
	}
	if ok, err := p.RecordChiefSpawnWindow(asUser(2), 2, second.SpawnID, pgHostA, pgWindow, pgSessA); err != nil || !ok {
		t.Fatalf("the spawn's own reply: %v %v", ok, err)
	}
	// Once: neither a second window nor a refusal moves it.
	if ok, _ := p.RecordChiefSpawnWindow(asUser(2), 2, second.SpawnID, pgHostA, "@42", pgSessB); ok {
		t.Fatal("a second reply moved the recorded window")
	}
	if ok, _ := p.RecordChiefSpawnRefusal(asUser(2), 2, second.SpawnID, pgHostA, "failed: late"); ok {
		t.Fatal("a refusal after the window wrote")
	}
	got, err := p.HostChief(asUser(2), 2)
	if err != nil || got.Host != pgHostA || got.SpawnID != second.SpawnID || got.Window != pgWindow || got.Session != pgSessA || got.Refusal != "" {
		t.Fatalf("record %+v %v", got, err)
	}
	if sys, err := p.HostChief(authz.System(context.Background()), 2); err != nil || sys != got {
		t.Fatalf("the system scope reads %+v %v; want %+v", sys, err, got)
	}

	// A refusal on a fresh spawn, bounded to the column's limit.
	third, _ := p.BeginChiefSpawn(asUser(2), 2, pgHostB, "claude")
	if ok, err := p.RecordChiefSpawnRefusal(asUser(2), 2, third.SpawnID, pgHostB, "no_repo: "+strings.Repeat("x", 900)); err != nil || !ok {
		t.Fatalf("refusal: %v %v", ok, err)
	}
	got, _ = p.HostChief(asUser(2), 2)
	if got.Window != "" || got.Session != "" || len([]rune(got.Refusal)) != MaxRefusal || got.Host != pgHostB {
		t.Fatalf("after a refused spawn on %s: %+v", pgHostB, got)
	}
}

// TestAChosenMachineKeepsAnEarlierOff: a user who turned the chief off and
// then chooses a machine still reads off until the switch moves (the API
// turns it on beside the spawn); BeginChiefSpawn never writes enabled on an
// existing row. And the database refuses a record with no host.
func TestAChosenMachineKeepsAnEarlierOff(t *testing.T) {
	p := pgStore(t)
	if err := p.SetEnabled(asUser(3), 3, false); err != nil {
		t.Fatal(err)
	}
	if _, err := p.BeginChiefSpawn(asUser(3), 3, pgHostB, "claude"); err != nil {
		t.Fatal(err)
	}
	if _, on, _ := p.Choice(asUser(3), 3); on {
		t.Fatal("BeginChiefSpawn turned an existing off on")
	}
	if _, err := p.BeginChiefSpawn(asUser(3), 3, "", "claude"); err == nil {
		t.Fatal("a spawn with no host was stored")
	}
}

// TestClearingTheHostChiefForgetsOnlyThatSpawn (PR 5c round 1, F1): the
// record of a row that is gone is forgotten — no machine, no spawn, the zero
// value — ONLY while its spawn id is still the record: an earlier id, or
// another user naming this one's row, clears nothing. The chief's on/off is
// not the record's and stays; and a new spawn can be begun after.
func TestClearingTheHostChiefForgetsOnlyThatSpawn(t *testing.T) {
	p := pgStore(t)
	first, err := p.BeginChiefSpawn(asUser(2), 2, pgHostA, "claude")
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.BeginChiefSpawn(asUser(2), 2, pgHostB, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := p.RecordChiefSpawnWindow(asUser(2), 2, second.SpawnID, pgHostB, pgWindow, pgSessB); err != nil || !ok {
		t.Fatalf("record the window: %v %v", ok, err)
	}
	if ok, err := p.ClearHostChief(asUser(2), 2, first.SpawnID); err != nil || ok {
		t.Fatalf("clearing an earlier spawn wrote: %v %v", ok, err)
	}
	if ok, _ := p.ClearHostChief(asUser(3), 2, second.SpawnID); ok {
		t.Fatal("user 3 cleared user 2's record")
	}
	if got, _ := p.HostChief(asUser(2), 2); got.SpawnID != second.SpawnID || got.Window != pgWindow || got.Host != pgHostB {
		t.Fatalf("a refused clear moved the record: %+v", got)
	}
	if ok, err := p.ClearHostChief(asUser(2), 2, second.SpawnID); err != nil || !ok {
		t.Fatalf("clear the record's own spawn: %v %v", ok, err)
	}
	if got, err := p.HostChief(asUser(2), 2); err != nil || got != (HostChief{}) {
		t.Fatalf("after the clear the record is %+v %v; want the zero value", got, err)
	}
	if chose, on, _ := p.Choice(asUser(2), 2); !chose || !on {
		t.Fatalf("the clear moved the chief's switch: chose=%v on=%v", chose, on)
	}
	if ok, _ := p.ClearHostChief(asUser(2), 2, second.SpawnID); ok {
		t.Fatal("a second clear wrote")
	}
	if third, err := p.BeginChiefSpawn(asUser(2), 2, pgHostA, "claude"); err != nil || third.SpawnID <= 0 || third.Host != pgHostA {
		t.Fatalf("a spawn after the clear: %+v %v", third, err)
	}
}
