package mirrorhost

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// CODEX'S PERMISSION HOOK (docs/design/codex-first-class.md, "Approvals and
// questions"). Before Codex shows its own prompt for a command it runs its
// PermissionRequest hook, `muster-mirror codex-hook`, and waits. The hook asks this
// process over a Unix socket, and this process holds it while the owner can answer in
// muster (codex_asks.go).
//
// 🔴 NOTHING BUT THE OWNER'S ANSWER ALLOWS. The hook prints a decision only when this
// process sent one for the very input the hook was given (hookReply.Input). Everything
// else ends in no output and exit status 0, and Codex then asks in its own terminal:
// no socket, a refusal, a wait that ran out, either process killed, a reply that
// cannot be read.
//
// 🔴 WHILE THE HOOK WAITS THE TERMINAL SHOWS NO PROMPT, so it waits only when somebody
// can answer in muster and nobody is at the terminal (hold):
//
//   - muster not connected, or one too old to show the approval; a window not listed,
//     or that shows another conversation: released at once;
//   - somebody typed in, or moved to, this pane within codexAttended: at once;
//   - something muster could only refuse (CodexApproval.Blocked): at once. Codex's own
//     prompt can be allowed too, also from muster's Terminal view, and where Codex would
//     ask nobody it goes on without a wait;
//   - the pane is typed in or moved to while the hook waits: within codexLookEvery;
//   - muster goes away and stays away for codexMusterGrace;
//   - at the latest after codexHold, inside the hook's own limit in Codex.
//
// 🔴 A PROCESS THAT IS THERE AND DOES NOTHING IS NOT ONE THAT WAITS. Suspended, this
// process still accepts a connection and could hold the terminal for as long as the
// hook lives, whatever key is pressed. So it says at once that it heard, then each time
// the wait went round that it still waits, and the hook leaves by itself when that stops.
//
// Released, the prompt is Codex's and is answered in the terminal. muster does not
// answer that one: nothing outside the terminal can (Codex opens no socket for it, and
// its queue takes messages only), and keys are a guess at what is on the screen. Seen
// in a test: with that prompt up, the letters of an ordinary word answered it.
//
// Esc in the terminal while the hook waits stops the turn, and Codex kills the hook
// (SIGKILL): its connection closes, and the approval is withdrawn.

const (
	// codexHookGiveUp is when the hook stops waiting by itself, before Codex would
	// stop it: after 600 seconds, its default and what INSTALL.md sets.
	codexHookGiveUp = 570 * time.Second
	// codexHookConnect bounds the hook reaching this process.
	codexHookConnect = time.Second
	// maxCodexHook bounds what the hook sends, and maxHeldApprovals how many wait.
	maxCodexHook     = 1 << 20
	maxHeldApprovals = 8
)

// hookPeer is who called (unixPeer). A var only for a test on a system that cannot say.
var hookPeer = unixPeer

// The waits. Vars only so a test can shorten them.
var (
	codexHold        = 9 * time.Minute
	codexAttended    = 30 * time.Second
	codexLookEvery   = time.Second
	codexMusterGrace = 15 * time.Second
	// codexHookAck bounds the hook saying that it printed the decision.
	codexHookAck = 3 * time.Second
	// The hook leaves when it does not hear from this process within codexHookHeard,
	// or then for codexHookSilent. A wait says something every codexLookEvery, and
	// what it looks at in between is bounded well inside that.
	codexHookHeard  = 2 * time.Second
	codexHookSilent = 4 * time.Second
)

// hookAsk is what the hook sends, one line.
type hookAsk struct {
	// Token is this host's mirror token: the credential the Claude Code ask hook
	// shows muster, here shown to the process that holds the same one.
	Token string `json:"token"`
	Pane  string `json:"pane"`
	// Input is what Codex gave the hook, as it came.
	Input json.RawMessage `json:"input"`
}

// hookReply is a line of this process's: that it is there (Held), any number of times,
// and last its answer. The hook says one thing back: hookPrinted once it printed a
// decision, or hookLeft when it heard nothing for too long.
type hookReply struct {
	Held     bool   `json:"held,omitempty"`
	Decision string `json:"decision"` // hookAllow, hookDeny, or "" for none
	// Input names the hookAsk.Input decided on (hookInputID).
	Input string `json:"input"`
}

const (
	hookAllow = "allow"
	hookDeny  = "deny"

	hookPrinted = "printed\n"
	hookLeft    = "left\n"
)

