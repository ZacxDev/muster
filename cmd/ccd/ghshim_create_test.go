package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

// ---------------------------------------------------------------------------
// `gh pr create --draft`, the shim's ONE write, against a fake connector proxy
// that records every request (method, path, token, body) and answers the repo
// read and the pull-request create as GitHub does. Values are synthetic and
// pairwise distinct.
// ---------------------------------------------------------------------------

const (
	crTok    = "fixture-agent-token-c41d"
	crRepo   = "example-org/example-app"
	crHead   = "fix/login-timeout"
	crBase   = "trunk"
	crPRURL  = "https://github.com/example-org/example-app/pull/31"
	crBranch = "agent/work-in-progress"
)

type createProxy struct {
	*httptest.Server
	mu     sync.Mutex
	seen   []string // "METHOD path token"
	bodies []map[string]any
	status int // the create's answer; 0 = 201
}

func newCreateProxy(t *testing.T) *createProxy {
	t.Helper()
	p := &createProxy{}
	prefix := "/connect/github/api.github.com/"
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, prefix)
		raw, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.seen = append(p.seen, r.Method+" "+path+" "+r.Header.Get("X-Muster-Token"))
		status := p.status
		if len(raw) > 0 {
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			p.bodies = append(p.bodies, m)
		}
		p.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && path == "repos/"+crRepo:
			_, _ = io.WriteString(w, `{"full_name":"`+crRepo+`","default_branch":"`+crBase+`"}`)
		case r.Method == http.MethodPost && path == "repos/"+crRepo+"/pulls":
			if status != 0 {
				w.WriteHeader(status)
				_, _ = io.WriteString(w, `{"message":"Resource not accessible by integration"}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"number":31,"html_url":"`+crPRURL+`","draft":true}`)
		default:
			w.WriteHeader(http.StatusTeapot)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *createProxy) requests() ([]string, []map[string]any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.seen...), append([]map[string]any(nil), p.bodies...)
}

// run is the shim in a pod whose own repository is ownRepo ("" = none: an
// officer's or the chief's pod), on branch crBranch, with stdin.
func (p *createProxy) run(ownRepo, stdin string, args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	env := map[string]string{"MUSTER_CONNECT_URL": p.URL, "MUSTER_HOOK_TOKEN": crTok, "CCD_REPO": ownRepo}
	g := &ghShim{stdout: &out, stderr: &errb, stdin: strings.NewReader(stdin), getenv: func(k string) string { return env[k] },
		http: p.Client(), origin: func() (string, error) { return "https://github.com/" + crRepo, nil },
		branch: func() (string, error) { return crBranch, nil }}
	rc := g.run(args)
	return rc, out.String(), errb.String()
}

// TestGhPrCreateDraftPostsTheDraftPullRequest: `gh pr create --draft` sends
// exactly ONE request, a POST of repos/<own repo>/pulls through the proxy with
// the pod's token, carrying title, body, head, base and "draft": true, and
// prints the new pull request's URL. Every field literal.
//
// RED at main: `pr create` was refused like every write.
func TestGhPrCreateDraftPostsTheDraftPullRequest(t *testing.T) {
	p := newCreateProxy(t)
	rc, out, errs := p.run(crRepo, "", "pr", "create", "--draft", "--title", "Fix the login timeout", "--body", "Raises it to 30s.",
		"--base", crBase, "--head", crHead)
	if rc != 0 || out != crPRURL+"\n" {
		t.Fatalf("rc %d, stdout %q, stderr %q; want 0 and the URL", rc, out, errs)
	}
	seen, bodies := p.requests()
	if want := []string{"POST repos/" + crRepo + "/pulls " + crTok}; !reflect.DeepEqual(seen, want) {
		t.Fatalf("requests %q, want %q", seen, want)
	}
	want := map[string]any{"title": "Fix the login timeout", "body": "Raises it to 30s.", "head": crHead, "base": crBase, "draft": true}
	if !reflect.DeepEqual(bodies, []map[string]any{want}) {
		t.Fatalf("body %v, want %v", bodies, want)
	}
}

