package cronspec

import "testing"

// TestDescribe pins the words a schedule is shown in, literally. The
// boundaries: a minute step that divides 60 (*/15) is "every 15 minutes",
// one that does not (*/7: …:49, :56, then :00) is NOT and is custom; an
// hour step that divides 24 (*/6) is named, */5 is not; a month restriction
// and a day pair the words cannot say are custom; anything Parse refuses is
// custom.
func TestDescribe(t *testing.T) {
	for _, c := range []struct{ expr, want string }{
		{"* * * * *", "Every minute"},
		{"*/1 * * * *", "Every minute"},
		{"*/15 * * * *", "Every 15 minutes"},
		{"*/30 * * * *", "Every 30 minutes"},
		{"*/7 * * * *", CustomWords},
		{"0 * * * *", "Every hour, on the hour"},
		{"30 * * * *", "Every hour at 30 minutes past"},
		{"0 * * * 1-5", "Weekdays, every hour, on the hour"},
		{"0 */6 * * *", "Every 6 hours from 00:00 UTC"},
		{"15 */2 * * *", "Every 2 hours from 00:15 UTC"},
		{"0 */5 * * *", CustomWords},
		{"0 9 * * *", "Every day at 09:00 UTC"},
		{"30 8 * * *", "Every day at 08:30 UTC"},
		{"0 9 * * 1-5", "Weekdays at 09:00 UTC"},
		{"0 9 * * 1", "Mondays at 09:00 UTC"},
		{"0 9 * * 7", "Sundays at 09:00 UTC"},
		{"0 10 * * 0,6", "Weekends at 10:00 UTC"},
		{"0 9 * * 1,3,5", "Mondays, Wednesdays and Fridays at 09:00 UTC"},
		{"0 9,17 * * *", "Every day at 09:00 and 17:00 UTC"},
		{"0 9-17 * * 1-5", "Weekdays, every hour from 09:00 to 17:00 UTC"},
		{"0 6 1 * *", "On the 1st of every month at 06:00 UTC"},
		{"0 6 22 * *", "On the 22nd of every month at 06:00 UTC"},
		{"0 6 13 * *", "On the 13th of every month at 06:00 UTC"},
		{"0 6 1 1 *", CustomWords},
		{"0 6 1 * 1", CustomWords},
		{"*/15 9 * * *", CustomWords},
		{"0 25 * * *", CustomWords},
		{"not a cron", CustomWords},
	} {
		if got := Describe(c.expr); got != c.want {
			t.Errorf("Describe(%q) = %q, want %q", c.expr, got, c.want)
		}
	}
}
