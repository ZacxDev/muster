package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/waitdone"
)

// A WAITING WINDOW'S CARD, THROUGH THE REAL SERVER AGAINST A REAL POSTGRES
// (owner decisions on the Asks page): its reply is QUEUED — the session's own
// send queue (internal/sendqueue's PGStore and dispatcher) holds it while
// Claude Code waits on its prompt, and sends it exactly once when the window
// stops waiting; a Cancel on the card means it is never sent — and its Done
// is kept in the database (internal/waitdone), so a restarted server still
// leaves the card off until the window waits again.
//
// Each test reads the page as served and posts what its forms carry, never
// a form the test builds: a card whose box posts to the wrong route, or
// names the wrong window, fails here.

// asksQueueFixture is user 1's server: host "ws" with two Claude windows
// waiting on the owner (inlineWindows: @1, the one replied to, and @2, the
// control), the send queue, and the Done store, on one scratch database.
type asksQueueFixture struct {
	*connFixture
	mirror *fakeMirror
	queue  *sendqueue.PGStore
	ts     *httptest.Server
}

// asksQueueSession is window @1's Claude Code session (inlineWindows).
const asksQueueSession = "0b1e5c2a-1111-4a4a-8b8b-000000000011"

// asksQueueWait is @1's waiting status time, on the host's clock.
const asksQueueWait = 1792000001111

func newAsksQueueFixture(t *testing.T, fm *fakeMirror, truncate bool) *asksQueueFixture {
	t.Helper()
	f := &asksQueueFixture{mirror: fm}
	f.connFixture = newConnFixtureWith(t, func(ext *Extensions, pool *pgxpool.Pool) {
		f.queue = sendqueue.NewPG(pool)
		ext.Notes, ext.SessionLiveness, ext.Provisioner, ext.Gateway = stubNotesStore{}, stubLiveness{}, newFakeTerminal(), &turnGateway{}
		ext.Mirror, ext.SendQueue, ext.Attention = f.mirror, f.queue, attention.NewPG(pool)
		ext.WaitDone = waitdone.NewPG(pool)
	})
	if truncate {
		dbtest.OwnerExec(t, dbtest.DSN(t), `TRUNCATE send_queue, asks_wait_done`)
		// And after: a reply this test SENT stays in send_queue as the
		// window's last paste, and a later test queueing to the same
		// address (ws/main/@1) would wait behind its turn for good.
		t.Cleanup(func() { dbtest.OwnerExec(t, dbtest.DSN(t), `TRUNCATE send_queue, asks_wait_done`) })
	}
	f.ts = httptest.NewServer(f.h)
	t.Cleanup(f.ts.Close)
	return f
}

// asksQueueMirror is host ws with @1 and @2 both waiting, @1 waiting on a
// Bash command (the host's read of its transcript: mirror.Pending), and the
// queue's view of the window: waiting.
func asksQueueMirror() *fakeMirror {
	ws := inlineWindows(asksQueueWait)
	ws[0].Pending = &mirror.Pending{Summary: "Bash: npm publish --tag next", Tool: "Bash", Last: "Publishing the release now."}
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
	fm.agentState = &mirror.AgentState{Status: mirror.StatusWaiting, Since: asksQueueWait, Observed: time.Now().Add(-time.Hour), Session: asksQueueSession}
	return fm
}

// promptAnswered plays the prompt answered in the session, the turn it let
// run over: Claude Code back at its idle prompt, with a NEWER status time,
// idle (on muster's clock) for longer than the queue waits.
func (f *asksQueueFixture) promptAnswered() {
	f.mirror.mu.Lock()
	defer f.mirror.mu.Unlock()
	f.mirror.agentState = &mirror.AgentState{Status: mirror.StatusIdle, Since: asksQueueWait + 60_000, Observed: time.Now().Add(-time.Hour), Session: asksQueueSession}
	f.mirror.windows[0].Status, f.mirror.windows[0].StatusSince, f.mirror.windows[0].Pending = mirror.StatusIdle, asksQueueWait+60_000, nil
}

