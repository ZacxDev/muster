package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/hostjobs"
	"github.com/ZacxDev/muster/internal/mirrorhost"
)

// A JOB'S FAILURE NOTICE SAYS WHAT FAILED AND WHY (hostjobs_notice.go;
// docs/host-jobs.md "When a run fails"): a plain summary above the raw log,
// the job's own `muster-reason:` line as the headline, Run again / Pause /
// Resume on the notice, exit 75 as "waiting on setup" (one item per
// episode), expectFailure as no item at all, and a success withdrawing the
// job's open items. Each run's outcome is scripted (outcomeSeq) except where
// a real process is the point; every name is invented.

// outcomeSeq is a JobExec answering its queued outcomes in order, then an ok
// one ("# fine") once they run out.
type outcomeSeq struct {
	mu   sync.Mutex
	next []mirrorhost.JobOutcome
}

func (q *outcomeSeq) add(o ...mirrorhost.JobOutcome) {
	q.mu.Lock()
	q.next = append(q.next, o...)
	q.mu.Unlock()
}

func (q *outcomeSeq) exec(context.Context, mirrorhost.JobSpec) mirrorhost.JobOutcome {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.next) == 0 {
		return mirrorhost.JobOutcome{Stdout: []byte("# fine")}
	}
	o := q.next[0]
	q.next = q.next[1:]
	return o
}

func exited(code int, stderr string) mirrorhost.JobOutcome {
	return mirrorhost.JobOutcome{ExitCode: code, Stderr: []byte(stderr)}
}

// durationLine is the summary's "How long it ran" value, which a real run's
// clock decides: the tests pin every other character.
var durationLine = regexp.MustCompile(`(?m)^How long it ran: .*$`)

func normDuration(s string) string { return durationLine.ReplaceAllString(s, "How long it ran: <d>") }

// asOwner makes the fixture's browser session the owner's (or who's).
func (f *jobsFixture) asUser(who int64) {
	f.srv.sessionUserOverride = func(*http.Request) int64 { return who }
}

// noticeAction posts one of a job notice's buttons as the session's user,
// from origin.
func (f *jobsFixture) noticeAction(t *testing.T, ask int64, do, origin string) int {
	t.Helper()
	body, hdr := form(url.Values{"do": {do}})
	hdr["Cookie"] = sessionCookieFor(f.srv)
	hdr["Origin"] = origin
	return f.call(t, http.MethodPost, attentionPath+"/asks/"+strconv.FormatInt(ask, 10)+"/job", body, hdr).Code
}

// askPage is ask id's page as the session's user sees it.
func (f *jobsFixture) askPage(t *testing.T, ask int64) (int, string) {
	t.Helper()
	w := f.call(t, http.MethodGet, askPagePath(ask), nil, map[string]string{"Cookie": sessionCookieFor(f.srv)})
	return w.Code, w.Body.String()
}

// listed is the owner's job name as GET /api/host-jobs lists it.
func (f *jobsFixture) listed(t *testing.T, name string) map[string]any {
	t.Helper()
	code, out := f.api(t, http.MethodGet, "/api/host-jobs")
	hosts, _ := out["hosts"].([]any)
	if code != http.StatusOK {
		t.Fatalf("list: %d %v", code, out)
	}
	for _, h := range hosts {
		for _, j := range h.(map[string]any)["jobs"].([]any) {
			if m := j.(map[string]any); m["name"] == name {
				return m
			}
		}
	}
	t.Fatalf("job %s is not listed: %v", name, out)
	return nil
}

func (f *jobsFixture) otherMember(t *testing.T) int64 {
	t.Helper()
	var id int64
	if err := f.pool.QueryRow(authz.System(f.ctx), `INSERT INTO users (role, display_name) VALUES ('member', 'jobs-other-' || $1) RETURNING id`, f.host).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, id) })
	return id
}

