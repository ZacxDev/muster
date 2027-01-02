package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/mirror"
)

// `token request` / `token collect` (token_request.go) against the fake
// server. The fixture's key is a synthetic string, distinct from every other
// fixture value, so "it is on stdout and nowhere else" is a claim about it.

// testMirrorToken is a mirror host token as the CLI presents it.
const testMirrorToken = "mmt_fixture-mirror-token-never-printed"

// testRequestSecret and testIssuedKey are the fixture request's secret and the
// key the fake server hands out.
const (
	testRequestSecret = "fixture-request-secret"
	testIssuedKey     = "mst_fixture-issued-key-0123456789abcdefghijklmnopq"
)

// tokenRequestRoutes registers request 3: filed pending, collected at once.
func tokenRequestRoutes(h *harness) {
	h.json("POST /mirror/token-requests", http.StatusCreated,
		`{"id":3,"secret":"`+testRequestSecret+`","status":"pending","card":41,"expires_at":"2000-01-02T12:10:00Z","nested":{"a":1}}`)
	h.json("POST /mirror/token-requests/3/collect", http.StatusOK,
		`{"status":"collected","token":"`+testIssuedKey+`","token_id":9,"scope":"task-delivery","name":"k","nested":{"a":1}}`)
}

// wiringStdin is what a ledger row's verb reads on stdin: `token collect`
// reads the request's secret there (never argv).
func wiringStdin(name string) io.Reader {
	if name == "token collect" {
		return strings.NewReader(testRequestSecret + "\n")
	}
	return strings.NewReader("")
}

func TestTheTokenRequestSpellingsMatchTheServer(t *testing.T) {
	if mirrorTokenPrefix != mirror.TokenPrefix {
		t.Errorf("the CLI reads %q as a mirror token and the server mints %q", mirrorTokenPrefix, mirror.TokenPrefix)
	}
	if tokenRequestsRoute != api.TokenRequestsPath {
		t.Errorf("the CLI posts to %q and the server serves %q", tokenRequestsRoute, api.TokenRequestsPath)
	}
	if headerMirrorClaudeSession != api.TokenRequestSessionHeader {
		t.Errorf("the CLI names the session in %q and the server reads %q", headerMirrorClaudeSession, api.TokenRequestSessionHeader)
	}
}

