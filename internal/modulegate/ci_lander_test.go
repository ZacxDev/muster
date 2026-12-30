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
