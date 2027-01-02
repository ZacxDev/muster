package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/askattempt"
	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/web"
)

// ---------------------------------------------------------------------------
// THE ERROR LOG's server half (internal/errlog, migration 0258;
// docs/errors.md): the chokepoints that hand events in, the browser's door
// (POST /telemetry/errors), the Errors page (/errors) and its JSON
// (GET /api/errors, GET /api/errors/export).
//
// The chokepoints, each handing errlog an event with a stable kind:
//   - recoverMiddleware: a handler's panic, "http.panic";
//   - accessLog: a 5xx answer, "http.<status>", or "http.<status>.<cause>"
//     when the handler said why (statusRecorder.SetErrorCause: the LLM
//     proxy's 502s). 503 and 501 are not errors here: muster answers 503
//     for a feature that is not set up, and 501 for one it does not serve;
//     errorStatus is the one rule;
//   - recoverGoroutine / runRecovered: a background goroutine's or a
//     supervised loop's panic, "goroutine.panic" / "loop.panic";
//   - the job runners (jobs.go, jobs_queue.go): a job's panic, "job.panic";
//   - the mirror hub's host-error frame (mirror.TypeHostError): a
//     muster-mirror's own errors, "mirror.<kind>";
//   - an answer attempt that FAILED for a reason that is an error
//     (askErrorReasons): its summary, "ask.<reason>" — the reason's text and
//     the host's versions, never the attempt's row (that is askattempt's);
//   - POST /telemetry/errors: an uncaught error or rejection on one of
//     muster's own pages, "browser.error" / "browser.rejection".
//
// 🔴 EVERY ONE GOES THROUGH errlog.Recorder.Record, which never blocks the
// caller and never fails it; the store redacts what it writes.
// ---------------------------------------------------------------------------

// errorsPath is the Errors page.
const errorsPath = "/errors"

// The JSON routes `muster errors list` and `muster errors export` read.
const (
	apiErrorsPath       = "/api/errors"
	apiErrorsExportPath = "/api/errors/export"
)

// BrowserErrorsPath is where muster's own pages post an uncaught error.
const BrowserErrorsPath = "/telemetry/errors"

// errorLog is the recorder events go to: the server's own, else the
// process's default (errlog.SetDefault); nil records nothing.
func (s *Server) errorLog() *errlog.Recorder {
	if s.ext.ErrorLog != nil {
		return s.ext.ErrorLog
	}
	return errlog.Default()
}

// recordError hands e to the error log, stamped with this server's version.
func (s *Server) recordError(e errlog.Event) {
	if e.Version == "" {
		e.Version = s.version()
	}
	s.errorLog().Record(e)
}

// errorStatus reports whether an answer of status is an error the log
// records: a 5xx, but not 503 (a feature that is not set up, a refusal to
// serve right now) nor 501 (one this server does not serve). THE ONE RULE.
func errorStatus(status int) bool {
	return status >= 500 && status <= 599 && status != http.StatusServiceUnavailable && status != http.StatusNotImplemented
}

// recordStatus is accessLog's chokepoint: one event for an error answer. cause
// is why, when the handler said ("" when not): it ends the kind, so the log
// counts each cause apart.
func (s *Server) recordStatus(r *http.Request, status int, cause string) {
	if !errorStatus(status) {
		return
	}
	route := routeLabel(r)
	what := route // a pattern names its method ("GET /x/{id}"); one that does not is given it
	if !strings.HasPrefix(route, r.Method+" ") {
		what = r.Method + " " + route
	}
	kind, msg := "http."+strconv.Itoa(status), what+" answered "+strconv.Itoa(status)+" "+http.StatusText(status)
	if k := kind + "." + cause; cause != "" && errlog.ValidKind(k) {
		kind, msg = k, msg+": "+cause
	}
	s.recordError(errlog.Event{Source: errlog.SourceServer, Kind: kind, Message: msg, Location: route})
}