func hookInputID(input []byte) string {
	sum := sha256.Sum256(input)
	return hex.EncodeToString(sum[:])
}

// codexDenied is what Codex tells the model of a command the owner refused.
const codexDenied = "The owner refused this, from muster. Do not try it another way without asking them."

// AskCodexHook is the hook's half: it asks the muster-mirror at dir about input and
// writes the owner's decision to out as Codex takes it, or nothing. why is for the
// hook's log.
func AskCodexHook(ctx context.Context, dir, token, pane string, input []byte, out io.Writer) (why error) {
	ctx, cancel := context.WithTimeout(ctx, codexHookGiveUp)
	defer cancel()
	d := net.Dialer{Timeout: codexHookConnect}
	c, err := d.DialContext(ctx, "unix", mirrorpath.CodexHookSocket(dir))
	if err != nil {
		return fmt.Errorf("muster-mirror is not listening: %w", err)
	}
	defer c.Close()
	defer context.AfterFunc(ctx, func() { _ = c.Close() })()
	b, err := json.Marshal(hookAsk{Token: token, Pane: pane, Input: input})
	if err != nil {
		return err
	}
	if _, err := c.Write(append(b, '\n')); err != nil {
		return err
	}
	rd := bufio.NewReaderSize(c, 4<<10)
	r := hookReply{Held: true}
	for quiet := codexHookHeard; r.Held; quiet = codexHookSilent {
		_ = c.SetReadDeadline(time.Now().Add(quiet))
		line, err := rd.ReadSlice('\n')
		if errors.Is(err, os.ErrDeadlineExceeded) {
			_, _ = c.Write([]byte(hookLeft))
			return fmt.Errorf("muster-mirror said nothing for %s", quiet)
		}
		if err != nil {
			return fmt.Errorf("muster-mirror ended without an answer: %w", err)
		}
		r = hookReply{}
		if err := json.Unmarshal(line, &r); err != nil {
			return err
		}
	}
	if r.Decision == "" {
		return errors.New("no answer from muster")
	}
	// 🔴 The answer is for this command or it is none.
	if r.Input != hookInputID(compactJSON(input)) {
		return errors.New("the answer is for another command")
	}
	decision := map[string]any{"behavior": r.Decision}
	switch r.Decision {
	case hookAllow:
	case hookDeny:
		decision["message"] = codexDenied
	default:
		return fmt.Errorf("no such decision: %.20q", r.Decision)
	}
	p, err := json.Marshal(map[string]any{"hookSpecificOutput": map[string]any{"hookEventName": "PermissionRequest", "decision": decision}})
	if err != nil {
		return err
	}
	if _, err := out.Write(append(p, '\n')); err != nil {
		return err
	}
	_, _ = c.Write([]byte(hookPrinted))
	return nil
}

// compactJSON is raw as json.Marshal writes it inside another value, which is how the
// other side reads it: the same bytes on both.
func compactJSON(raw []byte) []byte {
	b, err := json.Marshal(json.RawMessage(raw))
	if err != nil {
		return raw
	}
	return b
}

// ServeCodexHook answers the hook at dir until ctx ends. It returns at once with an
// error when it cannot listen: the terminal then asks, as without muster.
func (c *Client) ServeCodexHook(ctx context.Context, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	// Nobody else may put a socket of their own there.
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	path := mirrorpath.CodexHookSocket(dir)
	// One left by a process that is gone; a live one is another muster-mirror's.
	if old, err := net.DialTimeout("unix", path, codexHookConnect); err == nil {
		_ = old.Close()
		return fmt.Errorf("another muster-mirror listens on %s", path)
	}
	_ = os.Remove(path)
	ln, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return err
	}
	context.AfterFunc(ctx, func() { _ = ln.Close() })
	// The listener counts too: a connection is only ever added while something is
	// counted, so a Wait cannot run beside the first Add.
	c.codexHooks.Add(1)
	go func() {
		defer c.codexHooks.Done()
		for {
			conn, err := ln.Accept()
			if err != nil {
				if ctx.Err() == nil {
					c.log.Printf("muster-mirror: Codex's approval hook is off: %v", err)
				}
				return
			}
			c.codexHooks.Add(1)
			go func() {
				defer c.codexHooks.Done()
				defer conn.Close()
				if err := c.codexHookConn(ctx, conn.(*net.UnixConn)); err != nil {
					c.log.Printf("muster-mirror: a Codex approval is asked in its terminal: %v", err)
				}
			}()
		}
	}()
	return nil
}

