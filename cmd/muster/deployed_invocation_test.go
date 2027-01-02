//go:build !muster_client_only && !windows

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// The DEPLOYED-INVOCATION seams: the exact argv a container runtime executes,
// and the exact environment a dispatched agent instance has, each run through
// the real built binary and a real kernel exec.
//
// 🔴 EVERY OTHER EXIT-CODE TEST IN THIS PACKAGE CALLS run() IN-PROCESS, AND
// run() IS NOT WHAT A CALLER OBSERVES. A container health probe and a hook
// script read the PROCESS exit status, which main() produces by handing run()'s
// return to os.Exit; and a probe's argv is written in deploy files no Go test
// otherwise reads. So two defects pass every in-process test:
//
//   - main() dropping run()'s return (any exit becomes 0): TestExitCodeMapping
//     stays green, every health probe reports a dead server healthy, and every
//     script reads a failure as success;
//   - a probe argv that no longer reaches the server role (a renamed symlink,
//     a client verb spelled where a role was meant): the unit tests of
//     runHealthcheck stay green, and the container is never healthy, so
//     `docker compose up --wait` and the image's HEALTHCHECK never settle.
//
// These read the argv out of the Dockerfile and deploy/docker-compose.yml
// themselves, so a probe edited in either file is the probe under test.

// fakeReadiness is a stand-in for the server's own listener: /readyz and
// /login answer the statuses given, and every path it is asked for is
// recorded, so a test can prove the probe reached THIS listener rather than
// passing or failing for some other reason.
type fakeReadiness struct {
	srv  *httptest.Server
	port string

	mu   sync.Mutex
	hits []string
}

func newFakeReadiness(t *testing.T, readyz, login int) *fakeReadiness {
	t.Helper()
	f := &fakeReadiness{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.hits = append(f.hits, r.URL.Path)
		f.mu.Unlock()
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(readyz)
			_, _ = w.Write([]byte("probe-fixture-readyz"))
		case "/login":
			w.WriteHeader(login)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	_, port, err := net.SplitHostPort(f.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	f.port = port
	return f
}

func (f *fakeReadiness) paths() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.hits...)
}

// deployedProbe is one health-probe argv as a deploy file spells it.
type deployedProbe struct {
	source string
	argv   []string
}

// dockerfileHealthcheck is the image's HEALTHCHECK exec-form CMD, the line
// continuation folded.
var dockerfileHealthcheck = regexp.MustCompile(`(?m)^HEALTHCHECK\b[^\n]*?(?:\\\n[^\n]*?)*\bCMD\s+(\[[^\]\n]*\])`)

// composeHealthcheckTest is a Compose `test:` exec-form list naming the
// healthcheck subcommand (the Postgres service's CMD-SHELL probe does not).
var composeHealthcheckTest = regexp.MustCompile(`(?m)^\s*test:\s*(\["CMD",[^\]\n]*"healthcheck"\])`)

