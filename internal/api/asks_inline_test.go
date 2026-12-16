package api

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sessionstate"
	"github.com/ZacxDev/muster/internal/waitdone"
)

// EVERY CARD IS ADDRESSED FROM THE PAGE (asks_inline.go). Measured live
// before: of 28 open cards only 19 had an inline control; the waiting
// windows and the stalled rows linked to their session and nothing else.
// These read the page as served and post what its forms carry — never a
// form built by the test — so a card whose form names the wrong window, or
// no window, fails here. Paths are literal: the route a card posts to is
// what the page says, and these assert it.

// inlineWindows is a per-window host "ws" whose session main has two Claude
// windows both waiting on the owner: @1 and @2 (the control — a reply to @1
// must not land in @2).
func inlineWindows(since1 int64) []mirror.Window {
	return []mirror.Window{
		{Session: "main", ID: "@1", Index: 1, Active: true, Command: "claude", Claude: true, ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000011",
			Status: mirror.StatusWaiting, StatusSince: since1},
		{Session: "main", ID: "@2", Index: 2, Command: "claude", Claude: true, ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000012",
			Status: mirror.StatusWaiting, StatusSince: 1792000002222},
	}
}

// inlineAttention is the empty queue, plus what a send to a session reads
// after it lands: that session's open asks, of which there are none.
type inlineAttention struct{ emptyAttention }

func (inlineAttention) AnswerInSession(context.Context, attention.Asker, string, int64, func(attention.Ask) bool) ([]attention.Ask, error) {
	return nil, nil
}

// inlinePost posts form to path as the Asks feed's script does: htmx, the
// card header, the page's own origin, a fresh sign-in.
func inlinePost(t *testing.T, s *Server, ts *httptest.Server, path string, form url.Values) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookieFor(s))
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("X-Muster-Asks-Card", "1")
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

var (
	inlineFormRe   = regexp.MustCompile(`(?s)<form [^>]*>.*?</form>`)
	inlineActionRe = regexp.MustCompile(`action="([^"]*)"`)
	inlineHiddenRe = regexp.MustCompile(`<input type="hidden" name="([^"]*)" value="([^"]*)">`)
)

// inlineForm is the first form in card whose markup contains marker: its
// action, its hidden fields, and its opening tag.
func inlineForm(t *testing.T, card, marker string) (action string, fields url.Values, tag string) {
	t.Helper()
	for _, f := range inlineFormRe.FindAllString(card, -1) {
		open := f[:strings.Index(f, ">")+1]
		if !strings.Contains(open, marker) {
			continue
		}
		fields = url.Values{}
		for _, m := range inlineHiddenRe.FindAllStringSubmatch(f, -1) {
			fields.Add(m[1], htmlUnescape(m[2]))
		}
		a := inlineActionRe.FindStringSubmatch(open)
		if a == nil {
			t.Fatalf("a form with no action: %s", open)
		}
		return htmlUnescape(a[1]), fields, open
	}
	t.Fatalf("no form marked %q in the card:\n%s", marker, card)
	return "", nil, ""
}

func htmlUnescape(s string) string {
	return strings.NewReplacer("&amp;", "&", "&#34;", `"`, "&#39;", "'", "&lt;", "<", "&gt;", ">", "&quot;", `"`).Replace(s)
}

