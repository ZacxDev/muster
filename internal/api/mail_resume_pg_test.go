package api

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
)

// RESUMING AN ENDED SESSION FOR ITS MAIL (mail_resume.go, migration 0056),
// through the real dispatch against a real Postgres: mail muster would route
// itself, for a session no window shows, has the session's host resume it and
// is then routed there — or, at every gate, goes to the chief exactly as
// before. The host is played (resumeMirror); the host's own half is
// internal/mirror's resume_test.go.
//
// Fixture values are invented and pairwise distinct from every other test's.

const (
	resumeSender = "peer-desk/builder"
	resumeThread = "7311"
	// goneSID is what window @4 holds once routeSID's window is gone.
	goneSID = "5e55a1d0-0000-4000-8000-0000000c0ffe"
)

// resumeMirror is routeMirror plus the resume: whether host tower offers it,
// what it answers, and whether the session's window then comes up.
type resumeMirror struct {
	*routeMirror
	rmu sync.Mutex
	// offer: tower advertises ResumeSpawn.
	offer bool
	// attic, when set, is a second online host that offers resumes and holds
	// no transcript (it refuses not_here); it sorts before tower.
	attic bool
	// remembered, when set, is an OFFLINE host whose last list shows routeSID.
	remembered bool
	refuse     error
	// appear: a resume brings routeSID's window up (after delay).
	appear bool
	delay  time.Duration
	// online, when set, runs once the resumed window is listed (appear, delay
	// ignored: the window is up before SpawnResume answers) and before muster
	// is told: what else happens on the server between the window coming up
	// and the route.
	online func()
	// others is the other runtimes tower resumes (HostView.ResumeRuntimes); comesUp,
	// when set, is what a resume does in place of bringing routeSID's window up.
	others  []string
	comesUp func()
	spawns  []string // "<host> <sid>"
}

func (m *resumeMirror) Hosts(ctx context.Context) []mirror.HostView {
	hs := m.routeMirror.Hosts(ctx)
	m.rmu.Lock()
	defer m.rmu.Unlock()
	hs[0].ResumeSpawn, hs[0].ResumeRuntimes = m.offer, m.others
	if m.attic {
		hs = append([]mirror.HostView{{Host: "attic", Online: true, Rendered: true, Interactive: true, StatusReport: true, ResumeSpawn: true}}, hs...)
	}
	if m.remembered {
		ws := mirror.NormalizeWindows([]mirror.Window{{Session: "old", ID: "@2", Index: 0, Active: true, Claude: true, ClaudeSession: routeSID}}, 0)
		hs = append(hs, mirror.HostView{Host: "zinc", Windows: ws, Online: false})
	}
	return hs
}

func (m *resumeMirror) SpawnResume(_ context.Context, host, sid string) (mirror.ResumedWindow, error) {
	m.rmu.Lock()
	m.spawns = append(m.spawns, host+" "+sid)
	refuse, appear, delay, online, comesUp := m.refuse, m.appear, m.delay, m.online, m.comesUp
	m.rmu.Unlock()
	if comesUp != nil {
		comesUp()
		return mirror.ResumedWindow{Session: "muster-resume", Window: "@9"}, nil
	}
	if host == "attic" {
		return mirror.ResumedWindow{}, &mirror.ResumeRefusedError{Kind: mirror.ResumeRefusalNotHere, Why: "no transcript here"}
	}
	if refuse != nil {
		return mirror.ResumedWindow{}, refuse
	}
	if online != nil {
		m.routeMirror.set(func(r *routeMirror) { r.claudeSession = "" })
		online()
	} else if appear {
		go func() {
			time.Sleep(delay)
			m.routeMirror.set(func(r *routeMirror) { r.claudeSession = "" })
		}()
	}
	return mirror.ResumedWindow{Session: "muster-resume", Window: "@9"}, nil
}

func (m *resumeMirror) spawned() []string {
	m.rmu.Lock()
	defer m.rmu.Unlock()
	return append([]string(nil), m.spawns...)
}

func (m *resumeMirror) setR(f func(*resumeMirror)) {
	m.rmu.Lock()
	defer m.rmu.Unlock()
	f(m)
}

