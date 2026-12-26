package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// THE PAGE VIEWER'S FEEDBACK PILL IS GONE (superseded by the session's own
// chat bar under a page opened in a session's panel). No database: the
// limits fixture's store admits one live link, so a share link's shell is
// served whole and a POST reaches whatever route still answers it.

// TestTheFeedbackRoutesAreGone: POST /s/{token}/feedback and the owner's
// POST /pages/{id}/versions/{v}/feedback route nowhere (404 or 405) — never a
// handler's answer. The sibling submit routes are the control: they still
// reach their handler (400 for an empty body), so a 404 here is not a server
// that routes nothing.
func TestTheFeedbackRoutesAreGone(t *testing.T) {
	now := time.Now()
	h, s := limitsServerWith(t, &now)
	gone := func(code int) bool { return code == http.StatusNotFound || code == http.StatusMethodNotAllowed }

	if code, _ := limitPost(h, "/submit", "application/json", `{}`, "198.51.100.61"); code != http.StatusBadRequest {
		t.Fatalf("CONTROL: a link's submit: %d; want its handler's 400", code)
	}
	if code, _ := limitPost(h, "/feedback", "application/json", `{"text":"link-words-62"}`, "198.51.100.61"); !gone(code) {
		t.Errorf("POST /s/{token}/feedback: %d; want 404 or 405", code)
	}

	if code, _, body := ownerPost(h, s, "/submit", "application/json", `{}`); code != http.StatusBadRequest {
		t.Fatalf("CONTROL: the owner's submit: %d %s; want its handler's 400", code, body)
	}
	if code, _, body := ownerPost(h, s, "/feedback", "application/json", `{"text":"owner-words-63"}`); !gone(code) {
		t.Errorf("POST /pages/{id}/versions/{v}/feedback: %d %s; want 404 or 405", code, body)
	}
}

// TestALinksShellDrawsNoFeedbackPill: the share link's shell draws no
// Feedback pill, panel or strip below the frame, and its script posts to no
// /feedback — the frame fills the shell below the header.
func TestALinksShellDrawsNoFeedbackPill(t *testing.T) {
	now := time.Now()
	h := limitsServer(t, &now)
	r := httptest.NewRequest(http.MethodGet, "/s/"+strings.Repeat("L", 43), nil)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.Contains(body, `<iframe id="page"`) {
		t.Fatalf("CONTROL: the link's shell: %d %.300q", w.Code, body)
	}
	for _, gone := range []string{`data-feedback`, `id="page-feedback`, `/feedback"`, `.fbp{`, `.fbbar{`, `--fbh`, `Feedback on this page`} {
		if strings.Contains(body, gone) {
			t.Errorf("the link's shell still carries %q", gone)
		}
	}
}
