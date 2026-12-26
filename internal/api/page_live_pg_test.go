package api

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/users"
)

// LIVE UPDATES through the real server against a real Postgres
// (page_live.go): an open shell's stream learns of a new version and of
// each data key; a share link's stream says only that a version exists and
// carries only its own page; data is capped and written only by the page's
// creator and its owner's own token. Every name and address is invented.

// liveEvent is one server-sent event.
type liveEvent struct{ event, data string }

// liveStream opens path on a real listener (hdr its headers) and returns its
// events as they arrive, and a stop.
func (f *pageFixture) liveStream(t *testing.T, path string, hdr map[string]string) (<-chan liveEvent, *http.Response, func()) {
	t.Helper()
	srv := httptest.NewServer(f.h)
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+path, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	res, err := srv.Client().Do(req)
	if err != nil {
		cancel()
		srv.Close()
		t.Fatal(err)
	}
	out := make(chan liveEvent, 64)
	go func() {
		defer close(out)
		sc := bufio.NewScanner(res.Body)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		var e liveEvent
		for sc.Scan() {
			l := sc.Text()
			switch {
			case strings.HasPrefix(l, "event: "):
				e.event = strings.TrimPrefix(l, "event: ")
			case strings.HasPrefix(l, "data: "):
				e.data = strings.TrimPrefix(l, "data: ")
			case l == "" && e.event != "":
				out <- e
				e = liveEvent{}
			}
		}
	}()
	return out, res, func() { cancel(); _ = res.Body.Close(); srv.Close() }
}

// next is the next event of kind, or a failure after wait.
func next(t *testing.T, ch <-chan liveEvent, kind string, wait time.Duration) liveEvent {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatalf("the stream ended before a %q event", kind)
			}
			if e.event == kind {
				return e
			}
		case <-deadline:
			t.Fatalf("no %q event within %s", kind, wait)
		}
	}
}

// none asserts no event of kind arrives within wait.
func none(t *testing.T, ch <-chan liveEvent, kind string, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.event == kind {
				t.Fatalf("an unexpected %q event: %s", kind, e.data)
			}
		case <-deadline:
			return
		}
	}
}

// slowPoll makes the streams re-read only when woken, so an event that
// arrives proves the wake (and set back after).
func slowPoll(t *testing.T, d time.Duration) {
	old := pageLiveIdle
	pageLiveIdle = d
	t.Cleanup(func() { pageLiveIdle = old })
}

// TestAPublishedVersionReachesAnOpenShell: page_update wakes the link's and
// the owner's open streams at once; the link's says only that a version
// exists ({}), the owner's which one.
//
// 🔴 REGRESSION TEST: at the base there is no stream (404), so a published
// version reached no open viewer.
func TestAPublishedVersionReachesAnOpenShell(t *testing.T) {
	slowPoll(t, time.Hour)
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Scoreboard", formBlocks)
	l := f.liveLink(t, f.owner, id)
	link, _, stop := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop()
	own, res, stop2 := f.liveStream(t, pagePath(id)+"/live?since=1", f.ownerHdr())
	defer stop2()
	if ct := res.Header.Get("Content-Type"); ct != "text/event-stream; charset=utf-8" || res.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("the owner's stream: %q / %q", ct, res.Header.Get("Cache-Control"))
	}
	none(t, link, "version", 300*time.Millisecond)
	if out := f.tool(t, f.agent, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(`[{"type":"markdown","text":"v2"}]`)}); pnum(out["version"]) != 2 {
		t.Fatalf("page_update: %v", out)
	}
	if e := next(t, link, "version", 3*time.Second); e.data != `{}` {
		t.Errorf("the link's version event says %s; want only that one exists ({})", e.data)
	}
	if e := next(t, own, "version", 3*time.Second); e.data != `{"version":2}` {
		t.Errorf("the owner's version event: %s", e.data)
	}
	// A stream opened BEHIND the current version learns at once.
	late, _, stop3 := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop3()
	next(t, late, "version", 3*time.Second)
	// And one at it learns nothing.
	cur, _, stop4 := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=2", nil)
	defer stop4()
	none(t, cur, "version", 300*time.Millisecond)
}

