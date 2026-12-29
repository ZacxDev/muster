package mirrorhost

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"

	"github.com/ZacxDev/muster/internal/codexhost"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/redact"
)

// THE GATED SEND TO CODEX, HOST HALF (docs/design/codex-first-class.md): a
// message muster sends to a Codex window is handed to Codex's own queue command
// (`codex queue`), which the TUI in the window takes it from as its next turn.
// It is never typed: the paste guard keeps refusing keys into a Codex pane but
// for the Terminal view's.
//
// 🔴 EVERY CHECK IS MADE HERE AGAIN, whatever muster checked, at the moment of
// sending (sendCodex): this host sends to Codex (codexSend), the window is
// listed, the text is a paste muster sends, the window's pane, re-resolved NOW,
// shows the very conversation muster named and its binding is verified
// (CodexSource.titleSays), that conversation is idle since exactly the status
// time muster decided on, the message is no Codex command and holds no secret.
//
// 🔴 CODEX TAKES NO ID FROM ITS CALLER, SO A REPEAT IS A SECOND MESSAGE. Once the
// command has been started nothing here says "not sent" without Codex's own word
// for it, and nothing here tries again: the answer is unconfirmed.

// codexSendTimeout bounds the host's whole send, the wait for the message to
// appear in the conversation included, well inside muster's wait (mirror's
// codexPasteTimeout). A var only so a test can shorten it.
var codexSendTimeout = 15 * time.Second

// codexSeenEvery is how often the session file is read for the message.
const codexSeenEvery = 200 * time.Millisecond

// gatedSend hands m to the queue of the window's Codex conversation.
func (codexRuntime) gatedSend(h *hostSide, m mirror.Msg) { h.sendCodex(m) }

// codexSend is what this host advertises as Msg.CodexSend.
func (h *hostSide) codexSend() bool {
	return h.version >= 2 && h.c.cfg.Interactive && h.c.cfg.CodexSend
}

// codexRefusal is a refusal of a gated send to Codex, of kind refusal.
type codexRefusal struct{ refusal, why string }

func (e *codexRefusal) Error() string { return e.why }

// codexThreadID is a Codex thread's id. `codex queue --thread` takes a NAME too,
// so nothing else is ever passed to it.
var codexThreadID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// codexSending holds the conversations a send is under way to: until the message
// appears, the file still says idle.
type codexSending struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (s *codexSending) begin(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ids[id] {
		return false
	}
	if s.ids == nil {
		s.ids = map[string]bool{}
	}
	s.ids[id] = true
	return true
}

func (s *codexSending) end(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.ids, id)
}

// sendCodex delivers paste m and answers pasted.
func (h *hostSide) sendCodex(m mirror.Msg) {
	thread, queued, err := h.deliverCodex(m)
	out := mirror.Msg{Type: mirror.TypePasted, ID: m.ID}
	if err != nil {
		out.Error = err.Error()
		var cr *codexRefusal
		if errors.As(err, &cr) {
			out.Refusal = cr.refusal
		}
		h.c.log.Printf("muster-mirror: codex send to %q%s: %v", m.Session, windowSuffix(m.Window), err)
	} else {
		// 🔴 AUDIT LINE: which conversation and queue entry, never the text.
		h.c.log.Printf("muster-mirror: sent a message to Codex conversation %s in %q%s (queue entry %s)", thread, m.Session, windowSuffix(m.Window), queued)
		h.nudge() // it is working now
	}
	_ = h.send(out)
}

// deliverCodex makes every check and runs the command: the conversation and the
// queue entry's id once the message is IN the conversation, else why not.
func (h *hostSide) deliverCodex(m mirror.Msg) (thread, queued string, err error) {
	no := func(refusal, why string) (string, string, error) { return "", "", &codexRefusal{refusal, why} }
	if !h.codexSend() {
		return no(mirror.PasteRefusalCodexOff, mirror.PasteRefusedCodexOffText)
	}
	if err := h.allowed(m); err != nil {
		return "", "", err
	}
	text, err := mirror.SanitizePaste(m.Text)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(h.ctx, codexSendTimeout)
	defer cancel()
	wi, err := h.window(ctx, m.Session, m.Window)
	if err != nil {
		return "", "", err
	}
	ag := wi.Agent
	if wi.Claude != nil || ag == nil || ag.Runtime != mirror.RuntimeCodex || ag.Codex == nil || !codexThreadID.MatchString(ag.Gen) {
		return no(mirror.PasteRefusalCodexUnbound, mirror.PasteRefusedCodexUnboundText)
	}
	// 🔴 ONLY A VERIFIED BINDING, AND ONLY THE CONVERSATION MUSTER NAMED.
	r, _ := mirror.LookupRuntime(ag.Runtime)
	// A question whose turn is over holds up nothing (CodexSource.asks).
	status, since := ag.Status, ag.StatusSince
	if ag.Pending != nil && ag.Pending.TurnOver > 0 {
		status, since = mirror.StatusIdle, ag.Pending.TurnOver
	}
	switch {
	case ag.Bind != mirror.AgentBindVerified:
		return no(mirror.PasteRefusalCodexUnbound, r.Gated.BindWords(ag.Bind))
	case m.AgentSession != ag.Gen:
		return no(mirror.PasteRefusalCodexMoved, mirror.PasteRefusedCodexMovedText)
	case status == mirror.StatusWaiting || (ag.Pending != nil && ag.Pending.TurnOver == 0):
		return no(mirror.PasteRefusalCodexNotIdle, mirror.PasteRefusedCodexWaitingText)
	case status == mirror.StatusBusy:
		return no(mirror.PasteRefusalCodexNotIdle, mirror.PasteRefusedCodexBusyText)
	case status != mirror.StatusIdle || since <= 0 || since != m.Since:
		return no(mirror.PasteRefusalCodexNotIdle, mirror.PasteRefusedCodexUnknownText)
	case codexCommand(text):
		return no(mirror.PasteRefusalCodexSlash, mirror.PasteRefusedCodexSlashText)
	case codexExposes(text):
		return no(mirror.PasteRefusalCodexSecret, mirror.PasteRefusedCodexSecretText)
	}
	queued, err = h.queueToCodex(ctx, *ag, text, false)
	if err != nil {
		return "", "", err
	}
	return ag.Gen, queued, nil
}