type resumeFixture struct {
	*prFixture
	rm *resumeMirror
}

// newResumeFixture: thread resumeThread bound to routeSID while its window
// showed it, the window now gone (it holds goneSID); the feature ON for
// resumeSender and prSender, tower offering resumes and the window coming up.
func newResumeFixture(t *testing.T) *resumeFixture {
	t.Helper()
	f := &resumeFixture{prFixture: newPRFixture(t)}
	if code, _ := f.bind(t, "", resumeThread, routeSID); code != 201 {
		t.Fatalf("bind: %d", code)
	}
	f.rm = &resumeMirror{routeMirror: f.mirror, offer: true, appear: true, delay: 50 * time.Millisecond}
	f.srv.ext.Mirror = f.rm
	f.mirror.set(func(m *routeMirror) { m.claudeSession = goneSID })
	f.allowResume(t, resumeSender, prSender)
	f.srv.ext.MailResumes = f.plugins
	f.srv.mailResumeWait, f.srv.mailResumePoll = 3*time.Second, 10*time.Millisecond
	t.Cleanup(func() {
		_, _ = f.pool.Exec(authz.System(context.Background()), `DELETE FROM mail_resumes WHERE owner_id = $1`, f.owner)
	})
	return f
}

func (f *resumeFixture) allowResume(t *testing.T, senders ...string) {
	t.Helper()
	var entries []string
	for _, s := range senders {
		entries = append(entries, strconv.FormatInt(f.owner, 10)+":"+f.agentMail.Name+":"+s)
	}
	l, err := plugins.ParseRelayAllowlist(strings.Join(entries, ","))
	if err != nil {
		t.Fatal(err)
	}
	f.srv.ext.MailResume = &MailResume{Allow: l}
}

// reply stores one threads-plugin reply on the bound thread and hands it on.
func (f *resumeFixture) reply(t *testing.T, external, sender string, verified bool) plugins.Message {
	t.Helper()
	m, created, err := f.plugins.Submit(f.asOwner, f.agentMail.ID, plugins.MessageIn{ExternalID: external, Sender: sender,
		Subject: "re: the gizmo build", Body: "the gizmo build is green on attempt 3", SenderVerified: verified, Thread: resumeThread})
	if err != nil || !created {
		t.Fatalf("submit: %v %v", created, err)
	}
	f.dispatch(t, m)
	return m
}

type resumeRow struct {
	state, host, window, detail string
	spawned                     bool
}

