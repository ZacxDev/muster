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
)

// inputLineCLI is a terminal with an INPUT LINE, as the real TUI has one: a
// paste adds its text to the line (after a newline when the line already
// holds text), and an Enter submits the whole line as ONE prompt — but only
// once the TUI takes input (ready). Before that, the text sits in the line and
// every Enter is lost: the shape a CLI that started the same second as the
// paste showed in production.
type inputLineCLI struct {
	t   *testing.T
	srv *server
	dir string

	mu        sync.Mutex
	line      string
	ready     bool
	pastes    []string
	enters    int
	submitted []string
}

func (c *inputLineCLI) Paste(ctx context.Context, pane paneRef, text string) error {
	c.mu.Lock()
	c.pastes = append(c.pastes, text)
	if c.line != "" {
		c.line += "\n"
	}
	c.line += text
	c.mu.Unlock()
	return c.Enter(ctx, pane)
}

func (c *inputLineCLI) Enter(_ context.Context, _ paneRef) error {
	c.mu.Lock()
	c.enters++
	if !c.ready || c.line == "" {
		c.mu.Unlock()
		return nil
	}
	prompt := c.line
	c.line = ""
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
	return nil
}

func (c *inputLineCLI) Alive(context.Context, paneRef) error { return nil }

func (c *inputLineCLI) setReady() {
	c.mu.Lock()
	c.ready = true
	c.mu.Unlock()
}

func (c *inputLineCLI) state() (pastes []string, enters int, submitted []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.pastes...), c.enters, append([]string(nil), c.submitted...)
}

func newInputLine(t *testing.T) (*server, *inputLineCLI) {
	t.Helper()
	dir := t.TempDir()
	bearer, err := resolveBearer(knownHooksToken, "")
	if err != nil {
		t.Fatal(err)
	}
	cli := &inputLineCLI{t: t, dir: dir}
	srv := newServer(serverConfig{Bearer: bearer, ConfigDir: dir, SubmitTimeout: 400 * time.Millisecond,
		TurnTimeout: 5 * time.Second, TranscriptGrace: 200 * time.Millisecond}, cli, newAuthTracker())
	cli.srv = srv
	srv.inputPane = func() (paneRef, bool) { return scriptedPane, true }
	srv.onHook(hookEvent{Event: "SessionStart", SessionID: fixtureSessionID, Source: "startup"})
	return srv, cli
}

// 🔴 A RESEND OF A PROMPT THAT NEVER SUBMITTED IS SUBMITTED ALONE, AND IS THE
// TURN. The first send's paste sits in the input line of a CLI not yet taking
// input (not_submitted); the CLI then takes input; the SAME text is sent again.
// ccd presses Enter instead of pasting a second copy, so the CLI submits
// exactly that text once, the turn binds to it, and it answers 200. Before the
// fix the second paste joined the first ("hi\nhi"), which matched neither, and
// the resend was a second not_submitted while the CLI ran the joined prompt.
func TestAResendOfAnUnsentPromptPressesEnterAndIsTheTurn(t *testing.T) {
	srv, cli := newInputLine(t)
	url := gatewayServer(t, srv).URL
	const text = "start one throwaway agent"
	if code, body := postResponses(t, url, pinnedDerivation, text); code != http.StatusGatewayTimeout || errType(t, body) != failNotSubmitted {
		t.Fatalf("first send into a CLI not taking input: %d %s, want 504 not_submitted", code, body)
	}
	cli.setReady()
	code, body := postResponses(t, url, pinnedDerivation, text)
	if code != http.StatusOK {
		t.Fatalf("the resend: %d %s, want 200", code, body)
	}
	pastes, _, submitted := cli.state()
	if len(pastes) != 1 {
		t.Fatalf("pasted %d times (%q): the resend must not paste the text again", len(pastes), pastes)
	}
	if len(submitted) != 1 || submitted[0] != text {
		t.Fatalf("the CLI submitted %q, want the text once, alone", submitted)
	}
}