// TestTheJobsReasonLineIsTheHeadlineAndTheSummarySaysTheRest (b, and a's
// values end to end): the LAST `muster-reason: ` line of the run's stderr,
// trimmed, is the notice's first line; the summary under it names the job,
// the host, how it started, the exit status, when it last worked, its place
// in a streak and its next run; the raw stderr follows as Details. The whole
// text is pinned (only the run's own duration is normalised).
func TestTheJobsReasonLineIsTheHeadlineAndTheSummarySaysTheRest(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	spec := declared("backup", "0 6 * * *", "/usr/bin/env", "true")
	spec.Title = "Office backup"
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{spec}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]

	f.tick(due(0)) // ok
	f.settled(t, j, 1)
	seq.add(exited(3, "noise\nmuster-reason: an earlier reason\nmore\nmuster-reason:   The VPN to the office is down\ntrailing line\n"))
	f.tick(due(1))
	rs := f.settled(t, j, 2)
	ns := f.noticesSettled(t, "backup", f.host, 1)
	want := "The VPN to the office is down\n\n" +
		"What it is: Office backup\n" +
		"Computer: " + f.host + "\n" +
		"How it started: On its schedule\n" +
		"How long it ran: <d>\n" +
		"Exit status: 3\n" +
		"Last worked: 24 hours ago\n" +
		"This is: the first failure after 1 good run\n" +
		"Next run: in 24 hours\n\n" +
		"Details — the end of its error output:\n" +
		"noise\nmuster-reason: an earlier reason\nmore\nmuster-reason:   The VPN to the office is down\ntrailing line"
	if len(ns) != 1 || normDuration(ns[0].Question) != want || f.noticeID(t, rs[0].ID) != ns[0].ID {
		t.Fatalf("the notice: %d\n%q\nwant\n%q", len(ns), func() string {
			if len(ns) > 0 {
				return normDuration(ns[0].Question)
			}
			return ""
		}(), want)
	}

	// No reason line: the plain fallback, and the streak counts on.
	seq.add(exited(3, "it broke\n"))
	f.tick(due(2))
	f.settled(t, j, 3)
	ns = f.noticesSettled(t, "backup", f.host, 2)
	if first, _, _ := strings.Cut(ns[1].Question, "\n"); first != "It stopped with an error (status 3)." ||
		!strings.Contains(ns[1].Question, "\nThis is: the 2nd failure in a row\n") || !strings.Contains(ns[1].Question, "\nLast worked: 2 days ago\n") {
		t.Fatalf("the fallback notice:\n%s", ns[1].Question)
	}

	// A reason longer than the cap is cut, with an ellipsis; markup in it is
	// text on the card (escaped), never markup.
	long := strings.Repeat("abcdefghi ", 40)
	seq.add(exited(2, "muster-reason: <b>bold</b> & "+long+"\n"))
	f.tick(due(3))
	f.settled(t, j, 4)
	ns = f.noticesSettled(t, "backup", f.host, 3)
	head, _, _ := strings.Cut(ns[2].Question, "\n")
	if utf8.RuneCountInString(head) != 200 || !strings.HasSuffix(head, "…") || !strings.HasPrefix(head, "<b>bold</b> & abcdefghi") {
		t.Fatalf("the capped headline (%d runes): %q", utf8.RuneCountInString(head), head)
	}
	f.asUser(f.owner)
	code, page := f.askPage(t, ns[2].ID)
	if code != http.StatusOK || strings.Contains(page, "<b>bold</b>") || !strings.Contains(page, "&lt;b&gt;bold&lt;/b&gt; &amp; abcdefghi") {
		t.Fatalf("the ask page draws the headline escaped: %d", code)
	}
	// The card: the summary, the raw stderr folded under Details, and its
	// three buttons (the last good output is version 1 of the job's page).
	j = f.job(t, f.host, "backup")
	for _, s := range []string{"data-hostjob-summary", "<details", "<summary", "Details", ">Run again<", ">Pause this job<",
		`href="` + pageViewPath(j.PageID) + `?v=1"`, ">Open the last good output<"} {
		if !strings.Contains(page, s) {
			t.Fatalf("the notice's page draws no %q", s)
		}
	}
}

