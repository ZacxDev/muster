package api

import (
	"context"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
)

// ContentMediaSweepInterval is how often the content-media sweep runs (its
// first pass at boot). An hour: what it deletes can no longer be posted, so
// nothing waits on it; it only keeps the bucket from growing.
const ContentMediaSweepInterval = time.Hour

// contentMediaSweepBatch bounds the entries one pass reads; a pass that fills
// it runs again at once (up to contentMediaSweepRounds), so a backlog drains
// without one unbounded query.
const (
	contentMediaSweepBatch  = 200
	contentMediaSweepRounds = 50
)

// RunContentMediaSweep runs sweepContentMedia now and every interval (0:
// ContentMediaSweepInterval) until ctx ends. It returns at once without a
// content store or an object store.
//
// Content-set media are kept under uploads.ContentMediaPrefix, which no
// lifecycle rule may expire (the boot refuses one), so THIS is what deletes
// them. Unguarded at replicas > 1: deleting an object twice is a no-op, and
// the mark is conditional on the binding it listed.
func (s *Server) RunContentMediaSweep(ctx context.Context, interval time.Duration) {
	if _, ok := s.contentStore(); !ok || s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		return
	}
	if interval <= 0 {
		interval = ContentMediaSweepInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.sweepContentMedia(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// sweepContentMedia is one pass: every entry ContentMediaToPurge lists (no
// post can need its media any more) has its objects deleted, THEN is marked.
// An entry whose deletes fail is left unmarked, so the next pass tries again.
// It reports how many entries it marked.
func (s *Server) sweepContentMedia(ctx context.Context, now time.Time) int {
	ps, ok := s.contentStore()
	if !ok || s.ext.Uploads == nil || s.ext.Uploads.Objects == nil {
		return 0
	}
	sys := authz.System(ctx)
	marked := 0
	for round := 0; round < contentMediaSweepRounds && ctx.Err() == nil; round++ {
		list, err := ps.ContentMediaToPurge(sys, now, contentMediaSweepBatch)
		if err != nil {
			s.logger.Printf("plugins: content media sweep: the entries could not be read: %v", err)
			return marked
		}
		progressed := false
		for _, p := range list {
			failed := false
			for _, key := range p.Keys {
				if err := s.ext.Uploads.Objects.Delete(sys, key); err != nil {
					s.logger.Printf("plugins: content media sweep: entry %d: delete %s: %v (tried again next pass)", p.EntryID, key, err)
					failed = true
				}
			}
			if failed {
				continue
			}
			ok, err := ps.MarkContentMediaPurged(sys, p.EntryID, p.BoundAt)
			if err != nil {
				s.logger.Printf("plugins: content media sweep: entry %d: mark: %v", p.EntryID, err)
				continue
			}
			if ok {
				marked++
				progressed = true
			}
		}
		// a short batch is the end; a full one with nothing marked is a
		// batch of failures, which another round would only repeat
		if len(list) < contentMediaSweepBatch || !progressed {
			break
		}
	}
	if marked > 0 {
		s.logger.Printf("plugins: content media sweep: deleted the media of %d entr(y/ies) no post can need any more", marked)
	}
	return marked
}