// askErrorReasons is every answer-attempt reason (askattempt.Reasons) that
// is an ERROR worth a line in the error log: the host could not do what it
// was asked, and nobody chose that. Not "touched" or "busy" (someone was
// answering in the terminal), not "gone" (opencode moved on), and no refusal
// (those are policy). TestEveryAskErrorReasonIsAFailure pins each one to a
// failed reason.
var askErrorReasons = map[string]bool{
	"not-sent": true, "no-picker": true, "unreadable": true, "lost": true, "unrecognised": true, "timeout": true,
	"error": true, "dismiss-failed": true, "unreachable": true, "answer-unknown": true, "answer-refused": true,
}

// hostVersions is the mirror plugin's report of a connected host's
// muster-mirror and Claude Code versions (*mirror.Service). Optional: a
// Mirror without it records no versions.
type hostVersions interface {
	HostVersions(owner int64, host string) (mirrorVersion, claudeVersion string)
}

// MirrorHostError is THE hub's host-error hook (mirror.Service.SetHostErrorNotify;
// internal/cmd/server): a host's own report of its errors, over its tunnel.
func (s *Server) MirrorHostError(owner int64, host string, r mirror.HostErrorReport) {
	// Only a kind the mirror package names (mirror.HostErrorKinds) is kept: a
	// host's own string could name anything.
	s.recordError(errlog.Event{Source: errlog.SourceMirror, Kind: "mirror." + mirror.KnownHostErrorKind(r.Kind), Message: r.Message, Location: r.Where,
		MirrorVersion: r.MirrorVersion, ClaudeVersion: r.ClaudeVersion, Origin: host, Count: r.Count, At: r.At})
}

// recordAskFailure is an attempt's summary in the error log, when its reason
// is one of askErrorReasons: the reason's own text, the runtime and door as
// the location, and the host's muster-mirror and Claude Code versions.
func (s *Server) recordAskFailure(a askattempt.Attempt) {
	if !askErrorReasons[a.Reason] {
		return
	}
	var mv, cv string
	if hv, ok := s.ext.Mirror.(hostVersions); ok && a.Host != "" {
		mv, cv = hv.HostVersions(a.Owner, a.Host)
	}
	s.recordError(errlog.Event{Source: errlog.SourceMirror, Kind: "ask." + a.Reason, Message: askattempt.Reasons[a.Reason].Text,
		Location: a.Runtime + " " + a.Method, MirrorVersion: mv, ClaudeVersion: cv, Origin: a.Host})
}

// The error log's known paths (errlog.ScrubLocation): a location leaves the
// install as a path only when it is a route pattern this server registers or
// a /static/ file it serves.
func init() { errlog.SetKnownPath(knownErrorPath) }

// registeredPatterns is every route pattern RegisterRoutes registers.
var registeredPatterns = sync.OnceValue(func() map[string]bool {
	m := patternSet{}
	RegisterRoutes(m)
	return m
})

// patternSet is a Mux that records patterns.
type patternSet map[string]bool

func (p patternSet) Handle(pattern string, _ http.Handler) { p[pattern] = true }
func (p patternSet) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	p[pattern] = true
}

// knownErrorPath reports whether p is a registered route pattern or a
// /static/ file this server serves.
func knownErrorPath(p string) bool {
	if registeredPatterns()[p] {
		return true
	}
	// web.Files' root holds the static/ directory; a path that is not clean
	// ("/static/../x") is never one.
	rest, ok := strings.CutPrefix(p, "/static/")
	if !ok || rest == "" || path.Clean(p) != p {
		return false
	}
	_, err := fs.Stat(web.Files, strings.TrimPrefix(p, "/"))
	return err == nil
}

// errorLogPruneEvery is how often the attention sweep prunes the log.
const errorLogPruneEvery = time.Hour

