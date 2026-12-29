package mirrorhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"

	"go.opentelemetry.io/otel/attribute"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
)

// THE RENDERED VIEW OF A CODEX WINDOW: the watch protocol a Claude Code view
// uses, over the session file the window's process holds open
// (codexhost.Follower). Msg.Gen is the thread id and Msg.Offset a place in that
// file, so a view resumes as Claude Code's does. Read-only.
//
// Beside the events it sends the calls with no answer yet (Msg.Running, whole
// whenever they change: codexhost.Follower.Running says why they are not
// events) and the context readout.

// errNoCodexViewNow ends a view whose window no longer shows a Codex session
// muster can read.
var errNoCodexViewNow = errors.New("this window no longer shows a Codex conversation muster can read")

// CodexContinuedText is the first row of a view whose conversation began in an
// earlier file, which the view does not read.
const CodexContinuedText = "This conversation was continued: its earlier messages are not shown here"

// viewer is the Codex tail, for a Codex window whose host names its session.
func (codexRuntime) viewer(h *hostSide) (func(context.Context, mirror.Msg) bool, func(context.Context, mirror.Msg) error, error, bool) {
	if _, ok := WindowListerOf(h.c.cfg.Backend); !ok || h.version < 2 {
		return nil, nil, nil, false
	}
	claims := func(ctx context.Context, m mirror.Msg) bool { _, is := h.codexWindow(ctx, m); return is }
	return claims, h.codexTail, errNoCodexViewNow, true
}

// codexWindow is the Codex window m names, read NOW, with the session it
// shows; false when it is not one with a rendered view.
func (h *hostSide) codexWindow(ctx context.Context, m mirror.Msg) (AgentPane, bool) {
	if m.Window == "" {
		return AgentPane{}, false
	}
	w, err := h.window(ctx, m.Session, m.Window)
	if err != nil || w.Claude != nil || w.Agent == nil || w.Agent.Runtime != mirror.RuntimeCodex || w.Agent.Transcript == "" {
		return AgentPane{}, false
	}
	return *w.Agent, true
}

