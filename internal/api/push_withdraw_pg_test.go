package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// laterRuns records clearRetry's deferred re-checks so a test runs them when
// it chooses.
type laterRuns struct {
	mu  sync.Mutex
	fns []func()
}

func (l *laterRuns) after(_ time.Duration, f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fns = append(l.fns, f)
}

func (l *laterRuns) runAll() {
	l.mu.Lock()
	fns := l.fns
	l.fns = nil
	l.mu.Unlock()
	for _, f := range fns {
		f()
	}
}

// withdrawalsOf counts the `resolved` pushes for tag each endpoint received.
func (f *attnFixture) withdrawalsOf(tag string, eps ...string) []int {
	f.srv.WaitForPushes()
	out := make([]int, len(eps))
	for i, e := range eps {
		for _, p := range f.pusher.to(e) {
			if p.Type == push.TypeResolved && p.Tag == tag {
				out[i]++
			}
		}
	}
	return out
}

// TestEverySettlePathWithdrawsTheNotificationFromEveryDevice, over a real
// Postgres and the real routes: an ask settled by each path — the Attention
// view's answer, a chat ask card's answer, a notification's button, the
// asking agent's attention_cancel, and the expiry sweep — is withdrawn
// (`resolved` under its own tag) from BOTH of the owner's devices, and only
// it: an open ask beside it is withdrawn from neither. Each withdrawal is sent
// again after one fan-out (the re-check) because the ask is still settled; the
// open one never is. A withdrawal is never muted — not by the owner's
// `resolved` toggle either.
func TestEverySettlePathWithdrawsTheNotificationFromEveryDevice(t *testing.T) {
	f := newAttnFixture(t)
	later := &laterRuns{}
	f.srv.clearRetry.after = later.after
	claim(t, f.pushStore, 1, ep("attn-operator-2")) // the owner's second device
	devices := []string{ep("attn-operator"), ep("attn-operator-2")}
	// The owner muted "Clear a task's notification when it leaves review".
	if err := f.pushStore.SetMuted(asUser(1), []string{push.EventResolved}); err != nil {
		t.Fatal(err)
	}
	bystander := f.ask(t, f.opTok, "Still open beside them?", "x", "y")

	post := func(path string, v url.Values, extra map[string]string) int {
		t.Helper()
		rd, ct := form(v)
		return f.call(t, http.MethodPost, path, rd, merge(merge(f.operator(), ct), extra)).Code
	}
	answerPath := func(id int64) string { return "/attention/asks/" + strconv.FormatInt(id, 10) + "/answer" }
	for _, c := range []struct {
		name   string
		settle func(id int64)
	}{
		{"the Attention view's answer", func(id int64) {
			if code := post(answerPath(id), url.Values{"option": {"x"}}, nil); code != http.StatusSeeOther {
				t.Fatalf("answer: %d", code)
			}
		}},
		{"a chat ask card's answer", func(id int64) {
			if code := post(answerPath(id), url.Values{"option": {"x"}}, map[string]string{asksCardHeader: "1"}); code != http.StatusOK {
				t.Fatalf("card answer: %d", code)
			}
		}},
		{"the notification's button", func(id int64) {
			if code, st := f.pushPress(t, id, "x", nil); code != http.StatusOK || st != pushAnswerAnswered {
				t.Fatalf("button: %d %q", code, st)
			}
		}},
		{"the agent's attention_cancel", func(id int64) {
			if text, isErr, rpc := f.tool(t, f.opTok, attentionCancelTool, map[string]any{"id": id}); rpc != nil || isErr {
				t.Fatalf("cancel: %v %s", rpc, text)
			}
		}},
		{"the expiry sweep", func(id int64) {
			if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil {
				t.Fatal(err)
			}
			f.srv.expireAsks(context.Background())
		}},
	} {
		id := f.ask(t, f.opTok, "Settle me: "+c.name+"?", "x", "y")
		tag := attentionTag(attentionAskKey(id))
		if got := f.withdrawalsOf(tag, devices...); got[0] != 0 || got[1] != 0 {
			t.Fatalf("%s: withdrawn before it was settled: %v", c.name, got)
		}
		c.settle(id)
		if got := f.withdrawalsOf(tag, devices...); got[0] != 1 || got[1] != 1 {
			t.Errorf("%s: withdrawals per device %v, want one on each", c.name, got)
		}
		later.runAll()
		if got := f.withdrawalsOf(tag, devices...); got[0] != 2 || got[1] != 2 {
			t.Errorf("%s: after the re-check, withdrawals per device %v, want the second on each", c.name, got)
		}
		if got := f.withdrawalsOf(attentionTag(attentionAskKey(bystander)), devices...); got[0] != 0 || got[1] != 0 {
			t.Fatalf("%s: the open ask beside it was withdrawn: %v", c.name, got)
		}
	}
	// Control: the ask the paths settled was pushed to both devices at all.
	if got := f.pusher.to(ep("attn-operator-2")); len(got) == 0 {
		t.Fatal("CONTROL: the second device received nothing")
	}

	// An ask that never had a notification (another owner's, who has no
	// device) settles without an error and sends the operator nothing.
	theirs := f.ask(t, f.workerTok, "No device for me?", "a")
	if text, isErr, rpc := f.tool(t, f.workerTok, attentionCancelTool, map[string]any{"id": theirs}); rpc != nil || isErr {
		t.Fatalf("cancel theirs: %v %s", rpc, text)
	}
	later.runAll()
	if got := f.withdrawalsOf(attentionTag(attentionAskKey(theirs)), devices...); got[0] != 0 || got[1] != 0 {
		t.Fatalf("another owner's withdrawal reached the operator: %v", got)
	}
}