// pruneErrorLog deletes the rows past errlog.RowTTL (from the attention
// sweep, at most once per errorLogPruneEvery).
func (s *Server) pruneErrorLog(ctx context.Context) {
	if s.ext.ErrorStore == nil && s.ext.ErrorIntake == nil {
		return
	}
	now := s.now()
	s.errorLogPrune.Lock()
	if !s.errorLogPrune.last.IsZero() && now.Sub(s.errorLogPrune.last) < errorLogPruneEvery {
		s.errorLogPrune.Unlock()
		return
	}
	s.errorLogPrune.last = now
	s.errorLogPrune.Unlock()
	// The intake's own rows, when this server is one (error_reports.go).
	s.pruneErrorReports(ctx, now)
	if s.ext.ErrorStore == nil {
		return
	}
	n, err := s.ext.ErrorStore.Prune(ctx, now.Add(-errlog.RowTTL))
	switch {
	case err != nil:
		s.logger.Printf("error log: retention sweep: %v", err)
	case n > 0:
		s.logger.Printf("error log: retention sweep deleted %d row(s) not seen for %s", n, errlog.RowTTL)
	}
}

// ---------------------------------------------------------------------------
// The browser's door.

const (
	// browserErrorMaxBody bounds one report: a message and a script name.
	browserErrorMaxBody = 8 << 10
	// browserErrorBurst reports per browserErrorWindow per user, across its
	// tabs (the page itself sends at most a few per load: page-errors.js).
	browserErrorBurst  = 30
	browserErrorWindow = time.Minute
)

// browserErrors is the door's per-user rate windows.
type browserErrors struct {
	mu      sync.Mutex
	perUser map[int64]*rateLimiter
}

func (b *browserErrors) allow(user int64, now time.Time) bool {
	b.mu.Lock()
	if b.perUser == nil {
		b.perUser = map[int64]*rateLimiter{}
	}
	l := b.perUser[user]
	if l == nil {
		for k, w := range b.perUser {
			w.mu.Lock()
			stale := now.Sub(w.windowStart) >= browserErrorWindow
			w.mu.Unlock()
			if stale {
				delete(b.perUser, k)
			}
		}
		l = &rateLimiter{}
		b.perUser[user] = l
	}
	b.mu.Unlock()
	return !l.fail(now, browserErrorBurst, browserErrorWindow)
}

// browserError is what a page posts: kind "error" or "rejection", the
// message, and the script it came from (a URL; only its path under /static/
// is kept).
type browserError struct {
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Script  string `json:"script"`
}

// browserScript is a script URL as a location: its path when it is one of
// muster's own static files, without the query; "page" for anything else (an
// inline script, whose URL is the page's own and may name a session).
func browserScript(u string) string {
	u = strings.SplitN(strings.SplitN(u, "?", 2)[0], "#", 2)[0]
	if i := strings.Index(u, "/static/"); i >= 0 {
		p := path.Clean(u[i:])
		if strings.HasPrefix(p, "/static/") && len(p) <= 120 {
			return p
		}
	}
	return "page"
}

// handleBrowserError is POST /telemetry/errors.
func (s *Server) handleBrowserError(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, browserErrorMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "the error report is too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "could not read the report", http.StatusBadRequest)
		return
	}
	var e browserError
	if json.Unmarshal(body, &e) != nil || (e.Kind != "error" && e.Kind != "rejection") {
		http.Error(w, "not an error report", http.StatusBadRequest)
		return
	}
	if !s.browserErrors.allow(requestOwner(r.Context()), s.now()) {
		w.Header().Set("Retry-After", "60")
		http.Error(w, "too many error reports", http.StatusTooManyRequests)
		return
	}
	// The origin is the poster: each user's rows are held to errlog.OriginRows,
	// so one browser cannot fill the log (and it stays on this install).
	s.recordError(errlog.Event{Source: errlog.SourceBrowser, Kind: "browser." + e.Kind, Message: e.Message, Location: browserScript(e.Script),
		Origin: "user " + strconv.FormatInt(requestOwner(r.Context()), 10)})
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------------------
// The read side: the page, the JSON, the export.

