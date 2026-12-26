package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/clientaddr"
	"github.com/ZacxDev/muster/internal/features"
	"github.com/ZacxDev/muster/internal/pages"
)

// ---------------------------------------------------------------------------
// LIVE UPDATES (docs/pages.md "Live updates"). An open page's SHELL — muster's
// own document, on muster's origin — holds one server-sent event stream:
//
//   - GET /s/{token}/live?since=N — a share link's; the link is the
//     credential (requirePageLink), as on every /s/ route.
//   - GET /pages/{id}/live?since=N — the owner's own view's, their session.
//
// It carries two events: "version", when the page's current version is no
// longer N (the shell then reloads, keeping the scroll, unless the viewer
// has typed into the page), and "data", each key of the page's live data
// (pages/live.go), all of them on connect and each again when it changes.
//
// 🔴 THE PAGE'S FRAME STILL HAS NO NETWORK TO MUSTER: the stream is the
// shell's own fetch (EventSource, connect-src 'self'), and the shell hands
// each data value to the frame over the SDK's private port. A share link's
// stream says only that a new version exists ("version" {}) — never which, a
// title or anything else — and reads only its own link's page.
//
// 🔴 A STREAM LIVES ONLY AS LONG AS ITS CREDENTIAL (audit round 1, #1556 🔴1).
// The door is checked again — the link by its token (LinkByToken: live, not
// expired, not revoked), the feature on, a password session's cookie still
// valid (a GoTrue session's request context is ended by its own sign-out,
// accounts.go track) — before any event is sent once pageLiveRecheck has
// passed since the last check, whenever this server revoked or closed one of
// the page's links (pageLiveRecheck, a generation on the feed), and every
// pageLiveIdle. A failed check ends the stream, and nothing is sent after it.
//
// ONE READ PER PAGE, NOT PER STREAM (#1556 🟡2): a page's open streams share
// one feed. A write here wakes the feed (pageLiveWake), which reads the page
// ONCE after pageLiveDebounce, however many writes and streams there are, and
// hands every stream the same snapshot; the feed re-reads every pageLiveIdle
// while it has a stream, so a version published by another replica, or by a
// path that wakes nothing, still arrives.
//
// SHARES, NOT ONE POOL (#1556 🟡3): a link's streams are counted per link AND
// per viewer (client address), the owner's per person, and a stream refused
// for its share is answered 200 with a "busy" event and a jittered retry:
// the browser reconnects later instead of giving up (a 429 would end
// EventSource for good), and the shell backs off too.
// ---------------------------------------------------------------------------

const (
	pageDataPutTool = "page_data_put"
	// pageDataAPIPath is a script's write of one key (the personal token).
	pageDataAPIPath = "/api/pages/{id}/data/{key}"
)

// The live stream's bounds. Vars so a test can shorten them.
var (
	// pageLiveIdle is how often a page's feed re-reads it with nothing waking
	// it, and a stream re-checks its door with nothing to send.
	pageLiveIdle = 30 * time.Second
	// pageLiveDebounce is how long a wake waits for more before the one read.
	pageLiveDebounce = 250 * time.Millisecond
	// pageLiveRecheck: a stream re-checks its door before sending once this
	// has passed since its last check.
	pageLiveRecheck = 5 * time.Second
	pageLiveKeep    = 25 * time.Second
	pageLiveMax     = 10 * time.Minute
	pageLiveRetryMS = 5000
	// pageLiveBusyRetryMS: a refused stream's retry, plus up to as much again
	// of jitter.
	pageLiveBusyRetryMS = 20000
	// pageLiveLimit: connects a minute per viewer of a link (per person for
	// the owner's view).
	pageLiveLimit = 120
	// pageLiveViewerConns: streams open at once per viewer of a link, or per
	// person for the owner's view; pageLiveConns per link in all;
	// pageLiveTotal on the server.
	pageLiveViewerConns = 8
	pageLiveConns       = 200
	pageLiveTotal       = 2000
	pageDataPutLimit    = 600
)

// liveSnap is what a page's feed read: its current version and data. gen
// is the feed's recheck generation when it was read; ok false is a page
// that could not be read (gone), which ends every stream.
type liveSnap struct {
	// seq orders a feed's snapshots: a stream drops one not newer than the
	// last it took (its first came from snapshot, outside the refreshes).
	seq     uint64
	version int
	data    map[string]json.RawMessage
	gen     uint64
	ok      bool
}