// deployedHealthProbes reads every muster health-probe argv the deploy files
// ship. The count is pinned: a probe added to a third place, or one of these
// two dropped, must change this test on purpose.
func deployedHealthProbes(t *testing.T) []deployedProbe {
	t.Helper()
	read := func(rel string) string {
		b, err := os.ReadFile(filepath.Join("..", "..", rel))
		// The flake's check phase builds from an allowlisted source
		// (flake.nix, `onlyGo`) that carries no deploy files, so there the
		// file is absent by design. Anywhere else a missing file is a failure.
		if errors.Is(err, fs.ErrNotExist) && os.Getenv("NIX_BUILD_TOP") != "" {
			t.Skipf("%s is not in the nix build's filtered source; the CI test job runs this", rel)
		}
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	var out []deployedProbe
	parse := func(source, list string, dropCMD bool) {
		var argv []string
		if err := json.Unmarshal([]byte(list), &argv); err != nil {
			t.Fatalf("%s: the probe %s is not a JSON exec list: %v", source, list, err)
		}
		if dropCMD {
			argv = argv[1:]
		}
		out = append(out, deployedProbe{source: source, argv: argv})
	}
	for _, m := range dockerfileHealthcheck.FindAllStringSubmatch(read("Dockerfile"), -1) {
		parse("Dockerfile HEALTHCHECK", m[1], false)
	}
	for _, m := range composeHealthcheckTest.FindAllStringSubmatch(read("deploy/docker-compose.yml"), -1) {
		parse("deploy/docker-compose.yml healthcheck", m[1], true)
	}
	if len(out) != 2 {
		t.Fatalf("found %d muster health probes in the deploy files, want exactly 2 (the image's HEALTHCHECK and the Compose service's): %+v", len(out), out)
	}
	return out
}

// imagePathToBinary maps an absolute path inside the image to the built
// binary that path is: /muster is the binary, /muster-server a symlink to it
// (the Dockerfile's build stage makes it with `ln -s muster`).
func imagePathToBinary(t *testing.T, b builtBins, imagePath string) string {
	t.Helper()
	switch imagePath {
	case "/muster":
		return b.muster
	case "/muster-server", "/muster-migrate":
		return symlinkAs(t, b.muster, strings.TrimPrefix(imagePath, "/"))
	}
	t.Fatalf("a deploy file probes with %q, which is not a path the image ships (/muster, /muster-server, /muster-migrate)", imagePath)
	return ""
}

// TestEveryDeployedHealthProbeJudgesReadinessThroughTheBuiltBinary executes
// each probe argv exactly as the deploy file spells it, against a listener on
// the port MUSTER_PORT names, and asserts the PROCESS exit status a container
// runtime reads: 0 only when /readyz answers 200 and the sign-in page is
// served, non-zero otherwise.
//
// ⚠ THE NOT-READY LEGS ARE THE NEGATIVE CONTROL FOR THE READY LEG. A probe
// that exits 0 whatever it saw (a dropped exit status) passes the ready leg
// alone; one that never reaches the role (a client verb, exit 2) passes the
// not-ready legs alone. Only the pair pins the behaviour.
func TestEveryDeployedHealthProbeJudgesReadinessThroughTheBuiltBinary(t *testing.T) {
	b := roleBinaries(t)
	for _, p := range deployedHealthProbes(t) {
		for _, leg := range []struct {
			name          string
			readyz, login int
			wantZero      bool
			wantInStream  string
		}{
			{"ready", http.StatusOK, http.StatusOK, true, "/readyz ok"},
			{"readyz refuses", http.StatusServiceUnavailable, http.StatusOK, false, "probe-fixture-readyz"},
			{"sign-in refused", http.StatusOK, http.StatusServiceUnavailable, false, "sign-in page is refused"},
		} {
			t.Run(p.source+"/"+leg.name, func(t *testing.T) {
				f := newFakeReadiness(t, leg.readyz, leg.login)
				bin := imagePathToBinary(t, b, p.argv[0])
				got := execIn(t, roleEnv(t, "MUSTER_PORT="+f.port), bin, p.argv[1:]...)

				// The probe must have reached THIS listener's /readyz: without
				// it, a non-zero exit could be the probe failing for any reason
				// at all (a usage error, a wrong port) and the not-ready legs
				// would pass vacuously.
				if hits := f.paths(); len(hits) == 0 || hits[0] != "/readyz" {
					t.Fatalf("%v: the fake listener saw %v, want the probe's first request to be /readyz (exit %d, stderr %q)", p.argv, hits, got.code, got.stderr)
				}
				if leg.wantZero {
					if got.code != 0 || !strings.Contains(got.stdout, leg.wantInStream) {
						t.Fatalf("%v against a ready server: exit %d stdout %q stderr %q; want exit 0 and stdout naming %q", p.argv, got.code, got.stdout, got.stderr, leg.wantInStream)
					}
					return
				}
				if got.code == 0 || !strings.Contains(got.stderr, leg.wantInStream) {
					t.Fatalf("%v against a server that is not ready (%s): exit %d stderr %q; want a non-zero exit and stderr naming %q", p.argv, leg.name, got.code, got.stderr, leg.wantInStream)
				}
			})
		}
	}
}

// envInstanceToken is the credential the CLI test below puts in the
// environment. Distinct from every other fixture token in this package, so a
// match on it is a match on THIS test's plumbing.
const envInstanceToken = "deployed-env-only-token-never-printed"

// TestTheBuiltCLIExitsWithTheDocumentedCodeFromEnvironmentConfigAlone runs the
// built client the way a dispatched agent instance does: no --api-url, no
// --token, only MUSTER_API_URL and MUSTER_TOKEN in a real process environment
// (os.Getenv, not the harness's injected getenv). It asserts the PROCESS exit
// status for each server condition, that the credential travelled from the
// environment to the wire, that a failure leaves stdout empty at the file
// descriptor, and that the token never reaches either stream.
func TestTheBuiltCLIExitsWithTheDocumentedCodeFromEnvironmentConfigAlone(t *testing.T) {
	b := roleBinaries(t)
	h := newHarness(t)
	h.version = probeRelease // the binary's own stamp: no skew notice on stderr
	h.json("GET /api/tasks", http.StatusOK, `[]`)
	h.json("GET /api/tasks/404", http.StatusNotFound, `{"error":"task not found"}`)
	h.json("GET /api/tasks/401", http.StatusUnauthorized, `{"error":"invalid or missing hook token"}`)
	h.json("GET /api/tasks/500", http.StatusInternalServerError, `{"error":"boom"}`)
	h.json("GET /api/tasks/409", http.StatusConflict, `{"error":"task is in progress"}`)

	cases := []struct {
		name string
		args []string
		want int
	}{
		{"200 JSON", []string{"task", "ls"}, exitOK},
		{"404 on a known route", []string{"task", "get", "404"}, exitNotFound},
		{"401", []string{"task", "get", "401"}, exitAuth},
		{"500", []string{"task", "get", "500"}, exitServerError},
		{"409", []string{"task", "get", "409"}, exitConflict},
		// No route registered for this id: the router's own text/plain 404.
		{"router 404", []string{"task", "get", "7"}, exitRouteAbsent},
	}
	env := roleEnv(t, "MUSTER_API_URL="+h.srv.URL, "MUSTER_TOKEN="+envInstanceToken)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := len(h.nonHealthRequests())
			got := execIn(t, env, b.muster, tc.args...)
			if got.code != tc.want {
				t.Fatalf("muster %v: process exit %d, want %d (stdout %q stderr %q)", tc.args, got.code, tc.want, got.stdout, got.stderr)
			}
			reqs := h.nonHealthRequests()
			if len(reqs) != before+1 {
				t.Fatalf("muster %v: the server saw %d API requests, want exactly 1", tc.args, len(reqs)-before)
			}
			if auth := reqs[len(reqs)-1].auth; auth != "Bearer "+envInstanceToken {
				t.Fatalf("muster %v: Authorization %q, want the MUSTER_TOKEN from the process environment", tc.args, auth)
			}
			if strings.Contains(got.stdout, envInstanceToken) || strings.Contains(got.stderr, envInstanceToken) {
				t.Fatalf("muster %v printed the token (stdout %q stderr %q)", tc.args, got.stdout, got.stderr)
			}
			if tc.want == exitOK {
				if strings.TrimSpace(got.stdout) == "" || !json.Valid([]byte(got.stdout)) {
					t.Fatalf("muster %v: stdout %q, want the JSON body", tc.args, got.stdout)
				}
				return
			}
			if got.stdout != "" {
				t.Fatalf("muster %v failed (exit %d) but wrote to stdout: %q — a caller piping into jq would parse it", tc.args, got.code, got.stdout)
			}
			if strings.TrimSpace(got.stderr) == "" {
				t.Fatalf("muster %v failed (exit %d) with nothing on stderr", tc.args, got.code)
			}
		})
	}
}
