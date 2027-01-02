package api

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// AN OFFICER TYPE'S CHARTER SUMMARY, KEPT CURRENT (operator: "use the scale
// down model to extract that from the charter and update it whenever the
// charter updates"). The rules are the store's (builtin charter_summary.go);
// this is the loop that runs them and the model they call:
//
//   - ASYNC. A charter write never waits for the model: every writer in
//     this server — the page's Save, the admin API's type put, a team's type
//     put, the declared-officer create and update — kicks the loop
//     (kickCharterSummaries), and the page says "Summary is being written…"
//     until the summary for its version is stored.
//   - PERIODIC AND AT BOOT. A kick wakes only this replica's loop, so the
//     loop also runs every charterSummaryInterval and once at start: a write
//     another replica made, and a type with a charter but no summary (made
//     before 0194), are picked up there, and a failed one is retried after
//     the store's back-off.
//   - THE OWNER'S OWN KEY. ext.CharterSummarizer is the focus summarizer's
//     client (focus.ScaleDown.SummarizeCharter: the same model, MUSTER_FOCUS_
//     MODEL, on credentials.Plane.OpenRouterKey), called acting as the type's
//     owner. An owner with no key gets no summary, and the page says nothing
//     about one (charterSummaryState).
// ---------------------------------------------------------------------------

// CharterSummarizer writes a charter's plain-language summary on owner's
// model key (focus.ScaleDown).
type CharterSummarizer interface {
	SummarizeCharter(ctx context.Context, owner int64, charter string) (string, error)
	// CanSummarize is nil when owner has a key to summarise with
	// (focus.ErrNoKey when not).
	CanSummarize(ctx context.Context, owner int64) error
}

var _ CharterSummarizer = (*focus.ScaleDown)(nil)

// charterSummaryInterval is how often the loop looks for due types besides
// its kicks.
const charterSummaryInterval = 2 * time.Minute

// charterSummaryKicks is the loop's wake channel (one buffered slot: a kick
// while one is pending is the same kick).
func (s *Server) charterSummaryKicks() chan struct{} {
	s.charterKickOnce.Do(func() { s.charterKick = make(chan struct{}, 1) })
	return s.charterKick
}

// kickCharterSummaries asks the loop to run a pass now (a charter changed).
// It never blocks.
func (s *Server) kickCharterSummaries() {
	select {
	case s.charterSummaryKicks() <- struct{}{}:
	default:
	}
}

// charterSummaryOn reports whether summaries are written at all here.
func (s *Server) charterSummaryOn() bool {
	return s.officerStore != nil && s.ext.CharterSummarizer != nil
}

// RunCharterSummaries writes due charter summaries at once, on every kick and
// every interval (<= 0: charterSummaryInterval) until ctx ends. Nothing
// without the officer store and a summarizer. Started by internal/cmd/server
// beside the other background loops; unguarded at replicas > 1, since a pass
// claims each version before it calls the model (ClaimCharterSummaries).
func (s *Server) RunCharterSummaries(ctx context.Context, interval time.Duration) {
	if !s.charterSummaryOn() {
		return
	}
	if interval <= 0 {
		interval = charterSummaryInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	kicks := s.charterSummaryKicks()
	for {
		s.charterSummaryPass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-kicks:
		}
	}
}

// charterSummaryPass is one pass over every owner's due types (the system
// scope: the store claims across owners), each summarised acting as its own
// owner, on its owner's key.
func (s *Server) charterSummaryPass(ctx context.Context) builtin.CharterSummaryPass {
	sum := s.ext.CharterSummarizer
	pass, err := s.officerStore.SummarizeCharters(authz.System(ctx), s.officerNow, builtin.CharterSummaryBatch,
		func(_ context.Context, owner int64, charter string) (string, error) {
			text, err := sum.SummarizeCharter(s.officerPrincipal(ctx, owner), owner, charter)
			if errors.Is(err, focus.ErrNoKey) {
				// Not an attempt: no call was made (builtin.ErrNoSummaryKey).
				return "", fmt.Errorf("%w: %v", builtin.ErrNoSummaryKey, err)
			}
			return text, err
		})
	if err != nil {
		s.logger.Printf("officers: charter summaries: %v", err)
	}
	s.logCharterSummaryPass(pass)
	return pass
}

// logCharterSummaryPass logs what one pass did.
//
// 🔴 A MISSING KEY IS SAID ONCE PER OWNER, NOT ONCE PER TYPE PER PASS. An
// owner with no model key is a deliberate configuration; logging each of its
// types as "failed" every CharterSummaryNoKeyWait read like a fault on an
// install that chose to run without one. The note is forgotten when one of
// the owner's summaries is written, so a key removed later is said again.
func (s *Server) logCharterSummaryPass(pass builtin.CharterSummaryPass) {
	for _, j := range pass.Failed {
		s.logger.Printf("officers: the summary of type %s (owner %d) at version %d failed; its previous summary is kept", j.Key, j.Owner, j.Version)
	}
	for _, j := range pass.NoKey {
		if _, said := s.charterNoKeyLogged.LoadOrStore(j.Owner, true); !said {
			s.logger.Printf("officers: owner %d has no model key: its officer types' charters get no summary until one is added (said once)", j.Owner)
		}
	}
	for _, j := range pass.Written {
		s.charterNoKeyLogged.Delete(j.Owner)
		s.logger.Printf("officers: summarised type %s (owner %d) at version %d", j.Key, j.Owner, j.Version)
	}
}

// charterSummaryShow is what an officer page's head says of its charter's
// summary.
type charterSummaryShow int

const (
	// summaryNone: say nothing (no charter, no key, or a failure with no
	// earlier summary to show).
	summaryNone charterSummaryShow = iota
	// summaryCurrent: the summary of its current charter.
	summaryCurrent
	// summaryPending: none for this version yet, and one is being written
	// (an earlier version's is shown with it when there is one).
	summaryPending
	// summaryEarlier: this version's failed; an earlier version's is shown.
	summaryEarlier
)

// charterSummaryState is THE rule for what the head shows of c's summary:
// canWrite is whether one can be written for its owner here (a summarizer
// and the owner's key).
func charterSummaryState(c builtin.Charter, canWrite bool) charterSummaryShow {
	switch {
	case c.Text == "":
		return summaryNone
	case c.SummaryCurrent():
		return summaryCurrent
	case c.SummaryFailed || !canWrite:
		if c.Summary != "" {
			return summaryEarlier
		}
		return summaryNone
	}
	return summaryPending
}

// canSummarizeFor reports whether a summary can be written for owner here.
func (s *Server) canSummarizeFor(ctx context.Context, owner int64) bool {
	if !s.charterSummaryOn() {
		return false
	}
	err := s.ext.CharterSummarizer.CanSummarize(s.officerPrincipal(ctx, owner), owner)
	if err != nil && !errors.Is(err, focus.ErrNoKey) {
		s.logger.Printf("officers: read owner %d's model key for a charter summary: %v", owner, err)
	}
	return err == nil
}