// TestAWaitingWindowsReplyReachesThatWindow: a waiting window's card draws
// a reply box — a card form behind the fresh-sign-in gate — and what it
// posts, typed text added, is pasted into THAT window (host ws, session
// main, window @1), never its neighbour @2. RED at origin/main: the card
// had no form at all. THIS SERVER HAS NO SEND QUEUE, so the box sends at
// once (the fake host takes the paste; the real hub's Claude prompt guard
// refuses one while the window reports waiting). With the queue on, a
// waiting window's reply is queued: asks_queue_pg_test.go.
func TestAWaitingWindowsReplyReachesThatWindow(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: inlineWindows(1792000001111)}
	s, ts := attentionServer(t, fm)
	ext := s.ext
	ext.Attention = inlineAttention{}
	s.UseExtensions(ext)
	resp, list := mirrorGet(t, s, ts, "/attention/items")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET the list: %d\n%s", resp.StatusCode, list)
	}
	card := itemLi(t, list, sessionKey("ws", "main", "@1"))
	action, fields, tag := inlineForm(t, card, "data-asks-reply")
	if action != "/mirror/view/send" || !strings.Contains(tag, `hx-post="/mirror/view/send"`) || !strings.Contains(tag, "data-step-up-form") {
		t.Fatalf("the reply box is not the session send route's card form behind the sign-in gate: %s", tag)
	}
	if fields.Get("host") != "ws" || fields.Get("session") != "main" || fields.Get("window") != "@1" || len(fields.Get("nonce")) < 16 {
		t.Fatalf("the reply box names %v, want ws/main/@1 and a nonce", fields)
	}
	if !strings.Contains(card, `name="text"`) || !strings.Contains(card, "<textarea") {
		t.Fatalf("the reply box has no text box:\n%s", card)
	}
	fields.Set("text", "ship it")
	if code, body := inlinePost(t, s, ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("the reply's post: %d %q, want 204", code, body)
	}
	_, pastes := fm.v2.snapshot()
	if len(pastes) != 1 || pastes[0].host != "ws" || pastes[0].session != "main" || pastes[0].text != "ship it" || pastes[0].target != mirror.PasteClaude {
		t.Fatalf("pastes %+v, want one of %q into ws/main", pastes, "ship it")
	}
	fm.mu.Lock()
	asked := append([]string(nil), fm.asked...)
	fm.mu.Unlock()
	if len(asked) == 0 || asked[len(asked)-1] != "@1" {
		t.Fatalf("the reply was pasted into window %v, want @1", asked)
	}
	// A host that takes no typed input draws no box (its send is refused).
	fm2 := &fakeMirror{online: true, interactive: false, statusReport: true, v2: &fakeMirrorV2{}, windows: inlineWindows(1792000001111)}
	s2, ts2 := attentionServer(t, fm2)
	_, list2 := mirrorGet(t, s2, ts2, "/attention/items")
	if c := itemLi(t, list2, sessionKey("ws", "main", "@1")); strings.Contains(c, "data-asks-reply") {
		t.Fatalf("a read-only host's window draws a reply box:\n%s", c)
	}
}

// TestDoneClearsAWaitingWindowUntilItWaitsAgain: a waiting window's Done
// posts its own card form; the card is gone from the list, and the open count
// drops — until the window waits a NEW wait (its status time moves), when it
// is back. A Done for a wait the window is not waiting is refused. RED at
// origin/main: no Done and no route.
func TestDoneClearsAWaitingWindowUntilItWaitsAgain(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: inlineWindows(1792000001111)}
	s, ts := attentionServer(t, fm)
	ext := s.ext
	ext.WaitDone = &memWaitDone{}
	s.UseExtensions(ext)
	key := sessionKey("ws", "main", "@1")
	_, page := mirrorGet(t, s, ts, attentionPath)
	if !strings.Contains(page, `data-asks-open-count`) || !strings.Contains(page, ">2 open<") {
		t.Fatalf("control: the page does not count the two waiting windows:\n%s", page)
	}
	card := itemLi(t, page, key)
	if !strings.Contains(card, "data-asks-done") {
		t.Fatalf("the waiting card has no Done:\n%s", card)
	}
	action, fields, tag := inlineForm(t, card, `action="/attention/sessions/done"`)
	if action != "/attention/sessions/done" || !strings.Contains(tag, `data-asks-card-form="`+key+`"`) || fields.Get("key") != key || fields.Get("since") != "1792000001111" {
		t.Fatalf("Done's form: %s %v", tag, fields)
	}
	// A Done for another wait than the one shown: refused, the card stays.
	stale := url.Values{"key": {key}, "since": {"1792000000000"}}
	if code, _ := inlinePost(t, s, ts, action, stale); code != http.StatusNotFound {
		t.Fatalf("a Done for a wait not shown: %d, want 404", code)
	}
	if code, body := inlinePost(t, s, ts, action, fields); code != http.StatusNoContent {
		t.Fatalf("Done: %d %q, want 204", code, body)
	}
	_, page = mirrorGet(t, s, ts, attentionPath)
	if strings.Contains(page, `<li id="`+key+`"`) {
		t.Fatalf("the card Done cleared is still listed")
	}
	if !strings.Contains(page, ">1 open<") || !strings.Contains(page, `<li id="`+sessionKey("ws", "main", "@2")+`"`) {
		t.Fatalf("the other window's card or the count is wrong after Done")
	}
	_, list := mirrorGet(t, s, ts, "/attention/items")
	if strings.Contains(list, `<li id="`+key+`"`) {
		t.Fatalf("the live list still draws the card Done cleared")
	}
	// The window waits again (a new status time): the card is back.
	fm.mu.Lock()
	fm.windows = inlineWindows(1792000009999)
	fm.mu.Unlock()
	_, list = mirrorGet(t, s, ts, "/attention/items")
	if !strings.Contains(list, `<li id="`+key+`"`) {
		t.Fatalf("a new wait of the window Done cleared is not listed")
	}
}

