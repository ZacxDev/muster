package mirrorhost

import (
	"context"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// limitHost is a host whose listings are read one after another.
type limitHost struct {
	t *testing.T
	b *windowsBackend
	h *hostSide
}

func newLimitHost(t *testing.T) *limitHost {
	b := &windowsBackend{}
	return &limitHost{t, b, &hostSide{c: &Client{cfg: Config{Backend: b}, log: log.New(io.Discard, "", 0)},
		ctx: context.Background(), version: mirror.ProtocolVersion}}
}

// held is, for each window of ws listed now, whether the send queue holds it: the listing
// as muster keeps it, through the queue's own Decide.
func (l *limitHost) held(ws ...WindowInfo) map[string]bool {
	l.t.Helper()
	l.b.set(ws...)
	list, ok := l.h.read()
	if !ok {
		l.t.Fatal("the read failed")
	}
	now := time.Now()
	out := map[string]bool{}
	for _, w := range list.windows {
		st := sendqueue.AgentState{Idle: true, Since: 1, Observed: now.Add(-time.Hour), TurnError: w.TurnError}
		if w.Claude {
			st.HostLimit = list.hostLimit
		} else if w.AgentLimit > 0 {
			st.HostLimit = &list.agentLimits[w.AgentLimit-1].HostLimit
		}
		out[w.ID] = sendqueue.Decide(sendqueue.Head{}, st, now, time.Second).Held
	}
	return out
}

func (l *limitHost) want(what string, got, want map[string]bool) {
	l.t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		l.t.Errorf("%s: held %v, want %v", what, got, want)
	}
}

// lim is limitWindow with a limit that names no reset when resets is 0.
func lim(id, rt, scope string, hit, resets, replied int64) WindowInfo {
	w := limitWindow(id, rt, scope, hit, replied)
	if hit > 0 {
		w.Agent.TurnError.ResetsAt = resets
	}
	return w
}

// TestAnAnswerInTheAccountFreesTheWindowThatHitTheLimitToo: with a reset time or none, for
// Codex and opencode, and only an answer in its own scope, after the limit.
func TestAnAnswerInTheAccountFreesTheWindowThatHitTheLimitToo(t *testing.T) {
	now := time.Now().UnixMilli()
	for rt, scope := range map[string]string{"codex": "/h/one\x00codex", "opencode": "acme\x00m"} {
		for _, resets := range []int64{0, now + 3600_000} {
			l := newLimitHost(t)
			hit := lim("@1", rt, scope, now-5000, resets, 0)
			l.want(rt+", limited", l.held(hit, lim("@2", rt, scope, 0, 0, now-9000)), map[string]bool{"@1": true, "@2": true})
			l.want(rt+", another scope answers", l.held(hit, lim("@2", rt, scope+"x", 0, 0, now)), map[string]bool{"@1": true, "@2": false})
			l.want(rt+", its own answers", l.held(hit, lim("@2", rt, scope, 0, 0, now)), map[string]bool{"@1": false, "@2": false})
			l.want(rt+", the one that answered is gone", l.held(hit), map[string]bool{"@1": false})
		}
	}
}

// TestAClaudeAnswerFreesTheWindowThatHitTheLimitToo: docs/sending-and-step-up.md says it
// for all of the host's windows. How the turn ended stays on the wire, for the refused
// message.
func TestAClaudeAnswerFreesTheWindowThatHitTheLimitToo(t *testing.T) {
	dir := t.TempDir()
	win := func(id, body string) WindowInfo {
		p := filepath.Join(dir, id[1:]+".jsonl")
		must(t, os.WriteFile(p, []byte(body), 0o600))
		return WindowInfo{Session: "s", ID: id, Pane: "%1", PanePID: 1, Claude: &ClaudePane{Transcript: p, Status: mirror.StatusIdle, StatusSince: 1}}
	}
	l := newLimitHost(t)
	hit := win("@1", tePrompt(0, "q")+"\n"+teError(time.Second, "rate_limit", "You've hit your session limit", "")+"\n")
	l.want("limited", l.held(hit, win("@2", tePrompt(0, "q")+"\n"+teReply(0, "x")+"\n")), map[string]bool{"@1": true, "@2": true})
	l.want("answered since", l.held(hit, win("@2", tePrompt(0, "q")+"\n"+teReply(time.Minute, "x")+"\n")), map[string]bool{"@1": false, "@2": false})
	list, _ := l.h.read()
	if e := list.windows[0].TurnError; e == nil || !e.Rejected || e.Prompt == "" {
		t.Errorf("the refused prompt is no longer named: %+v", e)
	}
}

// TestALimitIsRememberedWhileItsWindowSaysNothingOfIt: while that window tries again, and
// while it is gone, until the reset; a limit with no reset stays as well.
func TestALimitIsRememberedWhileItsWindowSaysNothingOfIt(t *testing.T) {
	now := time.Now().UnixMilli()
	const scope = "/h/one\x00codex"
	for _, resets := range []int64{0, now + 3600_000} {
		l := newLimitHost(t)
		sibling := lim("@2", "codex", scope, 0, 0, now-9000)
		l.held(lim("@1", "codex", scope, now-5000, resets, 0), sibling)
		again := lim("@1", "codex", scope, 0, 0, 0)
		again.Agent.Status = mirror.StatusBusy
		l.want("the limited window tries again", l.held(again, sibling), map[string]bool{"@1": true, "@2": true})
		l.want("it is gone", l.held(sibling), map[string]bool{"@2": true})
		l.want("a later answer", l.held(lim("@2", "codex", scope, 0, 0, now)), map[string]bool{"@2": false})
	}
	l := newLimitHost(t)
	l.want("a limit whose reset has passed", l.held(lim("@1", "codex", scope, now-900_000, now-600_000, 0), lim("@2", "codex", scope, 0, 0, 1)), map[string]bool{"@1": false, "@2": false})
}