// pageFeed is one page's shared read (pageLive).
type pageFeed struct {
	logger *log.Logger
	// rmu serializes the feed's reads, so a slow read never hands out an
	// older snapshot after a newer one (audit round 2, #1556 🟡2).
	rmu  sync.Mutex
	seq  uint64
	subs map[chan liveSnap]struct{}
	// idleEvery and debounce are pageLiveIdle and pageLiveDebounce as the
	// feed was made: read once, under p.mu, so the feed's goroutines never
	// read the globals a test resets (audit round 3, #1556 🟡2).
	idleEvery, debounce time.Duration
	read                func() liveSnap
	pending             bool
	gen                 uint64
	stop                chan struct{}
}

// pageLive is the live streams' process state: each page's feed and the
// open streams' counts.
type pageLive struct {
	mu    sync.Mutex
	feeds map[int64]*pageFeed
	open  map[string]int
	all   int
	// reads counts the feeds' reads (a test's instrument).
	reads int
}

// subscribe registers a stream of page id under every key of keys (each
// capped: keys[i] at caps[i]) and pageLiveTotal in all; read is how the
// page's feed reads it (the first stream's, as the page's owner). ok false
// when a share is full. logger takes a panic of the feed's goroutines.
func (p *pageLive) subscribe(logger *log.Logger, id int64, keys []string, caps []int, read func() liveSnap) (snaps <-chan liveSnap, leave func(), ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.feeds == nil {
		p.feeds, p.open = map[int64]*pageFeed{}, map[string]int{}
	}
	if p.all >= pageLiveTotal {
		return nil, nil, false
	}
	for i, k := range keys {
		if p.open[k] >= caps[i] {
			return nil, nil, false
		}
	}
	f := p.feeds[id]
	if f == nil {
		f = &pageFeed{logger: logger, subs: map[chan liveSnap]struct{}{}, read: read, stop: make(chan struct{}), idleEvery: pageLiveIdle, debounce: pageLiveDebounce}
		p.feeds[id] = f
		safeGo(f.logger, "page live feed", func() { p.idle(id, f, f.idleEvery) })
	}
	c := make(chan liveSnap, 1)
	f.subs[c] = struct{}{}
	for _, k := range keys {
		p.open[k]++
	}
	p.all++
	var once sync.Once
	return c, func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(f.subs, c)
			if len(f.subs) == 0 && p.feeds[id] == f {
				delete(p.feeds, id)
				close(f.stop)
			}
			for _, k := range keys {
				if p.open[k]--; p.open[k] <= 0 {
					delete(p.open, k)
				}
			}
			p.all--
		})
	}, true
}

// idle re-reads page id's feed every interval while it has a stream.
func (p *pageLive) idle(id int64, f *pageFeed, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-f.stop:
			return
		case <-t.C:
			p.wake(id)
		}
	}
}

// wake has page id's feed read it once, pageLiveDebounce from now (a wake
// while one is pending joins it).
func (p *pageLive) wake(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f := p.feeds[id]
	if f == nil || f.pending {
		return
	}
	f.pending = true
	// The timer's own goroutine: a panic in the read must not end the process.
	time.AfterFunc(f.debounce, func() {
		defer recoverGoroutine(f.logger, "page live read")
		p.refresh(id, f)
	})
}

// snapshot reads page id's feed now, on the same serialized path as the
// refreshes (rmu, seq): a stream's first snapshot, so no read that started
// before it can be taken after it.
func (p *pageLive) snapshot(id int64) liveSnap {
	p.mu.Lock()
	f := p.feeds[id]
	p.mu.Unlock()
	if f == nil {
		return liveSnap{}
	}
	f.rmu.Lock()
	defer f.rmu.Unlock()
	snap := f.read()
	f.seq++
	snap.seq = f.seq
	p.mu.Lock()
	snap.gen = f.gen
	p.mu.Unlock()
	return snap
}

