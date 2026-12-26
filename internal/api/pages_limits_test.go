package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// THE SHARE LINK'S PER-MINUTE LIMITS, through the real routes: a person
// answering a page quickly is never held by them. No database: the store
// admits one live link and nothing else is reached, because every request here
// is one the handler refuses (400) right AFTER its limit is taken — so a 400
// means "passed the limit" and a 429 means "held by it". The numbers are
// literal on purpose, never the vars they test.

// oneLinkStore is a pages.Store whose LinkByToken admits every token as one
// live link; any other method is not expected here (the embedded nil Store
// panics).
type oneLinkStore struct{ pages.Store }

func (oneLinkStore) LinkByToken(context.Context, string) (pages.Link, error) {
	return pages.Link{ID: 7101, PageID: 7202, OwnerID: 7303}, nil
}

// Version admits every page and version: the owner's routes read it
// (ownerResponder) before their limit is taken.
func (oneLinkStore) Version(_ context.Context, id int64, v int) (pages.Version, error) {
	return pages.Version{PageID: id, Version: v}, nil
}

// Capabilities is a page granted nothing: the shell and the content routes
// read it for their policy (page_caps.go pagePolicy).
func (oneLinkStore) Capabilities(context.Context, int64) (pages.CapState, error) {
	return pages.CapState{}, nil
}

// limitsServer is a Server with pages and uploads on over oneLinkStore, its
// clock fixed at *now.
func limitsServer(t *testing.T, now *time.Time) http.Handler {
	t.Helper()
	h, _ := limitsServerWith(t, now)
	return h
}

// limitsServerWith is limitsServer and the Server itself (for its session
// cookie).
func limitsServerWith(t *testing.T, now *time.Time) (http.Handler, *Server) {
	t.Helper()
	var buf bytes.Buffer
	s := New(nil, AuthConfig{HookToken: tokTestHook, UIPassword: "page-limits-operator-pw"}, log.New(&buf, "", 0))
	s.UseExtensions(Extensions{Pages: oneLinkStore{}, Uploads: &uploads.Service{MaxBytes: 1 << 20}})
	s.now = func() time.Time { return *now }
	return s.Handler(), s
}

// limitPost POSTs body to the link's route suffix from addr and returns the
// status and Retry-After.
func limitPost(h http.Handler, suffix, contentType, body, addr string) (int, string) {
	r := httptest.NewRequest(http.MethodPost, "/s/"+strings.Repeat("L", 43)+suffix, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	r.RemoteAddr = addr + ":40000"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Header().Get("Retry-After")
}

// TestALinkTakes300ResponsesAMinute: 300 submits through one link within a
// minute all pass its limit, the 301st is 429 (Retry-After 60), and once the
// minute turns the link takes submits again.
func TestALinkTakes300ResponsesAMinute(t *testing.T) {
	now := time.Now()
	h := limitsServer(t, &now)
	submit := func() (int, string) { return limitPost(h, "/submit", "application/json", `{}`, "198.51.100.10") }
	for i := 1; i <= 300; i++ {
		if code, _ := submit(); code != http.StatusBadRequest {
			t.Fatalf("submit %d of 300 within the minute: %d; want past the limit (400)", i, code)
		}
	}
	if code, ra := submit(); code != http.StatusTooManyRequests || ra != "60" {
		t.Fatalf("the 301st submit within the minute: %d (Retry-After %q); want 429, 60", code, ra)
	}
	now = now.Add(time.Minute + time.Second)
	if code, _ := submit(); code != http.StatusBadRequest {
		t.Fatalf("a submit after the minute: %d; want past the limit (400)", code)
	}
}

// TestALinkTakes100FilesAMinute: 100 uploads through one link within a minute
// all pass its limit; the 101st is 429.
func TestALinkTakes100FilesAMinute(t *testing.T) {
	now := time.Now()
	h := limitsServer(t, &now)
	upload := func() (int, string) { return limitPost(h, "/upload", "text/plain", "x", "198.51.100.11") }
	for i := 1; i <= 100; i++ {
		if code, _ := upload(); code != http.StatusBadRequest {
			t.Fatalf("upload %d of 100 within the minute: %d; want past the limit (400)", i, code)
		}
	}
	if code, ra := upload(); code != http.StatusTooManyRequests || ra != "60" {
		t.Fatalf("the 101st upload within the minute: %d (Retry-After %q); want 429, 60", code, ra)
	}
}

// ownerPost POSTs body to the OWNER's route suffix of page 7202, version 1,
// as the signed-in operator from muster's own origin, and returns the status,
// Retry-After and body.
func ownerPost(h http.Handler, s *Server, suffix, contentType, body string) (int, string, string) {
	r := httptest.NewRequest(http.MethodPost, "/pages/7202/versions/1"+suffix, strings.NewReader(body))
	r.Header.Set("Content-Type", contentType)
	r.Header.Set("Cookie", sessionCookieFor(s))
	r.Header.Set("Origin", "http://"+r.Host)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Header().Get("Retry-After"), w.Body.String()
}

// TestTheOwnerTakes300ResponsesAMinute: the OWNER's own submit route (their
// view, signed in) takes 300 submits a minute and refuses the 301st with a
// 429 that speaks to them — not "through this link", which they are not
// using. Their files take 100.
func TestTheOwnerTakes300ResponsesAMinute(t *testing.T) {
	now := time.Now()
	h, s := limitsServerWith(t, &now)
	for i := 1; i <= 300; i++ {
		if code, _, body := ownerPost(h, s, "/submit", "application/json", `{}`); code != http.StatusBadRequest {
			t.Fatalf("the owner's submit %d of 300 within the minute: %d %s; want past the limit (400)", i, code, body)
		}
	}
	code, ra, body := ownerPost(h, s, "/submit", "application/json", `{}`)
	if code != http.StatusTooManyRequests || ra != "60" || strings.Contains(body, "link") ||
		!strings.Contains(body, "You have sent a lot of responses in the last minute. Try again in a minute.") {
		t.Fatalf("the owner's 301st submit within the minute: %d (Retry-After %q) %s", code, ra, body)
	}
	for i := 1; i <= 100; i++ {
		if code, _, body := ownerPost(h, s, "/upload", "text/plain", "x"); code != http.StatusBadRequest {
			t.Fatalf("the owner's upload %d of 100 within the minute: %d %s", i, code, body)
		}
	}
	code, _, body = ownerPost(h, s, "/upload", "text/plain", "x")
	if code != http.StatusTooManyRequests || strings.Contains(body, "link") ||
		!strings.Contains(body, "You have sent a lot of files in the last minute. Try again in a minute.") {
		t.Fatalf("the owner's 101st upload within the minute: %d %s", code, body)
	}
}
