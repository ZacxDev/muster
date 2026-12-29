package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/opencodehost/opencodetest"
)

// ocMachine is a machine's opencode setup for one doctor run; healthyOC's
// passes every check.
type ocMachine struct {
	version string // `opencode --version`; "" = opencode is not installed
	token   string // the token file's content; "" = none
	mode    os.FileMode
	env     string // added to muster-mirror's settings
	config  string // ~/.config/opencode/opencode.jsonc; "" = none
}

const ocSendOn = "MUSTER_MIRROR_INTERACTIVE=1\nMUSTER_MIRROR_OPENCODE_SEND=1\n"

const ocConfig = `{
  // muster's tools
  "mcp": {"servers": {"muster": {"type": "remote", "url": "http://127.0.0.1:47823/mcp", "oauth": false,
    "headers": {"Authorization": "Bearer {file:~/xdg/muster-mirror/mcp-secret}", "X-Muster-Client": "opencode"},},}},
}`

func tokenFileOf(url, token string) string {
	b, _ := json.Marshal(map[string]string{"url": url, "token": token})
	return string(b)
}

func healthyOC(srv *opencodetest.Server) ocMachine {
	return ocMachine{version: "opencode v2.6.7", token: tokenFileOf(srv.URL, srv.Issue()), mode: 0o600, env: ocSendOn, config: ocConfig}
}

// runDoctorOC runs doctor on a healthy machine whose opencode setup is oc.
func runDoctorOC(t *testing.T, oc ocMachine, extra ...string) doctorResult {
	t.Helper()
	fs := healthySystem()
	fs.opencode = oc.version
	return runDoctorAgainst(t, healthyMuster(), fs, doctorOpts{mirrorEnvExtra: oc.env, extra: extra, prepare: func(home string) {
		write := func(path, body string, mode os.FileMode) {
			if body == "" {
				return
			}
			if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600), os.Chmod(path, mode)); err != nil {
				t.Fatal(err)
			}
		}
		write(filepath.Join(home, ".muster", "opencode-token"), oc.token, oc.mode)
		write(filepath.Join(home, ".config", "opencode", "opencode.jsonc"), oc.config, 0o600)
	}})
}

func ocStatuses(r doctorResult) string {
	var out []string
	for _, n := range []string{"opencode", "opencode-pair", "opencode-send", "opencode-mcp"} {
		out = append(out, string(r.status(n)))
	}
	return strings.Join(out, " ")
}

// TestDoctorSaysNothingOfOpenCodeToSomebodyWithoutIt: no opencode and none of
// muster's setup for it: not one line, not even a SKIP.
func TestDoctorSaysNothingOfOpenCodeToSomebodyWithoutIt(t *testing.T) {
	r := runDoctorOC(t, ocMachine{})
	if got := ocStatuses(r); got != "   " || strings.Contains(r.stderr, "opencode") || r.code != exitOK {
		t.Fatalf("statuses %q, exit %d\n%s", got, r.code, r.stderr)
	}
}

// TestDoctorOpenCodeAllSetUpPasses is the positive control for every red case,
// and the only request made to opencode is one GET of its version.
func TestDoctorOpenCodeAllSetUpPasses(t *testing.T) {
	srv := opencodetest.New("fixture-password")
	t.Cleanup(srv.Close)
	oc := healthyOC(srv)
	r := runDoctorOC(t, oc)
	if got := ocStatuses(r); got != "PASS PASS PASS PASS" || r.code != exitOK {
		t.Fatalf("statuses %q, exit %d\n%s", got, r.code, r.stderr)
	}
	reqs := srv.Requests()
	if len(reqs) != 1 || reqs[0].Method != http.MethodGet || reqs[0].Path != "/api/info" {
		t.Fatalf("doctor asked opencode %+v", reqs)
	}
	var tf struct{ Token string }
	_ = json.Unmarshal([]byte(oc.token), &tf)
	if tf.Token == "" || strings.Contains(r.stderr+r.stdout, tf.Token) {
		t.Fatal("the opencode token is printed")
	}
}