// TestExit75IsWaitingOnSetupAndNotifiesOnlyOnTheTransition (c): a run that
// exits 75 is recorded as waiting; the first of a row raises ONE item
// headed "Waiting on setup: <reason>", the next ones raise none; after a run
// that was not waiting, the next waiting one raises a new item.
func TestExit75IsWaitingOnSetupAndNotifiesOnlyOnTheTransition(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{declared("sync", "0 6 * * *", "/usr/bin/env", "true")}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]
	wait := exited(75, "muster-reason: the API key is not set\n")
	seq.add(wait, wait, wait, exited(3, "boom\n"), wait)
	for i := 0; i < 5; i++ {
		f.tick(due(i))
		f.settled(t, j, i+1)
	}
	rs := f.runs(t, j)
	got := []string{}
	for k := len(rs) - 1; k >= 0; k-- {
		got = append(got, rs[k].Status)
	}
	if strings.Join(got, ",") != "waiting,waiting,waiting,failed,waiting" {
		t.Fatalf("the runs' statuses, oldest first: %v", got)
	}
	ns := f.noticesSettled(t, "sync", f.host, 3)
	if len(ns) != 3 {
		t.Fatalf("items: %d; want 3 (the first waiting run, the failure, the waiting run after it)", len(ns))
	}
	want := "Waiting on setup: the API key is not set\n\n" +
		"What it is: sync\n" +
		"Computer: " + f.host + "\n" +
		"How it started: On its schedule\n" +
		"How long it ran: <d>\n" +
		"Exit status: 75\n" +
		"Last worked: never\n" +
		"Next run: in 24 hours\n\n" +
		"Details — the end of its error output:\n" +
		"muster-reason: the API key is not set"
	if normDuration(ns[0].Question) != want {
		t.Fatalf("the waiting item:\n%q\nwant\n%q", normDuration(ns[0].Question), want)
	}
	if first, _, _ := strings.Cut(ns[2].Question, "\n"); first != "Waiting on setup: the API key is not set" {
		t.Fatalf("the second episode's item: %q", ns[2].Question)
	}
	// The silent waiting runs record no item.
	for _, r := range rs[2:4] {
		if r.Status == "waiting" && r.NoticeID != 0 {
			t.Fatalf("a repeated waiting run recorded item %d", r.NoticeID)
		}
	}
}

// TestAnExpectedFailureRaisesNoItemAndNoPush (d): a job declared
// "expectFailure": true — parsed from the jobs file's own JSON, end to end —
// records its failed run as failed, raises no item and sends no push, and is
// listed as one that fails on purpose.
func TestAnExpectedFailureRaisesNoItemAndNoPush(t *testing.T) {
	f := newJobsFixture(t)
	var spec mirrorhost.JobSpec
	if err := json.Unmarshal([]byte(`{"name":"canary","cron":"0 6 * * *","command":["/usr/bin/env","false"],"expectFailure":true}`), &spec); err != nil {
		t.Fatal(err)
	}
	seq := &outcomeSeq{}
	seq.add(exited(1, "failing on purpose\n"), exited(1, "failing on purpose\n"))
	byName := func(ctx context.Context, s mirrorhost.JobSpec) mirrorhost.JobOutcome {
		if s.Name == "canary" {
			return seq.exec(ctx, s)
		}
		return mirrorhost.JobOutcome{Stdout: []byte("# fine")}
	}
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{spec, declared("plain", "0 6 * * *", "/usr/bin/env", "true")}, byName)
	f.waitJobs(t, f.host, 2)
	j := f.job(t, f.host, "canary")
	plain := f.job(t, f.host, "plain")
	f.tick(due(0))
	f.settled(t, j, 1)
	// "plain" fired on the same tick: let ITS run settle before the clock
	// jumps a day. Otherwise a slow host leaves it running at due(1), where
	// the scheduler rightly calls it lost and raises a lost-run item and
	// push — one the test would count as the expected failure's.
	f.settled(t, plain, 1)
	f.tick(due(1))
	rs := f.settled(t, j, 2)
	for _, r := range rs {
		if r.Status != hostjobs.StatusFailed || r.NoticeID != 0 {
			t.Fatalf("an expected failure's run: %+v; want failed with no item", r)
		}
	}
	// The other job (ok) settles too, so a late item would have landed.
	f.settled(t, plain, 2)
	if ns := f.notices(t, "canary", f.host); len(ns) != 0 {
		t.Fatalf("an expected failure raised %d item(s)", len(ns))
	}
	if sent, _ := f.srv.ext.Push.(*pagePushes).snapshot(); len(sent) != 0 {
		t.Fatalf("an expected failure sent %d push(es)", len(sent))
	}
	if m := f.listed(t, "canary"); m["expect_failure"] != true || m["state"] != "fails on purpose (test)" {
		t.Fatalf("the job as listed: %v", m)
	}
	if m := f.listed(t, "plain"); m["expect_failure"] != false || m["state"] != "" {
		t.Fatalf("a plain job as listed: %v", m)
	}
}

