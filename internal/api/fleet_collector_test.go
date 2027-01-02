package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
)

// 🔴 THE COLLECTOR CARRIES MORE THAN THE MAIL MAY SAY. collectFleet's facts
// hold hosts, the host-qualified name, the stored working directory, the repo's
// source and every pull request; only encodeFleetReport decides what leaves
// muster. These tests pin that seam from the mail side.

const (
	fcPrefix   = "/srv/cw"
	fcInTitle  = "Collector-test in-prefix wombat title"
	fcOutTitle = "Collector-test outside-prefix quokka title"
	fcUnkTitle = "Collector-test unknown-cwd numbat title"
)

// fcSentinel is the value every fleetFact string field the mail may NOT carry
// is set to, followed by the field's name. Short and spaced on purpose: a long
// unbroken run is cut by the secret screen, which would hide a leak for the
// wrong reason (the test also asserts nothing was cut).
const fcSentinel = "zq sentinel"

// fcGitHubRepo is the fixture's GitHub repository: a sentinel too (the mail's
// "zq" check catches it), but an <owner>/<name>, since only one is a
// repository (focus.RepoOf) — fcSentinel's space makes it a plain folder's
// name, which names none.
const fcGitHubRepo = "zq-sentinel/githubrepo"

// fcSentinelTime is the instant every non-mail time field is set to, and
// fcSentinelStamp its RFC 3339 spelling, which the mail may not carry: no
// other time in the fixture falls in that year.
var fcSentinelTime = time.Date(1987, 6, 5, 4, 3, 2, 0, time.UTC)

const fcSentinelStamp = "1987-06-05T04:03:02Z"

// fcMailAllowed is the fleetFact fields whose VALUE the mail reply may carry
// (screened); fcFact sets them to real values. Every OTHER field is filled
// with sentinels, recursively, and none may appear: a field added to fleetFact
// is forbidden until it is listed here — and if it is of a kind fcFill cannot
// sentinel, the test FAILS until someone decides deliberately.
var fcMailAllowed = map[string]bool{"Subject": true, "Title": true, "Repo": true, "State": true, "FirstAt": true,
	"LastAt": true, "Titles": true, "TitlesOmitted": true, "PRs": true,
	// Arc: with MUSTER_FLEET_CAIRN on (operator decision) a described session's
	// arc line leaves muster too, screened (fleet_arc.go).
	"Arc": true}

// fcFill puts a sentinel naming path into every string reachable from v:
// a string, each element of a (one-element) slice, each field of a struct,
// the target of a pointer; a time.Time is set to fcSentinelTime. Any other
// kind — a number, a bool, a map, a struct with unexported fields — cannot
// carry a sentinel, so it fails the test instead of passing unseen.
func fcFill(t *testing.T, v reflect.Value, path string) {
	t.Helper()
	if v.Type() == reflect.TypeOf(time.Time{}) {
		v.Set(reflect.ValueOf(fcSentinelTime))
		return
	}
	switch v.Kind() {
	case reflect.String:
		v.SetString(fcSentinel + " " + strings.ToLower(path))
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fcFill(t, s.Index(0), path+"0")
		v.Set(s)
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fcFill(t, p.Elem(), path)
		v.Set(p)
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			fld := v.Type().Field(i)
			if !fld.IsExported() {
				t.Fatalf("fleetFact field %s (%s) holds an unexported field %s: fcFill cannot sentinel it; "+
					"list it in fcMailAllowed or teach fcFill", path, v.Type(), fld.Name)
			}
			fcFill(t, v.Field(i), path+strings.ToLower(fld.Name))
		}
	default:
		t.Fatalf("fleetFact field %s is a %s, which fcFill cannot sentinel: list it in fcMailAllowed or teach fcFill",
			path, v.Kind())
	}
}

func fcFact(t *testing.T, sub focus.Subject, title, cwd string) fleetFact {
	t.Helper()
	f := fleetFact{Subject: sub, State: "active", FirstAt: time.Unix(1_700_000_000, 0), LastAt: time.Unix(1_700_000_100, 0),
		Titles: []focus.TitleAt{{Title: title, At: time.Unix(1_700_000_050, 0)}}, PRs: []string{"acme-labs/wombat#7"}}
	v := reflect.ValueOf(&f).Elem()
	fields := map[string]bool{}
	for i := 0; i < v.NumField(); i++ {
		fld := v.Type().Field(i)
		fields[fld.Name] = true
		if !fcMailAllowed[fld.Name] {
			fcFill(t, v.Field(i), fld.Name)
		}
	}
	for name := range fcMailAllowed {
		if !fields[name] {
			t.Fatalf("fcMailAllowed lists %s, which fleetFact no longer has", name)
		}
	}
	f.Title, f.Repo = "pane-"+title[len("Collector-test "):len("Collector-test ")+4], "wombat-repo"
	f.GitHubRepo = fcGitHubRepo
	// Cwd decides the filter, so it must be a real directory; its LEAF is the
	// sentinel, and the whole of it must not appear.
	f.Cwd = cwd
	return f
}

