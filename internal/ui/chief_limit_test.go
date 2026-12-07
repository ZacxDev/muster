package ui

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	g "maragu.dev/gomponents"
)

func renderLimit(t *testing.T, n g.Node) string {
	t.Helper()
	if n == nil {
		return ""
	}
	var b strings.Builder
	if err := n.Render(&b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// TestTheLimitCardOffersOpenRouterOnlyWhereItIsOffered: the card's "Continue
// on OpenRouter" is drawn exactly when the chat's bar offers the chief's
// OpenRouter sessions (internal/api chiefChatBarFor: the admin's chief with
// the spend door on) — never to a member, never in a team's shared room —
// with the picker on its default model, and the reset in UTC.
func TestTheLimitCardOffersOpenRouterOnlyWhereItIsOffered(t *testing.T) {
	now := time.Date(2001, 2, 3, 10, 0, 0, 0, time.UTC)
	claudeLimitNow = func() time.Time { return now }
	t.Cleanup(func() { claudeLimitNow = time.Now })
	content, _ := json.Marshal(ClaudeLimitCard{ResetsAt: now.Add(3*time.Hour + 12*time.Minute + 30*time.Second)})
	admin := &ChiefChatBar{AgentID: 7, SessionID: 31, OpenRouter: true, FallbackModel: "openrouter/vendor-q/model-q9"}
	got := renderLimit(t, claudeLimitCard(string(content), admin, ChatSurfacePage))
	for _, want := range []string{ClaudeFallbackFormAttr, `hx-post="/agents/7/sessions/31/fallback"`, `value="openrouter/vendor-q/model-q9"`,
		"Feb 3, 13:13 UTC (in 3h 13m)", "Continue on OpenRouter"} {
		if !strings.Contains(got, want) {
			t.Errorf("the admin's card lacks %q:\n%s", want, got)
		}
	}
	for name, b := range map[string]*ChiefChatBar{
		"a member's chief (OpenRouter not offered)": {AgentID: 7, SessionID: 31, FallbackModel: "openrouter/vendor-q/model-q9"},
		"a team's shared room":                      {AgentID: 7, SessionID: 31, OpenRouter: true, SharedRoom: true},
		"no chief chat":                             nil,
	} {
		got := renderLimit(t, claudeLimitCard(string(content), b, ChatSurfacePage))
		if strings.Contains(got, ClaudeFallbackFormAttr) || strings.Contains(got, "/fallback") {
			t.Errorf("%s: the card offers Continue on OpenRouter:\n%s", name, got)
		}
		if !strings.Contains(got, "Send your message again once Claude is back") {
			t.Errorf("%s: the card does not say what to do instead:\n%s", name, got)
		}
	}
	if got := renderLimit(t, claudeLimitCard(`{}`, admin, ChatSurfacePage)); !strings.Contains(got, "No reset time is known yet") {
		t.Errorf("a card with no reset:\n%s", got)
	}
}

// TestSwitchBackIsOfferedOnlyWhenClaudeIsBack: the offer is the bar's
// ClaudeBack, posting to the chat's switch-back; none otherwise.
func TestSwitchBackIsOfferedOnlyWhenClaudeIsBack(t *testing.T) {
	back := &ChiefChatBar{AgentID: 7, SessionID: 44, ClaudeBack: true}
	got := renderLimit(t, claudeBackCard(back, ChatSurfacePage))
	if !strings.Contains(got, ClaudeBackAttr) || !strings.Contains(got, `hx-post="/agents/7/sessions/44/switch-back"`) {
		t.Fatalf("the offer:\n%s", got)
	}
	for _, b := range []*ChiefChatBar{nil, {AgentID: 7, SessionID: 44}, {AgentID: 7, SessionID: 44, ClaudeBack: true, SharedRoom: true}} {
		if got := renderLimit(t, claudeBackCard(b, ChatSurfacePage)); got != "" {
			t.Errorf("bar %+v offers switch back:\n%s", b, got)
		}
	}
}