// recheck tells page id's streams to check their door again before they
// send anything more (a link of the page was revoked or closed here), and
// reads the page.
func (p *pageLive) recheck(id int64) {
	p.mu.Lock()
	if f := p.feeds[id]; f != nil {
		f.gen++
	}
	p.mu.Unlock()
	p.wake(id)
}

// refresh is the feed's one read, handed to every stream (a stream that
// has not taken the last one gets this one instead).
//
// One read at a time per feed (rmu): a wake during a read schedules the
// next, which reads after it, so the snapshots go out in order. The
// generation is taken AFTER the read: a recheck during it is on the
// snapshot it produces.
func (p *pageLive) refresh(id int64, f *pageFeed) {
	f.rmu.Lock()
	defer f.rmu.Unlock()
	p.mu.Lock()
	f.pending = false
	p.reads++
	p.mu.Unlock()
	snap := f.read()
	f.seq++
	snap.seq = f.seq
	p.mu.Lock()
	defer p.mu.Unlock()
	snap.gen = f.gen
	for c := range f.subs {
		select {
		case <-c:
		default:
		}
		c <- snap
	}
}

// pageLiveWake is the one call every write that changes what an open page
// shows makes: a new or rolled-back current version, a data key.
func (s *Server) pageLiveWake(id int64) { s.pageState.live.wake(id) }

// pageLiveRecheck is the call every revoke or close of a page's link makes:
// its open streams check their door before sending anything more.
func (s *Server) pageLiveRecheck(id int64) { s.pageState.live.recheck(id) }

// handlePageLinkLive is GET /s/{token}/live: the link's page's stream.
func (s *Server) handlePageLinkLive(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	token := r.PathValue("token")
	// A viewer is a client address as every rate limit keys it: an IPv6
	// address by its /64, so one host cannot pose as many viewers.
	viewer := "link-" + strconv.FormatInt(l.ID, 10) + "-" + clientaddr.RateKey(clientIP(r))
	door := func(ctx context.Context) bool {
		if !s.pagesOn() {
			return false
		}
		now, err := s.ext.Pages.LinkByToken(ctx, token)
		return err == nil && now.ID == l.ID && now.PageID == l.PageID
	}
	s.servePageLive(w, r, l.PageID, false, viewer,
		[]string{viewer, "link-" + strconv.FormatInt(l.ID, 10)}, []int{pageLiveViewerConns, pageLiveConns}, door)
}