// TestPauseSkipsTheSchedulerAndResumeRestoresIt (e): Pause on a job's
// notice stops the scheduler firing it (its due time passes with no run),
// lists it as Paused and says so on the notice's next-run line; Resume
// fires it again at its next due time AFTER the resume — never at once for
// the time it was paused.
func TestPauseSkipsTheSchedulerAndResumeRestoresIt(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	seq.add(exited(3, "boom\n"))
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{declared("nightly", "0 6 * * *", "/usr/bin/env", "true")}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]
	f.tick(due(0))
	f.settled(t, j, 1)
	ask := f.noticesSettled(t, "nightly", f.host, 1)[0].ID
	f.asUser(f.owner)

	if code := f.noticeAction(t, ask, "pause", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("pause: %d; want 303", code)
	}
	if m := f.listed(t, "nightly"); m["paused"] != true || m["state"] != "Paused" {
		t.Fatalf("the paused job as listed: %v", m)
	}
	_, page := f.askPage(t, ask)
	if !strings.Contains(page, ">Resume<") || strings.Contains(page, ">Pause this job<") || !strings.Contains(page, "Paused: it will not run on its schedule until you resume it.") {
		t.Fatal("the paused job's notice offers no Resume, or its next-run line does not say it is paused")
	}
	f.tick(due(1))
	f.tick(due(1).Add(30 * 60e9))
	if n := len(f.runs(t, j)); n != 1 {
		t.Fatalf("a paused job ran %d time(s) at its due time; want still 1 run", n-1)
	}

	f.setNow(due(1).Add(3600e9))
	if code := f.noticeAction(t, ask, "resume", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("resume: %d; want 303", code)
	}
	if m := f.listed(t, "nightly"); m["paused"] != false || m["state"] != "" {
		t.Fatalf("the resumed job as listed: %v", m)
	}
	f.tick(due(1).Add(2 * 3600e9))
	if n := len(f.runs(t, j)); n != 1 {
		t.Fatalf("a resumed job fired at once for its paused time: %d runs", n)
	}
	f.tick(due(2))
	if rs := f.settled(t, j, 2); rs[0].Trigger != hostjobs.TriggerCron {
		t.Fatalf("the resumed job's next fire: %+v", rs[0])
	}
}