// queueToCodex hands text to the queue of the conversation ag shows and is the queue
// entry's id, once the message is IN the conversation. later: the turn it would run
// after still goes on, so Codex's word that it holds the message is enough. The
// caller has checked that text may go to that conversation.
func (h *hostSide) queueToCodex(ctx context.Context, ag AgentPane, text string, later bool) (string, error) {
	no := func(refusal, why string) (string, error) { return "", &codexRefusal{refusal, why} }
	cmd, err := codexQueueCommand(ctx, ag, text)
	if err != nil {
		h.c.log.Printf("muster-mirror: codex send to conversation %s: process %d: %v", ag.Gen, ag.PID, err)
		return no(mirror.PasteRefusalCodexUnbound, mirror.PasteRefusedCodexUncheckedText)
	}
	if !h.c.codexSending.begin(ag.Gen) {
		return no(mirror.PasteRefusalCodexNotIdle, mirror.PasteRefusedCodexBusyText)
	}
	defer h.c.codexSending.end(ag.Gen)
	// Where the conversation ends now: the message must appear after it.
	st, err := os.Stat(ag.Transcript)
	if err != nil {
		return no(mirror.PasteRefusalCodexUnbound, mirror.PasteRefusedCodexUncheckedText)
	}
	id, err := runCodexQueue(cmd, ag.Gen)
	if err != nil {
		h.c.log.Printf("muster-mirror: codex send to conversation %s: %v", ag.Gen, err)
		var cr *codexRefusal
		if errors.As(err, &cr) {
			return "", cr
		}
		return no(mirror.PasteRefusalCodexUnconfirmed, mirror.CodexNoAnswerText)
	}
	if !later && !codexTook(ctx, ag.Transcript, st.Size(), text) {
		return no(mirror.PasteRefusalCodexUnconfirmed, mirror.CodexNotYetText)
	}
	return id, nil
}

// codexCommandWord is a first word shaped like a Codex command.
var codexCommandWord = regexp.MustCompile(`^/[a-z][a-z0-9_:-]*$`)

// codexCommand reports whether text starts like one of Codex's commands, which
// its queue hands the model as text. Codex lists its commands nowhere a program
// can read, and they change by version, so it goes by the shape: a single
// lower-case word after "/". A longer path (/etc/hosts) is none, nor is a
// directory of this computer (/tmp).
func codexCommand(text string) bool {
	words := strings.FieldsFunc(text, unicode.IsSpace)
	if len(words) == 0 || !codexCommandWord.MatchString(words[0]) {
		return false
	}
	st, err := os.Stat(words[0])
	return err != nil || !st.IsDir()
}

// attachmentLink is the query of the signed link muster writes for an attachment
// (internal/uploads: /f/<id>?exp=&sig=).
var attachmentLink = regexp.MustCompile(`(/f/[A-Za-z0-9_-]{22})\?exp=[0-9]{1,12}&sig=[A-Za-z0-9_-]{43}`)

// codexExposes reports whether text holds a secret, which must not stand on a
// command line. An attachment's link is let through: it opens that one file, and
// only until it expires.
func codexExposes(text string) bool {
	return redact.HasSecretValue(attachmentLink.ReplaceAllString(text, "$1"))
}