// memWaitDone is the Done store in memory, per owner (the principal's user):
// what internal/waitdone keeps in Postgres (asks_queue_pg_test.go runs that).
type memWaitDone struct {
	mu   sync.Mutex
	done map[int64]map[waitdone.Window]int64
}

func (m *memWaitDone) List(_ context.Context, owner int64) (map[waitdone.Window]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[waitdone.Window]int64{}
	for w, since := range m.done[owner] {
		out[w] = since
	}
	return out, nil
}

func (m *memWaitDone) Mark(ctx context.Context, w waitdone.Window, since int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	owner := requestOwner(ctx)
	if m.done == nil {
		m.done = map[int64]map[waitdone.Window]int64{}
	}
	if m.done[owner] == nil {
		m.done[owner] = map[waitdone.Window]int64{}
	}
	m.done[owner][w] = since
	return nil
}

// TestAWaitWithNoTimeDrawsNoDone: a window its host reports waiting with no
// status time draws no Done (a Done names its wait by that time, and one at
// 0 would hide every later untimed wait), and a Done posted for it is
// refused; its neighbour, waiting with a time, draws Done (the control).
func TestAWaitWithNoTimeDrawsNoDone(t *testing.T) {
	ws := inlineWindows(0)
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
	s, ts := attentionServer(t, fm)
	ext := s.ext
	store := &memWaitDone{}
	ext.WaitDone = store
	s.UseExtensions(ext)
	key := sessionKey("ws", "main", "@1")
	_, page := mirrorGet(t, s, ts, attentionPath)
	if c := itemLi(t, page, sessionKey("ws", "main", "@2")); !strings.Contains(c, "data-asks-done") {
		t.Fatalf("control: the timed wait draws no Done:\n%s", c)
	}
	if c := itemLi(t, page, key); strings.Contains(c, "data-asks-done") {
		t.Fatalf("a wait with no time draws Done:\n%s", c)
	}
	if code, _ := inlinePost(t, s, ts, asksWaitDonePath, url.Values{"key": {key}, "since": {"0"}}); code != http.StatusBadRequest {
		t.Fatalf("Done for a wait with no time: %d, want 400", code)
	}
	if got, _ := store.List(context.Background(), 1); len(got) != 0 {
		t.Fatalf("a Done with no time was stored: %v", got)
	}
}

// TestAWaitingCardDrawsNoDoneWithoutAStore: with no Done store (no
// database) a waiting card draws no Done, and the route is not there — a
// Done that a restart would forget is never offered.
func TestAWaitingCardDrawsNoDoneWithoutAStore(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: inlineWindows(1792000001111)}
	s, ts := attentionServer(t, fm)
	key := sessionKey("ws", "main", "@1")
	_, page := mirrorGet(t, s, ts, attentionPath)
	card := itemLi(t, page, key)
	if !strings.Contains(card, "data-asks-reply") {
		t.Fatalf("control: the waiting card is not drawn with its reply box:\n%s", card)
	}
	if strings.Contains(card, "data-asks-done") {
		t.Fatalf("a waiting card draws Done with no store to keep it in:\n%s", card)
	}
	if code, _ := inlinePost(t, s, ts, asksWaitDonePath, url.Values{"key": {key}, "since": {"1792000001111"}}); code != http.StatusNotFound {
		t.Fatalf("Done with no store: %d, want 404", code)
	}
}

// inlineEpisodes is session state with fixed episodes: what Get and
// OpenEpisodes read, and every EndViewed it was asked for.
type inlineEpisodes struct {
	sessionstate.Store
	mu    sync.Mutex
	eps   []sessionstate.Episode
	ended []int64
}

func (e *inlineEpisodes) OpenEpisodes(context.Context) ([]sessionstate.Episode, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []sessionstate.Episode
	for _, ep := range e.eps {
		if ep.EndedAt.IsZero() {
			out = append(out, ep)
		}
	}
	return out, nil
}

