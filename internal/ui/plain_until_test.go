package ui

import (
	"strings"
	"testing"
	"time"
)

// A share link's end reads "until Jan 3, 2000", never "until on Jan 3, 2000":
// PlainWhen's "on" belongs after a bare noun, not after "until". The whole
// <time> is pinned, so the redraw flag and the server's words move together.
func TestPlainUntilHasNoOn(t *testing.T) {
	now := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	cases := []struct {
		at   time.Time
		want string
	}{
		{now.Add(time.Hour), `<time datetime="2000-01-02T04:04:05Z" data-plain-when="946785845000" data-plain-when-prefix="until " data-plain-when-bare="">until today</time>`},
		{now.Add(25 * time.Hour), `<time datetime="2000-01-03T04:04:05Z" data-plain-when="946872245000" data-plain-when-prefix="until " data-plain-when-bare="">until Jan 3</time>`},
		{time.Date(2001, 2, 3, 0, 0, 0, 0, time.UTC), `<time datetime="2001-02-03T00:00:00Z" data-plain-when="981158400000" data-plain-when-prefix="until " data-plain-when-bare="">until Feb 3, 2001</time>`},
	}
	for _, c := range cases {
		if got := PlainUntilHTML(c.at, now); got != c.want {
			t.Errorf("PlainUntilHTML(%s):\n got %s\nwant %s", c.at, got, c.want)
		}
	}
	// The other screens keep PlainWhen's "on".
	if got := PlainWhenHTML("expires ", now.Add(25*time.Hour), now); !strings.HasSuffix(got, `>expires on Jan 3</time>`) {
		t.Errorf("PlainWhenHTML changed: %s", got)
	}
	// The redraw drops "on" only where the flag is.
	if !strings.Contains(plainWhenJS, `hasAttribute('data-plain-when-bare') && day.indexOf('on ') === 0`) {
		t.Error("plainWhenJS no longer drops \"on\" for data-plain-when-bare")
	}
}

// Every share-link end on the Share page and a guest's list uses it.
func TestShareNoteSaysUntilWithoutOn(t *testing.T) {
	now := time.Date(2000, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, kind := range []string{"read", "full"} {
		got := SessionShareWords(kind, now.Add(25*time.Hour), now)
		if strings.Contains(got, "until on") || !strings.Contains(got, ">until Jan 3</time>.") {
			t.Errorf("kind=%s: %s", kind, got)
		}
	}
}