// handlePageOwnerLive is GET /pages/{id}/live: the owner's own view's.
func (s *Server) handlePageOwnerLive(w http.ResponseWriter, r *http.Request) {
	if !s.pagesOn() {
		s.writeFeatureDisabled(w, r, features.Pages)
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	p, err := s.ext.Pages.Page(r.Context(), id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	uid := pageActor(r.Context())
	person := "user-" + strconv.FormatInt(uid, 10)
	password := s.hasValidSession(r)
	// 🔴 A MEMBER'S VIEW OF A TEAM'S PAGE LIVES ONLY AS LONG AS THE
	// MEMBERSHIP (audit round 2, #1556 🔴1): the stream is registered with
	// the team surface's closer (teamLiveOpen: a removal here ends it at
	// once), and its door reads the membership again when its re-check is
	// due, so a removal on another replica stops its sends within
	// pageLiveRecheck (5 s) of its last check, and ends it within the
	// team sweep's interval (DisableSweepInterval, 10 s) with nothing to
	// send. The membership is read once more right after the registration,
	// so a removal between the door and it is not missed.
	team := int64(0)
	if memberOnTeamPage(r.Context(), p) {
		ctx, done := s.teamLiveOpen(r.Context(), p.OwnerID, uid, authz.TeamViewer, errTeamStreamClosed)
		defer done()
		if !s.stillTeamMember(p.OwnerID, uid) {
			http.NotFound(w, r)
			return
		}
		r = r.WithContext(ctx)
		team = p.OwnerID
	}
	door := func(context.Context) bool {
		// A password session's cookie is checked again (its expiry); a GoTrue
		// session's sign-out ends this request's context itself.
		return s.pagesOn() && (!password || s.hasValidSession(r)) && (team == 0 || s.stillTeamMember(team, uid))
	}
	s.servePageLive(w, r, id, true, person, []string{person}, []int{pageLiveViewerConns}, door)
}

// stillTeamMember reports whether person is a member of team now (any
// role), read from the account store; a failed read is no (the stream ends
// and the browser reconnects through the door). No membership reader: the
// in-process closes and the sweep are all there is.
func (s *Server) stillTeamMember(team, person int64) bool {
	mr, ok := s.ext.Users.(membershipsReader)
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ms, err := mr.MembershipsAmong(ctx, []int64{person})
	if err != nil {
		return false
	}
	for _, m := range ms[person] {
		if m.Team == team {
			return true
		}
	}
	return false
}

// ownerLive is the owner's view's live stream: none for the view framed in a
// session's panel (embed), which is one of many frames a session's screen
// holds — on plain HTTP/1.1 a browser keeps only six connections to an
// origin, and every open stream holds one (#1556 🟡4). Pinned for ?v=N.
func ownerLive(id int64, v int, pinned, embed bool) *pages.LiveChrome {
	if embed {
		return nil
	}
	return &pages.LiveChrome{Src: pages.LiveSrc(pagePath(id)+"/live", v), Pinned: pinned}
}

// liveState is what a stream last sent.
type liveState struct {
	version int
	data    map[string]json.RawMessage
}

// pageLiveBusy answers a stream refused for its share: 200, a "busy" event
// and a jittered retry, so the browser comes back later rather than stopping.
func pageLiveBusy(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, "retry: %d\n\nevent: busy\ndata: {}\n\n", pageLiveBusyRetryMS+rand.IntN(pageLiveBusyRetryMS+1))
}

// servePageLive is THE stream: page id's, for the owner's
// view (owner) or a link's; rate key limits its connects, keys/caps its
// shares; door re-checks its credential.
func (s *Server) servePageLive(w http.ResponseWriter, r *http.Request, id int64, owner bool, rate string,
	keys []string, caps []int, door func(context.Context) bool) {
	// The loop's context ends on shutdown too (streams.go streamContext).
	ctx, cancel := s.streamContext(r.Context())
	defer cancel()
	if !s.pageState.liveConnects.take(rate, s.now(), pageLimitWindow, pageLiveLimit) {
		pageLiveBusy(w)
		return
	}
	// The feed reads as the stream that opened it was admitted (its
	// principal, without its cancellation: the feed outlives any one
	// stream). Every stream on the feed was admitted to this same page, and
	// checks its own door before it sends what the feed read.
	base := context.WithoutCancel(r.Context())
	read := func() liveSnap {
		rctx, cancel := context.WithTimeout(base, 10*time.Second)
		defer cancel()
		st, err := s.liveRead(rctx, id)
		return liveSnap{version: st.version, data: st.data, ok: err == nil}
	}
	snaps, leave, ok := s.pageState.live.subscribe(s.logger, id, keys, caps, read)
	if !ok {
		pageLiveBusy(w)
		return
	}
	defer leave()
	since, _ := strconv.Atoi(r.URL.Query().Get("since"))
	// The caller's own read decides it may see the page; what it is sent
	// first is the feed's serialized snapshot (round 3, #1556 🟢).
	if _, err := s.ext.Pages.Page(ctx, id); err != nil {
		http.NotFound(w, r)
		return
	}
	first := s.pageState.live.snapshot(id)
	if !first.ok {
		http.NotFound(w, r)
		return
	}
	cur := liveState{version: first.version, data: first.data}
	lastSeq := first.seq
	h := w.Header()
	h.Set("Content-Type", "text/event-stream; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	rc := http.NewResponseController(w)
	end := time.Now().Add(pageLiveMax)
	_ = rc.SetWriteDeadline(end.Add(30 * time.Second))
	w.WriteHeader(http.StatusOK)
	send := func(event string, v any) bool {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b); err != nil {
			return false
		}
		return rc.Flush() == nil
	}
	if _, err := fmt.Fprintf(w, "retry: %d\n\n", pageLiveRetryMS); err != nil {
		return
	}
	last := liveState{version: since}
	emit := func(now liveState) bool {
		if last.version > 0 && now.version != last.version {
			// 🔴 A LINK'S VIEWER IS TOLD ONLY THAT THERE IS A NEW VERSION.
			payload := map[string]any{}
			if owner {
				payload["version"] = now.version
			}
			if !send("version", payload) {
				return false
			}
		}
		last.version = now.version
		for _, k := range pages.DataKeys(now.data) {
			if old, had := last.data[k]; had && string(old) == string(now.data[k]) {
				continue
			}
			if !send("data", map[string]any{"key": k, "value": now.data[k]}) {
				return false
			}
		}
		for _, k := range pages.DataKeys(last.data) {
			if _, still := now.data[k]; !still {
				if !send("data", map[string]any{"key": k, "value": nil}) {
					return false
				}
			}
		}
		last.data = now.data
		return true
	}
	if !emit(cur) {
		return
	}
	_ = rc.Flush()
	checked, checkedGen := time.Now(), uint64(0)
	// fresh re-checks the door when it is due: a new generation (a link of
	// the page revoked here) or pageLiveRecheck since the last check.
	fresh := func(gen uint64, force bool) bool {
		if !force && gen == checkedGen && time.Since(checked) < pageLiveRecheck {
			return true
		}
		checked, checkedGen = time.Now(), gen
		return door(ctx)
	}
	keep, idle := time.NewTicker(pageLiveKeep), time.NewTicker(pageLiveIdle)
	defer keep.Stop()
	defer idle.Stop()
	stop := time.NewTimer(time.Until(end))
	defer stop.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-stop.C:
			return
		case <-keep.C:
			if _, err := io.WriteString(w, ": keep\n\n"); err != nil || rc.Flush() != nil {
				return
			}
		case <-idle.C:
			if !fresh(checkedGen, true) {
				return
			}
		case snap := <-snaps:
			if snap.seq <= lastSeq {
				continue // older than what this stream already sent
			}
			lastSeq = snap.seq
			if !snap.ok || !fresh(snap.gen, false) {
				return
			}
			if !emit(liveState{version: snap.version, data: snap.data}) {
				return
			}
		}
	}
}

