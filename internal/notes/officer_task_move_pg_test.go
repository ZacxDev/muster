package notes

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

// TestAnOfficersTaskDoesNotMoveIntoATeam: a task an officer filed
// (created_by officer:<id>) refuses the move into a team, saying so in plain
// words, and stays its owner's; the CONTROL, the same task with no officer,
// moves.
func TestAnOfficersTaskDoesNotMoveIntoATeam(t *testing.T) {
	w := newTeamTaskWorld(t)
	actx := w.as(t, w.a)
	sys := authz.System(context.Background())
	by := "officer:marketing:example"
	filed, err := w.store.Create(actx, Note{Title: "officer-task-fixture move", Body: "b", CreatedBy: &by})
	if err != nil {
		t.Fatal(err)
	}
	err = w.store.MoveToTeam(sys, filed.ID, w.a, w.t)
	var blocked *MoveBlockedError
	if !errors.As(err, &blocked) || !strings.Contains(err.Error(), "an officer filed it, and follows it up on your board (it stays yours)") {
		t.Fatalf("moving an officer's task: %v; want the officer refusal", err)
	}
	var owner int64
	if err := w.pool.QueryRow(sys, `SELECT owner_id FROM notes WHERE id = $1`, filed.ID).Scan(&owner); err != nil || owner != w.a {
		t.Fatalf("the refused task is owned by %d (%v); want A %d", owner, err, w.a)
	}
	plain, err := w.store.Create(actx, Note{Title: "officer-task-fixture control", Body: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.store.MoveToTeam(sys, plain.ID, w.a, w.t); err != nil {
		t.Fatalf("control: a task with no officer: %v", err)
	}
}