// TestTheLimitsRememberedAreBounded: in number, and in time for one with no reset.
func TestTheLimitsRememberedAreBounded(t *testing.T) {
	var b limitBook
	now := time.Now()
	for i := range 500 {
		b.attach([]WindowInfo{lim("@1", "codex", fmt.Sprintf("/h/%d\x00codex", i), now.UnixMilli(), now.UnixMilli()+3600_000, 0)}, now.Add(time.Duration(i)*time.Millisecond))
	}
	if n := len(b.scopes); n != 64 {
		t.Errorf("%d scopes remembered, want 64", n)
	}
	b = limitBook{}
	b.attach([]WindowInfo{lim("@1", "codex", "/h/one\x00codex", now.UnixMilli(), 0, 0)}, now)
	sibling := []WindowInfo{lim("@2", "codex", "/h/one\x00codex", 0, 0, 1)}
	if got := b.attach(sibling, now.Add(9*time.Minute)); len(got) != 1 {
		t.Errorf("after 9 minutes: %+v", got)
	}
	if got := b.attach(sibling, now.Add(11*time.Minute)); got != nil {
		t.Errorf("a limit with no reset that nobody reports is still held after 11 minutes: %+v", got)
	}
}

// TestAFreshCodexSessionsLimitHoldsItsHome: its report names an id and no windows, so
// which limit it was is not known: every session of that home is held, whatever limit
// they name, and none of another home.
func TestAFreshCodexSessionsLimitHoldsItsHome(t *testing.T) {
	const limit = `{"message":"x","codex_error_info":"usage_limit_exceeded"}`
	const windows = `{"limit_id":%q,"primary":{"used_percent":20,"window_minutes":300,"resets_at":1767229200}}`
	fresh := newCodexLog(t, cxRoot).start("t1").user("go").event(`{"type":"token_count","rate_limits":{"limit_id":"premium","primary":null,"secondary":null}}`).done("t1", limit)
	beside := func(l *codexLog, n int, id string) string {
		p := filepath.Join(filepath.Dir(l.path), fmt.Sprintf("rollout-2026-01-01T00-00-%02d-x.jsonl", n))
		o := &codexLog{t: t, path: p}
		must(t, os.WriteFile(p, nil, 0o644))
		o.add("session_meta", fmt.Sprintf(`{"id":"01900000-0000-7000-8000-0000000000e%d","cwd":"/work/a","thread_source":"user"}`, n)).
			start("s1").tokens(9, fmt.Sprintf(windows, id)).agent("hi").done("s1", "")
		return p
	}
	other := newCodexLog(t, cxSecond)
	win := func(id, path string) WindowInfo {
		ap := ResolveCodexPane(NewCodexSource(), "%1", 0, "", []string{path})
		return WindowInfo{Session: "s", ID: id, Pane: "%1", PanePID: 1, Agent: &ap}
	}
	// The siblings answered before the limit: their records are older.
	a, b, c := win("@2", beside(fresh, 2, "codex")), win("@3", beside(fresh, 3, "codex_other")), win("@4", beside(other, 4, "codex"))
	for _, w := range []WindowInfo{a, b, c} {
		w.Agent.ReplyAt = 1
	}
	newLimitHost(t).want("a fresh session's limit", newLimitHost(t).held(win("@1", fresh.path), a, b, c),
		map[string]bool{"@1": true, "@2": true, "@3": true, "@4": false})
}

// TestAFailedReadOfAnOpenCodeSessionReleasesNobody: whose limit counts for the session is
// as it was last known.
func TestAFailedReadOfAnOpenCodeSessionReleasesNobody(t *testing.T) {
	srv, src := ocServer(t, map[string]string{"ses_fixtureA": "One", "ses_fixtureB": "Two"})
	now := int(time.Now().UnixMilli())
	model := map[string]any{"id": "m", "providerID": "acme"}
	put := func(sid string, created int, more map[string]any) {
		srv.PutMessage(sid, ocUser("msg_u"+sid, created-1, "go"))
		m := map[string]any{"id": "msg_a" + sid, "type": "assistant", "model": model, "content": []any{}, "time": map[string]any{"created": created, "completed": created}}
		for k, v := range more {
			m[k] = v
		}
		srv.PutMessage(sid, m)
	}
	put("ses_fixtureA", now-5000, map[string]any{"finish": "error", "error": map[string]any{"type": "provider.quota", "retryAfterMs": 3600_000}})
	put("ses_fixtureB", now-9000, map[string]any{"finish": "stop"})
	_ = src.state()
	waitUntil(t, "the event stream", func() bool { s, _ := src.status("x"); return s != "" })
	list := func() []WindowInfo {
		a, b := ocWindowInfo(src, "OC | One"), ocWindowInfo(src, "OC | Two")
		b.ID = "@8"
		for _, w := range []*WindowInfo{&a, &b} {
			w.Agent.Status, w.Agent.StatusSince = mirror.StatusIdle, 1
		}
		return []WindowInfo{a, b}
	}
	l := newLimitHost(t)
	raw := list()
	fresh := func() []WindowInfo {
		out := append([]WindowInfo(nil), raw...)
		src.attachTurnErrors(out)
		return out
	}
	l.want("limited", l.held(fresh()...), map[string]bool{"@7": true, "@8": true})
	srv.Rotate("rotated-fixture-password")
	src.mu.Lock()
	src.changes["ses_fixtureA"]++
	src.changes["ses_fixtureB"]++
	src.mu.Unlock()
	for range 2 { // the failed read, and the wait before the next
		l.want("neither session could be read", l.held(fresh()...), map[string]bool{"@7": true, "@8": true})
	}
}
