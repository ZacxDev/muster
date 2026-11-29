package api

import (
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/sessionstate"
)

// The paging helpers and the compact lines (chief_paging.go,
// chief_officer_digest.go), with literal expectations.

// TestTheDigestSchedulesUseTheOneDescriber: a schedule's words are
// cronspec.Describe's (the officer page's), the cron itself added only for a
// custom timetable, then off or its next fire.
func TestTheDigestSchedulesUseTheOneDescriber(t *testing.T) {
	next := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		sc   map[string]any
		want string
	}{
		{map[string]any{"name": "pass", "cron": "0 9 * * 1", "enabled": true, "next_fire_at": &next}, "pass: Mondays at 09:00 UTC, next 2026-12-01 09:00 UTC"},
		{map[string]any{"name": "pass", "cron": "0 9 * * 1-5", "enabled": false, "next_fire_at": &next}, "pass: Weekdays at 09:00 UTC (off)"},
		{map[string]any{"name": "digest", "cron": "0  9 1-7 * 1", "enabled": true}, `digest: On a custom timetable (UTC) (cron "0 9 1-7 * 1")`},
	} {
		if got := scheduleWords(tc.sc); got != tc.want {
			t.Errorf("scheduleWords(%v) = %q; want %q", tc.sc, got, tc.want)
		}
	}
}

func TestAgoText(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		30 * time.Second: "now", 7 * time.Minute: "7m ago", 59 * time.Minute: "59m ago", 3 * time.Hour: "3h ago",
		47 * time.Hour: "47h ago", 49 * time.Hour: "2d ago", 10 * 24 * time.Hour: "10d ago",
	} {
		if got := agoText(now.Add(-d), now); got != want {
			t.Errorf("agoText(-%s) = %q; want %q", d, got, want)
		}
	}
	if got := agoText(time.Time{}, now); got != "unknown" {
		t.Errorf("agoText(zero) = %q", got)
	}
}

// TestPageOrderAndCursor: newest first, unknown times last, ties by id; a
// cursor resumes strictly after its row, also when that row is gone.
func TestPageOrderAndCursor(t *testing.T) {
	t0 := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	keys := []pageKey{{ID: "z-unknown"}, {At: t0, ID: "b"}, {At: t0.Add(time.Minute), ID: "new"}, {At: t0, ID: "a"}, {ID: "y-unknown"}}
	sortPage(keys, func(k pageKey) pageKey { return k })
	var got []string
	for _, k := range keys {
		got = append(got, k.ID)
	}
	if want := "new,a,b,y-unknown,z-unknown"; join(got) != want {
		t.Fatalf("order %s; want %s", join(got), want)
	}
	cur, err := decodePageCursor("t", nextPageCursor("t", keys[1], viewFull, nil, t0))
	if err != nil || pageStart(keys, cur) != 2 || cur.View != viewFull || cur.First != t0.UnixNano() {
		t.Fatalf("cursor after a: %+v %v start %d", cur, err, pageStart(keys, cur))
	}
	// After the last known row, the unknown ones follow.
	cur, _ = decodePageCursor("t", nextPageCursor("t", keys[2], viewFull, nil, t0))
	if pageStart(keys, cur) != 3 {
		t.Fatalf("after b: %d", pageStart(keys, cur))
	}
	cur, _ = decodePageCursor("t", nextPageCursor("t", keys[3], viewFull, nil, t0))
	if pageStart(keys, cur) != 4 {
		t.Fatalf("after y-unknown: %d", pageStart(keys, cur))
	}
	// Its row gone: the next one after where it was.
	gone, _ := decodePageCursor("t", nextPageCursor("t", pageKey{At: t0.Add(30 * time.Second), ID: "gone"}, viewFull, nil, t0))
	if pageStart(keys, gone) != 1 {
		t.Fatalf("after a gone row: %d", pageStart(keys, gone))
	}
	if _, err := decodePageCursor("other", nextPageCursor("t", keys[0], viewFull, nil, t0)); err != errBadCursor {
		t.Fatalf("another tool's cursor: %v", err)
	}
}

