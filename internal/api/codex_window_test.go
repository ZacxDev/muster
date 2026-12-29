package api

import (
	"fmt"
	"html"
	"io"
	"log"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestCodexIsNotSpokenOfAsClaudeCode: the card that ends a Codex session says
// its window is closed, never that /exit is typed into Claude Code (the
// control); and a Codex window is linked to its rendered view once its session
// is known, else to its terminal.
func TestCodexIsNotSpokenOfAsClaudeCode(t *testing.T) {
	const closed = "muster closes its window at once (codex is not asked to exit: muster types nothing into it)"
	if got := endSessionHow("codex"); got != closed {
		t.Errorf("ending a Codex session: %q, want %q", got, closed)
	}
	if got := endSessionHow("claude"); got == closed || got == "" {
		t.Errorf("control: ending a Claude Code session: %q", got)
	}
	ref := mirrorRef(mirror.SessionView{Host: "ws", Session: "work", Window: "@3"})
	for session, want := range map[string]string{codexThread: ref.ViewPath(), "": ref.TerminalPath()} {
		got := fleetSessionHref(fleetSubject{kind: "mirror", view: mirror.SessionView{Host: "ws", Session: "work", Window: "@3",
			Runtime: "codex", AgentSession: session}})
		if got != want {
			t.Errorf("session %q: linked to %q, want %q", session, got, want)
		}
	}
}

const codexThread = "01900000-0000-7000-8000-00000000000a"

// TestAWaitingCodexWindowIsAnAttentionItem: a Codex window waiting on an
// approval is one waiting session, under its own key, with the command and why
// on the page and the tool's name alone in the push; it offers no answer. One
// whose host says nothing of what it waits on, or cannot name its session, is
// still listed; a busy one is not.
func TestAWaitingCodexWindowIsAnAttentionItem(t *testing.T) {
	w := func(id, session, status string, p *mirror.Pending) mirror.Window {
		return mirror.Window{Session: "main", ID: id, Runtime: "codex", AgentSession: session, Status: status, StatusSince: 1792000002222, Pending: p}
	}
	ws := []mirror.Window{
		w("@1", codexThread, "waiting", &mirror.Pending{Summary: "Command: npm publish", Tool: "Command", Last: "It needs the network."}),
		w("@2", "", "waiting", nil),
		w("@3", codexThread, "busy", nil),
	}
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Mirror: &fakeMirror{online: true, interactive: true, statusReport: true, windows: ws}})
	by := itemsByWindow(s.waitingSessions(attentionUser()))
	if len(by) != 2 {
		t.Fatalf("%d items, want the two waiting windows: %+v", len(by), by)
	}
	it := by["@1"]
	if it.Kind != "session" || it.Text != "Command: npm publish" || it.Detail != "It needs the network." || it.subject.Key != "codex:"+codexThread ||
		it.openCode != nil || len(it.Options) != 0 || it.Since.UnixMilli() != 1792000002222 {
		t.Fatalf("the item: %+v", it)
	}
	if n := attentionNotification(it, false); n.Body != "Waiting: Command · "+it.Source || strings.Contains(n.Title+n.Body, "publish") {
		t.Fatalf("its notification: %+v", n)
	}
	if it := by["@2"]; it.Text != "Waiting on you: a permission prompt or a question in the session." || it.subject.Key != "" {
		t.Fatalf("a window with no session: %+v", it)
	}
}

// TestACodexWindowIsJudgedLikeAnOpenCodeOne: its stop opens an episode under its
// own key, and where its host does not send to it it is noticed, never nudged; one
// that names no session is not judged.
func TestACodexWindowIsJudgedLikeAnOpenCodeOne(t *testing.T) {
	key, runtime := stateWindowKey(mirror.Window{Session: "s", ID: "@1", Runtime: "codex", AgentSession: codexThread})
	if key != "codex:"+codexThread || runtime != "codex" {
		t.Errorf("judged as %q %q", key, runtime)
	}
	if key, _ := stateWindowKey(mirror.Window{Session: "s", ID: "@1", Runtime: "codex"}); key != "" {
		t.Errorf("a window with no session is judged as %q", key)
	}
	c := nudgeCandidate{}
	c.Kind, c.Runtime = "mirror", runtime
	if viewOnly(c) {
		t.Error("a Codex window its host sends to is only noticed")
	}
	if c.noSend = "Not sent: no."; !viewOnly(c) {
		t.Error("a Codex window its host does not send to could be nudged")
	}
}

// codexSendWindows: @1 a verified Codex window, @2 one showing a newer
// conversation; both idle.
func codexSendWindows() []mirror.Window {
	w := func(id string, bind string) mirror.Window {
		return mirror.Window{Session: "main", ID: id, Active: id == "@1", Command: "codex", Runtime: "codex", AgentSession: codexThread,
			AgentBind: bind, Status: "idle", StatusSince: 7}
	}
	return []mirror.Window{w("@1", "verified"), w("@2", "title-other")}
}

