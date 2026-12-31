package api

import (
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
)

// TestWholePostsPageNeverSplitsAPost: the owner's page (max 4 here) of reads
// read with one past the cap. Each case is the posts' send hours, newest
// first, one letter per read; the page is what is kept.
func TestWholePostsPageNeverSplitsAPost(t *testing.T) {
	base := time.Date(2000, 1, 2, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, reads, want string
		truncated         bool
	}{
		{"under the cap", "aab", "aab", false},
		{"exactly the cap", "aabb", "aabb", false},
		{"the cut inside a post drops that post", "aabbb", "aa", true},
		{"the cut on a post boundary keeps the last whole post", "aabbc", "aabb", true},
		{"one post over the cap is kept to the cap", "aaaaa", "aaaa", true},
	} {
		var rows []plugins.PostMetric
		for i, r := range c.reads {
			rows = append(rows, plugins.PostMetric{ReadID: int64(i + 1), SentAt: base.Add(-time.Duration(r-'a') * time.Hour)})
		}
		got, truncated := wholePostsPage(rows, 4)
		var b strings.Builder
		for _, pm := range got {
			b.WriteByte(byte('a' + int(base.Sub(pm.SentAt)/time.Hour)))
		}
		if b.String() != c.want || truncated != c.truncated {
			t.Errorf("%s: %q -> %q truncated %v; want %q truncated %v", c.name, c.reads, b.String(), truncated, c.want, c.truncated)
		}
	}
}
