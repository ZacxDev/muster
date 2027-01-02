package api

import "testing"

// TestTurnModelPrefersTheReading: the model a chief turn is recorded on is
// the runtime's reading when it made one, else the session's configured model
// — pinned on literals, the reading and the configuration pairwise distinct.
func TestTurnModelPrefersTheReading(t *testing.T) {
	for _, c := range []struct{ reported, configured, want string }{
		{"claude-opus-5-5-20261201", "opus", "claude-opus-5-5-20261201"},
		{"", "opus", "opus"},
		{"claude-haiku-4-5-20251001", "", "claude-haiku-4-5-20251001"},
		{"", "", ""},
	} {
		if got := turnModel(c.reported, c.configured); got != c.want {
			t.Errorf("turnModel(%q, %q) = %q, want %q", c.reported, c.configured, got, c.want)
		}
	}
}
