package api

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestRefusedLLMPathsAreLoggedOnceAMinute: the /llm/ catch-all answers before
// any authentication, so 100 refused requests write ONE log line, not 100
// (each is still refused 404).
func TestRefusedLLMPathsAreLoggedOnceAMinute(t *testing.T) {
	var buf bytes.Buffer
	s := New(nil, AuthConfig{}, log.New(&buf, "", 0))
	for i := 0; i < 100; i++ {
		w := httptest.NewRecorder()
		s.handleLLMOtherPath(w, httptest.NewRequest(http.MethodGet, "/llm/v1/models", nil))
		if w.Code != http.StatusNotFound {
			t.Fatalf("request %d: %d, want 404", i+1, w.Code)
		}
	}
	if n := strings.Count(buf.String(), "llm proxy: refused"); n != 1 {
		t.Fatalf("100 refused /llm/ requests wrote %d log lines, want 1", n)
	}
}
