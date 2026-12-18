package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/podagent"
)

// inputLineCLI is a terminal with an INPUT LINE, as the real TUI has one: a
// paste adds its text to the line (after a newline when it already holds
// text), and an Enter submits the whole line as ONE prompt — but only once the
// TUI takes input (ready). Before that the text sits in the line and every
// Enter is lost: the shape a CLI started the same second as the paste showed
// in production. late, when set, has the CLI submit the line by itself that
// long after the paste (a late take).
type inputLineCLI struct {
	t   *testing.T
	srv *server
	dir string

	mu        sync.Mutex
	line      string
	ready     bool
	late      time.Duration
	clearable bool // implements the clear (else ClearUnsent errors)
	pastes    []string
	clears    int
	submitted []string
}

func (c *inputLineCLI) Paste(ctx context.Context, pane paneRef, text string) error {
	c.mu.Lock()
	c.pastes = append(c.pastes, text)
	if c.line != "" {
		c.line += "\n"
	}
	c.line += text
	late := c.late
	c.mu.Unlock()
	if late > 0 {
		// The CLI starts taking the line at once (it leaves the line) and
		// reports it late.
		time.AfterFunc(late/4, func() { c.set(func(c *inputLineCLI) { c.line = "" }) })
		time.AfterFunc(late, func() { c.report(text) })
	}
	return c.Enter(ctx, pane)
}

func (c *inputLineCLI) Enter(context.Context, paneRef) error {
	c.mu.Lock()
	if !c.ready || c.line == "" {
		c.mu.Unlock()
		return nil
	}
	prompt := c.line
	c.line = ""
	c.mu.Unlock()
	c.report(prompt)
	return nil
}

// report is the CLI submitting prompt: its hooks and its transcript.
func (c *inputLineCLI) report(prompt string) {
	c.mu.Lock()
	c.submitted = append(c.submitted, prompt)
	c.mu.Unlock()
	path := filepath.Join(c.dir, "projects", "-data-workspace", fixtureSessionID+".jsonl")
	go func() {
		c.srv.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID, TranscriptPath: path,
			PromptID: fixturePromptID, Prompt: prompt})
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			c.t.Error(err)
			return
		}
		if err := os.WriteFile(path, fixture(c.t, "turn_success_tools_2.1.289.jsonl"), 0o600); err != nil {
			c.t.Error(err)
			return
		}
		c.srv.onHook(hookEvent{Event: "Stop", SessionID: fixtureSessionID, TranscriptPath: path, PromptID: fixturePromptID})
	}()
}

func (c *inputLineCLI) ClearUnsent(_ context.Context, _ paneRef, prompt string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.clearable {
		return false, os.ErrPermission
	}
	first, _, _ := strings.Cut(prompt, "\n")
	if !strings.Contains(c.line, first) {
		return false, nil
	}
	c.clears++
	c.line = ""
	return true, nil
}

func (c *inputLineCLI) Alive(context.Context, paneRef) error { return nil }

func (c *inputLineCLI) set(f func(c *inputLineCLI)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

func (c *inputLineCLI) state() (pastes []string, clears int, submitted []string, line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.pastes...), c.clears, append([]string(nil), c.submitted...), c.line
}

func newInputLine(t *testing.T) (*server, *inputLineCLI) {
	t.Helper()
	dir := t.TempDir()
	bearer, err := resolveBearer(knownHooksToken, "")
	if err != nil {
		t.Fatal(err)
	}
	cli := &inputLineCLI{t: t, dir: dir, clearable: true}
	srv := newServer(serverConfig{Bearer: bearer, ConfigDir: dir, SubmitTimeout: 400 * time.Millisecond,
		TurnTimeout: 5 * time.Second, TranscriptGrace: 200 * time.Millisecond}, cli, newAuthTracker())
	cli.srv = srv
	srv.inputPane = func() (paneRef, bool) { return scriptedPane, true }
	srv.onHook(hookEvent{Event: "SessionStart", SessionID: fixtureSessionID, Source: "startup"})
	return srv, cli
}

// failureCode is a failure body's code.
func failureCode(t *testing.T, body string) string {
	t.Helper()
	for _, part := range []string{`"code":"` + podagent.CodeInputCleared + `"`, `"code":"` + podagent.CodeUnconfirmed + `"`} {
		if strings.Contains(body, part) {
			return strings.TrimSuffix(strings.TrimPrefix(part, `"code":"`), `"`)
		}
	}
	return ""
}

// 🔴 A PROMPT LEFT UNSENT IN THE INPUT LINE IS TAKEN BACK OUT, SO THE NEXT ONE
// IS SUBMITTED ALONE — the same text again (a Retry) or a different one. The
// first send's paste sits in the line of a CLI not yet taking input; at the
// deadline ccd clears it and says so (not_submitted, input_cleared: it did
// not run). The CLI then takes input, and the next send submits exactly its
// own text, once, and is the turn (200). Before the fix the second paste
// joined the first ("a\nb"), which matched neither: a second not_submitted
// while the CLI ran the joined prompt unbound.
func TestAnUnsentPromptIsClearedSoTheNextOneSubmitsAlone(t *testing.T) {
	for _, c := range []struct{ name, first, next string }{
		{"the same text again", "start one throwaway agent", "start one throwaway agent"},
		{"a different message", "start one throwaway agent", "never mind, just say hello"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, cli := newInputLine(t)
			url := gatewayServer(t, srv).URL
			code, body := postResponses(t, url, pinnedDerivation, c.first)
			if code != http.StatusGatewayTimeout || errType(t, body) != failNotSubmitted || failureCode(t, body) != podagent.CodeInputCleared {
				t.Fatalf("first send into a CLI not taking input: %d %s, want 504 not_submitted input_cleared", code, body)
			}
			if _, clears, submitted, line := cli.state(); clears != 1 || line != "" || len(submitted) != 0 {
				t.Fatalf("after the first send: %d clears, line %q, submitted %q", clears, line, submitted)
			}
			cli.set(func(c *inputLineCLI) { c.ready = true })
			code, body = postResponses(t, url, pinnedDerivation, c.next)
			if code != http.StatusOK {
				t.Fatalf("the next send: %d %s, want 200", code, body)
			}
			if _, _, submitted, _ := cli.state(); len(submitted) != 1 || submitted[0] != c.next {
				t.Fatalf("the CLI submitted %q, want the next text once, alone", submitted)
			}
		})
	}
}

