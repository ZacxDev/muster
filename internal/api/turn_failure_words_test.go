package api

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// 🔴 A TURN THE RUNTIME TYPED AS NEVER TAKEN reaches the page in words, with
// Retry and the text exactly as it was sent (attachment lines included: Retry
// sends what was sent). The wire text — "responses HTTP 504: {…not_submitted…
// attach to the pane}" — is what the person used to read. A failure in which a
// model turn may have run (turn_timeout, rate_limited) or an untyped one keeps
// its text and offers no Retry.
func TestAFailedTurnIsSaidInWordsWithRetry(t *testing.T) {
	sent := "start one throwaway agent\n" + "📎 shot.png (image/png) https://files.example.test/a"
	for _, typ := range []string{"not_submitted", "not_ready", "capacity"} {
		err := fmt.Errorf("a turn: %w", &agents.RuntimeError{Status: 504, Type: typ, Message: "attach to the pane"})
		m := wsTurnError(err, sent)
		content, _ := m["content"].(string)
		if m["type"] != "error" || m["retry"] != true || m["text"] != sent {
			t.Errorf("%s: %v, want an error with retry and the sent text", typ, m)
		}
		if content == "" || strings.Contains(content, "HTTP") || strings.Contains(content, "attach to the pane") ||
			!strings.HasSuffix(content, ui.TurnFailedRetryMove) {
			t.Errorf("%s: content %q is not the words", typ, content)
		}
		if m["unsent"] != nil {
			t.Errorf("%s: marked unsent (a busy give-up's shape): %v", typ, m)
		}
	}
	for _, err := range []error{
		&agents.RuntimeError{Status: 504, Type: "turn_timeout"},
		&agents.RuntimeError{Status: 429, Type: "rate_limited"},
		errors.New("the runtime's /v1/responses request timed out"),
	} {
		m := wsTurnError(err, sent)
		if m["retry"] != nil || m["text"] != nil || m["content"] != err.Error() {
			t.Errorf("%v: %v, want its own text and no Retry", err, m)
		}
	}
}
