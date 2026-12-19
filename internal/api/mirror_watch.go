package api

import (
	"context"
	"errors"
	"time"
)

// mirrorWatchGrace is how long a mirror read (awaitMirrorWatch) waits, once
// its context has ended, for the host's watch to return before it gives up on
// it and returns what it has.
const mirrorWatchGrace = time.Second

// errMirrorWatchPanicked is a mirror read's error when its watch panicked
// (logged, recovered).
var errMirrorWatchPanicked = errors.New("mirror watch panicked")

// awaitMirrorWatch is a bounded read of a host's transcript: it runs watch (a
// Mirror.WatchWindow under ctx) in its own goroutine and waits for it. Every
// signal on got (a batch arrived) re-arms a quiet timer of focusTailQuiet;
// the first wait is first. When the stream goes quiet, onQuiet (if any) runs
// and ctx is cancelled (cancel must be ctx's). It returns watch's error once
// watch returns.
//
// 🔴 IT RETURNS WHEN CTX ENDS, WHETHER OR NOT WATCH DOES. The reads it serves
// (mirrorRead, umWatchFrom) once left their loop only when the watch
// returned, so a watch that ignored its context, or one that PANICKED (its
// goroutine was recovered and never signalled), hung the caller — an
// attention_ask, a chief nudge — forever. Now: mirrorWatchGrace after ctx is
// done it returns ctx's error and leaves the watch behind, and a panicked
// watch is errMirrorWatchPanicked at once. The caller's callback must then
// stop touching what it returned: check ctx.Err() under the caller's lock.
//
// The watch goroutine never blocks on its way out: done is buffered for its
// one send, which runs only AFTER a panic has been recovered and logged.
func (s *Server) awaitMirrorWatch(ctx context.Context, cancel context.CancelFunc, what string, first time.Duration, got <-chan struct{}, onQuiet func(), watch func() error) error {
	done := make(chan error, 1)
	go func() {
		err := errMirrorWatchPanicked
		defer func() { done <- err }()
		defer recoverGoroutine(s.logger, what)
		err = watch()
	}()
	quiet := time.NewTimer(first)
	defer quiet.Stop()
	ended := ctx.Done()
	var grace <-chan time.Time
	for {
		select {
		case err := <-done:
			return err
		case <-got:
			quiet.Reset(focusTailQuiet)
		case <-quiet.C:
			if onQuiet != nil {
				onQuiet()
			}
			cancel()
		case <-ended:
			ended = nil
			t := time.NewTimer(mirrorWatchGrace)
			defer t.Stop()
			grace = t.C
		case <-grace:
			s.logger.Printf("%s: the host's watch had not returned %v after its read ended (%v); left behind", what, mirrorWatchGrace, ctx.Err())
			return ctx.Err()
		}
	}
}