// A text the CLI takes LATE — after the deadline, while ccd settles it — is
// this turn's: the turn is bound to it and answers 200, with nothing cleared
// and nothing pasted again.
func TestALateSubmitIsBoundAsTheTurn(t *testing.T) {
	srv, cli := newInputLine(t)
	// The line is empty at the deadline (the CLI is taking it), and the CLI
	// reports it inside the grace.
	cli.set(func(c *inputLineCLI) { c.late = 450 * time.Millisecond })
	code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, "late text")
	if code != http.StatusOK {
		t.Fatalf("a late submit: %d %s, want 200 bound to it", code, body)
	}
	if pastes, clears, submitted, _ := cli.state(); len(pastes) != 1 || len(submitted) != 1 || submitted[0] != "late text" {
		t.Fatalf("pastes %q clears %d submitted %q", pastes, clears, submitted)
	}
}

// A text that is no longer in the line and never reported is UNCONFIRMED — it
// may have run — and the pane is not touched; nor is it when the screen cannot
// be read, or once anything was submitted since the paste.
func TestAnUnconfirmedPromptIsNeverClearedOrCalledUnrun(t *testing.T) {
	srv, cli := newInputLine(t)
	url := gatewayServer(t, srv).URL
	// Gone from the line, never reported (in time).
	cli.set(func(c *inputLineCLI) { c.late = 1200 * time.Millisecond })
	code, body := postResponses(t, url, pinnedDerivation, "vanished text")
	if code != http.StatusGatewayTimeout || failureCode(t, body) != podagent.CodeUnconfirmed {
		t.Fatalf("a vanished text: %d %s, want 504 unconfirmed", code, body)
	}
	if _, clears, _, _ := cli.state(); clears != 0 {
		t.Fatalf("%d clears of a line that did not hold the text", clears)
	}
	// The screen cannot be read: unconfirmed.
	srv2, cli2 := newInputLine(t)
	cli2.set(func(c *inputLineCLI) { c.clearable = false })
	if code, body := postResponses(t, gatewayServer(t, srv2).URL, pinnedDerivation, "unreadable"); code != http.StatusGatewayTimeout ||
		failureCode(t, body) != podagent.CodeUnconfirmed {
		t.Fatalf("an unreadable screen: %d %s, want 504 unconfirmed", code, body)
	}
	// Busy (an operator's own submit came in): never touched.
	srv3, cli3 := newInputLine(t)
	go func() {
		time.Sleep(100 * time.Millisecond)
		srv3.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID, PromptID: "typed-in-the-terminal", Prompt: "something else"})
	}()
	if code, body := postResponses(t, gatewayServer(t, srv3).URL, pinnedDerivation, "busy text"); code != http.StatusGatewayTimeout ||
		failureCode(t, body) != podagent.CodeUnconfirmed {
		t.Fatalf("a busy session: %d %s, want 504 unconfirmed", code, body)
	}
	if _, clears, _, _ := cli3.state(); clears != 0 {
		t.Fatalf("a busy session's line was cleared (%d): an Escape would interrupt its turn", clears)
	}
}

// The input line as the measured screens draw it (inputline.go's header): the
// text between the last two rules, a one-line, a three-line and a collapsed
// paste held; the placeholder, an operator's own words and a screen with no
// input line not.
func TestTheInputLineIsReadFromTheScreen(t *testing.T) {
	rule := strings.Repeat("─", 60)
	screen := func(body string) string {
		return "  ⎿  SessionStart:startup says: hello\n" + rule + "\n" + body + "\n" + rule + "\n  ctx: 0%\n  ⏸ manual mode on\n"
	}
	prompt := "start one throwaway agent on the repo, reply hello and stop\nsecond line"
	for _, c := range []struct {
		name, body string
		want       bool
	}{
		{"one line", "❯ start one throwaway agent on the repo, reply hello and stop", true},
		{"wrapped and joined", "❯ start one   throwaway agent on the repo,\n  reply hello and stop", true},
		{"three lines", "❯ start one throwaway agent on the repo, reply hello and stop\n  second line", true},
		{"collapsed", "❯ [Pasted text #1 +39 lines]", true},
		{"placeholder", `❯ Try "fix typecheck errors"`, false},
		{"another's words", "❯ something the operator typed", false},
		{"empty", "❯", false},
	} {
		if got := inputLineHolds(screen(c.body), prompt); got != c.want {
			t.Errorf("%s: holds %v, want %v", c.name, got, c.want)
		}
	}
	if inputLineHolds("no rules here\n❯ start one throwaway agent", prompt) {
		t.Error("a screen with no input line holds the prompt")
	}
	// The LAST pair of rules: a rule in the transcript above is not the line.
	two := rule + "\n❯ start one throwaway agent on the repo, reply hello and stop\n" + rule + "\nreply\n" + screen("❯")
	if inputLineHolds(two, prompt) {
		t.Error("the text above the input line was read as the line")
	}
}
