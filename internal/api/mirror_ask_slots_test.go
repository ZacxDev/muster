package api

import (
	"fmt"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/askq"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
)

// TestTheWatchBudgetLeavesViewsTheirSlots: of a host's
// mirror.MaxWatchesPerHost watch slots, muster's own reads — the scan's
// askScanPerHost and the question watches' askWatchPerHost — leave people's
// views at least askViewSlots, however either is raised. Then the same,
// behaviourally: a host with both the scan's reads in flight and more
// sessions on questions than slots still opens 2 views.
func TestTheWatchBudgetLeavesViewsTheirSlots(t *testing.T) {
	if askViewSlots < 1 {
		t.Fatalf("askViewSlots = %d: people's views would keep no slot", askViewSlots)
	}
	if askInternalWatchesPerHost != askScanPerHost+askWatchPerHost {
		t.Fatalf("askInternalWatchesPerHost = %d, want the scan's %d + the question watches' %d", askInternalWatchesPerHost, askScanPerHost, askWatchPerHost)
	}
	if askInternalWatchesPerHost+askViewSlots > mirror.MaxWatchesPerHost {
		t.Fatalf("the scan (%d) + question watches (%d) + views kept (%d) = %d > a host's %d watch slots",
			askScanPerHost, askWatchPerHost, askViewSlots, askInternalWatchesPerHost+askViewSlots, mirror.MaxWatchesPerHost)
	}

	// Windows @10..@12 are waiting with no question registered — more than
	// the scan reads at once: the scan reads them, and its reads hang (in
	// flight, each holding a slot).
	const sessions = 9
	m, s, ts := slotServer(t, sessions+3, map[int]bool{10: true, 11: true, 12: true})
	m.smu.Lock()
	m.hang["@10"], m.hang["@11"], m.hang["@12"] = true, true, true
	m.smu.Unlock()
	for i := 1; i <= sessions; i++ {
		askIn(t, ts, i)
	}
	nudge(s)
	deadline := time.Now().Add(10 * time.Second)
	for now, _ := m.ours(); now < 6; now, _ = m.ours() { // 4 question watches + the scan's 2 reads
		if time.Now().After(deadline) {
			t.Fatalf("%d of muster's own streams open, want 6", now)
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	openView(t, s, ts, 1)
	openView(t, s, ts, 2)
	if _, most := m.ours(); most > 6 {
		t.Fatalf("muster's own reads held %d slots at once, want at most 6", most)
	}
}

// TestQuestionWatchesTakeTurns pins the rotation bound on the slots alone,
// on a fake clock: 9 sessions of one host want a watch; 4 hold one at a time;
// each gives its slot up once it has held it a turn and another is queued,
// then queues again at the back. A session queued behind p others is given a
// slot within ceil((p+1)/4) turns — for 9 sessions, never more than 2 turns
// queued — and every session holds a slot in every 3 consecutive turns. A
// host with no one queued is never asked to give a slot up.
func TestQuestionWatchesTakeTurns(t *testing.T) {
	var w askWatchers
	now := time.Unix(1_000_000, 0)
	w.clock = func() time.Time { return now }
	w.turn = time.Minute
	key := func(i int) askWatchKey { return askWatchKey{owner: 1, host: "h", session: fmt.Sprintf("s%d", i)} }
	const n = 9

	queuedAt := map[int]int{}  // the turn each session queued in
	queuedPos := map[int]int{} // how many were queued ahead of it then
	lastHeld := map[int]int{}
	holding := map[int]bool{}
	want := func(i, turn int) {
		ahead := len(w.slots.queue[askScanHost{1, "h"}])
		if ok, _ := w.slotWant(key(i)); !ok {
			queuedAt[i], queuedPos[i] = turn, ahead
		}
	}
	collect := func(turn int) {
		for i := 0; i < n; i++ {
			w.mu.Lock()
			_, held := w.slots.since[key(i)]
			w.mu.Unlock()
			if held && !holding[i] {
				if at, ok := queuedAt[i]; ok {
					bound := (queuedPos[i] + 1 + askWatchPerHost - 1) / askWatchPerHost
					if waited := turn - at; waited > bound || waited > 2 {
						t.Fatalf("turn %d: s%d waited %d turns queued behind %d (bound %d, and 2 for 9 sessions)", turn, i, waited, queuedPos[i], bound)
					}
					delete(queuedAt, i)
				}
				lastHeld[i] = turn
			}
			holding[i] = held
		}
	}
	for i := 0; i < n; i++ {
		want(i, 0)
	}
	collect(0)
	if got := len(w.slots.since); got != askWatchPerHost {
		t.Fatalf("%d sessions hold a slot, want %d", got, askWatchPerHost)
	}
	// Before its turn is up, no one gives a slot up.
	now = now.Add(w.turn - time.Second)
	for i := 0; i < n; i++ {
		if w.slotTurnOver(key(i)) {
			t.Fatalf("s%d asked to give its slot up before its turn was over", i)
		}
	}
	for turn := 1; turn <= 30; turn++ {
		now = now.Add(time.Minute)
		var over []int
		for i := 0; i < n; i++ {
			if w.slotTurnOver(key(i)) {
				over = append(over, i)
			}
		}
		if len(over) != askWatchPerHost {
			t.Fatalf("turn %d: %d sessions' turns over, want every holder's (%d)", turn, len(over), askWatchPerHost)
		}
		for _, i := range over {
			w.slotLeave(key(i))
		}
		for _, i := range over {
			want(i, turn)
		}
		collect(turn)
		for i := 0; i < n; i++ {
			if turn-lastHeld[i] >= 3 {
				t.Fatalf("turn %d: s%d last held a slot in turn %d", turn, i, lastHeld[i])
			}
		}
		if got := len(w.slots.since); got != askWatchPerHost {
			t.Fatalf("turn %d: %d sessions hold a slot, want %d", turn, got, askWatchPerHost)
		}
	}
	// Five leave for good: four remain, all holding, and none is asked to give
	// its slot up however long it holds it — no one is queued.
	for i := 0; i < 5; i++ {
		w.slotLeave(key(i))
	}
	now = now.Add(time.Hour)
	for i := 5; i < n; i++ {
		if ok, _ := w.slotWant(key(i)); !ok {
			t.Fatalf("s%d holds no slot with only 4 sessions left", i)
		}
		if w.slotTurnOver(key(i)) {
			t.Fatalf("s%d asked to give its slot up with no one queued", i)
		}
	}
	// Another host's sessions have slots of their own.
	other := askWatchKey{owner: 1, host: "h2", session: "s0"}
	if ok, _ := w.slotWant(other); !ok {
		t.Fatal("a second host's session was queued behind the first host's")
	}
	// And another OWNER's host of the same name is another connection.
	theirs := askWatchKey{owner: 2, host: "h", session: "s0"}
	if ok, _ := w.slotWant(theirs); !ok {
		t.Fatal("another owner's host was queued behind this owner's")
	}
}

// TestAQuestionAnsweredWhileQueuedResolvesOnItsTurn: 6 sessions on questions,
// 4 watched at a time. A session waiting its turn is answered in the terminal;
// it is resolved once its turn comes — from its watch's backfill — within the
// rotation bound. Throughout, muster never holds more than 4 question watches;
// a host going away gives every slot back, and coming back takes them again.
func TestAQuestionAnsweredWhileQueuedResolvesOnItsTurn(t *testing.T) {
	const sessions = 6
	m, s, ts := slotServer(t, sessions, nil)
	s.askWatch.mu.Lock()
	s.askWatch.turn = 300 * time.Millisecond
	s.askWatch.mu.Unlock()
	for i := 1; i <= sessions; i++ {
		askIn(t, ts, i)
	}
	m.waitOurs(t, 4)
	// A session not being streamed now.
	queued := 0
	m.smu.Lock()
	for i := 1; i <= sessions; i++ {
		if m.active[fmt.Sprintf("@%d", i)] == 0 {
			queued = i
			break
		}
	}
	res := cctranscript.Event{Kind: cctranscript.KindToolResult, ToolID: manyTool(queued), OK: true,
		Ask: &cctranscript.Ask{Questions: gateQs(t), Answers: map[string]string{"Which color do you prefer?": "Red", "Which pets do you have?": "Dog"}}}
	call := gateCall(t)
	call.ToolID = manyTool(queued)
	m.transcript[fmt.Sprintf("@%d", queued)] = []cctranscript.Event{scanPrompt, call, res}
	m.smu.Unlock()
	if queued == 0 {
		t.Fatal("every session is streamed: nothing is queued")
	}
	k := askq.Key{Owner: 1, Source: askSourceMirror, Scope: "ws", Session: fmt.Sprintf("sess-%d", queued), ToolUseID: manyTool(queued)}
	answeredAt := time.Now()
	// Queued behind at most 1 other: ceil(2/4) = 1 turn of at most turn +
	// retry; doubled, for a loaded machine.
	bound := 2 * (300*time.Millisecond + 20*time.Millisecond)
	for {
		if e, _ := s.Questions().Find(k); e.State == askq.Answered {
			break
		}
		if time.Since(answeredAt) > bound+time.Second {
			e, _ := s.Questions().Find(k)
			t.Fatalf("sess-%d answered while queued is still %s after %s", queued, e.State, time.Since(answeredAt))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, most := m.ours(); most > 4 {
		t.Fatalf("muster held %d question watches at once, want at most 4", most)
	}
	// The 5 sessions still asking: 4 hold a slot, 1 is queued.
	slots := func() (held, queued int) {
		s.askWatch.mu.Lock()
		defer s.askWatch.mu.Unlock()
		return len(s.askWatch.slots.since), len(s.askWatch.slots.wake)
	}
	waitSlots := func(wantHeld, wantQueued int) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for held, queuedN := slots(); held != wantHeld || queuedN != wantQueued; held, queuedN = slots() {
			if time.Now().After(deadline) {
				t.Fatalf("%d slots held, %d queued; want %d and %d", held, queuedN, wantHeld, wantQueued)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitSlots(4, 1)
	// The host goes away: every slot and queue place is given back.
	m.fakeMirror.mu.Lock()
	m.fakeMirror.online = false
	m.fakeMirror.mu.Unlock()
	m.waitOurs(t, 0)
	// Past a few of the watches' looks (each askWatchRetry), nothing is held
	// or queued for a host that is away.
	time.Sleep(200 * time.Millisecond)
	if held, queuedN := slots(); held != 0 || queuedN != 0 {
		t.Fatalf("host away: %d slots held, %d queued", held, queuedN)
	}
	// Back: the 5 sessions still asking are watched again, 4 at a time.
	m.fakeMirror.mu.Lock()
	m.fakeMirror.online = true
	m.fakeMirror.mu.Unlock()
	m.waitOurs(t, 4)
	waitSlots(4, 1)
	// Shutdown: every watch ends and gives its slot back — the queued one's
	// too, which a holder's ending hands a slot to as it ends.
	s.EndStreams()
	m.waitOurs(t, 0)
	deadline := time.Now().Add(5 * time.Second)
	for held, queuedN := slots(); held != 0 || queuedN != 0; held, queuedN = slots() {
		if time.Now().After(deadline) {
			t.Fatalf("after shutdown: %d slots held, %d queued", held, queuedN)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, most := m.ours(); most > 4 {
		t.Fatalf("muster held %d question watches at once, want at most 4", most)
	}
}
