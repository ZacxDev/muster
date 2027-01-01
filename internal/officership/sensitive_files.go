package officership

import (
	"sort"

	"github.com/ZacxDev/muster/internal/officers"
)

// 🔴 IN A FILE OF ITS OWN, for the same reason as officers.SensitiveMatch.

// SensitiveFiles are the changed paths (a rename's old path included) that
// match any pattern, sorted and unique.
func SensitiveFiles(patterns []string, files []File) []string {
	set := map[string]bool{}
	for _, f := range files {
		for _, p := range []string{f.Path, f.Previous} {
			if p == "" {
				continue
			}
			for _, pat := range patterns {
				if officers.SensitiveMatch(pat, p) {
					set[p] = true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}
