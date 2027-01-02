package mirrorhost

import (
	"context"
	"fmt"
	"io"
	"log"
	"slices"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
)

// limitWindow is an idle window of runtime rt whose limits count in scope: under a limit
// recorded at hit (0: none), its newest answer at replied.
func limitWindow(id, rt, scope string, hit, replied int64) WindowInfo {
	ap := &AgentPane{Runtime: rt, Pane: "%1", Gen: "s" + id[1:], Status: mirror.StatusIdle, StatusSince: 1, LimitScope: scope, ReplyAt: replied}
	if hit > 0 {
		ap.TurnError = &mirror.TurnError{Kind: mirror.TurnErrorLimit, At: hit, ResetsAt: hit + 1000}
	}
	return WindowInfo{Session: "s", ID: id, Pane: "%1", PanePID: 1, Agent: ap}
}

// TestALimitHoldsItsOwnAccountsWindowsAndNoOthers, from the host's listing: each window
// of the account one was hit on names the newest limit; another account's, another
// limit's of the same account, another runtime's, a Claude Code window and one whose
// account is not known do not.
func TestALimitHoldsItsOwnAccountsWindowsAndNoOthers(t *testing.T) {
	t0 := time.Now().UnixMilli() - 1000 // a limit whose reset has passed holds nothing
	raw := []WindowInfo{
		limitWindow("@1", "codex", "/h/one\x00codex", t0+500, 0),
		limitWindow("@2", "codex", "/h/one\x00codex", 0, t0+400),
		limitWindow("@3", "codex", "/h/one\x00codex", t0+300, 0),
		limitWindow("@4", "codex", "/h/one\x00codex_other", 0, t0+400),
		limitWindow("@5", "codex", "/h/two\x00codex", 0, t0+400),
		limitWindow("@6", "codex", "", 0, 0),
		limitWindow("@7", "opencode", "/h/one\x00codex", 0, t0+400),
		limitWindow("@8", "opencode", "acme\x00m", t0+700, 0),
		limitWindow("@9", "opencode", "acme\x00m", 0, 0),
		{Session: "s", ID: "@10", Pane: "%1", PanePID: 1, Claude: &ClaudePane{Status: mirror.StatusIdle, StatusSince: 1, Gen: "c1"}},
	}
	h := &hostSide{c: &Client{cfg: Config{Backend: &windowsBackend{windows: raw}}, log: log.New(io.Discard, "", 0)},
		ctx: context.Background(), version: mirror.ProtocolVersion}
	l, ok := h.read()
	if !ok {
		t.Fatal("the read failed")
	}
	named := map[string]int{}
	for _, w := range l.windows {
		if w.AgentLimit != 0 {
			named[w.ID] = w.AgentLimit
		}
	}
	if want := map[string]int{"@1": 1, "@2": 1, "@3": 1, "@8": 2, "@9": 2}; fmt.Sprint(named) != fmt.Sprint(want) {
		t.Errorf("the windows held: %v, want %v", named, want)
	}
	want := []mirror.AgentLimit{{Runtime: "codex", HostLimit: mirror.HostLimit{At: t0 + 500, ResetsAt: t0 + 1500}}, {Runtime: "opencode", HostLimit: mirror.HostLimit{At: t0 + 700, ResetsAt: t0 + 1700}}}
	if m := l.msg(mirror.TypeSessions); !slices.Equal(m.AgentLimits, want) || m.HostLimit != nil {
		t.Errorf("the message carries %+v and Claude Code's %+v; want %+v and none", m.AgentLimits, m.HostLimit, want)
	}
	if raw[1].Agent.Limit != 0 {
		t.Error("the backend's own value was changed")
	}
	o := l
	o.agentLimits = nil
	if l.equal(o) {
		t.Error("a listing whose limits moved reads as the same one")
	}

	// Another window of the account answered after the limit: it has lifted.
	if got := new(limitBook).attach(append(raw[:1:1], limitWindow("@2", "codex", "/h/one\x00codex", 0, t0+501)), time.Now()); got != nil {
		t.Errorf("after a later answer: %+v", got)
	}
}

