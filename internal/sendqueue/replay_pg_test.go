package sendqueue

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"testing"
	"time"
)

// RANDOM DAYS AT THE SEND QUEUE, WITH MUSTER DYING ANYWHERE IN THEM. Two musters
// share one real store. Messages are queued, cancelled and sent by hand, windows
// start and end turns, and either muster may stop at any point between reading a
// message and recording what became of it, or be so slow that the other takes
// its claim for dead. The windows are fakes that write down what really reached
// them, and every rule below is judged on that and never by asking the queue.
//
// A day is all in its seed: the same seed is the same day, and a failure prints
// the day and how to run it again.

const replaySeeds = 12

// The points at which a muster can stop.
var crashPoints = []string{"before the claim", "after the claim", "before the paste", "after the paste", "before the record", "after the record"}

// stopped is what a muster that dies throws, out of the middle of its pass.
type stopped struct{}

// dayMessage is what the day knows of one message.
type dayMessage struct {
	id        int64
	w         *dayWindow
	pastes    int
	cancelled bool
	// over: it is not waiting any more, whatever became of it.
	over bool
}

type dayWindow struct {
	target   Target
	busy     bool
	since    int64     // of its status, on its host's clock
	observed time.Time // on muster's
	// pasted is the status the window had at the latest paste, as the connection
	// to its host remembers it: gone when the muster that holds it stops.
	pasted int64
	// turn: something was pasted and the turn it starts has not ended. typed:
	// it was a person who did.
	turn, typed bool
}

type day struct {
	t       *testing.T
	seed    uint64
	rnd     *rand.Rand
	s       *PGStore
	c       *clock
	host    int64 // the hosts' clock
	windows []*dayWindow
	msgs    []*dayMessage
	pods    []*Dispatcher
	born    int
	log     []string
	reached map[string]int

	at     string // where the muster at work stops, "" for nowhere
	inside bool   // one muster is at work inside another's send
	byHand bool   // a person's Send now is at work
	lapse  func(where string, args ...any)
}

func (d *day) note(f string, a ...any) { d.log = append(d.log, fmt.Sprintf(f, a...)) }

func (d *day) fail(f string, a ...any) {
	d.t.Helper()
	for _, l := range d.log {
		d.t.Log(l)
	}
	d.t.Fatalf("seed %d: %s\nthe same day again: scripts/check-fast --db ./internal/sendqueue -run '^TestNothingIsSentTwiceOnRandomDays$/^seed_%d$'",
		d.seed, fmt.Sprintf(f, a...), d.seed)
}

func (d *day) one(n int) bool { return d.rnd.IntN(n) == 0 }

func (d *day) stop(point string) {
	if d.at == point && !d.inside {
		d.reached[point]++
		d.note("  it stops %s", point)
		panic(stopped{})
	}
}

// dayStore is the store as one muster uses it, which may stop around a write.
type dayStore struct {
	*PGStore
	d *day
}

func (s dayStore) Claim(ctx context.Context, id int64, now time.Time, c Claim) (Item, bool, error) {
	s.d.stop("before the claim")
	it, ok, err := s.PGStore.Claim(ctx, id, now, c)
	if ok {
		s.d.stopping(s.d.message(id), "after the claim")
	}
	return it, ok, err
}

func (s dayStore) Finish(ctx context.Context, id int64, by string, o Outcome, now time.Time) error {
	s.d.stopping(s.d.message(id), "before the record")
	err := s.PGStore.Finish(ctx, id, by, o, now)
	s.d.stop("after the record")
	return err
}

func (d *day) newPod() *Dispatcher {
	d.born++
	return &Dispatcher{Store: dayStore{d.s, d}, Probe: d.probe, Send: d.send, AsOwner: func(ctx context.Context, _ int64) context.Context { return ctx },
		IdleFor: idle, Now: d.c.now, Logger: log.New(io.Discard, "", 0), Instance: fmt.Sprint("muster-", d.born),
		// Real time decides nothing here: a claim lapses when the day says so.
		Lease: time.Hour, RenewEvery: time.Hour}
}

func (d *day) window(t Target) *dayWindow {
	for _, w := range d.windows {
		if w.target.Window == t.Window {
			return w
		}
	}
	d.fail("no window %s", t)
	return nil
}

func (d *day) message(id int64) *dayMessage {
	for _, m := range d.msgs {
		if m.id == id {
			return m
		}
	}
	d.fail("message %d was never queued", id)
	return nil
}

func (d *day) probe(_ context.Context, h Head) AgentState {
	w := d.window(h.Target)
	if w.busy {
		return AgentState{Why: "busy"}
	}
	return AgentState{Idle: true, Since: w.since, Observed: w.observed, Pasted: w.pasted}
}