// resumeRows is message m's mail_resumes rows.
func (f *resumeFixture) resumeRows(t *testing.T, m plugins.Message) []resumeRow {
	t.Helper()
	rows, err := f.pool.Query(authz.System(context.Background()), `SELECT state, coalesce(host, ''), coalesce(window_id, ''),
		coalesce(detail, ''), spawned_at IS NOT NULL FROM mail_resumes WHERE plugin_message_id = $1`, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []resumeRow
	for rows.Next() {
		var r resumeRow
		if err := rows.Scan(&r.state, &r.host, &r.window, &r.detail, &r.spawned); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// TestMailForAnEndedThreadSessionResumesItAndIsRoutedThere is the feature: a
// verified, listed sender's reply on a thread whose session no window shows
// has tower resume the session, waits for its window, and is routed there
// through the send queue — the chief takes no turn.
func TestMailForAnEndedThreadSessionResumesItAndIsRoutedThere(t *testing.T) {
	f := newResumeFixture(t)
	m := f.reply(t, "resume-happy-1", resumeSender, true)
	if got := f.rm.spawned(); len(got) != 1 || got[0] != "tower "+routeSID {
		t.Fatalf("spawned %q, want exactly tower %s", got, routeSID)
	}
	rs := f.routesOf(t, m)
	if len(rs) != 1 || rs[0].State != plugins.RouteRouted || rs[0].TargetKey != routeSID {
		t.Fatalf("routes: %+v", rs)
	}
	items := f.queued(t)
	if len(items) != 1 || !strings.Contains(items[0].Body, "Routed to you by "+routedByThread) ||
		!strings.Contains(items[0].Body, "the gizmo build is green on attempt 3") {
		t.Fatalf("queued: %+v", items)
	}
	if n := f.turns.count(); n != 0 {
		t.Fatalf("the chief took %d turn(s), want 0", n)
	}
	// The usage page's record: muster's own path, by name (chief_usage.go).
	if h, _, _ := handledBy(t, f.routeFixture, m.ID); h != "mail_resume" {
		t.Fatalf("handled by %q, want mail_resume", h)
	}
	if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0] != (resumeRow{state: plugins.ResumeDelivered, host: "tower", window: "@9", spawned: true}) {
		t.Fatalf("mail_resumes: %+v", rows)
	}
}

// TestTheMailResumeIsOffUnlessEveryGateAllowsIt: each gate alone, with every
// other one open, sends the message to the chief exactly as before — no
// resume asked, no route.
func TestTheMailResumeIsOffUnlessEveryGateAllowsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		set      func(t *testing.T, f *resumeFixture)
		sender   string
		verified bool
	}{
		"not configured (the default)": {func(_ *testing.T, f *resumeFixture) { f.srv.ext.MailResume = nil }, resumeSender, true},
		"an empty allowlist":           {func(_ *testing.T, f *resumeFixture) { f.srv.ext.MailResume = &MailResume{} }, resumeSender, true},
		"the kill switch":              {func(_ *testing.T, f *resumeFixture) { f.srv.ext.MailResume.Off = true }, resumeSender, true},
		"a sender not listed":          {func(*testing.T, *resumeFixture) {}, "stranger-desk/builder", true},
		"a listed sender, unverified":  {func(*testing.T, *resumeFixture) {}, resumeSender, false},
		"no host offers resumes":       {func(_ *testing.T, f *resumeFixture) { f.rm.setR(func(m *resumeMirror) { m.offer = false }) }, resumeSender, true},
		"another owner's allowlist": {func(t *testing.T, f *resumeFixture) {
			l, err := plugins.ParseRelayAllowlist(strconv.FormatInt(f.owner+1000, 10) + ":" + f.agentMail.Name + ":" + resumeSender)
			if err != nil {
				t.Fatal(err)
			}
			f.srv.ext.MailResume = &MailResume{Allow: l}
		}, resumeSender, true},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			tc.set(t, f)
			m := f.reply(t, "resume-gate-"+strings.ReplaceAll(name, " ", "-"), tc.sender, tc.verified)
			if got := f.rm.spawned(); len(got) != 0 {
				t.Fatalf("a resume was asked: %q", got)
			}
			if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 || len(f.resumeRows(t, m)) != 0 {
				t.Fatalf("%d routes, %d chief turns, %d resume rows; want 0, 1, 0", len(rs), f.turns.count(), len(f.resumeRows(t, m)))
			}
		})
	}
}

// TestASecondThreadsPluginsReplyResumesOnlyWhenItsOwnPluginIsListed: the
// mail resume follows the thread route to any threads plugin, and
// MUSTER_MAIL_RESUME_ALLOW still gates it per plugin — the same sender listed
// for the fixture's plugin only resumes nothing for the second plugin's reply
// (to the chief); listed for the second plugin, it does.
func TestASecondThreadsPluginsReplyResumesOnlyWhenItsOwnPluginIsListed(t *testing.T) {
	for _, tc := range []struct {
		name, listed string
		resumed      bool
	}{
		{"listed for the first plugin only", "relay-mail", false},
		{"listed for the second plugin", "example-hub", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newResumeFixture(t)
			_, clank := f.newPlugin(t, "example-hub")
			clank = grantThreads(t, f.plugins, f.asOwner, clank.ID, plugins.CapThreads)
			l, err := plugins.ParseRelayAllowlist(strconv.FormatInt(f.owner, 10) + ":" + tc.listed + ":" + resumeSender)
			if err != nil {
				t.Fatal(err)
			}
			f.srv.ext.MailResume = &MailResume{Allow: l}
			m, created, err := f.plugins.Submit(f.asOwner, clank.ID, plugins.MessageIn{ExternalID: "resume-clank-" + tc.listed,
				Sender: resumeSender, Body: "the sprocket build is green", SenderVerified: true, Thread: resumeThread})
			if err != nil || !created {
				t.Fatalf("submit: %v %v", created, err)
			}
			f.dispatch(t, m)
			spawned, rs := f.rm.spawned(), f.routesOf(t, m)
			if tc.resumed {
				if len(spawned) != 1 || len(rs) != 1 || rs[0].State != plugins.RouteRouted || f.turns.count() != 0 {
					t.Fatalf("spawned %q, routes %+v, %d chief turns; want one resume, one route, no turn", spawned, rs, f.turns.count())
				}
				return
			}
			if len(spawned) != 0 || len(rs) != 0 || f.turns.count() != 1 {
				t.Fatalf("spawned %q, %d routes, %d chief turns; want none, 0, 1", spawned, len(rs), f.turns.count())
			}
		})
	}
}

