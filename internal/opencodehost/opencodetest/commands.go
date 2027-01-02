package opencodetest

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// RUNNING A COMMAND: the fake's POST /api/session/{id}/command, shaped from
// upstream's source at v2.6.7 (packages/protocol/src/groups/session.ts and
// errors.ts), NOT captured from a real server: 204 with no body; 404
// CommandNotFoundError or SessionNotFoundError; 500 CommandExecutionError. As
// upstream, it takes no id and runs every post it gets, so a repeat runs
// twice. A run becomes a user message holding the expanded template, not what
// was typed.

// CommandRun is one command the fake ran.
type CommandRun struct {
	Session, Name, Text, Delivery string
}

// commandState is the fake's command runs and how it answers them.
type commandState struct {
	runs []CommandRun
	hang time.Duration
	fail bool
}

// CommandRuns is every command run, in order, a repeat included.
func (s *Server) CommandRuns() []CommandRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]CommandRun(nil), s.command.runs...)
}

// HangCommandAnswers makes every command run at once and answer only after d.
func (s *Server) HangCommandAnswers(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.command.hang = d
}

// FailCommandRuns makes every command start and answer 500 (on).
func (s *Server) FailCommandRuns(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.command.fail = on
}

// SetCommands replaces the commands the fake lists and runs: each a name and
// its description.
func (s *Server) SetCommands(cmds ...[2]string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commands = nil
	for _, c := range cmds {
		s.commands = append(s.commands, map[string]string{"name": c[0], "description": c[1]})
	}
}

func (s *Server) runCommand(w http.ResponseWriter, r *http.Request, sid string) {
	var in struct {
		Name     *string `json:"name"`
		Text     *string `json:"text"`
		Delivery string  `json:"delivery"`
	}
	b, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if json.Unmarshal(b, &in) != nil || in.Name == nil || in.Text == nil {
		http.Error(w, `{"_tag":"InvalidRequestError"}`, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	_, known := s.sessionKnownLocked(sid)
	listed := false
	for _, c := range s.commands {
		listed = listed || c["name"] == *in.Name
	}
	if known && listed {
		s.command.runs = append(s.command.runs, CommandRun{Session: sid, Name: *in.Name, Text: *in.Text, Delivery: in.Delivery})
	}
	n, hang, fail := len(s.command.runs), s.command.hang, s.command.fail
	s.mu.Unlock()
	switch {
	case !known:
		notFound(w, sid)
		return
	case !listed:
		commandError(w, http.StatusNotFound, "CommandNotFoundError", *in.Name, "Command not found: "+*in.Name)
		return
	case fail:
		commandError(w, http.StatusInternalServerError, "CommandExecutionError", *in.Name, "the fixture template failed")
		return
	}
	s.PutMessage(sid, map[string]any{"id": "msg_fixturecommand" + strconv.Itoa(n), "type": "user",
		"text": strings.TrimSpace("Template of " + *in.Name + ": " + *in.Text), "time": map[string]any{"created": s.now().UnixMilli()}})
	if hang > 0 {
		select {
		case <-time.After(hang):
		case <-r.Context().Done():
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func commandError(w http.ResponseWriter, code int, tag, name, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"_tag": tag, "command": name, "message": msg})
}
