package codexhost

import (
	"bytes"
	"io"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/cctranscript"
)

// Follower reads one session file as it grows: Backfill once, then ReadLines
// from the offset each returns. It is not safe for concurrent use.
//
// Offsets are always line boundaries, as cctranscript's are: a last line with
// no newline is still being written and is read whole the next time.
type Follower struct {
	meta  Meta
	clean cleaner
	f     fold
}

// NewFollower is a Follower of the file meta was read from. Every text it
// returns has been through clean (redact.Secrets for nil), whole, before it was
// shortened.
func NewFollower(meta Meta, clean func(string) string) *Follower {
	return &Follower{meta: meta, clean: cleanerOf(clean)}
}

// State is the thread's state as of the last read.
func (w *Follower) State() State {
	s := w.f.State
	s.Turns = slices.Clone(s.Turns)
	return s
}

// Running is a tool_call event for each call that has no answer yet, oldest
// first, to draw after the transcript's rows and replace whole on every read.
//
// 🔴 They are NOT in the lines Backfill and ReadLines return: a finished
// call's work arrives there as items (see callChange). A script that has
// finished some of its commands is still listed, being still running.
func (w *Follower) Running() []cctranscript.Event {
	var out []cctranscript.Event
	for _, c := range w.f.calls {
		out = append(out, c.ev)
	}
	return out
}

// Why is the reason given for the newest running call, "" for none, or when it
// is a script of several calls and the reason may be another's.
func (w *Follower) Why() string {
	if n := len(w.f.calls); n > 0 {
		return w.f.calls[n-1].why
	}
	return ""
}

// Questions is the questions the latest turn posted that nothing has answered,
// oldest first, as Codex wrote them: NOT redacted, because an answer names them.
func (w *Follower) Questions() []Question { return slices.Clone(w.f.asked) }

// lineOf is a decoded record's line, false when it draws nothing.
func lineOf(evs []cctranscript.Event, end, at int64) (cctranscript.Line, bool) {
	for i := range evs {
		if evs[i].Kind == cctranscript.KindPrompt {
			evs[i].Line = end
		}
	}
	return cctranscript.Line{Events: evs, End: end, At: at}, len(evs) > 0
}

// setCwd gives l's prompts their directory: their turn's.
func setCwd(l cctranscript.Line, cwd string) {
	if len(cwd) > cctranscript.MaxCwd {
		return // cut, it would name another
	}
	for i := range l.Events {
		if l.Events[i].Kind == cctranscript.KindPrompt {
			l.Events[i].Cwd = cwd
		}
	}
}

// ReadLines reads the complete lines between off and size, about maxBytes of
// them, and returns those that draw something and the offset to go on from.
func (w *Follower) ReadLines(r io.ReaderAt, off, size int64, maxBytes int) ([]cctranscript.Line, int64, error) {
	data, next, err := wholeLines(r, off, size, int64(maxBytes))
	if err != nil {
		return nil, off, err
	}
	var out []cctranscript.Line
	eachLine(data, off, func(line []byte, end int64) {
		if !wanted(line) {
			return
		}
		rec, ok := decode(line)
		if !ok || w.meta.inherited(rec) {
			return
		}
		evs := events(rec, w.clean)
		for _, c := range changesOf(rec, evs, w.clean) {
			c.apply(&w.f)
		}
		if l, ok := lineOf(evs, end, rec.at); ok {
			setCwd(l, w.f.Cwd)
			out = append(out, l)
		}
	})
	return out, next, nil
}