// paste is the text arriving in the window. The rules are judged here.
func (d *day) paste(m *dayMessage) {
	d.t.Helper()
	d.note("  message %d arrives in %s", m.id, m.w.target.Window)
	if m.pastes++; m.pastes > 1 {
		d.fail("message %d arrived %d times", m.id, m.pastes)
	}
	if m.cancelled {
		d.fail("message %d arrived after its cancellation was accepted", m.id)
	}
	if !d.byHand {
		if m.w.busy || m.w.turn {
			d.fail("message %d arrived in the middle of a turn", m.id)
		}
		for _, x := range d.msgs {
			if x.w == m.w && x.id < m.id && !x.over {
				d.fail("message %d arrived before message %d, which was queued first", m.id, x.id)
			}
		}
	}
	m.over, m.w.pasted, m.w.turn, m.w.typed = true, m.w.since, true, false
}

func (d *day) send(_ context.Context, it Item, st AgentState) Outcome {
	m := d.message(it.ID)
	d.note("  sending message %d", m.id)
	d.stopping(m, "before the paste")
	if !d.inside && d.one(3) {
		// Meanwhile the other muster makes a pass, sometimes after this one was
		// so slow that its claim has run out.
		if d.one(2) {
			d.reached["a claim that ran out under a live send"]++
			d.note("  slowly: its claim runs out")
			d.lapse("id = $1", m.id)
			m.over = true
		}
		hand := d.byHand
		d.inside, d.byHand = true, false
		d.note("  meanwhile the other muster makes a pass")
		if _, err := d.pods[1].Tick(context.Background()); err != nil {
			d.fail("%v", err)
		}
		d.inside, d.byHand = false, hand
	}
	what := d.rnd.IntN(8)
	if what == 0 {
		d.note("  a person types into %s first", m.w.target.Window)
		if err := d.s.NotePaste(as(2), m.w.target, m.w.since); err != nil {
			d.fail("%v", err)
		}
		m.w.pasted, m.w.turn, m.w.typed = m.w.since, true, true
	}
	// What the connection to the host does before it lets a queued message
	// through (mirror.ExpectTurn): the window must be as it was decided on.
	if !d.byHand && (st.Since != m.w.since || st.Pasted != m.w.pasted) {
		d.reached["superseded"]++
		d.note("  superseded")
		return Outcome{Superseded: true, AfterSince: m.w.pasted, Detail: "superseded"}
	}
	switch what {
	case 1:
		d.reached["refused"]++
		d.note("  refused")
		m.over = true
		return Outcome{Detail: "refused"}
	case 2: // the host never answered, and it did arrive
		d.reached["unconfirmed"]++
		d.paste(m)
		d.stopping(m, "after the paste")
		return Outcome{MayHaveDelivered: true, Detail: "not confirmed"}
	}
	d.paste(m)
	d.stopping(m, "after the paste")
	return Outcome{Sent: true, Detail: "Sent."}
}

// stopping is stop once m is claimed: what muster was sending when it stopped is
// never queued again.
func (d *day) stopping(m *dayMessage, point string) {
	m.over = m.over || d.at == point && !d.inside
	d.stop(point)
}

// work is one muster doing something, and dying if the day says so. The one that
// died is replaced, and its claims run out some time later.
func (d *day) work(f func(p *Dispatcher)) {
	p := d.pods[0]
	defer func() {
		d.at, d.inside, d.byHand = "", false, false
		switch r := recover().(type) {
		case nil:
		case stopped:
			d.pods[0] = d.newPod()
			for _, w := range d.windows {
				// What a person typed before it started, it cannot know.
				w.pasted, w.turn = 0, w.turn && !w.typed
			}
		default:
			panic(r)
		}
	}()
	f(p)
}

func (d *day) turnEnds(w *dayWindow) {
	d.host++
	w.busy, w.turn, w.since, w.observed = false, false, d.host, d.c.now()
}

// agree holds what the queue says of every message against what happened to it.
func (d *day) agree() {
	d.t.Helper()
	for _, m := range d.msgs {
		it, err := d.s.Get(as(2), m.id)
		if err != nil {
			d.fail("%v", err)
		}
		if it.State == Sending || it.State == Failed && it.MayHaveDelivered {
			continue // which says that it is not known
		}
		if arrived := m.pastes > 0; arrived != (it.State == Sent) {
			d.fail("message %d is %s (may have been delivered: %v), and it arrived %d times", m.id, it.State, it.MayHaveDelivered, m.pastes)
		}
	}
}