// TestDoctorOpenCodeNotSetUpIsNeverAFailure: opencode is installed and nothing
// of muster's setup for it is: SKIPs that name the next step, exit 0.
func TestDoctorOpenCodeNotSetUpIsNeverAFailure(t *testing.T) {
	for version, want := range map[string]string{"opencode v2.6.7": "PASS SKIP SKIP SKIP", "1.19.5": "SKIP SKIP SKIP SKIP"} {
		r := runDoctorOC(t, ocMachine{version: version})
		if got := ocStatuses(r); got != want || r.code != exitOK {
			t.Fatalf("%s: statuses %q, want %q; exit %d\n%s", version, got, want, r.code, r.stderr)
		}
		if fix := r.check("opencode-pair").Fix; !strings.Contains(fix, "`muster-mirror opencode-pair`") {
			t.Errorf("%s: the pair step is not named: %q", version, fix)
		}
	}
}

// TestDoctorOpenCodeEachCheckGoesRedWhenBroken: the healthy setup with ONE
// thing broken FAILs exactly that check, says what is wrong and how to fix it.
func TestDoctorOpenCodeEachCheckGoesRedWhenBroken(t *testing.T) {
	entry := func(old, new string) func(*ocMachine, *opencodetest.Server) {
		return func(m *ocMachine, _ *opencodetest.Server) {
			if !strings.Contains(m.config, old) {
				t.Fatalf("instrument check: the config has no %q", old)
			}
			m.config = strings.Replace(m.config, old, new, 1)
		}
	}
	for _, c := range []struct {
		name, check, detail, fix string
		broke                    func(*ocMachine, *opencodetest.Server)
	}{
		{"opencode gone", "opencode", "opencode is not installed", "https://opencode.ai/v2/install", func(m *ocMachine, _ *opencodetest.Server) { m.version = "" }},
		{"opencode 1", "opencode", "this is opencode 1.19.5; muster works with opencode 2 or later", "`opencode upgrade --major`",
			func(m *ocMachine, _ *opencodetest.Server) { m.version = "1.19.5" }},
		{"no token", "opencode-pair", "not paired with opencode", "`muster-mirror opencode-pair`", func(m *ocMachine, _ *opencodetest.Server) { m.token = "" }},
		{"a token others can read", "opencode-pair", "readable by others", "`chmod 600 '", func(m *ocMachine, _ *opencodetest.Server) { m.mode = 0o644 }},
		{"not a token file", "opencode-pair", "is not an opencode token file", "`muster-mirror opencode-pair`", func(m *ocMachine, _ *opencodetest.Server) { m.token = "nonsense" }},
		{"a refused token", "opencode-pair", "opencode refused the token", "`muster-mirror opencode-pair`",
			func(_ *ocMachine, s *opencodetest.Server) { s.Rotate("rotated-fixture-password") }},
		{"an expired token", "opencode-pair", "the opencode token expired", "`muster-mirror opencode-pair`",
			func(m *ocMachine, s *opencodetest.Server) {
				m.token = tokenFileOf(s.URL, s.IssueAt(time.Now().Add(-time.Hour)))
			}},
		{"the server down", "opencode-pair", "cannot be reached", "`opencode service start`", func(_ *ocMachine, s *opencodetest.Server) { s.Close() }},
		{"sending on a view-only machine", "opencode-send", "view-only", "MUSTER_MIRROR_INTERACTIVE=1",
			func(m *ocMachine, _ *opencodetest.Server) { m.env = "MUSTER_MIRROR_OPENCODE_SEND=1\n" }},
		{"no config", "opencode-mcp", "not set up to use muster's tools", `"X-Muster-Client": "opencode"`, func(m *ocMachine, _ *opencodetest.Server) { m.config = "" }},
		{"another port", "opencode-mcp", "not set up to use muster's tools", "http://127.0.0.1:47823/mcp", entry("47823", "47999")},
		{"a config that does not parse", "opencode-mcp", "could not be read", "check the file", entry(`"mcp":`, `"mcp"`)},
		{"the entry turned off", "opencode-mcp", "is turned off", "replace that entry", entry(`"oauth": false`, `"disabled": true`)},
		{"the entry turned off, as opencode 1 spells it", "opencode-mcp", "is turned off", "replace that entry", entry(`"oauth": false`, `"enabled": false`)},
		{"no client header", "opencode-mcp", "lacks the header X-Muster-Client", "replace that entry", entry(`"X-Muster-Client"`, `"X-Other"`)},
		{"no secret", "opencode-mcp", "sends no secret", "replace that entry", entry(`"Authorization"`, `"X-Other"`)},
		{"a secret file that is not there", "opencode-mcp", "which is missing or empty", "replace that entry", entry("mcp-secret", "no-such-file")},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := opencodetest.New("fixture-password")
			t.Cleanup(srv.Close)
			oc := healthyOC(srv)
			c.broke(&oc, srv)
			r := runDoctorOC(t, oc)
			got := r.check(c.check)
			if got.Status != statusFail || !strings.Contains(got.Detail, c.detail) || !strings.Contains(got.Fix, c.fix) || r.code != exitServerError {
				t.Fatalf("%+v, exit %d; want a FAIL saying %q, fixed by %q", got, r.code, c.detail, c.fix)
			}
			if n := strings.Count(ocStatuses(r), "PASS"); n != 3 {
				t.Errorf("%q: want the other three to pass", ocStatuses(r))
			}
		})
	}
}

