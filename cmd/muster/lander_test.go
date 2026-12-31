package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// landerReviewArgs is `lander review` on a machine that is set up: a key and
// two signed-in reviewers (testdata/lander-review), whose program always fails.
func landerReviewArgs() []string {
	d := "testdata/lander-review"
	return []string{"lander", "review", "--key-file", d + "/key", "--claude", d + "/cli", "--codex", d + "/cli",
		"--claude-login", d + "/claude", "--claude-b-login", d + "/claude-b", "--codex-login", d + "/codex"}
}

// reviewsAskedFor is the reviewers a run asked the server for a review for. (The
// first question names none: it asks who they are.)
func (h *harness) reviewsAskedFor() map[string]bool {
	h.t.Helper()
	asked := map[string]bool{}
	for _, r := range h.requests() {
		var in struct{ Key, Vendor string }
		if r.uri != landerClaimRoute || json.Unmarshal([]byte(r.body), &in) != nil {
			continue
		}
		if in.Key != "a-key-of-the-tests" {
			h.t.Errorf("it presented the key %q", in.Key)
		}
		if in.Vendor != "" {
			asked[in.Vendor] = true
		}
	}
	return asked
}

// TestLanderReviewAsksForBothReviewers: its stdout is the job page's Markdown,
// the same whenever nothing was due. The server here is one from before it said
// who its reviewers are.
func TestLanderReviewAsksForBothReviewers(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null}`)
	got := h.runCLI(landerReviewArgs()...)
	if got.code != exitOK || got.stdout != "No review was finished in the last run.\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	asked := h.reviewsAskedFor()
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
		h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null}`)
		got := h.runCLI(args...)
		if got.code != 75 || !strings.Contains(got.stderr, "muster-reason: ") {
			t.Errorf("%s: exit %d, stderr %q", name, got.code, got.stderr)
		}
		if asked := h.reviewsAskedFor(); len(asked) != 0 {
			t.Errorf("%s: it took a review for %v", name, asked)
		}
	}
}

// TestAReviewThatFailsIsGivenBackWithNoVerdict: the whole way over the API.
func TestAReviewThatFailsIsGivenBackWithNoVerdict(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":{"id":9,"lease":"l","vendor":"codex","repo":"not a repository","base":"main","head_sha":"x"}}`)
	h.json("POST /api/lander/reviews/9/verdict", http.StatusOK, `{"recorded":false}`)
	got := h.runCLI(landerReviewArgs()...)
	if got.code != exitServerError || !strings.Contains(got.stdout, "Codex: ") || !strings.Contains(got.stderr, "nothing was reviewed: ") {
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

// TestLanderReviewRunsTheReviewersTheServerNames, and no other: neither asked
// for nor needed on this machine.
func TestLanderReviewRunsTheReviewersTheServerNames(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null,"reviewers":["claude","claude-b"]}`)
	got := h.runCLI(append(landerReviewArgs(), "--codex", "/nonexistent/codex")...)
	if got.code != exitOK {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	if asked := h.reviewsAskedFor(); !asked["claude"] || !asked["claude-b"] || len(asked) != 2 {
		t.Fatalf("it asked for %v", asked)
	}
	// One this muster does not know is not left out in silence.
	h = newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null,"reviewers":["claude","someone"]}`)
	if got := h.runCLI(landerReviewArgs()...); got.code != exitServerError || !strings.Contains(got.stderr, "claude and someone") || len(h.reviewsAskedFor()) != 0 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
}

