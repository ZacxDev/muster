package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/hostjobs"
	"github.com/ZacxDev/muster/internal/textplain"
)

// ---------------------------------------------------------------------------
// A JOB'S NOTICE SAYS WHAT FAILED AND WHY (docs/host-jobs.md "When a run
// fails"). The owner reads it on a phone, and is not reading a log: so the
// item leads with ONE plain line, then a short summary, and the raw stderr
// last — folded under Details on its card.
//
//   - THE HEADLINE is the job's own reason when its stderr has a line
//     starting "muster-reason: " (the LAST such line; trimmed, one line,
//     at most hostJobReasonRunes), else plain words for what happened
//     ("It stopped with an error (status 3).").
//   - THE SUMMARY (hostJobSummary): what the job is, which computer, how it
//     started, how long it ran, its exit status, when it last worked, its
//     place in a failure streak, and when it runs next.
//   - DETAILS: the stderr tail, as the host sent it.
//
// The stored text (the push, `muster attention`, every surface that reads an
// item's words) is all three, computed when the item is raised. Its CARD
// (hostJobCardHTML: the Asks feed's card, the ask page, the queue's card)
// draws the headline as stored and the summary as it is NOW — the next run
// and "last worked" move — with the stderr folded, and the job's buttons:
// Run again, Pause this job / Resume, Open the last good output
// (handleHostJobNoticeAction).
//
// 🔴 THE BUTTONS ARE THE NOTICE OWNER'S, SAME-ORIGIN, AND FIND THE JOB
// THROUGH THE ITEM: the route is requireOperatorWrite (a session, and
// requireSameOrigin's CSRF check), the item is read under the reader's
// row-level security and checked to be theirs, and its job is the one its
// run recorded it on (hostjobs.Store.RunByNotice, row-level security again)
// — never a job named in the request. A job's notice is always a personal
// one (a team host's jobs are refused), so no team step-up applies.
// ---------------------------------------------------------------------------

// hostJobReasonPrefix starts the line of a job's stderr that is its own
// reason for the notice's headline.
const hostJobReasonPrefix = "muster-reason: "

// hostJobReasonRunes bounds the reason a headline quotes.
const hostJobReasonRunes = 200

// hostJobReason is the text of the LAST line of stderr starting
// hostJobReasonPrefix, trimmed, one line of plain text, at most hostJobReasonRunes (cut with an ellipsis); "" for none.
func hostJobReason(stderr string) string {
	reason := ""
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimRight(line, "\r")
		if rest, ok := strings.CutPrefix(line, hostJobReasonPrefix); ok {
			if r := strings.TrimSpace(rest); r != "" {
				reason = r
			}
		}
	}
	if reason == "" {
		return ""
	}
	// Plain text as written (a reason may name "<config.yml>"; it is escaped
	// where it is drawn): one line, no control characters (an ANSI colour
	// code), whitespace collapsed.
	reason = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(reason, "?"))
	reason = strings.Join(strings.Fields(reason), " ")
	if utf8.RuneCountInString(reason) > hostJobReasonRunes {
		reason = strings.TrimRight(string([]rune(reason)[:hostJobReasonRunes-1]), " ") + "…"
	}
	return reason
}

// hostJobHeadline is a finished run's headline: its own reason when it gave
// one, else what plainly happened.
func hostJobHeadline(status string, code *int, timeout time.Duration, why, tail string) string {
	reason := hostJobReason(tail)
	if status == hostjobs.StatusWaiting {
		if reason == "" {
			reason = "something it needs is not ready yet"
		}
		return "Waiting on setup: " + reason
	}
	if reason != "" {
		return reason
	}
	switch {
	case status == hostjobs.StatusTimeout:
		return "It ran longer than its " + timeout.String() + " time limit, so it was stopped."
	case status == hostjobs.StatusInvalid:
		return "It ran, but what it produced is not a valid page, so the page was not changed: " + hostJobWhy(why) + "."
	case code != nil && *code != 0:
		return "It stopped with an error (status " + strconv.Itoa(*code) + ")."
	}
	return "It failed: " + hostJobWhy(why) + "."
}