func join(s []string) string {
	out := ""
	for i, x := range s {
		if i > 0 {
			out += ","
		}
		out += x
	}
	return out
}

// TestTheCompactLinesArePinned: one line per session, literal.
func TestTheCompactLinesArePinned(t *testing.T) {
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	sub := focus.AgentSubject(12)
	fi := focusIndex{sub: {Title: "Refactoring\nthe billing export", UpdatedAt: now.Add(-50 * time.Hour)}}
	ls := liveSession{sub: sub, kind: "claude-code", name: "Billing export", status: "running", activeAt: now.Add(-3 * time.Minute)}
	if got, want := overviewCompactLine(ls, fi, &overviewAttention{Kind: "ask"}, now),
		"agent:12 | Billing export | running | active 3m ago | focus: Refactoring the billing export (2d old) | waiting on owner: ask"; got != want {
		t.Errorf("overview line\n %q\nwant\n %q", got, want)
	}
	quiet := liveSession{sub: focus.MirrorSubject("9f2c"), kind: "mirror", name: "Docs pass", status: "idle"}
	if got, want := overviewCompactLine(quiet, focusIndex{}, nil, now), "mirror:9f2c | Docs pass | idle | activity unknown"; got != want {
		t.Errorf("overview line %q; want %q", got, want)
	}
	sub2 := fleetSubject{activeAt: now.Add(-2 * time.Hour), state: "needs_you", episode: &sessionstate.Episode{ID: 3}}
	r2 := fleetListRow{ID: "mirror:9f2c", Name: "Billing export", Status: "idle", State: "needs_you", Focus: "Refactoring the billing export",
		LastOwnerMessageAt: now.Add(-3 * time.Hour).Format(time.RFC3339), ChiefTextsSinceOwner: intPtr(0)}
	r2.Keys = []string{"hq:41", "hq:7"}
	if got, want := fleetCompactLine(sub2, r2, true, now),
		"mirror:9f2c | Billing export | idle, needs_you | active 2h ago | focus: Refactoring the billing export | tasks: hq:41, hq:7 | owner msg 3h ago, 0 chief texts since"; got != want {
		t.Errorf("fleet line\n %q\nwant\n %q", got, want)
	}
	r2.ChiefTextsSinceOwner = intPtr(1)
	if got, want := ownerWords(sub2, r2, true, now), "owner msg 3h ago, 1 chief text since"; got != want {
		t.Errorf("owner words %q; want %q", got, want)
	}
	r2.ChiefTextsSinceOwner = intPtr(4)
	if got, want := ownerWords(sub2, r2, true, now), "owner msg 3h ago, 4 chief texts since"; got != want {
		t.Errorf("owner words %q; want %q", got, want)
	}
	if got, want := ownerWords(sub2, r2, false, now), "owner msg not read this call (read budget spent)"; got != want {
		t.Errorf("owner words, unread: %q; want %q", got, want)
	}
	r2.LastOwnerMessageAt = ""
	if got, want := ownerWords(sub2, r2, true, now), "no owner msg read in it"; got != want {
		t.Errorf("owner words, none: %q; want %q", got, want)
	}
	// A working session (no open stop) carries no owner part; state off
	// leaves the state out.
	agent := fleetSubject{activeAt: now.Add(-20 * time.Second)}
	ra := fleetListRow{ID: "agent:5", Name: "Release notes", Code: "relnotes-x1", Status: "running", FocusProblem: "rate-limited"}
	ra.None = "a one-off check"
	if got, want := fleetCompactLine(agent, ra, false, now), "agent:5 | Release notes (code relnotes-x1) | running | active now | no focus: rate-limited | untracked: a one-off check"; got != want {
		t.Errorf("fleet line\n %q\nwant\n %q", got, want)
	}
}

func intPtr(n int) *int { return &n }
