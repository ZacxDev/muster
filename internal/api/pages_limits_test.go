package api

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/http/httptest"
	"strconv"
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

// limitsServer is a Server with pages and uploads on over oneLinkStore, its
// clock fixed at *now.
func limitsServer(t *testing.T, now *time.Time) http.Handler {
	t.Helper()
	var buf bytes.Buffer
	s := New(nil, AuthConfig{HookToken: tokTestHook, UIPassword: "page-limits-operator-pw"}, log.New(&buf, "", 0))
	s.UseExtensions(Extensions{Pages: oneLinkStore{}, Uploads: &uploads.Service{MaxBytes: 1 << 20}})
	s.now = func() time.Time { return *now }
	return s.Handler()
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

// TestAViewerTakes300FeedbackMessagesAMinute: one viewer (a client address) of
// a link sends 300 feedback messages within a minute, the 301st is 429; and a
// link's viewers TOGETHER take 300 (three viewers of 100 each), the 301st
// refused from a fresh viewer who sent nothing yet.
func TestAViewerTakes300FeedbackMessagesAMinute(t *testing.T) {
	feedback := func(h http.Handler, addr string) int {
		code, _ := limitPost(h, pages.FeedbackPathSuffix, "application/json", `{}`, addr)
		return code
	}
	t.Run("one viewer", func(t *testing.T) {
		now := time.Now()
		h := limitsServer(t, &now)
		for i := 1; i <= 300; i++ {
			if code := feedback(h, "198.51.100.12"); code != http.StatusBadRequest {
				t.Fatalf("message %d of 300 within the minute: %d; want past the limit (400)", i, code)
			}
		}
		if code := feedback(h, "198.51.100.12"); code != http.StatusTooManyRequests {
			t.Fatalf("the viewer's 301st message within the minute: %d; want 429", code)
		}
	})
	t.Run("the link's viewers together", func(t *testing.T) {
		now := time.Now()
		h := limitsServer(t, &now)
		for v := 1; v <= 3; v++ {
			addr := "198.51.100." + strconv.Itoa(20+v)
			for i := 1; i <= 100; i++ {
				if code := feedback(h, addr); code != http.StatusBadRequest {
					t.Fatalf("viewer %d message %d (under the link's 300): %d", v, i, code)
				}
			}
		}
		if code := feedback(h, "198.51.100.30"); code != http.StatusTooManyRequests {
			t.Fatalf("the link's 301st message this minute, from a fresh viewer: %d; want 429", code)
		}
	})
}