// TestASessionLiveAnywhereIsNeverResumed: a window shows the session but
// cannot take the route (a read-only host), or a host that went offline still
// lists it — either way it may still run, and a second CLI on one
// conversation is never started.
func TestASessionLiveAnywhereIsNeverResumed(t *testing.T) {
	for name, set := range map[string]func(f *resumeFixture){
		"on a read-only host": func(f *resumeFixture) {
			f.mirror.set(func(m *routeMirror) { m.claudeSession, m.interactive = "", false })
		},
		"on a host that is offline now": func(f *resumeFixture) {
			f.rm.setR(func(m *resumeMirror) { m.remembered = true })
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			set(f)
			m := f.reply(t, "resume-live-"+strings.ReplaceAll(name, " ", "-"), resumeSender, true)
			if got := f.rm.spawned(); len(got) != 0 || f.turns.count() != 1 || len(f.resumeRows(t, m)) != 0 {
				t.Fatalf("spawned %q, %d chief turns, %d rows; want none, 1, 0", got, f.turns.count(), len(f.resumeRows(t, m)))
			}
		})
	}
}

// TestAHostsRefusalFallsBackToTheChief: the host refuses (the session runs
// there, unseen): nothing started, the reservation released, the row says
// why, and the chief gets the message.
func TestAHostsRefusalFallsBackToTheChief(t *testing.T) {
	f := newResumeFixture(t)
	f.rm.setR(func(m *resumeMirror) {
		m.refuse = &mirror.ResumeRefusedError{Kind: mirror.ResumeRefusalLive, Why: "it runs here"}
	})
	m := f.reply(t, "resume-refused-1", resumeSender, true)
	rows := f.resumeRows(t, m)
	if len(rows) != 1 || rows[0].state != plugins.ResumeRefused || rows[0].host != "" || rows[0].spawned ||
		!strings.Contains(rows[0].detail, "it runs here") {
		t.Fatalf("mail_resumes: %+v", rows)
	}
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d chief turns; want 0, 1", len(rs), f.turns.count())
	}
}

// TestAResumeTheHostMayHaveStartedStillCounts: no answer in time (or the host
// dropped) is NOT "started nothing" — the window may be up — so the
// reservation is kept and counts toward both limits; only a refusal the host
// itself answered releases it.
func TestAResumeTheHostMayHaveStartedStillCounts(t *testing.T) {
	for name, err := range map[string]error{
		"no answer in time":     mirror.ErrResumeTimeout,
		"the host disconnected": mirror.ErrHostDisconnected,
	} {
		t.Run(name, func(t *testing.T) {
			f := newResumeFixture(t)
			f.rm.setR(func(m *resumeMirror) { m.refuse = err })
			m := f.reply(t, "resume-unknown-"+strings.ReplaceAll(name, " ", "-"), resumeSender, true)
			rows := f.resumeRows(t, m)
			if len(rows) != 1 || rows[0].state != plugins.ResumeRefused || rows[0].host != "tower" || !rows[0].spawned {
				t.Fatalf("mail_resumes: %+v; want refused, still reserved on tower", rows)
			}
			if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
				t.Fatalf("%d routes, %d chief turns; want 0, 1", len(rs), f.turns.count())
			}
		})
	}
}

