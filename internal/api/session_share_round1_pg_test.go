package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/sessionshare"
)

// removeGuestNow marks guest id removed as RemoveGuest does (migration 0218):
// a tombstone with no sign-in.
func removeGuestNow(t *testing.T, w *isoWorld, id int64) {
	t.Helper()
	if _, err := w.pool.Exec(w.sys, `UPDATE users SET removed_at = now(), disabled_at = now(), gotrue_sub = NULL, email = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
}

// fullLinkEndedOn makes a full link to A's session on build-01, binds it to
// guest, and closes its window (the session leaves the host's list, then
// comes back unless gone), returning the link.
func (f *shareFix) fullLinkEndedOn(t *testing.T, session string, guest int64, gone bool) sessionshare.Share {
	t.Helper()
	l, err := f.store.Create(ownerCtx(f.w.a.uid), sessionshare.Target{Host: "build-01", Session: session, TmuxServer: fixtureTmuxServer}, sessionshare.KindFull, 24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if l, err = f.store.Redeem(context.Background(), l.Token, guest); err != nil {
		t.Fatal(err)
	}
	f.backendA.drop(session)
	f.waitEnded(t, l.ID)
	if !gone {
		f.backendA.add(session)
		shareWaitFor(t, session+" to be listed again", 5*time.Second, func() bool { return f.svc.Hub().Online(f.w.a.uid, "build-01", session) })
	}
	return l
}

// TestALinkBoundToARemovedGuestIsNeitherListedNorRepointed: two full links
// on one session, each bound to a guest, both ended when the window went away.
// One guest was then removed (as the pre-0224 rule did an hour after a
// window's end, or an older replica during a deploy). The Share page lists
// only the live guest's link as re-pointable; pointing the removed guest's
// link is refused 409 with the plain sentence and writes no row, both through
// the route and the store (ErrBoundAccountRemoved). CONTROL: the live guest's
// link is re-pointed (303), still bound to it.
//
// 🔴 RED without the check (audit round 1): the removed guest's link was
// listed and re-pointed, a live link nobody could type into or claim.
func TestALinkBoundToARemovedGuestIsNeitherListedNorRepointed(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	gone, kept := scanGuest(t, w, "Removed Guest "+w.suffix), scanGuest(t, w, "Kept Guest "+w.suffix)
	lGone := f.fullLinkEndedOn(t, f.shared, gone, false)
	lKept := f.fullLinkEndedOn(t, f.shared, kept, false)
	removeGuestNow(t, w, gone)
	q := shareQuery("build-01", f.shared, "")

	page := w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	if strings.Contains(page, `data-share-ended="`+itoa(lGone.ID)+`"`) {
		t.Errorf("the link bound to a removed guest is listed as re-pointable")
	}
	if !strings.Contains(page, `data-share-ended="`+itoa(lKept.ID)+`"`) {
		t.Fatalf("CONTROL: the live guest's ended link is not listed")
	}
	rows := f.links(t, w.a.uid)
	rec := f.repoint(t, w.a.uid, lGone.ID, q, "")
	if rec.Code != http.StatusConflict || !says(rec.Body.String(), SessionShareRepointBoundRemoved) {
		t.Errorf("pointing the removed guest's link: %d; want 409 %q\n%s", rec.Code, SessionShareRepointBoundRemoved, truncate(rec.Body.String(), 300))
	}
	if _, err := f.store.Repoint(ownerCtx(w.a.uid), lGone.ID, sessionshare.Target{Host: "build-01", Session: f.shared, TmuxServer: fixtureTmuxServer}); !errors.Is(err, sessionshare.ErrBoundAccountRemoved) {
		t.Errorf("the store's re-point of the removed guest's link: %v; want ErrBoundAccountRemoved", err)
	}
	if n := f.links(t, w.a.uid); n != rows || f.row(t, lGone.ID).repointed {
		t.Errorf("the refused re-point wrote a row (%d → %d) or retired the link", rows, n)
	}
	if rec := f.repoint(t, w.a.uid, lKept.ID, q, ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("CONTROL: pointing the live guest's link: %d", rec.Code)
	}
	if r := f.row(t, f.linkID(t, lKept.Token)); r.redeemedBy != kept || r.ended {
		t.Errorf("CONTROL: the re-pointed link %+v; want live, bound to %d", r, kept)
	}
}

// TestAnEndedLinkOnAGoneSessionIsRevokedFromAnySharePage: a guest's full
// link whose session goes away for good (its host stops listing it and it
// never comes back), so that session's own Share page is 404. The Share page
// of ANOTHER of the owner's sessions lists it under the stopped links on
// sessions that aren't there now, with Revoke; its revoke answers 303 back
// to that page. While it was re-pointable the guest was kept; after the
// revoke and the grace, the guest-removal pass removes it. CONTROL: an ended
// link whose session IS listed again is not in that section (its own page
// offers it).
//
// 🔴 RED without the section (audit round 1): nothing listed the link, so
// the guest stayed for the link's whole lifetime.
func TestAnEndedLinkOnAGoneSessionIsRevokedFromAnySharePage(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	w.gtSrv.ext.SessionShares = f.store
	guest := scanGuest(t, w, "Gone Session Guest "+w.suffix)
	vanished := "vanished" + w.suffix
	f.backendA.add(vanished)
	shareWaitFor(t, vanished+" to be listed", 5*time.Second, func() bool { return f.svc.Hub().Online(w.a.uid, "build-01", vanished) })
	l := f.fullLinkEndedOn(t, vanished, guest, true)
	back := f.fullLinkEndedOn(t, f.sibling, scanGuest(t, w, "Back Guest "+w.suffix), false)
	if rec := w.do(w.h, "GET", sessionSharesPath+"?"+shareQuery("build-01", vanished, "").Encode(), "", cred{sessionUser: w.a.uid}); rec.Code != http.StatusNotFound {
		t.Fatalf("CONTROL: the gone session's own Share page: %d; want 404", rec.Code)
	}

	q := shareQuery("build-01", f.shared, "")
	page := w.do(w.h, "GET", sessionSharesPath+"?"+q.Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	if !strings.Contains(page, `data-share-gone="`+itoa(l.ID)+`"`) || !strings.Contains(page, `action="/session-shares/`+itoa(l.ID)+`/revoke"`) {
		t.Fatalf("another session's Share page does not offer to revoke the gone session's link\n%s", truncate(page, 3000))
	}
	if strings.Contains(page, `data-share-gone="`+itoa(back.ID)+`"`) {
		t.Errorf("CONTROL: an ended link whose session is listed again is in the gone section")
	}
	// Exactly one place each: on its own session's page, the ended link whose
	// session is back is listed once, as re-pointable, and not as gone; the
	// gone session's link is listed there once, as gone.
	own := w.do(w.h, "GET", sessionSharesPath+"?"+shareQuery("build-01", f.sibling, "").Encode(), "", cred{sessionUser: w.a.uid}).Body.String()
	if n, g := strings.Count(own, `data-share-ended="`+itoa(back.ID)+`"`), strings.Count(own, `data-share-gone="`+itoa(back.ID)+`"`); n != 1 || g != 0 {
		t.Errorf("its own session's page lists the ended link %d time(s) as re-pointable and %d as gone; want 1 and 0", n, g)
	}
	if n, g := strings.Count(own, `data-share-ended="`+itoa(l.ID)+`"`), strings.Count(own, `data-share-gone="`+itoa(l.ID)+`"`); n != 0 || g != 1 {
		t.Errorf("another page lists the gone session's link %d time(s) as re-pointable and %d as gone; want 0 and 1", n, g)
	}
	ids, err := f.store.GuestsDue(context.Background(), 0, 0, 1000)
	if err != nil || slices.Contains(ids, guest) {
		t.Errorf("before the revoke the guest is due (%v); want kept while its link is re-pointable", err)
	}

	rec := w.do(w.h, "POST", sessionSharesPath+"/"+itoa(l.ID)+"/revoke", q.Encode(), cred{sessionUser: w.a.uid})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != sessionSharesPath+"?"+q.Encode() {
		t.Fatalf("Revoke on another session's page: %d → %q; want 303 back to it", rec.Code, rec.Header().Get("Location"))
	}
	if !f.row(t, l.ID).revoked {
		t.Fatalf("the link was not revoked")
	}
	if _, err := w.pool.Exec(w.sys, `UPDATE session_shares SET revoked_at = now() - interval '2 hours' WHERE id = $1`, l.ID); err != nil {
		t.Fatal(err)
	}
	w.gtSrv.guestCleanupPass(context.Background(), GuestCleanupGrace, guestCleanupBatch)
	var removed bool
	if err := w.pool.QueryRow(w.sys, `SELECT removed_at IS NOT NULL FROM users WHERE id = $1`, guest).Scan(&removed); err != nil || !removed {
		t.Errorf("after the revoke and the grace, the removal pass kept the guest (%v)", err)
	}
}

// TestAnonymousViewsLeaveTheBoundAccountASlot: one budget of 3 views per
// link. On a full link bound to an account, people watching without an
// account get 2 (a third is refused) and the account still opens its view;
// the link then holds 3, and a second view of the account's is refused. An
// unbound link's anonymous watchers get all 3. A link claimed while 3 people
// were already watching still lets its account's first view in.
//
// 🔴 RED with the two counts kept apart (audit round 1): a third anonymous
// view opened, and the link reached 6 of the host's 8 view slots.
func TestAnonymousViewsLeaveTheBoundAccountASlot(t *testing.T) {
	s := &Server{}
	s.shareLive.sweep.Do(func() {}) // no sweep: this test opens views by hand
	var dones []func()
	defer func() {
		for _, d := range dones {
			d()
		}
	}()
	open := func(l sessionshare.Share) bool {
		_, done, ok := s.shareLiveOpen(context.Background(), l)
		if ok {
			dones = append(dones, done)
		}
		return ok
	}
	exp := time.Now().Add(time.Hour)

	bound := sessionshare.Share{ID: 7, Kind: sessionshare.KindFull, ExpiresAt: exp, RedeemedBy: 9}
	if !open(bound.ReadOnlyView()) || !open(bound.ReadOnlyView()) {
		t.Fatalf("two anonymous views of a bound link were refused")
	}
	if open(bound.ReadOnlyView()) {
		t.Errorf("a third anonymous view of a bound link opened; the account's slot is gone")
	}
	if !open(bound) {
		t.Errorf("the bound account's view was refused while 2 anonymous views were open")
	}
	if open(bound) {
		t.Errorf("a fourth view of the link (the account's second) opened past the budget of 3")
	}
	if v := s.shareWatching([]int64{7})[7]; v != (shareViews{Account: 1, Anonymous: 2}) {
		t.Errorf("the bound link's views: %+v; want {Account:1 Anonymous:2}", v)
	}

	unbound := sessionshare.Share{ID: 8, Kind: sessionshare.KindFull, ExpiresAt: exp}
	for i := 0; i < 3; i++ {
		if !open(unbound.ReadOnlyView()) {
			t.Fatalf("anonymous view %d of an unclaimed link was refused", i+1)
		}
	}
	if open(unbound.ReadOnlyView()) {
		t.Errorf("a fourth anonymous view of an unclaimed link opened")
	}
	claimed := unbound
	claimed.RedeemedBy = 9
	if !open(claimed) {
		t.Errorf("the account that claimed a link 3 people were watching could not open its view")
	}
	if open(claimed) {
		t.Errorf("that account's second view opened past the budget")
	}
}