// TestTheStaleTagSweepNamesOnlySettledItemsOfTheCaller: of the tags a
// worker shows, POST /api/push/stale-tags names the attention items that are
// no longer open — an answered ask, an expired one, one that is not there —
// and never an open ask, a waiting session's tag (which can wait again), any
// other family (one whose text reads as an ask's key included), or a
// malformed key.
func TestTheStaleTagSweepNamesOnlySettledItemsOfTheCaller(t *testing.T) {
	f := newAttnFixture(t)
	open := f.ask(t, f.opTok, "Open?", "a", "b")
	answered := f.ask(t, f.opTok, "Answered?", "a", "b")
	if code, _ := f.pushPress(t, answered, "a", nil); code != http.StatusOK {
		t.Fatal("answer")
	}
	expired := f.ask(t, f.opTok, "Expired?", "a")
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET created_at = now() - interval '2 hours', expires_at = now() - interval '1 minute' WHERE id = $1`, expired); err != nil {
		t.Fatal(err)
	}
	tag := func(id int64) string { return attentionTag(attentionAskKey(id)) }
	tags := []string{tag(open), tag(answered), tag(expired), "attention-ask-999999999", "attention-session-0011223344556677",
		"task-4-done", "attention-ask-01", "attention-ask-x",
		// Not an attention tag, though its rest names the answered ask.
		attentionAskKey(answered)}
	body, _ := json.Marshal(map[string]any{"tags": tags})
	w := f.call(t, http.MethodPost, pushStaleTagsPath, strings.NewReader(string(body)),
		map[string]string{"Cookie": sessionCookieFor(f.srv), "Origin": "http://example.com", "Sec-Fetch-Site": "same-origin", "Content-Type": "application/json"})
	var out struct{ Stale []string }
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("stale-tags: %d %s", w.Code, w.Body)
	}
	want := tag(answered) + "," + tag(expired) + ",attention-ask-999999999"
	if got := strings.Join(out.Stale, ","); got != want {
		t.Fatalf("stale: %q, want %q", got, want)
	}
	// A cross-site caller is refused.
	w = f.call(t, http.MethodPost, pushStaleTagsPath, strings.NewReader(string(body)),
		map[string]string{"Cookie": sessionCookieFor(f.srv), "Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site", "Content-Type": "application/json"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("cross-site stale-tags: %d", w.Code)
	}
}
