package api

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/errlog"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// OPT-IN ERROR REPORTS (internal/errlog report.go and intake.go, migration
// 0259; docs/errors.md): this server as an INTAKE — POST /api/error-reports,
// an error-report scope key only, and the admin page that groups what other
// installs sent (/admin/error-reports) — and, as a REPORTER, what `muster
// doctor` reads about its own reports (doctorErrorReports).
//
// 🔴 THE INTAKE TRUSTS NOTHING A REPORT SAYS: a batch is checked whole
// (errlog.CheckReport), each error checked, redacted and normalised again by
// the store, the body capped (errlog.ReportMaxBody), and each install limited
// to errorReportBurst batches an hour.
// ---------------------------------------------------------------------------

// apiErrorReportsPath is the intake's route.
const apiErrorReportsPath = "/api/error-reports"

// errorReportsAdminPath is the intake's admin page.
const errorReportsAdminPath = "/admin/error-reports"

// errorReportBurst batches per errorReportWindow per install id: a reporter
// sends one every 15 minutes (more after a backlog, at most 200 errors each).
// errorReportAllBurst is the ceiling across every install, so a key's holder
// cannot mint install ids to multiply its share.
const (
	errorReportBurst    = 20
	errorReportAllBurst = 3000
	errorReportWindow   = time.Hour
)

// errorReportLimits is the intake's per-install rate windows and its
// ceiling.
type errorReportLimits struct {
	mu   sync.Mutex
	per  map[string]*rateLimiter
	all  rateLimiter
	seen time.Time
}

func (l *errorReportLimits) allow(install string, now time.Time) bool {
	if l.all.fail(now, errorReportAllBurst, errorReportWindow) {
		return false
	}
	l.mu.Lock()
	if l.per == nil || now.Sub(l.seen) >= errorReportWindow {
		// Every window starts the map again: it holds at most the installs
		// seen in the last hour.
		l.per, l.seen = map[string]*rateLimiter{}, now
	}
	w := l.per[install]
	if w == nil {
		w = &rateLimiter{}
		l.per[install] = w
	}
	l.mu.Unlock()
	return !w.fail(now, errorReportBurst, errorReportWindow)
}

func (s *Server) registerErrorReportRoutes(mux Mux) {
	mux.HandleFunc("POST "+apiErrorReportsPath, s.requireAPIToken(s.handleErrorReport))
	mux.HandleFunc("GET "+errorReportsAdminPath, s.requireAdminRole(s.handleErrorReportsPage))
}

// handleErrorReport is POST /api/error-reports: one install's report.
func (s *Server) handleErrorReport(w http.ResponseWriter, r *http.Request) {
	if s.ext.ErrorIntake == nil {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "this server takes no error reports (it has no database)"})
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, errlog.ReportMaxBody))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"error": "the report is too large"})
			return
		}
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "could not read the report"})
		return
	}
	var rep errlog.Batch
	if err := json.Unmarshal(body, &rep); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the report is not JSON"})
		return
	}
	if err := errlog.CheckReport(rep); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if !s.errorReportLimits.allow(rep.InstallID, s.now()) {
		w.Header().Set("Retry-After", "900")
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "too many reports from this install"})
		return
	}
	n, err := s.ext.ErrorIntake.Take(r.Context(), rep, s.now())
	if errors.Is(err, errlog.ErrIntakeFull) {
		// Not delivered: the reporter keeps its cursor and sends them again.
		s.writeJSON(w, http.StatusInsufficientStorage, map[string]any{"error": "the intake is full", "kept": n})
		return
	}
	if err != nil {
		s.logger.Printf("error reports: intake: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the report could not be stored"})
		return
	}
	s.writeJSON(w, http.StatusAccepted, map[string]any{"kept": n})
}

// errorReportsPageWindow is how far back the admin page reads.
const errorReportsPageWindow = 30 * 24 * time.Hour