// Backfill starts w on a file: the newest maxEvents events within its last
// window bytes, the state, and the offset to go on from.
//
// It reads from the end, and no further than it needs: the events, then the
// start of the latest turn, for the state. In a long turn that lies past the
// window; the lines between are scanned, and only those that bear on the state
// are decoded.
//
// 🔴 ONLY THE TURN'S START IS LOOKED FOR HOWEVER FAR BACK. The rest of the state
// (the model, the tokens, the usage limits, a prompt's directory) may be in no
// record at all: a session signed in with an API key never reports a limit. So
// it is looked for at most optionalReach before the start. What still reads a
// whole file is one turn as long as it, or a file with no turn in it.
func (w *Follower) Backfill(r io.ReaderAt, size int64, window, maxEvents int) ([]cctranscript.Line, int64, error) {
	var (
		out     []cctranscript.Line
		changes []change // newest first, as out
		n       int
		noCwd   int // out[noCwd:] have not met their turn's context yet
		need    = needs{}
		stop    = int64(-1) // where to stop looking for the rest, once the start is found
	)
	next, err := linesBackward(r, size, func(line []byte, start, end int64) bool {
		drawing := n < maxEvents && start >= size-int64(window)
		if !drawing && (need.met() && noCwd == len(out) || end <= stop) {
			return false
		}
		if !wanted(line) {
			return true
		}
		rec, ok := decode(line)
		if !ok {
			return true
		}
		if w.meta.inherited(rec) {
			return false
		}
		// Of a record that is not drawn the state needs its events' kinds, and a
		// prompt's text: the rest is not worth cleaning.
		clean := w.clean
		if !drawing && !bytes.Contains(line, []byte(`"UserMessage"`)) {
			clean = func(string) string { return "" }
		}
		evs := events(rec, clean)
		if !need.met() {
			cs := changesOf(rec, evs, w.clean)
			for _, c := range slices.Backward(cs) {
				// Past the turns wanted, the rest of an older one would read
				// as a turn that did nothing.
				if !need.start || (c.kind != changeStart && c.kind != changeOther) {
					changes = append(changes, c)
				}
			}
			need.see(rec, cs, evs)
			if need.start && stop < 0 {
				stop = max(start-optionalReach, 0)
			}
		}
		if rec.Type == "turn_context" {
			var f fold
			for _, c := range changesOf(rec, nil, w.clean) {
				c.apply(&f)
			}
			for ; noCwd < len(out); noCwd++ {
				setCwd(out[noCwd], f.Cwd)
			}
		}
		if l, ok := lineOf(evs, end, rec.at); ok && drawing {
			if over := n + len(l.Events) - maxEvents; over > 0 {
				l.Events = l.Events[over:]
			}
			n += len(l.Events)
			if noCwd == len(out) && l.Events[0].Kind != cctranscript.KindPrompt {
				noCwd++ // nothing to wait for
			}
			out = append(out, l)
		}
		return true
	})
	if err != nil {
		return nil, 0, err
	}
	w.f = fold{}
	for _, c := range slices.Backward(changes) {
		c.apply(&w.f)
	}
	slices.Reverse(out)
	return out, next, nil
}

// optionalReach is how far before the latest turn's start the parts of the state
// that a file may not hold are looked for.
const optionalReach = 1 << 20

// needs is what a backward read still has to find for the state.
type needs struct {
	start, context, usage, limits bool
	turns                         int
	failed, replied               bool // of the turn being read
}

func (n *needs) met() bool { return n.start && n.context && n.usage && n.limits }

// see takes one record's changes. A turn that failed with no reply does not
// satisfy start: the one before it is wanted too (State.Turns).
func (n *needs) see(rec record, cs []change, evs []cctranscript.Event) {
	switch rec.kind {
	case "task_complete":
		n.failed, n.replied = turnErrorOf(rec) != nil, false
	case "turn_aborted":
		n.failed, n.replied = false, false
	case "custom_tool_call", "function_call":
		n.replied = true
	}
	for _, ev := range evs {
		if ev.Kind == cctranscript.KindText || ev.Kind == cctranscript.KindToolCall {
			n.replied = true
		}
	}
	for _, c := range cs {
		switch c.kind {
		case changeStart:
			n.turns++
			n.start = n.start || !n.failed || n.replied || n.turns >= MaxTurns
			n.failed, n.replied = false, false
		case changeContext:
			n.context = true
		case changeUsage:
			n.usage = true
		case changeLimits:
			n.limits = true
		}
	}
}

// Messages is the text of every message the person sent, whole, on the complete
// lines of a session file between off and size, and the offset after them.
func Messages(r io.ReaderAt, off, size int64) (out []string, next int64, err error) {
	for {
		data, next, err := wholeLines(r, off, size, 1<<20)
		if err != nil || next == off {
			return out, off, err
		}
		eachLine(data, off, func(line []byte, _ int64) {
			if !bytes.Contains(line, []byte(`"UserMessage"`)) {
				return
			}
			rec, ok := decode(line)
			if !ok || rec.Type != "event_msg" {
				return
			}
			if it, _, _, ok := itemOf(rec); ok && it.Type == "UserMessage" {
				out = append(out, it.sentText())
			}
		})
		off = next
	}
}

// Prompts is every prompt of the whole file, each named by the Line its event
// has: the message index (cctranscript.Prompts). clean is NewFollower's.
func Prompts(r io.ReaderAt, size int64, meta Meta, clean func(string) string) ([]cctranscript.PromptRef, error) {
	var out []cctranscript.PromptRef
	for off := int64(0); ; {
		data, next, err := wholeLines(r, off, size, 1<<20)
		if err != nil {
			return nil, err
		}
		if next == off {
			return out, nil
		}
		eachLine(data, off, func(line []byte, end int64) {
			if !bytes.Contains(line, []byte(`"UserMessage"`)) {
				return
			}
			rec, ok := decode(line)
			if !ok || meta.inherited(rec) {
				return
			}
			for _, ev := range events(rec, cleanerOf(clean)) {
				if ev.Kind == cctranscript.KindPrompt {
					out = append(out, cctranscript.PromptRef{Line: end, Start: end - int64(len(line)) - 1, At: ev.PromptAt,
						Text: cctranscript.Cap(firstLine(ev.Text), cctranscript.MaxPromptRefText)})
				}
			}
		})
		off = next
	}
}

func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}
