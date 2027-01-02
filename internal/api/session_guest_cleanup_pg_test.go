package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// GUEST REMOVAL, end to end (session_guest_cleanup.go, sessionshare
// guests.go, migration 0218): a real Postgres, the gotrue-mode twin's REAL
// session tier and its fake GoTrue. Guests sign in with cookies the fake
// issued; the pass runs on that same server, so its user cache is the one a
// removal must clear.

// cleanupGuest is a guest account bound to a GoTrue user of the twin's fake,
// signed in (w.gtTokens), with the scanGuest cleanup.
func cleanupGuest(t *testing.T, w *isoWorld, name string) (int64, string) {
	t.Helper()
	id := scanGuest(t, w, name+" "+w.suffix)
	email := strings.ToLower(strings.ReplaceAll(name, " ", "-")) + w.suffix + "@example.com"
	sub := w.gtFake.AddUser(email, "guest-cleanup-password-0123")
	if _, err := w.pool.Exec(w.sys, `UPDATE users SET gotrue_sub = $1, email = $2 WHERE id = $3`, sub, email, id); err != nil {
		t.Fatal(err)
	}
	at, rt, _ := w.gtFake.Mint(sub)
	w.gtTokens[id] = [2]string{at, rt}
	return id, sub
}

// TestAGuestIsRemovedOnceEveryLinkHasEnded: one pass of the guest cleanup
// removes exactly the guests every one of whose links ended for good over
// the grace ago — revoked or expired — and nobody else:
//
//   - removed: the account is a tombstone (removed, disabled, no email, no
//     GoTrue subject), its GoTrue user is deleted, and its signed-in browser is
//     refused on its next request (the session tier's own read, through a user
//     cache the pass must clear);
//   - KEPT: a guest with one live link of two (the "all links ended" guard), a
//     guest whose only link ended inside the grace, a guest whose only link's
//     window closed two hours ago but which has not expired (its owner can
//     still point it at the window again, migration 0224), and B — a MEMBER who
//     redeemed a link with their own account, every link of theirs ended (the
//     "only guests" guard);
//   - the owner reads one audit row per removed guest;
//   - a removed guest redeems nothing, and a second pass removes nothing.
func TestAGuestIsRemovedOnceEveryLinkHasEnded(t *testing.T) {
	w := newIsoWorld(t)
	store := sessionshare.NewPG(w.pool)
	w.srv.ext.SessionShares = store
	w.gtSrv.ext.SessionShares = store
	t.Cleanup(func() {
		_, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM session_shares WHERE owner_id = $1`, w.a.uid)
	})
	// Guests another test of this package left due are removed first, so the
	// counts below are this test's own.
	w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, guestCleanupBatch)
	n := 0
	link := func(holder int64) sessionshare.Share {
		t.Helper()
		n++
		l, err := store.Create(ownerCtx(w.a.uid), sessionshare.Target{Host: "build-01", Session: "s" + strconv.Itoa(n) + w.suffix, TmuxServer: fixtureTmuxServer},
			sessionshare.KindFull, time.Hour)
		if err != nil {
			t.Fatal(err)
		}
		if holder > 0 {
			if l, err = store.Redeem(context.Background(), l.Token, holder); err != nil {
				t.Fatal(err)
			}
		}
		return l
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := w.pool.Exec(w.sys, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	ago := func(l sessionshare.Share, how string) {
		t.Helper()
		switch how {
		case "revoked":
			if _, err := store.Revoke(ownerCtx(w.a.uid), l.ID); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE session_shares SET revoked_at = now() - interval '2 hours' WHERE id = $1`, l.ID)
		case "expired":
			exec(`UPDATE session_shares SET created_at = now() - interval '3 hours', expires_at = now() - interval '2 hours' WHERE id = $1`, l.ID)
		case "closed":
			if err := store.End(context.Background(), l.ID); err != nil {
				t.Fatal(err)
			}
			exec(`UPDATE session_shares SET ended_at = now() - interval '2 hours' WHERE id = $1`, l.ID)
		case "just revoked":
			if _, err := store.Revoke(ownerCtx(w.a.uid), l.ID); err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatalf("no such end %q", how)
		}
	}

	revokedG, revokedSub := cleanupGuest(t, w, "Revoked Guest")
	ago(link(revokedG), "revoked")
	expiredG, expiredSub := cleanupGuest(t, w, "Expired Guest")
	ago(link(expiredG), "expired")
	closedG, closedSub := cleanupGuest(t, w, "Closed Guest")
	ago(link(closedG), "closed")
	liveG, liveSub := cleanupGuest(t, w, "Live Guest")
	ago(link(liveG), "revoked")
	liveLink := link(liveG)
	recentG, recentSub := cleanupGuest(t, w, "Recent Guest")
	ago(link(recentG), "just revoked")
	// B, a member, redeemed one of A's links with their own account; it has
	// long ended and B holds no other.
	ago(link(w.b.uid), "revoked")

	get := func(uid int64) (int, string) {
		rec := w.do(w.gtH, "GET", sharedPath, "", cred{gotrueUser: uid})
		return rec.Code, strings.Join(rec.Header().Values("Set-Cookie"), "\n")
	}
	if code, _ := get(revokedG); code != http.StatusOK {
		t.Fatalf("CONTROL: the revoked guest's signed-in GET %s before the pass: %d; want 200", sharedPath, code)
	}

	type row struct {
		removed, disabled, hasSub, hasEmail bool
	}
	read := func(id int64) row {
		t.Helper()
		var r row
		if err := w.pool.QueryRow(w.sys, `SELECT removed_at IS NOT NULL, disabled_at IS NOT NULL, gotrue_sub IS NOT NULL, email IS NOT NULL
			FROM users WHERE id = $1`, id).Scan(&r.removed, &r.disabled, &r.hasSub, &r.hasEmail); err != nil {
			t.Fatalf("read user %d: %v", id, err)
		}
		return r
	}
	bBefore := read(w.b.uid)
	if !bBefore.hasSub || bBefore.removed || bBefore.disabled {
		t.Fatalf("CONTROL: B before the pass: %+v; want a signed-in, enabled member", bBefore)
	}

	removed := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, guestCleanupBatch)

	for _, g := range []struct {
		name string
		id   int64
		sub  string
	}{{"revoked", revokedG, revokedSub}, {"expired", expiredG, expiredSub}} {
		if r := read(g.id); r != (row{removed: true, disabled: true}) {
			t.Errorf("the %s guest after the pass: %+v; want removed and disabled, with no GoTrue subject and no email", g.name, r)
		}
		if _, ok := w.gtFake.User(g.sub); ok {
			t.Errorf("the %s guest's GoTrue user is still there after the pass", g.name)
		}
	}
	if code, cookies := get(revokedG); code == http.StatusOK {
		t.Errorf("the removed guest's signed-in browser after the pass: %d; want refused", code)
	} else if !strings.Contains(cookies, accessCookieName+"=;") {
		t.Errorf("the removed guest's browser after the pass: its cookies were not cleared (Set-Cookie %q)", cookies)
	}
	for _, g := range []struct {
		name string
		id   int64
		sub  string
	}{{"guest with one live link of two", liveG, liveSub}, {"guest whose link ended inside the grace", recentG, recentSub},
		{"guest whose link's window closed, still re-pointable", closedG, closedSub}} {
		if r := read(g.id); r != (row{hasSub: true, hasEmail: true}) {
			t.Errorf("the %s after the pass: %+v; want kept (not removed, enabled, its sign-in intact)", g.name, r)
		}
		if _, ok := w.gtFake.User(g.sub); !ok {
			t.Errorf("the %s: its GoTrue user was deleted", g.name)
		}
		// 303: one live grant goes straight to its page.
		if code, _ := get(g.id); code != http.StatusOK && code != http.StatusSeeOther {
			t.Errorf("the %s's signed-in GET %s after the pass: %d; want served (200, or 303 to its one link)", g.name, sharedPath, code)
		}
	}
	if r := read(w.b.uid); r != bBefore {
		t.Errorf("B, a MEMBER who redeemed a link that ended, after the pass: %+v; before it %+v; want untouched (only guests are removed)", r, bBefore)
	}
	if _, ok := w.gtFake.User(w.bSub); !ok {
		t.Errorf("B, a MEMBER: their GoTrue user was deleted")
	}
	if removed != 2 {
		t.Errorf("the pass reports %d removed; want 2", removed)
	}

	// The owner's audit: one row per removed guest, naming it.
	rows, err := w.pool.Query(w.sys, `SELECT (detail->>'guest')::bigint, object, via FROM audit_log WHERE user_id = $1 AND action = $2`,
		w.a.uid, sessionshare.ActionGuestRemove)
	if err != nil {
		t.Fatal(err)
	}
	var named []int64
	for rows.Next() {
		var g int64
		var object, via string
		if err := rows.Scan(&g, &object, &via); err != nil {
			t.Fatal(err)
		}
		if object != "user:"+strconv.FormatInt(g, 10) || via != "session-link" {
			t.Errorf("the owner's removal row for guest %d: object %q via %q; want user:%d via session-link", g, object, via, g)
		}
		named = append(named, g)
	}
	rows.Close()
	sort.Slice(named, func(i, j int) bool { return named[i] < named[j] })
	want := []int64{revokedG, expiredG}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if len(named) != len(want) || named[0] != want[0] || named[1] != want[1] {
		t.Errorf("the owner's guest-removal audit rows name %v; want one each for %v", named, want)
	}

	// A removed guest redeems nothing: a fresh link stays unbound.
	fresh := link(0)
	if _, err := store.Redeem(context.Background(), fresh.Token, revokedG); !errors.Is(err, sessionshare.ErrNotFound) {
		t.Errorf("a removed guest redeems a fresh link: %v; want ErrNotFound", err)
	}
	if again := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, guestCleanupBatch); again != 0 {
		t.Errorf("a second pass removed %d; want 0", again)
	}
	// CONTROL: the kept guest's live link is still theirs and live.
	if got, err := store.LiveOwnedAmong(ownerCtx(w.a.uid), []int64{liveLink.ID}); err != nil || got[liveLink.ID].RedeemedBy != liveG {
		t.Errorf("CONTROL: the kept guest's live link after the passes: %+v, %v", got, err)
	}
}

