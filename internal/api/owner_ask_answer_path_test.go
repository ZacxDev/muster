package api

import (
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheStripsOwnerCardAnswerPathIsTheAnswerRoute: a session view's chief
// strip answers a stored question card through ui.OwnerAskAnswerPath, which
// must be the Attention view's answer route (askAnswerPath) and nothing else.
func TestTheStripsOwnerCardAnswerPathIsTheAnswerRoute(t *testing.T) {
	for _, id := range []int64{7, 90210} {
		if got, want := ui.OwnerAskAnswerPath(id), askAnswerPath(strconv.FormatInt(id, 10)); got != want {
			t.Errorf("ui.OwnerAskAnswerPath(%d) = %q, want the answer route %q", id, got, want)
		}
	}
}
