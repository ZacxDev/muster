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

// theProduct is what CI's checks read because they judge it. Everything else CI
// runs or reads is in one of the Lander's two lists: the core, which asks the
// owner (lander.DefaultGatePaths), or watched, which lands alone with the
// reviewers told (lander.DefaultWatchedPaths).
var theProduct = map[string]string{
	"deploy/":                "compose-check.sh and the install tests judge it",
	"images/":                "each image's own test judges it",
	"examples/finance-demo/": "its own tests judge it",
	"internal/":              "Go tests judge it",
	"cmd/":                   "Go tests judge it",
	"web/":                   "the browser suite judges it",
	"charts/":                "tests/chart judges it",
	".claude-plugin/":        "claude_plugin_test.py judges it",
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
// list it runs or reads, and wants each one in the core or watched
// unless it is the product: a new check cannot be forgotten.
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
		if in(lists, f) == "" {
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
	core := 0
	for f, from := range by {
		list, product := in(lists, f), false
		for p := range theProduct {
			product = product || strings.HasPrefix(f, p)
		}
		if list == "" && !product {
			t.Errorf("%s runs or reads %s, which is in neither of the Lander's lists and is not the product", from, f)
		}
		if list == "core" {
			core++
		}
	}
	if core < 8 {
		t.Errorf("control: only %d files CI runs are in the core", core)
	}
	// And the lists name nothing that is gone.
	for _, pat := range slices.Concat(lander.DefaultGatePaths(), lander.DefaultWatchedPaths) {
		if strings.HasSuffix(pat, "/") {
			if _, err := os.Stat(filepath.Join(root, pat)); err != nil {
				t.Errorf("the Lander's lists name %s, which is not there", pat)
			}
		} else if m, err := filepath.Glob(filepath.Join(root, pat)); err != nil || len(m) == 0 {
			t.Errorf("the Lander's lists name %s, which matches nothing", pat)
		}
	}
}

// lists is the two of them, the core first: a file in both is core.
var lists = []struct {
	name  string
	paths []string
}{{"core", lander.DefaultGatePaths()}, {"watched", lander.DefaultWatchedPaths}}

// in is the list f is in, "" for none.
func in(ls []struct {
	name  string
	paths []string
}, f string) string {
	for _, l := range ls {
		if len(officership.SensitiveFiles(l.paths, []officership.File{{Path: f}})) > 0 {
			return l.name
		}
	}
	return ""
}
