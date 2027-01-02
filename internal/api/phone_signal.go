package api

import (
	"context"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/push"
)

// ---------------------------------------------------------------------------
// THE SILENT SIGNAL (docs/push.md "The silent update signal"): a `status` push
// that says "your summary changed" and nothing else, to each paired phone whose
// app takes it (push.CapStatus). The app reads GET /api/device/state on it.
//
// WHEN. Something of an owner's changed (phoneChanged: the events that move an
// open page, publish, plus the few changes that announce none). The summary is
// then computed ONCE for the owner and compared, per phone, with the one that
// phone was last told of; a phone whose own view did not change is told
// nothing — so an event that changes no name, line, state or count costs no
// push, and a numbers-only phone hears of numbers alone.
//
// 🔴 AT MOST ONE A PHONE PER phoneSignalEvery, AND THE LAST CHANGE IS ALWAYS
// FOLLOWED BY ONE. An owner's changes share one timer: the first is looked at
// after phoneSignalSettle, and nothing is looked at again until
// phoneSignalEvery after that look ended; a change in between waits for it. The
// summary is computed at the look, never at the change, so whatever the look
// sees includes every change before it, and one that lands during it arms the
// next.
//
// 🔴 A READ NEVER CAUSES A SIGNAL. Reading the summary publishes nothing, so the
// phone's read after a signal cannot start another.
//
// IT IS NOT A NOTIFICATION. It has no toggle, spends no owner's cap
// (pushAllowed is never asked) and is not in the notification log: it shows
// nothing, ever.
//
// ⚠ IN THIS PROCESS'S MEMORY, as the notification cap is. A restart forgets what
// each phone was told: the next change signals every phone once, and a change
// whose signal was still waiting is not signalled until then. The app's own
// 15-minute read covers that.
// ---------------------------------------------------------------------------

const (
	// phoneSignalSettle lets a burst of changes finish before it is looked at.
	phoneSignalSettle = time.Second
	// phoneSignalEvery is the least time between two looks for one owner, and
	// so between two signals to one phone.
	phoneSignalEvery = 30 * time.Second
	// phoneSignalNoPhone is how long an owner found with no phone to signal is
	// left alone; a phone that registers ends it at once (phoneRegistered).
	phoneSignalNoPhone = 10 * time.Minute
	// phoneSignalTries bounds the looks repeated for a read or a send that
	// failed, with no new change.
	phoneSignalTries = 3
	// phoneSignalTimeout bounds one look.
	phoneSignalTimeout = 45 * time.Second
)

// statusSender is push.Service's silent signal (SendStatus). Asserted rather
// than part of PushService: a push service without it signals nobody.
type statusSender interface {
	SendStatus(ctx context.Context, d push.Device) string
}

var _ statusSender = (*push.Service)(nil)

// phoneSignals is every owner's signal state.
type phoneSignals struct {
	mu sync.Mutex
	m  map[int64]*phoneSignal
	// parts is, by owner and phone, the parts each phone asks for (readsParts).
	parts map[int64]map[int64]phoneInclude
	// look is what an owner's timer runs, nil until RunPhoneSignals: a server
	// that does not run it arms nothing.
	look func(owner int64, arm uint64)
	// after is the timer (nil: the real one; a test's fires on demand).
	after afterFunc
}

// RunPhoneSignals signals phones until ctx ends. Started by internal/cmd/server
// beside the other background loops; it does nothing without push or paired
// phones.
func (s *Server) RunPhoneSignals(ctx context.Context) {
	if _, ok := s.ext.Push.(statusSender); !ok || s.ext.Devices == nil {
		return
	}
	s.setPhoneSignalLook(s.phoneSignalLook)
	<-ctx.Done()
	s.setPhoneSignalLook(nil)
}

func (s *Server) setPhoneSignalLook(look func(owner int64, arm uint64)) {
	p := &s.phoneSignals
	p.mu.Lock()
	defer p.mu.Unlock()
	p.look = look
}

