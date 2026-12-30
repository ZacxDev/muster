package plugins

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

func judges(s *PGStore, ctx context.Context, id int64) (bool, error) {
	since, err := s.ChiefJudgesSince(ctx, id)
	return !since.IsZero(), err
}

// TestTheChiefJudgesSwitchIsItsOwnersAlone: another person can neither read nor
// change it, by the store's own filter and not only by row-level security (the
// second run has that off), and a team's plugin has no such switch.
func TestTheChiefJudgesSwitchIsItsOwnersAlone(t *testing.T) {
	for _, rlsOff := range []bool{false, true} {
		name := "rls-on"
		if rlsOff {
			name = "rls-off"
		}
		t.Run(name, func(t *testing.T) {
			s, pool, dsn := pgStore(t)
			_, p, err := s.Create(session(2), "judges-"+name, "Example chat", "example")
			if err != nil {
				t.Fatal(err)
			}
			if rlsOff {
				rlsOffForTest(t, pool, dsn, true)
				// The query joins users, whose own policy would hide the owner too.
				dbtest.OwnerExec(t, dsn, `ALTER TABLE users NO FORCE ROW LEVEL SECURITY; ALTER TABLE users DISABLE ROW LEVEL SECURITY`)
				t.Cleanup(func() {
					dbtest.OwnerExec(t, dsn, `ALTER TABLE users ENABLE ROW LEVEL SECURITY; ALTER TABLE users FORCE ROW LEVEL SECURITY`)
				})
			}
			check := func(when string, want bool) {
				t.Helper()
				if on, err := judges(s, session(2), p.ID); err != nil || on != want {
					t.Errorf("%s: the owner reads %v (%v), want %v", when, on, err, want)
				}
				if on, err := judges(s, session(1), p.ID); err != nil || on {
					t.Errorf("%s: another person reads %v (%v)", when, on, err)
				}
			}
			if _, err := s.SetChiefJudges(session(1), p.ID, true); !errors.Is(err, ErrNotFound) {
				t.Errorf("another person switched it on: %v", err)
			}
			check("before", false)
			if _, err := s.SetChiefJudges(session(2), p.ID, true); err != nil {
				t.Fatal(err)
			}
			check("on", true)
			if _, err := s.SetChiefJudges(session(1), p.ID, false); !errors.Is(err, ErrNotFound) {
				t.Errorf("another person switched it off: %v", err)
			}
			check("after another person's try", true)

			dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role, kind, display_name) OVERRIDING SYSTEM VALUE
				VALUES (9133, 'member', 'team', 'judges-team') ON CONFLICT (id) DO NOTHING`)
			t.Cleanup(func() {
				dbtest.OwnerExec(t, dsn, `DELETE FROM plugins WHERE owner_id = 9133`)
				dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE user_id = 9133 OR team_id = 9133`)
				dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id = 9133`)
			})
			team := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 9133, Team: true, Role: authz.RoleMember, Via: authz.ViaPlugin})
			_, tp, err := s.Create(team, "judges-team", "Team chat", "example")
			if err != nil {
				t.Fatal(err)
			}
			// A team has no browser session, so nobody can switch it on: one that
			// is on all the same still reads as off.
			if _, err := s.SetChiefJudges(team, tp.ID, true); !errors.Is(err, ErrChiefJudgesDoor) {
				t.Errorf("a team switched it on: %v", err)
			}
			dbtest.OwnerExec(t, dsn, `UPDATE plugins SET chief_judges_since = now() WHERE owner_id = 9133`)
			if on, err := judges(s, team, tp.ID); err != nil || on {
				t.Errorf("a team's plugin reads %v (%v)", on, err)
			}
		})
	}
}

// TestAnOffThatRacesAnOnIsNotLost: two presses wait for the plugin's row, on
// first. The off sees what the on wrote, so it changes it and holds.
func TestAnOffThatRacesAnOnIsNotLost(t *testing.T) {
	s, pool, dsn := pgStore(t)
	_, p, err := s.Create(session(2), "judges-race", "Example chat", "example")
	if err != nil {
		t.Fatal(err)
	}
	tx, err := pool.Begin(session(2))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(session(2), `SELECT 1 FROM plugins WHERE id = $1 FOR UPDATE`, p.ID); err != nil {
		t.Fatal(err)
	}
	watch, err := pgx.Connect(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = watch.Close(context.Background()) }()
	waiting := func(want int) {
		t.Helper()
		for i := 0; ; i++ {
			var n int
			if err := watch.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%FROM plugins p%FOR UPDATE OF p%'`).Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n == want {
				return
			}
			if i > 500 {
				t.Fatalf("%d presses wait for the row, want %d", n, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	type press struct {
		changed bool
		err     error
	}
	done := map[bool]chan press{true: make(chan press, 1), false: make(chan press, 1)}
	for i, on := range []bool{true, false} {
		go func() {
			changed, err := s.SetChiefJudges(session(2), p.ID, on)
			done[on] <- press{changed, err}
		}()
		waiting(i + 1)
	}
	if err := tx.Commit(session(2)); err != nil {
		t.Fatal(err)
	}
	for _, on := range []bool{true, false} {
		if got := <-done[on]; got.err != nil || !got.changed {
			t.Errorf("switching to %v: changed %v (%v)", on, got.changed, got.err)
		}
	}
	if on, err := judges(s, session(2), p.ID); err != nil || on {
		t.Errorf("after the off it reads %v (%v)", on, err)
	}
}