// codexQueueCommand is `codex queue` for the conversation ap shows, run by the
// very program its process runs, on the queue that process reads.
//
//   - The program is /proc/<pid>/exe: the kernel's own link, so nothing is
//     looked up on a PATH, a TUI older than the installed codex is handed the
//     message by its own version, and one whose file was replaced since still
//     runs. Only a process of this user, whose program is called codex.
//   - 🔴 NO SHELL, and each value is one argument JOINED TO ITS OPTION
//     ("--message=…"): text that starts with a dash is then never an option
//     (measured: apart, "--help me" is one).
//   - The environment is only HOME, the CODEX_HOME the session file is under and
//     the process's CODEX_SQLITE_HOME, where it says its queue is.
//
// ⚠ There is no other way in: `codex queue` reads no message from its input
// (measured: "-" is sent as a dash). The text (at most mirror.MaxPaste, far under
// Linux's 128 KiB for one argument) is on a command line other users of the
// computer can read while it runs, so a secret is refused before this.
func codexQueueCommand(ctx context.Context, ap AgentPane, text string) (*exec.Cmd, error) {
	dir := filepath.Join(ap.Codex.proc(), strconv.Itoa(ap.PID))
	st, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if own, ok := st.Sys().(*syscall.Stat_t); !ok || int(own.Uid) != os.Getuid() {
		return nil, errors.New("it is another user's process")
	}
	exe := filepath.Join(dir, "exe")
	target, err := os.Readlink(exe)
	if err != nil {
		return nil, err
	}
	if name := filepath.Base(strings.TrimSuffix(target, " (deleted)")); !codexNames[name] {
		return nil, fmt.Errorf("its program is %q, not codex", name)
	}
	b, err := os.ReadFile(filepath.Join(dir, "environ"))
	if err != nil {
		return nil, err
	}
	env := map[string]string{}
	for _, kv := range strings.Split(string(b), "\x00") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			env[k] = v
		}
	}
	home := env["CODEX_HOME"]
	if home == "" && env["HOME"] != "" {
		home = filepath.Join(env["HOME"], ".codex")
	}
	// The home the process names must be the one its session file is in, by its
	// real path: the queue of any other is not the one it reads.
	in, err := filepath.EvalSymlinks(filepath.Join(home, "sessions"))
	if err != nil || !filepath.IsAbs(home) {
		return nil, fmt.Errorf("its Codex home could not be read: %w", errors.Join(err, errors.New("no absolute path")))
	}
	file, err := filepath.EvalSymlinks(ap.Transcript)
	if err != nil || !strings.HasPrefix(file, in+string(filepath.Separator)) {
		return nil, errors.New("its session file is not in its Codex home")
	}
	cmd := exec.CommandContext(ctx, exe)
	cmd.Args = []string{"codex", "queue", "--thread=" + ap.Gen, "--message=" + text}
	cmd.Dir = home
	cmd.Env = []string{"HOME=" + env["HOME"], "CODEX_HOME=" + home}
	if v := env["CODEX_SQLITE_HOME"]; v != "" {
		cmd.Env = append(cmd.Env, "CODEX_SQLITE_HOME="+v)
	}
	cmd.WaitDelay = time.Second
	return cmd, nil
}

// proc is the proc filesystem the pane's process was found in.
func (p *CodexPane) proc() string {
	if p.Proc != "" {
		return p.Proc
	}
	return "/proc"
}

// codexQueued is what `codex queue` prints once it holds a message.
var codexQueued = regexp.MustCompile(`(?m)^Queued message (\S+) for thread (\S+?)\.?$`)

// runCodexQueue runs cmd and is the queue entry's id, once Codex says it holds
// the message for thread. A *codexRefusal says nothing was queued: the program
// did not start, it knows no such command or option (exit status 2), or it knows
// no such conversation. Any other failure may have come after it was.
func runCodexQueue(cmd *exec.Cmd, thread string) (string, error) {
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	if err := cmd.Start(); err != nil {
		return "", errors.Join(err, &codexRefusal{mirror.PasteRefusalCodexFailed, mirror.PasteRefusedCodexFailedText})
	}
	err := cmd.Wait()
	if m := codexQueued.FindStringSubmatch(out.String()); m != nil && m[2] == thread {
		return m[1], nil
	}
	// Codex's own words, for the host's log: never the message.
	said := redact.Secrets(strings.TrimSpace(errOut.String()))
	err = fmt.Errorf("codex queue: %v: %.300q", err, said)
	switch {
	case strings.Contains(said, "no rollout found for thread"):
		return "", errors.Join(err, &codexRefusal{mirror.PasteRefusalCodexGone, mirror.PasteRefusedCodexGoneText})
	case cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 2 && strings.HasPrefix(said, "error: "):
		return "", errors.Join(err, &codexRefusal{mirror.PasteRefusalCodexFailed, mirror.PasteRefusedCodexFailedText})
	}
	return "", err
}

// codexTook waits, until ctx ends, for text to be a message of the conversation
// in the session file at path, after its first off bytes.
func codexTook(ctx context.Context, path string, off int64, text string) bool {
	want := strings.TrimSpace(text)
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	for {
		if st, err := f.Stat(); err == nil {
			var said []string
			if said, off, err = codexhost.Messages(f, off, st.Size()); err != nil {
				return false
			}
			for _, s := range said {
				if strings.TrimSpace(s) == want {
					return true
				}
			}
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(codexSeenEvery):
		}
	}
}
