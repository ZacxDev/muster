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

// OFFICERS ON THE WORK REPORT: an officer's session is grouped by its
// officer's declaration (its repository, else its project, else the one
// "Officers" section) instead of falling into Other, and its card leads with
// the item it is on. Every name below is an invented placeholder.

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

// TestTheWorkReportSectionsOfficersByTheirDeclaration: THE SECTION RULE
// (fleetReportSection) on a report's own fields — an officer whose `repository`
// is set (its declared repository) joins that repository's section beside the
// sessions working there; officers of a project with no repository share one
// "<project> officers" section; an officer muster could not tie to a declared
// officer (`officer` with no project) goes to "Officers", AFTER every
// repository and project section and BEFORE Other — even when it waits on the
// owner and is the most recently active, which would put any repository
// section first.
//
// Red before: every officer card was in Other (no `officer` field, no rule
// reading one).
func TestTheWorkReportSectionsOfficersByTheirDeclaration(t *testing.T) {
	str := func(v string) *string { return &v }
	rep := fleetReport{Sessions: []fleetSession{
		{ID: "agent:21", Name: "officer triage:zorblat #1", State: "waiting", Officer: &fleetOfficer{},
			FirstSeen: "2000-01-02T10:00:00Z", LastSeen: "2000-01-02T11:59:00Z"},
		{ID: "mirror:loose", Name: "Loose window", State: "active",
			FirstSeen: "2000-01-02T10:00:00Z", LastSeen: "2000-01-02T11:58:00Z"},
		{ID: "agent:22", Name: "officer inbox:Plonkware #1", State: "active", Officer: &fleetOfficer{Project: "Plonkware"},
			FirstSeen: "2000-01-02T08:00:00Z", LastSeen: "2000-01-02T09:00:00Z"},
		{ID: "agent:23", Name: "officer content:plonkware #2", State: "ended", Officer: &fleetOfficer{Project: "plonkware"},
			FirstSeen: "2000-01-02T07:00:00Z", LastSeen: "2000-01-02T08:00:00Z"},
		{ID: "agent:24", Name: "officer release:gizmo #1", State: "ended", Repository: str("acme/gizmo"),
			Officer:   &fleetOfficer{Project: "gizmo"},
			FirstSeen: "2000-01-02T05:00:00Z", LastSeen: "2000-01-02T06:00:00Z"},
		{ID: "mirror:gz", Name: "Gizmo window", State: "active", Repository: str("acme/gizmo"),
			FirstSeen: "2000-01-02T04:00:00Z", LastSeen: "2000-01-02T07:30:00Z"},
	}}
	got := frSections(fleetReportPageView(rep, ui.FleetReportView{}))
	want := "officers//plonkware=Plonkware officers: officer inbox:Plonkware #1, officer content:plonkware #2" +
		" | acme/gizmo=acme/gizmo: Gizmo window, officer release:gizmo #1" +
		" | officers//=Officers: officer triage:zorblat #1" +
		" | =Other: Loose window"
	if got != want {
		t.Fatalf("sections\n  %q\nwant\n  %q", got, want)
	}
}

// TestTheSectionRuleReadsRepositoryThenProjectThenOfficer: the rule alone,
// at each of its four branches and their boundaries (a blank project is no
// project; a blank repository is none).
func TestTheSectionRuleReadsRepositoryThenProjectThenOfficer(t *testing.T) {
	for _, c := range []struct {
		repository string
		o          *fleetOfficer
		key, name  string
	}{
		{"Acme/Gizmo", &fleetOfficer{Project: "wobble"}, "acme/gizmo", "Acme/Gizmo"},
		{"gizmo-notes", nil, "gizmo-notes", "gizmo-notes"},
		{"", &fleetOfficer{Project: "Wobble"}, "officers//wobble", "Wobble officers"},
		{" ", &fleetOfficer{Project: " "}, "officers//", "Officers"},
		{"", &fleetOfficer{}, "officers//", "Officers"},
		{"", nil, "", ""},
	} {
		key, name := fleetReportSection(c.repository, c.o)
		if key != c.key || name != c.name {
			t.Errorf("%q %+v: %q %q; want %q %q", c.repository, c.o, key, name, c.key, c.name)
		}
	}
}