// phoneSignal is one owner's, under phoneSignals.mu — but told, which only the
// running look touches.
type phoneSignal struct {
	timer resettableTimer
	// arm numbers the armed timer: one that fires after it was replaced finds
	// another number and does nothing.
	arm     uint64
	armed   bool
	running bool
	// again: something changed while a look ran.
	again bool
	// noPhone: the last look found no phone to signal, so next is far off.
	noPhone bool
	// next is the earliest next look; tries the looks left to repeat a failure.
	next  time.Time
	tries int
	// told is the digest each phone (device id) was last sent a signal at.
	told map[int64]string
	// read is the digest of what each phone read since the last look
	// (phoneRead).
	read map[int64]string
}

// phoneChanged records that something the phone's summary shows may have
// changed for owner — a person, or a team, whose members' summaries show it.
// It reads nothing here: it is called from handlers and loops alike.
func (s *Server) phoneChanged(owner int64) {
	if owner <= 0 {
		return
	}
	s.phoneSummaries.touch(owner)
	p := &s.phoneSignals
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.look == nil {
		return
	}
	if p.m == nil {
		p.m = map[int64]*phoneSignal{}
	}
	st := p.m[owner]
	if st == nil {
		st = &phoneSignal{told: map[int64]string{}, read: map[int64]string{}}
		p.m[owner] = st
	}
	st.tries = phoneSignalTries
	switch {
	case st.running:
		st.again = true
	case !st.armed:
		s.armPhoneSignal(owner, st)
	}
}

// armPhoneSignal starts owner's timer. phoneSignals.mu is held.
func (s *Server) armPhoneSignal(owner int64, st *phoneSignal) {
	after := s.phoneSignals.after
	if after == nil {
		after = realAfterFunc
	}
	look := s.phoneSignals.look
	if look == nil {
		st.armed = false // shutting down
		return
	}
	st.arm++
	arm := st.arm
	st.armed = true
	st.timer = after(max(phoneSignalSettle, st.next.Sub(s.now())), func() { look(owner, arm) })
}

// phoneRead records that phone dev holds the summary digest names. 🔴 A SUMMARY
// THAT CHANGED AND CHANGED BACK IS A CHANGE to a phone that read it in between
// (on another push, or when it was opened): without this the look would find
// what it told that phone last, say nothing, and leave it drawing the middle
// one. It arms nothing: a read never causes a signal.
func (s *Server) phoneRead(owner, dev int64, digest string) {
	p := &s.phoneSignals
	p.mu.Lock()
	defer p.mu.Unlock()
	if st := p.m[owner]; st != nil {
		st.read[dev] = digest
	}
}

// takePhoneRead is the digest of what dev read since the last look, "" for
// nothing.
func (s *Server) takePhoneRead(owner, dev int64) string {
	p := &s.phoneSignals
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.m[owner]
	if st == nil {
		return ""
	}
	d := st.read[dev]
	delete(st.read, dev)
	return d
}

// phoneRegistered ends the wait of an owner that had no phone to signal: one
// just registered that takes the signal.
func (s *Server) phoneRegistered(owner int64) {
	p := &s.phoneSignals
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.m[owner]
	if st == nil || !st.noPhone {
		return // never waited, or waits for its 30 seconds
	}
	st.noPhone, st.next = false, time.Time{}
	if st.armed {
		st.timer.Stop()
		s.armPhoneSignal(owner, st)
	}
}

// phoneSignalLook is owner's timer firing.
func (s *Server) phoneSignalLook(owner int64, arm uint64) {
	p := &s.phoneSignals
	p.mu.Lock()
	st := p.m[owner]
	if st == nil || !st.armed || st.arm != arm {
		p.mu.Unlock()
		return
	}
	st.armed, st.running = false, true
	p.mu.Unlock()

	wait, failed := phoneSignalEvery, true
	// Runs after a panic is recovered and logged (the defer below).
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		st.running, st.next, st.noPhone = false, s.now().Add(wait), wait == phoneSignalNoPhone
		if failed && !st.again {
			st.tries--
		}
		if st.again || (failed && st.tries > 0) {
			st.again = false
			s.armPhoneSignal(owner, st)
		}
	}()
	defer recoverGoroutine(s.logger, "phone signal")
	ctx, cancel := context.WithTimeout(context.Background(), phoneSignalTimeout)
	defer cancel()
	wait, failed = s.signalPhones(ctx, owner, st.told)
}