// codexHookConn is one hook's connection.
func (c *Client) codexHookConn(ctx context.Context, conn *net.UnixConn) error {
	pid, uid, err := hookPeer(conn)
	if err != nil {
		return err
	}
	if uid != os.Getuid() {
		return errors.New("the caller is another user's")
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	rd := bufio.NewReader(io.LimitReader(conn, maxCodexHook))
	line, err := rd.ReadBytes('\n')
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return nil // `muster doctor`, looking whether this listens
	}
	if err != nil {
		return fmt.Errorf("the hook said nothing that can be read: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	var ask hookAsk
	if err := json.Unmarshal(line, &ask); err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(ask.Token), []byte(c.cfg.Token)) != 1 {
		return errors.New("the caller does not hold this host's mirror token")
	}
	out := &hookWriter{conn: conn}
	out.beat()
	defer out.last(hookReply{})
	h := c.codexAsker()
	if h == nil {
		return errors.New("muster is not connected, or cannot show it")
	}
	src, ok := h.codexSource()
	if !ok {
		return errors.New("this host reads no Codex sessions")
	}
	a, err := h.codexApprovalOf(ctx, pid, ask)
	if err != nil {
		return err
	}
	out.beat()
	start := time.Now()
	if c.attended(ctx, a.pane, start) {
		src.fell(a)
		return errors.New("somebody is at that terminal")
	}
	if a.form.Approval.Blocked != "" {
		src.fell(a)
		time.AfterFunc(codexFellSettle/2, c.nudgeCurrent)
		return errors.New("muster cannot allow it")
	}
	if !src.hold(a) {
		src.fell(a)
		return errors.New("too many approvals wait already")
	}
	c.nudgeCurrent()
	// The hook says one thing, after it printed a decision; before one, a read that
	// ends is its end.
	said := make(chan string, 1)
	go func() {
		s, _ := rd.ReadString('\n')
		said <- s
	}()
	answer, why := c.waitCodex(ctx, out, said, a, start)
	src.release(a.id)
	if answer == "" && !errors.Is(why, errHookStopped) {
		src.fell(a)
		// The prompt shows a moment after the hook ends.
		time.AfterFunc(codexFellSettle/2, c.nudgeCurrent)
	}
	defer c.nudgeCurrent()
	if answer == "" {
		return why
	}
	err = out.last(hookReply{Decision: answer, Input: hookInputID(ask.Input)})
	if err == nil {
		// What the hook printed is what Codex acts on.
		word := ""
		select {
		case word = <-said:
		case <-time.After(codexHookAck):
		}
		if word != hookPrinted {
			err = errors.New("the hook did not say that it passed the answer on")
		}
	}
	a.took <- err
	return nil
}

// hookWriter writes this process's lines to the hook, all from the one goroutine that
// serves it.
type hookWriter struct {
	conn net.Conn
	done bool
}

func (w *hookWriter) say(r hookReply, within time.Duration) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_ = w.conn.SetWriteDeadline(time.Now().Add(within))
	_, err = w.conn.Write(append(b, '\n'))
	return err
}

// beat says that this process is there and still on it. A hook that cannot be told is
// one that ended, which its connection says too.
//
// 🔴 CALLED BY THE WAIT ITSELF, NEVER FROM A TIMER: a timer would go on saying so while
// the wait hung.
func (w *hookWriter) beat() { _ = w.say(hookReply{Held: true}, time.Second) }

// last says r and nothing after it; a second last says nothing.
func (w *hookWriter) last(r hookReply) error {
	if w.done {
		return nil
	}
	w.done = true
	return w.say(r, codexHookAck)
}

// errHookStopped: Codex ended the hook itself (Esc, or its limit).
var errHookStopped = errors.New("Codex stopped the hook")

// waitCodex waits for the owner's answer to a, as long as it is useful: the answer,
// or why there is none. It tells the hook on out, each time it looked, that it still
// waits. said is the hook's word, or its end.
func (c *Client) waitCodex(ctx context.Context, out *hookWriter, said <-chan string, a *codexApproval, start time.Time) (string, error) {
	none := func(why error) (string, error) {
		// An answer that came as the wait ended counts: the owner was told nothing
		// else yet.
		if !a.close() {
			return <-a.answer, nil
		}
		return "", why
	}
	end := time.NewTimer(codexHold)
	defer end.Stop()
	look := time.NewTicker(codexLookEvery)
	defer look.Stop()
	seen := time.Now()
	for {
		select {
		case d := <-a.answer:
			return d, nil
		case word := <-said:
			if word == hookLeft {
				return none(errors.New("the hook heard nothing from this process for a while"))
			}
			return none(errHookStopped)
		case <-ctx.Done():
			return none(errors.New("muster-mirror is stopping"))
		case <-end.C:
			return none(errors.New("nobody answered in muster"))
		case now := <-look.C:
			if c.codexAsker() != nil {
				seen = now
			} else if now.Sub(seen) >= codexMusterGrace {
				return none(errors.New("muster went away"))
			}
			if c.attended(ctx, a.pane, start) {
				return none(errors.New("somebody came to that terminal"))
			}
			out.beat() // everything a wait looks at was just looked at
		}
	}
}

