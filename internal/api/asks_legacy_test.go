package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE ASKS PAGE MOVED FROM /attention TO /asks (asks_legacy.go). Every
// literal below is the contract a phone's old notification and a bookmark
// rely on, so it is pinned as written, never derived from the code under test.

// TestEveryOldAttentionAddressMovesToAsks: every GET under /attention is a
// 301 to the same address under /asks, the rest of the path and the query
// kept (an old ?tab= too: /asks sends it on, below), and the redirect is
// never cached (Cache-Control: no-store — a rollback must not strand a
// browser's cached /attention links on an /asks the older server lacks).
// RED at origin/main: each was served where it was (or 404).
func TestEveryOldAttentionAddressMovesToAsks(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	for _, c := range []struct{ from, to string }{
		{"/attention", "/asks"},
		{"/attention?q=deploy", "/asks?q=deploy"},
		{"/attention?from=agent%3Adeploy-bot", "/asks?from=agent%3Adeploy-bot"},
		{"/attention?tab=drafts", "/asks?tab=drafts"},
		{"/attention?tab=open", "/asks?tab=open"},
		{"/attention?tab=done", "/asks?tab=done"},
		{"/attention?tab=answered&before=1797000000000-12", "/asks?tab=answered&before=1797000000000-12"},
		{"/attention?tab=archived&draft=9", "/asks?tab=archived&draft=9"},
		{"/attention?tab=log&kind=attention_ask", "/asks?tab=log&kind=attention_ask"},
		{"/attention?settled=12", "/asks?settled=12"},
		{"/attention/asks/12", "/asks/asks/12"},
		{"/attention/asks/12?from=push", "/asks/asks/12?from=push"},
		{"/attention/asks/12/attachments/34", "/asks/asks/12/attachments/34"},
		{"/attention/items", "/asks/items"},
		{"/attention/items?part=done&before=9", "/asks/items?part=done&before=9"},
		{"/attention/badge", "/asks/badge"},
		{"/attention/open/ask-12", "/asks/open/ask-12"},
		{"/attention/history?tab=log", "/asks/history?tab=log"},
		{"/attention/log?kind=attention_ask", "/asks/log?kind=attention_ask"},
		{"/attention/drafts?draft=9", "/asks/drafts?draft=9"},
		{"/attention/asker?from=agent%3Adeploy-bot", "/asks/asker?from=agent%3Adeploy-bot"},
	} {
		resp, _ := mirrorGet(t, s, ts, c.from)
		if resp.StatusCode != http.StatusMovedPermanently || resp.Header.Get("Location") != c.to {
			t.Errorf("GET %s: %d to %q, want 301 to %q", c.from, resp.StatusCode, resp.Header.Get("Location"), c.to)
		}
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" {
			t.Errorf("GET %s: Cache-Control %q, want no-store (an uncached 301 is kept indefinitely)", c.from, cc)
		}
	}
	// An old ?tab= for History ends on its tab: the 301, then /asks's own
	// move to History (asksTabDestination).
	for _, c := range []struct{ from, to string }{
		{"/asks?tab=done", "/asks/history?tab=done"},
		{"/asks?tab=answered&before=1797000000000-12", "/asks/history?before=1797000000000-12&tab=done"},
		{"/asks?tab=archived&draft=9", "/asks/history?draft=9&tab=archived"},
		{"/asks?tab=nudges", "/asks/history?tab=nudges"},
		{"/asks?tab=log&kind=attention_ask", "/asks/history?kind=attention_ask&tab=log"},
	} {
		resp, _ := mirrorGet(t, s, ts, c.from)
		if loc := resp.Header.Get("Location"); resp.StatusCode/100 != 3 || loc != c.to {
			t.Errorf("GET %s: %d to %q, want a redirect to %q", c.from, resp.StatusCode, loc, c.to)
		}
	}
	// The new address is the page itself.
	if resp, body := mirrorGet(t, s, ts, "/asks"); resp.StatusCode != http.StatusOK || !strings.Contains(body, `data-testid="attention-page"`) {
		t.Fatalf("GET /asks: %d, want the Asks page", resp.StatusCode)
	}
	// The machine doors keep their addresses: never redirected.
	for _, p := range []string{"/api/attention/summary"} {
		if resp, _ := mirrorGet(t, s, ts, p); resp.StatusCode == http.StatusMovedPermanently {
			t.Errorf("GET %s was redirected", p)
		}
	}
}

// legacyCancelAttention is the empty queue whose every Cancel and Get finds
// no ask.
type legacyCancelAttention struct{ inlineAttention }

func (legacyCancelAttention) Cancel(context.Context, int64) (attention.Ask, error) {
	return attention.Ask{}, attention.ErrNotFound
}

func (legacyCancelAttention) Get(context.Context, int64) (attention.Ask, error) {
	return attention.Ask{}, attention.ErrNotFound
}