// codexTail serves one watch of a Codex window until ctx ends (nil) or the
// view cannot continue.
func (h *hostSide) codexTail(ctx context.Context, m mirror.Msg) error {
	o := h.openOf(m.ID) // the open's phases (trace.go)
	p, ok := h.codexWindow(ctx, m)
	if !ok {
		return errNoCodexViewNow
	}
	o.mark("resolve")
	var (
		f    *os.File
		w    *codexhost.Follower
		off  int64
		busy bool
		// since is the time of the status busy was read from (Msg.StatusSince).
		since int64
		// ctxSent and runSent are the readout and the running calls the view
		// was last sent; runOnce whether any list was since it (re)started.
		ctxSent *mirror.AgentContext
		runSent []cctranscript.Event
		runOnce bool
		// subs is the view's subagents (codex_subagents.go), nil on a host that does
		// not report them.
		subs     *codexAgents
		withSubs = h.subagentReport()
	)
	observe := func(lines []cctranscript.Line) {
		if subs != nil {
			subs.observe(lines)
		}
	}
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	send := stampStatus(h.viewSend(m, func() string { return p.Gen }), &since)
	statusNow := func() (bool, int64) {
		var pane CodexPane
		if p.Codex != nil {
			pane = *p.Codex
		}
		st, at := codexStatus(w.State(), nil, pane)
		return st == mirror.StatusBusy, at
	}
	// sendReadouts sends the running calls and the context, each when it
	// changed since the last one sent.
	sendReadouts := func() error {
		var out mirror.Msg
		// A call open since before this process died with the last one.
		var running []cctranscript.Event
		if busy || p.Status == mirror.StatusWaiting {
			for _, ev := range w.Running() {
				ev = codexCall(ev)
				redactEvent(&ev)
				running = append(running, ev)
			}
		}
		running = mirror.NormalizeRunning(running)
		if !runOnce || !reflect.DeepEqual(running, runSent) {
			out.RunningList, out.Running = true, running
			runSent, runOnce = running, true
		}
		st := w.State()
		c := mirror.CleanAgentContext(&mirror.AgentContext{Tokens: st.ContextTokens, Limit: st.ContextWindow, Model: st.Model})
		if c != nil && !sameContext(c, ctxSent) {
			out.Context, ctxSent = c, c
		}
		if !out.RunningList && out.Context == nil {
			return nil
		}
		out.Offset, out.Busy = off, busy
		return send([]mirror.Msg{out})
	}
	// sendSubs sends the subagents when one moved: their files grow without this one.
	sendSubs := func() error {
		if subs == nil {
			return nil
		}
		if p.Codex != nil {
			subs.pane = *p.Codex
		}
		list, ok := subs.changed()
		if !ok {
			return nil
		}
		return send([]mirror.Msg{{Offset: off, Busy: busy, SubagentList: true, Subagents: list}})
	}
	// start (re)opens p's file and sends a Reset backfill, or, when the resume
	// names a line end this conversation still has, only what is new since.
	start := func(resumeGen string, resumeOff int64) error {
		if f != nil {
			_ = f.Close()
		}
		var err error
		if f, err = os.Open(p.Transcript); err != nil {
			return fmt.Errorf("open the Codex session: %w", err)
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		o.mark("open", attribute.Int64("mirror.transcript_bytes", st.Size()))
		meta, err := codexhost.ReadMeta(f, st.Size())
		if err != nil {
			return fmt.Errorf("read the Codex session: %w", err)
		}
		ctxSent, runSent, runOnce = nil, nil, false
		if withSubs {
			subs = newCodexAgents(p)
		}
		if resumeGen != "" && resumeGen == p.Gen && resumeOff > 0 && resumeOff <= st.Size() {
			// The state is read up to the resume point alone: poll folds what
			// follows, and folding a line twice would count it twice.
			w = codexhost.NewFollower(meta, redactText)
			old, next, err := w.Backfill(f, resumeOff, mirror.BackfillWindow, mirror.MaxBackfillEvents)
			if err != nil {
				return err
			}
			if next == resumeOff {
				off = next
				busy, since = statusNow()
				// The page has these rows: a card among them still learns what its
				// agent does.
				observe(old)
				if err := send([]mirror.Msg{{Offset: off, Busy: busy, SubagentList: withSubs}}); err != nil {
					return err
				}
				if err := sendReadouts(); err != nil {
					return err
				}
				return sendSubs()
			}
			// Not a line end of this file: the offset is another's.
		}
		w = codexhost.NewFollower(meta, redactText)
		lines, next, err := w.Backfill(f, st.Size(), mirror.BackfillWindow, mirror.MaxBackfillEvents)
		if err != nil {
			return err
		}
		o.mark("backfill", attribute.Int("mirror.lines", len(lines)), attribute.Int64("mirror.backfill_bytes", min(st.Size(), int64(mirror.BackfillWindow))))
		observe(lines)
		off = next
		busy, since = statusNow()
		if meta.Base != nil && st.Size() <= int64(mirror.BackfillWindow) {
			lines = append([]cctranscript.Line{{Events: []cctranscript.Event{{Kind: cctranscript.KindNotice, Notice: cctranscript.NoticeCodex,
				Text: CodexContinuedText}}}}, lines...)
		}
		// 🔴 Redacted by codexhost before it was cut, and again here as every
		// view's lines are.
		redactLines(lines)
		o.mark("redact")
		batches := mirror.BatchLines(lines, next)
		o.mark("frame", attribute.Int("mirror.batches", len(batches)))
		if len(batches) == 0 {
			batches = []mirror.Msg{{}}
		}
		batches[0].Reset, batches[0].SubagentList = true, withSubs
		batches[len(batches)-1].Offset = next
		for i := range batches {
			batches[i].Busy = busy
		}
		if err := send(batches); err != nil {
			return err
		}
		if err := sendReadouts(); err != nil {
			return err
		}
		if err := sendSubs(); err != nil || h.c.cfg.NoPromptIndex {
			return err
		}
		// ⚠ A FAILED SCAN COSTS THE INDEX, NOT THE VIEW, as for Claude Code.
		refs, err := codexhost.Prompts(f, next, meta, redactText)
		if err != nil {
			h.c.log.Printf("muster-mirror: watch %q: index the prompts: %v", m.Session, err)
			return nil
		}
		redactPrompts(refs)
		refs, more := mirror.BoundPrompts(refs)
		return send([]mirror.Msg{{Offset: off, Busy: busy, PromptIndex: true, Prompts: refs, PromptsMore: more}})
	}
	// settle sends the busy flag the file states now, after the lines that led
	// to it, and nudges the list with it: it is what a queued message or a push
	// waits for.
	settle := func() error {
		nb, at := statusNow()
		if err := sendStatus(&busy, &since, nb, at, off, h.nudge, send); err != nil {
			return err
		}
		return sendReadouts()
	}
	poll := func() error {
		st, err := f.Stat()
		if err != nil {
			return fmt.Errorf("stat the Codex session: %w", err)
		}
		if st.Size() < off {
			return start("", 0) // truncated or replaced in place
		}
		for off < st.Size() {
			lines, next, err := w.ReadLines(f, off, st.Size(), readChunk)
			if err != nil {
				return fmt.Errorf("read the Codex session: %w", err)
			}
			if next == off {
				break // a partial line: the rest arrives on a later poll
			}
			observe(lines)
			// 🔴 Redacted by codexhost before it was cut, and again here as every
			// view's lines are.
			redactLines(lines)
			batches := mirror.BatchLines(lines, off)
			off = next
			if len(batches) == 0 {
				continue
			}
			batches[len(batches)-1].Offset = off
			for i := range batches {
				batches[i].Busy = busy
			}
			if err := send(batches); err != nil {
				return err
			}
		}
		return settle()
	}
	return h.runView(ctx, renderedView{
		start: func() error { return start(m.Gen, m.Offset) },
		reresolve: func(ctx context.Context) (bool, error) {
			np, ok := h.codexWindow(ctx, m)
			if !ok {
				return false, errNoCodexViewNow
			}
			moved := np.Gen != p.Gen || np.Transcript != p.Transcript
			if p = np; moved {
				return true, start("", 0) // /new, a resume: another conversation
			}
			return false, sendSubs()
		},
		poll: poll,
	})
}