func (e *inlineEpisodes) Get(_ context.Context, id int64) (sessionstate.Episode, bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, ep := range e.eps {
		if ep.ID == id {
			return ep, true, nil
		}
	}
	return sessionstate.Episode{}, false, nil
}

func (e *inlineEpisodes) EndViewed(_ context.Context, id int64, _ string, at time.Time) (bool, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := range e.eps {
		if e.eps[i].ID == id && e.eps[i].EndedAt.IsZero() {
			e.eps[i].EndedAt = at
			e.ended = append(e.ended, id)
			return true, nil
		}
	}
	return false, nil
}

// failingEpisodes is session state whose EndViewed fails (the database
// refused the write).
type failingEpisodes struct{ *inlineEpisodes }

func (failingEpisodes) EndViewed(context.Context, int64, string, time.Time) (bool, error) {
	return false, errors.New("the write failed")
}

// TestADismissThatFailsSaysSo: a stalled row's Dismiss whose store write
// fails is answered 500 with the card's refusal, never the 204 that would
// take the card away as if it were dismissed; the same row with a working
// store is the control (204).
func TestADismissThatFailsSaysSo(t *testing.T) {
	ws := []mirror.Window{{Session: "main", ID: "@1", Index: 1, Active: true, Command: "claude", Claude: true,
		ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000021", Status: mirror.StatusIdle, StatusSince: 1792000001111}}
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
	key, _ := stateWindowKey(ws[0])
	s, ts := attentionServer(t, fm)
	base := &inlineEpisodes{eps: []sessionstate.Episode{{ID: 31, Owner: 1, Kind: sessionstate.KindMirror, Key: key, Host: "ws", TmuxSession: "main",
		Window: "@1", Index: 1, State: sessionstate.StateStalled, OpenedAt: time.Now().Add(-time.Hour)}}}
	ext := s.ext
	ext.Episodes = failingEpisodes{base}
	s.UseExtensions(ext)
	path := asksEpisodeDismissURL(31)
	code, body := inlinePost(t, s, ts, path, url.Values{})
	if code != http.StatusInternalServerError || !strings.Contains(body, "data-asks-card-refusal") || !strings.Contains(body, "Could not dismiss it") {
		t.Fatalf("a Dismiss whose write failed: %d %q, want 500 and the card's refusal", code, body)
	}
	ext.Episodes = base
	s.UseExtensions(ext)
	if code, body := inlinePost(t, s, ts, path, url.Values{}); code != http.StatusNoContent {
		t.Fatalf("control: Dismiss with a working store: %d %q", code, body)
	}
}

// TestAStalledRowIsDismissedStoppedOrRepliedToInPlace: a stalled row of
// the reader's own draws Dismiss (its card form, ending its episode as
// opening it would), a reply box to its mirrored window, and — for an
// agent's conversation — the agent page's own Stop, chained to the row's
// Dismiss. A team's episode draws none of them, and its Dismiss is refused.
// RED at origin/main: the rows were one link each.
func TestAStalledRowIsDismissedStoppedOrRepliedToInPlace(t *testing.T) {
	ws := []mirror.Window{{Session: "main", ID: "@1", Index: 1, Active: true, Command: "claude", Claude: true,
		ClaudeSession: "0b1e5c2a-1111-4a4a-8b8b-000000000021", Status: mirror.StatusIdle, StatusSince: 1792000001111}}
	fm := &fakeMirror{online: true, interactive: true, statusReport: true, v2: &fakeMirrorV2{}, windows: ws}
	key, _ := stateWindowKey(ws[0])
	s, ts := attentionServer(t, fm)
	opened := time.Now().Add(-time.Hour)
	eps := &inlineEpisodes{eps: []sessionstate.Episode{
		{ID: 31, Owner: 1, Kind: sessionstate.KindMirror, Key: key, Host: "ws", TmuxSession: "main", Window: "@1", Index: 1, State: sessionstate.StateStalled, OpenedAt: opened},
		{ID: 32, Owner: 1, Kind: sessionstate.KindAgent, Key: "agent-8", AgentID: 8, ChatSessionID: 3, State: sessionstate.StateStalled, OpenedAt: opened},
	}}
	ext := s.ext
	ext.Episodes = eps
	s.UseExtensions(ext)

	_, page := mirrorGet(t, s, ts, attentionPath)
	mirrorRow := itemLi(t, page, "episode-31")
	action, _, tag := inlineForm(t, mirrorRow, `action="/attention/episodes/31/dismiss"`)
	if action != "/attention/episodes/31/dismiss" || !strings.Contains(tag, `data-asks-card-form="episode-31"`) || !strings.Contains(mirrorRow, "data-asks-episode-dismiss") {
		t.Fatalf("the stalled row's Dismiss: %s\n%s", tag, mirrorRow)
	}
	ra, rf, _ := inlineForm(t, mirrorRow, "data-asks-reply")
	if ra != "/mirror/view/send" || rf.Get("host") != "ws" || rf.Get("session") != "main" || rf.Get("window") != "@1" {
		t.Fatalf("the stalled window's reply box: %s %v", ra, rf)
	}
	if strings.Contains(mirrorRow, "data-asks-episode-stop") {
		t.Fatalf("a mirrored window's row draws a Stop (muster has no stop for a tmux window):\n%s", mirrorRow)
	}
	agentRow := itemLi(t, page, "episode-32")
	sa, _, stag := inlineForm(t, agentRow, `action="/agents/8/stop"`)
	if sa != "/agents/8/stop" || !strings.Contains(stag, `data-asks-then="/attention/episodes/32/dismiss"`) || !strings.Contains(agentRow, "data-asks-episode-stop") {
		t.Fatalf("the stalled agent's Stop: %s\n%s", stag, agentRow)
	}
	if strings.Contains(agentRow, "data-asks-reply") {
		t.Fatalf("an agent's row draws a mirrored window's reply box:\n%s", agentRow)
	}

	if code, body := inlinePost(t, s, ts, action, url.Values{}); code != http.StatusNoContent {
		t.Fatalf("Dismiss: %d %q, want 204", code, body)
	}
	if len(eps.ended) != 1 || eps.ended[0] != 31 {
		t.Fatalf("episodes ended %v, want [31]", eps.ended)
	}
	_, page = mirrorGet(t, s, ts, attentionPath)
	if strings.Contains(page, `<li id="episode-31"`) {
		t.Fatalf("the dismissed row is still drawn")
	}
	// Again: no longer stalled.
	if code, _ := inlinePost(t, s, ts, action, url.Values{}); code != http.StatusNotFound {
		t.Fatalf("a second Dismiss: %d, want 404", code)
	}

	// A team's episode: drawn, but no control of the reader's, and its
	// Dismiss is refused (the row-level read finds it; it is not theirs).
	eps.mu.Lock()
	eps.eps = append(eps.eps, sessionstate.Episode{ID: 33, Owner: 99, Kind: sessionstate.KindMirror, Key: "team-key", Host: "ws", TmuxSession: "main", Window: "@1",
		State: sessionstate.StateStalled, OpenedAt: opened})
	eps.mu.Unlock()
	if code, _ := inlinePost(t, s, ts, "/attention/episodes/33/dismiss", url.Values{}); code != http.StatusNotFound {
		t.Fatalf("another owner's Dismiss: %d, want 404", code)
	}
	if len(eps.ended) != 1 {
		t.Fatalf("another owner's episode was ended: %v", eps.ended)
	}
}

// TestTheFeedsCardsOpenOnAWideScreen: a feed card's full text is readable in
// place on a wide screen — every feed card carries the mark the feed's
// script opens (data-asks-open-wide), drawn folded so a phone keeps its
// density — and the script opens exactly those where the side nav is beside
// the page (musterNavDrawer false), unless the reader folded one. The e2e asks-feed.spec.ts
// measures it in a browser. RED at origin/main: no card carried the mark.
func TestTheFeedsCardsOpenOnAWideScreen(t *testing.T) {
	out, _ := askFeedHTML(designItems(), "", 0, designNow)
	for _, key := range []string{"ask-1", "ask-2", "ask-5", "session-bbbbbbbbbbbbbbbb", "task-3"} {
		li := itemLi(t, out, key)
		open := li[:strings.Index(li, ">")]
		if !strings.Contains(open, ` data-asks-open-wide `) || !strings.Contains(open, `data-expanded="false"`) {
			t.Errorf("%s is not drawn folded with the wide screen's mark: %s", key, open)
		}
	}
	js, err := os.ReadFile("../ui/asks_card.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`if (!window.musterNavDrawer || window.musterNavDrawer()) return;`, `CARD + '[` + "` + AsksOpenWideAttr + `" + `]'`, `if (c.id && collapsed[c.id]) return;`} {
		if !strings.Contains(string(js), want) {
			t.Errorf("the feed's script lacks %q", want)
		}
	}
}
