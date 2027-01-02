package api

import (
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/ui"
)

// Audit round 2, through the real queue route and a real Postgres (sqFixture):
// a queue refusal answered with a redirect slides nothing (the refuse
// closures' stepup.Abandon), and a queue post the gate admitted is queued under
// a stamp read on the gate's own clock reading (stepup.GateStamp).

// postQueueNav posts the queue form as a browser navigation (no script), so a
// refusal answers with a redirect.
func postQueueNav(t *testing.T, f *sqFixture, cookie string, text string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, f.ts.URL+ui.SendQueuePath, strings.NewReader(mirrorQueueForm("main", "@1", text).Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Origin", f.ts.URL)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// TestARedirectedQueueRefusalDoesNotSlideTheWindow: the send queue's refuse
// closure. A queue post at 30 minutes passes the gate and is refused for its
// text (a control character), answered to the navigation with a 303; at 61
// minutes the session is stale. Control: the same post with good text,
// queued (also a 303), leaves 61 minutes fresh.
func TestARedirectedQueueRefusalDoesNotSlideTheWindow(t *testing.T) {
	for _, refused := range []bool{true, false} {
		f := newSQFixture(t)
		t0 := time.Unix(time.Now().Add(-30*time.Minute).Unix(), 0)
		clk := &slideClock{t: t0.Add(30 * time.Minute)}
		f.srv.stepUpClock = clk.now
		value := auth.SignSession(f.srv.auth.uiSessionSecret(), t0, sessionTTL)
		text := "queued at thirty minutes"
		if refused {
			text = "bad \x01 text"
		}
		resp := postQueueNav(t, f, sessionCookieName+"="+value, text)
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("refused=%v: the queue post answered %d, want a 303", refused, resp.StatusCode)
		}
		if loc := resp.Header.Get("Location"); refused != strings.Contains(loc, "notice="+noticeBadText) {
			t.Fatalf("FIXTURE refused=%v: redirected to %q", refused, loc)
		}
		if got := sessionFresh(f.srv, value, t0, t0.Add(61*time.Minute)); got == refused {
			t.Errorf("refused=%v: fresh at 61 minutes = %v", refused, got)
		}
	}
}

// edgeClock reads first the instant the gate admits at, a second inside the
// window, and every later read past it: the clock moving across the window's
// edge between the gate's read and the next.
type edgeClock struct {
	mu          sync.Mutex
	first, rest time.Time
	reads       int
}

func (c *edgeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	if c.reads == 1 {
		return c.first
	}
	return c.rest
}

// TestAQueuePostAdmittedAtTheWindowsEdgeIsQueued: the gate admits a queue post
// a second before the window ends, and the clock has passed the edge by the
// time the row is stamped. It is queued (204) under the stamp of the gate's
// own reading — never "could not queue" (500), and never a refusal of a post
// the gate let through.
func TestAQueuePostAdmittedAtTheWindowsEdgeIsQueued(t *testing.T) {
	f := newSQFixture(t)
	t0 := time.Unix(time.Now().Add(-59*time.Minute).Unix(), 0)
	clk := &edgeClock{first: t0.Add(time.Hour - time.Second), rest: t0.Add(2 * time.Hour)}
	f.srv.stepUpClock = clk.now
	resp, body := postQueue(t, f.ts, sessionCookieName+"="+auth.SignSession(f.srv.auth.uiSessionSecret(), t0, sessionTTL),
		mirrorQueueForm("main", "@1", "at the edge"))
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("a queue post admitted at the window's edge: %d %q (clock read %d times); want 204", resp.StatusCode, body, clk.reads)
	}
	rows := f.open(t)
	if len(rows) != 1 || !rows[0].StepUpAt.Equal(t0) {
		t.Fatalf("queued %+v; want one row stamped with the sign-in %v", rows, t0)
	}
}
