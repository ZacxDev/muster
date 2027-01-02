package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/podagent"
)

// inputLineCLI is a terminal with an INPUT BOX drawn on a screen, as the real
// TUI has one: a paste adds its text to the box (after a newline when it
// already holds text), and an Enter submits the whole box as ONE prompt — but
// only once the TUI takes input (ready). Before that the text sits in the box
// and every Enter is lost: the shape a CLI started the same second as the
// paste showed in production. Escape twice clears a box; twice on an empty one
// opens the Rewind dialog. onEscape runs at each Escape (n counts from 1), for
// what the CLI does meanwhile; late has the CLI take the box by itself (it
// leaves the box at once, and is reported that long after the paste).
type inputLineCLI struct {
	t   *testing.T
	srv *server
	dir string

	mu        sync.Mutex
	line      string
	ready     bool
	late      time.Duration
	dialog    string // drawn in place of the box ("" none)
	noBox     bool   // the screen shows no input box at all
	unread    bool   // the screen cannot be read
	escapes   int
	armed     bool // one Escape pressed on a box with text
	onEscape  func(n int)
	pastes    []string
	submitted []string
}

func (c *inputLineCLI) Paste(_ context.Context, _ paneRef, text string) error {
	c.mu.Lock()
	c.pastes = append(c.pastes, text)
	if c.line != "" {
		c.line += "\n"
	}
	c.line += text
	late := c.late
	c.mu.Unlock()
	if late > 0 {
		time.AfterFunc(late/4, func() { c.set(func(c *inputLineCLI) { c.line = "" }) })
		time.AfterFunc(late, func() { c.report(text) })
	}
	return c.Enter(context.Background(), paneRef{})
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
func (c *inputLineCLI) report(prompt string) { c.reportHook(prompt, false) }

// reportHook is report, its UserPromptSubmit delivered before it returns when
// sync (the hook already in when ccd next looks).
func (c *inputLineCLI) reportHook(prompt string, sync bool) {
	c.mu.Lock()
	c.submitted = append(c.submitted, prompt)
	c.mu.Unlock()
	path := filepath.Join(c.dir, "projects", "-data-workspace", fixtureSessionID+".jsonl")
	submit := func() {
		c.srv.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID, TranscriptPath: path,
			PromptID: fixturePromptID, Prompt: prompt})
	}
	if sync {
		submit()
	}
	go func() {
		if !sync {
			submit()
		} else {
			// The turn runs a while: busy until its Stop.
			time.Sleep(100 * time.Millisecond)
		}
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

const screenRule = "────────────────────────────────────────────────────────────"

func (c *inputLineCLI) Screen(context.Context, paneRef) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case c.unread:
		return "", errors.New("capture-pane failed")
	case c.noBox:
		return "  ⎿  some output\n  more output\n", nil
	case c.dialog != "":
		return "  ⎿  some output\n" + screenRule + "\n" + c.dialog + "\n", nil
	}
	box := "❯ "
	for i, l := range strings.Split(c.line, "\n") {
		if i == 0 {
			box += l
		} else {
			box += "\n  " + l
		}
	}
	return "  ⎿  some output\n" + screenRule + "\n" + box + "\n" + screenRule + "\n  ctx: 0%\n", nil
}

func (c *inputLineCLI) Escape(context.Context, paneRef) error {
	c.mu.Lock()
	c.escapes++
	n := c.escapes
	switch {
	case c.dialog != "":
	case c.line == "" && c.armed:
		c.dialog = "  Rewind\n  Nothing to rewind to yet.\n  Esc to cancel"
		c.armed = false
	case c.line == "":
		c.armed = true
	case c.armed:
		c.line, c.armed = "", false
	default:
		c.armed = true
	}
	f := c.onEscape
	c.mu.Unlock()
	if f != nil {
		f(n)
	}
	return nil
}

func (c *inputLineCLI) Alive(context.Context, paneRef) error { return nil }

func (c *inputLineCLI) set(f func(c *inputLineCLI)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f(c)
}

func (c *inputLineCLI) state() (pastes []string, escapes int, submitted []string, line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.pastes...), c.escapes, append([]string(nil), c.submitted...), c.line
}

