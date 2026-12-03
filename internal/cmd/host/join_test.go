package host

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// `muster host join` against a hub: the real server (internal/api, password
// mode, over a fake token store) for the whole flow, and small fake hubs for
// each way it can end.

// codeRE is an attempt code as the command prints it.
var codeRE = regexp.MustCompile(`\b[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}\b`)

// watchWriter is a stderr that hands the first printed code to a channel.
type watchWriter struct {
	mu   sync.Mutex
	buf  bytes.Buffer
	code chan string
	sent bool
}

func newWatch() *watchWriter { return &watchWriter{code: make(chan string, 1)} }

func (w *watchWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if !w.sent {
		if m := codeRE.FindString(w.buf.String()); m != "" {
			w.sent = true
			w.code <- m
		}
	}
	return len(p), nil
}

func (w *watchWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

// hubTokens is the hub's mirror token store: it mints one fixed-shape token
// per call, as the approving principal.
type hubTokens struct {
	mu     sync.Mutex
	minted []mirror.Token
	toks   []string
}

func (h *hubTokens) Authenticate(context.Context, string) (mirror.Token, error) {
	return mirror.Token{}, mirror.ErrBadToken
}

func (h *hubTokens) CreateToken(ctx context.Context, host string) (string, mirror.Token, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, _ := authz.From(ctx)
	t := mirror.Token{ID: int64(len(h.minted) + 1), OwnerID: p.UserID, Host: host}
	tok, err := mirror.NewToken()
	if err != nil {
		return "", mirror.Token{}, err
	}
	h.minted, h.toks = append(h.minted, t), append(h.toks, tok)
	return tok, t, nil
}

func (h *hubTokens) RevokeToken(context.Context, int64) (bool, error) { return true, nil }

func (h *hubTokens) CreateTokenIfFree(ctx context.Context, host string) (string, mirror.Token, error) {
	return h.CreateToken(ctx, host)
}

func (h *hubTokens) ListTokens(context.Context) ([]mirror.Token, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]mirror.Token(nil), h.minted...), nil
}

const hubPassword = "a-hub-operator-password-long-enough-for-the-test"

// newHub is a password-mode muster on a loopback port, with joining on.
func newHub(t *testing.T) (*httptest.Server, *hubTokens) {
	t.Helper()
	s := api.New(nil, api.AuthConfig{UIPassword: hubPassword, HookToken: "hub-hook-token-not-a-real-secret"}, log.New(io.Discard, "", 0))
	toks := &hubTokens{}
	s.UseExtensions(api.Extensions{MirrorTokens: toks})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return srv, toks
}

// owner is a browser signed in to hub with the password, now (fresh).
func owner(t *testing.T, hub string) *http.Client {
	t.Helper()
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp := postForm(t, c, hub, "/login", url.Values{"password": {hubPassword}})
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("sign-in: %d", resp.StatusCode)
	}
	return c
}

func postForm(t *testing.T, c *http.Client, hub, path string, form url.Values) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, hub+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", hub)
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

type joinRun struct {
	rc             int
	stdout, stderr string
}

// startJoin runs `muster host join` in the background.
func startJoin(t *testing.T, args []string, env map[string]string) (*watchWriter, <-chan joinRun) {
	t.Helper()
	errw := newWatch()
	done := make(chan joinRun, 1)
	go func() {
		var out bytes.Buffer
		rc := runJoin(args, func(k string) string { return env[k] }, &out, errw)
		done <- joinRun{rc, out.String(), errw.String()}
	}()
	return errw, done
}

func waitCode(t *testing.T, w *watchWriter, done <-chan joinRun) string {
	t.Helper()
	select {
	case c := <-w.code:
		return c
	case r := <-done:
		t.Fatalf("join ended before printing a code: %+v", r)
	case <-time.After(30 * time.Second):
		t.Fatalf("no code printed: %s", w.String())
	}
	return ""
}