// TestDoctorOpenCodeSendOffIsNotAFailure: paired and not sending is a choice.
func TestDoctorOpenCodeSendOffIsNotAFailure(t *testing.T) {
	srv := opencodetest.New("fixture-password")
	t.Cleanup(srv.Close)
	oc := healthyOC(srv)
	oc.env = ""
	r := runDoctorOC(t, oc)
	if got := ocStatuses(r); got != "PASS PASS SKIP PASS" || r.code != exitOK {
		t.Fatalf("statuses %q, exit %d", got, r.code)
	}
	if fix := r.check("opencode-send").Fix; !strings.Contains(fix, "MUSTER_MIRROR_OPENCODE_SEND=1 and MUSTER_MIRROR_INTERACTIVE=1") {
		t.Errorf("the fix: %q", fix)
	}
}

// TestDoctorOpenCodeChecksCanBeSkipped: --skip takes their names.
func TestDoctorOpenCodeChecksCanBeSkipped(t *testing.T) {
	r := runDoctorOC(t, ocMachine{env: ocSendOn}, "--skip", "opencode,opencode-pair,opencode-send,opencode-mcp")
	if got := ocStatuses(r); got != "SKIP SKIP SKIP SKIP" || r.code != exitOK {
		t.Fatalf("statuses %q, exit %d\n%s", got, r.code, r.stderr)
	}
}

// TestStripJSONC: comments and trailing commas go; a string holding either
// does not change, and opencode 1's shape names its servers too.
func TestStripJSONC(t *testing.T) {
	in := "{ // a\n \"u\": \"http://x/*y*/,}\\\"//\", /* b */ \"l\": [1, 2,],\n}"
	var got struct {
		U string
		L []int
	}
	if err := json.Unmarshal(stripJSONC([]byte(in)), &got); err != nil || got.U != `http://x/*y*/,}"//` || len(got.L) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	for _, bad := range []string{`"open`, `"\`, `/*`, `/`, ``} {
		_ = stripJSONC([]byte(bad)) // must not run past the end
	}
	s, err := openCodeMCPServers([]byte(`{"mcp": {"muster": {"type": "remote", "url": "http://127.0.0.1:47823/mcp"}, "timeout": 5}}`))
	if err != nil || len(s) != 1 || s[0].url != "http://127.0.0.1:47823/mcp" {
		t.Fatalf("opencode 1's shape: %+v, %v", s, err)
	}
}
