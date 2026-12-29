package mirrorhost

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/redact"
)

// WHAT A CODEX SESSION DOES NOW, read from its session file on every listing:
// busy or idle and since when, what it waits on, how its latest turn ended, and
// when it last had a message.
//
// 🔴 A FILE IS NEVER READ TWICE. They reach tens of megabytes and a listing runs
// every few seconds (and for every open view), so a file is read from its end
// once (codexhost.Follower.Backfill), then only what was appended since. What is
// kept is a Follower, which is bounded, per file some window shows: keep drops
// the rest.

// CodexSource holds what was read of the session files between listings. One
// for the daemon (Tmux.Codex). A nil one reads each file afresh and no status.
type CodexSource struct {
	mu    sync.Mutex
	metas map[string]codexhost.Meta
	files map[string]*codexFollowed
	index map[string]codexIndex
}

// NewCodexSource is an empty CodexSource.
func NewCodexSource() *CodexSource {
	return &CodexSource{metas: map[string]codexhost.Meta{}, files: map[string]*codexFollowed{}, index: map[string]codexIndex{}}
}

// codexFile is a session file and what its first record says.
type codexFile struct {
	path string
	meta codexhost.Meta
}

// codexIndex is a thread-name index as last read.
type codexIndex struct {
	size int64
	mod  time.Time
	byID map[string]string
}

// codexFollowed is a session file read so far.
type codexFollowed struct {
	w    *codexhost.Follower
	info os.FileInfo // which file it was
	off  int64
	// lastAt is its newest prompt or reply (Unix ms), lastText the newest reply.
	lastAt   int64
	lastText string
}

// The first read of a file for its state: how much of its end is searched for
// the last message.
const (
	codexStateWindow = 256 << 10
	codexStateEvents = 100
)

