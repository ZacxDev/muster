package api

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
)

// TestAPostTimeIsOnlyAMatchedScheduleOnItsDay pins contentWhenWords' "Posts
// around …": a time is said only when a schedule matched to the entry's
// venue fires ON the entry's post day (in its own zone); otherwise just its
// day. A schedule of another venue is never used, nor a fire after the day.
// The entry is an Instagram one for Tue 15 Jan 2030, seen on the 10th.
func TestAPostTimeIsOnlyAMatchedScheduleOnItsDay(t *testing.T) {
	now := time.Date(2030, 1, 10, 12, 0, 0, 0, time.UTC)
	bound := now.Add(-time.Hour)
	cs := plugins.ContentSet{Status: plugins.ContentSetApproved, ExpiresAt: now.Add(60 * 24 * time.Hour)}
	entry := func(tz string) plugins.ContentEntry {
		return plugins.ContentEntry{Venue: plugins.VenueInstagram, PostOn: time.Date(2030, 1, 15, 0, 0, 0, 0, time.UTC), TZ: tz, MediaBoundAt: &bound}
	}
	sched := func(venue, cron string) builtin.Schedule {
		p, _ := json.Marshal(map[string]string{"venue": venue})
		return builtin.Schedule{Name: "post-" + venue, Cron: cron, Enabled: true, Payload: p}
	}
	for _, c := range []struct {
		name   string
		tz     string
		scheds []builtin.Schedule
		want   string
	}{
		{"matched, daily 17:30", "UTC", []builtin.Schedule{sched(plugins.VenueInstagram, "30 17 * * *")}, "Posts around Tue 15 Jan 2030, 17:30 UTC"},
		{"matched, Tuesdays 09:05", "UTC", []builtin.Schedule{sched(plugins.VenueInstagram, "5 9 * * 2")}, "Posts around Tue 15 Jan 2030, 09:05 UTC"},
		{"only another venue's", "UTC", []builtin.Schedule{sched(plugins.VenueX, "0 9 * * *")}, "Posts on Tue 15 Jan 2030"},
		{"matched, Mondays only (fires after the day)", "UTC", []builtin.Schedule{sched(plugins.VenueInstagram, "0 9 * * 1"), sched(plugins.VenueX, "0 9 * * *")}, "Posts on Tue 15 Jan 2030"},
		{"matched, its zone's day (03:00 UTC is 22:00 the day before in New York)", "America/New_York", []builtin.Schedule{sched(plugins.VenueInstagram, "0 3 * * *")}, "Posts around Tue 15 Jan 2030, 22:00 EST"},
		{"none", "UTC", nil, "Posts on Tue 15 Jan 2030"},
	} {
		if got := contentWhenWords(cs, entry(c.tz), c.scheds, now); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
