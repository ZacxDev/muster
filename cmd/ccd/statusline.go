package main

import (
	"encoding/json"
	"strings"
)

// THE CONTEXT WINDOW AND THE MODEL THE CLI ACTUALLY RUNS ON, from its status
// line.
//
// The image's settings register a status line command, `ccd hook StatusLine`
// (images/claude-code-agent/settings.json): the CLI runs it as it draws its
// prompt and after each update, with a JSON object on stdin that names the
// session (session_id), its context window (context_window.
// context_window_size) and its model (model.id). runHook forwards it here like
// any hook, prints nothing (an empty status line) and exits 0.
//
// 🔴 WHY THE WINDOW AND NOT THE MODEL NAME. The transcript's message.model is
// the API model id with no window in it: a session on a 1M window and one on
// 200k both write the same id. The status line's model.id does not tell them
// apart either (an alias without "[1m]" reported a 1M window).
// context_window_size is the CLI's own number — the window it compacts
// against — so it is what a turn's context fill is measured against
// (podagent.Usage.ContextWindow).
//
// The MODEL is reported beside it (podagent.Usage.Model) for a different
// reason: it is the only place muster learns which model a chief on Claude
// Code's DEFAULT runs on (an operator ask: the chief chat's header names its
// model). muster's own record of the session's model is what it was STARTED
// with, "" for the CLI's default; this is the CLI's reading.
//
// Both are keyed by the CLI session the status line names, never "this
// server's latest": a `claude` a tool call runs inside the primary reports to
// the same socket with no lane (proctree.go), and its window and model must not
// become the primary's.

// statusLineEvent is the part of the CLI's status line input ccd reads.
type statusLineEvent struct {
	SessionID     string `json:"session_id"`
	ContextWindow *struct {
		Size int64 `json:"context_window_size"`
	} `json:"context_window"`
	Model *struct {
		ID string `json:"id"`
	} `json:"model"`
}

// statusReading is what a session's status line last reported: its context
// window (0: none) and its model id ("": none).
type statusReading struct {
	window int64
	model  string
}

// maxStatusLineSessions bounds the readings one server remembers: a CLI has
// one session at a time, and every /clear or nested CLI adds one. Past it the
// map starts again (a turn whose session was dropped reports no window or
// model, the same as before the status line ever ran).
const maxStatusLineSessions = 32

// isStatusLine reports whether a hook event is the status line's.
func isStatusLine(event string) bool { return strings.EqualFold(event, "statusline") }

// noteStatusLine records the context window and the model a status line input
// names for its session. Anything unreadable or unnamed is ignored, and so is
// a window that is not positive or a blank model: none is better than a wrong
// one. A reading with neither leaves the session's last one as it was.
func (s *server) noteStatusLine(body []byte) {
	var ev statusLineEvent
	if err := json.Unmarshal(body, &ev); err != nil || ev.SessionID == "" {
		return
	}
	var r statusReading
	if ev.ContextWindow != nil && ev.ContextWindow.Size > 0 {
		r.window = ev.ContextWindow.Size
	}
	if ev.Model != nil {
		r.model = strings.TrimSpace(ev.Model.ID)
	}
	if r.window == 0 && r.model == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.readings[ev.SessionID]; !known && len(s.readings) >= maxStatusLineSessions {
		s.readings = nil
	}
	if s.readings == nil {
		s.readings = make(map[string]statusReading)
	}
	s.readings[ev.SessionID] = r
}

// statusOf is what the status line last reported for CLI session id: its
// context window (0 when none did) and its model ("" when none did).
func (s *server) statusOf(id string) (window int64, model string) {
	if id == "" {
		return 0, ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.readings[id]
	return r.window, r.model
}
