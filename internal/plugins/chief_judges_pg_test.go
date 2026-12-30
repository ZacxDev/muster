package plugins

import (
	"context"
	"errors"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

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
				if on, err := s.ChiefJudges(session(2), p.ID); err != nil || on != want {
					t.Errorf("%s: the owner reads %v (%v), want %v", when, on, err, want)
				}
				if on, err := s.ChiefJudges(session(1), p.ID); err != nil || on {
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
			// A team has no browser session, so nobody can switch it on: an "on"
			// row that got there all the same still reads as off.
			if _, err := s.SetChiefJudges(team, tp.ID, true); !errors.Is(err, ErrChiefJudgesDoor) {
				t.Errorf("a team switched it on: %v", err)
			}
			dbtest.OwnerExec(t, dsn, `INSERT INTO audit_log (user_id, action, object) VALUES (9133, '`+ActionChiefJudgesOn+`', '`+Object(tp.ID)+`')`)
			if on, err := s.ChiefJudges(team, tp.ID); err != nil || on {
				t.Errorf("a team's plugin reads %v (%v)", on, err)
			}
		})
	}
}