// TestNothingIsSentTwiceOnRandomDays: a message arrives at most once, in the
// order it was queued, between turns, and never after a cancellation that was
// accepted; the queue never says of a message that it did or did not arrive when
// that is wrong; and it always goes on.
func TestNothingIsSentTwiceOnRandomDays(t *testing.T) {
	reached, ran := map[string]int{}, 0
	for seed := uint64(1); seed <= replaySeeds; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) { ran++; randomSends(t, seed, 70, reached) })
	}
	t.Logf("reached: %v", reached)
	// CONTROL, when all of them ran: the days went everywhere they can go.
	for _, p := range append([]string{"superseded", "refused", "unconfirmed", "cancelled", "sent by hand", "a claim that ran out under a live send"}, crashPoints...) {
		if ran == replaySeeds && reached[p] == 0 {
			t.Errorf("control: no day got to %q: %v", p, reached)
		}
	}
}

func randomSends(t *testing.T, seed uint64, steps int, reached map[string]int) {
	s, pool := pgStore(t)
	c := &clock{t: time.Now()}
	d := &day{t: t, seed: seed, rnd: rand.New(rand.NewPCG(seed, 1)), s: s, c: c, host: 1000, reached: reached}
	d.lapse = func(where string, args ...any) {
		if _, err := pool.Exec(authzAll(), `UPDATE send_queue SET lease_until = now() - interval '1 second' WHERE state = 'sending' AND `+where, args...); err != nil {
			d.fail("%v", err)
		}
	}
	for _, id := range []string{"@7", "@8"} {
		w := &dayWindow{target: win}
		w.target.Window = id
		d.turnEnds(w)
		d.windows = append(d.windows, w)
	}
	d.pods = []*Dispatcher{d.newPod(), d.newPod()}
	later := func(by time.Duration) { c.set(c.now().Add(by)) }
	// The claims of a muster that is gone, once they have run out.
	bury := func() { d.lapse("claimed_by <> $1 AND claimed_by <> $2", d.pods[0].Instance, d.pods[1].Instance) }
	tick := func(at string) {
		d.work(func(p *Dispatcher) {
			d.at = at
			if _, err := p.Tick(context.Background()); err != nil {
				d.fail("%v", err)
			}
		})
	}
	point := func() string {
		if d.one(2) {
			return ""
		}
		return crashPoints[d.rnd.IntN(len(crashPoints))]
	}
	for range steps {
		w := d.windows[d.rnd.IntN(len(d.windows))]
		switch d.rnd.IntN(12) {
		case 0, 1, 2:
			it, err := s.Enqueue(as(2), Item{Target: w.target, Body: "m", StepUpAt: c.now()})
			if errors.Is(err, ErrFull) {
				continue
			}
			if err != nil {
				d.fail("%v", err)
			}
			d.note("message %d is queued for %s", it.ID, w.target.Window)
			d.msgs = append(d.msgs, &dayMessage{id: it.ID, w: w})
		case 3:
			if len(d.msgs) == 0 {
				continue
			}
			m := d.msgs[d.rnd.IntN(len(d.msgs))]
			_, err := s.Cancel(as(2), m.id, c.now())
			if errors.Is(err, ErrNotCancellable) {
				continue
			}
			if err != nil {
				d.fail("%v", err)
			}
			d.reached["cancelled"]++
			d.note("message %d is cancelled", m.id)
			m.cancelled, m.over = true, true
		case 4:
			if len(d.msgs) == 0 {
				continue
			}
			m := d.msgs[d.rnd.IntN(len(d.msgs))]
			at := point()
			d.note("message %d: Send now", m.id)
			d.work(func(p *Dispatcher) {
				d.at, d.byHand = at, true
				_, _, err := p.SendNow(context.Background(), context.Background(), m.id, m.w.since, d.send)
				if err == nil {
					d.reached["sent by hand"]++
				} else if !errors.Is(err, ErrNotClaimed) {
					d.fail("%v", err)
				}
			})
		case 5, 6, 7:
			d.note("a pass")
			tick(point())
		case 8:
			d.note("a turn ends in %s", w.target.Window)
			d.turnEnds(w)
			later(idle)
		case 9:
			d.note("a turn starts in %s", w.target.Window)
			d.host++
			w.busy, w.since = true, d.host
		case 10:
			later(time.Duration(d.rnd.IntN(40)) * time.Second)
		case 11:
			d.note("the claims of the musters that are gone run out")
			bury()
		}
		d.agree()
	}
	// Then nothing goes wrong any more, and nothing is left waiting. A send may
	// still be superseded or refused, so there is time for many passes.
	d.note("a quiet evening")
	for range 20 * (len(d.msgs) + 1) {
		bury()
		for _, w := range d.windows {
			d.turnEnds(w)
		}
		later(idle)
		tick("")
		d.agree()
		left := 0
		for _, m := range d.msgs {
			if it, err := s.Get(as(2), m.id); err != nil {
				d.fail("%v", err)
			} else if it.State.Open() {
				left++
			}
		}
		if left == 0 {
			return
		}
	}
	d.fail("messages are still waiting after a quiet evening")
}