// liveRead is page id's current version and data, read as ctx's principal.
func (s *Server) liveRead(ctx context.Context, id int64) (liveState, error) {
	p, err := s.ext.Pages.Page(ctx, id)
	if err != nil {
		return liveState{}, err
	}
	d, err := s.ext.Pages.Data(ctx, id)
	if err != nil {
		return liveState{}, err
	}
	return liveState{version: p.CurrentVersion, data: d}, nil
}

// --- writing the data ----------------------------------------------------------

// pageDataToolDef is page_data_put's definition.
func pageDataToolDef(id map[string]any) map[string]any {
	return objSchema(map[string]any{
		"page_id": id,
		"key":     strProp("The key: 1 to 64 letters, digits, \"_\", \"-\" or \".\", starting with a letter or digit."),
		"value":   map[string]any{"description": "Any JSON value (null deletes the key). At most " + strconv.Itoa(pages.MaxDataValueBytes>>10) + " KiB."},
	}, "page_id", "key", "value")
}

var pageDataToolDescription = "Publish live data to one of your pages WITHOUT a new version: the value under key, delivered at once to every open view " +
	"of the page (your owner's and every share link's) and to any view opened later, which reads it with muster.data.get(key) or " +
	"muster.data.subscribe(key, callback) in the page's script. Newest value wins; null deletes the key. Limits: " +
	strconv.Itoa(pages.MaxDataValueBytes>>10) + " KiB a value, " + strconv.Itoa(pages.MaxDataBytes>>10) + " KiB and " +
	strconv.Itoa(pages.MaxDataKeys) + " keys a page. A viewer of a share link reads it through the page (treat it as public to them); " +
	"only you and your owner write it."

