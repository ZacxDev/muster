package mirrorhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/telemetry"
)

// THE RENDERED VIEW's host half (tunnel v2): which sessions run Claude Code,
// a transcript stream per open view, and pasting a message into a Claude pane.

// reresolveEvery is how often (in Config.ViewPoll ticks) an open view
// re-resolves its pane: a /clear or restart (a new transcript), the CLI
// exiting, and the busy flag.
const reresolveEvery = 3

// readChunk bounds one poll's read of new transcript bytes.
const readChunk = 1 << 20

// claudeBackend is the backend's ClaudeBackend, when it has one AND this
// connection speaks v2.
func (h *hostSide) claudeBackend() (ClaudeBackend, bool) {
	if h.version < 2 {
		return nil, false
	}
	return ClaudeOf(h.c.cfg.Backend)
}

// resolveClaude is the sorted subset of sessions that run Claude Code (nil on v1
// or with a backend that cannot tell).
func (h *hostSide) resolveClaude(sessions []string) []string {
	cb, ok := h.claudeBackend()
	if !ok || len(sessions) == 0 {
		return nil
	}
	m := cb.ClaudePanes(h.ctx, sessions)
	out := make([]string, 0, len(m))
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

// pane re-resolves session's Claude pane now.
func (h *hostSide) pane(ctx context.Context, cb ClaudeBackend, session string) (ClaudePane, bool) {
	p, ok := cb.ClaudePanes(ctx, []string{session})[session]
	return p, ok
}

// claudePaneOf is how a watch or a paste finds the Claude Code pane of what m
// names: THAT WINDOW's active pane when m names a window — so two Claude Code
// windows of one session each stream their own transcript — else the session's
// active pane, as before.
func (h *hostSide) claudePaneOf(cb ClaudeBackend, m mirror.Msg) func(context.Context) (ClaudePane, bool) {
	if m.Window == "" {
		return func(ctx context.Context) (ClaudePane, bool) { return h.pane(ctx, cb, m.Session) }
	}
	return func(ctx context.Context) (ClaudePane, bool) {
		w, err := h.window(ctx, m.Session, m.Window)
		if err != nil || w.Claude == nil {
			return ClaudePane{}, false
		}
		return *w.Claude, true
	}
}

func (h *hostSide) unwatch(id uint32) {
	h.mu.Lock()
	cancel := h.watches[id]
	delete(h.watches, id)
	h.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// watch opens a transcript stream for m.Session and serves it until muster
// closes it, the connection ends, or the pane stops running Claude Code.
//
// 🔴 ONLY A SESSION THIS HOST LISTED, and only one whose pane resolves to Claude
// Code NOW — the same allowlist a terminal open passes. A watch is read-only:
// it reads one file and writes nothing anywhere.
func (h *hostSide) watch(m mirror.Msg) {
	// The open, measured from here to its first batch (trace.go): what this
	// host spent on it, reported on that batch and traced under the server's
	// span when both sides trace.
	o := h.beginOpen(m, "host.watch")
	fail := func(err error) {
		h.endOpen(o, m.ID, err)
		h.c.log.Printf("muster-mirror: watch %q: %v", m.Session, err)
		_ = h.send(mirror.Msg{Type: mirror.TypeClosed, ID: m.ID, Error: err.Error()})
	}
	if err := h.allowed(m); err != nil {
		fail(err)
		return
	}
	// Each runtime's view source on this connection (viewSource): the other
	// runtimes', asked first, then Claude Code's transcript tail, which
	// serves every window none of them claims.
	type source struct {
		claims func(context.Context, mirror.Msg) bool
		serve  func(context.Context, mirror.Msg) error
		gone   error
	}
	var claude *source
	var others []source
	for _, r := range knownRuntimes {
		vs, ok := r.(viewSource)
		if !ok {
			continue
		}
		claims, serve, gone, ok := vs.viewer(h)
		if !ok {
			continue
		}
		if r.Name() == mirror.RuntimeClaude {
			claude = &source{claims, serve, gone}
			continue
		}
		others = append(others, source{claims, serve, gone})
	}
	if claude == nil && len(others) == 0 {
		fail(errors.New("this host cannot read Claude Code transcripts"))
		return
	}
	// 🔴 WHICH STREAM SERVES THE WATCH IS DECIDED IN ITS OWN GOROUTINE, never
	// here: this runs on the connection's read loop, and reading the window
	// (a whole listing) here held every later message behind it.
	serve := func(ctx context.Context) error {
		var gone error
		for _, o := range others {
			if o.claims(ctx, m) {
				return o.serve(ctx, m)
			}
			gone = o.gone
		}
		if claude == nil {
			return gone
		}
		return claude.serve(ctx, m)
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.mu.Lock()
	if _, dup := h.watches[m.ID]; dup || h.streams[m.ID] != nil {
		h.mu.Unlock()
		cancel()
		fail(fmt.Errorf("stream %d is already open", m.ID))
		return
	}
	h.watches[m.ID] = cancel
	h.mu.Unlock()
	// The open's runtimes share ONE read of its window (openresolve.go),
	// spent by its first reply.
	ctx, _ = h.beginResolve(ctx, m.ID)
	// The watch's open and end, like a terminal's attached/detached: how many
	// transcript streams a viewer really opened (the browser suite counts them),
	// and what it asked for — the transcript from the start, or a resume from an
	// offset. (A resume whose gen the host no longer has starts over with a
	// Reset; the stream itself says so, not this line.)
	from := "from the start"
	if m.Gen != "" && m.Offset > 0 {
		from = "resuming at " + strconv.FormatInt(m.Offset, 10)
	}
	h.c.log.Printf("muster-mirror: watching %q%s (%s, stream %d)", m.Session, windowSuffix(m.Window), from, m.ID)
	go func() {
		err := serve(ctx)
		h.endResolve(m.ID)
		h.endOpen(o, m.ID, err)
		h.unwatch(m.ID)
		h.c.log.Printf("muster-mirror: unwatched %q%s (stream %d)", m.Session, windowSuffix(m.Window), m.ID)
		msg := ""
		if err != nil && !errors.Is(err, context.Canceled) {
			msg = err.Error()
		}
		if h.ctx.Err() == nil {
			_ = h.send(mirror.Msg{Type: mirror.TypeClosed, ID: m.ID, Error: msg})
		}
	}()
}

// THE RENDERED VIEW's LOOP, shared by the streams — Claude Code's
// transcript file (tail), opencode's server API (openCodeTail) and Codex's session
// file (codexTail): ONE send, ONE
// ticker, ONE re-resolve cadence, ONE busy marker. Each stream supplies what
// differs: how it (re)starts, how it re-resolves its pane, and how it polls.
type renderedView struct {
	// start sends the opening backfill (a Reset, or a resume marker).
	start func() error
	// reresolve re-reads the pane, every reresolveEvery polls; restarted
	// says it started the view over (and this tick polls nothing more).
	reresolve func(context.Context) (restarted bool, err error)
	// poll reads and sends what is new.
	poll func() error
}

// runView serves v until ctx ends (nil) or v fails.
func (h *hostSide) runView(ctx context.Context, v renderedView) error {
	if err := v.start(); err != nil {
		return err
	}
	t := time.NewTicker(h.c.cfg.ViewPoll)
	defer t.Stop()
	for tick := 1; ; tick++ {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
		if tick%reresolveEvery == 0 {
			restarted, err := v.reresolve(ctx)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			if restarted {
				continue
			}
		}
		if err := v.poll(); err != nil {
			return err
		}
	}
}

// viewSend frames batches as watch m's events, Gen from gen (read at each
// send: a stream that starts over on another conversation changes it).
func (h *hostSide) viewSend(m mirror.Msg, gen func() string) func([]mirror.Msg) error {
	return func(msgs []mirror.Msg) error {
		for _, b := range msgs {
			b.Type, b.ID, b.Gen = mirror.TypeEvents, m.ID, gen()
			if h.c.cfg.NoPromptIndex {
				for i := range b.Events {
					b.Events[i].Line = 0 // an older host names no prompt's place
				}
			}
			// The open's first reply ends its span (trace.go), once it is
			// written: its write is the open's last phase ("send"), and what
			// it cost is on the span — sizes and counts, never its text.
			o := h.openOf(m.ID)
			encoded, wire, err := h.sendSized(b)
			if o != nil {
				attrs := []attribute.KeyValue{attribute.Int("mirror.first_batch_bytes", encoded),
					attribute.Int("mirror.first_batch_events", len(b.Events))}
				if h.wire != nil {
					attrs = append(attrs, attribute.Int64("mirror.first_batch_wire_bytes", wire))
				}
				o.mark("send", attrs...)
				o.annotate(attrs...)
			}
			h.reply(m.ID)
			if err != nil {
				return err
			}
		}
		return nil
	}
}

// stampStatus is send with the time of the status every message was sent in
// (Msg.StatusSince).
func stampStatus(send func([]mirror.Msg) error, since *int64) func([]mirror.Msg) error {
	return func(ms []mirror.Msg) error {
		for i := range ms {
			ms[i].StatusSince = *since
		}
		return send(ms)
	}
}

// sendStatus sends a busy marker at off, with the status's time
// (Msg.StatusSince), when the busy flag OR the
// time moved — a turn that started and ended between two re-resolves moves
// only the time. nudge, when set, is called first: the host's window list
// (which muster checks the status against) is then re-sent now, not at the
// next Refresh, so the list and the stream name the same status together.
func sendStatus(busy *bool, since *int64, nb bool, ns int64, off int64, nudge func(), send func([]mirror.Msg) error) error {
	if nb == *busy && ns == *since {
		return nil
	}
	*busy, *since = nb, ns
	if nudge != nil {
		nudge()
	}
	return send([]mirror.Msg{{Offset: off, Busy: nb, StatusSince: ns}})
}

// errNotClaudeNow ends a view whose pane no longer runs Claude Code.
var errNotClaudeNow = errors.New("Claude Code is not running in this session's active pane")

// tail serves one watch, resolving its pane with pane (claudePaneOf). It
// returns when ctx ends (nil after cancel), or with the reason the view cannot
// continue.
func (h *hostSide) tail(ctx context.Context, pane func(context.Context) (ClaudePane, bool), m mirror.Msg) error {
	// The open's phases (trace.go): nil once it has replied, and then every
	// mark below is a no-op (a restart later on is not part of the open).
	o := h.openOf(m.ID)
	p, ok := pane(ctx)
	if !ok {
		return errNotClaudeNow
	}
	o.mark("resolve")
	var (
		f    *os.File
		off  int64
		busy = p.Busy
		// since is the time of the status busy was read from (Msg.StatusSince).
		since = p.StatusSince
		// subs is the view's subagents (subagents.go); nil on a host that
		// does not report them.
		subs     *subagentTracker
		withSubs = h.subagentReport()
		// queue is Claude Code's own input queue (ccqueue.go), and queueSent
		// whether its list has been sent since the view (re)started.
		queue     cctranscript.Queue
		queueSent bool
	)
	defer func() {
		if f != nil {
			_ = f.Close()
		}
	}()
	send := h.viewSend(m, func() string { return p.Gen })
	// sendSubs sends the view's subagent list when it changed since the last
	// one sent (or none was): a message of its own, at the offset the view
	// already has.
	sendSubs := func() error {
		if subs == nil {
			return nil
		}
		list, ok := subs.changed()
		if !ok {
			return nil
		}
		return send([]mirror.Msg{{Offset: off, Busy: busy, StatusSince: since, SubagentList: true, Subagents: list}})
	}
	// observeQueue folds lines into the queue — a queued message is matched by
	// its text, which hostText redacted the same way in both — and sendQueue sends the
	// queue's list when it changed since the last one sent (or none was): a
	// message of its own, at the offset the view already has, redacted.
	//
	// 🔴 WHAT AN EARLIER CLI PROCESS QUEUED IS DROPPED (Queue.DropBefore): the
	// queue dies with its process, nothing in the file says so, and a
	// `--continue` / `--resume` appends to this same file under the same Gen —
	// so the pane's StartedAt is what tells a message still waiting from one
	// that died with the CLI before it.
	observeQueue := func(lines []cctranscript.Line) {
		if queue.Observe(lines) {
			queueSent = false
		}
	}
	sendQueue := func() error {
		if queueSent {
			return nil
		}
		queueSent = true
		return send([]mirror.Msg{{Offset: off, Busy: busy, StatusSince: since, QueuedList: true, Queued: redactQueued(queue.List())}})
	}
	// start (re)opens p's transcript and sends a Reset backfill — or, when the
	// resume names this very transcript at an offset it still has, nothing but
	// a marker that the resume was accepted.
	// opening: this start is the view's open (the first), the only one whose
	// prompt index is traced — a /clear or a restart hours later must not add
	// a span to the open's long-finished trace.
	opening := true
	start := func(resumeGen string, resumeOff int64) error {
		defer func() { opening = false }()
		if f != nil {
			_ = f.Close()
		}
		var err error
		if f, err = os.Open(p.Transcript); err != nil {
			return fmt.Errorf("open the transcript: %w", err)
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		o.mark("open", attribute.Int64("mirror.transcript_bytes", st.Size()))
		resume := resumeGen != "" && resumeGen == p.Gen && resumeOff >= 0 && resumeOff <= st.Size()
		var (
			lines []cctranscript.Line
			next  int64
		)
		// 🔴 THE WINDOW IS READ ON A RESUME TOO: the queue's list is sent on
		// every start (ccqueue.go), so a page that drew one from an earlier
		// socket is told the current one, and the queue is folded from here.
		if lines, next, err = hostText.Backfill(f, st.Size(), mirror.BackfillWindow, mirror.MaxBackfillEvents); err != nil {
			return err
		}
		o.mark("backfill", attribute.Int("mirror.lines", len(lines)), attribute.Int64("mirror.backfill_bytes", min(st.Size(), int64(mirror.BackfillWindow))))
		if withSubs {
			// The subagents' parent signals come from the same window the
			// backfill draws — read on a resume too, which draws none of it,
			// so a card the page already has still learns its result.
			subs = newSubagentTracker(p.Transcript)
			subs.observe(cctranscript.Flatten(lines))
		}
		// The queue starts over with the view. A resume folds only the lines
		// before its offset: the poll reads the rest, and folding a line
		// twice would queue its message twice.
		queue, queueSent = cctranscript.Queue{}, false
		queue.DropBefore(p.StartedAt) // before folding: see observeQueue
		if !resume {
			observeQueue(lines)
		} else {
			observeQueue(linesBefore(lines, resumeOff))
			off = resumeOff
			if err := send([]mirror.Msg{{Offset: off, Busy: busy, StatusSince: since, SubagentList: withSubs}}); err != nil {
				return err
			}
			if err := sendSubs(); err != nil {
				return err
			}
			return sendQueue()
		}
		off = next
		// 🔴 Redacted before it is framed (redact_stream.go).
		redactLines(lines)
		o.mark("redact")
		batches := mirror.BatchLines(lines, next)
		o.mark("frame", attribute.Int("mirror.batches", len(batches)))
		if len(batches) == 0 {
			batches = []mirror.Msg{{Offset: off}}
		}
		// The FIRST batch resets the view; the backfill is one transcript from
		// its window's start, and every batch's offset is in it.
		batches[0].Reset = true
		// And says, before the view draws one Agent call, that this host
		// reports subagents: the calls are then drawn as cards. The list itself
		// follows as its own message.
		batches[0].SubagentList = withSubs
		batches[len(batches)-1].Busy = busy
		batches[len(batches)-1].StatusSince = since
		if err := send(batches); err != nil {
			return err
		}
		if err := sendSubs(); err != nil {
			return err
		}
		if err := sendQueue(); err != nil || h.c.cfg.NoPromptIndex {
			return err
		}
		// Then the prompt index: every prompt in the file up to where the
		// backfill ended (later ones arrive as live events), so the message
		// index can list the ones the window above never loaded.
		//
		// ⚠ A FAILED SCAN COSTS THE INDEX, NOT THE VIEW: the view then lists
		// the prompts it has, as it does for a host that predates the index.
		var pspan trace.Span
		if o != nil && opening {
			_, pspan = telemetry.Start(o.ctx, "host.prompt_index")
		}
		refs, err := hostText.Prompts(f, next)
		if pspan != nil {
			pspan.SetAttributes(attribute.Int("mirror.prompts", len(refs)))
			telemetry.End(pspan, hostReason(err))
		}
		if err != nil {
			h.c.log.Printf("muster-mirror: watch %q: index the prompts: %v", m.Session, err)
			return nil
		}
		redactPrompts(refs)
		refs, more := mirror.BoundPrompts(refs)
		return send([]mirror.Msg{{Offset: off, Busy: busy, StatusSince: since, PromptIndex: true, Prompts: refs, PromptsMore: more}})
	}
	// poll reads and sends what is new in the transcript.
	poll := func() error {
		st, err := f.Stat()
		if err != nil {
			return fmt.Errorf("stat the transcript: %w", err)
		}
		if st.Size() < off {
			// Truncated or replaced in place: start over.
			return start("", 0)
		}
		for off < st.Size() {
			lines, next, err := hostText.ReadLines(f, off, st.Size(), readChunk)
			if err != nil {
				return fmt.Errorf("read the transcript: %w", err)
			}
			if next == off {
				break // a partial line: the rest arrives on a later poll
			}
			if subs != nil {
				subs.observe(cctranscript.Flatten(lines))
			}
			observeQueue(lines)
			// 🔴 Redacted before it is framed (redact_stream.go).
			redactLines(lines)
			batches := mirror.BatchLines(lines, off)
			off = next
			if len(batches) == 0 {
				// Lines with nothing to draw (attachments, hook records, a
				// queue operation): the queue's list, if it moved, still goes.
				if err := sendQueue(); err != nil {
					return err
				}
				continue
			}
			// The last batch's resume point is past every consumed line,
			// including trailing ones that drew nothing.
			batches[len(batches)-1].Offset = off
			for i := range batches {
				batches[i].Busy, batches[i].StatusSince = busy, since
			}
			if err := send(batches); err != nil {
				return err
			}
			// After the batch: a queued message Claude took is drawn as its
			// prompt before it leaves the queued list.
			if err := sendQueue(); err != nil {
				return err
			}
		}
		return nil
	}
	return h.runView(ctx, renderedView{
		start: func() error { return start(m.Gen, m.Offset) },
		reresolve: func(ctx context.Context) (bool, error) {
			np, ok := pane(ctx)
			if !ok {
				return false, errNotClaudeNow
			}
			if np.Gen != p.Gen || np.Transcript != p.Transcript {
				// /clear, a restart, a resumed session: a different transcript.
				p, busy, since = np, np.Busy, np.StatusSince
				return true, start("", 0)
			}
			if np.StartedAt != p.StartedAt {
				// The same transcript, written by a NEW CLI process (`--continue`
				// in the same pane): what the last one queued is gone.
				p.StartedAt = np.StartedAt
				if queue.DropBefore(p.StartedAt) {
					queueSent = false
				}
				if err := sendQueue(); err != nil {
					return false, err
				}
			}
			if !np.Busy && (np.Busy != busy || np.StatusSince != since) {
				// 🔴 THE LINES BEFORE THE STATUS: whatever the transcript holds now
				// is sent before the marker, so a turn's last reply — in the file
				// by the time its idle status is — never reaches muster after the
				// turn end it belongs to (suggested replies read it there). Without
				// this a re-resolve tick sent the marker first and the poll the
				// reply after it (seen in the browser suite). Only on the way to a
				// non-busy status: on the way to busy, lines read now belong to the
				// new turn and must not go out labelled with the old idle.
				if err := poll(); err != nil {
					return false, err
				}
			}
			// 🔴 THE LIST IS NUDGED ONLY TOWARD IDLE: a turn end needs muster's
			// list to name the turn's own idle soon (suggested replies wait for
			// it); a busy or WAITING status does not, and nudging those changed
			// what the send queue sees — muster would hear of a permission prompt
			// it otherwise learns of only from the host's refusal at the moment
			// of typing (#255's prompt guard and its backoff,
			// e2e/tests/send-queue.spec.ts "a prompt that opened after the host
			// last reported").
			var nudge func()
			if np.Status == mirror.StatusIdle {
				nudge = h.nudge
			}
			if err := sendStatus(&busy, &since, np.Busy, np.StatusSince, off, nudge, send); err != nil {
				return false, err
			}
			// The subagents' own files move without the parent's: read them
			// on the re-resolve cadence.
			return false, sendSubs()
		},
		poll: poll,
	})
}

// linesBefore is the lines that end at or before off.
func linesBefore(lines []cctranscript.Line, off int64) []cctranscript.Line {
	for i, l := range lines {
		if l.End > off {
			return lines[:i]
		}
	}
	return lines
}

// redactQueued is Claude Code's queued messages as the wire carries them:
// each redacted as a prompt's text is (redact_stream.go), then bounded
// (mirror.NormalizeQueued).
func redactQueued(list []string) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, redactText(s))
	}
	return mirror.NormalizeQueued(out)
}

// paneBackend is the backend's PaneBackend, when it has one AND this
// connection speaks v2 (paste does not exist on v1).
func (h *hostSide) paneBackend() (PaneBackend, bool) {
	if h.version < 2 {
		return nil, false
	}
	return PaneOf(h.c.cfg.Backend)
}

// panePaste is what this host advertises as Msg.PanePaste: it accepts a paste
// into a session's active pane whatever runs there. Only an -interactive host
// whose backend can do it — a read-only host advertises nothing it would
// refuse.
func (h *hostSide) panePaste() bool {
	_, ok := h.paneBackend()
	return ok && h.c.cfg.Interactive
}

// paste types m.Text into a pane of m.Session and answers pasted.
//
// 🔴 REFUSED UNLESS THIS HOST OPTED IN (-interactive), whatever muster asks —
// muster refuses it too, and this layer does not depend on it. Then only a
// listed session, and only text that passes mirror.SanitizePaste again.
//
// 🔴 WHICH PANE IS DECIDED HERE, BY WHAT muster ASKED FOR:
//   - without m.AnyPane (the rendered view's send, and every paste an older
//     muster sends): only a pane that runs Claude Code NOW, re-resolved here —
//     a prompt written for Claude is never typed into the shell it left behind;
//   - with m.AnyPane (the Terminal view's composer): the session's active pane
//     whatever runs in it — EXCEPT one the paste guard refuses. Otherwise
//     that is no more than this host already granted by -interactive, which
//     lets the same person type into the same pane.
//
// m.Runtime is ignored on a paste (an older muster's, for a runtime since
// removed): what runs in the pane is read here, never taken from muster.
//
// 🔴 EITHER WAY THE KEYS GO THROUGH THE PASTE GUARD (typeInto, typeIntoTerminal;
// paneguard.go): it refuses a pane whose process tree holds opencode on its
// terminal, a multiplexer client or a process it cannot read — a Claude Code
// pane too, when opencode was started in it. A Codex TUI there refuses the
// rendered view's paste only; the Terminal view types into it.
func (h *hostSide) paste(m mirror.Msg) {
	reply := func(err error) {
		msg := ""
		if err != nil {
			msg = err.Error()
			h.c.log.Printf("muster-mirror: paste into %q%s refused: %v", m.Session, windowSuffix(m.Window), err)
		} else {
			h.c.log.Printf("muster-mirror: pasted a message into %q%s", m.Session, windowSuffix(m.Window))
		}
		_ = h.send(mirror.Msg{Type: mirror.TypePasted, ID: m.ID, Error: msg, Refusal: pasteRefusalOf(err)})
	}
	// 🔴 A PASTE NAMING A DISPATCH (a chief's forward) lands only in the window
	// whose OWN @muster-dispatch equals it: the real bound on forwarding,
	// ahead of BOTH delivery paths (docs/design/chief-dispatch.md 3.10).
	if m.Dispatch != 0 {
		cctx, ccancel := context.WithTimeout(h.ctx, 5*time.Second)
		err := h.checkDispatchPaste(cctx, m)
		ccancel()
		if err != nil {
			h.c.log.Printf("muster-mirror: paste for dispatch %d into %q%s refused: %v", m.Dispatch, m.Session, windowSuffix(m.Window), err)
			_ = h.send(mirror.Msg{Type: mirror.TypePasted, ID: m.ID, Error: err.Error(), Refusal: mirror.PasteRefusalNotMusterWindow})
			return
		}
	}
	if r, ok := runtimeNamed(m.Runtime); ok && !m.AnyPane {
		if gs, ok := r.(gatedSender); ok {
			// The runtime's gated send (opencode_send.go, codex_send.go): its own
			// checks, replies and refusal kinds, through its API or queue — the one
			// deliberate exception to typeInto, which still refuses its panes.
			gs.gatedSend(h, m)
			return
		}
	}
	if !h.c.cfg.Interactive {
		reply(errors.New("this host is read-only (muster-mirror was not started with -interactive)"))
		return
	}
	if err := h.allowed(m); err != nil {
		reply(err)
		return
	}
	text, err := mirror.SanitizePaste(m.Text)
	if err != nil {
		reply(err)
		return
	}
	ctx, cancel := context.WithTimeout(h.ctx, 10*time.Second)
	defer cancel()
	if m.AnyPane {
		pb, ok := h.paneBackend()
		if !ok {
			reply(errors.New("this host cannot paste into a pane"))
			return
		}
		// 🔴 THE TARGET IS A PANE ID, AND THAT IS WHY A PASTE MOVES NOBODY'S
		// WINDOW: paste-buffer -t %<n> needs no client and no current window, so
		// the pane of a window nobody is looking at is reached exactly like the
		// one on screen. A named window's pane is read NOW (hostSide.window).
		pane, ok := "", false
		if m.Window != "" {
			w, err := h.window(ctx, m.Session, m.Window)
			if err != nil {
				reply(err)
				return
			}
			pane, ok = w.Pane, w.Pane != ""
		} else {
			pane, ok = pb.ActivePane(ctx, m.Session)
		}
		if !ok {
			reply(fmt.Errorf("session %q has no active pane to send to", m.Session))
			return
		}
		reply(h.pasteFailed(h.typeIntoTerminal(ctx, pane, func() error { return pb.PastePane(ctx, pane, text) })))
		return
	}
	cb, ok := h.claudeBackend()
	if !ok {
		reply(errors.New("this host cannot see Claude Code panes"))
		return
	}
	p, ok := h.claudePaneOf(cb, m)(ctx)
	if !ok {
		reply(h.notClaudeRefusal(ctx, m))
		return
	}
	// 🔴 THE PASTE GUARD FIRST (guardPane, paneguard.go), then Claude's: a
	// Claude pane with opencode in its foreground shows THAT
	// program's screen, which the Claude prompt guard would misread (no input
	// box) and hold as Claude's. It is the other program's refusal, in its
	// words. typeInto runs the guard again at the moment of typing.
	if err := h.guardPane(ctx, p.Pane); err != nil {
		reply(err)
		return
	}
	// 🔴 THE CLAUDE PROMPT GUARD (claude_guard.go): never into a pane waiting
	// on the person. Checked once here, so a refusal touches nothing (not even
	// this connection's copy-mode), and again immediately before the paste and
	// before its Enter, inside the keys.
	before := func(ctx context.Context) error { return h.claudeReady(ctx, cb, m, p.Pane, true) }
	beforeEnter := func(ctx context.Context) error { return h.claudeReady(ctx, cb, m, p.Pane, false) }
	if err := before(ctx); err != nil {
		reply(err)
		return
	}
	// 🔴 ONLY A CHECKED PASTE: a backend without one is refused — a plain
	// Paste presses an Enter nothing checked.
	cp, ok := capabilityOf[ClaudeCheckedPaster](h.c.cfg.Backend)
	if !ok {
		reply(ErrClaudeUncheckable)
		return
	}
	reply(h.pasteFailed(h.typeInto(ctx, p.Pane, func() error { return cp.PasteChecked(ctx, p, text, before, beforeEnter) })))
}

// notClaudeRefusal is why a rendered-view paste found no Claude Code pane: the
// words of the runtime that runs in the window named, when the paste guard
// knows it (opencode, Codex), else errNotClaudeNow.
func (h *hostSide) notClaudeRefusal(ctx context.Context, m mirror.Msg) error {
	if w, err := h.window(ctx, m.Session, m.Window); err == nil && w.Claude == nil && w.Agent != nil {
		if r, ok := runtimeNamed(w.Agent.Runtime); ok {
			if g, ok := r.(pasteGuard); ok {
				return g.refusal()
			}
		}
	}
	return errNotClaudeNow
}

// leaveCopyModeFor cancels the copy-mode a drag-to-scroll on THIS connection
// put pane in, before a message is pasted into it (scroller.leaveForPaste):
// otherwise the message lands in the program but the pane goes on showing old
// history. Copy-mode the operator entered is never cancelled.
func (h *hostSide) leaveCopyModeFor(pane string) {
	if h.scroller != nil {
		h.scroller.leaveForPaste(pane)
	}
}