// hostJobLine is one line of a notice's summary.
type hostJobLine struct{ name, value string }

// hostJobSummary is run's summary lines at now: j its job, sum its place in
// the job's history (hostjobs.Summarize).
func hostJobSummary(j hostjobs.Job, r hostjobs.Run, sum hostjobs.Summary, now time.Time) []hostJobLine {
	lines := []hostJobLine{
		{"What it is", textplain.Title(j.Decl().PageTitle())},
		{"Computer", r.Host},
		{"How it started", hostJobTriggerWords(r.Trigger)},
	}
	if r.DurationMs != nil {
		lines = append(lines, hostJobLine{"How long it ran", hostJobDuration(time.Duration(*r.DurationMs) * time.Millisecond)})
	}
	if r.ExitCode != nil && *r.ExitCode != 0 && (r.Status == hostjobs.StatusFailed || r.Status == hostjobs.StatusWaiting) {
		lines = append(lines, hostJobLine{"Exit status", strconv.Itoa(*r.ExitCode)})
	}
	last := "never"
	if sum.LastOK != nil {
		last = hostJobAgo(now.Sub(sum.LastOK.FiredAt))
	}
	lines = append(lines, hostJobLine{"Last worked", last})
	if w := hostJobStreakWords(sum); w != "" {
		lines = append(lines, hostJobLine{"This is", w})
	}
	return append(lines, hostJobLine{"Next run", hostJobNextWords(j, now)})
}

func hostJobTriggerWords(trigger string) string {
	if trigger == hostjobs.TriggerManual {
		return "By hand"
	}
	return "On its schedule"
}

// hostJobStreakWords is a failed run's place in its streak, "" for a run
// that is not a failure.
func hostJobStreakWords(sum hostjobs.Summary) string {
	switch {
	case sum.Streak == 0:
		return ""
	case sum.Streak > 1:
		return "the " + ordinal(sum.Streak) + " failure in a row"
	case sum.GoodBefore > 0:
		return "the first failure after " + plural(sum.GoodBefore, "good run")
	case sum.FirstRun:
		return "its first run"
	}
	return "the first failure"
}

// hostJobNextWords is when j runs next, at now.
func hostJobNextWords(j hostjobs.Job, now time.Time) string {
	switch {
	case !j.Declared:
		return "Never: its computer no longer lists this job."
	case j.Paused:
		return "Paused: it will not run on its schedule until you resume it."
	case j.NextFireAt == nil:
		return "Not scheduled."
	}
	d := j.NextFireAt.Sub(now)
	switch {
	case d <= 0:
		return "any moment now"
	case d < time.Minute:
		return "in less than a minute"
	case d < time.Hour:
		return "in " + plural(int(d/time.Minute), "minute")
	case d < 48*time.Hour:
		return "in " + plural(int(d/time.Hour), "hour")
	}
	return "in " + plural(int(d/(24*time.Hour)), "day")
}

// hostJobAgo is d ago in words.
func hostJobAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return plural(int(d/time.Minute), "minute") + " ago"
	case d < 48*time.Hour:
		return plural(int(d/time.Hour), "hour") + " ago"
	}
	return plural(int(d/(24*time.Hour)), "day") + " ago"
}

// hostJobDuration is how long a run ran, in words.
func hostJobDuration(d time.Duration) string {
	switch {
	case d < time.Second:
		return "less than a second"
	case d < time.Minute:
		return plural(int(d/time.Second), "second")
	case d < time.Hour:
		s := plural(int(d/time.Minute), "minute")
		if sec := int(d%time.Minute) / int(time.Second); sec > 0 {
			s += " " + plural(sec, "second")
		}
		return s
	}
	s := plural(int(d/time.Hour), "hour")
	if m := int(d%time.Hour) / int(time.Minute); m > 0 {
		s += " " + plural(m, "minute")
	}
	return s
}

