package api

import (
	"context"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/prroute"
)

// fleet_find (fleet_find.go) and call_invite's resolution by identifiers,
// through the real server and Postgres: which of the owner's live sessions is
// on a named repo, pull request, branch or task, from what muster recorded
// (the window's checkout origin, session_prs, task_sessions) and never from
// words.
//
// Five Claude Code windows on host tower, each session's identifiers pairwise
// distinct from every other's. Every repository, branch and title is
// invented.
const (
	ffRepoSID   = "f1d0f1d0-0000-4000-8000-0000000000a1" // origin acme-labs/ledger-core; nothing else
	ffPRSID     = "f1d0f1d0-0000-4000-8000-0000000000a2" // origin acme-labs/parcel-ui; created acme-labs/parcel-ui#812
	ffBranchSID = "f1d0f1d0-0000-4000-8000-0000000000a3" // origin acme-labs/quill-docs; pushed feat/tern-index-v2 to acme-labs/tern-tools
	ffTaskSID   = "f1d0f1d0-0000-4000-8000-0000000000a4" // origin acme-labs/orbit-sched; worked the fixture's task
	ffOldSID    = "f1d0f1d0-0000-4000-8000-0000000000a5" // origin acme-labs/ledger-core, but last active two days ago

	ffCodexSID = "01900000-0000-7000-8000-0000000000f1" // a Codex window; origin acme-labs/kiln-press

	ffPR       = "acme-labs/parcel-ui#812"
	ffBranch   = "feat/tern-index-v2"
	ffPushRepo = "acme-labs/tern-tools"
)

// ffWindow is one of the fixture's windows: its session, checkout origin and
// how long ago it was last active.
type ffWindow struct {
	sid, origin string
	ago         time.Duration
}

// ffWindows are the fixture's windows. The most recently active is the task's
// session, then the pull request's, the branch's, the repo's; the old one is
// past the default day.
var ffWindows = []ffWindow{
	{ffRepoSID, "acme-labs/ledger-core", 60 * time.Minute},
	{ffPRSID, "acme-labs/parcel-ui", 20 * time.Minute},
	{ffBranchSID, "acme-labs/quill-docs", 40 * time.Minute},
	{ffTaskSID, "acme-labs/orbit-sched", 5 * time.Minute},
	{ffOldSID, "acme-labs/ledger-core", 48 * time.Hour},
}

// ffMirror is routeMirror (its knobs, its pastes) with the fixture's five
// windows instead of its own.
type ffMirror struct {
	*routeMirror
	at time.Time
}

func (m *ffMirror) Hosts(context.Context) []mirror.HostView {
	m.mu.Lock()
	defer m.mu.Unlock()
	var raw []mirror.Window
	origins := map[string]string{}
	for i, w := range ffWindows {
		id := "@" + strconv.Itoa(11+i)
		raw = append(raw, mirror.Window{Session: "work", ID: id, Index: 1 + i, Active: i == 0, Claude: true, ClaudeSession: w.sid,
			Status: mirror.StatusIdle, StatusSince: 1, Activity: m.at.Add(-w.ago).Unix()})
		origins[id] = w.origin
	}
	raw = append(raw, mirror.Window{Session: "work", ID: "@31", Index: 31, Runtime: "codex", AgentSession: ffCodexSID,
		Status: mirror.StatusIdle, StatusSince: 1, Activity: m.at.Add(-10 * time.Minute).Unix()})
	origins["@31"] = "acme-labs/kiln-press"
	ws := mirror.NormalizeWindows(raw, 0)
	h := mirror.HostView{Host: "tower", Windows: ws, Online: true, Rendered: true, Interactive: m.interactive,
		PanePaste: m.interactive, StatusReport: m.statusReport, GitHubRepos: origins}
	h.Sessions, h.Claude, h.Labels, h.Activity = mirror.SessionsOf(ws)
	return []mirror.HostView{h}
}