// TestTokenRequestWaitsAndPrintsTheKeyOnStdoutOnly: --wait polls a pending
// request until it is collected, presents the MIRROR token (never the
// configured hook token), sends the calling session and the secret, and the
// key appears on stdout and nowhere else.
func TestTokenRequestWaitsAndPrintsTheKeyOnStdoutOnly(t *testing.T) {
	old := tokenRequestPollEvery
	tokenRequestPollEvery = 0
	t.Cleanup(func() { tokenRequestPollEvery = old })
	h := newHarness(t)
	h.json("POST /mirror/token-requests", http.StatusCreated, `{"id":3,"secret":"`+testRequestSecret+`","status":"pending","card":41}`)
	var polls atomic.Int32
	h.handle("POST /mirror/token-requests/3/collect", func(w http.ResponseWriter, _ *http.Request) {
		if polls.Add(1) < 3 {
			writeJSON(w, http.StatusAccepted, `{"status":"pending"}`)
			return
		}
		writeJSON(w, http.StatusOK, `{"status":"collected","token":"`+testIssuedKey+`","token_id":9,"scope":"task-delivery"}`)
	})
	sid := "00000000-0000-4000-8000-0000000000aa"
	got := h.runCLIEnv(map[string]string{liveSessionEnvName: sid}, strings.NewReader(""),
		"token", "request", "--scope", "task-delivery", "--name", "k", "--wait", "--token", testMirrorToken)
	if got.code != exitOK {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	var out map[string]any
	if json.Unmarshal([]byte(got.stdout), &out) != nil || out["token"] != testIssuedKey {
		t.Fatalf("stdout %q does not carry the key", got.stdout)
	}
	if strings.Contains(got.stderr, testIssuedKey) || strings.Contains(got.stderr, testMirrorToken) {
		t.Fatalf("stderr carries a secret: %q", got.stderr)
	}
	if polls.Load() != 3 {
		t.Fatalf("collect was called %d times, want 3 (two pending, then collected)", polls.Load())
	}
	reqs := h.nonHealthRequests()
	if len(reqs) != 4 {
		t.Fatalf("%d requests, want 4: %+v", len(reqs), reqs)
	}
	if reqs[0].auth != "Bearer "+testMirrorToken || reqs[0].headers.Get("X-Muster-Claude-Session") != sid ||
		reqs[0].body != `{"name":"k","scope":"task-delivery"}` {
		t.Fatalf("the request: auth %q session %q body %q", reqs[0].auth, reqs[0].headers.Get("X-Muster-Claude-Session"), reqs[0].body)
	}
	for _, r := range reqs[1:] {
		if r.auth != "Bearer "+testMirrorToken || r.body != `{"secret":"`+testRequestSecret+`"}` {
			t.Fatalf("a collect: auth %q body %q", r.auth, r.body)
		}
	}
}

// TestTokenRequestSaveEnvWritesAPrivateFileAndPrintsNoKey: --save-env writes
// MUSTER_TOKEN=<key> to a 0600 file (an existing wider file is narrowed) and
// stdout names the file, not the key.
func TestTokenRequestSaveEnvWritesAPrivateFileAndPrintsNoKey(t *testing.T) {
	h := newHarness(t)
	tokenRequestRoutes(h)
	path := filepath.Join(t.TempDir(), "delivery.env")
	if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := h.runCLI("token", "request", "--scope", "task-delivery", "--wait", "--save-env", path, "--token", testMirrorToken)
	if got.code != exitOK {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	if strings.Contains(got.stdout, testIssuedKey) || strings.Contains(got.stderr, testIssuedKey) {
		t.Fatalf("the key was printed: stdout %q stderr %q", got.stdout, got.stderr)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "MUSTER_TOKEN="+testIssuedKey+"\n" {
		t.Fatalf("the file holds %q (%v)", b, err)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the file's mode: %v (%v), want 0600", fi.Mode().Perm(), err)
	}
	if !strings.Contains(got.stdout, `"saved"`) {
		t.Fatalf("stdout does not say where it went: %q", got.stdout)
	}
}

// TestTokenRequestWithoutWaitExits13: without --wait nothing is approved yet,
// so the exit is 13 and stdout carries the request (its id and secret).
func TestTokenRequestWithoutWaitExits13(t *testing.T) {
	h := newHarness(t)
	tokenRequestRoutes(h)
	got := h.runCLI("token", "request", "--scope", "task-delivery", "--token", testMirrorToken)
	if got.code != exitAwaitingConfirmation {
		t.Fatalf("exit %d, want %d; stderr %q", got.code, exitAwaitingConfirmation, got.stderr)
	}
	if !strings.Contains(got.stdout, testRequestSecret) || !strings.Contains(got.stdout, `"id": 3`) {
		t.Fatalf("stdout %q does not carry the request", got.stdout)
	}
	for _, r := range h.nonHealthRequests() {
		if strings.Contains(r.uri, "collect") {
			t.Fatal("collected without --wait")
		}
	}
}

// TestTokenRequestUsesMusterMirrorsTokenOnlyWithItsServer: with a configured
// token that is NOT a mirror token, the request uses muster-mirror's own
// token from its settings file and sends it ONLY to that file's server.
// CONTROL: the configured server sees nothing but its own credential.
func TestTokenRequestUsesMusterMirrorsTokenOnlyWithItsServer(t *testing.T) {
	configured := newHarness(t)
	mirrorSrv := newHarness(t)
	tokenRequestRoutes(mirrorSrv)
	dir := t.TempDir()
	env := filepath.Join(dir, "env")
	if err := os.WriteFile(env, []byte("MUSTER_MIRROR_URL="+mirrorSrv.srv.URL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "token"), []byte(testMirrorToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := configured.runCLI("token", "request", "--scope", "task-delivery", "--wait", "--mirror-env", env)
	if got.code != exitOK {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	for _, r := range configured.requests() {
		if strings.Contains(r.auth, testMirrorToken) || strings.Contains(r.uri, "token-requests") {
			t.Fatalf("the configured server got the mirror request: %+v", r)
		}
	}
	reqs := mirrorSrv.nonHealthRequests()
	if len(reqs) != 2 || reqs[0].auth != "Bearer "+testMirrorToken {
		t.Fatalf("the mirror's server got %+v", reqs)
	}
	if strings.Contains(reqs[0].auth, testToken) {
		t.Fatal("the configured hook token went to the mirror's server")
	}
}

// TestATokenRequestThatCannotBeCollectedExits5: a refused, expired or
// already-collected request (410) and a rate limit (429) are exit 5, with the
// server's words; a refused credential is exit 3 and names no value.
func TestATokenRequestThatCannotBeCollectedExits5(t *testing.T) {
	h := newHarness(t)
	h.json("POST /mirror/token-requests", http.StatusCreated, `{"id":3,"secret":"`+testRequestSecret+`","status":"pending"}`)
	h.json("POST /mirror/token-requests/3/collect", http.StatusGone, `{"status":"refused","error":"the request was refused, so no key was minted"}`)
	got := h.runCLI("token", "request", "--scope", "task-delivery", "--wait", "--token", testMirrorToken)
	if got.code != exitConflict || !strings.Contains(got.stderr, "refused") {
		t.Fatalf("a refused request: exit %d stderr %q", got.code, got.stderr)
	}
	h2 := newHarness(t)
	h2.json("POST /mirror/token-requests", http.StatusTooManyRequests, `{"error":"too many key requests"}`)
	if got := h2.runCLI("token", "request", "--scope", "task-delivery", "--token", testMirrorToken); got.code != exitConflict {
		t.Fatalf("a rate-limited request: exit %d stderr %q", got.code, got.stderr)
	}
	h3 := newHarness(t)
	h3.json("POST /mirror/token-requests", http.StatusUnauthorized, `{"error":"this route takes a mirror host token (mmt_…)"}`)
	got = h3.runCLI("token", "request", "--scope", "task-delivery", "--token", testMirrorToken)
	if got.code != exitAuth || strings.Contains(got.stderr, testMirrorToken) {
		t.Fatalf("a refused credential: exit %d stderr %q", got.code, got.stderr)
	}
}

// TestTokenCollectReadsTheSecretFromStdin: the secret is never an argument.
func TestTokenCollectReadsTheSecretFromStdin(t *testing.T) {
	h := newHarness(t)
	tokenRequestRoutes(h)
	if got := h.runCLI("token", "collect", "3", "--token", testMirrorToken); got.code != exitUsage {
		t.Fatalf("collect with nothing on stdin: exit %d", got.code)
	}
	got := h.runCLIStdin(strings.NewReader(testRequestSecret+"\n"), "token", "collect", "3", "--token", testMirrorToken)
	if got.code != exitOK || !strings.Contains(got.stdout, testIssuedKey) {
		t.Fatalf("collect: exit %d stdout %q stderr %q", got.code, got.stdout, got.stderr)
	}
}

// TestTokenRequestNamesAnOfficerRelayKeysTwoOfficers: --read-officer and
// --queue-officer go into the request body as read_officer and
// queue_officer, each the officer its flag names (never swapped).
func TestTokenRequestNamesAnOfficerRelayKeysTwoOfficers(t *testing.T) {
	h := newHarness(t)
	h.json("POST /mirror/token-requests", http.StatusCreated, `{"id":3,"secret":"`+testRequestSecret+`","status":"pending","card":41}`)
	got := h.runCLI("token", "request", "--scope", "officer-relay", "--name", "k", "--read-officer", "inbox:zavria",
		"--queue-officer", "inbox-judge:zavria", "--token", testMirrorToken)
	if got.code != exitAwaitingConfirmation {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	reqs := h.nonHealthRequests()
	if len(reqs) != 1 || reqs[0].body != `{"name":"k","queue_officer":"inbox-judge:zavria","read_officer":"inbox:zavria","scope":"officer-relay"}` {
		t.Fatalf("the request: %+v", reqs)
	}
}

// TestTokenRequestNamesAnOfficerItemsReadKeysOneOfficer: --read-officer goes
// into the request body as read_officer, and an officer-items-read request
// carries no queue_officer key at all.
func TestTokenRequestNamesAnOfficerItemsReadKeysOneOfficer(t *testing.T) {
	h := newHarness(t)
	h.json("POST /mirror/token-requests", http.StatusCreated, `{"id":4,"secret":"`+testRequestSecret+`","status":"pending","card":42}`)
	got := h.runCLI("token", "request", "--scope", "officer-items-read", "--name", "k", "--read-officer", "gtm:zavria", "--token", testMirrorToken)
	if got.code != exitAwaitingConfirmation {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	reqs := h.nonHealthRequests()
	if len(reqs) != 1 || reqs[0].body != `{"name":"k","read_officer":"gtm:zavria","scope":"officer-items-read"}` {
		t.Fatalf("the request: %+v", reqs)
	}
}