// ordinal is n as "1st", "2nd", "3rd", "4th", … "11th", "21st".
func ordinal(n int) string {
	suffix := "th"
	if n%100 < 11 || n%100 > 13 {
		switch n % 10 {
		case 1:
			suffix = "st"
		case 2:
			suffix = "nd"
		case 3:
			suffix = "rd"
		}
	}
	return strconv.Itoa(n) + suffix
}

// hostJobDetailsHeading heads the raw stderr part of a notice.
const hostJobDetailsHeading = "Details — the end of its error output:"

// hostJobNoticeText is a run's item as stored: the headline, the summary,
// and the stderr tail.
func hostJobNoticeText(headline string, lines []hostJobLine, tail string) string {
	var b strings.Builder
	b.WriteString(headline + "\n\n")
	for _, l := range lines {
		b.WriteString(l.name + ": " + l.value + "\n")
	}
	tail = strings.TrimRight(tail, " \t\r\n")
	if tail == "" {
		b.WriteString("\nDetails: it printed no error output.")
	} else {
		b.WriteString("\n" + hostJobDetailsHeading + "\n" + tail)
	}
	return b.String()
}

// hostJobResultText is the item for finished run r of job j at now: its
// headline (why, timeout: its failure's words), its summary over the job's
// history, and its stderr tail. A history that cannot be read leaves the
// streak and last success out rather than guessing them.
func (s *Server) hostJobResultText(octx context.Context, j hostjobs.Job, r hostjobs.Run, why string, now time.Time) string {
	var sum hostjobs.Summary
	if hist, err := s.hostJobs.History(octx, r.JobID, r.ID); err == nil {
		sum = hostjobs.Summarize(hist)
	} else {
		s.logger.Printf("host jobs: run %d: read its job's history: %v", r.ID, err)
	}
	head := hostJobHeadline(r.Status, r.ExitCode, time.Duration(r.TimeoutS)*time.Second, why, r.StderrTail)
	return hostJobNoticeText(head, hostJobSummary(j, r, sum, now), r.StderrTail)
}

// hostJobWasWaiting reports whether the run before run r of its job (skips
// and runs still going aside) was waiting on setup: a waiting run after one
// raises no item.
func (s *Server) hostJobWasWaiting(octx context.Context, r hostjobs.Run) bool {
	hist, err := s.hostJobs.History(octx, r.JobID, r.ID)
	if err != nil {
		s.logger.Printf("host jobs: run %d: read its job's history: %v", r.ID, err)
		return false
	}
	for _, p := range hist {
		if p.ID == r.ID || p.Status == hostjobs.StatusSkipped || p.Status == hostjobs.StatusRunning {
			continue
		}
		return p.Status == hostjobs.StatusWaiting
	}
	return false
}

// withdrawHostJobNotices withdraws the items run r's job raised since its
// last success (failures, waiting, offline): r succeeded, so they are stale.
func (s *Server) withdrawHostJobNotices(octx context.Context, r hostjobs.Run) {
	if s.ext.Attention == nil {
		return
	}
	ids, err := s.hostJobs.NoticesSince(octx, r.JobID, r.ID)
	if err != nil {
		s.logger.Printf("host jobs: run %d: read its job's open items: %v", r.ID, err)
		return
	}
	for _, id := range ids {
		if _, err := s.cancelAsk(octx, id); err != nil && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("host jobs: withdraw item %d after run %d succeeded: %v", id, r.ID, err)
		}
	}
}

// --- the card ------------------------------------------------------------------

// hostJobCard is what a job notice's card draws besides its words.
type hostJobCard struct {
	ask      int64
	headline string
	lines    []hostJobLine
	tail     string
	paused   bool
	declared bool
	// lastGood is the owner's view of the job page's version its newest
	// good run wrote, "" for none.
	lastGood string
}

// hostJobNoticeLabelPrefix starts every job notice's asker label
// (hostJobLabel): a cheap test before the run is looked up.
const hostJobNoticeLabelPrefix = "job "

