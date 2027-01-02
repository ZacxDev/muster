package codexhost

import (
	"bytes"
	"errors"
	"io"
)

// Meta is what a session file says about itself in its first record.
type Meta struct {
	// ThreadID is the thread's id. A resumed thread has a second file with the
	// SAME id, and that file's name holds another id too: never read the name.
	ThreadID   string
	At         int64  // when it was created, Unix ms
	Cwd        string // where the session started
	CLIVersion string
	Originator string // "codex-tui", "codex_exec", …
	// Root: a person's own thread. Subagent: one another thread spawned. Both
	// are false for a source this does not know.
	Root     bool
	Subagent bool
	// ParentID is a subagent's parent thread; AgentName and AgentPath what the
	// parent calls it.
	ParentID  string
	AgentName string
	AgentPath string
	// HistoryStart is the ordinal of a subagent's first own record: the ones
	// before it are its parent's.
	HistoryStart int64
	// Base is set when the conversation began in another file, which this one
	// continues and does not repeat.
	Base *HistoryBase
}

// HistoryBase is where the earlier part of a continued conversation is.
type HistoryBase struct {
	ThreadID  string `json:"thread_id"`
	EndOffset int64  `json:"end_byte_offset"`
}

var (
	// ErrIncomplete: the file's first line is not finished yet; try again.
	ErrIncomplete = errors.New("codex session file: the first line is not complete")
	// ErrNotSession: the file does not begin with a session_meta record.
	ErrNotSession = errors.New("codex session file: the first record is not session_meta")
)

// ReadMeta reads the metadata of the session file r holds, from its first line
// alone (22 KB when measured: it holds the base instructions).
func ReadMeta(r io.ReaderAt, size int64) (Meta, error) {
	data, next, err := wholeLines(r, 0, size, 64<<10)
	if err != nil {
		return Meta{}, err
	}
	if next == 0 {
		return Meta{}, ErrIncomplete
	}
	line, _, _ := bytes.Cut(data, []byte{'\n'})
	rec, ok := decode(line)
	if !ok || rec.Type != "session_meta" {
		return Meta{}, ErrNotSession
	}
	var p struct {
		ID           string       `json:"id"`
		Cwd          string       `json:"cwd"`
		CLIVersion   string       `json:"cli_version"`
		Originator   string       `json:"originator"`
		ThreadSource string       `json:"thread_source"`
		ParentID     string       `json:"parent_thread_id"`
		AgentName    string       `json:"agent_nickname"`
		AgentPath    string       `json:"agent_path"`
		HistoryStart int64        `json:"subagent_history_start_ordinal"`
		Base         *HistoryBase `json:"history_base"`
	}
	if !unmarshal(rec.Payload, &p) || p.ID == "" {
		return Meta{}, ErrNotSession
	}
	m := Meta{ThreadID: p.ID, At: rec.at, Cwd: p.Cwd, CLIVersion: p.CLIVersion, Originator: p.Originator,
		ParentID: p.ParentID, AgentName: p.AgentName, AgentPath: p.AgentPath, HistoryStart: p.HistoryStart, Base: p.Base}
	m.Subagent = p.ThreadSource == "subagent" || p.ParentID != ""
	m.Root = p.ThreadSource == "user" && !m.Subagent
	return m, nil
}

// inherited reports whether rec is a copy of the parent's, in a subagent's file.
func (m Meta) inherited(rec record) bool {
	return rec.Ordinal != nil && *rec.Ordinal < m.HistoryStart
}
