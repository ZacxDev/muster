package errlog

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Recorder is how a chokepoint hands in an event: Record never blocks and
// never fails the caller. Events wait in a bounded queue (QueueSize) and one
// goroutine (Run) writes them, coalescing repeats into one count; past the
// bound an event is dropped and counted (Dropped). Nil-safe: a nil
// *Recorder records nothing.
type Recorder struct {
	version string
	logf    func(string, ...any)
	ch      chan Event
	dropped atomic.Int64
	pending sync.WaitGroup
	// onWrite, when set (tests and internal/api's reporting), is called after
	// each batch is written.
	onWrite func()
}

// QueueSize bounds the events waiting to be written.
const QueueSize = 1024

// batchMax bounds one write's events (after coalescing, fewer rows).
const batchMax = 256

// writeTimeout bounds one batch's write.
const writeTimeout = 5 * time.Second

// NewRecorder is a recorder stamping every event with version (this muster's
// build), logging a failed write through logf (nil: none).
func NewRecorder(version string, logf func(string, ...any)) *Recorder {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Recorder{version: version, logf: logf, ch: make(chan Event, QueueSize)}
}

// Record hands e in. It returns at once: e is queued, or dropped and counted
// when the queue is full.
func (r *Recorder) Record(e Event) {
	if r == nil {
		return
	}
	if e.Version == "" {
		e.Version = r.version
	}
	if e.At.IsZero() {
		e.At = time.Now()
	}
	r.pending.Add(1)
	select {
	case r.ch <- e:
	default:
		r.pending.Done()
		r.dropped.Add(1)
	}
}

// Dropped is how many events were dropped because the queue was full.
func (r *Recorder) Dropped() int64 {
	if r == nil {
		return 0
	}
	return r.dropped.Load()
}

// Flush waits until every event handed in so far is written (or its write
// failed): the tests' hook.
func (r *Recorder) Flush() {
	if r != nil {
		r.pending.Wait()
	}
}

// Run writes the queue to store until ctx ends. One Run per Recorder.
func (r *Recorder) Run(ctx context.Context, store Store) {
	for {
		var first Event
		select {
		case <-ctx.Done():
			return
		case first = <-r.ch:
		}
		batch := []Event{first}
	drain:
		for len(batch) < batchMax {
			select {
			case e := <-r.ch:
				batch = append(batch, e)
			default:
				break drain
			}
		}
		r.write(ctx, store, batch)
	}
}

// write coalesces batch and writes it.
func (r *Recorder) write(ctx context.Context, store Store, batch []Event) {
	defer r.pending.Add(-len(batch))
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	if _, err := store.Record(wctx, Coalesce(batch)); err != nil {
		r.logf("error log: %d event(s) not recorded: %v", len(batch), err)
	}
	if r.onWrite != nil {
		r.onWrite()
	}
}

// Coalesce folds events that are the same failure at the same versions and
// origin (the same kind, location and message) into one, its Count their sum
// and its At the latest. Order is first seen.
func Coalesce(events []Event) []Event {
	type key struct{ src, kind, loc, msg, v, mv, cv, origin string }
	idx := map[key]int{}
	var out []Event
	for _, e := range events {
		k := key{e.Source, e.Kind, e.Location, e.Message, e.Version, e.MirrorVersion, e.ClaudeVersion, e.Origin}
		if i, ok := idx[k]; ok {
			out[i].Count += max(e.Count, 1)
			if e.At.After(out[i].At) {
				out[i].At = e.At
			}
			continue
		}
		e.Count = max(e.Count, 1)
		idx[k] = len(out)
		out = append(out, e)
	}
	return out
}

// ---------------------------------------------------------------------------
// The process's recorder, for the chokepoints that have no server at hand (a
// goroutine's recover, a supervised loop's): set once at boot.

var defaultRecorder atomic.Pointer[Recorder]

// SetDefault makes r the recorder Report hands events to (nil: none).
func SetDefault(r *Recorder) { defaultRecorder.Store(r) }

// Default is the recorder SetDefault installed, or nil.
func Default() *Recorder { return defaultRecorder.Load() }

// Report hands e to the default recorder; nothing when none is set.
func Report(e Event) { Default().Record(e) }

// PanicEvent is the event for a recovered panic: kind "<what>.panic", the
// panic's value as its message, and the panicking function as its location
// (PanicLocation of stack).
func PanicEvent(source, what string, rec any, stack []byte) Event {
	return Event{Source: source, Kind: what + ".panic", Message: panicText(rec), Location: PanicLocation(stack)}
}

func panicText(rec any) string {
	switch v := rec.(type) {
	case error:
		return v.Error()
	case string:
		return v
	}
	return strings.TrimSpace(strings.SplitN(fmt.Sprint(rec), "\n", 2)[0])
}

// PanicLocation is the function that panicked, read off a debug.Stack():
// the first frame after the runtime's own panic frames, its module prefix
// cut ("internal/api.(*Server).handleX"). No file or line: those move from
// one build to the next, and the group must not.
func PanicLocation(stack []byte) string {
	lines := strings.Split(string(stack), "\n")
	afterPanic := false
	for _, l := range lines {
		if strings.HasPrefix(l, "\t") || l == "" || strings.HasPrefix(l, "goroutine ") {
			continue
		}
		fn := l
		if i := strings.LastIndex(fn, "("); i > 0 && strings.HasSuffix(fn, ")") {
			fn = fn[:i]
		}
		if strings.HasPrefix(fn, "panic") || strings.HasPrefix(fn, "runtime.") {
			afterPanic = afterPanic || strings.HasPrefix(fn, "panic")
			continue
		}
		if !afterPanic {
			continue
		}
		return trimModule(fn)
	}
	return ""
}

// trimModule cuts the module path off a function name.
func trimModule(fn string) string {
	const mod = "github.com/ZacxDev/muster/"
	return strings.TrimPrefix(fn, mod)
}