// TestTheNoticeButtonsAreTheOwnersOnlyAndSameOrigin (f): Run again and
// Pause, posted from another origin, are refused (CSRF) and change nothing;
// posted by another user they find no notice (404) and change nothing;
// posted by the owner, Run again records a manual run.
func TestTheNoticeButtonsAreTheOwnersOnlyAndSameOrigin(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	seq.add(exited(3, "boom\n"))
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{declared("again", "0 6 * * *", "/usr/bin/env", "true")}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]
	f.tick(due(0))
	f.settled(t, j, 1)
	ask := f.noticesSettled(t, "again", f.host, 1)[0].ID

	f.asUser(f.owner)
	for _, do := range []string{"run", "pause"} {
		if code := f.noticeAction(t, ask, do, "https://evil.example"); code != http.StatusForbidden {
			t.Fatalf("%s from another origin: %d; want 403", do, code)
		}
	}
	f.asUser(f.otherMember(t))
	for _, do := range []string{"run", "pause"} {
		if code := f.noticeAction(t, ask, do, "http://example.com"); code != http.StatusNotFound {
			t.Fatalf("%s by another user: %d; want 404", do, code)
		}
	}
	if n := len(f.runs(t, j)); n != 1 {
		t.Fatalf("a refused Run again ran it: %d runs", n)
	}
	if m := f.listed(t, "again"); m["paused"] != false {
		t.Fatalf("a refused Pause paused it: %v", m)
	}

	f.asUser(f.owner)
	if code := f.noticeAction(t, ask, "run", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("Run again: %d; want 303", code)
	}
	if rs := f.settled(t, j, 2); rs[0].Trigger != hostjobs.TriggerManual || rs[0].Status != hostjobs.StatusOK {
		t.Fatalf("Run again's run: %+v; want a manual ok run", rs[0])
	}
	if code := f.noticeAction(t, ask, "explode", "http://example.com"); code != http.StatusBadRequest {
		t.Fatalf("an unknown action: %d; want 400", code)
	}
}

// TestASuccessWithdrawsTheJobsOpenItems (g): a failed run's item and a
// waiting run's item stay open until a run of THAT job succeeds, which
// withdraws them; another job's item stays.
func TestASuccessWithdrawsTheJobsOpenItems(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	other := &outcomeSeq{}
	other.add(exited(4, "other\n"))
	seq.add(exited(3, "boom\n"), exited(75, "muster-reason: no token yet\n"))
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{declared("flaky", "0 6 * * *", "/usr/bin/env", "true")}, seq.exec)
	host2 := f.host + "b"
	f.connect(t, f.owner, host2, []mirrorhost.JobSpec{declared("flaky", "0 6 * * *", "/usr/bin/env", "true")}, other.exec)
	f.waitJobs(t, f.host, 1)
	f.waitJobs(t, host2, 1)
	j, j2 := f.job(t, f.host, "flaky"), f.job(t, host2, "flaky")
	f.tick(due(0))
	f.settled(t, j, 1)
	f.settled(t, j2, 1)
	f.noticesSettled(t, "flaky", host2, 1) // its next run is the success that withdraws it
	f.tick(due(1))
	f.settled(t, j, 2)
	ns := f.noticesSettled(t, "flaky", f.host, 2)
	for _, a := range ns {
		if a.Status != attention.Open {
			t.Fatalf("before a success, item %d is %s; want open", a.ID, a.Status)
		}
	}
	f.tick(due(2)) // ok on both hosts
	f.settled(t, j, 3)
	f.settled(t, j2, 3)
	jobsEventually(t, "the job's items are withdrawn", func() bool {
		for _, a := range f.notices(t, "flaky", f.host) {
			if a.Status != attention.Cancelled {
				return false
			}
		}
		return true
	})
	// The other host's job had its own failure; its success withdraws its
	// own item, and a failure after the success raises a fresh, open one.
	jobsEventually(t, "the other job's item is withdrawn by its own success", func() bool {
		o := f.notices(t, "flaky", host2)
		return len(o) == 1 && o[0].Status == attention.Cancelled
	})
	seq.add(exited(3, "again\n"))
	f.tick(due(3))
	f.settled(t, j, 4)
	ns = f.noticesSettled(t, "flaky", f.host, 3)
	if ns[2].Status != attention.Open {
		t.Fatalf("a failure after the success: %s; want open", ns[2].Status)
	}
}

// accountJobAction posts the Account page's Pause / Resume for job id as the
// session's user, from origin.
func (f *jobsFixture) accountJobAction(t *testing.T, id int64, do, origin string) int {
	t.Helper()
	body, hdr := form(url.Values{"do": {do}})
	hdr["Cookie"] = sessionCookieFor(f.srv)
	hdr["Origin"] = origin
	return f.call(t, http.MethodPost, accountJobsPath+"/"+strconv.FormatInt(id, 10), body, hdr).Code
}