// meta is what the session file at path says about itself: read once, since a
// file's first record never changes.
func (s *CodexSource) meta(path string) (codexhost.Meta, error) {
	if s != nil {
		s.mu.Lock()
		m, ok := s.metas[path]
		s.mu.Unlock()
		if ok {
			return m, nil
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return codexhost.Meta{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return codexhost.Meta{}, err
	}
	m, err := codexhost.ReadMeta(f, st.Size())
	if err == nil && s != nil {
		s.mu.Lock()
		s.metas[path] = m
		s.mu.Unlock()
	}
	return m, err
}

// names is each thread's name by its id in the index at path, read again when
// it changed.
func (s *CodexSource) names(path string) map[string]string {
	if s == nil {
		return readCodexNames(path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.index[path]; ok && n.size == st.Size() && n.mod.Equal(st.ModTime()) {
		return n.byID
	}
	n := codexIndex{size: st.Size(), mod: st.ModTime(), byID: readCodexNames(path)}
	s.index[path] = n
	return n.byID
}

// keep forgets every file no pane of panes, a whole listing's, shows.
func (s *CodexSource) keep(panes map[string]AgentPane) {
	if s == nil {
		return
	}
	shown := map[string]bool{}
	for _, p := range panes {
		shown[p.Transcript] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for p := range s.files {
		if !shown[p] {
			delete(s.files, p)
		}
	}
	// A meta costs little and a window's subagents come back every listing, so
	// these are only bounded.
	if len(s.metas) > maxCodexMetas {
		clear(s.metas)
	}
	if len(panes) == 0 {
		clear(s.metas)
		clear(s.index)
	}
}

const maxCodexMetas = 1024

// read brings path's Follower up to the file's end and returns it. The caller
// holds s.mu.
func (s *CodexSource) read(path string, meta codexhost.Meta) (*codexFollowed, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	c := s.files[path]
	if c == nil || st.Size() < c.off || !os.SameFile(st, c.info) {
		c = &codexFollowed{w: codexhost.NewFollower(meta), info: st}
		lines, next, err := c.w.Backfill(f, st.Size(), codexStateWindow, codexStateEvents)
		if err != nil {
			return nil, err
		}
		c.observe(lines)
		c.off = next
		s.files[path] = c
		return c, nil
	}
	for c.off < st.Size() {
		lines, next, err := c.w.ReadLines(f, c.off, st.Size(), readChunk)
		if err != nil {
			return nil, err
		}
		if next == c.off {
			break // a line still being written
		}
		c.observe(lines)
		c.off = next
	}
	return c, nil
}

func (c *codexFollowed) observe(lines []cctranscript.Line) {
	for _, ev := range cctranscript.Flatten(lines) {
		switch ev.Kind {
		case cctranscript.KindPrompt:
			c.lastAt = max(c.lastAt, ev.PromptAt)
		case cctranscript.KindText:
			c.lastAt, c.lastText = max(c.lastAt, ev.TextAt), ev.Text
		}
	}
}

// attach sets what the session bound to ap does now. A file that cannot be read
// leaves its status unknown (but for a waiting one, which the title says).
func (s *CodexSource) attach(ap *AgentPane) {
	if s == nil {
		return
	}
	meta, err := s.meta(ap.Transcript)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.read(ap.Transcript, meta)
	if err != nil {
		return
	}
	st, running := c.w.State(), c.w.Running()
	ap.Status, ap.StatusSince = codexStatus(st, running, *ap.Codex)
	ap.Busy = ap.Status == mirror.StatusBusy
	if ap.LastMessage = c.lastAt / 1000; ap.LastMessage == 0 {
		ap.LastMessage = st.Since / 1000
	}
	switch ap.Status {
	case mirror.StatusWaiting:
		ap.Pending = codexPending(running, c.lastText)
	case mirror.StatusIdle:
		ap.TurnError = codexTurnError(st)
	}
}

// codexStatus is a session's status and since when (Unix ms, 0 unknown): st
// and running from its file, p from its process.
//
//   - WAITING is the title's word: no record says that an approval is pending.
//     Since the call it waits on was issued, so a second one in the same turn is
//     a new wait.
//   - 🔴 A TURN OPEN SINCE BEFORE THE PROCESS STARTED IS NOT RUNNING: the
//     process that ran it was killed, and the file never says so. Idle since
//     this one started.
func codexStatus(st codexhost.State, running []cctranscript.Event, p CodexPane) (string, int64) {
	switch {
	case p.Waiting:
		if n := len(running); n > 0 && running[n-1].CallAt > 0 {
			return mirror.StatusWaiting, running[n-1].CallAt
		}
		return mirror.StatusWaiting, st.Since
	case st.Busy && p.Started > 0 && st.Since < p.Started:
		return mirror.StatusIdle, p.Started
	case st.Busy:
		return mirror.StatusBusy, st.Since
	}
	return mirror.StatusIdle, st.Since
}

// codexPending is what a waiting session waits on: its newest call with no
// answer, and beside it why the agent asks (the call's justification) or else
// the last thing it said. nil when neither is known: muster's own line is then
// shown.
func codexPending(running []cctranscript.Event, last string) *mirror.Pending {
	p := mirror.Pending{Last: redact.Secrets(last)}
	if n := len(running); n > 0 {
		ev := codexCall(running[n-1])
		p.Tool = toolName(ev.Tool)
		p.Summary = redact.Secrets(p.Tool)
		if ev.Target != "" {
			p.Summary = redact.Secrets(p.Tool + ": " + ev.Target)
		}
		if why := codexField(ev.Input, "justification"); why != "" {
			p.Last = redact.Secrets(why)
		}
	}
	return mirror.CleanPending(&p)
}

// codexCommandTool is what a running script's row and a pending approval call
// the command in it: words, where `exec` is Codex's name for the script.
const codexCommandTool = "Command"

// codexCall is an unanswered call as a person reads it: a script given to
// `exec` is shown as the command it runs, when it names one.
func codexCall(ev cctranscript.Event) cctranscript.Event {
	if ev.Tool != "exec" {
		return ev
	}
	ev.Tool = codexCommandTool
	if cmd := codexField(ev.Input, "cmd"); cmd != "" {
		ev.Target = cctranscript.OneLine(cmd)
	}
	return ev
}

// codexFields are the fields read out of a script, whose calls are JavaScript
// (`tools.exec_command({cmd: "…", justification: "…"})`), each a quoted string.
var codexFields = map[string]*regexp.Regexp{
	"cmd":           codexFieldRE("cmd"),
	"justification": codexFieldRE("justification"),
}

func codexFieldRE(name string) *regexp.Regexp {
	return regexp.MustCompile("[{,\\s]\"?" + name + "\"?\\s*:\\s*(\"(?:[^\"\\\\]|\\\\.)*\"|'(?:[^'\\\\]|\\\\.)*'|`(?:[^`\\\\]|\\\\.)*`)")
}

// codexField is field name of the LAST call in the script input holds (or of a
// plain call's own arguments), "" when it is not there as a whole string.
func codexField(input, name string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(input), &m) != nil {
		return ""
	}
	var v string
	if json.Unmarshal(m[name], &v) == nil && v != "" {
		return v
	}
	if json.Unmarshal(m["script"], &v) != nil {
		return ""
	}
	all := codexFields[name].FindAllStringSubmatch(v, -1)
	if len(all) == 0 {
		return ""
	}
	q := all[len(all)-1][1]
	return strings.TrimSpace(jsUnescape.Replace(q[1 : len(q)-1]))
}

// jsUnescape reads the escapes a command carries in a JavaScript string.
var jsUnescape = strings.NewReplacer(`\\`, `\`, `\"`, `"`, `\'`, `'`, "\\`", "`", `\n`, "\n", `\t`, "\t", `\$`, "$")

// codexTurnError is how the latest turn ended when it failed, nil otherwise:
// the send queue's breaker, as turnend.go's for Claude Code. An interrupted turn
// is no error. 🔴 A reset time is only what the file states (codexhost): 0
// otherwise, never a guess.
//
// ⚠ Rejected and Prompt are left out, as for opencode: the queue reads them
// only for a session muster tracks by Claude's id.
func codexTurnError(st codexhost.State) *mirror.TurnError {
	n := len(st.Turns)
	if st.Busy || n == 0 || st.Turns[n-1].Error == nil {
		return nil
	}
	last := st.Turns[n-1]
	out := &mirror.TurnError{Kind: mirror.TurnErrorOther, At: last.EndedAt}
	switch {
	case last.Error.Limit:
		out.Kind, out.ResetsAt = mirror.TurnErrorLimit, last.Error.ResetsAt
	case mirror.ValidTurnErrorKind(last.Error.Code) && last.Error.Code != mirror.TurnErrorLimit:
		out.Kind = last.Error.Code
	}
	for i := n - 1; i >= 0; i-- {
		t := st.Turns[i]
		if t.Error == nil || t.Replied || t.StartedAt <= 0 || t.EndedAt-t.StartedAt > mirror.QuickTurnMS {
			break
		}
		out.Quick++
	}
	return mirror.CleanTurnError(out)
}