// withFleetFindWindows puts the five windows in front of f's server and
// records what muster knows of them: the pull request created, the branch
// pushed, and the task worked (returned).
func (f *routeFixture) withFleetFindWindows(t *testing.T) (notes.Note, time.Time) {
	t.Helper()
	// Whole minutes: a window's activity is kept to the minute
	// (mirror.NormalizeWindows).
	at := time.Now().Truncate(time.Minute)
	f.srv.ext.Mirror = &ffMirror{routeMirror: f.mirror, at: at}
	// The focus store: fleet_find is offered with the focus tools.
	f.srv.ext.Focus = focus.NewPG(f.pool)
	if _, err := f.plugins.RecordPRSession(f.asOwner, ffPRSID, "tower", prroute.Signal{Kind: prroute.KindPRCreate,
		Repo: "acme-labs/parcel-ui", PR: 812}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.plugins.RecordPRSession(f.asOwner, ffBranchSID, "tower", prroute.Signal{Kind: prroute.KindPush,
		Repo: ffPushRepo, HeadRef: ffBranch}); err != nil {
		t.Fatal(err)
	}
	n := f.taskWith(t, "Reconcile the nightly ledger import", "The import drops rows past midnight.")
	f.linkTask(t, n, ffTaskSID, notes.RoleWorked)
	return n, at
}

// ffFound is fleet_find's answer as a test reads it.
type ffFound struct {
	Sessions []struct {
		Subject   string   `json:"subject"`
		Runtime   string   `json:"runtime"`
		Host      string   `json:"host"`
		Where     string   `json:"where"`
		ActiveAt  string   `json:"active_at"`
		MatchedBy []string `json:"matched_by"`
		Why       []string `json:"why"`
	} `json:"sessions"`
	Hint    string `json:"hint"`
	Refused string `json:"refused"`
}

func (f *routeFixture) fleetFind(t *testing.T, args map[string]any) ffFound {
	t.Helper()
	text, isErr := f.chiefMCP(t, fleetFindToolName, args)
	var got ffFound
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatalf("fleet_find %v: not JSON: %s", args, text)
	}
	if isErr != (got.Refused != "") {
		t.Fatalf("fleet_find %v: isError %v for %s", args, isErr, text)
	}
	return got
}

// subjects is the answer's subjects, in order.
func (r ffFound) subjects() []string {
	out := []string{}
	for _, s := range r.Sessions {
		out = append(out, s.Subject)
	}
	return out
}

// TestFleetFindMatchesEachIdentifierExactly: each identifier finds exactly
// the session muster recorded it for — by repo the window's checkout origin
// (not the old window past the default day, nor the session that only PUSHED
// a branch to that repo), by pr the session that created it, by branch the
// session that pushed it, by task the session that worked it — with
// matched_by and why saying how.
//
// RED on main: there is no fleet_find tool. RED by mutation: the repo match
// widened to the window's checkout folder, the activity filter dropped (the
// old window joins the repo query), or a push row counted as the repo's.
func TestFleetFindMatchesEachIdentifierExactly(t *testing.T) {
	f := newExactRouteFixture(t)
	task, at := f.withFleetFindWindows(t)
	taskWhy := "linked task #" + strconv.FormatInt(task.ID, 10) + " (worked)"
	type want struct {
		subject   string
		where     string
		ago       time.Duration
		matchedBy []string
		why       []string
	}
	for _, c := range []struct {
		name string
		args map[string]any
		want []want
	}{
		{"repo", map[string]any{"repo": "Acme-Labs/Ledger-Core"}, []want{{"mirror:" + ffRepoSID, "tmux work:1 @ tower", 60 * time.Minute,
			[]string{"repo"}, []string{"repo acme-labs/ledger-core: its checkout's origin"}}}},
		{"pr", map[string]any{"pr": ffPR}, []want{{"mirror:" + ffPRSID, "tmux work:2 @ tower", 20 * time.Minute,
			[]string{"pr"}, []string{"pull request or branch acme-labs/parcel-ui#812"}}}},
		{"pr url", map[string]any{"pr": "https://github.com/acme-labs/parcel-ui/pull/812"}, []want{{"mirror:" + ffPRSID,
			"tmux work:2 @ tower", 20 * time.Minute, []string{"pr"}, []string{"pull request or branch acme-labs/parcel-ui#812"}}}},
		{"branch", map[string]any{"branch": ffBranch}, []want{{"mirror:" + ffBranchSID, "tmux work:3 @ tower", 40 * time.Minute,
			[]string{"branch"}, []string{"pull request or branch acme-labs/tern-tools branch feat/tern-index-v2"}}}},
		{"task", map[string]any{"task": task.ID}, []want{{"mirror:" + ffTaskSID, "tmux work:4 @ tower", 5 * time.Minute,
			[]string{"task"}, []string{taskWhy}}}},
		// The repo a branch was pushed to, with no pull request, names no
		// session by repo: only the branch does.
		{"repo a branch was only pushed to", map[string]any{"repo": ffPushRepo}, nil},
		// The old window's repo, widened past two days: it is listed too, after
		// the newer one.
		{"repo, widened", map[string]any{"repo": "acme-labs/ledger-core", "active_within_hours": 72}, []want{
			{"mirror:" + ffRepoSID, "tmux work:1 @ tower", 60 * time.Minute, []string{"repo"}, []string{"repo acme-labs/ledger-core: its checkout's origin"}},
			{"mirror:" + ffOldSID, "tmux work:5 @ tower", 48 * time.Hour, []string{"repo"}, []string{"repo acme-labs/ledger-core: its checkout's origin"}}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := f.fleetFind(t, c.args)
			if got.Refused != "" {
				t.Fatalf("refused: %+v", got)
			}
			if len(got.Sessions) != len(c.want) {
				t.Fatalf("got %v, want %d session(s)", got.subjects(), len(c.want))
			}
			for i, w := range c.want {
				g := got.Sessions[i]
				if g.Subject != w.subject || g.Host != "tower" || g.Where != w.where ||
					g.ActiveAt != at.Add(-w.ago).UTC().Format(time.RFC3339) ||
					!reflect.DeepEqual(g.MatchedBy, w.matchedBy) || !reflect.DeepEqual(g.Why, w.why) {
					t.Errorf("session %d: got %+v, want %+v", i, g, w)
				}
			}
			if (len(c.want) == 0) != (got.Hint == fleetFindNoMatchHint) {
				t.Errorf("hint %q with %d session(s)", got.Hint, len(got.Sessions))
			}
		})
	}
}