// accountPage is the Account page as the session's user sees it.
func (f *jobsFixture) accountPage(t *testing.T) string {
	t.Helper()
	w := f.call(t, http.MethodGet, accountPath, nil, map[string]string{"Cookie": sessionCookieFor(f.srv)})
	if w.Code != http.StatusOK {
		t.Fatalf("account page: %d", w.Code)
	}
	return w.Body.String()
}

// accountJobRow is job id's row on the Account page, "" when it has none.
func accountJobRow(page string, id int64) string {
	open := `data-account-job="` + strconv.FormatInt(id, 10) + `"`
	i := strings.Index(page, open)
	if i < 0 {
		return ""
	}
	rest := page[i:]
	if end := strings.Index(rest, "</li>"); end >= 0 {
		return rest[:end]
	}
	return rest
}

// TestAPausedJobCanBeResumedAfterItsNoticeIsGone (Y1): Pause and Resume do
// not live only on a failure's notice. A job paused from its notice whose
// notice is then withdrawn (a run by hand succeeds) is still listed on the
// Account page as Paused with a Resume button, and Resume there resumes it;
// the same pair is on the API (`muster job pause|resume`). Account's buttons
// are the owner's only and same-origin.
func TestAPausedJobCanBeResumedAfterItsNoticeIsGone(t *testing.T) {
	f := newJobsFixture(t)
	seq := &outcomeSeq{}
	seq.add(exited(3, "boom\n"))
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{declared("stranded", "0 6 * * *", "/usr/bin/env", "true")}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]
	f.tick(due(0))
	f.settled(t, j, 1)
	ask := f.noticesSettled(t, "stranded", f.host, 1)[0].ID
	f.asUser(f.owner)
	if code := f.noticeAction(t, ask, "pause", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("pause: %d; want 303", code)
	}
	// A run by hand succeeds: the job's notice is withdrawn, the job stays
	// paused.
	if code := f.noticeAction(t, ask, "run", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("run again: %d; want 303", code)
	}
	f.settled(t, j, 2)
	jobsEventually(t, "the notice is withdrawn", func() bool { return f.notices(t, "stranded", f.host)[0].Status == attention.Cancelled })
	if m := f.listed(t, "stranded"); m["paused"] != true {
		t.Fatalf("the job after its success: %v; want still paused", m)
	}

	row := accountJobRow(f.accountPage(t), j.ID)
	if row == "" || !strings.Contains(row, ">stranded<") || !strings.Contains(row, ">"+f.host+"<") ||
		!strings.Contains(row, "Paused: it will not run on its schedule until you resume it.") ||
		!strings.Contains(row, ">"+hostJobResumeLabel+"<") || strings.Contains(row, ">"+hostJobPauseLabel+"<") {
		t.Fatalf("the paused job on the Account page: %q", row)
	}

	// Refused: another origin (CSRF), another user (not theirs).
	if code := f.accountJobAction(t, j.ID, "resume", "https://evil.example"); code != http.StatusForbidden {
		t.Fatalf("resume from another origin: %d; want 403", code)
	}
	f.asUser(f.otherMember(t))
	if code := f.accountJobAction(t, j.ID, "resume", "http://example.com"); code != http.StatusNotFound {
		t.Fatalf("resume by another user: %d; want 404", code)
	}
	if row := accountJobRow(f.accountPage(t), j.ID); row != "" {
		t.Fatalf("another user's Account page lists the job: %q", row)
	}
	if m := f.listed(t, "stranded"); m["paused"] != true {
		t.Fatalf("a refused Resume resumed it: %v", m)
	}

	f.asUser(f.owner)
	if code := f.accountJobAction(t, j.ID, "explode", "http://example.com"); code != http.StatusBadRequest {
		t.Fatalf("an unknown action: %d; want 400", code)
	}
	if code := f.accountJobAction(t, j.ID, "resume", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("resume from Account: %d; want 303", code)
	}
	if m := f.listed(t, "stranded"); m["paused"] != false {
		t.Fatalf("the job after Resume on Account: %v; want not paused", m)
	}
	row = accountJobRow(f.accountPage(t), j.ID)
	if !strings.Contains(row, ">"+hostJobPauseLabel+"<") || strings.Contains(row, ">"+hostJobResumeLabel+"<") || !strings.Contains(row, "Next run: in ") {
		t.Fatalf("the resumed job on the Account page: %q", row)
	}
	if code := f.accountJobAction(t, j.ID, "pause", "http://example.com"); code != http.StatusSeeOther {
		t.Fatalf("pause from Account: %d; want 303", code)
	}
	if m := f.listed(t, "stranded"); m["paused"] != true {
		t.Fatalf("the job after Pause on Account: %v; want paused", m)
	}

	// The API pair (`muster job resume|pause <name> --host`).
	for _, c := range []struct {
		verb string
		want bool
	}{{"resume", false}, {"pause", true}, {"resume", false}} {
		code, out := f.api(t, http.MethodPost, "/api/host-jobs/stranded/"+c.verb+"?host="+url.QueryEscape(f.host))
		if code != http.StatusOK || out["paused"] != c.want || out["job"] != "stranded" || out["host"] != f.host {
			t.Fatalf("POST %s: %d %v", c.verb, code, out)
		}
		if m := f.listed(t, "stranded"); m["paused"] != c.want {
			t.Fatalf("after the API's %s: %v", c.verb, m)
		}
	}
	if code, _ := f.api(t, http.MethodPost, "/api/host-jobs/nobody/pause"); code != http.StatusNotFound {
		t.Fatalf("pause of no such job: %d; want 404", code)
	}
}