// TestAVersionNoWakeReachesStillArrivesByThePoll: a version written behind
// the server's back (another replica: the store directly) reaches an open
// stream at its next poll.
func TestAVersionNoWakeReachesStillArrivesByThePoll(t *testing.T) {
	slowPoll(t, 100*time.Millisecond)
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Ticker", formBlocks)
	l := f.liveLink(t, f.owner, id)
	link, _, stop := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop()
	blocks, size, err := pages.Validate([]pages.Block{{Type: pages.BlockMarkdown, Text: "v2"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.pages.AddVersion(f.as(f.owner, authz.ViaAgent), pages.Creator{AgentID: f.agent.ID, Label: f.agent.Name}, id, "Ticker", blocks, size); err != nil {
		t.Fatal(err)
	}
	next(t, link, "version", 3*time.Second)
}

// TestPageDataReachesTheSubscriber: page_data_put and the owner's token's
// PUT reach an open stream at once; a stream opened later gets every
// current value; null deletes.
func TestPageDataReachesTheSubscriber(t *testing.T) {
	slowPoll(t, time.Hour)
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Weather", formBlocks)
	l := f.liveLink(t, f.owner, id)
	link, _, stop := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop()
	none(t, link, "data", 200*time.Millisecond)

	out := f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "temp", "value": map[string]any{"c": 21.5, "at": "noon"}})
	if pnum(out["bytes"]) != int64(len("temp")+len(`{"at":"noon","c":21.5}`)) {
		t.Fatalf("page_data_put: %v", out)
	}
	// The value as the database keeps it: JSONB orders an object's keys its
	// own way (shorter first), which the docs say.
	if e := next(t, link, "data", 3*time.Second); e.data != `{"key":"temp","value":{"c":21.5,"at":"noon"}}` {
		t.Errorf("the data event: %s", e.data)
	}
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	w := f.call(t, http.MethodPut, "/api/pages/"+strconv.FormatInt(id, 10)+"/data/wind", strings.NewReader(` [3, "NE"] `), tok)
	if w.Code != http.StatusOK {
		t.Fatalf("PUT: %d %s", w.Code, w.Body.String())
	}
	if e := next(t, link, "data", 3*time.Second); e.data != `{"key":"wind","value":[3,"NE"]}` {
		t.Errorf("the PUT's data event: %s", e.data)
	}
	// A view opened now gets both, in key order.
	late, _, stop2 := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop2()
	a, b := next(t, late, "data", 3*time.Second), next(t, late, "data", 3*time.Second)
	if a.data != `{"key":"temp","value":{"c":21.5,"at":"noon"}}` || b.data != `{"key":"wind","value":[3,"NE"]}` {
		t.Errorf("a later view's values: %s, %s", a.data, b.data)
	}
	// null deletes, and says so.
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "temp", "value": nil})
	if e := next(t, link, "data", 3*time.Second); e.data != `{"key":"temp","value":null}` {
		t.Errorf("the delete: %s", e.data)
	}
	if d, _ := f.pages.Data(f.as(f.owner, authz.ViaSession), id); len(d) != 1 || string(d["wind"]) != `[3,"NE"]` {
		t.Errorf("stored: %v", d)
	}
}

// TestALinksStreamCarriesOnlyItsOwnPage: data put on page B never reaches
// page A's link stream; the control put on A does.
func TestALinksStreamCarriesOnlyItsOwnPage(t *testing.T) {
	slowPoll(t, 50*time.Millisecond)
	f := newPageFixture(t)
	a := f.create(t, f.agent, "Page A", formBlocks)
	b := f.create(t, f.agent, "Page B", formBlocks)
	la := f.liveLink(t, f.owner, a)
	sa, _, stop := f.liveStream(t, pages.LinkPath(la.Token)+"/live?since=1", nil)
	defer stop()
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": b, "key": "secret", "value": "only B's"})
	none(t, sa, "data", 500*time.Millisecond)
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": a, "key": "open", "value": "A's"})
	if e := next(t, sa, "data", 3*time.Second); e.data != `{"key":"open","value":"A's"}` {
		t.Errorf("CONTROL: A's own data: %s", e.data)
	}
	// A revoked link's stream is the one 404.
	if _, err := f.pages.RevokeLink(f.as(f.owner, authz.ViaSession), a, la.ID); err != nil {
		t.Fatal(err)
	}
	if w := f.get(t, pages.LinkPath(la.Token)+"/live", nil); w.Code != http.StatusNotFound || w.Body.String() != pageLinkGone {
		t.Errorf("a revoked link's stream: %d %s", w.Code, w.Body.String())
	}
}