// TestACodexSessionSaysWhoseLimitCounts: the account is its Codex home, and the limit the
// one Codex reported the windows of; before that, the account alone.
func TestACodexSessionSaysWhoseLimitCounts(t *testing.T) {
	const file = "/h/one/sessions/2000/01/02/rollout-x.jsonl"
	st := codexhost.State{Limits: &codexhost.RateLimits{LimitID: "codex", Primary: &codexhost.LimitWindow{}}, Turns: []codexhost.Turn{
		{Outcome: "complete", Replied: true, EndedAt: 7}, {Outcome: "failed", EndedAt: 9, Error: &codexhost.TurnError{Limit: true}}, {}}}
	if got := codexLimitScope(file, st); got != "/h/one\x00codex" {
		t.Errorf("scope %q", got)
	}
	if got := codexReplyAt(st); got != 7 {
		t.Errorf("answered at %d, want 7", got)
	}
	for _, st := range []codexhost.State{{}, {Limits: &codexhost.RateLimits{LimitID: "premium"}}} {
		if got := codexLimitScope(file, st); got != "/h/one\x00" {
			t.Errorf("scope %q of a session Codex reported no limit's windows for", got)
		}
	}
}

// TestAnOpenCodeUsageLimitIsOneOfItsOwnTypes: with the wait the provider named as its
// reset and none when it named none. A passing "too many requests" is no usage limit.
func TestAnOpenCodeUsageLimitIsOneOfItsOwnTypes(t *testing.T) {
	const at = 1700000102345
	fail := func(e string) string {
		return fmt.Sprintf(`{"id":"msg_i1","type":"idle","outcome":"failed","error":%s,"time":{"created":%d}}`, e, at)
	}
	for _, c := range []struct {
		err  string
		want mirror.TurnError
	}{
		{`{"type":"provider.free-limit","status":429,"retryAfterMs":3600000}`, mirror.TurnError{Kind: "usage_limit", At: at, ResetsAt: at + 3600000, Quick: 1}},
		{`{"type":"provider.go-limit","retryAfterMs":120000}`, mirror.TurnError{Kind: "usage_limit", At: at, ResetsAt: at + 120000, Quick: 1}},
		{`{"type":"provider.budget-limit"}`, mirror.TurnError{Kind: "usage_limit", At: at, Quick: 1}},
		{`{"type":"provider.quota","message":"try again at 9 PM"}`, mirror.TurnError{Kind: "usage_limit", At: at, Quick: 1}},
		{`{"type":"provider.rate-limit","retryAfterMs":1000}`, mirror.TurnError{Kind: "provider_rate_limit", At: at, Quick: 1}},
	} {
		if got := openCodeTurnError(ocMsgs(t, teUser1, fail(c.err))); got == nil || *got != c.want {
			t.Errorf("%s: %+v, want %+v", c.err, got, c.want)
		}
	}

	msgs := ocMsgs(t, teUser1, `{"type":"assistant","finish":"stop","model":{"id":"m1","providerID":"acme"},"time":{"completed":40}}`,
		teUser2, `{"type":"assistant","finish":"error","error":{"type":"provider.quota"},"model":{"id":"m2","providerID":"acme"},"time":{"completed":90}}`)
	// 🔴 Another model's answer is not the limited one's.
	if scope, replied := openCodeLimitScope(msgs); scope != "acme\x00m2" || replied != 0 {
		t.Errorf("scope %q answered at %d, want acme's m2 and no answer", scope, replied)
	}
	msgs = append(ocMsgs(t, `{"type":"assistant","finish":"stop","model":{"id":"m2","providerID":"acme"},"time":{"completed":20}}`), msgs...)
	if scope, replied := openCodeLimitScope(msgs); scope != "acme\x00m2" || replied != 20 {
		t.Errorf("scope %q answered at %d, want acme's m2 at 20", scope, replied)
	}
	if scope, _ := openCodeLimitScope(append(msgs, ocMsgs(t, teUser2)...)); scope != "" {
		t.Errorf("scope %q of a turn that names no model", scope)
	}
}