// TestAResumedWindowThatNeverComesUpFallsBackToTheChief: the bounded wait.
func TestAResumedWindowThatNeverComesUpFallsBackToTheChief(t *testing.T) {
	f := newResumeFixture(t)
	f.rm.setR(func(m *resumeMirror) { m.appear = false })
	f.srv.mailResumeWait = 200 * time.Millisecond
	m := f.reply(t, "resume-timeout-1", resumeSender, true)
	rows := f.resumeRows(t, m)
	if len(rows) != 1 || rows[0].state != plugins.ResumeTimedOut || rows[0].host != "tower" || rows[0].window != "@9" {
		t.Fatalf("mail_resumes: %+v", rows)
	}
	if rs := f.routesOf(t, m); len(rs) != 0 || f.turns.count() != 1 {
		t.Fatalf("%d routes, %d chief turns; want 0, 1", len(rs), f.turns.count())
	}
}

// TestAMessageResumesASessionAtMostOnce: dispatched again, the same message
// finds its durable row and asks for no second resume.
func TestAMessageResumesASessionAtMostOnce(t *testing.T) {
	f := newResumeFixture(t)
	f.rm.setR(func(m *resumeMirror) { m.appear = false })
	f.srv.mailResumeWait = 100 * time.Millisecond
	m := f.reply(t, "resume-once-1", resumeSender, true)
	f.dispatch(t, m)
	if got := f.rm.spawned(); len(got) != 1 {
		t.Fatalf("spawned %q, want exactly one", got)
	}
	if rows := f.resumeRows(t, m); len(rows) != 1 {
		t.Fatalf("mail_resumes: %+v", rows)
	}
}

// TestTheResumeRateLimitsHold: per session (MailResumePerSessionPerHour) and
// per host (MailResumePerHostPerHour), counted from the durable rows.
func TestTheResumeRateLimitsHold(t *testing.T) {
	t.Run("per session", func(t *testing.T) {
		f := newResumeFixture(t)
		f.rm.setR(func(m *resumeMirror) { m.appear = false })
		f.srv.mailResumeWait = 50 * time.Millisecond
		for i := 0; i < MailResumePerSessionPerHour+1; i++ {
			f.reply(t, "resume-rate-s-"+strconv.Itoa(i), resumeSender, true)
		}
		if got := len(f.rm.spawned()); got != MailResumePerSessionPerHour {
			t.Fatalf("%d resumes, want %d", got, MailResumePerSessionPerHour)
		}
		if n := f.turns.count(); n != MailResumePerSessionPerHour+1 {
			t.Fatalf("%d chief turns, want every message's", n)
		}
	})
	t.Run("per host", func(t *testing.T) {
		f := newResumeFixture(t)
		for i := 0; i < MailResumePerHostPerHour; i++ {
			dbtest.OwnerExec(t, dbtest.DSN(t), `INSERT INTO mail_resumes (owner_id, plugin_message_id, claude_session, sender, via, host, spawned_at, state)
				VALUES ($1, $2, $3, 'peer-desk/other', 'thread', 'tower', now() - interval '10 minutes', 'timed_out')`,
				f.owner, 900000+i, "5e55a1d0-0000-4000-8000-00000000d0"+strconv.Itoa(10+i))
		}
		m := f.reply(t, "resume-rate-h-1", resumeSender, true)
		if got := f.rm.spawned(); len(got) != 0 {
			t.Fatalf("a resume was asked of a host over its limit: %q", got)
		}
		if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0].state != plugins.ResumeRefused || f.turns.count() != 1 {
			t.Fatalf("mail_resumes %+v, %d chief turns", rows, f.turns.count())
		}
	})
}

// TestAThreadResumeAsksEachHostUntilOneHoldsTheTranscript: with no host
// recorded, every online host that offers resumes is asked in order; a
// not_here moves on, and the host that started the window is the one recorded.
func TestAThreadResumeAsksEachHostUntilOneHoldsTheTranscript(t *testing.T) {
	f := newResumeFixture(t)
	f.rm.setR(func(m *resumeMirror) { m.attic = true })
	m := f.reply(t, "resume-hosts-1", resumeSender, true)
	if got := f.rm.spawned(); len(got) != 2 || got[0] != "attic "+routeSID || got[1] != "tower "+routeSID {
		t.Fatalf("spawned %q, want attic then tower", got)
	}
	if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0].state != plugins.ResumeDelivered || rows[0].host != "tower" {
		t.Fatalf("mail_resumes: %+v", rows)
	}
}

