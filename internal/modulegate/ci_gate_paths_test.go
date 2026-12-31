package modulegate

import (
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// notTheGate is every file CI runs, or reads through a file it runs, that the
// Lander does NOT ask the owner about (lander.DefaultGatePaths), and why.
// 🔴 The reason is always one of three: a test of the product, which the
// reviewers are told to guard; the product itself, which tests judge; or data
// whose narrowing another file here refuses.
var notTheGate = map[string]string{
	// A new or changed spec moves it. What a spec IS is spec-files.mjs's, and
	// verdict.mjs refuses one that no leg ran.
	"e2e/legs.json": "data: a spec left out is refused by verdict.mjs --all",
	// The browser suite's own set-up: it starts the server under test and signs
	// in. (require-full.ts, which says what a run must have, is the gate's.)
	"e2e/lib/env.ts":    "data: the ports and names of the servers under test",
	"e2e/lib/server.ts": "starts the server under test: the specs judge it",
	"e2e/lib/signin.ts": "signs in: the specs judge it",
	// Tests of the product, run by name.
	"e2e/*.test.mjs":                   "tests of the product",
	"examples/finance-demo/":           "an example and its tests",
	"images/stt-cohere/":               "an image and its tests",
	"images/stt-nemotron/":             "an image and its tests",
	"images/claude-code-agent/":        "an image: its smoke test drives it",
	"tests/fake-llm/":                  "a stand-in for a model and its test",
	"deploy/":                          "the product: compose-check.sh judges it",
	"scripts/changelog-bump.sh":        "a release tool: changelog-bump-test.sh judges it",
	"scripts/dev-hook-token.sh":        "a developer's tool: its test judges it",
	"scripts/gen-how-diagrams.py":      "makes a document's drawings: its test judges it",
	"scripts/leakscan-rehash.py":       "a maintainer's tool: nothing in CI runs it",
	"scripts/release-install-block.sh": "a release tool: the release tests judge it",
	"scripts/release-manifests.py":     "a release tool: its test judges it",
	"scripts/release-notes.py":         "a release tool: its test judges it",
	"scripts/with-test-pg.sh":          "a developer's database: CI has its own",
	"package.json":                     "the stylesheet's tools: CI compares what they make",
	"docker-compose.test.yml":          "a developer's database: CI has its own",
	".claude-plugin/":                  "the product: claude_plugin_test.py judges it",
	"e2e/docshots/":                    "a spec: verdict.mjs --docshots counts it",
	"e2e/gotrue/compose.yml":           "a sign-in server for the browser suite",
	"tests/compose-chief.override.yml": "what a check starts, not what it decides",
	"tailwind.pages.config.js":         "the product's style: CI compares what it makes",
	"internal/":                        "Go, or data of it: Go tests judge it",
	"cmd/":                             "Go: Go tests judge it",
	"web/":                             "the product",
	"charts/":                          "the product: tests/chart judges it",
}

var (
	pathToken = regexp.MustCompile(`[A-Za-z0-9_@./-]+`)
	comment   = regexp.MustCompile(`^\s*(#|//|\*)`)
	// implied is what a command reads without naming it, in the directory it
	// runs in.
	implied = map[string][]string{
		"npm": {"package.json", "package-lock.json"}, "npx": {"package.json", "package-lock.json"},
		"playwright": {"playwright.config.ts"}, "make": {"Makefile"}, "nix": {"flake.nix", "flake.lock"},
	}
	runs = []string{".py", ".sh", ".mjs", ".js", ".ts", ".nix", ".json", ".lock", ".txt", ".yml"}
)

// TestTheGateFilesAreWhatCIRuns follows ci.yml through every script, config and
// list it runs or reads, and wants each one either in the Lander's gate set or
// in notTheGate with a reason: a new check cannot be forgotten, and a reason
// for a file that is gone does not stay.
//
// WHAT THIS CANNOT SEE: a file named only by a value put together at run time.
func TestTheGateFilesAreWhatCIRuns(t *testing.T) {
	root := moduleRoot(t)
	there := func(f string) bool {
		st, err := os.Stat(filepath.Join(root, f))
		return err == nil && st.Mode().IsRegular()
	}
	refs := func(f string) []string {
		b, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		dirs := []string{".", path.Dir(f)}
		if strings.HasPrefix(f, ".github/") || f == "Makefile" {
			dirs = append(dirs, "e2e") // the one directory CI changes to
		}
		var out []string
		add := func(name string) {
			for _, d := range dirs {
				for _, ext := range []string{"", ".ts", ".mjs"} {
					if p := path.Join(d, name+ext); !strings.HasPrefix(p, "..") && slices.Contains(append(runs, ""), path.Ext(p)) && (path.Ext(p) != "" || p == "Makefile") && there(p) {
						out = append(out, p)
					}
				}
			}
		}
		for _, l := range strings.Split(string(b), "\n") {
			if comment.MatchString(l) {
				continue
			}
			for _, tok := range pathToken.FindAllString(l, -1) {
				add(tok)
				if strings.HasPrefix(f, ".github/") || f == "Makefile" {
					for _, name := range implied[tok] {
						add(name)
					}
				}
			}
		}
		return out
	}
	by := map[string]string{}
	todo := []string{".github/workflows/ci.yml"}
	by[todo[0]] = "itself"
	for len(todo) > 0 {
		f := todo[0]
		todo = todo[1:]
		if ext := path.Ext(f); slices.Contains([]string{".json", ".lock", ".txt"}, ext) {
			continue // read, not run
		}
		if why, skip := exempt(f); skip && !strings.HasPrefix(why, "starts") {
			continue // what the product reads is the product
		}
		for _, r := range refs(f) {
			if by[r] == "" {
				by[r] = f
				todo = append(todo, r)
			}
		}
	}
	if len(by) < 60 || by["e2e/verdict.mjs"] == "" || by["e2e/lib/require-full.ts"] == "" || by["scripts/check-compose-default.sh"] == "" {
		t.Fatalf("control: only %d files were found from ci.yml: %v", len(by), by)
	}
	used := map[string]bool{}
	for f, from := range by {
		gate := len(officership.SensitiveFiles(lander.DefaultGatePaths, []officership.File{{Path: f}})) > 0
		pat, out := exemptBy(f)
		used[pat] = used[pat] || out
		switch {
		case !gate && !out:
			t.Errorf("%s runs or reads %s, which is neither in lander.DefaultGatePaths nor in notTheGate", from, f)
		case gate && out && !strings.Contains(pat, "*") && !strings.HasSuffix(pat, "/"):
			t.Errorf("%s is in the gate set and in notTheGate", f)
		}
	}
	for pat := range notTheGate {
		if !used[pat] && !slices.Contains([]string{"internal/", "cmd/", "web/", "charts/"}, pat) {
			t.Errorf("notTheGate names %s, which CI does not reach any more", pat)
		}
	}
	// And the set itself names nothing that is gone.
	for _, pat := range lander.DefaultGatePaths {
		if strings.HasSuffix(pat, "/") {
			if _, err := os.Stat(filepath.Join(root, pat)); err != nil {
				t.Errorf("lander.DefaultGatePaths names %s, which is not there", pat)
			}
		} else if m, err := filepath.Glob(filepath.Join(root, pat)); err != nil || len(m) == 0 {
			t.Errorf("lander.DefaultGatePaths names %s, which matches nothing", pat)
		}
	}
}

func exemptBy(f string) (string, bool) {
	for pat := range notTheGate {
		if ok, _ := path.Match(pat, f); ok || (strings.HasSuffix(pat, "/") && strings.HasPrefix(f, pat)) {
			return pat, true
		}
	}
	return "", false
}

func exempt(f string) (string, bool) {
	pat, ok := exemptBy(f)
	return notTheGate[pat], ok
}
