package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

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
// title or anything else — and reads only its own link's page: data of
// another page is never on it.
//
// Rate-limited like the other link routes (pageLiveLimit connects a minute
// per link, pageLiveConns open at once per link, the owner's per page, and
// pageLiveTotal on the server). A stream ends after pageLiveMax (the
// browser reconnects; retry: pageLiveRetryMS), so no listener's write
// timeout cuts it mid-event.
//
// What reaches a stream is re-read from the store, never trusted from the
// wake: a write here wakes its page's streams at once (pageLive.wake), and
// every stream re-reads every pageLivePoll anyway, so a version published by
// another replica, or by a path that wakes nothing, still arrives.
// ---------------------------------------------------------------------------

const (
	pageDataPutTool = "page_data_put"
	// pageDataAPIPath is a script's write of one key (the personal token).
	pageDataAPIPath = "/api/pages/{id}/data/{key}"
)

// The live stream's bounds. Vars so a test can shorten them.
var (
	pageLivePoll     = 10 * time.Second
	pageLiveKeep     = 25 * time.Second
	pageLiveMax      = 10 * time.Minute
	pageLiveRetryMS  = 5000
	pageLiveLimit    = 120
	pageLiveConns    = 50
	pageLiveTotal    = 2000
	pageDataPutLimit = 600
)

// pageLive is the live streams' process state: the wakes and the open
// streams' counts.
type pageLive struct {
	mu   sync.Mutex
	subs map[int64]map[chan struct{}]struct{}
	open map[string]int
	all  int
}

// subscribe registers a stream of page id under key, refusing past
// pageLiveConns for key or pageLiveTotal in all; leave ends it.
func (p *pageLive) subscribe(id int64, key string) (wake <-chan struct{}, leave func(), ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.subs == nil {
		p.subs, p.open = map[int64]map[chan struct{}]struct{}{}, map[string]int{}
	}
	if p.open[key] >= pageLiveConns || p.all >= pageLiveTotal {
		return nil, nil, false
	}
	c := make(chan struct{}, 1)
	if p.subs[id] == nil {
		p.subs[id] = map[chan struct{}]struct{}{}
	}
	p.subs[id][c] = struct{}{}
	p.open[key]++
	p.all++
	var once sync.Once
	return c, func() {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			delete(p.subs[id], c)
			if len(p.subs[id]) == 0 {
				delete(p.subs, id)
			}
			if p.open[key]--; p.open[key] <= 0 {
				delete(p.open, key)
			}
			p.all--
		})
	}, true
}

// wake tells every open stream of page id to re-read it.
func (p *pageLive) wake(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for c := range p.subs[id] {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}

// pageLiveWake is the one call every write that changes what an open page
// shows makes: a new or rolled-back current version, a data key.
func (s *Server) pageLiveWake(id int64) { s.pageState.live.wake(id) }

// handlePageLinkLive is GET /s/{token}/live: the link's page's stream.
func (s *Server) handlePageLinkLive(w http.ResponseWriter, r *http.Request) {
	l, _ := pageLinkOf(r.Context())
	s.servePageLive(w, r, l.PageID, false, strconv.FormatInt(l.ID, 10))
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
	if _, err := s.ext.Pages.Page(r.Context(), id); err != nil {
		http.NotFound(w, r)
		return
	}
	s.servePageLive(w, r, id, true, "owner-"+strconv.FormatInt(id, 10))
}

// liveState is what a stream last sent.
type liveState struct {
	version int
	data    map[string]json.RawMessage
}

// servePageLive is THE stream: page id's, for the owner's view (owner) or a
// link's, counted under key.
func (s *Server) servePageLive(w http.ResponseWriter, r *http.Request, id int64, owner bool, key string) {
	ctx := r.Context()
	if !s.pageState.liveConnects.take(key, s.now(), pageLimitWindow, pageLiveLimit) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "Too many live connections to this page for now. Try again in a minute.", http.StatusTooManyRequests)
		return
	}
	wake, leave, ok := s.pageState.live.subscribe(id, key)
	if !ok {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "Too many open live connections to this page.", http.StatusTooManyRequests)
		return
	}
	defer leave()
	since, _ := strconv.Atoi(r.URL.Query().Get("since"))
	cur, err := s.liveRead(ctx, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}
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
	poll, keep := time.NewTicker(pageLivePoll), time.NewTicker(pageLiveKeep)
	defer poll.Stop()
	defer keep.Stop()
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
			continue
		case <-wake:
		case <-poll.C:
		}
		now, err := s.liveRead(ctx, id)
		if err != nil {
			// The page went (deleted, the link revoked meanwhile is the next
			// connect's 404): end the stream.
			return
		}
		if !emit(now) {
			return
		}
	}
}

// liveRead is page id's current version and data, read as the request's
// principal.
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
