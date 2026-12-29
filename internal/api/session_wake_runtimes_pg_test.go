package api

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/redact"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// A LATE ANSWER REACHES AN OPENCODE OR CODEX SESSION (session_wake.go), through the
// send queue and its host's gated send: once, only while it is idle, only the
// conversation that asked, and only on a host that turned that send on.

var wakeRuntimes = []struct{ runtime, kind, sid string }{
	{"codex", "Codex", "01900000-0000-7000-8000-00000000000a"},
	{"opencode", "opencode", "ses_late"},
}

func newRuntimeWakeFixture(t *testing.T, runtime, sid string, sends bool) *wakeFixture {
	t.Helper()
	f := newWakeFixture(t)
	f.host.mu.Lock()
	f.host.runtime, f.host.sid, f.host.sends = runtime, sid, sends
	f.host.mu.Unlock()
	return f
}

func (f *wakeFixture) set(change func(m *wakeMirror)) {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	change(f.host)
}

func (f *wakeFixture) pasted() []wakePaste {
	f.host.mu.Lock()
	defer f.host.mu.Unlock()
	return append([]wakePaste(nil), f.host.pastes...)
}

func (f *wakeFixture) wakeCount(t *testing.T, ask int64) (n int) {
	t.Helper()
	if err := f.pool.QueryRow(f.srv.queuedPrincipal(context.Background(), f.owner), `SELECT count(*) FROM session_wakes WHERE ask_id = $1`, ask).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestALateAnswerReachesEveryRuntimeOnceWhenItIsIdle(t *testing.T) {
	for _, r := range wakeRuntimes {
		t.Run(r.kind, func(t *testing.T) {
			f := newRuntimeWakeFixture(t, r.runtime, r.sid, true)
			f.set(func(m *wakeMirror) { m.busy = true })
			a := f.ask(t, r.runtime+":"+r.sid, "Ship it tonight?")
			f.answer(t, a.ID, "Ship it")
			f.tick(t)
			if got := f.pasted(); len(got) != 0 {
				t.Fatalf("sent into a working session: %+v", got)
			}
			f.set(func(m *wakeMirror) { m.busy = false })
			f.tick(t)
			got := f.pasted()
			if len(got) != 1 || got[0].shown != r.sid || got[0].window != "@4" || !strings.Contains(got[0].text, "ask #"+strconv.FormatInt(a.ID, 10)) ||
				!strings.Contains(got[0].text, "  Ship it\n") {
				t.Fatalf("sent %+v, want the answer once, to %s", got, r.sid)
			}
			// Codex's host refuses a message that looks like it holds a secret, or
			// starts like a command.
			if redact.HasSecretValue(got[0].text) || strings.HasPrefix(got[0].text, "/") {
				t.Errorf("Codex's host would refuse it: %s", got[0].text)
			}
			if w := f.askWake(t, a.ID); w.State != sessionwake.Delivered {
				t.Errorf("the wake is %s (%s)", w.State, w.Detail)
			}
			for range 3 {
				f.sweep()
				f.tick(t)
			}
			if n := len(f.pasted()); n != 1 {
				t.Errorf("sent %d times", n)
			}
		})
	}
}

// TestALateAnswerNobodyConfirmedIsNeverSentAgain: neither runtime's session gets a
// second copy by itself; the person is told and can send it again.
func TestALateAnswerNobodyConfirmedIsNeverSentAgain(t *testing.T) {
	for _, r := range wakeRuntimes {
		t.Run(r.kind, func(t *testing.T) {
			f := newRuntimeWakeFixture(t, r.runtime, r.sid, true)
			f.set(func(m *wakeMirror) { m.unconfirmed = true })
			a := f.ask(t, r.runtime+":"+r.sid, "Ship it?")
			f.answer(t, a.ID, "Hold")
			for range 4 {
				f.tick(t)
				f.sweep()
			}
			if n := len(f.pasted()); n != 1 {
				t.Fatalf("sent %d times, want once", n)
			}
			w := f.askWake(t, a.ID)
			text, act := wakeDeliveryText(w, r.kind)
			if w.State != sessionwake.Unconfirmed || !strings.Contains(text, "May have been sent") || act.Label != "Retry delivery" {
				t.Errorf("%s: %q, %+v", w.State, text, act)
			}
		})
	}
}

// TestALateAnswerWaitsForTheConversationThatAsked: a window showing another
// conversation, or one its host cannot be sure of, gets nothing, and says why.
func TestALateAnswerWaitsForTheConversationThatAsked(t *testing.T) {
	f := newRuntimeWakeFixture(t, "codex", "01900000-0000-7000-8000-00000000000b", true)
	a := f.ask(t, "codex:01900000-0000-7000-8000-00000000000a", "Ship it?")
	f.answer(t, a.ID, "Hold")
	f.tick(t)
	if got := f.pasted(); len(got) != 0 {
		t.Fatalf("sent to another conversation: %+v", got)
	}
	if w := f.askWake(t, a.ID); w.State != sessionwake.Queued || w.Detail != "no window shows the session now" {
		t.Errorf("%s (%s)", w.State, w.Detail)
	}
}

// TestWithSendingOffALateAnswerStaysForAttentionWait: no wake is filed, nothing is
// sent now or once sending is on, attention_wait still returns the answer, and the
// person reads why.
func TestWithSendingOffALateAnswerStaysForAttentionWait(t *testing.T) {
	for _, r := range wakeRuntimes {
		t.Run(r.kind, func(t *testing.T) {
			f := newRuntimeWakeFixture(t, r.runtime, r.sid, false)
			a := f.ask(t, r.runtime+":"+r.sid, "Ship it?")
			a = f.answer(t, a.ID, "Hold")
			f.set(func(m *wakeMirror) { m.sends = true })
			f.sweep()
			f.tick(t)
			if n, got := f.wakeCount(t, a.ID), f.pasted(); n != 0 || len(got) != 0 {
				t.Fatalf("%d wake(s), sent %+v", n, got)
			}
			want := "Not sent to the session: sending messages to " + r.kind + " from muster is not turned on for its computer. It gets your answer when it next checks for it."
			if text, _ := answerDeliveryText(a, "the session", false); text != want {
				t.Errorf("the person reads %q\nwant %q", text, want)
			}
			c := toolCaller{asker: attention.Asker{MirrorHost: "tower", MirrorSession: r.runtime + ":" + r.sid}}
			if out := f.srv.toolAttentionWait(f.ownerCtx(), c, `{"id":`+strconv.FormatInt(a.ID, 10)+`}`); !strings.Contains(out, `"answer":"Hold"`) {
				t.Errorf("attention_wait: %s", out)
			}
		})
	}
}

// TestAnAnswerTheSessionReadItselfIsNotSentToo: attention_wait returned it while the
// line waited for the session to be idle.
func TestAnAnswerTheSessionReadItselfIsNotSentToo(t *testing.T) {
	r := wakeRuntimes[0]
	f := newRuntimeWakeFixture(t, r.runtime, r.sid, true)
	f.set(func(m *wakeMirror) { m.busy = true })
	a := f.ask(t, r.runtime+":"+r.sid, "Ship it?")
	f.answer(t, a.ID, "Hold")
	c := toolCaller{asker: attention.Asker{MirrorHost: "tower", MirrorSession: r.runtime + ":" + r.sid}}
	if out := f.srv.toolAttentionWait(f.ownerCtx(), c, `{"id":`+strconv.FormatInt(a.ID, 10)+`}`); !strings.Contains(out, `"answer":"Hold"`) {
		t.Fatalf("attention_wait: %s", out)
	}
	f.set(func(m *wakeMirror) { m.busy = false; m.since = time.Now().Add(-time.Hour).UnixMilli() })
	f.sweep()
	f.tick(t)
	if got := f.pasted(); len(got) != 0 {
		t.Fatalf("sent as well: %+v", got)
	}
}

// TestEveryRuntimeMusterWakesIsOneItSendsTo: Wakes needs a send that reaches the
// runtime's windows.
func TestEveryRuntimeMusterWakesIsOneItSendsTo(t *testing.T) {
	for _, r := range mirror.Runtimes() {
		if r.Wakes && !r.Caps.Send {
			t.Errorf("%s is woken and never sent to", r.Name)
		}
		if !r.Wakes {
			t.Errorf("%s is not woken: say here why", r.Name)
		}
	}
}
