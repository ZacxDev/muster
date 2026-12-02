package officers_test

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// THE DAILY BUDGET HAS ONE ACCESSOR (Officer.DailyBudget), AND THIS IS ITS
// LEDGER. A limit set on an officer's page (officer_defs.daily_limit_usd) is
// only enforced if every reader of a budget asks DailyBudget; a reader of the
// declared daily_budget_usd alone (Budget.DeclaredUSD) is a reader the page's
// limit does not reach. So the set of files that touch the declared value, or
// the stored limit's column, is pinned EXACTLY: it fails when it grows (a new
// reader that bypasses the accessor) and when it shrinks (a ledger that no
// longer says where the reads are).
func TestTheDailyBudgetHasOneAccessor(t *testing.T) {
	root := filepath.Join("..", "..")
	pinned := map[string][]string{
		// The field itself, its parse, and DailyBudget.
		`\.DeclaredUSD\b`: {"internal/officers/budget.go"},
		// The stored limit: read and written by the built-in store only
		// (budget.go names the column in DailyCap's doc).
		`daily_limit_usd`: {"internal/officers/budget.go", "internal/officers/builtin/daily_limit.go"},
	}
	for pat, want := range pinned {
		re := regexp.MustCompile(pat)
		var got []string
		matched := 0
		for _, dir := range []string{"internal", "cmd"} {
			err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
					return nil
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				if re.Match(b) {
					rel, _ := filepath.Rel(root, p)
					got = append(got, filepath.ToSlash(rel))
					matched++
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		// Instrument check: the pattern must find the files it pins (a pattern
		// that matched nothing would pass every reader).
		if matched == 0 {
			t.Fatalf("%s matched no file: the ledger's pattern no longer finds the reads", pat)
		}
		sort.Strings(got)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("files reading %s: %v, want exactly %v — read a budget through Officer.DailyBudget (budget.go), never the declared value alone", pat, got, want)
		}
	}
}
