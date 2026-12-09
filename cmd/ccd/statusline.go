package main

import (
	"encoding/json"
	"strings"
)

// THE CONTEXT WINDOW THE CLI ACTUALLY RUNS ON, from its status line.
//
// The image's settings register a status line command, `ccd hook StatusLine`
// (images/claude-code-agent/settings.json): the CLI runs it as it draws its
// prompt and after each update, with a JSON object on stdin that names the
// session (session_id) and its context window (context_window.
// context_window_size). runHook forwards it here like any hook, prints nothing
// (an empty status line) and exits 0.
//
// 🔴 WHY THIS AND NOT THE MODEL NAME. The transcript's message.model is the
// API model id with no window in it: a session on a 1M window and one on 200k
// both write the same id. The status line's model.id does not tell them apart
// either (an alias without "[1m]" reported a 1M window). context_window_size is
// the CLI's own number — the window it compacts against — so it is what a
// turn's context fill is measured against (podagent.Usage.ContextWindow).
//
// It is keyed by the CLI session the status line names, never "this server's
// latest": a `claude` a tool call runs inside the primary reports to the same
// socket with no lane (proctree.go), and its window must not become the
// primary's.

// statusLineEvent is the part of the CLI's status line input ccd reads.
type statusLineEvent struct {
	SessionID     string `json:"session_id"`
	ContextWindow *struct {
		Size int64 `json:"context_window_size"`
	} `json:"context_window"`
}

// maxStatusLineSessions bounds the windows one server remembers: a CLI has
// one session at a time, and every /clear or nested CLI adds one. Past it the
// map starts again (a turn whose session was dropped reports no window, the
// same as before the status line ever ran).
const maxStatusLineSessions = 32

// isStatusLine reports whether a hook event is the status line's.
func isStatusLine(event string) bool { return strings.EqualFold(event, "statusline") }

// noteStatusLine records the context window a status line input names for its
// session. Anything unreadable, unnamed or not positive is ignored: no window
// is better than a wrong one.
func (s *server) noteStatusLine(body []byte) {
	var ev statusLineEvent
	if err := json.Unmarshal(body, &ev); err != nil || ev.SessionID == "" || ev.ContextWindow == nil || ev.ContextWindow.Size <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, known := s.windows[ev.SessionID]; !known && len(s.windows) >= maxStatusLineSessions {
		s.windows = nil
	}
	if s.windows == nil {
		s.windows = make(map[string]int64)
	}
	s.windows[ev.SessionID] = ev.ContextWindow.Size
}

// contextWindowOf is the context window the status line last reported for CLI
// session id, 0 when none did.
func (s *server) contextWindowOf(id string) int64 {
	if id == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.windows[id]
}