func (s *Server) toolPageDataPut(ctx context.Context, creator pages.Creator, arguments string) string {
	var in struct {
		PageID int64           `json:"page_id"`
		Key    string          `json:"key"`
		Value  json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil || in.PageID <= 0 || in.Value == nil {
		return toolErr("arguments are {page_id, key, value}")
	}
	p, err := s.ext.Pages.PageFor(ctx, creator, in.PageID)
	if err != nil {
		return pageToolRefusal("read", in.PageID, err)
	}
	d, status, msg := s.putPageData(ctx, p.ID, "agent-"+creatorKey(creator), in.Key, in.Value)
	if status != 0 {
		return toolErr("%s", msg)
	}
	return toolJSON(map[string]any{"page_id": p.ID, "key": in.Key, "keys": pages.DataKeys(d), "bytes": pages.DataSize(d),
		"note": "Delivered to every open view of the page; a view opened later reads it too."})
}

// creatorKey is a creator's rate key.
func creatorKey(c pages.Creator) string {
	switch {
	case c.AgentID > 0:
		return "a" + strconv.FormatInt(c.AgentID, 10)
	case c.APITokenID > 0:
		return "t" + strconv.FormatInt(c.APITokenID, 10)
	}
	return "h" + c.MirrorHost
}

// putPageData is THE data write (the tool's and the API's): a rate limit
// per writer, the value cleaned and capped, stored, and the page's streams
// woken. status 0 is success; otherwise an HTTP status and its sentence.
func (s *Server) putPageData(ctx context.Context, id int64, writer, key string, raw []byte) (map[string]json.RawMessage, int, string) {
	if !pages.ValidDataKey(key) {
		return nil, http.StatusBadRequest, "a data key is 1 to 64 letters, digits, \"_\", \"-\" or \".\", starting with a letter or digit"
	}
	if !s.pageState.dataPuts.take(writer, s.now(), pageLimitWindow, pageDataPutLimit) {
		return nil, http.StatusTooManyRequests, "too many data writes in the last minute; try again in a minute"
	}
	v, err := pages.CleanDataValue(raw)
	if err != nil {
		if errors.Is(err, pages.ErrDataTooLarge) {
			return nil, http.StatusRequestEntityTooLarge, "a data value is at most " + strconv.Itoa(pages.MaxDataValueBytes>>10) + " KiB"
		}
		return nil, http.StatusBadRequest, strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")
	}
	d, err := s.ext.Pages.PutData(ctx, id, key, v)
	switch {
	case err == nil:
	case errors.Is(err, pages.ErrDataFull):
		return nil, http.StatusRequestEntityTooLarge, "the page's data is full: at most " + strconv.Itoa(pages.MaxDataBytes>>10) + " KiB and " +
			strconv.Itoa(pages.MaxDataKeys) + " keys (null deletes a key)"
	case errors.Is(err, pages.ErrDataTooLarge):
		return nil, http.StatusRequestEntityTooLarge, "a data value is at most " + strconv.Itoa(pages.MaxDataValueBytes>>10) + " KiB"
	case errors.Is(err, pages.ErrNotFound):
		return nil, http.StatusNotFound, pageResponsesNotFound
	case errors.Is(err, pages.ErrInvalid):
		return nil, http.StatusBadRequest, strings.TrimPrefix(err.Error(), pages.ErrInvalid.Error()+": ")
	default:
		s.logger.Printf("pages: page %d: put data %q: %v", id, key, err)
		return nil, http.StatusInternalServerError, "the data could not be stored"
	}
	s.pageLiveWake(id)
	return d, 0, ""
}

// handlePageDataAPI is PUT /api/pages/{id}/data/{key}: the owner's script
// writes one key. The body is the value, one JSON value (null deletes).
// The publish API's door (the owner's own personal token; a page that is not
// theirs is the 404 of no such page).
func (s *Server) handlePageDataAPI(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p, ok := personalTokenPrincipal(ctx)
	if !ok {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": PagePublishNeedPersonalToken})
		return
	}
	if !s.pagesOn() {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "shareable pages are off on this server"})
		return
	}
	id, ok := pageIDParam(r)
	if !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	}
	if _, ok := s.ownPage(ctx, p, id); !ok {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": pageResponsesNotFound})
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(pages.MaxDataValueBytes)+4<<10))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "a data value is at most " + strconv.Itoa(pages.MaxDataValueBytes>>10) + " KiB"})
			return
		}
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the request could not be read"})
		return
	}
	tok, _ := apiTokenFromContext(ctx)
	key := r.PathValue("key")
	d, status, msg := s.putPageData(ctx, id, "token-"+strconv.FormatInt(tok.ID, 10)+"-"+strconv.FormatInt(p.UserID, 10), key, raw)
	if status != 0 {
		s.writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"page_id": id, "key": key, "keys": pages.DataKeys(d), "bytes": pages.DataSize(d)})
}
