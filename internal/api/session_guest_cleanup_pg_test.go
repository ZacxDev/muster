package api

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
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
// removes exactly the guests every one of whose links ended over the grace
// ago — revoked, expired, or its window closed — and nobody else:
//
//   - removed: the account is a tombstone (removed, disabled, no email, no
//     GoTrue subject), its GoTrue user is deleted, and its signed-in browser is
//     refused on its next request (the session tier's own read, through a user
//     cache the pass must clear);
//   - KEPT: a guest with one live link of two (the "all links ended" guard), a
//     guest whose only link ended inside the grace, and B — a MEMBER who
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

	removed := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace)

	for _, g := range []struct {
		name string
		id   int64
		sub  string
	}{{"revoked", revokedG, revokedSub}, {"expired", expiredG, expiredSub}, {"window-closed", closedG, closedSub}} {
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
	}{{"guest with one live link of two", liveG, liveSub}, {"guest whose link ended inside the grace", recentG, recentSub}} {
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
	if removed != 3 {
		t.Errorf("the pass reports %d removed; want 3", removed)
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
	want := []int64{revokedG, expiredG, closedG}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if len(named) != len(want) || named[0] != want[0] || named[1] != want[1] || named[2] != want[2] {
		t.Errorf("the owner's guest-removal audit rows name %v; want one each for %v", named, want)
	}

	// A removed guest redeems nothing: a fresh link stays unbound.
	fresh := link(0)
	if _, err := store.Redeem(context.Background(), fresh.Token, revokedG); !errors.Is(err, sessionshare.ErrNotFound) {
		t.Errorf("a removed guest redeems a fresh link: %v; want ErrNotFound", err)
	}
	if again := w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace); again != 0 {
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