// frOfficerFacts is one session per officer shape: an officer with a
// declared repository and both items, a project-only officer, and a plain
// session.
func frOfficerFacts() fleetCollected {
	at := func(m int) time.Time { return time.Date(2000, 1, 2, 9, m, 0, 0, time.UTC) }
	base := func(key string) fleetFact {
		return fleetFact{Subject: focus.MirrorSubject(key), State: "active", FirstAt: at(0), LastAt: at(30),
			Titles: []focus.TitleAt{{Title: "Grooming the " + key, At: at(10)}}, Cwd: "/srv/fr/" + key}
	}
	withRepo := base("snorkel")
	withRepo.Subject = focus.AgentSubject(31)
	withRepo.Officer = &fleetOfficerFact{Project: "snorkel", Repo: "Acme/Snorkel",
		Now:  &fleetOfficerItemFact{Title: "Answering the snorkel inbox", At: at(20)},
		Last: &fleetOfficerItemFact{Title: "Filed the snorkel digest", At: at(5)}}
	projectOnly := base("wobble")
	projectOnly.Subject = focus.AgentSubject(32)
	projectOnly.Officer = &fleetOfficerFact{Project: "wobble"}
	return fleetCollected{Facts: []fleetFact{withRepo, projectOnly, base("plain")}}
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

// TestTheReportsOfficerFieldMeansItsDeclaration: the JSON contract, door by
// door. The chief's tool carries `officer: {project}` on an officer's session
// and nothing on any other, and `repository` is the officer's declared
// repository in the rule's one spelling (lower case) — the field keeps its
// meaning, "the repository the session works in"; repo stays the row's own
// (none). The owner's reads add what the officer is on now and its last
// finished item. The mail carries neither the key nor any of its values
// (TestTheMailEncoderCarriesNoCollectorOnlyField pins the rest).
func TestTheReportsOfficerFieldMeansItsDeclaration(t *testing.T) {
	reads, tool, mail, mailRaw := frDoors(t, frOfficerFacts(), time.Time{})
	for door, rep := range map[string]fleetReport{"the owner's reads": reads, "the chief's tool": tool} {
		if len(rep.Sessions) != 3 {
			t.Fatalf("%s: %d sessions", door, len(rep.Sessions))
		}
		s0, s1, s2 := rep.Sessions[0], rep.Sessions[1], rep.Sessions[2]
		if s0.Repository == nil || *s0.Repository != "acme/snorkel" || s0.Repo != nil {
			t.Errorf("%s: the declared repository is not the officer's repository: %s", door, frJSON(t, s0))
		}
		if s1.Repository != nil || s2.Repository != nil || s2.Officer != nil {
			t.Errorf("%s: a repository or officer appeared where none is declared: %s / %s", door, frJSON(t, s1), frJSON(t, s2))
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
	for _, never := range []string{`"officer"`, `"repository"`, "snorkel inbox", "snorkel digest", "Acme/Snorkel", "acme/snorkel"} {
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

// TestAnOfficerBindsToItsDeclarationAndItsOwnClaim: fleetOfficerOf, the one
// binding. A bound instance gets its officer's area and repository; Now is
// the newest item claimed by THIS instance (a newer one another instance
// holds, and a waiting item — held by no instance, even one naming it — are
// skipped); Last is
// the officer's newest finished item, by its headline. An agent named as an
// officer's instance with the role's pinned name, but bound to no declared
// officer, is an officer with no project; the same name without the pinned
// source, or any other name, is no officer.
func TestAnOfficerBindsToItsDeclarationAndItsOwnClaim(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2000, 1, 2, 9, m, 0, 0, time.UTC) }
	o := officers.Officer{ID: "inbox:quibble", Repo: "acme/quibble", Owner: 7, MaxInstances: 2}
	me := agents.Agent{Name: officers.InstanceName(o.ID, 1), OwnerID: 7, DisplayNameSource: agents.NameSystem}
	working := []builtin.ActivityItem{
		{Event: builtin.EventWorking, At: at(40), Kind: "inbox.reply", Status: officers.StatusClaimed, ClaimedBy: officers.InstanceName(o.ID, 2)},
		{Event: builtin.EventWorking, At: at(35), Kind: "inbox.ask", Status: officers.StatusWaiting},
		// A waiting item is held by no instance, whatever claimed_by says.
		{Event: builtin.EventWorking, At: at(33), Kind: "inbox.answer", Status: officers.StatusWaiting, ClaimedBy: me.Name},
		{Event: builtin.EventWorking, At: at(30), Kind: "quibble.daily-sweep", Status: officers.StatusClaimed, ClaimedBy: me.Name},
		{Event: builtin.EventWorking, At: at(10), Kind: "quibble.older", Status: officers.StatusClaimed, ClaimedBy: me.Name},
	}
	finished := []builtin.ActivityItem{{Event: builtin.EventFinished, At: at(5), Kind: "quibble.daily-sweep", Status: "done",
		Outcome: "done", Headline: "Swept 4 stale threads"}}
	got := fleetOfficerOf(me, o, true, working, finished)
	want := `{"Project":"quibble","Repo":"acme/quibble","Now":{"Title":"Quibble daily sweep","At":"2000-01-02T09:30:00Z"},` +
		`"Last":{"Title":"Swept 4 stale threads","At":"2000-01-02T09:05:00Z"}}`
	if frJSON(t, got) != want {
		t.Errorf("bound instance\n  %s\nwant\n  %s", frJSON(t, got), want)
	}
	if got := fleetOfficerOf(me, o, true, nil, nil); frJSON(t, got) != `{"Project":"quibble","Repo":"acme/quibble","Now":null,"Last":null}` {
		t.Errorf("bound, no items: %s", frJSON(t, got))
	}
	if got := fleetOfficerOf(me, officers.Officer{}, false, working, finished); frJSON(t, got) != `{"Project":"","Repo":"","Now":null,"Last":null}` {
		t.Errorf("named, unbound: %s", frJSON(t, got))
	}
	unpinned := me
	unpinned.DisplayNameSource = ""
	if got := fleetOfficerOf(unpinned, officers.Officer{}, false, nil, nil); got != nil {
		t.Errorf("an officer-named agent without the pinned name is an officer: %s", frJSON(t, got))
	}
	if got := fleetOfficerOf(agents.Agent{Name: "brisk-otter", DisplayNameSource: agents.NameSystem}, officers.Officer{}, false, nil, nil); got != nil {
		t.Errorf("a plain agent is an officer: %s", frJSON(t, got))
	}
}

// TestTheCollectorsOfficerReadBindsByNameAndOwner: the reader the collector
// calls (fleetOfficerReader) binds through THE binding rule (officerOf): the
// declared officer's instance of its owner gets the officer's project and
// repository; the same name under another owner is not that officer's (it is
// still named as an officer's, so it has no project); no officer store reads
// no items.
func TestTheCollectorsOfficerReadBindsByNameAndOwner(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	o := officers.Officer{ID: "inbox:quibble", Repo: "acme/quibble", Owner: 7, MaxInstances: 1}
	s.officerRT = &officerRuntime{reg: officers.NewRegistry([]officers.Officer{o})}
	read := s.fleetOfficerReader(t.Context())
	name := officers.InstanceName(o.ID, 1)
	if got := frJSON(t, read(agents.Agent{Name: name, OwnerID: 7, DisplayNameSource: agents.NameSystem})); got !=
		`{"Project":"quibble","Repo":"acme/quibble","Now":null,"Last":null}` {
		t.Errorf("the owner's instance: %s", got)
	}
	if got := frJSON(t, read(agents.Agent{Name: name, OwnerID: 8, DisplayNameSource: agents.NameSystem})); got !=
		`{"Project":"","Repo":"","Now":null,"Last":null}` {
		t.Errorf("another owner's agent of that name: %s", got)
	}
	if got := read(agents.Agent{Name: "brisk-otter", OwnerID: 7}); got != nil {
		t.Errorf("a plain agent: %s", frJSON(t, got))
	}
}
