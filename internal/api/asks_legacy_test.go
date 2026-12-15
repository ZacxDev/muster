package api

import (
	"context"
	"io"
	"net/http"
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
// kept — and the page's old ?tab= for History straight to its tab, in one
// hop. RED at origin/main: each was served where it was (or 404).
func TestEveryOldAttentionAddressMovesToAsks(t *testing.T) {
	s, ts := attentionServer(t, &fakeMirror{})
	for _, c := range []struct{ from, to string }{
		{"/attention", "/asks"},
		{"/attention?q=deploy", "/asks?q=deploy"},
		{"/attention?from=agent%3Adeploy-bot", "/asks?from=agent%3Adeploy-bot"},
		{"/attention?tab=drafts", "/asks?tab=drafts"},
		{"/attention?tab=open", "/asks?tab=open"},
		{"/attention?tab=done", "/asks/history?tab=done"},
		{"/attention?tab=answered&before=1797000000000-12", "/asks/history?before=1797000000000-12&tab=done"},
		{"/attention?tab=archived&draft=9", "/asks/history?draft=9&tab=archived"},
		{"/attention?tab=nudges", "/asks/history?tab=nudges"},
		{"/attention?tab=log&kind=attention_ask", "/asks/history?kind=attention_ask&tab=log"},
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

// legacyCancelAttention is the empty queue whose every Cancel finds no ask.
type legacyCancelAttention struct{ inlineAttention }

func (legacyCancelAttention) Cancel(context.Context, int64) (attention.Ask, error) {
	return attention.Ask{}, attention.ErrNotFound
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
