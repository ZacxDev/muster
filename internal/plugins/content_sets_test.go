package plugins

import (
	"strings"
	"testing"
	"time"
)

const (
	shaHola  = "e633f4fc79badea1dc5db970cf397c8248bac47cc3acf9915ba60b5d76b0e88f" // "Hola"
	shaAdios = "229892b5bf54cfe0d8040354928daa988e25bbd487c57da66fa011d60e2426d7" // "Adiós"
	shaX     = "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881" // "x"
	shaY     = "a1fce4363854ff888cff4b8e7875d600c2682390412a8cf79b37d0b11148b0fa" // "y"
)

func day(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

// goldenSet is the fixture the golden binding was computed for, OUTSIDE Go
// (Python's hashlib over the documented lines), with its entries out of key
// order so the sort is exercised.
func goldenSet() ContentSet {
	return ContentSet{ID: 3, PluginID: 7, Officer: "marketing:example", Status: ContentSetApproved,
		ExpiresAt: time.Date(2000, 3, 1, 0, 0, 0, 0, time.UTC), VetoHours: 72, MaxPerDayPerVenue: 1,
		Entries: []ContentEntry{
			{ID: 12, SetID: 3, Key: "b-2", Venue: "facebook", TargetKind: TargetPost, Body: "Adiós", BodySHA256: shaAdios,
				PostOn: day("2000-01-16"), TZ: "UTC", MediaSHA256: []string{shaX, shaY}},
			{ID: 11, SetID: 3, Key: "a-1", Venue: "instagram", TargetKind: TargetPost, Body: "Hola", BodySHA256: shaHola,
				PostOn: day("2000-01-15"), TZ: "America/Bogota"},
		}}
}

// TestContentSetSHA256Golden pins the binding to a value computed outside
// Go, and shows it moves when any one bound field changes (and not when the
// entries are merely listed in another order).
func TestContentSetSHA256Golden(t *testing.T) {
	const golden = "3bc6c63a74990dba99f137b8888e25863570efeeb28d39d9f88adf7a72b14fe5"
	if got := ContentSetSHA256(goldenSet()); got != golden {
		t.Fatalf("ContentSetSHA256 = %s; want %s", got, golden)
	}
	if DraftBodySHA256("Hola") != shaHola || DraftBodySHA256("Adiós") != shaAdios {
		t.Fatal("the fixture's body hashes are not DraftBodySHA256's")
	}
	reordered := goldenSet()
	reordered.Entries[0], reordered.Entries[1] = reordered.Entries[1], reordered.Entries[0]
	if got := ContentSetSHA256(reordered); got != golden {
		t.Errorf("listing the entries in another order moved the binding: %s", got)
	}
	for name, change := range map[string]func(*ContentSet){
		"officer":      func(cs *ContentSet) { cs.Officer = "marketing:other" },
		"plugin":       func(cs *ContentSet) { cs.PluginID = 8 },
		"expiry":       func(cs *ContentSet) { cs.ExpiresAt = cs.ExpiresAt.Add(time.Second) },
		"veto hours":   func(cs *ContentSet) { cs.VetoHours = 24 },
		"daily cap":    func(cs *ContentSet) { cs.MaxPerDayPerVenue = 2 },
		"a key":        func(cs *ContentSet) { cs.Entries[1].Key = "a-0" },
		"a venue":      func(cs *ContentSet) { cs.Entries[1].Venue = "facebook" },
		"a body":       func(cs *ContentSet) { cs.Entries[1].BodySHA256 = shaAdios },
		"a day":        func(cs *ContentSet) { cs.Entries[1].PostOn = day("2000-01-14") },
		"a zone":       func(cs *ContentSet) { cs.Entries[1].TZ = "UTC" },
		"media bound":  func(cs *ContentSet) { cs.Entries[1].MediaSHA256 = []string{shaX} },
		"media order":  func(cs *ContentSet) { cs.Entries[0].MediaSHA256 = []string{shaY, shaX} },
		"an entry out": func(cs *ContentSet) { cs.Entries = cs.Entries[:1] },
	} {
		cs := goldenSet()
		change(&cs)
		if ContentSetSHA256(cs) == golden {
			t.Errorf("changing the set's %s did not move its binding", name)
		}
	}
}

// readyCase is a set, entry and draft for which EVERY rule holds at now: the
// control the refusal cases each break exactly one field of.
func readyCase() (ContentSet, ContentEntry, Draft, time.Time) {
	cs := goldenSet()
	e := cs.Entries[0] // b-2: facebook, 2000-01-16 UTC, two media bound
	bound := time.Date(2000, 1, 10, 12, 0, 0, 0, time.UTC)
	e.MediaBoundAt = &bound
	now := time.Date(2000, 1, 16, 9, 0, 0, 0, time.UTC)
	officer, venue, kind, plugin, entry := cs.Officer, e.Venue, TargetPost, cs.PluginID, e.ID
	d := Draft{ID: 40, Status: DraftPending, CheckState: CheckSendable, Body: "Adiós", PluginID: &plugin, Officer: &officer,
		Venue: &venue, TargetKind: &kind, MediaRefs: []string{"img/1", "img/2"}, ContentEntryID: &entry,
		Media: []DraftMedia{{Ref: "img/1", SHA256: shaX}, {Ref: "img/2", SHA256: shaY}}}
	return cs, e, d, now
}

// TestContentAutoApprovalRefusal: the ready case passes; each case changes
// ONE thing from it and must be refused, naming its rule.
func TestContentAutoApprovalRefusal(t *testing.T) {
	cs, e, d, now := readyCase()
	if why := ContentAutoApprovalRefusal(cs, e, d, now, 0); why != "" {
		t.Fatalf("control: the ready case is refused: %s", why)
	}
	str := func(s string) *string { return &s }
	id := func(n int64) *int64 { return &n }
	at := func(tm time.Time) *time.Time { return &tm }
	for _, c := range []struct {
		name   string
		edit   func(*ContentSet, *ContentEntry, *Draft, *time.Time, *int)
		wantIn string
	}{
		{"its check has not passed", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.CheckState = CheckAwaiting }, "check passed"},
		{"already decided", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.Status = DraftRejected }, "check passed"},
		{"the set is pending", func(cs *ContentSet, _ *ContentEntry, _ *Draft, _ *time.Time, _ *int) { cs.Status = ContentSetPending }, "is pending, not approved"},
		{"the set is suspended", func(cs *ContentSet, _ *ContentEntry, _ *Draft, _ *time.Time, _ *int) { cs.Status = ContentSetSuspended }, "is suspended, not approved"},
		{"the set expired", func(cs *ContentSet, _ *ContentEntry, _ *Draft, now *time.Time, _ *int) { cs.ExpiresAt = *now }, "expired"},
		{"another entry", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.ContentEntryID = id(99) }, "not filed for this entry"},
		{"the wrong officer", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) {
			d.Officer = str("marketing:other")
		}, "officer is not the set's"},
		{"the wrong plugin", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.PluginID = id(8) }, "plugin is not the set's"},
		{"a draft naming a project", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) {
			d.Project = str("example-launch-7")
		}, "the draft names project example-launch-7; a content entry names none"},
		{"the wrong venue", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.Venue = str("instagram") }, "venue instagram is not the entry's facebook"},
		{"a reply", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.TargetKind = str(TargetReply) }, "is a reply"},
		{"a body mismatch", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.Body = "Adiós!" }, "not the entry's approved text"},
		{"before post_on", func(_ *ContentSet, e *ContentEntry, _ *Draft, _ *time.Time, _ *int) { e.PostOn = day("2000-01-17") }, "is for 2000-01-17"},
		{"before post_on in its zone", func(_ *ContentSet, e *ContentEntry, _ *Draft, now *time.Time, _ *int) {
			// 03:00 UTC on the 16th is still the 15th in Bogotá (UTC-5)
			e.TZ, *now = "America/Bogota", time.Date(2000, 1, 16, 3, 0, 0, 0, time.UTC)
		}, "is for 2000-01-16 (America/Bogota)"},
		{"media not bound", func(_ *ContentSet, e *ContentEntry, _ *Draft, _ *time.Time, _ *int) { e.MediaBoundAt = nil }, "not bound yet"},
		{"inside the veto window", func(_ *ContentSet, e *ContentEntry, _ *Draft, now *time.Time, _ *int) {
			e.MediaBoundAt = at(now.Add(-71*time.Hour - 59*time.Minute))
		}, "veto window until"},
		{"vetoed", func(_ *ContentSet, e *ContentEntry, _ *Draft, now *time.Time, _ *int) { e.VetoedAt = at(*now) }, "was vetoed"},
		{"a media hash mismatch", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.Media[1].SHA256 = shaHola }, "media are not the entry's"},
		{"media out of order", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) {
			d.Media[0].SHA256, d.Media[1].SHA256 = shaY, shaX
		}, "media are not the entry's"},
		{"a medium missing", func(_ *ContentSet, _ *ContentEntry, d *Draft, _ *time.Time, _ *int) { d.Media = d.Media[:1] }, "media are not the entry's"},
		{"consumed", func(_ *ContentSet, e *ContentEntry, _ *Draft, _ *time.Time, _ *int) { e.ConsumedDraftID = id(39) }, "already approved for draft 39"},
		{"the day's cap", func(_ *ContentSet, _ *ContentEntry, _ *Draft, _ *time.Time, n *int) { *n = 1 }, "cap of 1 a day on facebook is reached"},
	} {
		t.Run(c.name, func(t *testing.T) {
			cs, e, d, now := readyCase()
			n := 0
			c.edit(&cs, &e, &d, &now, &n)
			why := ContentAutoApprovalRefusal(cs, e, d, now, n)
			if why == "" || !strings.Contains(why, c.wantIn) {
				t.Fatalf("refusal %q; want one containing %q", why, c.wantIn)
			}
		})
	}
	// The veto window's boundary: exactly veto_hours after the binding, it
	// has passed; a cap of 2 admits a second post.
	cs, e, d, now = readyCase()
	e.MediaBoundAt = &[]time.Time{now.Add(-72 * time.Hour)}[0]
	if why := ContentAutoApprovalRefusal(cs, e, d, now, 0); why != "" {
		t.Errorf("exactly 72 hours after the binding: %s; want approved", why)
	}
	cs.MaxPerDayPerVenue = 2
	if why := ContentAutoApprovalRefusal(cs, e, d, now, 1); why != "" {
		t.Errorf("a cap of 2 with 1 approved today: %s; want approved", why)
	}
	// The project's converse: a draft naming no project (nil, or "") still
	// matches an entry, which names none.
	for name, p := range map[string]*string{"nil": nil, "empty": str("")} {
		cs, e, d, now = readyCase()
		d.Project = p
		if why := ContentAutoApprovalRefusal(cs, e, d, now, 0); why != "" {
			t.Errorf("a draft whose project is %s: %s; want approved", name, why)
		}
	}
}