func newInputLine(t *testing.T) (*server, *inputLineCLI) {
	t.Helper()
	old := clearKeyGap
	clearKeyGap = 20 * time.Millisecond
	t.Cleanup(func() { clearKeyGap = old })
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

// failureCode is a failure body's code.
func failureCode(body string) string {
	_, rest, ok := strings.Cut(body, `"code":"`)
	if !ok {
		return ""
	}
	code, _, _ := strings.Cut(rest, `"`)
	return code
}

// 🔴 A PROMPT LEFT UNSENT IN THE INPUT BOX IS TAKEN BACK OUT, SO THE NEXT ONE
// IS SUBMITTED ALONE — the same text again (a Retry) or a different one. At
// the deadline the box holds exactly the text ccd pasted; ccd presses Escape
// twice, finds the box EMPTY, and says input_cleared (it did not run). The
// CLI then takes input, and the next send submits exactly its own text, once,
// and is the turn. Before the fix the second paste joined the first, which
// matched neither: a second not_submitted while the CLI ran the joined prompt.
func TestAnUnsentPromptIsClearedSoTheNextOneSubmitsAlone(t *testing.T) {
	for _, c := range []struct{ name, first, next string }{
		{"the same text again", "start one throwaway agent", "start one throwaway agent"},
		{"a different message", "start one throwaway agent\nand stop", "never mind, just say hello"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, cli := newInputLine(t)
			url := gatewayServer(t, srv).URL
			code, body := postResponses(t, url, pinnedDerivation, c.first)
			if code != http.StatusGatewayTimeout || errType(t, body) != failNotSubmitted || failureCode(body) != podagent.CodeInputCleared {
				t.Fatalf("first send into a CLI not taking input: %d %s, want 504 not_submitted input_cleared", code, body)
			}
			if _, escapes, submitted, line := cli.state(); escapes != 2 || line != "" || len(submitted) != 0 {
				t.Fatalf("after the first send: %d Escapes, box %q, submitted %q", escapes, line, submitted)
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

// A text the CLI takes LATE is this turn's: when it has left the box by the
// deadline, and when its submit lands BETWEEN ccd's two Escapes. Each answers
// 200 bound to it — never unconfirmed, and never "cleared".
func TestALateSubmitIsBoundAsTheTurn(t *testing.T) {
	t.Run("gone from the box by the deadline", func(t *testing.T) {
		srv, cli := newInputLine(t)
		cli.set(func(c *inputLineCLI) { c.late = 450 * time.Millisecond })
		if code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, "late text"); code != http.StatusOK {
			t.Fatalf("%d %s, want 200 bound to it", code, body)
		}
		if _, escapes, submitted, _ := cli.state(); escapes != 0 || len(submitted) != 1 {
			t.Fatalf("%d Escapes, submitted %q", escapes, submitted)
		}
	})
	t.Run("submitted between the Escapes", func(t *testing.T) {
		srv, cli := newInputLine(t)
		cli.set(func(c *inputLineCLI) {
			c.onEscape = func(n int) {
				if n == 1 { // the CLI takes the box after the first Escape; its hook is in
					c.set(func(c *inputLineCLI) { c.line = "" })
					c.reportHook("between the escapes", true)
				}
			}
		})
		code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, "between the escapes")
		if code != http.StatusOK {
			t.Fatalf("%d %s, want 200 bound to the late submit", code, body)
		}
		if _, escapes, _, _ := cli.state(); escapes != 1 {
			t.Fatalf("%d Escapes, want 1 (no Escape once the turn began)", escapes)
		}
	})
}

// 🔴 NOTHING THAT SAYS A TURN MAY HAVE BEGUN IS EVER "CLEARED" (so no Retry is
// offered): the CLI takes the box at the deadline and a permission prompt
// appears; any other submit arrives; the screen shows no box, or cannot be
// read; the box holds a collapsed paste ccd cannot tell is its own, or
// another's text. Each is unconfirmed, and no Escape follows what started it.
func TestAnUnconfirmedPromptIsNeverCalledCleared(t *testing.T) {
	cases := []struct {
		name     string
		setup    func(c *inputLineCLI, srv *server)
		maxEsc   int
		wantLine string
	}{
		{"taken at the deadline, then a permission prompt", func(c *inputLineCLI, _ *server) {
			c.onEscape = func(n int) {
				if n == 1 {
					c.set(func(c *inputLineCLI) {
						c.line = ""
						c.dialog = "  Do you want to proceed?\n  ❯ 1. Yes\n    2. No\n  Esc to cancel"
					})
				}
			}
		}, 1, ""},
		{"a permission prompt after the second Escape", func(c *inputLineCLI, _ *server) {
			c.onEscape = func(n int) {
				if n == 2 {
					c.set(func(c *inputLineCLI) {
						c.line = ""
						c.dialog = "  Do you want to proceed?\n  ❯ 1. Yes\n    2. No\n  Esc to cancel"
					})
				}
			}
		}, 2, ""},
		{"the box still holds it after both Escapes", func(c *inputLineCLI, _ *server) {
			c.onEscape = func(n int) {
				if n == 2 {
					c.set(func(c *inputLineCLI) { c.line = "unconfirmed text" })
				}
			}
		}, 2, ""},
		{"another submit arrives", func(c *inputLineCLI, srv *server) {
			c.onEscape = func(n int) {
				if n == 1 {
					srv.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID, PromptID: "terminal", Prompt: "other"})
				}
			}
		}, 1, "unconfirmed text"},
		{"no input box on screen", func(c *inputLineCLI, _ *server) { c.noBox = true }, 0, "unconfirmed text"},
		{"the screen cannot be read", func(c *inputLineCLI, _ *server) { c.unread = true }, 0, "unconfirmed text"},
		{"a collapsed paste", func(c *inputLineCLI, _ *server) {
			c.onEscape = nil
			c.line = ""
		}, 0, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, cli := newInputLine(t)
			cli.set(func(c *inputLineCLI) { tc.setup(c, srv) })
			text := "unconfirmed text"
			if tc.name == "a collapsed paste" {
				// The box shows the CLI's collapse, not the text.
				go func() {
					time.Sleep(100 * time.Millisecond)
					cli.set(func(c *inputLineCLI) { c.line = "[Pasted text #1 +39 lines]" })
				}()
			}
			code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, text)
			if code != http.StatusGatewayTimeout || failureCode(body) != podagent.CodeUnconfirmed {
				t.Fatalf("%d %s, want 504 unconfirmed", code, body)
			}
			if _, escapes, _, _ := cli.state(); escapes > tc.maxEsc {
				t.Fatalf("%d Escapes, want at most %d", escapes, tc.maxEsc)
			}
		})
	}
}

