package api

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/sessionshare"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// POINTING AN ENDED LINK AT THIS WINDOW (migration 0224; docs/auth.md
// "Sharing one session", docs/mirroring.md "Sharing a session").
//
// A link names one window for good, and a tmux restart or a reboot ends it
// (sessionShareEnded: the one liveness rule every share door uses). Operator
// decision: it still ends, safely — but a link that ended BECAUSE ITS WINDOW
// WENT AWAY (ended_at; not revoked, not expired) stays on the Share page of
// its session, under "Links that stopped when their window went away", for
// the rest of its lifetime, and its owner can point it at the window that
// page is for with one press: the SAME address keeps working, bound to the
// SAME account, until the SAME expiry.
//
// The scope, and why:
//
//   - THE OWNER ONLY, as themselves: the route is the owner's (a browser
//     session, same-origin), and the store reads and locks the link under
//     the caller's row-level security, so another owner's id is not found.
//   - THE SAME HOST AND THE SAME TMUX SESSION NAME (sessionshare
//     ErrOtherSession). The page lists only the links made on its own host
//     and session, and the owner presses the button on the Share page of the
//     window they mean: a restart recreates the session under its name, and
//     the person holding the link was given "this session" — never a session
//     on another computer, which re-pointing could otherwise move it to.
//   - THE WINDOW THE OWNER SAW: the form carries the tmux server its page was
//     drawn under, as making a link does, so a page drawn before another
//     restart points nothing at a window nobody looked at.
//   - A FRESH SIGN-IN (sessionShareRepointGate, requireFreshSignIn): the
//     press hands a window — for a full-access link, typing into it — to
//     whoever holds an old link, so a stolen session cookie must not be
//     enough. The same step-up as minting an access key.
//   - NEVER LONGER, NEVER REVIVED: the expiry is the link's own (re-pointing
//     extends nothing), and a revoked, expired or already re-pointed link is
//     not re-pointable (sessionshare.Share.RepointableAt).
//   - 🔴 A NEW ROW, NOT A MOVED ONE: the store writes a new row for the new
//     window and retires the old one (the token's hash moves over), so a share
//     id names one window for good. Every door then follows the new binding
//     by reading the row it is handed — the link door (ByToken), a grant's
//     (MyGrants, MyGrantsOn), the preview gateway's check (LiveOwnedAmong) and
//     a preview code (plugins RedeemHandoff, by share id) — and nothing minted
//     for the old window (a preview code or cookie, an open view, a guest's
//     /shared/<id>) can reach the new one. TestEveryShareDoorFollowsARepoint
//     is that ledger.
//   - AUDITED: session.share.repoint, the owner's row, on the new link's
//     object, naming the one it replaced and the window it was on.
//
// The guest account a full-access link is bound to is kept while the link is
// re-pointable (sessionshare guestEnded), so the account that joined can
// type again after the re-point.
// ---------------------------------------------------------------------------

// sessionShareRepointPath is the button's route, under the link's id.
const sessionShareRepointPath = sessionSharesPath + "/{id}/repoint"

// The re-point's words.
const (
	// SessionShareRepointStepUp is the refusal of a stale sign-in.
	SessionShareRepointStepUp = "Pointing a link at this window needs a recent sign-in. Confirm it's you, then press it again."
	// SessionShareRepointGone is the answer for a link that is not one of the
	// caller's re-pointable links on this session.
	SessionShareRepointGone = "This link can no longer be pointed at this window: it was revoked, it expired, or it already works again."
	// SessionShareRepointBoundRemoved: the link was bound to an account muster
	// has removed (a guest, after its links ended under the old rule), so
	// nobody could type through it again.
	SessionShareRepointBoundRemoved = "This link can't be pointed at this window: the account it was made for no longer exists. Revoke it and make a new link."
	// SessionShareRepointTooMany: the window already has as many live links
	// as it can.
	SessionShareRepointTooMany = "This window already has as many links as it can. Revoke one first."
)

// SessionShareRepointStepUpWhy is the confirm dialog's sentence.
func SessionShareRepointStepUpWhy() string {
	return "Pointing a link at this window needs a sign-in from the last " + stepup.WindowText() + "."
}

// sessionShareRepointGate is the re-point's step-up (stepup_gate.go's
// ledger). A refused plain form gets the Share page again, with the refusal
// and the dialog.
var sessionShareRepointGate = freshGate{route: "POST " + sessionShareRepointPath, refusal: SessionShareRepointStepUp, why: SessionShareRepointStepUpWhy,
	page: func(s *Server, w http.ResponseWriter, r *http.Request, msg string) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
		_ = r.ParseForm()
		s.renderSessionSharesStatus(w, r, http.StatusForbidden, msg, nil)
	}}

// handleSessionShareRepoint is POST /session-shares/{id}/repoint (host,
// session, window, tmux_server): the owner's ended link id now shows the
// window this Share page is for. Behind requireFreshSignIn.
func (s *Server) handleSessionShareRepoint(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	if err := r.ParseForm(); err != nil {
		stepup.Abandon(r.Context())
		http.Error(w, "the request is too large", http.StatusRequestEntityTooLarge)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	_, e, ok := s.sessionShareTarget(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	// 🔴 THE WINDOW THE OWNER SAW (as handleSessionShareCreate's).
	if r.PostFormValue("tmux_server") != e.TmuxServer {
		stepup.Abandon(r.Context())
		s.renderSessionSharesStatus(w, r, http.StatusConflict, ui.SessionShareWindowChanged, nil)
		return
	}
	l, err := s.ext.SessionShares.Repoint(r.Context(), id, sessionshare.Target{Host: e.Host, Session: e.Session, Window: e.Window, TmuxServer: e.TmuxServer})
	switch {
	case errors.Is(err, sessionshare.ErrNotRepointable), errors.Is(err, sessionshare.ErrOtherSession):
		// Not the caller's, revoked, expired, already re-pointed, or made for
		// another session: one answer.
		s.renderSessionSharesStatus(w, r, http.StatusNotFound, SessionShareRepointGone, nil)
		return
	case errors.Is(err, sessionshare.ErrBoundAccountRemoved):
		s.renderSessionSharesStatus(w, r, http.StatusConflict, SessionShareRepointBoundRemoved, nil)
		return
	case errors.Is(err, sessionshare.ErrTooMany):
		s.renderSessionSharesStatus(w, r, http.StatusConflict, SessionShareRepointTooMany, nil)
		return
	case errors.Is(err, sessionshare.ErrNoTmuxServer):
		s.renderSessionSharesStatus(w, r, http.StatusConflict, "", nil)
		return
	case err != nil:
		s.logger.Printf("session share: point link %d at %s/%s%s: %v", id, e.Host, e.Session, e.Window, err)
		http.Error(w, "the link could not be pointed at this window just now; retry shortly", http.StatusServiceUnavailable)
		return
	}
	// The old row's views ended with its window; nothing it admitted outlives
	// it (paranoia: a view registered under its id is ended now).
	s.shareLiveClose(id, errSessionShareEnded)
	s.logger.Printf("session share: link %d now shows %s/%s%s as link %d", id, e.Host, e.Session, e.Window, l.ID)
	http.Redirect(w, r, sessionSharesPageQuery(e), http.StatusSeeOther)
}
