package api

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// chatStreamHTMLEvery is how often, at most, the chat socket re-renders a
// streamed reply's text as HTML (wsChatStream): production's interval.
//
// 🔴 A CONSTANT, AND EACH STREAM CARRIES ITS OWN INTERVAL. It used to be a
// package variable a test reassigned, and the chat socket reads it at every
// turn's start (wsStreamEmit) — on the socket's handler goroutine, which
// nothing joins when its test ends (a hijacked connection outlives
// httptest.Server.Close). A socket left over from one test then read it with
// no happens-before edge to the next test's write: `go test -race` reported
// it. A test now sets its Server's chatHTMLEvery before the socket opens, or
// passes the interval to newWSChatStream.
const chatStreamHTMLEvery = 100 * time.Millisecond

// chatStreamEvery is the interval this server's chat streams render at:
// chatHTMLEvery when set (a test), else chatStreamHTMLEvery.
func (s *Server) chatStreamEvery() time.Duration {
	if s.chatHTMLEvery > 0 {
		return s.chatHTMLEvery
	}
	return chatStreamHTMLEvery
}

// wsChatStream is the server→browser half of one chat turn on the
// /agents/{name} socket: each agents.StreamEvent as the WS JSON message
// agentChatScript consumes.
//
// 🔴 THE REPLY'S MARKDOWN IS RENDERED HERE, BY THE SERVER'S ONE RENDERER. A
// "delta" carries its own text ("content") and, when rendered, "html": the
// WHOLE text of the reply's current bubble so far through ui.ChatMessageHTML
// — the function the stored transcript is drawn with. The page assigns it and
// keeps no markdown renderer of its own (agents_detail.go chatMessageBody says
// why there used to be two and why there is one).
//
// ⚡ RENDERED AT MOST ONCE PER INTERVAL (chatStreamHTMLEvery), NOT ON EVERY DELTA. "html" is
// the whole bubble, and a runtime streams roughly a token per delta, so html
// on every delta is quadratic in the reply's length on the wire (a 10 KB reply
// in ~2,500 deltas would send tens of megabytes). A delta inside the window
// carries only its text — the page shows it as plain text after the last html
// — and a timer renders what the window held when it ends, so a reply that
// pauses mid-stream is still drawn rendered within the window.
//
// A bubble ends where the page starts a new one: at a thinking, tool_call or
// tool_result event (agentChatScript sets its text bubble to null there). Its
// owed html is sent first, so the page's bubble is final before the next
// part; end does the same for the turn's last bubble, before "done"/"error".
//
// All writes go through mu, the timer's included, so the socket's messages
// keep their order.
type wsChatStream struct {
	write func(v any)
	every time.Duration
	// mentions links the reply's mentions as the stored transcript will
	// (ui.ChatStreamHTML); one per turn (lazy: it reads nothing until a
	// reply names something), nil for none.
	mentions *ui.MentionIndex

	mu    sync.Mutex
	text  strings.Builder // the current bubble's text
	sent  time.Time       // when its html was last sent
	html  string          // the html last sent
	owed  bool            // text arrived since then
	timer *time.Timer
}

// newWSChatStream is a stream writing through write that renders html at most
// once per every (0: on every delta).
func newWSChatStream(write func(v any), every time.Duration) *wsChatStream {
	return &wsChatStream{write: write, every: every}
}

// delta adds s to the current bubble.
func (w *wsChatStream) delta(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.text.WriteString(s)
	if wait := w.every - time.Since(w.sent); wait > 0 {
		w.write(map[string]any{"type": "delta", "content": s})
		w.owed = true
		if w.timer == nil {
			w.timer = time.AfterFunc(wait, w.flush)
		}
		return
	}
	w.sendHTMLLocked(s)
}

// sendHTMLLocked sends content with the bubble's whole text so far rendered.
func (w *wsChatStream) sendHTMLLocked(content string) {
	w.sendLocked(content, ui.ChatStreamHTML("assistant", w.text.String(), w.mentions))
}

