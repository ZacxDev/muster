package api

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/ui"
)

// AN OFFICER'S CHAT IS THE AGENT CHAT (its components, not a copy of them),
// through the real server and store: its composer carries every tool an
// agent's message box has, its Send is drawn in the conversation at once, and
// the person's message stays in the conversation from the moment the turn
// starts — the browser half is e2e/tests/officer-chat-ui.spec.ts.

// openTag is the opening tag of the element with id in page ("" if none).
func openTag(page, id string) string {
	i := strings.Index(page, `id="`+id+`"`)
	if i < 0 {
		return ""
	}
	start := strings.LastIndex(page[:i], "<")
	end := strings.Index(page[i:], ">")
	return page[start : i+end+1]
}

// TestTheOfficerChatHasTheAgentComposersTools: with dictation on, the Chat
// tab's composer draws THE microphone (ui's dictateControl, posting to
// /transcribe into its own box) and its script, THE paperclip (this world's
// server has uploads; the muted one is the browser spec's), and a fresh
// nonce per page; its form names the
// conversation a Send is drawn in, which is the log's own bubbles; the page
// loads the agent chat's long-reply clamp and the hook that settles a pending
// bubble when the log is re-read; and the conversation sits on the page, in
// no card. CONTROL: the same page with dictation off draws the muted mic and
// not the real one, so the mic above is the server's setting, not a constant.
//
// RED at origin/main 796e93729: no mic, no paperclip, no nonce, no named
// log, no clamp, and the conversation in an admin card.
func TestTheOfficerChatHasTheAgentComposersTools(t *testing.T) {
	gw := &laneChat{reply: func() (string, error) { return "ok", nil }}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw, transcriber: stubTranscriber{}, reachPublic: true})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	page := w.officerPage()
	chat := chatSection(page)
	for _, want := range []string{
		`id="mv-dictate"`, `data-dictate="` + ui.TranscribePath + `"`, `data-dictate-input="mv-input"`, `id="mv-dictate-wave"`,
		`window.__musterDictate`,
		`id="mv-attach"`, `data-upload="` + ui.UploadPath + `"`,
		`data-compose-log="` + officerChatMessagesID + `"`, `id="` + officerChatMessagesID + `"`,
		`window.muClamp`, `musterPendingSends.redrawn()`,
	} {
		if !strings.Contains(chat, want) {
			t.Errorf("the Chat tab lacks %q", want)
		}
	}
	nonce := regexp.MustCompile(`id="mv-nonce" type="hidden" name="nonce" value="([0-9a-f]{32})"`).FindStringSubmatch(chat)
	if nonce == nil {
		t.Fatalf("the Chat tab's composer carries no nonce:\n%.3000s", chat)
	}
	if again := regexp.MustCompile(`id="mv-nonce" type="hidden" name="nonce" value="([0-9a-f]{32})"`).FindStringSubmatch(chatSection(w.officerPage())); again == nil || again[1] == nonce[1] {
		t.Errorf("two loads of the page share the nonce %q: one message per nonce", nonce[1])
	}
	// The pending bubble's log is the conversation's own column, inside the
	// re-read log (so a re-read swaps it and the hook re-draws the bubble).
	if i, j := strings.Index(chat, `id="`+officerChatLogID+`"`), strings.Index(chat, `id="`+officerChatMessagesID+`"`); i < 0 || j < i {
		t.Errorf("the conversation (%d) is not inside the re-read log (%d)", j, i)
	}
	if sec := openTag(page, officerChatSectionID); sec == "" || strings.Contains(sec, adminCard) {
		t.Errorf("the conversation is drawn in a card: %s", sec)
	}

	// CONTROL: dictation off — the muted mic, never the real one.
	w2 := newOutboundWorldWith(t, true, outboundFixture{gateway: &laneChat{}})
	off := chatSection(w2.officerPage())
	if !strings.Contains(off, `id="mv-dictate-off"`) || strings.Contains(off, `id="mv-dictate"`) {
		t.Errorf("with dictation off the Chat tab draws the real mic, or no muted one:\n%.3000s", off)
	}
	// The same server's uploads, its officer's instances egress-locked (the
	// zero value: Kubernetes pods): the muted paperclip saying why, never the
	// live one — the officer could not fetch the file's link.
	// RED at ff801cc72: the live paperclip, posting to /uploads.
	if strings.Contains(off, `data-upload="`+ui.UploadPath+`"`) || !strings.Contains(openTag(off, "mv-attach-off"), `data-attach-unreachable`) {
		t.Errorf("an egress-locked officer's Chat tab draws the live paperclip, or not the muted one saying why:\n%.3000s", off)
	}
}

// TestASentMessageStaysInTheOfficerChatWhileItsTurnRuns: a message sent to
// the officer is in the conversation — the standard log's user bubble, once
// — while its turn is still running (the lane stores the person's message
// only after the officer answered: officerChatLanes.Turn), and still once
// after the lane stored it (withTurnShown's dedupe), its reply under it.
//
// RED at origin/main 796e93729: while the turn ran the log drew no bubble of
// the message at all ("Answering…" under the earlier conversation only).
func TestASentMessageStaysInTheOfficerChatWhileItsTurnRuns(t *testing.T) {
	release, entered := make(chan struct{}), make(chan struct{}, 1)
	gw := &laneChat{reply: func() (string, error) {
		entered <- struct{}{}
		<-release
		return "Nothing waits on you.", nil
	}}
	w := newOutboundWorldWith(t, true, outboundFixture{gateway: gw})
	wipeCards(t)
	t.Cleanup(func() { wipeCards(t) })
	released := false
	t.Cleanup(func() {
		if !released {
			close(release)
			w.srv.WaitForOfficerChats()
		}
	})
	const msg = "Is the launch post ready for me to approve?"
	userBubbles := func(log string) int {
		return len(regexp.MustCompile(`data-bubble="user"[^>]*>(?:<[^>]+>)*`+regexp.QuoteMeta(msg)).FindAllString(log, -1))
	}
	if rec := w.post(tChatPath, url.Values{"text": {msg}}); rec.Code != 303 {
		t.Fatalf("send: %d", rec.Code)
	}
	// The turn is running (the lane holds it): it has reached the gateway,
	// so "running" is the server's state, not a guess. The timeout is only a
	// failure backstop.
	select {
	case <-entered:
	case <-time.After(30 * time.Second):
		t.Fatal("the turn never reached the lane")
	}
	running := w.chatLog()
	if n := userBubbles(running); n != 1 {
		t.Fatalf("while its turn runs the log draws the message %d times; want once:\n%.4000s", n, running)
	}
	if !strings.Contains(running, "data-chat-working") {
		t.Errorf("the running turn's log does not say it is answering:\n%.2000s", running)
	}
	close(release)
	released = true
	w.srv.WaitForOfficerChats()
	done := w.chatLog()
	if n := userBubbles(done); n != 1 || !strings.Contains(done, "Nothing waits on you.") {
		t.Fatalf("once stored, the log draws the message %d times (want once) or lacks the reply:\n%.4000s", n, done)
	}
	if i, j := strings.Index(done, msg), strings.Index(done, "Nothing waits on you."); i > j {
		t.Errorf("the reply is drawn before the message it answers")
	}
}