// TestAnExpectedFailureStillNotifiesMustersOwnFailures (G1): expectFailure
// silences only the job's OWN non-zero exit. A run that exited 0 but that
// muster could not use — its stdout too large, or no page to write because
// pages are off — still raises its item.
func TestAnExpectedFailureStillNotifiesMustersOwnFailures(t *testing.T) {
	f := newJobsFixture(t)
	f.srv.ext.Pages = nil // pages off: an exit-0 run has no page to write
	spec := declared("canary", "0 6 * * *", "/usr/bin/env", "false")
	spec.ExpectFailure = true
	seq := &outcomeSeq{}
	seq.add(mirrorhost.JobOutcome{Overflow: true}, mirrorhost.JobOutcome{Stdout: []byte("# fine")}, exited(1, "failing on purpose\n"))
	f.connect(t, f.owner, f.host, []mirrorhost.JobSpec{spec}, seq.exec)
	j := f.waitJobs(t, f.host, 1)[0]
	for i := 0; i < 3; i++ {
		f.tick(due(i))
		f.settled(t, j, i+1)
	}
	rs := f.runs(t, j) // newest first
	for i, r := range rs {
		if r.Status != hostjobs.StatusFailed {
			t.Fatalf("run %d: %+v; want failed", i, r)
		}
	}
	if !strings.Contains(rs[2].Detail, "larger than") || !strings.Contains(rs[1].Detail, "pages are not on") {
		t.Fatalf("the exit-0 runs failed for %q and %q; want its stdout too large, then no page to write", rs[2].Detail, rs[1].Detail)
	}
	if rs[0].NoticeID != 0 {
		t.Fatalf("the job's own non-zero exit raised item %d; want none", rs[0].NoticeID)
	}
	for _, r := range rs[1:] {
		if f.noticeID(t, r.ID) == 0 {
			t.Fatalf("muster's own failure on an exit-0 run (%s) raised no item", r.Detail)
		}
	}
	if ns := f.notices(t, "canary", f.host); len(ns) != 2 {
		t.Fatalf("%d item(s); want 2 (the two exit-0 failures)", len(ns))
	}
}
