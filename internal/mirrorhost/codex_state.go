package mirrorhost

import (
	"os"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/ccsubagents"
	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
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

	// hookDir is where the hook leaves its records, "" without the hook
	// (codex_bind.go); held is the approvals it waits on, by id, and settled the
	// questions that need nobody any more (codexQuestionKey). sends: this host hands
	// Codex an answer to one (codex_asks.go).
	hookDir string
	sends   bool
	held    map[string]*codexApproval
	fallen  map[int]*codexFell // by process: what its terminal asks instead
	settled []string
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

// codexFollowed is a session file read so far. Its own lock, not the source's,
// is held while it is read: a long first read holds up no other window.
type codexFollowed struct {
	mu   sync.Mutex
	w    *codexhost.Follower // nil before the first read
	info os.FileInfo         // which file it was
	off  int64
	// lastAt is its newest prompt or reply (Unix ms), lastText the newest reply.
	lastAt   int64
	lastText string
	// lastStep is the newest thing it did or said, on one line.
	lastStep string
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

// followed is path's codexFollowed, made when there is none.
func (s *CodexSource) followed(path string) *codexFollowed {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.files[path]
	if c == nil {
		c = &codexFollowed{}
		s.files[path] = c
	}
	return c
}

// read brings c up to the end of the file at path. The caller holds c.mu.
func (c *codexFollowed) read(path string, meta codexhost.Meta) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	if c.w == nil || st.Size() < c.off || !os.SameFile(st, c.info) {
		w := codexhost.NewFollower(meta, redactText)
		lines, next, err := w.Backfill(f, st.Size(), codexStateWindow, codexStateEvents)
		if err != nil {
			return err
		}
		c.w, c.info, c.off, c.lastAt, c.lastText, c.lastStep = w, st, next, 0, "", ""
		c.observe(lines)
		return nil
	}
	for c.off < st.Size() {
		lines, next, err := c.w.ReadLines(f, c.off, st.Size(), readChunk)
		if err != nil {
			return err
		}
		if next == c.off {
			break // a line still being written
		}
		c.observe(lines)
		c.off = next
	}
	return nil
}

func (c *codexFollowed) observe(lines []cctranscript.Line) {
	for _, ev := range cctranscript.Flatten(lines) {
		if s, ok := codexStep(ev); ok {
			c.lastStep = ccsubagents.StepLine(s)
		}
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
	c := s.followed(ap.Transcript)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.read(ap.Transcript, meta) != nil {
		s.asks(ap, nil, "") // what the hook waits on is in no file
		return
	}
	st, running := c.w.State(), c.w.Running()
	ap.Status, ap.StatusSince = codexStatus(st, running, *ap.Codex)
	notWaiting := *ap.Codex
	notWaiting.Waiting = false
	ap.Codex.Turn, _ = codexStatus(st, running, notWaiting)
	ap.Busy = ap.Status == mirror.StatusBusy
	ap.LimitScope, ap.ReplyAt = codexLimitScope(ap.Transcript, st), codexReplyAt(st)
	if ap.LastMessage = c.lastAt / 1000; ap.LastMessage == 0 {
		ap.LastMessage = st.Since / 1000
	}
	switch ap.Status {
	case mirror.StatusWaiting:
		ap.Pending = codexPending(running, c.w.Why(), c.lastText)
	case mirror.StatusIdle:
		ap.TurnError = codexTurnError(st)
	}
	s.asks(ap, c.w.Questions(), c.w.Why())
}

// codexStatus is a session's status and since when (Unix ms, 0 unknown): st
// and running from its file, p from its process.
//
//   - WAITING is the title's word: no record says that an approval is pending.
//     Since the call it waits on was issued, so a second one in the same turn is
//     a new wait.
//   - 🔴 A TURN OPEN SINCE BEFORE THE PROCESS STARTED IS NOT RUNNING: the
//     process that ran it was killed, and the file never says so. Idle since
//     this one started. ⚠ Resumed from INSIDE a Codex that started before that
//     turn did, such a session reads busy until its next turn: no record says a
//     thread was resumed.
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
// answer, and beside it why the agent asks (the reason given in that same call)
// or else the last thing it said. nil when neither is known: muster's own line
// is then shown. Every text was redacted whole, before it was cut (codexhost).
func codexPending(running []cctranscript.Event, why, last string) *mirror.Pending {
	p := mirror.Pending{Last: last}
	if n := len(running); n > 0 {
		ev := codexCall(running[n-1])
		p.Tool = toolName(ev.Tool)
		if p.Summary = p.Tool; ev.Target != "" {
			p.Summary += ": " + ev.Target
		}
		if why != "" {
			p.Last = why
		}
	}
	return mirror.CleanPending(&p)
}

// codexCommandTool is what a running script's row and a pending approval call
// the command in it: words, where `exec` is Codex's name for the script.
const codexCommandTool = "Command"

// codexCall is an unanswered call as a person reads it.
func codexCall(ev cctranscript.Event) cctranscript.Event {
	if ev.Tool == "exec" {
		ev.Tool = codexCommandTool
	}
	return ev
}

// codexLimitScope is whose limit counts for a session: the account its Codex home is
// signed in to, and which of that account's limits, since one model can have its own.
// 🔴 The id counts only from a report that has the limit's windows: one without them
// (a session refused before its first answer) does not say which limit it means.
func codexLimitScope(file string, st codexhost.State) string {
	m := codexSessionFile.FindStringSubmatch(file)
	if m == nil {
		return ""
	}
	which := ""
	if l := st.Limits; l != nil && (l.Primary != nil || l.Secondary != nil) {
		which = l.LimitID
	}
	return m[1] + "\x00" + which
}

// codexReplyAt is when the newest turn that got an answer ended, 0 for none known.
func codexReplyAt(st codexhost.State) int64 {
	for i := len(st.Turns) - 1; i >= 0; i-- {
		if t := st.Turns[i]; t.Outcome == codexhost.OutcomeComplete && t.Replied {
			return t.EndedAt
		}
	}
	return 0
}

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