// sendLocked sends content and html, the bubble's whole text rendered.
func (w *wsChatStream) sendLocked(content, html string) {
	w.write(map[string]any{"type": "delta", "content": content, "html": html})
	w.sent, w.html, w.owed = time.Now(), html, false
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// flush sends the bubble's owed html, if any (the timer's call).
func (w *wsChatStream) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.flushLocked()
}

func (w *wsChatStream) flushLocked() {
	if w.owed {
		w.sendHTMLLocked("")
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
}

// endBubbleLocked finishes the current bubble: its html as a FINISHED text
// (ui.ChatStreamEndHTML — its last line drawn as closed, so a session card
// alone on it becomes the block card it stayed a pill for while it streamed)
// when that is owed or differs from what was sent, then a fresh one.
func (w *wsChatStream) endBubbleLocked() {
	if w.text.Len() > 0 || w.owed {
		if html := ui.ChatStreamEndHTML("assistant", w.text.String(), w.mentions); w.owed || html != w.html {
			w.sendLocked("", html)
		}
	}
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	w.text.Reset()
	w.sent, w.html, w.owed = time.Time{}, "", false
}

// event writes a non-text message, ending the current bubble first when the
// page will start a new one after it.
func (w *wsChatStream) event(endsBubble bool, v any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if endsBubble {
		w.endBubbleLocked()
	} else {
		w.flushLocked()
	}
	w.write(v)
}

// end finishes the turn's last bubble; the caller writes "done" or "error"
// after it.
func (w *wsChatStream) end() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.endBubbleLocked()
}

// emit translates one StreamEvent.
func (w *wsChatStream) emit(ev agents.StreamEvent) {
	switch ev.Kind {
	case "text":
		w.delta(ev.Text)
	case "thinking":
		w.event(true, map[string]any{"type": "thinking", "content": ev.Text})
	case "tool_call":
		msg := map[string]any{"type": "tool_call", "id": ev.ToolID, "name": ev.ToolName, "args": ev.ToolArgs,
			"target": ui.ToolRowTarget(ev.ToolName, ev.ToolArgs, "", true)}
		// One of muster's own tools carries its label, read from the call's
		// arguments as the stored row reads it (ui.ToolRowLabel); any other
		// tool's message is as before.
		if l := ui.ToolRowLabel(ev.ToolName, ev.ToolArgs); l != "" {
			msg["label"] = l
		}
		w.event(true, msg)
	case "tool_result":
		w.event(true, map[string]any{"type": "tool_result", "id": ev.ToolID, "name": ev.ToolName, "ok": ev.ToolOK, "output": ev.ToolOutput})
	case "queued":
		// The message waits for the session's turn in flight (chat_busy.go):
		// the page says so in place of "working".
		w.event(false, map[string]any{"type": "queued", "content": ev.Text})
	case "accepted":
		// The runtime took a message that was queued: "working" again.
		w.event(false, map[string]any{"type": "accepted"})
	}
}

// wsSentEcho is the socket's answer to a message it read from the page: the
// message's html, drawn as its stored bubble will be, which replaces the
// plain text the page showed it with the moment it was sent. typer is the
// label the stored bubble carries (chatTypers: "You" in a team's shared chat,
// "" in a personal one), so the echo and the refetch draw the same bubble.
func wsSentEcho(text, typer string) map[string]any {
	return map[string]any{"type": "sent", "html": ui.TyperLabelHTML(typer) + ui.ChatMessageHTML("user", text)}
}

// wsWriter writes v to c as JSON, ignoring a failure (a closed socket: the
// turn runs on regardless, handleAgentWS).
func wsWriter(ctx context.Context, c *websocket.Conn) func(v any) {
	return func(v any) { _ = wsWriteJSON(ctx, c, v) }
}
