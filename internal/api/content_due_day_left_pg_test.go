package api

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/plugins"
)

// dueDayLeft is officer_content_due's set_day_left per listed entry key; a
// listed entry without the field is a failure (the field is the contract).
func (w *outboundWorld) dueDayLeft(t *testing.T) map[string]int {
	t.Helper()
	raw := w.call("officer_content_due", `{}`)
	var got struct {
		Entries []struct {
			Key     string `json:"key"`
			DayLeft *int   `json:"set_day_left"`
		} `json:"entries"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("officer_content_due: %v: %s", err, raw)
	}
	out := map[string]int{}
	for _, e := range got.Entries {
		if e.DayLeft == nil {
			t.Fatalf("entry %s is listed with no set_day_left: %s", e.Key, raw)
		}
		out[e.Key] = *e.DayLeft
	}
	return out
}

// consume files entry e and has its plugin check it, so the set approves it
// with no click (the entry is consumed now).
func (w *outboundWorld) consume(t *testing.T, e plugins.ContentEntry, img []byte) {
	t.Helper()
	id, out := w.fileEntry(e, e.Body, 1)
	if id == 0 {
		t.Fatalf("file %s: %s", e.Key, out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "approved" {
		t.Fatalf("%s's draft, checked: %s; want approved", e.Key, st)
	}
}

// localDayCase is, for zone tz at now, an instant c before now that falls on
// a DIFFERENT local date than now in tz but on the SAME UTC date as now, or
// the reverse, and whether c is on now's LOCAL date. Any zone whose offset is
// not a whole number of days has one: whichever of the two midnights (the
// zone's, UTC's) came later today, one minute before it is on the earlier
// day by that clock and today by the other.
func localDayCase(t *testing.T, now time.Time, tz string) (c time.Time, sameLocalDay bool) {
	t.Helper()
	loc, err := time.LoadLocation(tz)
	if err != nil {
		t.Fatal(err)
	}
	l := now.In(loc)
	localStart := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
	u := now.UTC()
	utcStart := time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case localStart.Before(utcStart):
		// today locally since before UTC's midnight: a minute before UTC's
		// midnight is yesterday (UTC) but today (local).
		return utcStart.Add(-time.Minute), true
	case localStart.After(utcStart):
		// today in UTC since before the zone's midnight: a minute before the
		// zone's midnight is today (UTC) but yesterday (local).
		return localStart.Add(-time.Minute), false
	}
	t.Fatalf("zone %s's midnight is UTC's: no case", tz)
	return
}

// TestContentDueSaysHowManyASetMayStillApproveToday: officer_content_due's
// set_day_left on each listed entry is its set's max_per_day_per_venue less
// the entries of that set on that entry's venue consumed on today's date in
// the ENTRY's zone — the count the cap rule checks — floored at 0. So an
// officer on a second pass can tell a set whose cap a first pass spent.
func TestContentDueSaysHowManyASetMayStillApproveToday(t *testing.T) {
	w := newContentWorld(t)
	img := webp(41)
	ent := func(key, body string, ago int, venue, tz string) contentEntryIn {
		return contentEntryIn{Key: key, Venue: venue, TargetKind: plugins.TargetPost, Body: body, PostOn: dayFromToday(-ago), TZ: tz}
	}
	const other = "example.other"
	// A: cap 1. a-old (backlogged) and a-today on one venue, a-elsewhere on
	// another venue of the same set.
	a := w.createSet(t, 24, 1, ent("a-old", "A old.", 3, contentVenue, "UTC"), ent("a-today", "A today.", 2, contentVenue, "UTC"),
		ent("a-elsewhere", "A elsewhere.", 2, other, "UTC"))
	// B: cap 1, nothing consumed.
	b := w.createSet(t, 24, 1, ent("b-today", "B today.", 2, contentVenue, "UTC"))
	// C: cap 2, one consumed.
	c := w.createSet(t, 24, 2, ent("c-one", "C one.", 2, contentVenue, "UTC"), ent("c-two", "C two.", 2, contentVenue, "UTC"))
	// z0..z3: cap 1 each, one zone each, the consumption moved to an instant
	// on one date by the zone's clock and another by UTC's. Four zones so
	// that, at any UTC hour but 00 and 23, both directions occur (UTC+1 is
	// "today locally, yesterday in UTC" until 23:00 UTC; UTC-1 is "yesterday
	// locally, today in UTC" from 01:00 UTC; ±12..14 flip at other hours).
	zones := []string{"Etc/GMT-14", "Etc/GMT+12", "Etc/GMT-1", "Etc/GMT+1"}
	sets := []plugins.ContentSet{a, b, c}
	for i, tz := range zones {
		z := "z" + strconv.Itoa(i)
		sets = append(sets, w.createSet(t, 24, 1, ent(z+"-one", z+" one.", 3, contentVenue, tz), ent(z+"-two", z+" two.", 3, contentVenue, tz)))
	}
	// M: cap 1, one venue, entries in TWO zones: each counts the one
	// consumption by its own zone's date, so the two may differ.
	sets = append(sets, w.createSet(t, 24, 1, ent("m-one", "M one.", 3, contentVenue, "Etc/GMT-14"),
		ent("m-two", "M two.", 3, contentVenue, "Etc/GMT-14"), ent("m-utc", "M utc.", 3, contentVenue, "UTC")))
	byKey := map[string]plugins.ContentEntry{}
	for _, cs := range sets {
		for _, en := range cs.Entries {
			w.bindMedia(t, en.ID, 25*time.Hour, img)
			byKey[en.Key] = en
		}
		w.approveSet(t, cs.ID)
	}

	// The control: nothing consumed, every set has its whole cap.
	want := map[string]int{"a-old": 1, "a-today": 1, "a-elsewhere": 1, "b-today": 1, "c-one": 2, "c-two": 2,
		"z0-one": 1, "z0-two": 1, "z1-one": 1, "z1-two": 1, "z2-one": 1, "z2-two": 1, "z3-one": 1, "z3-two": 1,
		"m-one": 1, "m-two": 1, "m-utc": 1}
	got := w.dueDayLeft(t)
	for k, n := range want {
		if g, ok := got[k]; !ok || g != n {
			t.Errorf("before any filing, %s: set_day_left %d (listed %v); want %d", k, g, ok, n)
		}
	}

	consumed := []string{"a-old", "c-one", "z0-one", "z1-one", "z2-one", "z3-one", "m-one"}
	for _, k := range consumed {
		w.consume(t, byKey[k], img)
	}
	// Move each zN-one's consumption to an instant on another date by
	// one clock than by the other (the database's now: the cap's clock).
	var now time.Time
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT now()`).Scan(&now); err != nil {
		t.Fatal(err)
	}
	wantZone := map[string]int{}
	seen := map[bool]bool{}
	moves := []struct{ key, next, tz string }{{"m-one", "m-two", "Etc/GMT-14"}}
	for i, tz := range zones {
		moves = append(moves, struct{ key, next, tz string }{"z" + strconv.Itoa(i) + "-one", "z" + strconv.Itoa(i) + "-two", tz})
	}
	for _, z := range moves {
		at, sameLocal := localDayCase(t, now, z.tz)
		seen[sameLocal] = true
		// The set-once trigger holds consumed_at; a fixture moves it past it.
		dbtest.OwnerExec(t, dbtest.DSN(t), `SET session_replication_role = replica;
			UPDATE plugin_content_entries SET consumed_at = '`+at.UTC().Format(time.RFC3339Nano)+
			`' WHERE id = `+strconv.FormatInt(byKey[z.key].ID, 10)+`;
			SET session_replication_role = origin`)
		if sameLocal {
			wantZone[z.next] = 0 // consumed today in the zone (yesterday in UTC)
		} else {
			wantZone[z.next] = 1 // consumed yesterday in the zone (today in UTC)
		}
		if z.key == "m-one" {
			wantZone["m-utc"] = 1 - wantZone["m-two"] // m-utc counts it by UTC's date: the other way
		}
		t.Logf("%s consumed at %s (%s): on today's local date %v", z.key, at.UTC().Format(time.RFC3339), z.tz, sameLocal)
	}
	if h := now.UTC().Hour(); h != 0 && h != 23 && (!seen[true] || !seen[false]) {
		t.Fatalf("at %s the zones cover only %v: the fixture lost a direction", now.UTC().Format(time.RFC3339), seen)
	}

	got = w.dueDayLeft(t)
	want = map[string]int{
		"a-today":     0, // a-old spent set A's one a day on this venue
		"a-elsewhere": 1, // another venue: not counted
		"b-today":     1, // another set: not counted
		"c-two":       1, // cap 2, one consumed
	}
	for k, n := range wantZone {
		want[k] = n
	}
	for k, n := range want {
		if g, ok := got[k]; !ok || g != n {
			t.Errorf("%s: set_day_left %d (listed %v); want %d", k, g, ok, n)
		}
	}
	for _, k := range consumed {
		if _, ok := got[k]; ok {
			t.Errorf("consumed entry %s is still listed", k)
		}
	}

	// The listing agrees with the cap: a-today, at 0, is refused by the set
	// (an ordinary pending draft); c-two, at 1, is approved.
	id, out := w.fileEntry(byKey["a-today"], byKey["a-today"].Body, 1)
	if id == 0 {
		t.Fatalf("file a-today: %s", out)
	}
	if st := w.uploadAndCheck(t, id, img); st != "pending" {
		t.Errorf("a-today (set_day_left 0), checked: %s; want pending", st)
	}
	w.consume(t, byKey["c-two"], img)
}