func finish(t *testing.T, done <-chan joinRun) joinRun {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(60 * time.Second):
		t.Fatal("join did not finish")
	}
	return joinRun{}
}

// TestJoinAgainstTheHub: the whole flow on the real server. The command prints
// the code and where to approve; the owner signs in, types the code, renames
// the machine and approves; the command writes the minted token (0600) where
// the host daemon reads it, and prints the approved name on stdout.
func TestJoinAgainstTheHub(t *testing.T) {
	hub, toks := newHub(t)
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "cfg", "muster-mirror", "token")
	w, done := startJoin(t, []string{"-host", "laptop", hub.URL}, map[string]string{envTokenFile: tokFile})
	code := waitCode(t, w, done)
	if !strings.Contains(w.String(), hub.URL+"/account/hosts") {
		t.Errorf("the command does not say where to approve:\n%s", w.String())
	}
	browser := owner(t, hub.URL)
	if resp := postForm(t, browser, hub.URL, "/account/hosts/add/approve", url.Values{"code": {code}, "host": {"build-box"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("approve: %d", resp.StatusCode)
	}
	r := finish(t, done)
	if r.rc != 0 || r.stdout != "host=build-box\n" {
		t.Fatalf("join: rc %d stdout %q\n%s", r.rc, r.stdout, r.stderr)
	}
	b, err := os.ReadFile(tokFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(toks.toks) != 1 || strings.TrimSpace(string(b)) != toks.toks[0] || toks.minted[0].Host != "build-box" || toks.minted[0].OwnerID != authz.OperatorUserID {
		t.Fatalf("token file %q; minted %+v", b, toks.minted)
	}
	if fi, _ := os.Stat(tokFile); fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v; want 0600", fi.Mode().Perm())
	}
	if fi, _ := os.Stat(filepath.Dir(tokFile)); fi.Mode().Perm() != 0o700 {
		t.Fatalf("token dir mode %v; want 0700", fi.Mode().Perm())
	}
	if !strings.Contains(r.stderr, "muster host -url "+hub.URL+" -token-file "+tokFile+" -host build-box") {
		t.Errorf("no next step printed:\n%s", r.stderr)
	}
	if strings.Contains(r.stderr, toks.toks[0]) {
		t.Error("the token was printed")
	}
}

// TestJoinDeniedWritesNothing.
func TestJoinDeniedWritesNothing(t *testing.T) {
	hub, toks := newHub(t)
	tokFile := filepath.Join(t.TempDir(), "token")
	w, done := startJoin(t, []string{hub.URL}, map[string]string{envTokenFile: tokFile})
	code := waitCode(t, w, done)
	if resp := postForm(t, owner(t, hub.URL), hub.URL, "/account/hosts/add/deny", url.Values{"code": {code}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("deny: %d", resp.StatusCode)
	}
	r := finish(t, done)
	if r.rc != 1 || r.stdout != "" || !strings.Contains(r.stderr, "denied in the browser") {
		t.Fatalf("join: %+v", r)
	}
	if _, err := os.Stat(tokFile); !os.IsNotExist(err) || len(toks.toks) != 0 {
		t.Fatalf("a denied join left a token file (%v) or minted %d", err, len(toks.toks))
	}
}

// TestJoinResumesAPendingCode: with -wait, nobody approving in time exits 4
// and keeps the attempt (0600, beside the token file); the owner approves
// meanwhile; the next run resumes the SAME code — no new attempt — and
// collects the token at once. This is how an agent's shell block, which must
// return before the person can see the code, runs it (INSTALL.md).
func TestJoinResumesAPendingCode(t *testing.T) {
	hub, toks := newHub(t)
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "token")
	env := map[string]string{envTokenFile: tokFile}
	w, done := startJoin(t, []string{"-wait", "200ms", "-host", "laptop", hub.URL}, env)
	code := waitCode(t, w, done)
	r := finish(t, done)
	if r.rc != joinExitPending || !strings.Contains(r.stderr, "not approved yet") || r.stdout != "" {
		t.Fatalf("a pending join: %+v", r)
	}
	if fi, err := os.Stat(filepath.Join(dir, joinStateName)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("the pending attempt is not kept 0600: %v %v", fi, err)
	}
	if _, err := os.Stat(tokFile); !os.IsNotExist(err) {
		t.Fatal("a pending join wrote a token file")
	}
	if resp := postForm(t, owner(t, hub.URL), hub.URL, "/account/hosts/add/approve", url.Values{"code": {code}, "host": {"laptop"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("approving the kept code: %d", resp.StatusCode)
	}
	w2, done2 := startJoin(t, []string{"-wait", "30s", hub.URL}, env)
	if again := waitCode(t, w2, done2); again != code {
		t.Fatalf("the second run shows code %s; want the kept %s", again, code)
	}
	r2 := finish(t, done2)
	if r2.rc != 0 || r2.stdout != "host=laptop\n" || !strings.Contains(r2.stderr, "Still waiting") {
		t.Fatalf("the resumed join: %+v", r2)
	}
	if b, _ := os.ReadFile(tokFile); len(toks.toks) != 1 || strings.TrimSpace(string(b)) != toks.toks[0] {
		t.Fatalf("token file %q; minted %d", b, len(toks.toks))
	}
	if _, err := os.Stat(filepath.Join(dir, joinStateName)); !os.IsNotExist(err) {
		t.Fatal("the kept attempt outlived the join")
	}
}

// TestJoinResumesAfterAHandOverThatNeverArrived: the hub answered the
// approval to a wait whose machine was no longer reading it. That is the
// `-wait` deadline racing the approval (the command gave up and closed its
// connection, and the hub had not yet noticed the close when the approval
// woke the wait), or a proxy that keeps the hub's side of a connection open
// after its client left. The hub cannot tell either from a delivered answer.
// The next run, holding the same binding, must still collect the token —
// the same one, with no second mint — not be told the code was used.
//
// The stray wait is played by a plain request carrying the kept binding,
// whose answer (the token) is read and thrown away: it is held to the end, so
// the hub hands the token to it on every run, with no timing involved.
func TestJoinResumesAfterAHandOverThatNeverArrived(t *testing.T) {
	hub, toks := newHub(t)
	dir := t.TempDir()
	tokFile := filepath.Join(dir, "token")
	env := map[string]string{envTokenFile: tokFile}
	w, done := startJoin(t, []string{"-wait", "200ms", "-host", "laptop", hub.URL}, env)
	code := waitCode(t, w, done)
	if r := finish(t, done); r.rc != joinExitPending {
		t.Fatalf("a pending join: %+v", r)
	}
	b, err := os.ReadFile(filepath.Join(dir, joinStateName))
	if err != nil {
		t.Fatal(err)
	}
	var st joinState
	if err := json.Unmarshal(b, &st); err != nil || st.Binding == "" {
		t.Fatalf("the kept attempt %q: %v", b, err)
	}
	stray := make(chan string, 1)
	go func() {
		resp, err := http.Post(hub.URL+"/mirror/join/wait", "application/json", strings.NewReader(`{"binding":"`+st.Binding+`"}`))
		if err != nil {
			stray <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		var got struct{ State, Token string }
		_ = json.NewDecoder(resp.Body).Decode(&got)
		stray <- got.State + " " + got.Token
	}()
	if resp := postForm(t, owner(t, hub.URL), hub.URL, "/account/hosts/add/approve", url.Values{"code": {code}, "host": {"laptop"}}); resp.StatusCode != http.StatusOK {
		t.Fatalf("approving the kept code: %d", resp.StatusCode)
	}
	select {
	case got := <-stray:
		// CONTROL: the stray wait really was handed the token, so the run
		// below resumes after a hand-over, not before one.
		if len(toks.toks) != 1 || got != "approved "+toks.toks[0] {
			t.Fatalf("CONTROL: the stray wait read %q; want the minted token", got)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the stray wait was never answered")
	}
	w2, done2 := startJoin(t, []string{"-wait", "30s", hub.URL}, env)
	if again := waitCode(t, w2, done2); again != code {
		t.Fatalf("the second run shows code %s; want the kept %s", again, code)
	}
	r2 := finish(t, done2)
	if r2.rc != 0 || r2.stdout != "host=laptop\n" {
		t.Fatalf("the run after a lost hand-over: %+v", r2)
	}
	if b, _ := os.ReadFile(tokFile); len(toks.toks) != 1 || strings.TrimSpace(string(b)) != toks.toks[0] {
		t.Fatalf("token file %q; minted %d (want the one token, minted once)", b, len(toks.toks))
	}
}

// fakeHub answers /mirror/join with a code and every wait with state.
func fakeHub(t *testing.T, startStatus int, state string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mirror/join":
			w.WriteHeader(startStatus)
			_ = json.NewEncoder(w).Encode(map[string]any{"code": "ABCD-EFGH-JKMN", "binding": "mhj_x", "expires_in": 600})
		case "/mirror/join/wait":
			_ = json.NewEncoder(w).Encode(map[string]any{"state": state})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestJoinEndings: an older hub (404) exits 3, which install.sh falls back on;
// an expired code exits 1; an existing token is kept (delete it to join again); a plain
// http URL to another machine is refused before anything is sent.
func TestJoinEndings(t *testing.T) {
	run := func(args []string, env map[string]string) joinRun {
		var out, errb bytes.Buffer
		rc := runJoin(args, func(k string) string { return env[k] }, &out, &errb)
		return joinRun{rc, out.String(), errb.String()}
	}
	tokFile := filepath.Join(t.TempDir(), "token")
	env := map[string]string{envTokenFile: tokFile}

	if r := run([]string{fakeHub(t, http.StatusNotFound, "").URL}, env); r.rc != joinExitUnsupported || !strings.Contains(r.stderr, "mirror token create") {
		t.Fatalf("an older hub: %+v", r)
	}
	if r := run([]string{fakeHub(t, http.StatusOK, "expired").URL}, env); r.rc != 1 || !strings.Contains(r.stderr, "the code expired") {
		t.Fatalf("an expired code: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(tokFile), joinStateName)); !os.IsNotExist(err) {
		t.Fatal("an expired attempt was kept")
	}
	if r := run([]string{"http://muster.example.com"}, env); r.rc != 2 || !strings.Contains(r.stderr, "cleartext") {
		t.Fatalf("plain http to another machine: %+v", r)
	}
	if err := os.WriteFile(tokFile, []byte("mmt_existing\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if r := run([]string{fakeHub(t, http.StatusOK, "approved").URL}, env); r.rc != 1 || !strings.Contains(r.stderr, "delete the file") {
		t.Fatalf("an existing token: %+v", r)
	}
	if b, _ := os.ReadFile(tokFile); string(b) != "mmt_existing\n" {
		t.Fatalf("the existing token was changed: %q", b)
	}
	if r := run([]string{"-h"}, env); r.rc != 0 || !strings.Contains(r.stderr, "usage: muster host join") {
		t.Fatalf("-h: %+v", r)
	}
}

// TestJoinIsASubcommandOfTheHostRole: `muster host join` (and muster-mirror
// join) reach it through the role's own dispatch.
func TestJoinIsASubcommandOfTheHostRole(t *testing.T) {
	var out, errb bytes.Buffer
	if rc := run([]string{"join", "-h"}, func(string) string { return "" }, &out, &errb); rc != 0 || !strings.Contains(errb.String(), "usage: muster host join") {
		t.Fatalf("join -h through the role: %d %s", rc, errb.String())
	}
}