// hostJobsNoticeLabelPrefix starts the label of the notice about a whole
// computer's jobs (its report could not be read), and the computer ends it.
const hostJobsNoticeLabelPrefix = "jobs on "

// hostJobCardFor is ask a's job card, read now under ctx's principal (the
// reader's: another owner's item finds no run), nil when a is no job's
// notice.
func (s *Server) hostJobCardFor(ctx context.Context, a attention.Ask) *hostJobCard {
	if s.hostJobs == nil || a.Kind != attention.KindNotice || !a.Asker.System || !strings.HasPrefix(a.Asker.Label, hostJobNoticeLabelPrefix) {
		return nil
	}
	run, err := s.hostJobs.RunByNotice(ctx, a.ID)
	if err != nil {
		return nil
	}
	j, err := s.hostJobs.Job(ctx, run.JobID)
	if err != nil {
		return nil
	}
	now := s.hostJobClock()
	var sum hostjobs.Summary
	if hist, err := s.hostJobs.History(ctx, run.JobID, run.ID); err == nil {
		sum = hostjobs.Summarize(hist)
	}
	head, _, _ := strings.Cut(a.Question, "\n\n")
	c := &hostJobCard{ask: a.ID, headline: head, lines: hostJobSummary(j, run, sum, now), tail: strings.TrimRight(run.StderrTail, " \t\r\n"),
		paused: j.Paused, declared: j.Declared}
	if good, err := s.hostJobs.LastGood(ctx, j.ID); err == nil && good.PageID > 0 && good.PageVersion > 0 && s.pagesOn() {
		c.lastGood = pageViewPath(good.PageID) + "?v=" + strconv.Itoa(good.PageVersion)
	}
	return c
}

// hostJobCardByID is hostJobCardFor of the reader's item id.
func (s *Server) hostJobCardByID(ctx context.Context, id int64) *hostJobCard {
	if s.hostJobs == nil || s.ext.Attention == nil || id <= 0 {
		return nil
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		return nil
	}
	return s.hostJobCardFor(ctx, a)
}

// The card's button words.
const (
	hostJobRunAgainLabel = "Run again"
	hostJobPauseLabel    = "Pause this job"
	hostJobResumeLabel   = "Resume"
	hostJobLastGoodLabel = "Open the last good output"
)

// hostJobCardHTML is a job notice's card body, drawn IN PLACE of its stored
// text wherever the item is a card: its headline, its summary, its stderr
// folded under Details, and its buttons. Every string is escaped here; the
// headline is the stored item's first part.
func hostJobCardHTML(c *hostJobCard) string {
	esc := html.EscapeString
	var b strings.Builder
	b.WriteString(`<div class="` + `whitespace-pre-wrap break-words text-base font-semibold leading-snug text-fg` + `" data-attention-text data-hostjob-headline>` + esc(c.headline) + "</div>\n")
	b.WriteString(`<div class="flex min-w-0 flex-col gap-0.5 text-sm" data-hostjob-summary>`)
	for _, l := range c.lines {
		b.WriteString(`<div class="flex min-w-0 flex-wrap gap-x-2"><span class="shrink-0 text-fg2">` + esc(l.name) + `</span><span class="min-w-0 break-words text-fg">` + esc(l.value) + `</span></div>`)
	}
	b.WriteString("</div>\n")
	b.WriteString(`<details class="min-w-0 text-sm" data-hostjob-details data-asks-controls><summary class="flex min-h-[44px] cursor-pointer select-none items-center font-semibold text-fg2">Details</summary>`)
	if c.tail == "" {
		b.WriteString(`<p class="text-fg2">It printed no error output.</p>`)
	} else {
		b.WriteString(`<p class="text-fg2">The end of its error output:</p><pre class="whitespace-pre-wrap break-words font-mono text-xs text-fg">` + esc(c.tail) + `</pre>`)
	}
	b.WriteString("</details>\n")
	action := attentionPath + "/asks/" + strconv.FormatInt(c.ask, 10) + "/job"
	button := func(do, label string) string {
		return `<form method="POST" action="` + esc(action) + `" hx-boost="false" class="contents"><input type="hidden" name="do" value="` + do +
			`"><button type="submit" class="` + pageQuietButton + `" data-hostjob-` + do + `>` + label + `</button></form>`
	}
	b.WriteString(`<div class="flex flex-wrap items-center gap-2" data-asks-controls data-hostjob-actions>`)
	if c.declared {
		b.WriteString(button(hostJobDoRun, hostJobRunAgainLabel))
		if c.paused {
			b.WriteString(button(hostJobDoResume, hostJobResumeLabel))
		} else {
			b.WriteString(button(hostJobDoPause, hostJobPauseLabel))
		}
	}
	if c.lastGood != "" {
		b.WriteString(`<a href="` + esc(c.lastGood) + `" class="` + pageQuietButton + `" data-hostjob-last-good>` + hostJobLastGoodLabel + `</a>`)
	}
	b.WriteString("</div>\n")
	return b.String()
}