// TestOnlyAGuestCanBeMarkedRemoved: Postgres refuses to mark a PERSON removed
// (0218's users_removed_guest), whatever the code does, and a removed guest
// cannot be enabled again. CONTROL: the same statement on a guest commits.
func TestOnlyAGuestCanBeMarkedRemoved(t *testing.T) {
	w := newIsoWorld(t)
	mark := `UPDATE users SET removed_at = now(), disabled_at = now(), gotrue_sub = NULL, email = NULL WHERE id = $1`
	try := func(q string, id int64) error {
		tx, err := w.pool.Begin(w.sys)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(w.sys) }()
		_, err = tx.Exec(w.sys, q, id)
		return err
	}
	if err := try(mark, w.b.uid); err == nil || !strings.Contains(err.Error(), "users_removed_guest") {
		t.Errorf("marking a PERSON removed: %v; want users_removed_guest's refusal", err)
	}
	g, _ := cleanupGuest(t, w, "Marked Guest")
	if err := try(mark, g); err != nil {
		t.Fatalf("CONTROL: marking a guest removed: %v", err)
	}
	if _, err := w.pool.Exec(w.sys, mark, g); err != nil {
		t.Fatal(err)
	}
	if err := try(`UPDATE users SET disabled_at = NULL WHERE id = $1`, g); err == nil || !strings.Contains(err.Error(), "users_removed_guest") {
		t.Errorf("enabling a removed guest: %v; want users_removed_guest's refusal", err)
	}
}