func (s *Server) registerErrorRoutes(mux Mux) {
	mux.HandleFunc("POST "+BrowserErrorsPath, s.requireOperatorWrite(s.handleBrowserError))
	mux.HandleFunc("GET "+errorsPath, s.requireAdminRole(s.handleErrorsPage))
	mux.HandleFunc("GET "+apiErrorsPath, s.requireAPIToken(s.handleAPIErrors))
	mux.HandleFunc("GET "+apiErrorsExportPath, s.requireAPIToken(s.handleAPIErrorsExport))
	s.registerErrorReportRoutes(mux)
}

// errorsSince is the read's since parameter (parseWhen's forms), seven days
// by default.
func (s *Server) errorsSince(r *http.Request) (time.Time, error) {
	v := r.URL.Query().Get("since")
	if v == "" {
		return s.now().Add(-7 * 24 * time.Hour), nil
	}
	return parseWhen(v, s.now())
}

// errorGroupJSON is a group as the JSON routes give it. Rows (with their
// origin: a host's name) are the list's only; the export leaves them out.
type errorGroupJSON struct {
	Fingerprint    string         `json:"fingerprint"`
	Source         string         `json:"source"`
	Kind           string         `json:"kind"`
	Location       string         `json:"location"`
	Message        string         `json:"message"`
	Count          int64          `json:"count"`
	FirstSeen      time.Time      `json:"first_seen"`
	LastSeen       time.Time      `json:"last_seen"`
	Versions       []string       `json:"versions"`
	MirrorVersions []string       `json:"mirror_versions"`
	ClaudeVersions []string       `json:"claude_versions"`
	Rows           []errorRowJSON `json:"rows,omitempty"`
}

type errorRowJSON struct {
	Version       string    `json:"version"`
	MirrorVersion string    `json:"mirror_version,omitempty"`
	ClaudeVersion string    `json:"claude_version,omitempty"`
	Origin        string    `json:"origin,omitempty"`
	Message       string    `json:"message"`
	Count         int64     `json:"count"`
	FirstSeen     time.Time `json:"first_seen"`
	LastSeen      time.Time `json:"last_seen"`
}

func emptyIfNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// errorGroupsJSON is gs as JSON, with each group's rows when rows (this
// install's own list). The export hands in errlog.SharedGroups' groups and
// no rows (no origin).
func errorGroupsJSON(gs []errlog.Group, rows bool) []errorGroupJSON {
	out := make([]errorGroupJSON, 0, len(gs))
	for _, g := range gs {
		j := errorGroupJSON{Fingerprint: g.Fingerprint, Source: g.Source, Kind: g.Kind, Location: g.Location, Message: g.Message,
			Count: g.Count, FirstSeen: g.FirstSeen.UTC(), LastSeen: g.LastSeen.UTC(), Versions: emptyIfNil(g.Versions),
			MirrorVersions: emptyIfNil(g.MirrorVersions), ClaudeVersions: emptyIfNil(g.ClaudeVersions)}
		if rows {
			for _, r := range g.Rows {
				j.Rows = append(j.Rows, errorRowJSON{Version: r.Version, MirrorVersion: r.MirrorVersion, ClaudeVersion: r.ClaudeVersion,
					Origin: r.Origin, Message: r.Message, Count: r.Count, FirstSeen: r.FirstSeen.UTC(), LastSeen: r.LastSeen.UTC()})
			}
		}
		out = append(out, j)
	}
	return out
}

// readErrorGroups is the JSON routes' shared front: an admin's principal,
// the log served, a since; the groups, or false with the answer written.
func (s *Server) readErrorGroups(w http.ResponseWriter, r *http.Request) ([]errlog.Group, time.Time, bool) {
	if s.refuseNonAdmin(w, r) {
		return nil, time.Time{}, false
	}
	if s.ext.ErrorStore == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "this server keeps no error log (it has no database)"})
		return nil, time.Time{}, false
	}
	since, err := s.errorsSince(r)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "since: " + err.Error()})
		return nil, time.Time{}, false
	}
	gs, err := errlog.Groups(r.Context(), s.ext.ErrorStore, since)
	if err != nil {
		s.logger.Printf("error log: read: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the error log could not be read"})
		return nil, time.Time{}, false
	}
	return gs, since, true
}

