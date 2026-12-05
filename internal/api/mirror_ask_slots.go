package api

import (
	"time"
)

// ---------------------------------------------------------------------------
// A HOST'S QUESTION WATCHES TAKE AT MOST askWatchPerHost OF ITS WATCH SLOTS,
// TAKING TURNS (an operator decision: "Cap question watches").
//
// A host serves at most mirror.MaxWatchesPerHost (8) transcript streams at
// once, and the hub counts them per host connection — one owner's host
// (mirror's hostKey{owner, host}). Every rendered view of the host's windows,
// every session link's view (/w/{token}), every open-question scan read
// (mirror_ask_scan.go) and every question watch (runAskWatch) is one of them.
// A question watch used to run for as long as its question was open, one per
// session and with no bound: an owner with eight or more sessions waiting on
// questions filled every slot the moment muster restarted, and every person
// opening a view of that host — the owner's own page and every session link —
// was refused ErrTooManyWatches until questions were answered.
//
// 🔴 THE BUDGET, IN ONE PLACE. Of one host's mirror.MaxWatchesPerHost slots,
// muster's own reads take at most
//
//	askScanPerHost (2, the scan) + askWatchPerHost (4, question watches) = 6
//
// so those two never take more than mirror.MaxWatchesPerHost - askViewSlots,
// and at least askViewSlots (2) stay free — 4 while no scan read is running,
// which is nearly always (a scan read is one short read of a window that has
// just started waiting). TestTheWatchBudgetLeavesViewsTheirSlots fails if
// either constant is raised past that.
//
// 🔴 NOT EVERY INTERNAL READ IS IN THIS BUDGET. Other short reads of a
// window's transcript use the same slots uncounted: the question log
// (ask_log.go), chief nudges (chief_nudge.go) and the chief's tools
// (focus.go, user_messages.go), each bounded by its own timeout (up to 30 s).
// So the free slots are shared by people's views AND those reads: while they
// hold the last ones, a view can still be refused for those seconds. What
// this budget removes is the refusal that lasted as long as questions stayed
// open.
//
// 🔴 NO QUESTION IS STARVED: SESSIONS TAKE TURNS. Past askWatchPerHost the
// sessions wanting a watch queue, first come first served, per host. A session
// holding a slot gives it up once it has held it askWatchTurn AND another
// session is queued (it is checked every askWatchRetry), then queues again
// behind the others. So a session queued behind p others is given a slot after
// at most p other grants: within ceil((p+1)/askWatchPerHost) turns of at most
// askWatchTurn + askWatchRetry each. With 9 sessions waiting that is at most
// 2 turns (64 s); with 20, 4 turns (128 s). No session waits at all while a
// host has at most askWatchPerHost sessions with questions, which is what it
// did before. TestQuestionWatchesTakeTurns pins the bound.
//
// WHAT A SESSION WAITING ITS TURN LOSES, AND WHAT IT KEEPS. A question watch
// reads the transcript for the call's result (an answer or a dismissal, typed
// in the terminal or by muster). While queued, its session is NOT streamed,
// so such a result is recorded only when its turn comes: the watch then opens
// from the transcript's start (a Reset backfill of its newest
// mirror.MaxBackfillEvents events), finds the result and resolves the
// question. Until then its card still offers an answer (typing it finds no
// picker and says so) or, answered from muster, says "typing". Everything that
// reads the host's LISTING rather than the transcript goes on while queued:
// the session is still marked seen (so its question never ages out), and one
// gone from its host for askGoneGrace still expires.
//
// The one thing a turn cannot recover: a result written more than
// mirror.MaxBackfillEvents events (or mirror.BackfillWindow bytes) before its
// session's turn came is past the backfill, so the question stays open until
// its session asks a newer one
// (which supersedes it), goes away (askGoneGrace), or the person answers or
// dismisses the card (the host then finds no picker).
// ---------------------------------------------------------------------------