// TestFleetFindSortsByIdentifiersMatchedThenActivity: several identifiers
// list every session ANY matches, the most identifiers matched first, then
// the most recently active; nothing matching is an empty list with the hint.
//
// RED by mutation: the sort by matched count dropped (the task's session,
// the most recently active, comes first), or the activity order reversed.
func TestFleetFindSortsByIdentifiersMatchedThenActivity(t *testing.T) {
	f := newExactRouteFixture(t)
	task, _ := f.withFleetFindWindows(t)
	got := f.fleetFind(t, map[string]any{"pr": ffPR, "branch": ffBranch})
	if want := []string{"mirror:" + ffPRSID, "mirror:" + ffBranchSID}; !reflect.DeepEqual(got.subjects(), want) {
		t.Errorf("one identifier each: got %v, want %v (most recently active first)", got.subjects(), want)
	}
	// With a pr or branch given, the repository's own session (matching only
	// the repo) is not listed: the more specific identifier decides.
	got = f.fleetFind(t, map[string]any{"repo": "acme-labs/ledger-core", "pr": ffPR, "branch": ffBranch})
	if want := []string{"mirror:" + ffPRSID, "mirror:" + ffBranchSID}; !reflect.DeepEqual(got.subjects(), want) {
		t.Errorf("a repo beside a pr and a branch: got %v, want %v (no repo-only session)", got.subjects(), want)
	}
	got = f.fleetFind(t, map[string]any{"repo": "acme-labs/ledger-core", "pr": "acme-labs/ledger-core#4242"})
	if len(got.Sessions) != 0 || got.Hint != fleetFindNoMatchHint {
		t.Errorf("a repo beside a pr nobody created: got %v, want none", got.subjects())
	}
	if got := f.fleetFind(t, map[string]any{"pr": "PR #812"}); got.Refused != RefusedBadArguments {
		t.Errorf("a pr with no repository: %+v", got)
	}
	got = f.fleetFind(t, map[string]any{"repo": "acme-labs/parcel-ui", "pr": ffPR, "task": task.ID})
	if want := []string{"mirror:" + ffPRSID, "mirror:" + ffTaskSID}; !reflect.DeepEqual(got.subjects(), want) {
		t.Fatalf("got %v, want %v (two identifiers before one)", got.subjects(), want)
	}
	if mb := got.Sessions[0].MatchedBy; !reflect.DeepEqual(mb, []string{"repo", "pr"}) {
		t.Errorf("matched_by %v, want [repo pr]", mb)
	}
	if why := got.Sessions[0].Why; !reflect.DeepEqual(why, []string{"repo acme-labs/parcel-ui: its checkout's origin",
		"repo acme-labs/parcel-ui: created pull request acme-labs/parcel-ui#812", "pull request or branch acme-labs/parcel-ui#812"}) {
		t.Errorf("why %q", why)
	}
	got = f.fleetFind(t, map[string]any{"repo": "acme-labs/no-such-repo", "pr": "acme-labs/parcel-ui#813", "branch": "feat/no-such-branch"})
	if len(got.Sessions) != 0 || got.Hint != fleetFindNoMatchHint {
		t.Errorf("nothing matching: got %+v, want no sessions and the hint", got)
	}
	// Words are not an identifier: a repo that is not "<owner>/<name>" is
	// refused, never searched for.
	if got := f.fleetFind(t, map[string]any{"repo": "ledger"}); got.Refused != RefusedBadArguments {
		t.Errorf("a bare word as repo: %+v", got)
	}
	if got := f.fleetFind(t, map[string]any{}); got.Refused != RefusedBadArguments {
		t.Errorf("no identifier: %+v", got)
	}
}