// 🔴 ccd NEVER PASTES BESIDE A DRAFT. A box already holding text ccd did not
// type (an operator's draft) is refused before anything is typed: not_ready
// (input_not_empty), nothing pasted, the draft left as it was. An empty box,
// or one showing the CLI's dim suggestion, takes the paste.
func TestADraftInTheBoxIsNeverPastedBeside(t *testing.T) {
	srv, cli := newInputLine(t)
	cli.set(func(c *inputLineCLI) { c.line, c.ready = "half-typed operator draft", true })
	url := gatewayServer(t, srv).URL
	code, body := postResponses(t, url, pinnedDerivation, "the chief's message")
	if code != http.StatusServiceUnavailable || errType(t, body) != failNotReady || failureCode(body) != podagent.CodeInputNotEmpty {
		t.Fatalf("%d %s, want 503 not_ready input_not_empty", code, body)
	}
	if pastes, escapes, _, line := cli.state(); len(pastes) != 0 || escapes != 0 || line != "half-typed operator draft" {
		t.Fatalf("pastes %q, %d Escapes, box %q: the draft was touched", pastes, escapes, line)
	}
	cli.set(func(c *inputLineCLI) { c.line = "" })
	if code, body := postResponses(t, url, pinnedDerivation, "the chief's message"); code != http.StatusOK {
		t.Fatalf("an empty box: %d %s", code, body)
	}
	// The real CLI's dim suggestion is an empty box (ccdialog.InputBox).
	if b := readBox(ghostPane(t)); !b.empty() {
		t.Errorf("the ghost suggestion is read as a draft: %+v", b)
	}
}

// The box is EXACTLY ccd's text, white space folded — not a box that merely
// contains it, and never a collapsed paste.
func TestTheBoxHoldsOnlyExactlyThePastedText(t *testing.T) {
	b := func(text string) boxState { return boxState{found: true, text: text} }
	const p = "start one agent\n  and stop"
	for _, c := range []struct {
		box  boxState
		want bool
	}{
		{b("start one agent\nand stop"), true},
		{b("start one   agent and stop"), true},
		{b("draft start one agent\nand stop"), false},
		{b("[Pasted text #1 +1 lines]"), false},
		{b(""), false},
		{boxState{dialog: "x", found: true, text: p}, false},
		{boxState{text: p}, false},
	} {
		if got := c.box.holds(p); got != c.want {
			t.Errorf("%+v holds: %v, want %v", c.box, got, c.want)
		}
	}
}

// ghostPane is the real CLI's idle pane with its dim suggestion
// (internal/ccdialog testdata).
func ghostPane(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("../../internal/ccdialog/testdata/pane_idle_ghost_2.1.289.ansi")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
