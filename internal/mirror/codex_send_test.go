package mirror_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THE GATED SEND TO CODEX, SERVER HALF: opencode's rules (opencode_send_test.go)
// through the same code, in Codex's words, on Msg.CodexSend alone.

// cxSendHost is a host "h" with four Codex windows showing cxThread: @1 verified
// and idle, @2 showing a newer conversation, @3 busy, @4 waiting. mod changes its
// hello.
func cxSendHost(t *testing.T, mod func(m *mirror.Msg)) (*rig, *rawHost) {
	t.Helper()
	w := func(id string, index int, bind, status string) mirror.Window {
		return mirror.Window{Session: "work", ID: id, Index: index, Active: index == 0, Runtime: "codex", AgentSession: cxThread,
			AgentBind: bind, Status: status, StatusSince: int64(111 + index)}
	}
	r := newRig(t)
	tok, _ := r.store.mint(t, 1, "h")
	m := winHello("h", true, w("@1", 0, "verified", "idle"), w("@2", 1, "title-other", "idle"), w("@3", 2, "verified", "busy"), w("@4", 3, "verified", "waiting"))
	m.StatusReport, m.PanePaste, m.CodexSend = true, true, true
	if mod != nil {
		mod(&m)
	}
	raw, err := r.rawConnect(t, tok, m)
	if err != nil {
		t.Fatal(err)
	}
	r.online(t, 1, "h", "work")
	return r, raw
}

func answerPaste(t *testing.T, raw *rawHost, m mirror.Msg) {
	go func() {
		eventually(t, "the paste", func() bool { return len(raw.of(mirror.TypePaste)) == 1 })
		m.Type, m.ID = mirror.TypePasted, raw.of(mirror.TypePaste)[0].ID
		raw.write(t, m)
	}()
}

// TestACodexSendNamesItsConversationAndStatusTime: the paste a host gets.
func TestACodexSendNamesItsConversationAndStatusTime(t *testing.T) {
	r, raw := cxSendHost(t, nil)
	if hv := r.svc.Hosts(asUser(1)); len(hv) != 1 || !hv[0].CodexSend || hv[0].OpenCodeSend {
		t.Fatalf("the host's sends: %+v", hv)
	}
	answerPaste(t, raw, mirror.Msg{})
	ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
	defer cancel()
	if err := r.svc.PasteWindow(ctx, "h", "work", "@1", "hello", mirror.PasteClaude, mirror.ShownSession(cxThread)); err != nil {
		t.Fatal(err)
	}
	if m := raw.of(mirror.TypePaste)[0]; m.Runtime != "codex" || m.Since != 111 || m.AgentSession != cxThread || m.AnyPane || m.Text != "hello" || m.Window != "@1" {
		t.Fatalf("the paste: %+v", m)
	}
}

