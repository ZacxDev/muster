package api

import (
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// OFFICERS ON THE WORK REPORT: an officer's session is grouped under its
// officer's project ("<project> officers") instead of falling into Other, and
// its card leads with the item it is on. Every name below is an invented placeholder.

// frSections is v's sections as "<key>=<heading>: <card names>", joined.
func frSections(v ui.FleetReportView) string {
	var got []string
	for _, r := range v.Repos {
		var names []string
		for _, c := range r.Sessions {
			names = append(names, c.Name)
		}
		got = append(got, r.Key+"="+r.Name+": "+strings.Join(names, ", "))
	}
	return strings.Join(got, " | ")
}

// TestTheWorkReportSectionsOfficersByTheirProject: THE SECTION RULE
// (fleetReportSection) on a report's own fields — officers of one project
// share one "<project> officers" section whatever case the project is
// spelled in, ordered among the repositories by its own activity (here
// first: its latest is the newest of the repository sections); a session
// with a repository keeps its repository's section; an agent merely NAMED
// like an officer's instance but carrying no `officer` (no declared officer
// claims it) is in Other, last, like any session with no repository.
//
// Red before: every officer card was in Other (no `officer` field, no rule
// reading one).
func TestTheWorkReportSectionsOfficersByTheirProject(t *testing.T) {
	str := func(v string) *string { return &v }
	rep := fleetReport{Sessions: []fleetSession{
		{ID: "agent:21", Name: "officer triage:zorblat #1", State: "waiting",
			FirstSeen: "2000-01-02T10:00:00Z", LastSeen: "2000-01-02T11:59:00Z"},
		{ID: "agent:22", Name: "officer inbox:Plonkware #1", State: "active", Officer: &fleetOfficer{Project: "Plonkware"},
			FirstSeen: "2000-01-02T08:00:00Z", LastSeen: "2000-01-02T09:00:00Z"},
		{ID: "agent:23", Name: "officer content:plonkware #2", State: "ended", Officer: &fleetOfficer{Project: "plonkware"},
			FirstSeen: "2000-01-02T07:00:00Z", LastSeen: "2000-01-02T08:00:00Z"},
		{ID: "mirror:gz", Name: "Gizmo window", State: "active", Repository: str("acme/gizmo"),
			FirstSeen: "2000-01-02T04:00:00Z", LastSeen: "2000-01-02T07:30:00Z"},
	}}
	got := frSections(fleetReportPageView(rep, ui.FleetReportView{}))
	want := "officers//plonkware=Plonkware officers: officer inbox:Plonkware #1, officer content:plonkware #2" +
		" | acme/gizmo=acme/gizmo: Gizmo window" +
		" | =Other: officer triage:zorblat #1"
	if got != want {
		t.Fatalf("sections\n  %q\nwant\n  %q", got, want)
	}
}

// TestTheSectionRuleReadsRepositoryThenProject: the rule alone, at each of
// its three branches and their boundaries (a repository wins over a project;
// a blank project or an `officer` with none is no project; a blank
// repository is none).
func TestTheSectionRuleReadsRepositoryThenProject(t *testing.T) {
	for _, c := range []struct {
		repository string
		o          *fleetOfficer
		key, name  string
	}{
		{"Acme/Gizmo", &fleetOfficer{Project: "wobble"}, "acme/gizmo", "Acme/Gizmo"},
		{"gizmo-notes", nil, "gizmo-notes", "gizmo-notes"},
		{"", &fleetOfficer{Project: "Wobble"}, "officers//wobble", "Wobble officers"},
		{" ", &fleetOfficer{Project: " "}, "", ""},
		{"", &fleetOfficer{}, "", ""},
		{"", nil, "", ""},
	} {
		key, name := fleetReportSection(c.repository, c.o)
		if key != c.key || name != c.name {
			t.Errorf("%q %+v: %q %q; want %q %q", c.repository, c.o, key, name, c.key, c.name)
		}
	}
}

// frOfficerFacts is an officer with both items, an officer with none, and a
// plain session.
func frOfficerFacts() fleetCollected {
	at := func(m int) time.Time { return time.Date(2000, 1, 2, 9, m, 0, 0, time.UTC) }
	base := func(key string) fleetFact {
		return fleetFact{Subject: focus.MirrorSubject(key), State: "active", FirstAt: at(0), LastAt: at(30),
			Titles: []focus.TitleAt{{Title: "Grooming the " + key, At: at(10)}}, Cwd: "/srv/fr/" + key}
	}
	withItems := base("snorkel")
	withItems.Subject = focus.AgentSubject(31)
	withItems.Officer = &fleetOfficerFact{Project: "snorkel",
		Now:  &fleetOfficerItemFact{Title: "Answering the snorkel inbox", At: at(20)},
		Last: &fleetOfficerItemFact{Title: "Filed the snorkel digest", At: at(5)}}
	projectOnly := base("wobble")
	projectOnly.Subject = focus.AgentSubject(32)
	projectOnly.Officer = &fleetOfficerFact{Project: "wobble"}
	return fleetCollected{Facts: []fleetFact{withItems, projectOnly, base("plain")}}
}

// frDoors is c encoded by the owner's reads (until bounds their items), the
// chief's tool and the mail, decoded.
func frDoors(t *testing.T, c fleetCollected, until time.Time) (reads, tool, mail fleetReport, mailRaw string) {
	t.Helper()
	now := time.Date(2000, 1, 2, 12, 0, 0, 0, time.UTC)
	dec := func(s string) fleetReport {
		var r fleetReport
		if err := json.Unmarshal([]byte(s), &r); err != nil {
			t.Fatal(err)
		}
		return r
	}
	r, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, fleetReportReadMaxBytes, fleetEncodeOpts{Current: true, Until: until})
	if err != nil {
		t.Fatal(err)
	}
	tl, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	id := "req-fr"
	m, err := encodeFleetReport(c, fleetWindow{Since: "S", Until: "U", Zone: "UTC"}, &id, now,
		&fleetMail{paths: plugins.FleetReportPaths{"/srv/fr"}}, plugins.MaxDraftBytes, fleetEncodeOpts{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	return dec(r), dec(tl), dec(m), m
}

// frJSON is v as compact JSON ("null" for nil).
func frJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestTheReportsOfficerFieldMeansItsProject: the JSON contract, door by
// door. The chief's tool carries `officer: {project}` on an officer's session
// and nothing on any other (so the chief can group as the page does), and
// `repository` keeps its meaning — an officer's agent has no checkout and no
// pull requests, so it has none. The owner's reads add what the officer is
// on now and its last finished item. The mail carries neither the key nor any
// of its values (TestTheMailEncoderCarriesNoCollectorOnlyField pins the rest).
func TestTheReportsOfficerFieldMeansItsProject(t *testing.T) {
	reads, tool, mail, mailRaw := frDoors(t, frOfficerFacts(), time.Time{})
	for door, rep := range map[string]fleetReport{"the owner's reads": reads, "the chief's tool": tool} {
		if len(rep.Sessions) != 3 {
			t.Fatalf("%s: %d sessions", door, len(rep.Sessions))
		}
		s0, s1, s2 := rep.Sessions[0], rep.Sessions[1], rep.Sessions[2]
		if s0.Repository != nil || s1.Repository != nil || s2.Repository != nil || s2.Officer != nil {
			t.Errorf("%s: a repository, or an officer on a plain session, appeared: %s / %s / %s", door,
				frJSON(t, s0), frJSON(t, s1), frJSON(t, s2))
		}
		wantNow, wantLast := "null", "null"
		if door == "the owner's reads" {
			wantNow = `{"title":"Answering the snorkel inbox","at":"2000-01-02T09:20:00Z"}`
			wantLast = `{"title":"Filed the snorkel digest","at":"2000-01-02T09:05:00Z"}`
		}
		if s0.Officer == nil || s0.Officer.Project != "snorkel" || frJSON(t, s0.Officer.Now) != wantNow ||
			frJSON(t, s0.Officer.Last) != wantLast {
			t.Errorf("%s: the officer field %s", door, frJSON(t, s0.Officer))
		}
		if got := frJSON(t, s1.Officer); got != `{"project":"wobble"}` {
			t.Errorf("%s: the project-only officer %s", door, got)
		}
	}
	if len(mail.Sessions) != 3 {
		t.Fatalf("the mail describes %d sessions; want 3 (positive control): %s", len(mail.Sessions), mailRaw)
	}
	for _, never := range []string{`"officer"`, `"repository"`, "snorkel inbox", "snorkel digest", "officers"} {
		if strings.Contains(mailRaw, never) {
			t.Errorf("the mail carries %q: %s", never, mailRaw)
		}
	}
}

// TestTheOwnersReadLeavesOutAnItemAfterTheWindow: like the current focus, an
// officer item picked up or finished after the window's end is not on a past
// window's card; one at or before it is.
func TestTheOwnersReadLeavesOutAnItemAfterTheWindow(t *testing.T) {
	for _, c := range []struct {
		until     time.Time
		now, last bool
	}{
		{time.Date(2000, 1, 2, 9, 4, 0, 0, time.UTC), false, false},
		{time.Date(2000, 1, 2, 9, 5, 0, 0, time.UTC), false, true},
		{time.Date(2000, 1, 2, 9, 20, 0, 0, time.UTC), true, true},
	} {
		reads, _, _, _ := frDoors(t, frOfficerFacts(), c.until)
		o := reads.Sessions[0].Officer
		if o == nil || (o.Now != nil) != c.now || (o.Last != nil) != c.last {
			t.Errorf("until %s: officer %s; want now %v, last %v", c.until.Format(time.RFC3339), frJSON(t, o), c.now, c.last)
		}
	}
}

// TestAnOfficerInstanceLeadsWithItsOwnClaim: fleetOfficerOf. A bound
// instance gets its officer's area as its project; Now is the newest item
// claimed by THIS instance (a newer one another instance holds, and a
// waiting item — held by no instance, even one naming it — are skipped);
// Last is the officer's newest finished item, by its headline — the
// officer's, so a sibling instance with no claim shows the same one (the
// documented limit: a finished item records no instance).
func TestAnOfficerInstanceLeadsWithItsOwnClaim(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2000, 1, 2, 9, m, 0, 0, time.UTC) }
	o := officers.Officer{ID: "inbox:quibble", Owner: 7, MaxInstances: 2}
	me := agents.Agent{Name: officers.InstanceName(o.ID, 1), OwnerID: 7}
	sibling := agents.Agent{Name: officers.InstanceName(o.ID, 2), OwnerID: 7}
	working := []builtin.ActivityItem{
		{Event: builtin.EventWorking, At: at(40), Kind: "inbox.reply", Status: officers.StatusClaimed, ClaimedBy: "someone-else"},
		{Event: builtin.EventWorking, At: at(35), Kind: "inbox.ask", Status: officers.StatusWaiting},
		// A waiting item is held by no instance, whatever claimed_by says.
		{Event: builtin.EventWorking, At: at(33), Kind: "inbox.answer", Status: officers.StatusWaiting, ClaimedBy: me.Name},
		{Event: builtin.EventWorking, At: at(30), Kind: "quibble.daily-sweep", Status: officers.StatusClaimed, ClaimedBy: me.Name},
		{Event: builtin.EventWorking, At: at(10), Kind: "quibble.older", Status: officers.StatusClaimed, ClaimedBy: me.Name},
	}
	finished := []builtin.ActivityItem{{Event: builtin.EventFinished, At: at(5), Kind: "quibble.daily-sweep", Status: "done",
		Outcome: "done", Headline: "Swept 4 stale threads"}}
	last := `"Last":{"Title":"Swept 4 stale threads","At":"2000-01-02T09:05:00Z"}}`
	for _, c := range []struct {
		name string
		a    agents.Agent
		w, f []builtin.ActivityItem
		want string
	}{
		{"this instance", me, working, finished,
			`{"Project":"quibble","Now":{"Title":"Quibble daily sweep","At":"2000-01-02T09:30:00Z"},` + last},
		{"its sibling, holding nothing", sibling, working, finished, `{"Project":"quibble","Now":null,` + last},
		{"no items", me, nil, nil, `{"Project":"quibble","Now":null,"Last":null}`},
	} {
		if got := frJSON(t, fleetOfficerOf(c.a, o, c.w, c.f)); got != c.want {
			t.Errorf("%s\n  %s\nwant\n  %s", c.name, got, c.want)
		}
	}
}

