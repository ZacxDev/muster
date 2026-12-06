package api

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// ---------------------------------------------------------------------------
// GUEST REMOVAL (migration 0218; docs/auth.md "Full-access links and guest
// accounts"). A guest account is made for a full-access link and reaches
// nothing but the links bound to it, so once every one of them has ended —
// expired, revoked, or its window closed (sessionShareEnded records that the
// moment muster sees it) — the account is removed: its GoTrue user deleted,
// its email and sign-in cleared, its sessions ended, and one audit row
// written for each owner whose link it held.
//
// THE BOUND: a guest is removed within GuestCleanupGrace + GuestCleanupInterval
// (1 h 10 min) of its last link ending, while GoTrue answers for it and fewer
// than guestCleanupPages * guestCleanupBatch (2000) guests are due. A window that
// closes while its computer is offline is not seen to close (the one liveness
// rule every share door uses counts an offline host's link as live), so such a
// link ends at the latest at its expiry, 7 days at most.
//
// WHY A GRACE: a link ends for reasons the owner did not mean — a tmux
// restart ends every link on that computer — and within the hour the owner can
// send the same person a new link, which they redeem with the account they
// have (POST /shared/redeem) instead of making another.
// ---------------------------------------------------------------------------

const (
	// GuestCleanupInterval is how often the loop looks for guests to remove.
	GuestCleanupInterval = 10 * time.Minute
	// GuestCleanupGrace is how long after its last link ends a guest is kept.
	GuestCleanupGrace = time.Hour
	// guestCleanupBatch bounds the guests one read lists.
	guestCleanupBatch = 100
	// guestCleanupPages bounds the reads one pass makes: at most
	// guestCleanupPages * guestCleanupBatch guests are tried per pass.
	guestCleanupPages = 20
)

// RunGuestCleanup removes the guests due (guestCleanupPass), at start and
// every interval, until ctx ends. It returns at once without GoTrue or session
// links: a guest is made only in GoTrue mode, through a full-access link.
func (s *Server) RunGuestCleanup(ctx context.Context, interval time.Duration) {
	if s.gt == nil || s.ext.SessionShares == nil {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.guestCleanupPass(ctx, GuestCleanupGrace, guestCleanupBatch)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// guestCleanupPass removes the guests due under grace, batch at a time in id
// order, and returns how many it removed. It pages by id (each read starts
// above the last id tried), so a guest whose removal fails — GoTrue refusing
// that one user — is passed over until the next pass rather than read again,
// and never keeps the guests after it waiting. At most guestCleanupPages reads.
func (s *Server) guestCleanupPass(ctx context.Context, grace time.Duration, batch int) int {
	n := 0
	var after int64
	for page := 0; page < guestCleanupPages && ctx.Err() == nil; page++ {
		due, err := s.ext.SessionShares.GuestsDue(ctx, grace, after, batch)
		if err != nil {
			s.logger.Printf("guest cleanup: listing the guests due: %v", err)
			return n
		}
		for _, id := range due {
			if s.removeGuest(ctx, id, grace) {
				n++
			}
			after = id
		}
		if len(due) < batch {
			return n
		}
	}
	return n
}

// removeGuest removes guest id (sessionshare RemoveGuest, which re-checks it
// under the row's lock) and ends its sessions in this process; true when it
// was removed.
func (s *Server) removeGuest(ctx context.Context, id int64, grace time.Duration) bool {
	g, err := s.ext.SessionShares.RemoveGuest(ctx, id, grace, func(ctx context.Context, sub string) error {
		if sub == "" {
			return nil
		}
		dctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		err := s.gt.Client.AdminDeleteUser(dctx, "muster-server", sub)
		// Already gone: a removal that deleted it and then failed to commit.
		var ae *gotrue.APIError
		if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
			return nil
		}
		return err
	})
	switch {
	case errors.Is(err, sessionshare.ErrGuestNotDue):
		return false
	case err != nil:
		s.logger.Printf("guest cleanup: removing guest %d: %v (kept; the next pass tries again)", id, err)
		return false
	}
	// The row is disabled with its cutoff moved, which every process reads
	// within its sweep (runDisableSweep); this one ends the guest's open
	// requests now and drops its cached row, so its next request reads none.
	s.gt.forgetUser(id)
	s.gt.setDisabled(id, true)
	s.logger.Printf("guest cleanup: removed guest %d (its links all ended; %d owner(s) told)", g.ID, len(g.Owners))
	return true
}