// TestPageDataIsWrittenOnlyByItsCreatorAndItsOwnersToken: no token 401,
// the hook token 403, another person's token and another creator's tool the
// 404 of no such page; nothing stored.
func TestPageDataIsWrittenOnlyByItsCreatorAndItsOwnersToken(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Private", formBlocks)
	path := "/api/pages/" + strconv.FormatInt(id, 10) + "/data/k"
	for name, c := range map[string]struct {
		hdr  map[string]string
		want int
	}{
		"no credential":          {nil, http.StatusUnauthorized},
		"the hook token":         {pageBearer(connTestHookToken), http.StatusForbidden},
		"another person's token": {pageBearer(mintPersonalToken(t, f.connFixture, f.other)), http.StatusNotFound},
		"the owner's session":    {f.ownerHdr(), http.StatusUnauthorized},
		"a wrong secret":         {pageBearer("not-the-hook-token-0123456789"), http.StatusForbidden},
	} {
		if w := f.call(t, http.MethodPut, path, strings.NewReader(`1`), c.hdr); w.Code != c.want {
			t.Errorf("%s: %d %s; want %d", name, w.Code, w.Body.String(), c.want)
		}
	}
	if out := f.tool(t, f.agent2, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": 1}); out["error"] == nil {
		t.Errorf("another agent of the same owner wrote the page's data: %v", out)
	}
	if out := f.tool(t, f.otherAgent, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": 1}); out["error"] == nil {
		t.Errorf("another owner's agent wrote the page's data: %v", out)
	}
	if d, _ := f.pages.Data(f.as(f.owner, authz.ViaSession), id); len(d) != 0 {
		t.Errorf("a refused write stored: %v", d)
	}
	// Control: the owner's own token writes.
	if w := f.call(t, http.MethodPut, path, strings.NewReader(`1`), pageBearer(mintPersonalToken(t, f.connFixture, f.owner))); w.Code != http.StatusOK {
		t.Errorf("CONTROL: the owner's token: %d %s", w.Code, w.Body.String())
	}
	// A share link has no write at all.
	l := f.liveLink(t, f.owner, id)
	for _, m := range []string{http.MethodPut, http.MethodPost} {
		if w := f.call(t, m, pages.LinkPath(l.Token)+"/data/k", strings.NewReader(`1`), nil); w.Code < 400 {
			t.Errorf("%s through the link: %d", m, w.Code)
		}
	}
}

// TestPageDataIsCapped: a bad key, a value over 64 KiB, a page over 256 KiB
// and a 65th key are refused, each in its own words; nothing past a cap is
// stored.
func TestPageDataIsCapped(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Big", formBlocks)
	put := func(key string, v any) map[string]any {
		return f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": key, "value": v})
	}
	refused := func(out map[string]any, want string) {
		t.Helper()
		if e, _ := out["error"].(string); !strings.Contains(e, want) {
			t.Errorf("%v; want %q", out, want)
		}
	}
	refused(put("bad key", 1), "a data key is")
	refused(put("big", strings.Repeat("a", pages.MaxDataValueBytes)), "a data value is at most 64 KiB")
	// Four values of ~63.5 KiB fit (each under the value cap); the fifth
	// passes the 256 KiB page cap.
	v := strings.Repeat("b", 65000)
	for i := range 4 {
		if out := put("v"+strconv.Itoa(i), v); out["error"] != nil {
			t.Fatalf("value %d: %v", i, out)
		}
	}
	refused(put("v4", v), "the page's data is full")
	for i := range 4 {
		put("v"+strconv.Itoa(i), nil)
	}
	for i := range pages.MaxDataKeys {
		if out := put("k"+strconv.Itoa(i), i); out["error"] != nil {
			t.Fatalf("key %d: %v", i, out)
		}
	}
	refused(put("one-more", 1), "64 keys")
	if d, _ := f.pages.Data(f.as(f.owner, authz.ViaSession), id); len(d) != pages.MaxDataKeys {
		t.Errorf("%d keys stored; want %d", len(d), pages.MaxDataKeys)
	}
}

