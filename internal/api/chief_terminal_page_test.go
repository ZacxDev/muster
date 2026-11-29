package api

import (
	"html"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// THE CHIEF'S TERMINAL VIEW SHOWS THE SESSION ITS RENDERED VIEW SHOWED
// (an operator report: "when I went to the terminal view, it wasn't
// there. It was looking at the wrong session within Chief").
//
// These are HTTP-level, through the real mux, over the live session set
// (chief_terminal_fakes_test.go), and use nothing this change added — so they
// run unchanged against the code before it.

// chiefTermGet GETs path as a signed-in browser, not following a redirect.
func chiefTermGet(t *testing.T, s *Server, base, path string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Cookie", sessionCookieFor(s))
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// TestTheChiefsTerminalPageIsTheNamedSessions: the Terminal page of the
// chief's side chat 159 opens its socket on THAT session (data-session), its
// Rendered link goes back to that session, and a message typed in its composer
// is that session's turn. Red at origin/main 0e397198: the page carried no
// session at all, and its Rendered link named the chief's LATEST session.
func TestTheChiefsTerminalPageIsTheNamedSessions(t *testing.T) {
	s, ts := chiefTerminalServer(t, newFakeTerminal())
	resp, body := chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?session=159")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	for _, want := range []string{
		`data-session="159"`,               // the socket's session
		`href="/agents/chief?session=159"`, // Rendered: the same session
		`name="session" value="159"`,       // the composer's turn
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the Terminal page of session 159 lacks %s", want)
		}
	}
	// The chief's LATEST session (161, what the old Rendered link named) is
	// named nowhere on the page.
	if strings.Contains(body, "session=161") {
		t.Error("the Terminal page of session 159 names session 161")
	}
}

// TestTheChiefsBareTerminalOpensTheChatPagesSession: a bare Terminal
// (an old link) is redirected to the session the chat page would open —
// the primary here, there being no last-viewed record — so page, socket and
// composer agree on one session. Red at origin/main 0e397198 (200, no session).
func TestTheChiefsBareTerminalOpensTheChatPagesSession(t *testing.T) {
	s, ts := chiefTerminalServer(t, newFakeTerminal())
	resp, body := chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?notice=sent")
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("status %d, want 303 to the named session: %.200s", resp.StatusCode, body)
	}
	loc := resp.Header.Get("Location")
	if !strings.HasPrefix(loc, "/agents/chief/terminal?") || !strings.Contains(loc, "session=154") || !strings.Contains(loc, "notice=sent") {
		t.Errorf("Location %q, want the primary (154)'s Terminal, keeping notice=sent", loc)
	}
}

// TestAnOpencodeChiefSessionsTerminalSaysItHasNone: the operator's own
// session (161, opencode) runs in no tmux pane. Its Terminal says so instead
// of showing another session's CLI under its name. Red at origin/main
// 0e397198 (the page offered to attach, and attached the pod's first CLI).
func TestAnOpencodeChiefSessionsTerminalSaysItHasNone(t *testing.T) {
	s, ts := chiefTerminalServer(t, newFakeTerminal())
	resp, body := chiefTermGet(t, s, ts.URL, "/agents/chief/terminal?session=161")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	// On the #term element itself: the page's script names the attribute too,
	// so a bare substring would match on any Terminal page.
	if !regexp.MustCompile(`<div id="term"[^>]*\sdata-unavailable[\s=>]`).MatchString(body) {
		t.Error("the opencode session's Terminal would open a socket (#term carries no data-unavailable)")
	}
	if !strings.Contains(html.UnescapeString(body), "This OpenRouter chat doesn't have a terminal view yet. Its conversation is in the Rendered view.") {
		t.Error("the opencode session's Terminal does not say why it has no terminal")
	}
}