// TestTheCollectorsOfficerReadBindsByNameAndOwner: the reader the collector
// calls (fleetOfficerReader) binds through THE binding rule (officerOf): the
// declared officer's instance of its owner gets the officer's project; the
// same name under another owner, and a plain agent, are no officer's (nil:
// the report treats them as any agent, so Other when they have no
// repository); no officer store reads no items.
func TestTheCollectorsOfficerReadBindsByNameAndOwner(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	o := officers.Officer{ID: "inbox:quibble", Owner: 7, MaxInstances: 1}
	s.officerRT = &officerRuntime{reg: officers.NewRegistry([]officers.Officer{o})}
	read := s.fleetOfficerReader(t.Context())
	name := officers.InstanceName(o.ID, 1)
	if got := frJSON(t, read(agents.Agent{Name: name, OwnerID: 7, DisplayNameSource: agents.NameSystem})); got !=
		`{"Project":"quibble","Now":null,"Last":null}` {
		t.Errorf("the owner's instance: %s", got)
	}
	if got := read(agents.Agent{Name: name, OwnerID: 8, DisplayNameSource: agents.NameSystem}); got != nil {
		t.Errorf("another owner's agent of that name: %s", frJSON(t, got))
	}
	if got := read(agents.Agent{Name: "brisk-otter", OwnerID: 7}); got != nil {
		t.Errorf("a plain agent: %s", frJSON(t, got))
	}
}
