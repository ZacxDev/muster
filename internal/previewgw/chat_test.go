package previewgw

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// CHAT INSIDE A PREVIEW (chat.go), through the real gateway with the fake
// muster: who the gateway asks muster to mint a chat token for.

func chatPost(id string, h http.Header) http.Header {
	if h == nil {
		h = http.Header{}
	}
	h.Set("Sec-Fetch-Site", "same-origin")
	h.Set("Origin", "https://"+pHost(id))
	return h
}

// TestOnlyAnAdmittedViewerGetsAChatTokenForItsPreview: the page's
// POST /__muster/chat-token is answered only for a viewer the gateway admits
// to that open preview — the owner's cookie (viewer "owner") or a session
// share's (viewer "share:<id>") — and the gateway asks muster with the
// OWNER's plugin token for exactly that preview and its own origin. No
// cookie, a cross-site request and a closed preview ask muster nothing. When
// the preview closes, muster is told once.
func TestOnlyAnAdmittedViewerGetsAChatTokenForItsPreview(t *testing.T) {
	e := newGW(t, gwOpts{})
	_, _, id, code := e.openedPreview(t)
	cookie := ownerCookieOf(t, e.useEntry(t, id, code, "document"))
	mints := func() []string {
		e.fm.mu.Lock()
		defer e.fm.mu.Unlock()
		return append([]string(nil), e.fm.chatMints...)
	}
	// Refused, nothing asked: no cookie; a sibling site's request with the
	// cookie; a GET.
	if a := e.do(t, http.MethodPost, pHost(id), chatTokenPath, chatPost(id, nil), ""); a.status != http.StatusForbidden {
		t.Errorf("no cookie: HTTP %d %s; want 403", a.status, a.body)
	}
	cross := withCookie(cookie)
	cross.Set("Sec-Fetch-Site", "same-site")
	cross.Set("Sec-Fetch-Mode", "cors")
	if a := e.do(t, http.MethodPost, pHost(id), chatTokenPath, cross, ""); a.status != http.StatusForbidden {
		t.Errorf("a same-site request: HTTP %d %s; want 403", a.status, a.body)
	}
	if n := len(mints()); n != 0 {
		t.Fatalf("muster was asked %d times for refused requests", n)
	}
	// The owner: muster is asked for this preview, its origin, viewer owner.
	a := e.do(t, http.MethodPost, pHost(id), chatTokenPath, chatPost(id, withCookie(cookie)), "")
	want := `mpl_owner1 {"origin":"https://` + pHost(id) + `","preview":"` + id + `","viewer":"owner"}`
	if a.status != http.StatusOK || !strings.Contains(a.body, `"token":"mpc_EXAMPLE"`) || len(mints()) != 1 || mints()[0] != want {
		t.Fatalf("the owner: HTTP %d %s, asked %q; want 200 and %q", a.status, a.body, mints(), want)
	}
	// A session share's holder: viewer share:<id>.
	tok := e.shareSession(t, "@1", 41, ShareRead, e.clock.Now().Add(time.Hour))
	u, _, oa := e.openURL(t, tok, `{"preview":"`+id+`"}`)
	if u == "" {
		t.Fatalf("a share's Open: HTTP %d %s", oa.status, oa.body)
	}
	share := cookieNamed(e.useEntry(t, id, entryCodeOf(t, u, id), "document"), SessionShareCookie)
	sh := http.Header{"Cookie": {SessionShareCookie + "=" + share}}
	if a := e.do(t, http.MethodPost, pHost(id), chatTokenPath, chatPost(id, sh), ""); a.status != http.StatusOK ||
		!strings.HasSuffix(mints()[len(mints())-1], `"viewer":"share:41"}`) {
		t.Fatalf("a share's holder: HTTP %d %s, asked %q; want viewer share:41", a.status, a.body, mints())
	}
	// Closing the preview tells muster, with the owner's token.
	if a := e.do(t, http.MethodPost, webHost(), closePath, bearer(e.session(t, "@1")), `{"preview":"`+id+`"}`); a.status != http.StatusOK {
		t.Fatalf("close: HTTP %d %s", a.status, a.body)
	}
	waitFor(t, "muster told the preview closed", func() bool {
		e.fm.mu.Lock()
		defer e.fm.mu.Unlock()
		return len(e.fm.chatCloses) == 1 && e.fm.chatCloses[0] == `mpl_owner1 {"preview":"`+id+`"}`
	})
	n := len(mints())
	if a := e.do(t, http.MethodPost, pHost(id), chatTokenPath, chatPost(id, withCookie(cookie)), ""); a.status != http.StatusNotFound || len(mints()) != n {
		t.Fatalf("after close: HTTP %d, %d more asks; want 404 and none", a.status, len(mints())-n)
	}
}

// TestMusterIsToldOfEveryClosingPreview: a preview closed by a gateway that
// never minted a chat token for it — the state after a gateway restart, which
// forgets what it minted — still tells muster (whose close is idempotent),
// so tokens a previous process minted for it are revoked at once.
func TestMusterIsToldOfEveryClosingPreview(t *testing.T) {
	e := newGW(t, gwOpts{})
	_, _, id, _ := e.openedPreview(t)
	if a := e.do(t, http.MethodPost, webHost(), closePath, bearer(e.session(t, "@1")), `{"preview":"`+id+`"}`); a.status != http.StatusOK {
		t.Fatalf("close: HTTP %d %s", a.status, a.body)
	}
	waitFor(t, "muster told the preview closed, with no chat token minted by this process", func() bool {
		e.fm.mu.Lock()
		defer e.fm.mu.Unlock()
		return len(e.fm.chatCloses) == 1 && e.fm.chatCloses[0] == `mpl_owner1 {"preview":"`+id+`"}`
	})
}