// --- the buttons ---------------------------------------------------------------

// The notice action route's `do` values.
const (
	hostJobDoRun    = "run"
	hostJobDoPause  = "pause"
	hostJobDoResume = "resume"
)

// hostJobNoticeActionPath is the route a job notice's buttons post to.
const hostJobNoticeActionPath = attentionPath + "/asks/{id}/job"

// handleHostJobNoticeAction is POST /asks/asks/{id}/job (do=run, pause
// or resume): a job notice's button. The job is the one item id's run
// recorded it on, read as the caller (row-level security): another user's
// item, an item that is no job's, or a job no longer there is 404. Answers
// with the item's page, which draws the job as it now is.
func (s *Server) handleHostJobNoticeAction(w http.ResponseWriter, r *http.Request) {
	if s.hostJobs == nil || s.ext.Attention == nil {
		http.NotFound(w, r)
		return
	}
	id, ok := askIDParam(r)
	if !ok {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such notice.")
		return
	}
	ctx := r.Context()
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil || a.Owner != requestOwner(ctx) || a.Kind != attention.KindNotice {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such notice.")
		return
	}
	run, err := s.hostJobs.RunByNotice(ctx, id)
	if err != nil {
		s.renderAttentionPage(w, r, http.StatusNotFound, "No such notice.")
		return
	}
	j, err := s.hostJobs.Job(ctx, run.JobID)
	if err != nil {
		s.renderAttentionPage(w, r, http.StatusNotFound, "That job is gone.")
		return
	}
	now := s.hostJobClock()
	switch r.PostFormValue("do") {
	case hostJobDoRun:
		if !j.Declared {
			s.renderAttentionPage(w, r, http.StatusConflict, "Its computer no longer lists this job, so it cannot be run.")
			return
		}
		if _, err := s.startHostJobRun(ctx, j, hostjobs.TriggerManual, now); err != nil {
			s.logger.Printf("host jobs: run %s on %s again from its notice: %v", j.Name, j.Host, err)
			s.renderAttentionPage(w, r, http.StatusInternalServerError, "The job could not be started.")
			return
		}
	case hostJobDoPause, hostJobDoResume:
		paused := r.PostFormValue("do") == hostJobDoPause
		if _, err := s.hostJobs.SetPaused(ctx, j.ID, paused, now); err != nil {
			s.logger.Printf("host jobs: pause %s on %s (%v): %v", j.Name, j.Host, paused, err)
			s.renderAttentionPage(w, r, http.StatusInternalServerError, "That could not be recorded.")
			return
		}
		s.logger.Printf("host jobs: %s on %s paused=%v by its owner (%d)", j.Name, j.Host, paused, j.Owner)
	default:
		s.renderAttentionPage(w, r, http.StatusBadRequest, "That is not something a job's notice does.")
		return
	}
	http.Redirect(w, r, askPagePath(id), http.StatusSeeOther)
}
