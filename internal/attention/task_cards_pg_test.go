package attention

import (
	"context"
	"errors"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// TestCardsThatStayFillNoCap: more staying cards than the cap refuse neither another one
// nor an ordinary question; and only a task's card may stay.
func TestCardsThatStayFillNoCap(t *testing.T) {
	s, pool, dsn := pgStore(t)
	dbtest.OwnerExec(t, dsn, `SELECT setval(pg_get_serial_sequence('public.users', 'id'), (SELECT max(id) FROM public.users))`)
	ctx := context.Background()
	var owner, task int64
	if err := pool.QueryRow(authz.System(ctx), `INSERT INTO users (role, display_name) VALUES ('member', 'Cap Owner') RETURNING id`).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	as := authz.WithPrincipal(ctx, authz.Principal{UserID: owner, Role: authz.RoleMember, Via: authz.ViaSession})
	if err := pool.QueryRow(as, `INSERT INTO notes (title, body) VALUES ('a task', 'b') RETURNING id`).Scan(&task); err != nil {
		t.Fatal(err)
	}
	var last Ask
	for range MaxOpenPerOwner + 1 {
		a, err := s.Create(as, New{Asker: session, Question: "Task needs you", TaskID: task, StaysOpen: true})
		if err != nil || !a.StaysOpen() {
			t.Fatalf("a card that stays: %+v (%v)", a, err)
		}
		last = a
	}
	a, err := s.Create(as, New{Asker: session, Question: "May I?"})
	if err != nil || a.StaysOpen() {
		t.Fatalf("an ordinary question beside them: %+v (%v)", a, err)
	}
	if _, err := s.Create(as, New{Asker: Asker{System: true, Label: "x"}, Question: "News.", Notice: true, StaysOpen: true}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a notice about nothing stays open: %v", err)
	}
	if _, err := s.Create(as, New{Asker: session, Question: "May I?", StaysOpen: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a question about no task that stays: %v", err)
	}
	// Opened again only from expired, and only with nothing else open about the task.
	if _, err := pool.Exec(as, `UPDATE attention_asks SET status = 'expired', resolved_at = now() WHERE id = $1`, last.ID); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ReopenTaskCard(as, last.ID); err != nil || ok {
		t.Fatalf("reopened beside the task's open cards: %v (%v)", ok, err)
	}
	if _, err := pool.Exec(as, `UPDATE attention_asks SET status = 'cancelled', resolved_at = now() WHERE task_id = $1 AND status = 'open'`, task); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := s.ReopenTaskCard(as, last.ID); err != nil || !ok || got.Status != Open || !got.StaysOpen() {
		t.Fatalf("reopened: %+v %v (%v)", got, ok, err)
	}
	if _, ok, err := s.ReopenTaskCard(as, last.ID-1); err != nil || ok {
		t.Fatalf("a dismissed card reopened: %v (%v)", ok, err)
	}
}