func TestEntryState(t *testing.T) {
	cs, e, _, now := readyCase()
	at := func(tm time.Time) *time.Time { return &tm }
	for _, c := range []struct {
		name string
		edit func(*ContentSet, *ContentEntry)
		want string
	}{
		{"due", func(*ContentSet, *ContentEntry) {}, ContentStateDue},
		{"set pending", func(cs *ContentSet, _ *ContentEntry) { cs.Status = ContentSetPending }, ContentStatePending},
		{"scheduled", func(_ *ContentSet, e *ContentEntry) { e.PostOn = day("2000-01-20") }, ContentStateScheduled},
		{"waiting for media", func(_ *ContentSet, e *ContentEntry) { e.MediaBoundAt = nil }, ContentStateWaitingMedia},
		{"in veto", func(_ *ContentSet, e *ContentEntry) { e.MediaBoundAt = at(now.Add(-time.Hour)) }, ContentStateInVeto},
		{"vetoed", func(_ *ContentSet, e *ContentEntry) { e.VetoedAt = at(now) }, ContentStateVetoed},
		{"approved", func(_ *ContentSet, e *ContentEntry) { e.ConsumedDraftID = &[]int64{4}[0] }, ContentStateApproved},
		{"posted", func(_ *ContentSet, e *ContentEntry) {
			e.ConsumedDraftID, e.ExternalRef = &[]int64{4}[0], &[]string{"p-1"}[0]
		}, ContentStatePosted},
		{"missed: suspended", func(cs *ContentSet, _ *ContentEntry) { cs.Status = ContentSetSuspended }, ContentStateMissed},
		{"missed: expired", func(cs *ContentSet, _ *ContentEntry) { cs.ExpiresAt = now }, ContentStateMissed},
	} {
		cs, e := cs, e
		c.edit(&cs, &e)
		if got := EntryState(cs, e, now); got != c.want {
			t.Errorf("%s: %s; want %s", c.name, got, c.want)
		}
	}
}