// TestAReviewForAnEndedAuthorResumesItOnlyOnItsRecordedHost: a pull-request
// review resumes its author on the host its hook recorded — and on no other
// host when that one cannot (the author block then reaches the chief).
func TestAReviewForAnEndedAuthorResumesItOnlyOnItsRecordedHost(t *testing.T) {
	t.Run("recorded on tower", func(t *testing.T) {
		f := newResumeFixture(t)
		f.authored(t, f.asOwner, routeSID, prCreated())
		m := f.review(t, "resume-pr-1", prSender, true, reviewBody(fullFields()))
		if got := f.rm.spawned(); len(got) != 1 || got[0] != "tower "+routeSID {
			t.Fatalf("spawned %q", got)
		}
		if rs := f.routesOf(t, m); len(rs) != 1 || rs[0].TargetKey != routeSID || f.turns.count() != 0 {
			t.Fatalf("routes %+v, %d chief turns", rs, f.turns.count())
		}
		if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0].state != plugins.ResumeDelivered {
			t.Fatalf("mail_resumes: %+v", rows)
		}
	})
	t.Run("recorded on a host that is not here", func(t *testing.T) {
		f := newResumeFixture(t)
		f.rm.setR(func(m *resumeMirror) { m.attic = true })
		if _, err := f.plugins.RecordPRSession(f.asOwner, routeSID, "laptop", prCreated()); err != nil {
			t.Fatal(err)
		}
		f.review(t, "resume-pr-2", prSender, true, reviewBody(fullFields()))
		if got := f.rm.spawned(); len(got) != 0 {
			t.Fatalf("a host the author was not recorded on was asked: %q", got)
		}
		if turn := f.lastTurn(); f.turns.count() != 1 || !strings.Contains(turn, routeSID) {
			t.Fatalf("%d chief turns; the turn does not name the author: %q", f.turns.count(), turn)
		}
	})
}

// submitReply stores one threads-plugin reply on the bound thread WITHOUT handing
// it on (the caller dispatches it once its hooks know the message).
func (f *resumeFixture) submitReply(t *testing.T, external string) plugins.Message {
	t.Helper()
	m, created, err := f.plugins.Submit(f.asOwner, f.agentMail.ID, plugins.MessageIn{ExternalID: external, Sender: resumeSender,
		Subject: "re: the gizmo build", Body: "the gizmo build is green on attempt 3", SenderVerified: true, Thread: resumeThread})
	if err != nil || !created {
		t.Fatalf("submit: %v %v", created, err)
	}
	return m
}

