package db_test

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// TestTheLatestSessionKeyChecksSpellTheWirePattern: the LATEST migration that
// writes the six session-key CHECKs (agent_focus, agent_focus_history,
// session_routes, attention_asks.mirror_session, and since 0266
// session_wakes.mirror_session and via_session) carries EXACTLY
// mirror.SessionKeyPattern, which is built from the runtime table
// (mirror.RuntimeSpec.KeyPrefix). So a runtime that starts keying its
// sessions changes the pattern and fails HERE until a new migration writes
// the wider CHECKs. An INVARIANT GUARD over two spellings.
func TestTheLatestSessionKeyChecksSpellTheWirePattern(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	if err != nil || len(names) < 40 {
		t.Fatalf("instrument check: %d migrations (%v)", len(names), err)
	}
	sort.Strings(names)
	latest, body := "", ""
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "ADD CONSTRAINT attention_asks_mirror_session_check") {
			latest, body = filepath.Base(n), string(b)
		}
	}
	if latest == "" {
		t.Fatal("instrument check: no migration writes attention_asks_mirror_session_check")
	}
	var code []string
	for _, line := range strings.Split(body, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "--") {
			code = append(code, line)
		}
	}
	quoted := "'" + mirror.SessionKeyPattern + "'"
	if got := strings.Count(strings.Join(code, "\n"), quoted); got != 6 {
		t.Fatalf("%s, the latest migration to write the session-key CHECKs, spells mirror.SessionKeyPattern (%s) in %d CHECKs, want 6: a runtime's KeyPrefix changed the pattern without a migration",
			latest, mirror.SessionKeyPattern, got)
	}
}

// TestEverySessionColumnsLatestCheckTakesEveryRuntime: each CHECK that holds a
// column to a session key was last written with mirror.SessionKeyPattern whole.
// Its latest writer is found by name, so a later migration that writes one of
// them narrower, or a runtime added with no migration, fails here.
func TestEverySessionColumnsLatestCheckTakesEveryRuntime(t *testing.T) {
	names, err := filepath.Glob(filepath.Join("migrations", "*.sql"))
	if err != nil || len(names) < 40 {
		t.Fatalf("instrument check: %d migrations (%v)", len(names), err)
	}
	sort.Strings(names)
	latest := map[string]string{}
	checks := []string{"agent_focus_subject_check", "agent_focus_history_subject_check", "session_routes_key_check",
		"session_routes_from_session_check", "attention_asks_mirror_session_check", "attention_asks_answered_via_check",
		"connector_grants_decided_via_check", "officer_items_requested_session_shape", "session_wakes_mirror_session_check",
		"session_wakes_via_session_check"}
	for _, n := range names {
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		var code []string
		for _, line := range strings.Split(string(b), "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), "--") {
				code = append(code, line)
			}
		}
		for _, stmt := range strings.Split(strings.Join(code, "\n"), ";") {
			for _, c := range checks {
				if strings.Contains(stmt, "ADD CONSTRAINT "+c) {
					latest[c] = filepath.Base(n) + ":" + stmt
				}
			}
		}
	}
	for _, c := range checks {
		if !strings.Contains(latest[c], "~ '"+mirror.SessionKeyPattern+"'") {
			t.Errorf("%s was last written without mirror.SessionKeyPattern: %.200s", c, latest[c])
		}
	}
}