// handleAPIErrors is GET /api/errors: the groups since since, with rows.
func (s *Server) handleAPIErrors(w http.ResponseWriter, r *http.Request) {
	gs, since, ok := s.readErrorGroups(w, r)
	if !ok {
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"since": since.UTC(), "version": s.version(), "groups": errorGroupsJSON(gs, true)})
}

// ErrorExportFormat names the export bundle's shape.
const ErrorExportFormat = "muster-errors/1"

// handleAPIErrorsExport is GET /api/errors/export: the bundle an operator
// may send on by hand — the groups, each message scrubbed of names,
// addresses and paths (errlog.Scrub), WITHOUT their rows' origins.
func (s *Server) handleAPIErrorsExport(w http.ResponseWriter, r *http.Request) {
	gs, since, ok := s.readErrorGroups(w, r)
	if !ok {
		return
	}
	// What leaves: fingerprints, messages and locations scrubbed
	// (errlog.SharedGroups), never the local fingerprint.
	gs = errlog.SharedGroups(gs)
	s.writeJSON(w, http.StatusOK, map[string]any{"format": ErrorExportFormat, "version": s.version(), "exported_at": s.now().UTC(),
		"since": since.UTC(), "groups": errorGroupsJSON(gs, false)})
}

// errorKindWords is how the page names a kind's family, in plain words.
func errorKindWords(kind string) string {
	switch {
	case kind == "http.panic":
		return "A page or request crashed"
	case strings.HasPrefix(kind, "http."):
		return "A request failed"
	case kind == "goroutine.panic", kind == "loop.panic":
		return "Background work crashed"
	case strings.HasPrefix(kind, "job."):
		return "A job crashed"
	case strings.HasPrefix(kind, "ask."):
		return "An answer could not be typed"
	case strings.HasPrefix(kind, "mirror."):
		return "A connected computer had a problem"
	case strings.HasPrefix(kind, "browser."):
		return "A page had a problem in the browser"
	case strings.HasPrefix(kind, "boot."):
		return "Something did not start"
	case kind == errlog.KindOverflow:
		return "Too many different errors to keep"
	}
	return "Something went wrong"
}

// errorsPageShown bounds the groups the page lists.
const errorsPageShown = 200