// PaneActivity is a backend that knows when a person last used a pane.
type PaneActivity interface {
	// LastInput is the last time a client that can type and has pane in front of it
	// was used; zero when there is none.
	LastInput(ctx context.Context, pane string) (time.Time, error)
}

// LastInput implements PaneActivity (tmuxPane.LastInput).
func (t Tmux) LastInput(ctx context.Context, pane string) (time.Time, error) {
	return tmuxPane{t: t, id: pane}.LastInput(ctx)
}

// attended reports whether somebody is at pane: it was used at most
// codexAttended before start, or since. A backend that cannot tell counts as
// attended: nobody is left before a terminal that says nothing.
func (c *Client) attended(ctx context.Context, pane string, start time.Time) bool {
	p, ok := capabilityOf[PaneActivity](c.cfg.Backend)
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	at, err := p.LastInput(ctx, pane)
	return err != nil || (!at.IsZero() && at.After(start.Add(-codexAttended)))
}

// codexAsker is the live connection when an approval can be answered over it.
func (c *Client) codexAsker() *hostSide {
	c.curMu.Lock()
	defer c.curMu.Unlock()
	if c.cur == nil || !c.cur.codexAsks || !c.cur.codexAnswer() {
		return nil
	}
	return c.cur
}

// nudgeCurrent sends the listing now, on the live connection.
func (c *Client) nudgeCurrent() {
	c.curMu.Lock()
	h := c.cur
	c.curMu.Unlock()
	if h != nil {
		h.nudge()
	}
}

// codexApprovalOf is what the hook that process pid is asks, once it is proved to be
// the hook of a Codex window muster lists, about the conversation that window shows.
func (h *hostSide) codexApprovalOf(ctx context.Context, pid int, ask hookAsk) (*codexApproval, error) {
	var in codexHookInput
	if err := json.Unmarshal(ask.Input, &in); err != nil {
		return nil, err
	}
	if in.Event != "PermissionRequest" {
		return nil, fmt.Errorf("not an approval: %.40q", in.Event)
	}
	wl, ok := WindowListerOf(h.c.cfg.Backend)
	if !ok {
		return nil, errors.New("this host does not list windows")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	all, err := wl.Windows(ctx)
	if err != nil {
		return nil, err
	}
	for _, w := range all {
		ag := w.Agent
		if w.Pane != ask.Pane || ag == nil || ag.Runtime != mirror.RuntimeCodex || ag.Codex == nil {
			continue
		}
		// 🔴 The pane is the caller's word; that Codex started it is the kernel's.
		if tui, _, ok := codexAbove(ag.Codex.proc(), pid); !ok || tui != ag.PID {
			return nil, errors.New("the caller is not a hook of the Codex in that pane")
		}
		if err := h.allowed(mirror.Msg{Session: w.Session, Window: w.ID}); err != nil {
			return nil, err
		}
		if ag.Gen == "" || !ag.Codex.speaksFor(ag.Gen, in.Session, in.Agent) {
			return nil, errors.New("that window shows another conversation than the one asking")
		}
		plainly := func(command string) bool {
			// A subagent's calls are in its own file, not in the one shown.
			src, ok := h.codexSource()
			return ok && in.Agent == "" && in.Session == ag.Gen && src.asksPlainly(ag.Transcript, command)
		}
		return newCodexApproval(*ag, in, plainly), nil
	}
	return nil, errors.New("no Codex window of this host is in that pane")
}

// speaksFor reports whether an ask of thread session, or of its subagent agent,
// belongs to conversation shown.
func (p *CodexPane) speaksFor(shown, session, agent string) bool {
	for _, id := range []string{session, agent} {
		for i := 0; i < 8 && id != ""; i++ {
			if id == shown {
				return true
			}
			id = p.Parents[id]
		}
	}
	return false
}