// liveFrom is a GET of path from client address addr (no cookie unless
// hdr), served to the end (pageLiveMax bounds it), its body.
func (f *pageFixture) liveFrom(t *testing.T, path, addr string, hdr map[string]string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.RemoteAddr = net.JoinHostPort(addr, "40000")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

// TestOneViewerCannotSwitchOffALinksLiveUpdates: past pageLiveLimit connects
// a minute from ONE client address, that address is answered "busy" with a
// retry (200, so the browser comes back later rather than stopping for
// good), while another address on the same link, and the owner, still get
// their stream.
//
// 🔴 REGRESSION TEST (audit round 1, #1556 🟡3): the limit was the link's,
// shared by every viewer, and answered 429, which ends EventSource.
func TestOneViewerCannotSwitchOffALinksLiveUpdates(t *testing.T) {
	old := pageLiveLimit
	pageLiveLimit = 2
	t.Cleanup(func() { pageLiveLimit = old })
	oldMax := pageLiveMax
	pageLiveMax = 10 * time.Millisecond
	t.Cleanup(func() { pageLiveMax = oldMax })
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Busy", formBlocks)
	l := f.liveLink(t, f.owner, id)
	path := pages.LinkPath(l.Token) + "/live"
	for i := range 2 {
		if code, body := f.liveFrom(t, path, "198.51.100.7", nil); code != http.StatusOK || strings.Contains(body, "event: busy") {
			t.Fatalf("connect %d: %d %q", i, code, body)
		}
	}
	code, body := f.liveFrom(t, path, "198.51.100.7", nil)
	if code != http.StatusOK || !strings.Contains(body, "event: busy") || !regexp.MustCompile(`^retry: \d+\n`).MatchString(body) {
		t.Errorf("the third connect from one address: %d %q; want 200, a retry and busy", code, body)
	}
	if code, body := f.liveFrom(t, path, "203.0.113.9", nil); code != http.StatusOK || strings.Contains(body, "event: busy") {
		t.Errorf("another viewer of the same link: %d %q", code, body)
	}
	if w := f.get(t, pagePath(id)+"/live", f.ownerHdr()); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "event: busy") {
		t.Errorf("the owner's stream, counted apart: %d", w.Code)
	}
}

// TestARevokedLinksOpenStreamEndsAndCarriesNothingMore: a stream open
// through a link that is then revoked sends nothing more and ends — at once
// when this server revoked it (the owner's Revoke), and, revoked behind the
// server's back (another replica: the store directly), before the next
// event it would have sent.
//
// 🔴 REGRESSION TEST (audit round 1, #1556 🔴1): the link was checked only
// at connect, and a revoked viewer kept getting data for up to ten minutes.
func TestARevokedLinksOpenStreamEndsAndCarriesNothingMore(t *testing.T) {
	slowPoll(t, time.Hour)
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Leaky", formBlocks)

	// Revoked by the owner here: the stream ends with no write at all.
	l := f.liveLink(t, f.owner, id)
	s1, _, stop1 := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop1()
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "before"})
	next(t, s1, "data", 3*time.Second) // CONTROL: the open stream carries data
	body, hdr := form(url.Values{})
	if w := f.call(t, http.MethodPost, pagePath(id)+"/links/"+strconv.FormatInt(l.ID, 10)+"/revoke", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusSeeOther {
		t.Fatalf("revoke: %d", w.Code)
	}
	endsWithout(t, s1, "data", 3*time.Second)

	// Revoked behind the server's back: the next write's event never comes.
	old := pageLiveRecheck
	pageLiveRecheck = 0
	t.Cleanup(func() { pageLiveRecheck = old })
	l2 := f.liveLink(t, f.owner, id)
	s2, _, stop2 := f.liveStream(t, pages.LinkPath(l2.Token)+"/live?since=1", nil)
	defer stop2()
	next(t, s2, "data", 3*time.Second) // the current value, on connect
	if _, err := f.pages.RevokeLink(f.as(f.owner, authz.ViaSession), id, l2.ID); err != nil {
		t.Fatal(err)
	}
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "after"})
	endsWithout(t, s2, "data", 3*time.Second)
}

// endsWithout asserts ch ends within wait with no event of kind on it.
func endsWithout(t *testing.T, ch <-chan liveEvent, kind string, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return
			}
			if e.event == kind {
				t.Fatalf("LEAK: a %q event after the revoke: %s", kind, e.data)
			}
		case <-deadline:
			t.Fatalf("the stream did not end within %s", wait)
		}
	}
}