// TestACodexSendIsRefusedBeforeTheHost: each of the hub's refusals, in Codex's
// words, with nothing sent to the host. A host that says nothing of Codex (an
// older one, or one opted in to opencode alone) is off.
func TestACodexSendIsRefusedBeforeTheHost(t *testing.T) {
	const off = "Not sent: replying to Codex from muster is not turned on for this computer. Type it in the terminal."
	for _, c := range []struct {
		name, window, shown string
		mod                 func(m *mirror.Msg)
		kind, words         string
	}{
		{"an older host", "@1", cxThread, func(m *mirror.Msg) { m.CodexSend, m.OpenCodeSend, m.OpenCodeAnswer = false, true, true }, "codex-off", off},
		{"a newer conversation shown", "@2", cxThread, nil, "codex-unbound",
			"Not sent: this Codex window seems to be showing a newer conversation than this one. Send its first message in the terminal; it then appears here."},
		{"written for another conversation", "@1", "01900000-0000-7000-8000-00000000000b", nil, "codex-moved",
			"Not sent: this Codex window shows another conversation now than the one this message was written for. To send it there, write it again while viewing the conversation shown now."},
		{"written for none", "@1", "", nil, "codex-moved",
			"Not sent: muster can't tell which Codex conversation this message was written for. Reload the page, then write it again."},
		{"busy", "@3", cxThread, nil, "", "Not sent: Codex is working. Queue it instead."},
		{"waiting", "@4", cxThread, nil, "", "Not sent: Codex is waiting for you (an approval or a question). Answer it in the terminal first."},
	} {
		t.Run(c.name, func(t *testing.T) {
			r, raw := cxSendHost(t, c.mod)
			ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
			defer cancel()
			err := r.svc.PasteWindow(ctx, "h", "work", c.window, "hello", mirror.PasteClaude, mirror.ShownSession(c.shown))
			var pr *mirror.PasteRefusedError
			var ni *mirror.GatedNotIdleError
			switch {
			case errors.As(err, &ni):
				if c.kind != "" || ni.Error() != c.words || ni.Refusal() != "codex-not-idle" {
					t.Fatalf("not idle: %q %q", ni.Refusal(), ni.Error())
				}
			case !errors.As(err, &pr) || pr.Why != c.words || mirror.PasteGuardRefusal(err) != c.kind:
				t.Fatalf("err = %v, want %q %q", err, c.kind, c.words)
			}
			time.Sleep(30 * time.Millisecond)
			if got := raw.of(mirror.TypePaste); len(got) != 0 {
				t.Fatalf("the host received %+v", got)
			}
		})
	}
}

// TestWhatACodexHostAnswers: a message handed over with no confirmation is
// UNCONFIRMED, never a refusal and never tried again; a host that finds the
// conversation busy has a queued message decided on again.
func TestWhatACodexHostAnswers(t *testing.T) {
	r, raw := cxSendHost(t, nil)
	ctx, cancel := context.WithTimeout(asUser(1), 5*time.Second)
	defer cancel()
	answerPaste(t, raw, mirror.Msg{Error: "why", Refusal: "codex-unconfirmed"})
	err := r.svc.PasteWindow(ctx, "h", "work", "@1", "hello", mirror.PasteClaude, mirror.ShownSession(cxThread))
	if !errors.Is(err, mirror.ErrPasteUnconfirmed) || mirror.PasteGuardRefusal(err) != "" {
		t.Fatalf("no confirmation: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(raw.of(mirror.TypePaste)); n != 1 {
		t.Fatalf("the host was sent %d pastes", n)
	}

	r, raw = cxSendHost(t, nil)
	st := r.svc.AgentState(ctx, "h", "work", "@1")
	answerPaste(t, raw, mirror.Msg{Error: "busy", Refusal: "codex-not-idle"})
	err = r.svc.PasteWindow(ctx, "h", "work", "@1", "hello", mirror.PasteClaude, mirror.ShownSession(cxThread),
		mirror.ExpectTurn(mirror.Turn{Since: st.Since, Pasted: st.Pasted}))
	if !errors.Is(err, mirror.ErrSuperseded) {
		t.Fatalf("a queued message the host found busy: %v", err)
	}
}

// TestThePageSaysWhatTheHubWouldRefuseForCodex: the composer's reading of the
// same rule, and the setting an admin is shown.
func TestThePageSaysWhatTheHubWouldRefuseForCodex(t *testing.T) {
	entry := func(h mirror.HostView, i int) mirror.SessionView { return h.Entries()[i] }
	r, _ := cxSendHost(t, nil)
	h := r.svc.Hosts(asUser(1))[0]
	if why := mirror.SendBlocked(h, entry(h, 0)); why != "" {
		t.Errorf("a window it sends to: %q", why)
	}
	if why := mirror.SendBlocked(h, entry(h, 1)); why != "Not sent: this Codex window seems to be showing a newer conversation than this one. Send its first message in the terminal; it then appears here." {
		t.Errorf("a newer conversation: %q", why)
	}
	r, _ = cxSendHost(t, func(m *mirror.Msg) { m.CodexSend = false })
	h = r.svc.Hosts(asUser(1))[0]
	if got := mirror.SendOffSetting(h, entry(h, 0)); got != "-interactive -codex-send" {
		t.Errorf("the setting: %q", got)
	}
}
