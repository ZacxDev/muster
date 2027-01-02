package main

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// TestTheImageRegistersTheStatusLineAsAHook: the image's settings run
// `ccd hook StatusLine` as the CLI's status line, the one way ccd learns the
// context window the CLI runs on (statusline.go). Pinned whole: another
// command (or none) and the meter silently falls back on muster's table.
func TestTheImageRegistersTheStatusLineAsAHook(t *testing.T) {
	got, _ := json.Marshal(readObj(t, imageSettingsTemplate)["statusLine"])
	const want = `{"command":"ccd hook StatusLine","type":"command"}`
	if string(got) != want {
		t.Fatalf("statusLine = %s\nwant         %s", got, want)
	}
}

// TestATurnCarriesTheWindowItsCLIsStatusLineReported: the status line input a
// real CLI sent (recorded, paths replaced) reaches ccd through `ccd hook
// StatusLine`, and the turn's response.completed usage then carries that
// session's window as context_window — 1,000,000 from a 1M session, 200,000
// from a 200k one (two recordings, so a constant cannot pass both). A status
// line from ANOTHER session (a `claude` a tool ran inside this one) gives the
// turn no window, and so does no status line at all: no window, never a guess.
func TestATurnCarriesTheWindowItsCLIsStatusLineReported(t *testing.T) {
	other := strings.Replace(string(fixture(t, "statusline_1m_2.1.289.json")), fixtureSessionID, "99999999-2222-4333-8444-555555555555", 1)
	for _, c := range []struct {
		name, statusLine string
		want             string // the usage's context_window as it appears on the wire, "" for absent
	}{
		{"a 1M session", string(fixture(t, "statusline_1m_2.1.289.json")), `"context_window":1000000`},
		{"a 200k session", string(fixture(t, "statusline_200k_2.1.289.json")), `"context_window":200000`},
		{"another session's status line", other, ""},
		{"no status line", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newScripted(t, cliScript{transcript: fixture(t, "turn_success_tools_2.1.289.jsonl"), stopEvent: "Stop"})
			if c.statusLine != "" {
				code, err := hooks(t, srv).post("StatusLine", c.statusLine)
				if err != nil || code != http.StatusNoContent {
					t.Fatalf("posting the status line: %d %v", code, err)
				}
			}
			code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, "list the workspace")
			if code != http.StatusOK {
				t.Fatalf("turn: %d %s", code, body)
			}
			// The turn's own usage is there either way (the positive control
			// that this response carries usage at all).
			if !strings.Contains(body, `"context_tokens":`) {
				t.Fatalf("the response carries no usage: %s", body)
			}
			if c.want == "" {
				if strings.Contains(body, `"context_window"`) {
					t.Fatalf("a window with none reported for this session: %s", body)
				}
				return
			}
			if !strings.Contains(body, c.want) {
				t.Fatalf("want %s in the response: %s", c.want, body)
			}
		})
	}
}

// TestATurnCarriesTheModelItsCLIsStatusLineReported: the same recorded status
// lines name the CLI's model (model.id), and the turn's response.completed
// usage carries it as model — "claude-opus-5-5[1m]" from the 1M recording,
// "claude-haiku-4-5-20251001" from the 200k one (two recordings, so a
// constant cannot pass both). Another session's status line, or none, gives the
// usage no model: muster then records the session's configured one. RED before
// ccd read model.id: no usage carried a model.
func TestATurnCarriesTheModelItsCLIsStatusLineReported(t *testing.T) {
	other := strings.Replace(string(fixture(t, "statusline_1m_2.1.289.json")), fixtureSessionID, "99999999-2222-4333-8444-555555555555", 1)
	usageOf := regexp.MustCompile(`"usage":\{[^{}]*\}`)
	for _, c := range []struct {
		name, statusLine string
		want             string // the usage's model as it appears on the wire, "" for absent
	}{
		{"a 1M session", string(fixture(t, "statusline_1m_2.1.289.json")), `"model":"claude-opus-5-5[1m]"`},
		{"a 200k session", string(fixture(t, "statusline_200k_2.1.289.json")), `"model":"claude-haiku-4-5-20251001"`},
		{"another session's status line", other, ""},
		{"no status line", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv, _ := newScripted(t, cliScript{transcript: fixture(t, "turn_success_tools_2.1.289.jsonl"), stopEvent: "Stop"})
			if c.statusLine != "" {
				code, err := hooks(t, srv).post("StatusLine", c.statusLine)
				if err != nil || code != http.StatusNoContent {
					t.Fatalf("posting the status line: %d %v", code, err)
				}
			}
			code, body := postResponses(t, gatewayServer(t, srv).URL, pinnedDerivation, "list the workspace")
			if code != http.StatusOK {
				t.Fatalf("turn: %d %s", code, body)
			}
			usage := usageOf.FindString(body)
			// The positive control: this response carries a usage object, and
			// the pattern finds it.
			if !strings.Contains(usage, `"context_tokens":`) {
				t.Fatalf("no usage object found in the response: %s", body)
			}
			if c.want == "" {
				if strings.Contains(usage, `"model"`) {
					t.Fatalf("a model in the usage with none reported for this session: %s", usage)
				}
				return
			}
			if !strings.Contains(usage, c.want) {
				t.Fatalf("want %s in the usage: %s", c.want, usage)
			}
		})
	}
}

// TestAStatusLineChangesNoSessionState:the status line runs on every redraw,
// so it must not move the session: a session awaiting a permission answer
// stays awaiting it, and a busy one stays busy. ⚠ AN INVARIANT GUARD: before
// the status line existed an unknown hook event changed nothing either; it is
// kept so a later case for the event in onHook is a decision, not an accident.
func TestAStatusLineChangesNoSessionState(t *testing.T) {
	srv, _ := newScripted(t, cliScript{})
	srv.onHook(hookEvent{Event: "UserPromptSubmit", SessionID: fixtureSessionID})
	srv.onHook(hookEvent{Event: "Notification", NotificationType: "permission_prompt"})
	if code, err := hooks(t, srv).post("StatusLine", string(fixture(t, "statusline_1m_2.1.289.json"))); err != nil || code != http.StatusNoContent {
		t.Fatalf("posting the status line: %d %v", code, err)
	}
	srv.mu.Lock()
	busy, awaiting := srv.busy, srv.awaitingApproval
	srv.mu.Unlock()
	if !busy || !awaiting {
		t.Fatalf("after a status line: busy %v awaiting approval %v, want both still true", busy, awaiting)
	}
}
