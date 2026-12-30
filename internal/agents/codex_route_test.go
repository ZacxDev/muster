package agents

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ZacxDev/muster/internal/openaiprice"
)

func codexRoute(ctx context.Context) context.Context {
	h := http.Header{}
	h.Set(HeaderCodexSession, "agent:chief:webchat:cx")
	h.Set(HeaderCodexModel, "gpt-6.2-sol")
	return WithTurnRoute(ctx, TurnRoute{Runtime: SessionRuntimeCodex, Header: h})
}

// An image from before Codex answers 404: the turn stops there, and never runs in the
// agent's Claude CLI by another path.
func TestACodexTurnNeverReachesTheClaudeCLI(t *testing.T) {
	seen := map[string]string{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen[r.URL.Path] = r.Header.Get(HeaderCodexSession) + " " + r.Header.Get(HeaderCodexModel)
		http.NotFound(w, r)
	}))
	defer ts.Close()
	ctx := codexRoute(context.Background())
	if _, err := RunToollessTurn(ctx, ts.Client(), ts.URL+"/v1/responses", "tok", "k", "m", "", "hi", nil); !errors.Is(err, ErrCodexUnsupported) || errors.Is(err, ErrResponsesUnsupported) {
		t.Errorf("a 404 on Codex's path: %v", err)
	}
	if _, err := ChatStream(ctx, ts.Client(), ts.URL+"/v1/chat/completions", "tok", "k", "m", nil, nil); !errors.Is(err, ErrCodexUnsupported) {
		t.Errorf("chat completions: %v", err)
	}
	if len(seen) != 1 || seen[CodexResponsesPath] != "agent:chief:webchat:cx gpt-6.2-sol" {
		t.Errorf("the container saw %v", seen)
	}
	if TurnLane(ctx) != "agent:chief:webchat:cx" || !OffClaudeTurn(ctx) {
		t.Errorf("lane %q, off Claude %v", TurnLane(ctx), OffClaudeTurn(ctx))
	}
}

func TestACodexSessionNeedsAModelWithAPrice(t *testing.T) {
	if m, err := ValidateSessionRuntime(SessionRuntimeCodex, " "+openaiprice.DefaultModel+" "); err != nil || m != openaiprice.DefaultModel {
		t.Errorf("%q, %v", m, err)
	}
	for _, bad := range []string{"", "gpt-9", "opus", "openrouter/openai/gpt-6.2-sol", "gpt-6.2-sol-2026-11-02"} {
		if _, err := ValidateSessionRuntime(SessionRuntimeCodex, bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}
