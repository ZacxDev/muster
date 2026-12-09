package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// TestTheContextMetersWindowIsKnownOrZero: an opencode session is measured
// against the point opencode compacts at — 128,000, ccd's declared window,
// whatever its model's own (catalogue) window — and any other session against
// a Claude model's window from muster's table (200k, 1M with "[1m]"); 0, never
// a guess, for any other model. The literal 128,000 here is the pin: the
// shared constant moving moves the meter, and this says so.
func TestTheContextMetersWindowIsKnownOrZero(t *testing.T) {
	oc := agents.ChatSession{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-a/alpha-7b"}
	cc := agents.ChatSession{Runtime: agents.SessionRuntimeClaudeCode}
	legacy := agents.ChatSession{}
	for _, c := range []struct {
		name  string
		sess  agents.ChatSession
		model string
		want  int64
	}{
		{"opencode", oc, "openrouter/vendor-a/alpha-7b", 128_000},
		{"opencode, any model", oc, "openrouter/vendor-b/one-million-window", 128_000},
		{"claude-code sonnet", cc, "sonnet", 200_000},
		{"claude-code [1m]", cc, "claude-opus-4-1[1m]", 1_000_000},
		{"legacy haiku", legacy, "haiku", 200_000},
		{"legacy openrouter model (a gateway chief's)", legacy, "openrouter/vendor-a/alpha-7b", 0},
		{"unknown", cc, "", 0},
		{"another model", legacy, "e2e-sentinel", 0},
	} {
		if got := contextWindow(c.sess, c.model, 0); got != c.want {
			t.Errorf("%s: contextWindow = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestAnOpencodeSessionsMeterReadsAgainst128k: an opencode chat at 64,000
// tokens reads 50% in the neutral colour, and at 120,000 it reads 93% in the
// error colour — against the 128k compaction point, not the model's own
// window. RED at the round-0 head, which measured an opencode session against
// the catalogue's window (or none: no share at all).
func TestAnOpencodeSessionsMeterReadsAgainst128k(t *testing.T) {
	oc := agents.ChatSession{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-a/alpha-7b"}
	for _, c := range []struct {
		tokens     int64
		pct, level string
		title      string
	}{
		{64_000, "50%", "ok", "Context used: 64k of 128k"},
		{120_000, "93%", "high", "Context used: 120k of 128k"},
	} {
		var b strings.Builder
		if err := ui.RenderChiefContextMeter(&b, c.tokens, contextWindow(oc, oc.Model, 0)); err != nil {
			t.Fatal(err)
		}
		html := b.String()
		if !strings.Contains(html, "<span>"+c.pct+"</span>") || !strings.Contains(html, ui.ChiefContextLevelAttr+`="`+c.level+`"`) ||
			!strings.Contains(html, `title="`+c.title+`"`) {
			t.Errorf("%d tokens on opencode: want %s (%s, %q) in %s", c.tokens, c.pct, c.level, c.title, html)
		}
	}
}

// TestTheWindowTheRuntimeReportedIsTheMetersWindow: a turn whose runtime
// reported the window it ran on (ccd, from the Claude Code CLI's status line)
// is measured against THAT — for a claude-code chief on its CLI's default model
// (model "", which muster's table cannot name) and over the table for a named
// model too — while an opencode session keeps its 128k compaction point and a
// turn with no report keeps the table (or 0). 400,000 and 1,000,000 are the
// readings: 400,000 is in no table, so a resolver answering from one fails.
func TestTheWindowTheRuntimeReportedIsTheMetersWindow(t *testing.T) {
	cc := agents.ChatSession{Runtime: agents.SessionRuntimeClaudeCode}
	oc := agents.ChatSession{Runtime: agents.SessionRuntimeOpencode, Model: "openrouter/vendor-a/alpha-7b"}
	for _, c := range []struct {
		name     string
		sess     agents.ChatSession
		model    string
		reported int64
		want     int64
	}{
		{"default model, 1M reported", cc, "", 1_000_000, 1_000_000},
		{"default model, 400k reported", cc, "", 400_000, 400_000},
		{"default model, none reported", cc, "", 0, 0},
		{"a named alias, its CLI reported 1M", cc, "opus", 1_000_000, 1_000_000},
		{"a named alias, none reported", cc, "opus", 0, 200_000},
		{"opencode, whatever was reported", oc, oc.Model, 1_000_000, 128_000},
	} {
		if got := contextWindow(c.sess, c.model, c.reported); got != c.want {
			t.Errorf("%s: contextWindow = %d, want %d", c.name, got, c.want)
		}
	}
}
