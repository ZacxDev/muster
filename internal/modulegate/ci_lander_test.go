package modulegate

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/lander"
)

// TestCILanderBatchesRunTheSuiteAndPublishNothing pins ci.yml's half of the
// Lander (docs/design/lander.md): a push of a batch's test branch starts a
// run, a push of the branch it is built on does not (each merge is a push),
// and no job that can write — a package, the repository, an issue — runs for a
// batch, which may still be thrown away.
//
// WHAT THIS CANNOT SEE: it reads the YAML text, never how GitHub evaluates it.
func TestCILanderBatchesRunTheSuiteAndPublishNothing(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(moduleRoot(t), ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if lander.BatchPrefix != "lander-batch/" || strings.HasPrefix(lander.BuildPrefix, lander.BatchPrefix) {
		t.Fatalf("the Lander tests on %s and builds on %s", lander.BatchPrefix, lander.BuildPrefix)
	}
	if want := "  push:\n    branches: [main, 'lander-batch/**']\n"; !strings.Contains(src, want) {
		t.Errorf("ci.yml's push trigger is not exactly main and the Lander's batches:\n%s", want)
	}
	writes := regexp.MustCompile(`^(packages|contents|issues|actions|checks|pull-requests|statuses): write$`)
	seen := 0
	for _, line := range strings.Split(src[strings.Index(src, "\njobs:\n"):], "\n") {
		if !strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "   ") || strings.HasPrefix(line, "  #") || !strings.HasSuffix(line, ":") {
			continue
		}
		job := strings.TrimSuffix(strings.TrimSpace(line), ":")
		cond, may := "", false
		for _, l := range jobLines(src, job) {
			if l == "steps:" {
				break
			}
			if v, ok := strings.CutPrefix(l, "if:"); ok {
				cond = v
			}
			may = may || writes.MatchString(l)
		}
		if !may {
			continue
		}
		seen++
		if !strings.Contains(cond, "github.ref == 'refs/heads/main'") && !strings.Contains(cond, "github.ref_type == 'tag'") {
			t.Errorf("job %s can write, and its condition does not name main or a tag, so it would run for a Lander batch: %s", job, cond)
		}
	}
	// Positive control: the image jobs, main-red and the release.
	if seen < 5 {
		t.Fatalf("positive control FAILED: only %d jobs that can write were found", seen)
	}
}

// TestCILanderBatchesRestoreNoCache: every step of ci.yml that can bring a cache
// back is off for a batch. A cached test result is a pass nobody ran, and a
// cache can be left by anyone who can push a branch.
func TestCILanderBatchesRestoreNoCache(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(moduleRoot(t), ".github", "workflows", "ci.yml"))
	if err != nil {
		t.Fatal(err)
	}
	const off = "!startsWith(github.ref, 'refs/heads/lander-batch/')"
	step := regexp.MustCompile(`^( +)- `)
	var steps []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "#") {
			continue
		}
		if step.MatchString(l) || len(steps) == 0 {
			steps = append(steps, "")
		}
		steps[len(steps)-1] += l + "\n"
	}
	seen := map[string]int{}
	for _, s := range steps {
		first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
		is := func(action string) bool { return strings.Contains(s, "uses: "+action) }
		switch {
		case is("actions/cache/restore@"), is("actions/cache@"):
			seen["cache"]++
			if cond := regexp.MustCompile(`(?m)^ +if: (.*)$`).FindString(s); !strings.Contains(cond, off) {
				t.Errorf("%s restores a cache for a batch", first)
			}
		case is("actions/setup-go@"):
			seen["go"]++
			if !strings.Contains(s, "cache: false") && !strings.Contains(s, "cache: ${{ "+off+" }}") {
				t.Errorf("%s restores a cache for a batch", first)
			}
		case is("actions/setup-node@"), is("actions/setup-python@"):
			seen["node"]++
			if strings.Contains(s, " cache: ") && !strings.Contains(s, "cache: ${{ "+off+" && 'npm' || '' }}") {
				t.Errorf("%s restores a cache for a batch", first)
			}
		case strings.Contains(s, "type=gha"), strings.Contains(s, "cache-from"), is("Swatinem/"), is("cachix/cachix-action@"), is("DeterminateSystems/magic-nix-cache"):
			t.Errorf("%s brings back a cache this test does not know", first)
		}
	}
	if seen["cache"] != 1 || seen["go"] < 9 || seen["node"] < 4 {
		t.Fatalf("control: found %v", seen)
	}
}