const (
	// askWatchPerHost bounds one host's concurrent question watches.
	askWatchPerHost = 4
	// askWatchTurn is how long a question watch holds its slot before it
	// gives it up to a queued session (only when one is queued).
	askWatchTurn = 30 * time.Second
	// askViewSlots is the least of a host's watch slots the scan and the
	// question watches leave free when both use all of theirs (shared by
	// people's views and the uncounted short reads above): askScanPerHost + askWatchPerHost + askViewSlots ≤
	// mirror.MaxWatchesPerHost (TestTheWatchBudgetLeavesViewsTheirSlots).
	askViewSlots = 2
)

// askSlots is the question watches' share of each host's watch slots: who
// holds one (and since when), and who is queued for one, first come first
// served. Guarded by askWatchers.mu.
type askSlots struct {
	since   map[askWatchKey]time.Time
	holding map[askScanHost]int
	queue   map[askScanHost][]askWatchKey
	// wake is signalled when a queued session is given a slot.
	wake map[askWatchKey]chan struct{}
}

func askWatchHost(k askWatchKey) askScanHost { return askScanHost{k.owner, k.host} }

// clockNow is the slots' clock (tests replace it).
func (w *askWatchers) clockNow() time.Time {
	if w.clock != nil {
		return w.clock()
	}
	return time.Now()
}

func (w *askWatchers) turnLocked() time.Duration {
	if w.turn > 0 {
		return w.turn
	}
	return askWatchTurn
}

// slotWant asks for a slot for k's watch: granted when k holds one (now, or
// given one since it queued); otherwise k is queued (once) and wake is
// signalled when it is given one.
func (w *askWatchers) slotWant(k askWatchKey) (granted bool, wake <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sl := &w.slots
	if sl.since == nil {
		sl.since, sl.holding = map[askWatchKey]time.Time{}, map[askScanHost]int{}
		sl.queue, sl.wake = map[askScanHost][]askWatchKey{}, map[askWatchKey]chan struct{}{}
	}
	if _, held := sl.since[k]; held {
		return true, nil
	}
	ch := sl.wake[k]
	if ch == nil {
		ch = make(chan struct{}, 1)
		sl.wake[k] = ch
		h := askWatchHost(k)
		sl.queue[h] = append(sl.queue[h], k)
	}
	w.slotPumpLocked(askWatchHost(k))
	_, held := sl.since[k]
	return held, ch
}

// slotPumpLocked gives h's free slots to its queue's head, in order.
func (w *askWatchers) slotPumpLocked(h askScanHost) {
	sl := &w.slots
	for sl.holding[h] < askWatchPerHost && len(sl.queue[h]) > 0 {
		k := sl.queue[h][0]
		sl.queue[h] = sl.queue[h][1:]
		ch := sl.wake[k]
		delete(sl.wake, k)
		sl.since[k] = w.clockNow()
		sl.holding[h]++
		if ch != nil {
			select {
			case ch <- struct{}{}:
			default:
			}
		}
	}
	if len(sl.queue[h]) == 0 {
		delete(sl.queue, h)
	}
}

// slotLeave gives up k's slot, or its place in the queue, and hands the slot
// on: its watch ended (it queues again with slotWant), or its session is not
// listed, or nothing is watched any more.
func (w *askWatchers) slotLeave(k askWatchKey) {
	w.mu.Lock()
	defer w.mu.Unlock()
	sl := &w.slots
	if sl.since == nil {
		return
	}
	h := askWatchHost(k)
	if _, held := sl.since[k]; held {
		delete(sl.since, k)
		if sl.holding[h]--; sl.holding[h] <= 0 {
			delete(sl.holding, h)
		}
	}
	if _, queued := sl.wake[k]; queued {
		delete(sl.wake, k)
		q := sl.queue[h]
		for i, x := range q {
			if x == k {
				sl.queue[h] = append(q[:i:i], q[i+1:]...)
				break
			}
		}
	}
	w.slotPumpLocked(h)
}

// slotTurnOver reports whether k's watch should give up its slot now: it has
// held it askWatchTurn, and another session of its host is queued.
func (w *askWatchers) slotTurnOver(k askWatchKey) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	sl := &w.slots
	since, held := sl.since[k]
	return held && len(sl.queue[askWatchHost(k)]) > 0 && w.clockNow().Sub(since) >= w.turnLocked()
}