// TestGhPrCreateFillsHeadBaseAndBodyFile: with no --head the current branch,
// with no --base the repository's default branch (one GET first), and the
// body from --body-file (a file, and "-" for stdin); -d and -R are gh's short
// spellings.
func TestGhPrCreateFillsHeadBaseAndBodyFile(t *testing.T) {
	p := newCreateProxy(t)
	f := filepath.Join(t.TempDir(), "body.md")
	if err := os.WriteFile(f, []byte("from a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if rc, _, errs := p.run(crRepo, "", "pr", "create", "-d", "-R", crRepo, "--title", "T", "--body-file", f); rc != 0 {
		t.Fatalf("--body-file: rc %d %s", rc, errs)
	}
	if rc, _, errs := p.run(crRepo, "from stdin", "pr", "create", "--draft", "--title", "T", "-F", "-", "--base", "release"); rc != 0 {
		t.Fatalf("--body-file -: rc %d %s", rc, errs)
	}
	seen, bodies := p.requests()
	wantSeen := []string{"GET repos/" + crRepo + " " + crTok, "POST repos/" + crRepo + "/pulls " + crTok, "POST repos/" + crRepo + "/pulls " + crTok}
	if !reflect.DeepEqual(seen, wantSeen) {
		t.Fatalf("requests %q, want %q", seen, wantSeen)
	}
	want := []map[string]any{
		{"title": "T", "body": "from a file", "head": crBranch, "base": crBase, "draft": true},
		{"title": "T", "body": "from stdin", "head": crBranch, "base": "release", "draft": true},
	}
	if !reflect.DeepEqual(bodies, want) {
		t.Fatalf("bodies %v, want %v", bodies, want)
	}
}

// TestGhPrCreateRefusesWithoutDraftOrOutsideItsOwnRepository: no --draft, a
// pod with no repository of its own (an officer instance's or the chief's:
// their rows carry none), another repository, and a head in another
// repository are each refused with exit 1 and NOTHING sent.
func TestGhPrCreateRefusesWithoutDraftOrOutsideItsOwnRepository(t *testing.T) {
	p := newCreateProxy(t)
	for name, c := range map[string]struct {
		own  string
		args []string
		says string
	}{
		"no --draft":      {crRepo, []string{"pr", "create", "--title", "T", "--head", crHead}, "without --draft"},
		"--draft=false":   {crRepo, []string{"pr", "create", "--draft=false", "--title", "T"}, "takes no value"},
		"an officer pod":  {"", []string{"pr", "create", "--draft", "--title", "T", "--head", crHead}, "no repository of its own"},
		"another repo":    {crRepo, []string{"pr", "create", "--draft", "-R", "other-org/other-app", "--title", "T"}, "not this agent's own repository"},
		"a fork's branch": {crRepo, []string{"pr", "create", "--draft", "--title", "T", "--head", "someone:fix"}, "another repository"},
		"no title":        {crRepo, []string{"pr", "create", "--draft", "--head", crHead}, "--title is required"},
		"head is base":    {crRepo, []string{"pr", "create", "--draft", "--title", "T", "--head", crBase, "--base", crBase}, "push your work"},
	} {
		rc, _, errs := p.run(c.own, "", c.args...)
		if rc != 1 || !strings.Contains(errs, c.says) {
			t.Errorf("%s: rc %d, stderr %q, want 1 saying %q", name, rc, errs, c.says)
		}
	}
	if seen, _ := p.requests(); len(seen) != 0 {
		t.Fatalf("refusals reached the proxy: %q", seen)
	}
	// Control: the same proxy takes the draft from the agent's own pod.
	if rc, _, errs := p.run(crRepo, "", "pr", "create", "--draft", "--title", "T", "--head", crHead, "--base", crBase); rc != 0 {
		t.Fatalf("control: rc %d %s", rc, errs)
	}
}

// TestGhPrCreateSaysWhatToDoWhenTheProxyRefuses: a refusal from the proxy or
// GitHub (no approved github grant; a read-only token) is exit 1 with GitHub's
// message and the pointer to connector_status and the owner's approval.
func TestGhPrCreateSaysWhatToDoWhenTheProxyRefuses(t *testing.T) {
	p := newCreateProxy(t)
	p.status = http.StatusForbidden
	rc, out, errs := p.run(crRepo, "", "pr", "create", "--draft", "--title", "T", "--head", crHead, "--base", crBase)
	if rc != 1 || out != "" || !strings.Contains(errs, "HTTP 403: Resource not accessible by integration") ||
		!strings.Contains(errs, `connector_status{name: "github"}`) {
		t.Fatalf("rc %d, stdout %q, stderr %q", rc, out, errs)
	}
}

// TestGhPrCreateSaysWhatToDoWhenTheDefaultBranchReadIsRefused: with no
// --base, the default-branch read refused by the proxy (no grant yet) is exit
// 1 with GitHub's message and the same pointer to connector_status — and no
// create is sent.
func TestGhPrCreateSaysWhatToDoWhenTheDefaultBranchReadIsRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusTeapot)
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"message":"no approved grant"}`)
	}))
	defer srv.Close()
	var out, errb bytes.Buffer
	env := map[string]string{"MUSTER_CONNECT_URL": srv.URL, "MUSTER_HOOK_TOKEN": crTok, "CCD_REPO": crRepo}
	g := &ghShim{stdout: &out, stderr: &errb, stdin: strings.NewReader(""), getenv: func(k string) string { return env[k] },
		http: srv.Client(), branch: func() (string, error) { return crHead, nil }}
	rc := g.run([]string{"pr", "create", "--draft", "--title", "T"})
	if rc != 1 || !strings.Contains(errb.String(), "HTTP 403: no approved grant") || !strings.Contains(errb.String(), `connector_status{name: "github"}`) {
		t.Fatalf("rc %d, stderr %q", rc, errb.String())
	}
}
