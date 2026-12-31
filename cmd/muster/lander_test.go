package main

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// landerReviewArgs is `lander review` on a machine that is set up: a key and
// two signed-in reviewers (testdata/lander-review), whose program always fails.
func landerReviewArgs() []string {
	d := "testdata/lander-review"
	return []string{"lander", "review", "--key-file", d + "/key", "--claude", d + "/cli", "--codex", d + "/cli",
		"--claude-login", d + "/claude", "--codex-login", d + "/codex"}
}

// TestLanderReviewAsksForBothReviewersAndSaysSoWhenThereIsNone: its stdout is
// the job page's Markdown, the same whenever nothing was due.
func TestLanderReviewAsksForBothReviewers(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null}`)
	got := h.runCLI(landerReviewArgs()...)
	if got.code != exitOK || got.stdout != "No review was finished in the last run.\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	asked := map[string]bool{}
	for _, r := range h.requests() {
		var in struct{ Key, Vendor string }
		if r.uri != landerClaimRoute || json.Unmarshal([]byte(r.body), &in) != nil {
			continue
		}
		if in.Key != "a-key-of-the-tests" {
			t.Errorf("it presented the key %q", in.Key)
		}
		asked[in.Vendor] = true
	}
	if !asked["claude"] || !asked["codex"] || len(asked) != 2 {
		t.Fatalf("it asked for %v", asked)
	}
}

// TestLanderReviewOnAMachineNotSetUpWaits: exit 75 with a reason, and nothing
// asked of the server that it could not answer for.
func TestLanderReviewOnAMachineNotSetUpWaits(t *testing.T) {
	for name, args := range map[string][]string{
		"no key":     append(landerReviewArgs(), "--key-file", filepath.Join(t.TempDir(), "none")),
		"no sign-in": append(landerReviewArgs(), "--claude-login", t.TempDir(), "--codex-login", t.TempDir()),
		"no program": append(landerReviewArgs(), "--claude", "/nonexistent/claude", "--codex", "/nonexistent/codex"),
	} {
		h := newHarness(t)
		got := h.runCLI(args...)
		if got.code != 75 || !strings.Contains(got.stderr, "muster-reason: ") {
			t.Errorf("%s: exit %d, stderr %q", name, got.code, got.stderr)
		}
		for _, r := range h.requests() {
			if r.uri == landerClaimRoute {
				t.Errorf("%s: it took a review", name)
			}
		}
	}
}

// TestAReviewThatFailsIsGivenBackWithNoVerdict: the whole way over the API.
func TestAReviewThatFailsIsGivenBackWithNoVerdict(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":{"id":9,"lease":"l","vendor":"codex","repo":"not a repository","base":"main","head_sha":"x"}}`)
	h.json("POST /api/lander/reviews/9/verdict", http.StatusOK, `{"recorded":false}`)
	got := h.runCLI(landerReviewArgs()...)
	if got.code != exitOK || !strings.Contains(got.stdout, "Codex: ") {
		t.Fatalf("exit %d, stdout %q", got.code, got.stdout)
	}
	n := 0
	for _, r := range h.requests() {
		if !strings.HasSuffix(r.uri, "/verdict") {
			continue
		}
		n++
		var in map[string]string
		if err := json.Unmarshal([]byte(r.body), &in); err != nil || in["verdict"] != "" || in["why"] == "" || in["lease"] != "l" {
			t.Fatalf("it sent %s", r.body)
		}
	}
	if n != 2 { // the Claude run was handed Codex's review, which it gives back too
		t.Fatalf("%d answers", n)
	}
}

func TestLanderVerbsRefuseWhatIsNotAPullRequest(t *testing.T) {
	for _, args := range [][]string{{"lander", "ask", "main"}, {"lander", "hold", "0"}, {"lander", "status", "-1x"}} {
		h := newHarness(t)
		if got := h.runCLI(args...); got.code != exitUsage || len(h.requests()) != 0 {
			t.Errorf("%v: exit %d after %d requests", args, got.code, len(h.requests()))
		}
	}
}