// TestACodexComposer: enabled and naming Codex for a window its host sends to;
// else off with no queue, saying why. The queue is open for the same window
// alone.
func TestACodexComposer(t *testing.T) {
	const (
		off   = "Not sent: replying to Codex from muster is not turned on for this computer. Type it in the terminal."
		newer = "Not sent: this Codex window seems to be showing a newer conversation than this one. Send its first message in the terminal; it then appears here."
	)
	for _, c := range []struct {
		name, window string
		on           bool
		why          string
	}{
		{"sent to", "@1", true, ""},
		{"the host did not opt in", "@1", false, off},
		{"a newer conversation", "@2", true, newer},
	} {
		t.Run(c.name, func(t *testing.T) {
			// A host opted in to opencode alone is not opted in to Codex.
			fm := &fakeMirror{online: true, interactive: true, v2: &fakeMirrorV2{}, windows: codexSendWindows(), statusReport: true, openCodeSend: true, codexSend: c.on}
			s, ts := viewServer(t, fm)
			_, page := mirrorGet(t, s, ts, ui.MirrorRef{Host: "ws", Session: "main", Window: c.window}.ViewPath())
			disabled := disabledAttr.MatchString(composerTag(t, page))
			if c.why == "" {
				if disabled || !strings.Contains(page, "Message Codex…") || !strings.Contains(page, `value="`+codexThread+`"`) || strings.Contains(page, `id="mv-readonly"`) {
					t.Fatalf("disabled %v; want an open box naming Codex and the conversation it is for", disabled)
				}
			} else if !disabled || !strings.Contains(page, html.EscapeString(c.why)) || strings.Contains(page, ui.SendQueuePath) {
				t.Fatalf("disabled %v; want it off with no queue, saying %q", disabled, c.why)
			}
			h := mirror.HostView{Host: "ws", Online: true, StatusReport: true, Windows: fm.windows, Interactive: true, CodexSend: c.on}
			i := 0
			if c.window == "@2" {
				i = 1
			}
			if got := mirrorQueueOff(h, h.Entries()[i]); got != c.why {
				t.Errorf("its queue: %q, want %q", got, c.why)
			}
		})
	}
}

// TestACodexSendsRefusalReachesThePerson: each refusal in the host's own words,
// with script and without, and in the queue's row; one it could not confirm is
// "may have been sent" everywhere, offered as Send again and never "not sent".
func TestACodexSendsRefusalReachesThePerson(t *testing.T) {
	fm := &fakeMirror{online: true, interactive: true, v2: &fakeMirrorV2{}, windows: codexSendWindows(), statusReport: true, codexSend: true}
	s, ts := viewServer(t, fm)
	n := 0
	send := func(text string) (int, string, bool) {
		n++
		return postSendNonce(t, ts.URL, sessionCookieFor(s), url.Values{"host": {"ws"}, "session": {"main"}, "window": {"@1"}, "text": {text},
			"nonce": {fmt.Sprintf("nonce-0123456789abc%03d", n)}, ui.AgentSessionField: {codexThread}})
	}
	for kind, words := range map[string]string{
		"codex-off": mirror.PasteRefusedCodexOffText, "codex-unbound": mirror.PasteRefusedCodexNewerText, "codex-moved": mirror.PasteRefusedCodexMovedText,
		"codex-not-idle": mirror.PasteRefusedCodexBusyText, "codex-slash": mirror.PasteRefusedCodexSlashText, "codex-gone": mirror.PasteRefusedCodexGoneText,
		"codex-secret": mirror.PasteRefusedCodexSecretText, "codex-failed": mirror.PasteRefusedCodexFailedText,
	} {
		fm.v2.pasteErr = &mirror.PasteRefusedError{Why: words, Refusal: kind}
		if code, body, again := send("say " + kind); code != 409 || strings.TrimSpace(body) != words || again {
			t.Errorf("%s: %d %q again %v", kind, code, body, again)
		}
		assertPlainLine(t, kind, words)
		if got := noticeText(kind, ""); !strings.HasPrefix(got, "Not sent: ") {
			t.Errorf("%s without script: %q", kind, got)
		}
		if out := sendQueueFailure(fm.v2.pasteErr); out.Sent || out.MayHaveDelivered || out.Detail != words {
			t.Errorf("%s, queued: %+v", kind, out)
		}
	}
	fm.v2.pasteErr = fmt.Errorf("%s: %w", mirror.CodexNotYetText, mirror.ErrPasteUnconfirmed)
	code, body, again := send("yes")
	if code < 400 || !again || !strings.HasPrefix(body, "May have been sent: ") {
		t.Fatalf("unconfirmed: %d %q again %v", code, body, again)
	}
	if out := sendQueueFailure(fm.v2.pasteErr); out.Sent || !out.MayHaveDelivered || !strings.Contains(out.Detail, "Codex has the message in its own queue") {
		t.Fatalf("unconfirmed, queued: %+v", out)
	}
	_, pastes := fm.v2.snapshot()
	time.Sleep(50 * time.Millisecond)
	if _, now := fm.v2.snapshot(); len(now) != len(pastes) || len(now) != 9 {
		t.Fatalf("%d sends reached the host, then %d; want 9 and no retry", len(pastes), len(now))
	}
}