// legacyPost posts body to path as a page would (the session, its own
// origin), with header's extra fields, and never follows a redirect.
func legacyPost(t *testing.T, s *Server, ts *httptest.Server, path string, body url.Values, header map[string]string) (int, string, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(body.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", sessionCookieFor(s))
	req.Header.Set("Origin", ts.URL)
	for k, v := range header {
		req.Header.Set(k, v)
	}
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Location"), string(b)
}

// TestAnOldServiceWorkersAnswerGetsItsJSON: a service worker installed
// before the move posts a notification's pressed option to the OLD answer
// route with X-Muster-Push-Answer; it gets the same one word of JSON the new
// route answers (here "gone": no such ask of the presser's), never a
// redirect or a page.
func TestAnOldServiceWorkersAnswerGetsItsJSON(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	ext := s.ext
	ext.Attention = legacyCancelAttention{}
	s.UseExtensions(ext)
	body := url.Values{"option": {"Yes"}}
	push := map[string]string{"X-Muster-Push-Answer": "1"}
	want := `{"id":"41","state":"gone"}`
	for _, p := range []string{"/asks/asks/41/answer", "/attention/asks/41/answer"} {
		code, loc, got := legacyPost(t, s, ts, p, body, push)
		if code != http.StatusNotFound || loc != "" || strings.TrimSpace(got) != want {
			t.Errorf("POST %s (push answer): %d (Location %q) %q, want 404 and %s", p, code, loc, got, want)
		}
	}
}

// TestEveryOldFormRouteIsItsNewTwin: each of the old address's nine form
// routes answers an identical post exactly as its /asks twin does — status,
// body and Location — and none is a redirect or the catch-all GET's 405
// (what a missing alias answers). The posts name no ask that exists.
func TestEveryOldFormRouteIsItsNewTwin(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	ext := s.ext
	ext.Attention = legacyCancelAttention{}
	s.UseExtensions(ext)
	card := map[string]string{"HX-Request": "true", "X-Muster-Asks-Card": "1"}
	for _, p := range []string{
		"/asks/41/answer",
		"/asks/41/cancel",
		"/asks/41/stepup/passkey/options",
		"/asks/41/stepup/passkey/verify",
		"/asks/41/redeliver",
		"/asks/41/job",
		"/wakes/41/retry",
		"/opencode/answer",
		"/chief-slots/41/agents/42/stop",
	} {
		nc, nl, nb := legacyPost(t, s, ts, "/asks"+p, url.Values{"x": {""}}, card)
		oc, ol, ob := legacyPost(t, s, ts, "/attention"+p, url.Values{"x": {""}}, card)
		if oc == http.StatusMethodNotAllowed || oc == http.StatusMovedPermanently || oc == http.StatusPermanentRedirect {
			t.Errorf("POST /attention%s: %d — not taken at the old address", p, oc)
			continue
		}
		if oc != nc || ol != nl || ob != nb {
			t.Errorf("POST /attention%s answered %d %q %.80q; its /asks twin %d %q %.80q", p, oc, ol, ob, nc, nl, nb)
		}
	}
}

// TestAnOldFormPostIsTakenNotRedirected: a POST to an old form route is never
// redirected (a 301 turns a POST into a GET and drops its body): it reaches
// the same handler as its /asks route, answered exactly as that route is. RED
// at origin/main for the /asks half (no such route); the /attention half is
// the invariant the move keeps.
func TestAnOldFormPostIsTakenNotRedirected(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	ext := s.ext
	ext.Attention = legacyCancelAttention{}
	s.UseExtensions(ext)
	post := func(path string) (int, string, string) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+path, strings.NewReader(url.Values{"x": {""}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Cookie", sessionCookieFor(s))
		req.Header.Set("Origin", ts.URL)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("X-Muster-Asks-Card", "1")
		c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Location"), string(b)
	}
	want := ui.AsksCardErrorHTML("No such question.")
	for _, p := range []string{"/asks/asks/41/cancel", "/attention/asks/41/cancel"} {
		code, loc, body := post(p)
		if code != http.StatusNotFound || loc != "" || body != want {
			t.Errorf("POST %s: %d (Location %q) %q, want 404 and the card's refusal, never a redirect", p, code, loc, body)
		}
	}
}

// TestEveryLinkNamesTheNewAddress: the addresses muster writes — a page's
// links, a notification's tap target, a decision's landing — are /asks ones.
// RED at origin/main: each was /attention's.
func TestEveryLinkNamesTheNewAddress(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{askPagePath(12), "/asks/asks/12"},
		{attentionOpenURL("ask-12"), "/asks/open/ask-12"},
		{draftLink(9), "/asks?tab=drafts#draft-9"},
		{draftDecidedLink(9), "/asks/history?tab=archived&draft=9#draft-9"},
		{settledLink(12), "/asks?settled=12#ask-12"},
		{attentionDonePath, "/asks/history?tab=done"},
		{ui.AttentionBadgePath, "/asks/badge"},
	} {
		if c.got != c.want {
			t.Errorf("%q, want %q", c.got, c.want)
		}
	}
	// The side nav's link, and no link to the old address on the page.
	s, ts := attentionServer(t, &fakeMirror{})
	_, page := mirrorGet(t, s, ts, "/asks")
	if !strings.Contains(page, `href="/asks"`) || strings.Contains(page, `"/attention`) {
		t.Errorf("the page still links the old address, or not the new one")
	}
}