// handleErrorsPage is GET /errors: the last seven days' groups, the most
// recently seen first. Plain words up front; the kind, the code location,
// the versions and each row behind the group's expander.
func (s *Server) handleErrorsPage(w http.ResponseWriter, r *http.Request) {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line" data-testid="errors-page">
<h1 class="text-balance text-base font-semibold text-fg">Errors</h1>
<div class="flex items-center gap-1"><p class="text-sm text-fg2">Problems muster ran into in the last 7 days.</p>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "errors-about", Label: "What this page keeps", Heading: "What it keeps",
			Lead: "Each problem once, with how often it happened and when. It keeps the error's own words with secrets removed — never your messages, questions, answers or keys — for 30 days, on this server only. An admin can save a copy to send on: muster errors export.", Inline: true}) + `</div>
`)
	if s.ext.ErrorStore == nil {
		b.WriteString(`<p class="text-sm text-fg2" data-testid="errors-off">This server has no database, so it keeps no error log.</p></section>`)
		s.writeNavDocument(w, r, http.StatusOK, "Errors", "", false, navCards(b.String(), ""))
		return
	}
	since := s.now().Add(-7 * 24 * time.Hour)
	gs, err := errlog.Groups(r.Context(), s.ext.ErrorStore, since)
	if err != nil {
		s.logger.Printf("error log: page: %v", err)
		b.WriteString(problemNode("The error log could not be read."))
	}
	// Errors handed in faster than they could be written are dropped and
	// counted (errlog.Recorder): said here, since they are in no row.
	if n := s.errorLog().Dropped(); n > 0 {
		b.WriteString(`<p class="text-sm text-fg2" data-testid="errors-dropped" data-count="` + strconv.FormatInt(n, 10) + `">` +
			esc(strconv.FormatInt(n, 10)) + ` more came in too fast to keep since the server started.</p>`)
	}
	if len(gs) == 0 && err == nil {
		b.WriteString(`<p class="text-sm text-fg2" data-testid="errors-none">Nothing went wrong in this window.</p>`)
	}
	b.WriteString(`<ul class="flex flex-col gap-2" data-testid="errors-groups">`)
	for i, g := range gs {
		if i >= errorsPageShown {
			break
		}
		last := g.LastSeen.UTC().Format("Jan 2 15:04 UTC")
		b.WriteString(`<li class="` + flowsCardClass + `" data-error-fingerprint="` + esc(g.Fingerprint) + `" data-error-kind="` + esc(g.Kind) +
			`" data-error-source="` + esc(g.Source) + `" data-count="` + strconv.FormatInt(g.Count, 10) + `">
<span class="text-sm font-semibold text-fg">` + esc(errorKindWords(g.Kind)) + `</span>
<span class="text-xs text-fg2">` + esc(timesWord(g.Count)) + `, last ` + esc(last) + `</span>
<details class="text-xs text-fg2"><summary class="cursor-pointer text-accent">Details</summary>
<dl class="mt-1 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
<dt>What</dt><dd class="break-words font-mono">` + esc(g.Message) + `</dd>
<dt>Kind</dt><dd class="font-mono">` + esc(g.Kind) + ` · ` + esc(g.Source) + `</dd>
<dt>Where</dt><dd class="break-words font-mono">` + esc(g.Location) + `</dd>
<dt>First seen</dt><dd>` + esc(g.FirstSeen.UTC().Format("Jan 2 15:04 UTC")) + `</dd>
<dt>muster</dt><dd>` + esc(strings.Join(g.Versions, ", ")) + `</dd>`)
		if len(g.MirrorVersions) > 0 {
			b.WriteString(`<dt>muster-mirror</dt><dd>` + esc(strings.Join(g.MirrorVersions, ", ")) + `</dd>`)
		}
		if len(g.ClaudeVersions) > 0 {
			b.WriteString(`<dt>Claude Code</dt><dd>` + esc(strings.Join(g.ClaudeVersions, ", ")) + `</dd>`)
		}
		b.WriteString(`</dl>`)
		if strings.HasPrefix(g.Kind, "ask.") {
			b.WriteString(`<a href="` + answersPath + `" class="inline-flex min-h-[44px] items-center text-accent underline">The answer attempts</a>`)
		}
		b.WriteString(`<ol class="mt-1 flex flex-col gap-1">`)
		for _, row := range g.Rows {
			where := row.Version
			if row.MirrorVersion != "" {
				where += " · mirror " + row.MirrorVersion
			}
			if row.ClaudeVersion != "" {
				where += " · Claude Code " + row.ClaudeVersion
			}
			if row.Origin != "" {
				where += " · " + row.Origin
			}
			b.WriteString(`<li data-error-row>` + esc(fmt.Sprintf("%s, last %s", timesWord(row.Count), row.LastSeen.UTC().Format("Jan 2 15:04 UTC"))) +
				` <span class="text-muted">` + esc(where) + `</span></li>`)
		}
		b.WriteString("</ol></details></li>\n")
	}
	b.WriteString("</ul></section>")
	s.writeNavDocument(w, r, http.StatusOK, "Errors", "", false, navCards(b.String(), ""))
}

// timesWord is "once", "2 times", ….
func timesWord(n int64) string {
	if n == 1 {
		return "Once"
	}
	return strconv.FormatInt(n, 10) + " times"
}