// handleErrorReportsPage is GET /admin/error-reports: what other installs
// reported, grouped by error, then by version — "N installs hit this on
// version V" up front, the rest behind Details.
func (s *Server) handleErrorReportsPage(w http.ResponseWriter, r *http.Request) {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<section class="flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line" data-testid="error-reports-page">
<h1 class="text-balance text-base font-semibold text-fg">Error reports</h1>
<div class="flex items-center gap-1"><p class="text-sm text-fg2">What other muster installs reported in the last 30 days.</p>` +
		ui.InfoSheetHTML(ui.InfoSheet{ID: "error-reports-about", Label: "Where these come from", Heading: "Where they come from",
			Lead: "Installs that chose to send their errors here, with an error-report access key. Each sends a random id, its versions and each error's kind, where in the code, counts and its message with ids, paths and addresses removed — no names, addresses or content.", Inline: true}) + `</div>
`)
	if s.ext.ErrorIntake == nil {
		b.WriteString(`<p class="text-sm text-fg2" data-testid="error-reports-off">This server has no database, so it takes no error reports.</p></section>`)
		s.writeNavDocument(w, r, http.StatusOK, "Error reports", "", false, navCards(b.String(), ""))
		return
	}
	rows, err := s.ext.ErrorIntake.Rows(r.Context(), s.now().Add(-errorReportsPageWindow))
	if err != nil {
		s.logger.Printf("error reports: page: %v", err)
		b.WriteString(problemNode("The reports could not be read."))
	}
	gs := errlog.GroupIntake(rows)
	if len(gs) == 0 && err == nil {
		b.WriteString(`<p class="text-sm text-fg2" data-testid="error-reports-none">No reports in this window.</p>`)
	}
	b.WriteString(`<ul class="flex flex-col gap-2" data-testid="error-reports-groups">`)
	for i, g := range gs {
		if i >= errorsPageShown {
			break
		}
		b.WriteString(`<li class="` + flowsCardClass + `" data-report-fingerprint="` + esc(g.Fingerprint) + `" data-report-kind="` + esc(g.Kind) +
			`" data-installs="` + strconv.Itoa(g.Installs) + `" data-count="` + strconv.FormatInt(g.Count, 10) + `">
<span class="text-sm font-semibold text-fg">` + esc(errorKindWords(g.Kind)) + `</span>
<span class="text-xs text-fg2">` + esc(g.SummaryLine()) + ` · ` + esc(timesWord(g.Count)) + ` in all, last ` + esc(g.LastSeen.UTC().Format("Jan 2 15:04 UTC")) + `</span>
<details class="text-xs text-fg2"><summary class="cursor-pointer text-accent">Details</summary>
<dl class="mt-1 grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
<dt>What</dt><dd class="break-words font-mono">` + esc(g.Message) + `</dd>
<dt>Kind</dt><dd class="font-mono">` + esc(g.Kind) + ` · ` + esc(g.Source) + `</dd>
<dt>Where</dt><dd class="break-words font-mono">` + esc(g.Location) + `</dd>
<dt>Installs</dt><dd>` + strconv.Itoa(g.Installs) + `</dd>
</dl><ol class="mt-1 flex flex-col gap-1">`)
		for _, v := range g.Versions {
			extra := ""
			if len(v.MirrorVersions) > 0 {
				extra += " · mirror " + strings.Join(v.MirrorVersions, ", ")
			}
			if len(v.ClaudeVersions) > 0 {
				extra += " · Claude Code " + strings.Join(v.ClaudeVersions, ", ")
			}
			ver := v.Version
			if ver == "" {
				ver = "unknown version"
			}
			b.WriteString(`<li data-report-version="` + esc(v.Version) + `" data-installs="` + strconv.Itoa(v.Installs) + `">` +
				esc(ver+": "+installsWord(v.Installs)+", "+strings.ToLower(timesWord(v.Count))) + ` <span class="text-muted">` + esc(strings.TrimPrefix(extra, " · ")) + `</span></li>`)
		}
		b.WriteString("</ol></details></li>\n")
	}
	b.WriteString("</ul></section>")
	s.writeNavDocument(w, r, http.StatusOK, "Error reports", "", false, navCards(b.String(), ""))
}

// installsWord is "1 install", "3 installs".
func installsWord(n int) string {
	if n == 1 {
		return "1 install"
	}
	return strconv.Itoa(n) + " installs"
}

// DoctorErrorReports is /api/doctor's word on this server's own reports.
type DoctorErrorReports struct {
	// On: MUSTER_ERROR_REPORT_URL is set (and a database keeps the state).
	On bool `json:"on"`
	// Target is the intake's host, never its path or token.
	Target string `json:"target,omitempty"`
	// LastSuccess, LastAttempt: when a report last succeeded and was last
	// tried (absent: never); LastError why the last try failed.
	LastSuccess *time.Time `json:"last_success,omitempty"`
	LastAttempt *time.Time `json:"last_attempt,omitempty"`
	LastError   string     `json:"last_error,omitempty"`
}

// doctorErrorReports is the doctor's view of this server's reporter.
func (s *Server) doctorErrorReports() DoctorErrorReports {
	rep := s.ext.ErrorReporter
	if rep == nil {
		return DoctorErrorReports{}
	}
	out := DoctorErrorReports{On: true}
	if u, err := url.Parse(rep.URL); err == nil {
		out.Target = u.Host
	}
	st := rep.ReportStatus()
	if !st.LastSuccess.IsZero() {
		t := st.LastSuccess.UTC()
		out.LastSuccess = &t
	}
	if !st.LastAttempt.IsZero() {
		t := st.LastAttempt.UTC()
		out.LastAttempt = &t
	}
	out.LastError = st.LastError
	return out
}

// pruneErrorReports deletes the intake's rows past errlog.IntakeRowTTL (with
// the error log's own sweep, pruneErrorLog).
func (s *Server) pruneErrorReports(ctx context.Context, now time.Time) {
	if s.ext.ErrorIntake == nil {
		return
	}
	n, err := s.ext.ErrorIntake.Prune(ctx, now.Add(-errlog.IntakeRowTTL))
	switch {
	case err != nil:
		s.logger.Printf("error reports: retention sweep: %v", err)
	case n > 0:
		s.logger.Printf("error reports: retention sweep deleted %d row(s) not received for %s", n, errlog.IntakeRowTTL)
	}
}