// TestTwoClaudesAreTwoOpinions: two models unless said on purpose, and never one
// sign-in twice. Refused before any review is taken.
func TestTwoClaudesAreTwoOpinions(t *testing.T) {
	d := "testdata/lander-review"
	for name, c := range map[string]struct {
		more []string
		code int
		says string
	}{
		"the defaults":               {nil, exitOK, ""},
		"the second one's own":       {[]string{"--claude-b-model", "opus"}, exitUsage, `model "opus"`},
		"the first one's own":        {[]string{"--claude-model", "fable"}, exitUsage, `model "fable"`},
		"one model on purpose":       {[]string{"--claude-model", "fable", "--same-model"}, exitOK, ""},
		"one sign-in":                {[]string{"--claude-b-login", d + "/claude"}, exitUsage, "share a sign-in directory"},
		"one sign-in, for one model": {[]string{"--claude-b-login", d + "/claude", "--same-model"}, exitUsage, "share a sign-in directory"},
	} {
		h := newHarness(t)
		h.json("POST "+landerClaimRoute, http.StatusOK, `{"review":null,"reviewers":["claude-b","claude"]}`)
		got := h.runCLI(append(landerReviewArgs(), c.more...)...)
		if got.code != c.code || !strings.Contains(got.stderr, c.says) {
			t.Errorf("%s: exit %d, stderr %q", name, got.code, got.stderr)
		}
		if asked := h.reviewsAskedFor(); (len(asked) != 0) != (c.code == exitOK) {
			t.Errorf("%s: it asked for %v", name, asked)
		}
	}
}

// TestLanderReviewThatCouldNotAskFails: a wrong key and a server that is not
// there are not "nothing was due", and not "not set up yet" either.
func TestLanderReviewThatCouldNotAskFails(t *testing.T) {
	h := newHarness(t)
	h.json("POST "+landerClaimRoute, http.StatusForbidden, `{"error":"the reviewers' key is wrong (MUSTER_LANDER_REVIEW_KEY)"}`)
	if got := h.runCLI(landerReviewArgs()...); got.code != exitAuth || !strings.Contains(got.stderr, "the reviewers' key in testdata/") {
		t.Errorf("a wrong key: exit %d, stderr %q", got.code, got.stderr)
	}
	h = newHarness(t)
	h.srv.Close()
	if got := h.runCLI(landerReviewArgs()...); got.code != exitNetwork {
		t.Errorf("no server: exit %d, stderr %q", got.code, got.stderr)
	}
}

// TestLanderReviewStoppedGivesItsReviewBack: a real SIGTERM, at the moment the
// server hands a review out. A server that does not want it back any more (409:
// pushed, taken back, another setting) is no failure; one that cannot take it is.
func TestLanderReviewStoppedGivesItsReviewBack(t *testing.T) {
	for _, c := range []struct {
		status, exit int
		says         string
	}{{http.StatusOK, exitOK, "given back"}, {http.StatusConflict, exitOK, "nobody waited for it any more"}, {http.StatusBadGateway, exitServerError, "give its review back"}} {
		h := newHarness(t)
		h.handle("POST "+landerClaimRoute, func(w http.ResponseWriter, r *http.Request) {
			reqs := h.requests()
			if strings.Contains(reqs[len(reqs)-1].body, `"vendor":""`) {
				writeJSON(w, http.StatusOK, `{"review":null,"reviewers":["claude","codex"]}`)
				return
			}
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				t.Error(err)
			}
			time.Sleep(300 * time.Millisecond) // it has arrived before the answer does
			writeJSON(w, http.StatusOK, `{"review":{"id":9,"lease":"l","vendor":"claude","repo":"acme/widgets","base":"main","head_sha":"`+strings.Repeat("a", 40)+`"},"reviewers":["claude","codex"]}`)
		})
		h.json("POST /api/lander/reviews/9/verdict", c.status, `{"error":"x"}`)
		got := h.runCLI(append(landerReviewArgs(), "--cache", t.TempDir())...)
		back := 0
		for _, r := range h.requests() {
			if strings.HasSuffix(r.uri, "/verdict") {
				if !strings.Contains(r.body, `"stopped":true`) {
					t.Errorf("it sent %s", r.body)
				}
				back++
			}
		}
		if back == 0 || got.code != c.exit || !strings.Contains(got.stdout, c.says) {
			t.Errorf("%d: given back %d times; exit %d, stdout %q, stderr %q", c.status, back, got.code, got.stdout, got.stderr)
		}
	}
}
