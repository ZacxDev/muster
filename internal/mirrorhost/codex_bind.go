package mirrorhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/ZacxDev/muster/internal/atomicfile"
	"github.com/ZacxDev/muster/internal/mirror"
)

// WHICH CONVERSATION A CODEX WINDOW SHOWS, IN CODEX'S OWN WORDS. Codex runs its
// SessionStart hook in the pane, with the conversation's id, when a conversation gets
// its first message. `muster-mirror codex-hook` (codex_hook.go) then leaves a record
// beside this host's hook settings, one file per Codex process, and the locator takes
// it before it reads the pane's title.
//
// The hook writes the file itself, so it needs no running muster-mirror and outlives
// a restart of one.
//
// 🔴 A RECORD IS A CLAIM, AND EVERY PART OF IT IS CHECKED AGAINST THE LIVE PROCESS on
// every listing (record, current):
//
//   - it names the process by its pid AND its start time, so a pid used again never
//     inherits one;
//   - it names the pane the process is in;
//   - that process has the conversation's file open and holds its lock, so a record
//     cannot name a conversation Codex has not loaded;
//   - no other conversation was loaded after the record was written. Measured on
//     0.180.0: `/new` and `/resume` both lock the conversation they go to at once,
//     which sets its lock file's time, and NEITHER runs the hook: /new runs it only at
//     the first message, /resume to a conversation still loaded never. Until then the
//     record is out of date, and the title decides as it did before.

// SourceHook: a Codex pane whose session its SessionStart hook named.
const SourceHook = "session-hook"

// codexRecord is what the hook records of one Codex process.
type codexRecord struct {
	PID int `json:"pid"`
	// Start is the process's start time, as /proc has it.
	Start   string `json:"start"`
	Pane    string `json:"pane"`
	Session string `json:"session"`
	At      int64  `json:"at"` // Unix ms
}

// maxCodexRecord bounds a record file as read.
const maxCodexRecord = 4 << 10

// CodexSessionsDir is where the records are, under the hook's directory.
func CodexSessionsDir(dir string) string { return filepath.Join(dir, "sessions") }

func codexRecordFile(dir string, pid int) string {
	return filepath.Join(CodexSessionsDir(dir), strconv.Itoa(pid)+".json")
}

// codexHookWalk is how many parents up from the hook its Codex is looked for: Codex
// runs it itself, or through a shell.
const codexHookWalk = 6

// codexAbove is the Codex TUI that process pid of proc was started by, itself not
// counted, and its start time.
func codexAbove(proc string, pid int) (int, string, bool) {
	for i := 0; i <= codexHookWalk && pid > 0; i++ {
		p, err := readProcEntry(proc, pid)
		if err != nil {
			return 0, "", false
		}
		if i > 0 && codexTUI(p) {
			return pid, p.start, true
		}
		pid = p.ppid
	}
	return 0, "", false
}

// RecordCodexSession records under dir that the Codex which started process self
// (this one) in pane is in conversation session now. proc is "/proc".
func RecordCodexSession(dir, proc string, self int, pane, session string, now time.Time) error {
	if !strings.HasPrefix(pane, "%") || !codexThreadID.MatchString(session) {
		return errors.New("no tmux pane, or no conversation id")
	}
	pid, start, ok := codexAbove(proc, self)
	if !ok {
		return errors.New("no Codex started this")
	}
	b, err := json.Marshal(codexRecord{PID: pid, Start: start, Pane: pane, Session: session, At: now.UnixMilli()})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(CodexSessionsDir(dir), 0o700); err != nil {
		return err
	}
	dropDeadCodexRecords(dir, proc)
	return atomicfile.Write(codexRecordFile(dir, pid), append(b, '\n'))
}

// dropDeadCodexRecords removes the records of processes that are gone. Best effort.
func dropDeadCodexRecords(dir, proc string) {
	ents, err := os.ReadDir(CodexSessionsDir(dir))
	if err != nil {
		return
	}
	for _, e := range ents {
		name, ok := strings.CutSuffix(e.Name(), ".json")
		if _, err := strconv.Atoi(name); !ok || err != nil {
			continue
		}
		if _, err := os.Stat(filepath.Join(proc, name)); errors.Is(err, os.ErrNotExist) {
			_ = os.Remove(filepath.Join(CodexSessionsDir(dir), e.Name()))
		}
	}
}

// readCodexRecord reads one record: a plain file of this user that nobody else can
// write.
func readCodexRecord(path string) (codexRecord, error) {
	var r codexRecord
	fi, err := os.Lstat(path)
	if err != nil {
		return r, err
	}
	if own, ok := fi.Sys().(*syscall.Stat_t); !fi.Mode().IsRegular() || fi.Mode().Perm()&0o022 != 0 || fi.Size() > maxCodexRecord ||
		!ok || int(own.Uid) != os.Getuid() {
		return r, fmt.Errorf("%s is not this user's own file", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return r, err
	}
	err = json.Unmarshal(b, &r)
	return r, err
}

// record is what the hook recorded of process pid (started at start) in pane; the
// zero record for nothing that holds.
func (s *CodexSource) record(pid int, start, pane string) codexRecord {
	if s == nil {
		return codexRecord{}
	}
	s.mu.Lock()
	dir := s.hookDir
	s.mu.Unlock()
	if dir == "" || start == "" {
		return codexRecord{}
	}
	r, err := readCodexRecord(codexRecordFile(dir, pid))
	if err != nil || r.PID != pid || r.Start != start || r.Pane != pane || !mirror.ValidAgentSession(r.Session) ||
		r.At > time.Now().Add(time.Minute).UnixMilli() {
		return codexRecord{}
	}
	return r
}

// current reports whether r still names the conversation shown, by the locks the
// process holds (a thread's id to its lock file). subagents is the threads known to
// be a subagent's, which no window shows.
func (r codexRecord) current(locks map[string]string, subagents map[string]string) bool {
	if locks[r.Session] == "" {
		return false
	}
	for id, path := range locks {
		if _, sub := subagents[id]; sub || id == r.Session {
			continue
		}
		if fi, err := os.Stat(path); err != nil || fi.ModTime().UnixMilli() >= r.At {
			return false
		}
	}
	return true
}

// UseCodexHook tells backend b's CodexSource, if it has one, where muster's Codex hook
// leaves its records.
func UseCodexHook(b Backend, dir string) {
	if c, ok := capabilityOf[CodexSourcer](b); ok && c.CodexSource() != nil {
		c.CodexSource().useHook(dir)
	}
}

func (s *CodexSource) useHook(dir string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hookDir = dir
	if b, err := os.ReadFile(settledFile(dir)); err == nil && len(s.settled) == 0 {
		_ = json.Unmarshal(b, &s.settled)
	}
}

// setSends says whether this host hands Codex an answer to a question it posted
// (hostSide.codexSend).
func (s *CodexSource) setSends(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sends = on
}