// ticks is n dispatcher passes, as production runs them.
func (f *asksQueueFixture) ticks(t *testing.T, n int) {
	t.Helper()
	d := f.srv.newSendQueueDispatcher()
	for i := 0; i < n; i++ {
		if _, err := d.Tick(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *asksQueueFixture) pasted() []string {
	_, ps := f.mirror.v2.snapshot()
	var out []string
	for _, p := range ps {
		out = append(out, p.text)
	}
	return out
}

// card is window @n's card on the Asks list as served now.
func (f *asksQueueFixture) card(t *testing.T, window string) string {
	t.Helper()
	resp, list := mirrorGet(t, f.srv, f.ts, "/asks/items")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET the list: %d\n%s", resp.StatusCode, list)
	}
	return itemLi(t, list, sessionKey("ws", "main", window))
}

// queueReply posts text through window @1's card's own reply box, and
// returns the card as drawn after it.
func (f *asksQueueFixture) queueReply(t *testing.T, text string) string {
	t.Helper()
	card := f.card(t, "@1")
	action, fields, tag := inlineForm(t, card, "data-asks-reply")
	if action != "/send-queue" || !strings.Contains(tag, `hx-post="/send-queue"`) || !strings.Contains(tag, "data-step-up-form") || !strings.Contains(tag, "data-asks-stay") {
		t.Fatalf("a waiting window's reply box is not the send queue's card form, kept on its card, behind the sign-in gate: %s", tag)
	}
	if fields.Get("host") != "ws" || fields.Get("session") != "main" || fields.Get("window") != "@1" {
		t.Fatalf("the reply box names %v, want ws/main/@1", fields)
	}
	fields.Set("text", text)
	if code, body := inlinePost(t, f.srv, f.ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("the queued reply's post: %d %q, want 204", code, body)
	}
	return f.card(t, "@1")
}

func (f *asksQueueFixture) rows(t *testing.T) []sendqueue.Item {
	t.Helper()
	items, err := f.queue.List(asQueueUser(1, time.Now()), queueTarget)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// TestAWaitingWindowsReplyIsQueuedAndSentOnceWhenItStopsWaiting: the card
// shows what the window waits on (the host's read: the pending command and
// Claude's last words); its reply is queued, not typed into the prompt —
// nothing is pasted while the window waits, however many passes the queue
// makes — and the card lists it as Queued with its Cancel. The prompt is
// answered in the session: the reply lands in THAT window, exactly once,
// never in its neighbour. RED at the base: the box posted to the send route,
// which pasted at once (the fake host takes it; the real hub's prompt guard
// refuses it), and no card listed a queued reply.
func TestAWaitingWindowsReplyIsQueuedAndSentOnceWhenItStopsWaiting(t *testing.T) {
	f := newAsksQueueFixture(t, asksQueueMirror(), true)
	card := f.card(t, "@1")
	// What it waits on. (An invariant guard: the base drew this too.)
	for _, want := range []string{"Bash: npm publish --tag next", "Publishing the release now."} {
		if !strings.Contains(card, want) {
			t.Fatalf("the waiting card does not show %q:\n%s", want, card)
		}
	}
	if !strings.Contains(card, asksQueueHint) || strings.Contains(card, "data-asks-queued=") {
		t.Fatalf("before a reply: the box's hint missing, or a queued row drawn:\n%s", card)
	}
	card = f.queueReply(t, "ship it, then stop")
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 0 {
		t.Fatalf("pasted %q into a window waiting on its prompt; want nothing until it is answered", got)
	}
	rows := f.rows(t)
	if len(rows) != 1 || rows[0].State != sendqueue.Queued || rows[0].Body != "ship it, then stop" {
		t.Fatalf("the queue holds %+v, want the one reply, queued", rows)
	}
	id := rows[0].ID
	for _, want := range []string{`data-asks-queued="` + itoa(id) + `"`, `data-state="queued"`, ">" + asksQueuedWord + "<", "ship it, then stop",
		`action="/send-queue/` + itoa(id) + `/cancel"`, "data-asks-queued-cancel"} {
		if !strings.Contains(card, want) {
			t.Fatalf("the card after the reply does not contain %q:\n%s", want, card)
		}
	}
	if c2 := f.card(t, "@2"); strings.Contains(c2, "data-asks-queued=") {
		t.Fatalf("the other window's card lists @1's queued reply:\n%s", c2)
	}

	f.promptAnswered()
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 1 || got[0] != "ship it, then stop" {
		t.Fatalf("after the prompt was answered, pasted %q; want the reply exactly once", got)
	}
	f.mirror.mu.Lock()
	asked := append([]string(nil), f.mirror.asked...)
	f.mirror.mu.Unlock()
	if len(asked) == 0 || asked[len(asked)-1] != "@1" {
		t.Fatalf("the reply was pasted into window %v, want @1", asked)
	}
	if r := f.rows(t); len(r) != 0 {
		t.Fatalf("the queue still lists %+v after the send", r)
	}
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 1 {
		t.Fatalf("later passes pasted %q; want the reply once", got)
	}
}

// TestACancelledQueuedReplyIsNeverSent: the Cancel the card draws for a
// queued reply (its own card form, kept on the card) takes it out of the
// queue; once the prompt is answered nothing is pasted. The control is the
// same flow without the Cancel (the test above). RED at the base: the card
// had no queued reply and no Cancel.
func TestACancelledQueuedReplyIsNeverSent(t *testing.T) {
	f := newAsksQueueFixture(t, asksQueueMirror(), true)
	card := f.queueReply(t, "never mind this one")
	action, fields, tag := inlineForm(t, card, "/cancel")
	if !strings.HasPrefix(action, "/send-queue/") || !strings.Contains(tag, "data-asks-stay") || !strings.Contains(tag, `data-asks-card-form="`+sessionKey("ws", "main", "@1")+`"`) {
		t.Fatalf("the queued reply's Cancel is not a card form to the queue's Cancel, kept on its card: %s", tag)
	}
	if code, body := inlinePost(t, f.srv, f.ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("Cancel: %d %q, want 204", code, body)
	}
	if c := f.card(t, "@1"); strings.Contains(c, "data-asks-queued=") {
		t.Fatalf("the card still lists the cancelled reply:\n%s", c)
	}
	f.promptAnswered()
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 0 {
		t.Fatalf("pasted %q after the reply was cancelled; want nothing", got)
	}
}

// TestADoneOutlivesARestartUntilTheWindowWaitsAgain: Done takes the card
// off; a NEW server on a NEW pool (a restart: nothing in memory carries
// over) still leaves it off while the window waits the same wait, and the
// other window's card is there (the control); a new wait — the window
// waited again — brings it back. RED at the base: the Done was in the
// server's memory, so the restarted server drew the card again.
func TestADoneOutlivesARestartUntilTheWindowWaitsAgain(t *testing.T) {
	fm := asksQueueMirror()
	f := newAsksQueueFixture(t, fm, true)
	key := sessionKey("ws", "main", "@1")
	card := f.card(t, "@1")
	action, fields, _ := inlineForm(t, card, `action="`+asksWaitDonePath+`"`)
	if code, body := inlinePost(t, f.srv, f.ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("Done: %d %q, want 204", code, body)
	}
	_, list := mirrorGet(t, f.srv, f.ts, "/asks/items")
	if strings.Contains(list, `<li id="`+key+`"`) {
		t.Fatalf("the card Done cleared is still listed")
	}

	restarted := newAsksQueueFixture(t, fm, false)
	if restarted.srv == f.srv || restarted.pool == f.pool {
		t.Fatal("control: the restart reused the first server or pool")
	}
	_, list = mirrorGet(t, restarted.srv, restarted.ts, "/asks/items")
	if !strings.Contains(list, `<li id="`+sessionKey("ws", "main", "@2")+`"`) {
		t.Fatalf("control: the restarted server does not list the other waiting window:\n%s", list)
	}
	if strings.Contains(list, `<li id="`+key+`"`) {
		t.Fatalf("after a restart the card Done cleared is back while the window waits the same wait")
	}
	_, page := mirrorGet(t, restarted.srv, restarted.ts, attentionPath)
	if !strings.Contains(page, ">1 open<") {
		t.Fatalf("after a restart the open count is not 1")
	}

	fm.mu.Lock()
	fm.windows[0].StatusSince = asksQueueWait + 120_000
	fm.mu.Unlock()
	_, list = mirrorGet(t, restarted.srv, restarted.ts, "/asks/items")
	if !strings.Contains(list, `<li id="`+key+`"`) {
		t.Fatalf("a new wait of the window Done cleared is not listed")
	}
}

// TestWithSessionStateTheWaitingRowShowsItsPromptAndQueuesItsReply: with
// session state on (MUSTER_SESSION_STATE=1, as production runs) a Claude
// window waiting on its owner is an EPISODE ROW, never a Done card, so the
// owner's choices must hold there: the row shows what the window waits on
// (the host's pending command); its reply box queues (Queued, with Cancel)
// and nothing is pasted while the window waits; the reply lands once after
// the prompt is answered; its Dismiss is stored (the episode ends in the
// database), so a restarted server does not draw the row again. The
// control: the row before the Dismiss.
func TestWithSessionStateTheWaitingRowShowsItsPromptAndQueuesItsReply(t *testing.T) {
	fm := asksQueueMirror()
	f := newAsksQueueFixture(t, fm, true)
	asksQueueEpisodes(t)
	eps := sessionstate.NewPG(f.pool)
	f.srv.ext.Episodes = eps
	key, _ := stateWindowKey(fm.windows[0])
	octx := f.srv.attentionPrincipal(context.Background(), 1)
	ep, claimed, err := eps.Open(octx, sessionstate.Episode{Kind: sessionstate.KindMirror, Key: key, Host: "ws", TmuxSession: "main", Window: "@1",
		State: sessionstate.StateNeedsYou, Waiting: true})
	if err != nil || !claimed {
		t.Fatalf("open the episode: %v %v", claimed, err)
	}
	rowKey := episodeKey(ep.ID)
	_, list := mirrorGet(t, f.srv, f.ts, "/asks/items")
	if strings.Contains(list, `<li id="`+sessionKey("ws", "main", "@1")+`"`) {
		t.Fatalf("with session state on, the window is drawn as a card beside its row")
	}
	row := itemLi(t, list, rowKey)
	if !strings.Contains(row, "Bash: npm publish --tag next") {
		t.Fatalf("the waiting row does not show what the window waits on:\n%s", row)
	}
	if strings.Contains(row, "data-asks-done") || !strings.Contains(row, "data-asks-episode-dismiss") {
		t.Fatalf("the waiting row: want Dismiss and no Done:\n%s", row)
	}
	action, fields, tag := inlineForm(t, row, "data-asks-reply")
	if action != "/send-queue" || !strings.Contains(tag, "data-asks-stay") || fields.Get("window") != "@1" {
		t.Fatalf("the waiting row's reply box does not queue for @1: %s %v", tag, fields)
	}
	fields.Set("text", "after the prompt, please")
	if code, body := inlinePost(t, f.srv, f.ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("the row's queued reply: %d %q", code, body)
	}
	_, list = mirrorGet(t, f.srv, f.ts, "/asks/items")
	row = itemLi(t, list, rowKey)
	for _, want := range []string{`data-asks-queued=`, ">" + asksQueuedWord + "<", "after the prompt, please", "data-asks-queued-cancel"} {
		if !strings.Contains(row, want) {
			t.Fatalf("the row after the reply does not contain %q:\n%s", want, row)
		}
	}
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 0 {
		t.Fatalf("pasted %q while the window waits", got)
	}

	// Dismiss, then a restart: the row stays gone.
	daction, dfields, _ := inlineForm(t, row, "/dismiss")
	if code, body := inlinePost(t, f.srv, f.ts, daction, dfields); code != http.StatusNoContent {
		t.Fatalf("Dismiss: %d %q", code, body)
	}
	restarted := newAsksQueueFixture(t, fm, false)
	restarted.srv.ext.Episodes = sessionstate.NewPG(restarted.pool)
	_, list = mirrorGet(t, restarted.srv, restarted.ts, "/asks/items")
	if strings.Contains(list, `<li id="`+rowKey+`"`) {
		t.Fatalf("after a restart the dismissed row is back")
	}

	// The prompt is answered: the reply queued from the row lands once.
	f.promptAnswered()
	f.ticks(t, 4)
	if got := f.pasted(); len(got) != 1 || got[0] != "after the prompt, please" {
		t.Fatalf("after the prompt was answered, pasted %q; want the row's reply once", got)
	}
}

// asksQueueEpisodes removes the fixture windows' episodes (ws/main/@1 and
// @2) before a test and again after it: an episode left open would be a row
// (and a count) on every later test's page. Only those rows: a TRUNCATE
// would cascade into the ask log, which other tests' rows live in.
func asksQueueEpisodes(t *testing.T) {
	t.Helper()
	const q = `DELETE FROM session_episodes WHERE mirror_host = 'ws' AND mirror_session = 'main' AND mirror_window IN ('@1', '@2')`
	dbtest.OwnerExec(t, dbtest.DSN(t), q)
	t.Cleanup(func() { dbtest.OwnerExec(t, dbtest.DSN(t), q) })
}

// countingQueue is the send queue, counting its List reads.
type countingQueue struct {
	*sendqueue.PGStore
	mu    sync.Mutex
	lists int
}

func (q *countingQueue) List(ctx context.Context, t sendqueue.Target) ([]sendqueue.Item, error) {
	q.mu.Lock()
	q.lists++
	q.mu.Unlock()
	return q.PGStore.List(ctx, t)
}

func (q *countingQueue) count() int { q.mu.Lock(); defer q.mu.Unlock(); return q.lists }

// countingDone is the Done store, counting its List reads.
type countingDone struct {
	waitdone.Store
	mu    sync.Mutex
	lists int
}

func (d *countingDone) List(ctx context.Context, owner int64) (map[waitdone.Window]int64, error) {
	d.mu.Lock()
	d.lists++
	d.mu.Unlock()
	return d.Store.List(ctx, owner)
}

func (d *countingDone) count() int { d.mu.Lock(); defer d.mu.Unlock(); return d.lists }

// TestTheBadgesReadNoQueueAndNoDone: the ☰ badge and the Asks badge poll
// the same rows as the page, but draw none of their controls — so, with
// session state on (a waiting window is an episode row), a poll reads the
// send queue for no row and the Done store not at all. The control is the
// Asks list itself, which reads the queue for its waiting row.
func TestTheBadgesReadNoQueueAndNoDone(t *testing.T) {
	fm := asksQueueMirror()
	f := newAsksQueueFixture(t, fm, true)
	asksQueueEpisodes(t)
	eps := sessionstate.NewPG(f.pool)
	q := &countingQueue{PGStore: f.queue}
	d := &countingDone{Store: f.srv.ext.WaitDone}
	ext := f.srv.ext
	ext.Episodes, ext.SendQueue, ext.WaitDone = eps, q, d
	f.srv.UseExtensions(ext)
	key, _ := stateWindowKey(fm.windows[0])
	if _, claimed, err := eps.Open(f.srv.attentionPrincipal(context.Background(), 1), sessionstate.Episode{Kind: sessionstate.KindMirror, Key: key,
		Host: "ws", TmuxSession: "main", Window: "@1", State: sessionstate.StateNeedsYou, Waiting: true}); err != nil || !claimed {
		t.Fatalf("open the episode: %v %v", claimed, err)
	}
	for _, p := range []string{ui.NavWaitingPath, ui.AttentionBadgePath} {
		if resp, body := mirrorGet(t, f.srv, f.ts, p); resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: %d %s", p, resp.StatusCode, body)
		}
	}
	if q.count() != 0 || d.count() != 0 {
		t.Fatalf("the badges read the send queue %d and the Done store %d times, want 0 and 0", q.count(), d.count())
	}
	mirrorGet(t, f.srv, f.ts, "/asks/items")
	if q.count() == 0 {
		t.Fatal("control: the Asks list read no queue for its waiting row")
	}
}