func TestNewContentEntryValidate(t *testing.T) {
	ok := NewContentEntry{Key: "d-001", Venue: "instagram", TargetKind: TargetPost, Body: "x", PostOn: "2000-01-15", TZ: "America/Bogota"}
	if err := ok.validate(); err != nil {
		t.Fatalf("control: %v", err)
	}
	for name, edit := range map[string]func(*NewContentEntry){
		"a key with a tab":    func(e *NewContentEntry) { e.Key = "a\tb" },
		"an upper-case key":   func(e *NewContentEntry) { e.Key = "D-1" },
		"a reply":             func(e *NewContentEntry) { e.TargetKind = TargetReply },
		"an unknown zone":     func(e *NewContentEntry) { e.TZ = "Mars/Olympus" },
		"the Local zone":      func(e *NewContentEntry) { e.TZ = "Local" },
		"a bad day":           func(e *NewContentEntry) { e.PostOn = "2000-13-01" },
		"an empty media list": func(e *NewContentEntry) { e.Media = []string{} },
		"a bad hash":          func(e *NewContentEntry) { e.Media = []string{"abc"} },
		"a hash twice":        func(e *NewContentEntry) { e.Media = []string{shaX, shaX} },
		"eleven media":        func(e *NewContentEntry) { e.Media = make([]string, 11) },
	} {
		e := ok
		edit(&e)
		if err := e.validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestIsContentMediaKey: a bound medium's key is under plugin-content/ (where
// new binds write, outside the expiring uploads/ prefix) or the legacy
// uploads/plugin-content/ rows still name; nothing else, and never the bare
// prefix. The prefixes are pinned as literals, not read from the constants.
func TestIsContentMediaKey(t *testing.T) {
	for key, want := range map[string]bool{
		"plugin-content/12/AAAAAAAAAAAAAAAAAAAAAA":         true,
		"uploads/plugin-content/12/AAAAAAAAAAAAAAAAAAAAAA": true,
		"plugin-content/":                  false,
		"uploads/plugin-content/":          false,
		"uploads/AAAAAAAAAAAAAAAAAAAAAA":   false,
		"pages/12/AAAAAAAAAAAAAAAAAAAAAA":  false,
		"plugin-contents/12/AAAAAAAAAAAAA": false,
		"":                                 false,
	} {
		if got := IsContentMediaKey(key); got != want {
			t.Errorf("IsContentMediaKey(%q) = %v; want %v", key, got, want)
		}
	}
	if ContentMediaKeyPrefix != "plugin-content/" {
		t.Errorf("new binds write under %q; want plugin-content/ (outside uploads/, which the lifecycle rule expires)", ContentMediaKeyPrefix)
	}
}