// guestRig is a world with the session-share store on both servers, links of
// A's to make, and a guest whose only link ended two hours ago (due).
type guestRig struct {
	w     *isoWorld
	store *sessionshare.PGStore
	n     int
}

func newGuestRig(t *testing.T) *guestRig {
	t.Helper()
	w := newIsoWorld(t)
	r := &guestRig{w: w, store: sessionshare.NewPG(w.pool)}
	w.srv.ext.SessionShares = r.store
	w.gtSrv.ext.SessionShares = r.store
	t.Cleanup(func() {
		_, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM session_shares WHERE owner_id = $1`, w.a.uid)
	})
	// Leftovers of other tests in this package's database, out of the way.
	w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, guestCleanupBatch)
	return r
}

// link is a fresh full link of A's, redeemed by holder (0: unredeemed).
func (r *guestRig) link(t *testing.T, holder int64) sessionshare.Share {
	t.Helper()
	r.n++
	l, err := r.store.Create(ownerCtx(r.w.a.uid), sessionshare.Target{Host: "build-01", Session: "r" + strconv.Itoa(r.n) + r.w.suffix, TmuxServer: fixtureTmuxServer},
		sessionshare.KindFull, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if holder > 0 {
		if l, err = r.store.Redeem(context.Background(), l.Token, holder); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

// dueGuest is a signed-in guest whose only link was revoked two hours ago.
func (r *guestRig) dueGuest(t *testing.T, name string) (int64, string) {
	t.Helper()
	id, sub := cleanupGuest(t, r.w, name)
	l := r.link(t, id)
	if _, err := r.store.Revoke(ownerCtx(r.w.a.uid), l.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.pool.Exec(r.w.sys, `UPDATE session_shares SET revoked_at = now() - interval '2 hours' WHERE id = $1`, l.ID); err != nil {
		t.Fatal(err)
	}
	return id, sub
}

func (r *guestRig) removedAt(t *testing.T, id int64) bool {
	t.Helper()
	var removed bool
	if err := r.w.pool.QueryRow(r.w.sys, `SELECT removed_at IS NOT NULL FROM users WHERE id = $1`, id).Scan(&removed); err != nil {
		t.Fatal(err)
	}
	return removed
}

// TestRemovingAGuestWithALiveLinkIsRefused: the per-guest removal, handed a
// guest that holds a LIVE link (as a list read just before that link was
// redeemed would hand it), re-checks under the row's lock and refuses:
// nothing changes — the account, its GoTrue user, its session.
func TestRemovingAGuestWithALiveLinkIsRefused(t *testing.T) {
	r := newGuestRig(t)
	w := r.w
	g, sub := r.dueGuest(t, "Busy Guest")
	r.link(t, g) // live
	if got := w.gtSrv.removeGuest(context.Background(), g, GuestCleanupGrace); got {
		t.Errorf("the removal of a guest holding a live link reports it removed")
	}
	called := false
	if _, err := r.store.RemoveGuest(context.Background(), g, GuestCleanupGrace, func(context.Context, string) error { called = true; return nil }); !errors.Is(err, sessionshare.ErrGuestNotDue) {
		t.Errorf("RemoveGuest of a guest holding a live link: %v; want ErrGuestNotDue", err)
	}
	if called {
		t.Errorf("RemoveGuest of a guest holding a live link asked for its GoTrue user to be deleted")
	}
	if r.removedAt(t, g) {
		t.Errorf("the guest holding a live link was marked removed")
	}
	if _, ok := w.gtFake.User(sub); !ok {
		t.Errorf("the guest holding a live link: its GoTrue user was deleted")
	}
	if rec := w.do(w.gtH, "GET", sharedPath, "", cred{gotrueUser: g}); rec.Code != http.StatusOK && rec.Code != http.StatusSeeOther {
		t.Errorf("the guest holding a live link, signed in, after the refused removal: %d; want served", rec.Code)
	}
}

// TestARemovalWaitsForARedemptionInFlight: a due guest redeeming a new link
// (BindTx, its transaction still open) holds its row; a removal started then
// WAITS — it deletes no GoTrue user while the redemption is open — and, once
// the redemption commits, refuses (the guest holds a live link again).
func TestARemovalWaitsForARedemptionInFlight(t *testing.T) {
	r := newGuestRig(t)
	w := r.w
	g, _ := r.dueGuest(t, "Returning Guest")
	fresh := r.link(t, 0)
	tx, err := w.pool.Begin(w.sys)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(w.sys) }()
	if _, err := r.store.BindTx(w.sys, tx, fresh.Token, g); err != nil {
		t.Fatalf("CONTROL: the redemption in flight: %v", err)
	}
	var mu sync.Mutex
	deleted := 0
	done := make(chan error, 1)
	go func() {
		_, err := r.store.RemoveGuest(context.Background(), g, GuestCleanupGrace, func(context.Context, string) error {
			mu.Lock()
			deleted++
			mu.Unlock()
			return nil
		})
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the removal returned (%v) while the guest's redemption was still open; want it to wait", err)
	case <-time.After(500 * time.Millisecond):
	}
	mu.Lock()
	if deleted != 0 {
		t.Errorf("the removal deleted the guest's GoTrue user while its redemption was still open")
	}
	mu.Unlock()
	if err := tx.Commit(w.sys); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, sessionshare.ErrGuestNotDue) {
			t.Errorf("the removal after the redemption committed: %v; want ErrGuestNotDue", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the removal never returned after the redemption committed")
	}
	if r.removedAt(t, g) || deleted != 0 {
		t.Errorf("the guest that redeemed a new link was removed (removed %v, GoTrue deletes %d)", r.removedAt(t, g), deleted)
	}
}

// TestARedemptionWaitsForARemovalInFlight: a removal holds the guest's row
// from its lock to its commit (here held open inside the GoTrue delete); a
// redemption of a new link by that guest started then WAITS, and once the
// removal commits it is refused: the link stays unbound, not spent on an
// account that can no longer sign in.
func TestARedemptionWaitsForARemovalInFlight(t *testing.T) {
	r := newGuestRig(t)
	g, _ := r.dueGuest(t, "Leaving Guest")
	fresh := r.link(t, 0)
	entered, release := make(chan struct{}), make(chan struct{})
	removed := make(chan error, 1)
	go func() {
		_, err := r.store.RemoveGuest(context.Background(), g, GuestCleanupGrace, func(context.Context, string) error {
			close(entered)
			<-release
			return nil
		})
		removed <- err
	}()
	select {
	case <-entered:
	case err := <-removed:
		t.Fatalf("CONTROL: the removal of a due guest ended before deleting its login: %v", err)
	case <-time.After(30 * time.Second):
		t.Fatal("CONTROL: the removal never reached the GoTrue delete")
	}
	redeemed := make(chan error, 1)
	go func() {
		_, err := r.store.Redeem(context.Background(), fresh.Token, g)
		redeemed <- err
	}()
	select {
	case err := <-redeemed:
		close(release)
		t.Fatalf("the redemption returned (%v) while the guest's removal was in flight; want it to wait", err)
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	if err := <-removed; err != nil {
		t.Fatalf("the removal: %v", err)
	}
	select {
	case err := <-redeemed:
		if !errors.Is(err, sessionshare.ErrNotFound) {
			t.Errorf("the redemption after the removal committed: %v; want ErrNotFound", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the redemption never returned after the removal committed")
	}
	var holder int64
	if err := r.w.pool.QueryRow(r.w.sys, `SELECT coalesce(redeemed_by, 0) FROM session_shares WHERE id = $1`, fresh.ID).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	if holder != 0 {
		t.Errorf("the fresh link is bound to %d after the removal; want unbound (a removed guest binds nothing)", holder)
	}
}

// TestAGuestCleanupPassIsNotStarvedByFailingRemovals: GoTrue refuses to delete
// the two LOWEST-id due guests; one pass, reading one guest at a time, still
// removes the third, and keeps the two for the next pass, which removes them
// once GoTrue answers.
func TestAGuestCleanupPassIsNotStarvedByFailingRemovals(t *testing.T) {
	r := newGuestRig(t)
	w := r.w
	g1, s1 := r.dueGuest(t, "Stuck Guest One")
	g2, s2 := r.dueGuest(t, "Stuck Guest Two")
	g3, _ := r.dueGuest(t, "Free Guest")
	if !(g1 < g2 && g2 < g3) {
		t.Fatalf("CONTROL: the guests' ids %d, %d, %d are not in creation order", g1, g2, g3)
	}
	w.gtFake.FailDeleteUser(s1, true)
	w.gtFake.FailDeleteUser(s2, true)
	if n := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, 1); n != 1 {
		t.Errorf("the pass with two failing removals below a third removed %d; want 1", n)
	}
	if !r.removedAt(t, g3) {
		t.Errorf("the guest above two whose removal fails was not removed: the pass stopped at the failures")
	}
	if r.removedAt(t, g1) || r.removedAt(t, g2) {
		t.Errorf("a guest whose GoTrue user could not be deleted was marked removed")
	}
	w.gtFake.FailDeleteUser(s1, false)
	w.gtFake.FailDeleteUser(s2, false)
	if n := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, 1); n != 2 || !r.removedAt(t, g1) || !r.removedAt(t, g2) {
		t.Errorf("the next pass, GoTrue answering: removed %d (one %v, two %v); want both", n, r.removedAt(t, g1), r.removedAt(t, g2))
	}
}