// A DIFFERENT text after an unsent one is pasted as before (ccd cannot say
// whose the unsent text is, so it never binds a joined prompt): the remembered
// text only ever changes a resend of ITSELF.
func TestADifferentPromptAfterAnUnsentOneIsPasted(t *testing.T) {
	srv, cli := newInputLine(t)
	url := gatewayServer(t, srv).URL
	if code, _ := postResponses(t, url, pinnedDerivation, "first"); code != http.StatusGatewayTimeout {
		t.Fatalf("first send: %d, want 504", code)
	}
	cli.setReady()
	code, body := postResponses(t, url, pinnedDerivation, "second")
	if code != http.StatusGatewayTimeout || errType(t, body) != failNotSubmitted {
		t.Fatalf("a different text: %d %s, want the joined prompt refused as not_submitted", code, body)
	}
	pastes, _, submitted := cli.state()
	if len(pastes) != 2 || len(submitted) != 1 || submitted[0] != "first\nsecond" {
		t.Fatalf("pastes %q submitted %q", pastes, submitted)
	}
}

// The memory is ONE attempt: a resend whose Enter submits nothing (the line
// was lost) is not_submitted again, and the NEXT resend pastes the text.
func TestAnUnsentPromptIsRememberedForOneResendOnly(t *testing.T) {
	srv, cli := newInputLine(t)
	url := gatewayServer(t, srv).URL
	const text = "hello there"
	if code, _ := postResponses(t, url, pinnedDerivation, text); code != http.StatusGatewayTimeout {
		t.Fatalf("first send: %d, want 504", code)
	}
	// The line is lost (the CLI cleared it), and the CLI takes input now.
	cli.mu.Lock()
	cli.line = ""
	cli.mu.Unlock()
	cli.setReady()
	if code, _ := postResponses(t, url, pinnedDerivation, text); code != http.StatusGatewayTimeout {
		t.Fatalf("a resend into an empty line: %d, want 504", code)
	}
	if pastes, _, _ := cli.state(); len(pastes) != 1 {
		t.Fatalf("the first resend pasted (%q): it must press Enter", pastes)
	}
	// That Enter submitted nothing: the next send pastes, and is the turn.
	code, body := postResponses(t, url, pinnedDerivation, text)
	if code != http.StatusOK {
		t.Fatalf("the send after: %d %s, want 200", code, body)
	}
	if pastes, _, submitted := cli.state(); len(pastes) != 2 || strings.Join(submitted, "|") != text {
		t.Fatalf("pastes %q submitted %q", pastes, submitted)
	}
}

// Anything submitted in the meantime (an operator's own prompt in the
// terminal) consumes the input line: the remembered text is forgotten, and a
// resend pastes.
func TestASubmitInTheMeantimeForgetsTheUnsentPrompt(t *testing.T) {
	srv, cli := newInputLine(t)
	url := gatewayServer(t, srv).URL
	const text = "do the thing"
	if code, _ := postResponses(t, url, pinnedDerivation, text); code != http.StatusGatewayTimeout {
		t.Fatalf("first send: %d, want 504", code)
	}
	srv.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID, PromptID: "typed-in-the-terminal", Prompt: "something else"})
	srv.onHook(hookEvent{Event: "Stop", SessionID: fixtureSessionID, PromptID: "typed-in-the-terminal"})
	cli.mu.Lock()
	cli.line = ""
	cli.mu.Unlock()
	cli.setReady()
	if code, body := postResponses(t, url, pinnedDerivation, text); code != http.StatusOK {
		t.Fatalf("the resend: %d %s, want 200", code, body)
	}
	if pastes, _, _ := cli.state(); len(pastes) != 2 {
		t.Fatalf("pasted %d times (%q): after a submit in the meantime the resend pastes", len(pastes), pastes)
	}
}