// TestOneReadServesEveryStreamOfAPage: ten writes in a burst, with five
// streams open on the page, are read from the database a handful of times
// (the feed's debounced read), not fifty; every stream gets the last value.
//
// 🔴 REGRESSION TEST (audit round 1, #1556 🟡2): each stream re-read the
// page on every write.
func TestOneReadServesEveryStreamOfAPage(t *testing.T) {
	slowPoll(t, time.Hour)
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Ticker", formBlocks)
	l := f.liveLink(t, f.owner, id)
	var streams []<-chan liveEvent
	for range 5 {
		s, _, stop := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
		defer stop()
		streams = append(streams, s)
	}
	before := f.liveReads()
	for i := range 10 {
		f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "n", "value": i})
	}
	for i, s := range streams {
		deadline := time.After(3 * time.Second)
		for got := ""; got != `{"key":"n","value":9}`; {
			select {
			case e := <-s:
				got = e.data
			case <-deadline:
				t.Fatalf("stream %d never got the last value", i)
			}
		}
	}
	// Every read the burst scheduled has fired by now (the debounce is 250 ms).
	time.Sleep(4 * pageLiveDebounce)
	if n := f.liveReads() - before; n < 1 || n > 4 {
		t.Errorf("%d feed reads for 10 writes and 5 streams; want 1 to 4", n)
	}
}

func (f *pageFixture) liveReads() int {
	f.srv.pageState.live.mu.Lock()
	defer f.srv.pageState.live.mu.Unlock()
	return f.srv.pageState.live.reads
}

// TestTheShellsOpenTheirStream: the link's shell and the owner's view carry
// their stream at the version they show; ?v= pins the owner.
func TestTheShellsOpenTheirStream(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Feed", formBlocks)
	l := f.liveLink(t, f.owner, id)
	if w := f.get(t, pages.LinkPath(l.Token), nil); !strings.Contains(w.Body.String(), `var SRC="`+pages.LinkPath(l.Token)+`/live?since=1",PINNED=false`) {
		t.Errorf("the link's shell opens no stream")
	}
	if w := f.get(t, pageViewPath(id), f.ownerHdr()); !strings.Contains(w.Body.String(), `var SRC="`+pagePath(id)+`/live?since=1",PINNED=false`) {
		t.Errorf("the owner's view opens no stream")
	}
	if w := f.get(t, pageViewPath(id)+"?v=1", f.ownerHdr()); !strings.Contains(w.Body.String(), `var SRC="`+pagePath(id)+`/live?since=1",PINNED=true`) {
		t.Errorf("the owner's pinned view is not pinned")
	}
	// The view framed in a session's panel holds no stream (one of many
	// frames on that screen, each a connection on HTTP/1.1).
	if w := f.get(t, pageViewPath(id)+"?embed=1", f.ownerHdr()); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "EventSource") {
		t.Errorf("the embedded owner's view opens a stream: %d", w.Code)
	}
}

// TestAViewerIsAnIPv6SlashSixtyFour: two addresses in one IPv6 /64 are one
// viewer of a link (its connect share is theirs together); an address in
// another /64 is another viewer.
//
// 🔴 REGRESSION TEST (audit round 2, #1556 🟡1): the raw address was the
// key, so one host could pose as many viewers.
func TestAViewerIsAnIPv6SlashSixtyFour(t *testing.T) {
	old := pageLiveLimit
	pageLiveLimit = 2
	t.Cleanup(func() { pageLiveLimit = old })
	oldMax := pageLiveMax
	pageLiveMax = 10 * time.Millisecond
	t.Cleanup(func() { pageLiveMax = oldMax })
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Six", formBlocks)
	l := f.liveLink(t, f.owner, id)
	path := pages.LinkPath(l.Token) + "/live"
	for _, a := range []string{"2001:db8:1:2::1", "2001:db8:1:2::2"} {
		if _, body := f.liveFrom(t, path, a, nil); strings.Contains(body, "event: busy") {
			t.Fatalf("%s: busy within the share", a)
		}
	}
	if _, body := f.liveFrom(t, path, "2001:db8:1:2:ffff::9", nil); !strings.Contains(body, "event: busy") {
		t.Errorf("a third address in the same /64 is not counted with the other two")
	}
	if _, body := f.liveFrom(t, path, "2001:db8:1:3::1", nil); strings.Contains(body, "event: busy") {
		t.Errorf("CONTROL: an address in another /64 is busy too")
	}
}