// TestACallInviteByRepoInvitesTheOneMatchingSession: call_invite with repo
// instead of session invites the ONE live session fleet_find matches; with
// none or several it refuses before asking HQ anything, listing the
// candidates, and nothing is routed.
//
// RED on main: call_invite has no repo, so every call is bad_arguments. RED by
// mutation: the "exactly one" check loosened to the first match (several
// routes the newest), or naming session and repo together accepted.
func TestACallInviteByRepoInvitesTheOneMatchingSession(t *testing.T) {
	f, _, hq, _ := newCallInviteFixture(t)
	task, _ := f.withFleetFindWindows(t)
	invite := func(by map[string]any) (string, bool) {
		args := map[string]any{"invite_id": testInviteID, "invite_code": testInviteCode, "reason": testInviteReason}
		for k, v := range by {
			args[k] = v
		}
		return f.chiefMCP(t, callInviteToolName, args)
	}
	type refusal struct {
		Refused    string `json:"refused"`
		Candidates []struct {
			Subject   string   `json:"subject"`
			MatchedBy []string `json:"matched_by"`
		} `json:"candidates"`
	}
	refused := func(text string) refusal {
		var r refusal
		if err := json.Unmarshal([]byte(text), &r); err != nil {
			t.Fatalf("not JSON: %s", text)
		}
		return r
	}

	text, isErr := invite(map[string]any{"repo": "acme-labs/no-such-repo"})
	if r := refused(text); !isErr || r.Refused != RefusedNoMatchingSession || len(r.Candidates) != 0 {
		t.Errorf("no match: %s", text)
	}
	text, isErr = invite(map[string]any{"pr": ffPR, "task": task.ID})
	r := refused(text)
	if !isErr || r.Refused != RefusedSeveralSessions || len(r.Candidates) != 2 ||
		r.Candidates[0].Subject != "mirror:"+ffTaskSID || !reflect.DeepEqual(r.Candidates[0].MatchedBy, []string{"task"}) ||
		r.Candidates[1].Subject != "mirror:"+ffPRSID || !reflect.DeepEqual(r.Candidates[1].MatchedBy, []string{"pr"}) {
		t.Errorf("two matches: %s", text)
	}
	// A repo beside a pull request nobody created: the repo's one session
	// does not count, so nobody is invited.
	text, isErr = invite(map[string]any{"repo": "acme-labs/ledger-core", "pr": "acme-labs/ledger-core#4242"})
	if r := refused(text); !isErr || r.Refused != RefusedNoMatchingSession {
		t.Errorf("a repo beside an unmatched pr: %s", text)
	}
	text, isErr = invite(map[string]any{"session": "mirror:" + ffRepoSID, "repo": "acme-labs/ledger-core"})
	if r := refused(text); !isErr || r.Refused != RefusedBadArguments {
		t.Errorf("session and repo together: %s", text)
	}
	if reqs := hq.requests(); len(reqs) != 0 {
		t.Fatalf("HQ was asked %q before a session was resolved", reqs)
	}
	if routes, rows := f.ownersRoutesAndRows(t); routes != 0 || rows != 0 {
		t.Fatalf("a refusal left %d route(s), %d queued row(s)", routes, rows)
	}

	text, isErr = invite(map[string]any{"repo": "acme-labs/ledger-core"})
	if isErr {
		t.Fatalf("one match refused: %s", text)
	}
	var res struct {
		Status  string `json:"status"`
		RouteID string `json:"route_id"`
		Subject string `json:"subject"`
	}
	if err := json.Unmarshal([]byte(text), &res); err != nil || res.Status != callInviteQueued || res.Subject != "mirror:"+ffRepoSID {
		t.Fatalf("one match: %s", text)
	}
	if got := f.routeTargets(t); !reflect.DeepEqual(got, []string{ffRepoSID}) {
		t.Errorf("routes %v, want one to %s", got, ffRepoSID)
	}
}

// TestFleetFindListsACodexSessionAndNothingSendsToIt: a Codex window is found by
// its checkout's repository, named by its own key and runtime; call_invite,
// which shares the resolver and would type into the session it finds, still
// finds none.
func TestFleetFindListsACodexSessionAndNothingSendsToIt(t *testing.T) {
	f := newRouteFixture(t)
	f.withFleetFindWindows(t)
	got := f.fleetFind(t, map[string]any{"repo": "acme-labs/kiln-press"})
	if len(got.Sessions) != 1 || got.Sessions[0].Subject != "mirror:codex:"+ffCodexSID || got.Sessions[0].Runtime != "codex" || got.Sessions[0].Host != "tower" {
		t.Fatalf("fleet_find: %+v", got)
	}
	if got := f.fleetFind(t, map[string]any{"pr": ffPR}); len(got.Sessions) != 1 || got.Sessions[0].Runtime != "" {
		t.Fatalf("control: a Claude Code session: %+v", got)
	}
	if rows, refused := f.srv.fleetFind(f.asOwner, agents.Agent{}, fleetFindQuery{Repo: "acme-labs/kiln-press"}, false); refused != "" || len(rows) != 0 {
		t.Fatalf("call_invite's candidates: %+v %q", rows, refused)
	}
}