func fcCollected(t *testing.T) fleetCollected {
	t.Helper()
	return fleetCollected{
		Facts: []fleetFact{
			fcFact(t, focus.MirrorSubject("fc-in"), fcInTitle, fcPrefix+"/zqleaf"),
			fcFact(t, focus.MirrorSubject("fc-out"), fcOutTitle, "/opt/zqelse"),
			fcFact(t, focus.MirrorSubject("fc-unk"), fcUnkTitle, ""),
		},
		Online:  []string{"zqonlinehost"},
		Offline: []fleetOffline{{Host: "zqofflinehost", Since: time.Unix(1_600_000_000, 0)}},
	}
}

func fcMail(t *testing.T, c fleetCollected) string {
	t.Helper()
	id := "req-fc"
	out, err := encodeFleetReport(c, fleetWindow{Since: "S", Until: "U", Zone: "UTC"}, &id, time.Unix(1_700_000_200, 0),
		&fleetMail{paths: plugins.FleetReportPaths{fcPrefix}}, plugins.MaxDraftBytes)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestTheMailEncoderCarriesNoCollectorOnlyField: from facts whose every
// non-mail field is a sentinel, the mail reply describes exactly the
// in-prefix session (positive control: its title and pull request are there),
// with the contract's exact shape, and no sentinel, host, directory or
// out-of-prefix/unknown-directory session anywhere.
func TestTheMailEncoderCarriesNoCollectorOnlyField(t *testing.T) {
	c := fcCollected(t)
	// The in-prefix session is an OFFICER'S (fleetFact.Officer, sentinelled
	// like every collector-only field — its project, what it is on and its
	// last item): the mail must still carry none of it, no `officer` key (the
	// shape check below), and no section words.
	if o := c.Facts[0].Officer; o == nil || o.Now == nil || o.Last == nil || o.Project == "" {
		t.Fatalf("the fixture's officer facts are not filled: %+v", o)
	}
	out := fcMail(t, c)
	// Positive control: the in-prefix session IS described, so the absences
	// below are not those of an empty reply.
	if !strings.Contains(out, fcInTitle) || !strings.Contains(out, "acme-labs/wombat#7") || !strings.Contains(out, `"name":"pane-in-p"`) {
		t.Fatalf("the in-prefix session is not described: %s", out)
	}
	// Nothing was cut by the secret screen, so no absence below is the
	// screen's doing rather than the encoder's.
	if strings.Contains(out, "secret-shaped") || strings.Contains(out, "[removed]") {
		t.Fatalf("the secret screen cut something; the fixture must not look secret-shaped: %s", out)
	}
	for _, never := range []string{fcSentinel, "zq", fcPrefix, "/opt/", fcOutTitle, fcUnkTitle, "fc-out", "fc-unk", fcSentinelStamp,
		"officer", "Officers"} {
		if strings.Contains(out, never) {
			t.Errorf("the mail carries %q: %s", never, out)
		}
	}
	// 🔴 THE SHAPE IS THE CONTRACT'S, EXACTLY: no key beyond these, at either
	// level. A collector field that reached the encoder as a new key fails here
	// even if its value were not a sentinel.
	var raw struct {
		Coverage map[string]json.RawMessage   `json:"coverage"`
		Sessions []map[string]json.RawMessage `json:"sessions"`
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal([]byte(out), &top); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(out), &raw); err != nil {
		t.Fatal(err)
	}
	keys := func(m map[string]json.RawMessage) string {
		var k []string
		for n := range m {
			k = append(k, n)
		}
		sort.Strings(k)
		return strings.Join(k, ",")
	}
	if got := keys(top); got != "coverage,generated_at,request_id,sessions,type,v,window" {
		t.Errorf("top-level keys %s", got)
	}
	if got := keys(raw.Coverage); got != "gaps,hosts,omitted,sessions" {
		t.Errorf("coverage keys %s", got)
	}
	if len(raw.Sessions) != 1 {
		t.Fatalf("sessions %d; want exactly the in-prefix one: %s", len(raw.Sessions), out)
	}
	if got := keys(raw.Sessions[0]); got != "first_seen,focus,host,id,kind,last_seen,name,prs,repo,state" {
		t.Errorf("session keys %s", got)
	}
	if string(raw.Sessions[0]["host"]) != `""` || string(raw.Coverage["hosts"]) != `[]` {
		t.Errorf("host %s, coverage.hosts %s; want both empty", raw.Sessions[0]["host"], raw.Coverage["hosts"])
	}
	// The unknown-directory session is counted, the outside one is not mentioned.
	if !strings.Contains(out, `"1 session(s) whose working directory muster does not know were left out"`) ||
		!strings.Contains(out, `"1 mirror host(s) offline: whether their sessions are still running is unknown"`) {
		t.Errorf("gaps: %s", out)
	}
}

// The control for the test above: the chief's tool, from the same facts, DOES
// carry the host and the qualified name — so the sentinels are reachable by an
// encoder, and their absence from the mail is the mail encoder's doing.
func TestTheToolEncoderShowsWhatTheMailWithholds(t *testing.T) {
	out, err := encodeFleetReport(fcCollected(t), fleetWindow{}, nil, time.Unix(1_700_000_200, 0), nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{fcSentinel + " host", fcSentinel + " name", "zqonlinehost", "zqofflinehost",
		fcOutTitle, fcUnkTitle, `"officer":{"project":"` + fcSentinel + ` officerproject"}`} {
		if !strings.Contains(out, want) {
			t.Errorf("the tool lacks %q: %s", want, out)
		}
	}
	// Neither door writes the directory: no encoder carries it today.
	for _, never := range []string{"zqleaf"} {
		if strings.Contains(out, never) {
			t.Errorf("the tool carries %q: %s", never, out)
		}
	}
}

// TestTheCurrentFocusIsTheOwnersReadsOnly: each session's latest stored
// focus — title, description and when it was written — is carried by the
// owner's own reads (fleetEncodeOpts.Current) and by no other door: the
// chief's tool leaves it out to keep its 32 KiB for sessions, and the mail
// never carries a description. The GitHub repository is carried by the tool
// and the reads (the page folds a worktree into its repository by it), never
// by the mail (TestTheMailEncoderCarriesNoCollectorOnlyField's sentinels).
func TestTheCurrentFocusIsTheOwnersReadsOnly(t *testing.T) {
	c := fcCollected(t)
	now := time.Unix(1_700_000_200, 0)
	reads, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, fleetReportReadMaxBytes, fleetEncodeOpts{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	// 🔴 The mail door ignores the option: asked for it, it still carries none.
	id := "req-fc"
	mail, err := encodeFleetReport(c, fleetWindow{Since: "S", Until: "U", Zone: "UTC"}, &id, now,
		&fleetMail{paths: plugins.FleetReportPaths{fcPrefix}}, plugins.MaxDraftBytes, fleetEncodeOpts{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	current := `"current":{"title":"` + fcSentinel + ` currenttitle","description":"` + fcSentinel +
		` currentdescription","at":"` + fcSentinelStamp + `"}`
	github := `"github_repo":"` + fcGitHubRepo + `"`
	// An officer's session: its project rides with github_repo (the tool and
	// the reads); what it is on now and its last item with the current focus
	// (the reads only).
	project := `"officer":{"project":"` + fcSentinel + ` officerproject"`
	items := project + `,"now":{"title":"` + fcSentinel + ` officernowtitle","at":"` + fcSentinelStamp + `"},"last":{"title":"` +
		fcSentinel + ` officerlasttitle","at":"` + fcSentinelStamp + `"}}`
	for _, c := range []struct {
		door, out       string
		current, github bool
	}{
		{"the owner's reads", reads, true, true},
		{"the chief's tool", tool, false, true},
		{"the mail", mail, false, false},
	} {
		if got := strings.Contains(c.out, project); got != c.github {
			t.Errorf("%s: carries the officer's project %v; want %v: %s", c.door, got, c.github, c.out)
		}
		if got := strings.Contains(c.out, items); got != c.current {
			t.Errorf("%s: carries the officer's items %v; want %v: %s", c.door, got, c.current, c.out)
		}
		if got := strings.Contains(c.out, `"now":`) || strings.Contains(c.out, `"last":`); got != c.current {
			t.Errorf("%s: has an officer item key %v; want %v", c.door, got, c.current)
		}
		if got := strings.Contains(c.out, current); got != c.current {
			t.Errorf("%s: carries the current focus %v; want %v: %s", c.door, got, c.current, c.out)
		}
		if got := strings.Contains(c.out, `"current"`); got != c.current {
			t.Errorf("%s: has a current key %v; want %v", c.door, got, c.current)
		}
		if got := strings.Contains(c.out, github); got != c.github {
			t.Errorf("%s: carries the GitHub repository %v; want %v: %s", c.door, got, c.github, c.out)
		}
		// `repository` (focus.RepoOf) rides with github_repo: never the mail's.
		if got := strings.Contains(c.out, `"repository":"`+fcGitHubRepo+`"`); got != c.github {
			t.Errorf("%s: carries the repository %v; want %v: %s", c.door, got, c.github, c.out)
		}
	}
}

// 🔴 THE LEDGER: who calls what across the collector/encoder and stall seams,
// in every non-test Go file of the module. It fails when a set GROWS (a second
// window-history reader for a report; an encoder bypassing buildFleetReport; a
// second stall classifier) or SHRINKS (a consumer that stopped using the shared
// path). Adding the check-in builder is an intended change here, as was adding
// session state's pass (session_state.go), which reads the same stall facts
// (stallFacts) and the same classifier (classifyStall), and adding the
// morning report's Stuck section (morning_report.go morningStuck), which reads
// the same stall facts (stallInputs) so it and the sweep agree on who is
// stalled.
func TestTheCollectorAndStallLedger(t *testing.T) {
	want := map[string]string{
		// user_messages' coverage line (user_messages.go umCoverage) COUNTS the
		// sessions with focus activity in its window that it did not read —
		// a number, never a report: it describes no session, so it is not a
		// second report reader.
		"WindowHistory":     "api.collectFleet,api.umCoverage",
		"collectFleet":      "api.buildFleetReport",
		"encodeFleetReport": "api.buildFleetReport",
		"stallInputs":       "api.morningStuck,api.nudgeCandidates",
		"stallFacts":        "api.sessionStateOwner,api.stallInputs",
		"nudgeCandidates":   "api.sweepOwnerNudges",
		// 🔴 THE STALL NUDGES' CANDIDATE RULE (stalledSessions) has exactly two
		// readers: the chief's sweep and the Session minder's feed
		// (session_minder.go) — so a minder is fed the stops the chief would
		// have judged, never a copy of the rule. And the one "does a minder
		// mind this owner" predicate (sessionMinderOf) gates the sweep, the
		// stop's push wait and the feed, all three.
		"stalledSessions": "api.feedSessionMinder,api.nudgeCandidates",
		// 🔴 ONE JUDGE PER OWNER (stop_judge.go): stopJudgeOf is the one
		// reader of sessionMinderOf that decides who judges, and the sweep, the
		// push wait and the minder's feed all ask it.
		"sessionMinderOf":   "api.feedSessionMinder,api.stopJudgeOf",
		"stopJudgeOf":       "api.episodeChiefJudges,api.feedSessionMinder,api.sweepOwnerNudges",
		"feedSessionMinder": "api.sessionStateOwner",
		// 🔴 THE STALL CLASSIFIER'S ONE DOOR (session_state.go): every call to
		// the classifier is classifyStall's, which redacts and cuts its input,
		// and its two callers are the nudge sweep and session state. A third
		// caller of Classify — an unredacted one — fails here. (jobs.Classify,
		// a different function of the same name, is runJobTurn's.)
		// The ask log (ask_log.go) is the third: a kept plain-text question is
		// classified at capture when MUSTER_ASK_LOG_CLASSIFY is on, reusing the
		// streak's answer when the sweep already has one.
		"classifyStall": "api.askLogClassify,api.decideNudge,api.sessionStateClassify",
		"Classify":      "api.classifyStall,api.runJobTurn",
	}
	got := map[string][]string{}
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	files := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "vendor" || d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) && path != root {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		files++
		// 🔴 ANY REFERENCE, NOT ONLY A DIRECT CALL: a method value
		// (`cf := s.collectFleet; cf(...)`), a function passed as an argument
		// and a method expression all name the function without calling it
		// there, and each is a second user. Every identifier spelling a tracked
		// name counts — a SelectorExpr's Sel is itself an Ident, so `s.x` and a
		// bare `x` are both seen once. The declaring name (FuncDecl.Name) is not
		// walked, so a definition is not a reference.
		record := func(root ast.Node, owner string) {
			ast.Inspect(root, func(n ast.Node) bool {
				if id, ok := n.(*ast.Ident); ok {
					if _, tracked := want[id.Name]; tracked {
						got[id.Name] = append(got[id.Name], f.Name.Name+"."+owner)
					}
				}
				return true
			})
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				if d.Body != nil {
					record(d.Body, d.Name.Name)
				}
			case *ast.GenDecl:
				// A package-level `var x = func() { … }` (or any initializer)
				// is code too; its owner is the declared names.
				for _, spec := range d.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					var names []string
					for _, n := range vs.Names {
						names = append(names, n.Name)
					}
					for _, v := range vs.Values {
						record(v, "var:"+strings.Join(names, "+"))
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// Positive control: the walk saw the module, not an empty directory.
	if files < 100 {
		t.Fatalf("the walk parsed %d files; it is not reading the module", files)
	}
	for name, callers := range want {
		sort.Strings(got[name])
		if g := strings.Join(got[name], ","); g != callers {
			t.Errorf("%s is referenced from [%s]; the ledger says [%s]", name, g, callers)
		}
	}
}

// fcCurrentCollected is one session whose window title and current focus are
// title (written at at), described by desc.
func fcCurrentCollected(title, desc string, at time.Time) fleetCollected {
	return fleetCollected{Facts: []fleetFact{{Subject: focus.MirrorSubject("fc-cur"), State: "active",
		FirstAt: time.Unix(1_700_000_000, 0), LastAt: time.Unix(1_700_000_100, 0),
		Titles:  []focus.TitleAt{{Title: title, At: at}},
		Current: &fleetCurrent{Title: title, Description: desc, At: at}}}}
}

// TestTheOwnersReadCountsAWithheldCurrentFieldOnce: a current focus title
// (and description) holding an invisible character is withheld on the
// owner's read like any field, but NOT counted again: the window's copy of
// the title already counts it, so the read's coverage is the tool's, exactly
// — one field withheld (positive control: the count is there at all).
func TestTheOwnersReadCountsAWithheldCurrentFieldOnce(t *testing.T) {
	c := fcCurrentCollected("Tuning the​ ferret cache", "Watching​ hit rates.", time.Unix(1_700_000_050, 0))
	now := time.Unix(1_700_000_200, 0)
	reads, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, fleetReportReadMaxBytes, fleetEncodeOpts{Current: true})
	if err != nil {
		t.Fatal(err)
	}
	tool, err := encodeFleetReport(c, fleetWindow{}, nil, now, nil, overviewMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	var r, tl fleetReport
	if err := json.Unmarshal([]byte(reads), &r); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(tool), &tl); err != nil {
		t.Fatal(err)
	}
	rc, _ := json.Marshal(r.Coverage)
	tc, _ := json.Marshal(tl.Coverage)
	if string(rc) != string(tc) || !strings.Contains(string(tc), `"1 field(s) withheld (an invisible character)"`) {
		t.Errorf("coverage: read %s, tool %s; want both exactly one field withheld", rc, tc)
	}
	if len(r.Sessions) != 1 || r.Sessions[0].Current == nil || r.Sessions[0].Current.Title != fleetWithheld ||
		r.Sessions[0].Current.Description != fleetWithheld {
		t.Errorf("the read's current focus is not withheld: %s", reads)
	}
}

// TestTheOwnersReadLeavesOutAFocusWrittenAfterTheWindow: a current focus
// written after the window's end (opts.Until) is left out of a past window;
// one written at or before it, or with no bound, is carried.
func TestTheOwnersReadLeavesOutAFocusWrittenAfterTheWindow(t *testing.T) {
	at := time.Unix(1_700_000_050, 0)
	c := fcCurrentCollected("Grooming the ferret backlog", "", at)
	for _, x := range []struct {
		name  string
		until time.Time
		want  bool
	}{
		{"a window ending before it", at.Add(-time.Second), false},
		{"a window ending as it was written", at, true},
		{"a window ending after it", at.Add(time.Hour), true},
		{"no bound", time.Time{}, true},
	} {
		out, err := encodeFleetReport(c, fleetWindow{}, nil, at.Add(2*time.Hour), nil, fleetReportReadMaxBytes,
			fleetEncodeOpts{Current: true, Until: x.until})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(out, `"current":{"title":"Grooming the ferret backlog"`); got != x.want {
			t.Errorf("%s: carries the current focus %v; want %v: %s", x.name, got, x.want, out)
		}
	}
}