// signalPhones is one look: it signals each of owner's phones whose own view
// is not the one it was told of. wait is how long until the next look; failed,
// that a read or a send failed and the look is worth repeating.
func (s *Server) signalPhones(ctx context.Context, owner int64, told map[int64]string) (wait time.Duration, failed bool) {
	sender, ok := s.ext.Push.(statusSender)
	if !ok {
		return phoneSignalNoPhone, false
	}
	// A TEAM has no phone: its operators and managers do, and its questions and
	// stops are in their summaries (whoever may answer them, muted or not: the
	// signal shows nothing, so a mute of notifications does not cover it).
	members, team, err := s.signalMembers(ctx, owner)
	if err != nil {
		// Neither "a person with no phone" nor "a team with no member": the
		// change is still owed.
		s.logger.Printf("phone signal: is owner=%d a team: %v", owner, err)
		return phoneSignalEvery, true
	}
	if team {
		for _, m := range members {
			s.phoneChanged(m)
		}
		return phoneSignalEvery, false
	}
	subs, err := s.ext.Push.Store().ForOwner(ctx, owner)
	if err != nil {
		s.logger.Printf("phone signal: the phones of owner=%d: %v", owner, err)
		return phoneSignalEvery, true
	}
	var phones []push.Device
	for _, d := range subs {
		if d.Kind == push.KindAndroid && d.Caps.Has(push.CapStatus) {
			phones = append(phones, d)
		}
	}
	if len(phones) == 0 {
		clear(told)
		return phoneSignalNoPhone, false
	}
	// The summary exactly as the phones read it: their owner, on their door.
	pctx, ok := s.phonePrincipal(ctx, owner)
	if !ok {
		return phoneSignalNoPhone, false
	}
	paired, err := s.ext.Devices.List(pctx)
	if err != nil {
		s.logger.Printf("phone signal: the paired phones of owner=%d: %v", owner, err)
		return phoneSignalEvery, true
	}
	byID := map[int64]devices.Device{}
	for _, d := range paired {
		byID[d.ID] = d
	}
	for id := range told {
		if _, still := byID[id]; !still {
			delete(told, id)
			s.phoneSignals.readsParts(owner, id, 0)
		}
	}
	snap := s.phoneSnapshotFor(pctx, s.phoneSignals.partsOf(owner, 0))
	for _, sub := range phones {
		d, still := byID[sub.DeviceID]
		if !still {
			continue // unpaired since
		}
		if held := s.takePhoneRead(owner, d.ID); held != "" && held != told[d.ID] {
			delete(told, d.ID)
		}
		digest := snap.view(d, s.phoneSignals.partsOf(owner, d.ID)).signalDigest()
		if told[d.ID] == digest {
			continue
		}
		if sender.SendStatus(ctx, sub) == push.ResultOK {
			told[d.ID] = digest
		} else {
			failed = true
		}
	}
	return phoneSignalEvery, failed || snap.partial || snap.more.partial
}

// signalMembers is whether owner is a team, and its operators and managers. A
// person known as one (personOwners: users.kind never changes) costs no read.
func (s *Server) signalMembers(ctx context.Context, owner int64) (members []int64, team bool, err error) {
	r, ok := s.ext.Users.(teamPushReader)
	if !ok {
		return nil, false, nil
	}
	if _, person := s.personOwners.Load(owner); person {
		return nil, false, nil
	}
	t, err := r.TeamPushTargets(ctx, owner)
	if err != nil || t.Team {
		return t.Withdraw, t.Team, err
	}
	s.personOwners.Store(owner, struct{}{})
	return nil, false, nil
}

// phonePrincipal is ctx acting as owner on the door their paired phones use
// (authz.ViaDevice, which carries their teams); false for a team, which has no
// phone.
func (s *Server) phonePrincipal(ctx context.Context, owner int64) (context.Context, bool) {
	p := s.principalFor(ctx, owner, authz.ViaDevice)
	if p.Team {
		return nil, false
	}
	return authz.WithPrincipal(ctx, p), true
}