// TestACrossReplicaRevokeIsBoundedByTheRecheck: with the re-check at a
// small, non-zero interval, a link revoked behind the server's back gets no
// event sent once that interval has passed since the stream's last check.
func TestACrossReplicaRevokeIsBoundedByTheRecheck(t *testing.T) {
	slowPoll(t, time.Hour)
	old := pageLiveRecheck
	pageLiveRecheck = 300 * time.Millisecond
	t.Cleanup(func() { pageLiveRecheck = old })
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Bound", formBlocks)
	l := f.liveLink(t, f.owner, id)
	s, _, stop := f.liveStream(t, pages.LinkPath(l.Token)+"/live?since=1", nil)
	defer stop()
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "before"})
	next(t, s, "data", 3*time.Second)
	if _, err := f.pages.RevokeLink(f.as(f.owner, authz.ViaSession), id, l.ID); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * pageLiveRecheck)
	f.tool(t, f.agent, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "after"})
	endsWithout(t, s, "data", 3*time.Second)
}

// TestARemovedMemberStopsReceivingATeamsPage: a team's page open in the
// creator's and two members' own views; one member removed here (the
// team's closer) has their stream ended at once; another removed behind
// the server's back (the store alone) gets nothing more and their stream
// ends; the creator's stream keeps receiving (the control).
//
// 🔴 REGRESSION TEST (audit round 2, #1556 🔴1): the owner's stream on a
// team's page never checked the membership again.
func TestARemovedMemberStopsReceivingATeamsPage(t *testing.T) {
	slowPoll(t, time.Hour)
	old := pageLiveRecheck
	pageLiveRecheck = 0
	t.Cleanup(func() { pageLiveRecheck = old })
	f := newTeamPageFixture(t)
	id := f.teamPage(t, "Team board")
	open := func(uid int64) <-chan liveEvent {
		f.session = uid
		ch, _, stop := f.liveStream(t, pagePath(id)+"/live?since=2", f.operator())
		t.Cleanup(stop)
		return ch
	}
	creator, viewer, both := open(f.creator), open(f.viewer), open(f.both)
	put := func(v string) {
		if out := f.teamTool(t, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": v}); out["error"] != nil {
			t.Fatalf("page_data_put: %v", out)
		}
	}
	put("one")
	for _, ch := range []<-chan liveEvent{creator, viewer, both} {
		next(t, ch, "data", 3*time.Second)
	}
	sys := authz.System(context.Background())
	by := users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}
	// Removed here: the team's closer ends the stream with no write at all.
	if err := f.users.RemoveTeamMember(sys, by, f.teamA, f.viewer); err != nil {
		t.Fatal(err)
	}
	f.srv.teamMembershipEnded(f.teamA, f.viewer)
	endsWithout(t, viewer, "data", 3*time.Second)
	// Removed behind the server's back: the next value never reaches them.
	if err := f.users.RemoveTeamMember(sys, by, f.teamA, f.both); err != nil {
		t.Fatal(err)
	}
	put("two")
	endsWithout(t, both, "data", 3*time.Second)
	if e := next(t, creator, "data", 3*time.Second); e.data != `{"key":"k","value":"two"}` {
		t.Errorf("CONTROL: the creator's stream: %s", e.data)
	}
}

// TestACrossReplicaMemberRemovalIsBoundedByTheRecheck: with the re-check at
// a small, non-zero interval, a member removed behind the server's back
// (the store alone) is sent nothing once that interval has passed since
// their stream's last check, and the stream ends.
func TestACrossReplicaMemberRemovalIsBoundedByTheRecheck(t *testing.T) {
	slowPoll(t, time.Hour)
	old := pageLiveRecheck
	pageLiveRecheck = 300 * time.Millisecond
	t.Cleanup(func() { pageLiveRecheck = old })
	f := newTeamPageFixture(t)
	id := f.teamPage(t, "Bounded board")
	f.session = f.viewer
	ch, _, stop := f.liveStream(t, pagePath(id)+"/live?since=2", f.operator())
	defer stop()
	if out := f.teamTool(t, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "one"}); out["error"] != nil {
		t.Fatal(out)
	}
	next(t, ch, "data", 3*time.Second)
	sys := authz.System(context.Background())
	if err := f.users.RemoveTeamMember(sys, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}, f.teamA, f.viewer); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * pageLiveRecheck)
	if out := f.teamTool(t, pageDataPutTool, map[string]any{"page_id": id, "key": "k", "value": "two"}); out["error"] != nil {
		t.Fatal(out)
	}
	endsWithout(t, ch, "data", 3*time.Second)
}
