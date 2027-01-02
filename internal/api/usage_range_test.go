package api

import (
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// usagePageFor is /usage?days=<days> over a fixed report of days.
func usagePageFor(t *testing.T, days string, rep []chiefusage.Day) string {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{ChiefUsage: plainUsage{rep: chiefusage.Report{Days: rep}}})
	rec := httptest.NewRecorder()
	s.handleUsagePage(rec, httptest.NewRequest(http.MethodGet, "/usage?days="+days, nil).WithContext(asRole(authz.RoleAdmin)))
	return mainOf(t, rec.Body.String())
}

func emptyDays(n int) []chiefusage.Day {
	out := make([]chiefusage.Day, n)
	for i := range out {
		out[i].Day = time.Date(2000, 1, 1+i, 0, 0, 0, 0, time.UTC)
	}
	return out
}

// TestAQuietUsageWindowIsOneLine (UI audit B11): a window with no message and
// no reply in any of its days is one line naming the window — not a card per
// empty day; one day with anything in it draws the days. Red before: seven
// "0 messages" cards.
func TestAQuietUsageWindowIsOneLine(t *testing.T) {
	for days, n := range map[string]int{"7": 7, "30": 30} {
		page := usagePageFor(t, days, emptyDays(n))
		if !strings.Contains(page, `<li class="text-sm text-fg2" data-usage-days-empty>Nothing in the last `+days+` days.</li>`) {
			t.Errorf("a quiet %s days is not one line:\n%s", days, page)
		}
		if c := strings.Count(page, "data-usage-day="); c != 0 {
			t.Errorf("a quiet %s days draws %d day cards", days, c)
		}
	}
	busy := emptyDays(7)
	busy[3].Turns = 1
	page := usagePageFor(t, "7", busy)
	if c := strings.Count(page, "data-usage-day="); c != 7 || strings.Contains(page, "data-usage-days-empty") {
		t.Errorf("a window with one reply draws %d day cards (and the quiet line: %v), want its 7", c, strings.Contains(page, "data-usage-days-empty"))
	}
}

// TestTheUsageRangeIsASegmentedSwitch (UI audit B30): the window is one
// switch whose shown segment is filled and marked aria-current="page" — for
// 7 days and for 30 — each segment 44px tall. Red before: two underlined
// links, neither marked as the one shown.
func TestTheUsageRangeIsASegmentedSwitch(t *testing.T) {
	seg := regexp.MustCompile(`<a href="/usage\?days=(\d+)"( aria-current="page")? class="([^"]*)" data-usage-window="(\d+)">Last \d+ days</a>`)
	for _, shown := range []string{"7", "30"} {
		page := usagePageFor(t, shown, emptyDays(1))
		if !strings.Contains(page, `<nav class="`+usageRangeClass+`" aria-label="Window">`) {
			t.Errorf("%s: the range is not one switch", shown)
		}
		ms := seg.FindAllStringSubmatch(page, -1)
		if len(ms) != 2 {
			t.Fatalf("%s: %d segments, want 2:\n%s", shown, len(ms), page)
		}
		for _, m := range ms {
			cur := m[2] != ""
			if cur != (m[1] == shown) {
				t.Errorf("%s shown: the %s days segment aria-current = %v", shown, m[1], cur)
			}
			filled := strings.Contains(" "+m[3]+" ", " bg-accent ")
			if filled != cur || !strings.Contains(m[3], "min-h-[44px]") || strings.Contains(m[3], "underline") {
				t.Errorf("%s shown: the %s days segment's class %q", shown, m[1], m[3])
			}
		}
	}
}