// claimDrafts is the threads plugin's draft claim — its long poll, which
// starts a retry of the owner's QUEUED messages (retryQueuedPluginMessages) —
// waited for until that retry has finished.
func (f *resumeFixture) claimDrafts(t *testing.T) {
	t.Helper()
	w := f.call(t, "POST", "/plugin/v1/drafts/claim", strings.NewReader(`{"wait_seconds":0}`),
		map[string]string{"Authorization": "Bearer " + f.mailTok})
	if w.Code != 204 && w.Code != 200 {
		t.Errorf("draft claim: %d %s", w.Code, w.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, busy := f.srv.pluginRetrying.Load(f.owner); !busy {
			return
		}
		if time.Now().After(deadline) {
			t.Error("the claim's retry of queued messages did not finish")
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestAResumedSessionTakesTheRouteThoughAPluginClaimRetriesTheQueue is the
// sequence the live test ran: the resume is claimed, the window comes up, and
// BEFORE muster routes into it the threads plugin's long poll claims drafts —
// which retries the owner's queued messages, and the message being resumed for
// is one of them (it stays queued while the resume owns it). The resume must
// still route it into the resumed session: the retry leaves alone a message a
// resume holds, so the chief takes no turn and the row says delivered.
func TestAResumedSessionTakesTheRouteThoughAPluginClaimRetriesTheQueue(t *testing.T) {
	f := newResumeFixture(t)
	f.rm.setR(func(m *resumeMirror) { m.online = func() { f.claimDrafts(t) } })
	m := f.submitReply(t, "resume-claim-race-1")
	f.dispatch(t, m)
	if rs := f.routesOf(t, m); len(rs) != 1 || rs[0].State != plugins.RouteRouted || rs[0].TargetKey != routeSID {
		t.Fatalf("routes: %+v; want one, routed to the resumed session", rs)
	}
	if items := f.queued(t); len(items) != 1 || !strings.Contains(items[0].Body, "the gizmo build is green on attempt 3") {
		t.Fatalf("queued into the window: %+v", items)
	}
	if n := f.turns.count(); n != 0 {
		t.Fatalf("the chief took %d turn(s) on the message; want 0 (the resume owns it)", n)
	}
	if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0] != (resumeRow{state: plugins.ResumeDelivered, host: "tower", window: "@9", spawned: true}) {
		t.Fatalf("mail_resumes: %+v", rows)
	}
}

// TestAResumeWaitsThroughARefusedRouteUntilTheWindowTakesIt: the wait does not
// give up on the first refusal. Here the first attempts cannot be made (the
// owner has no chief to own the route for a moment), then can: the message is
// routed, and the row says delivered — not a timeout recorded after one try.
func TestAResumeWaitsThroughARefusedRouteUntilTheWindowTakesIt(t *testing.T) {
	f := newResumeFixture(t)
	sys := authz.System(context.Background())
	rename := func(display string) {
		if _, err := f.pool.Exec(sys, `UPDATE agents SET display_name = $2 WHERE id = $1`, f.chief.ID, display); err != nil {
			t.Error(err)
		}
	}
	rename("away")
	t.Cleanup(func() { rename(f.chief.DisplayName) })
	f.rm.setR(func(m *resumeMirror) {
		m.online = func() {
			go func() {
				time.Sleep(150 * time.Millisecond)
				rename(f.chief.DisplayName)
			}()
		}
	})
	m := f.submitReply(t, "resume-retry-1")
	f.dispatch(t, m)
	if rows := f.resumeRows(t, m); len(rows) != 1 || rows[0] != (resumeRow{state: plugins.ResumeDelivered, host: "tower", window: "@9", spawned: true}) {
		t.Fatalf("mail_resumes: %+v; want delivered after the refused attempts", rows)
	}
	if rs := f.routesOf(t, m); len(rs) != 1 || rs[0].State != plugins.RouteRouted || rs[0].TargetKey != routeSID {
		t.Fatalf("routes: %+v", rs)
	}
}

// TestARouteRefusedForGoodIsRecordedAsRefusedNotAsATimeout: a refusal no wait
// can change — another delivery already took the message — ends the wait at
// once and is recorded as what it is, never as "no window took the route
// within" the wait the resume did not spend.
func TestARouteRefusedForGoodIsRecordedAsRefusedNotAsATimeout(t *testing.T) {
	f := newResumeFixture(t)
	m := f.submitReply(t, "resume-taken-1")
	f.rm.setR(func(rm *resumeMirror) {
		rm.online = func() {
			// The narrow race the hold cannot close: a delivery that began before
			// the resume claimed the message (as BeginDelivery writes it).
			if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE plugin_messages SET status = 'delivering',
				agent_id = $2, attempts = attempts + 1, last_attempt_at = now() WHERE id = $1`, m.ID, f.chief.ID); err != nil {
				t.Error(err)
			}
		}
	})
	f.srv.mailResumeWait = 2 * time.Second
	start := time.Now()
	f.dispatch(t, m)
	rows := f.resumeRows(t, m)
	if len(rows) != 1 || rows[0].state != plugins.ResumeRefused || rows[0].window != "@9" ||
		!strings.Contains(rows[0].detail, RefusedMessageNotFound) {
		t.Fatalf("mail_resumes: %+v; want refused, naming %s", rows, RefusedMessageNotFound)
	}
	if took := time.Since(start); took >= f.srv.mailResumeWait {
		t.Fatalf("the resume waited %s for a refusal no wait could change", took)
	}
	if rs := f.routesOf(t, m); len(rs) != 0 {
		t.Fatalf("routes: %+v", rs)
	}
}
