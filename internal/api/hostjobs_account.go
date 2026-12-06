package api

import (
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/hostjobs"
)

// ---------------------------------------------------------------------------
// ACCOUNT → SCHEDULED JOBS: PAUSE AND RESUME THAT DO NOT DEPEND ON A NOTICE
// (docs/host-jobs.md "Pause and resume").
//
// A job's failure notice has Pause this job / Resume (hostjobs_notice.go),
// but a notice goes away — a later success withdraws it, and its owner can
// dismiss it — while the job stays paused. So every declared job of the
// owner's is listed here, on the Account page, with its next run (or that it
// is paused) and the one button that changes it; `muster job pause|resume`
// is the same pair from a terminal (handleHostJobPause).
//
// 🔴 THE OWNER'S OWN JOBS, SAME-ORIGIN: the list is read under the reader's
// row-level security, and the button's route is requireOperatorWrite (a
// session and requireSameOrigin's CSRF check) whose job is read the same way
// and checked to be the caller's: another user's job id is 404.
// ---------------------------------------------------------------------------

// accountJobsPath is the Account page's job buttons' route prefix:
// POST /account/jobs/{id} (do=pause|resume).
const accountJobsPath = "/account/jobs"

// accountJobsID is the section's DOM id and anchor.
const accountJobsID = "jobs"

// accountJobsSection is the Account page's Scheduled jobs section: each of
// the owner's declared jobs, its host, its next run or that it is paused,
// and Pause this job / Resume. "" with jobs off, no signed-in user, or no
// jobs (a section with nothing in it is not drawn).
func (s *Server) accountJobsSection(r *http.Request) string {
	ctx := r.Context()
	owner := requestOwner(ctx)
	if s.hostJobs == nil || owner <= 0 {
		return ""
	}
	jobs, err := s.hostJobs.Jobs(ctx)
	body := ""
	switch {
	case err != nil:
		s.logger.Printf("host jobs: account: owner %d: list: %v", owner, err)
		body = problemNode("Your scheduled jobs could not be read.")
	case len(jobs) == 0:
		return ""
	default:
		body = accountJobsListHTML(jobs, s)
	}
	return `<section id="` + accountJobsID + `" data-testid="jobs-settings" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">Scheduled jobs</h2>
` + body + `</section>`
}

// accountJobsListHTML is the section's list: one row per job.
func accountJobsListHTML(jobs []hostjobs.Job, s *Server) string {
	esc := html.EscapeString
	now := s.hostJobClock()
	var b strings.Builder
	b.WriteString(`<ul class="flex flex-col gap-3">`)
	for _, j := range jobs {
		id := strconv.FormatInt(j.ID, 10)
		next := hostJobNextWords(j, now)
		if !j.Paused {
			next = "Next run: " + next
		}
		do, label := hostJobDoPause, hostJobPauseLabel
		if j.Paused {
			do, label = hostJobDoResume, hostJobResumeLabel
		}
		b.WriteString(`<li class="flex flex-col gap-1" data-account-job="` + id + `">` +
			`<div class="flex min-w-0 flex-wrap gap-x-1 text-sm"><span class="min-w-0 break-words font-semibold text-fg">` + esc(j.Name) + `</span>` +
			`<span class="text-fg2">on</span><span class="min-w-0 break-words text-fg2">` + esc(j.Host) + `</span></div>` +
			`<p class="text-sm text-fg2">` + esc(next) + `</p>` +
			`<form method="POST" action="` + accountJobsPath + "/" + id + `" hx-boost="false"><input type="hidden" name="do" value="` + do + `">` +
			`<button type="submit" class="` + pageQuietButton + `" data-account-job-` + do + `>` + label + `</button></form></li>`)
	}
	b.WriteString("</ul>\n")
	return b.String()
}

// handleAccountJob is POST /account/jobs/{id} (do=pause or resume): the
// caller's job id paused or resumed, back to the Account page at the
// section. A job that is not the caller's, or not there, is 404 — before
// the action is read, so another user's id says nothing more.
func (s *Server) handleAccountJob(w http.ResponseWriter, r *http.Request) {
	if s.hostJobs == nil {
		http.NotFound(w, r)
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		http.NotFound(w, r)
		return
	}
	ctx := r.Context()
	j, err := s.hostJobs.Job(ctx, id)
	switch {
	case errors.Is(err, hostjobs.ErrNotFound) || (err == nil && (j.Owner != requestOwner(ctx) || !j.Declared)):
		http.NotFound(w, r)
		return
	case err != nil:
		s.logger.Printf("host jobs: account: read job %d: %v", id, err)
		http.Error(w, "the job could not be read", http.StatusInternalServerError)
		return
	}
	var paused bool
	switch r.PostFormValue("do") {
	case hostJobDoPause:
		paused = true
	case hostJobDoResume:
	default:
		http.Error(w, "do is pause or resume", http.StatusBadRequest)
		return
	}
	if _, err := s.hostJobs.SetPaused(ctx, j.ID, paused, s.hostJobClock()); err != nil {
		s.logger.Printf("host jobs: account: pause %s on %s (%v): %v", j.Name, j.Host, paused, err)
		http.Error(w, "that could not be recorded", http.StatusInternalServerError)
		return
	}
	s.logger.Printf("host jobs: %s on %s paused=%v by its owner (%d), from Account", j.Name, j.Host, paused, j.Owner)
	http.Redirect(w, r, accountPath+"#"+accountJobsID, http.StatusSeeOther)
}
