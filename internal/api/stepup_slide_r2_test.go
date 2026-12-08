package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// Audit round 2: the refusal helpers that answer a navigation with a redirect
// (stepup.Abandon's call sites) slide nothing, pinned per kind through the
// session layer. The send queue's refuse closures are driven through the real
// route in stepup_slide_pg_test.go (they need the queue's store).

// sessionFresh reports whether the password-mode session whose cookie value is
// value, signed in at t0, is fresh at at — read from the server's own record.
func sessionFresh(s *Server, value string, t0, at time.Time) bool {
	ctx := stepup.WithSession(stepup.WithAuthTime(context.Background(), t0), stepup.NewSession(&s.stepUpActivity, stepUpCookieKey(value)))
	return stepup.Fresh(ctx, at)
}

// TestARedirectedSendRefusalDoesNotSlideTheWindow: mirrorRefuse. A send posted
// as a navigation at 30 minutes passes the gate (Admit) and is then refused by
// the host — answered with a 303 back to the view, which the session layer
// would read as success. With mirrorRefuse's Abandon, 61 minutes is stale.
// Control: the same send delivered at 30 minutes leaves 61 minutes fresh.
func TestARedirectedSendRefusalDoesNotSlideTheWindow(t *testing.T) {
	for _, refused := range []bool{true, false} {
		fm := &fakeMirror{online: true, interactive: true, v2: &fakeMirrorV2{}}
		if refused {
			fm.v2.pasteErr = mirror.ErrWindowGone
		}
		s, ts := viewServer(t, fm)
		t0 := time.Unix(time.Now().Unix(), 0)
		clk := &slideClock{t: t0.Add(30 * time.Minute)}
		s.stepUpClock = clk.now
		value := auth.SignSession(s.auth.uiSessionSecret(), t0, sessionTTL)
		form := url.Values{"host": {"ws"}, "session": {"main"}, "text": {"hello"}}
		req, _ := http.NewRequest(http.MethodPost, ts.URL+ui.MirrorSendPath, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Cookie", sessionCookieName+"="+value)
		req.Header.Set("Origin", ts.URL)
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != http.StatusSeeOther {
			t.Fatalf("refused=%v: the navigation send answered %d %q; want a 303", refused, resp.StatusCode, body)
		}
		if refused && !strings.Contains(resp.Header.Get("Location"), "notice=") {
			t.Fatalf("FIXTURE: the refused send's redirect carries no notice: %q", resp.Header.Get("Location"))
		}
		if got := sessionFresh(s, value, t0, t0.Add(61*time.Minute)); got == refused {
			t.Errorf("refused=%v: fresh at 61 minutes = %v", refused, got)
		}
	}
}

// TestAFailedAnswerRedirectDoesNotSlideTheWindow: attentionFormFailed, through
// the session layer (withStepUpSlide) with the real response writer: a gated
// answer admitted at 30 minutes and then failed, answered with a 303 to its
// return page, slides nothing. Control: a successful answer's 303.
func TestAFailedAnswerRedirectDoesNotSlideTheWindow(t *testing.T) {
	for _, failed := range []bool{true, false} {
		s, _, _, _ := freshGateServer(t)
		t0 := time.Unix(time.Now().Unix(), 0)
		value := auth.SignSession(s.auth.uiSessionSecret(), t0, sessionTTL)
		r := httptest.NewRequest(http.MethodPost, "/attention/asks/41/answer", strings.NewReader(url.Values{"return": {askPagePath(41)}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		_ = r.ParseForm()
		r = r.WithContext(stepup.WithAuthTime(r.Context(), t0))
		w := httptest.NewRecorder()
		s.withStepUpSlide(w, r, stepUpCookieKey(value), func(w http.ResponseWriter, r *http.Request) {
			if !stepup.Admit(r.Context(), t0.Add(30*time.Minute)) {
				t.Fatal("FIXTURE: the answer was not admitted")
			}
			if failed {
				s.attentionFormFailed(w, r, errReleaseRefused("x"), attention.Ask{})
				return
			}
			http.Redirect(w, r, askPagePath(41), http.StatusSeeOther)
		})
		if w.Code != http.StatusSeeOther {
			t.Fatalf("failed=%v: %d, want a 303", failed, w.Code)
		}
		if got := sessionFresh(s, value, t0, t0.Add(61*time.Minute)); got == failed {
			t.Errorf("failed=%v: fresh at 61 minutes = %v", failed, got)
		}
	}
}
