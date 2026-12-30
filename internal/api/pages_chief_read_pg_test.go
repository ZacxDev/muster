package api

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/uploads"
)

// THE CHIEF READS EVERY PAGE ITS OWNER CAN (page_tools.go, pageReadsOwners):
// its page_list and page_get reach a page another agent of the same owner made
// — under the owner's row-level security, never another owner's — and say who
// made each; every write stays on the chief's own pages, and every other
// caller keeps its creator scope. Every name and title is invented.

// wantNotYours is the chief's note on a page it did not make, pinned whole.
const wantNotYours = "You did not make this page: you can read it, but page_update, page_share_request, page_responses, " +
	"page_link_revoke and the asset tools act only on pages you made. To change it, ask whoever made it, or your owner."

// newPageChief is owner's chief row: the reserved name and the chief label; on
// host when host is not "" (a host row: no namespace, the gateway kind,
// agents_runs_on_host_check).
func (f *pageFixture) newPageChief(t *testing.T, owner int64, host string) agents.Agent {
	t.Helper()
	row := agents.Agent{Name: agents.ChiefNameFor(owner), DisplayName: ChiefDisplayName,
		Namespace: "devpod-chief-" + strconv.FormatInt(owner, 10), Status: agents.StatusRunning, HooksToken: "chief-token-" + strconv.FormatInt(owner, 10)}
	if host != "" {
		row.Namespace, row.Kind, row.RunsOnHost = "", agents.KindGateway, host
	}
	a, err := agents.NewPG(f.pool).Create(f.as(owner, authz.ViaSession), row)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// pageRows is a page_list answer's rows by page id.
func pageRows(t *testing.T, list map[string]any) map[int64]map[string]any {
	t.Helper()
	raw, ok := list["pages"].([]any)
	if !ok {
		t.Fatalf("page_list: %v", list)
	}
	out := map[int64]map[string]any{}
	for _, r := range raw {
		row := r.(map[string]any)
		out[pnum(row["page_id"])] = row
	}
	return out
}

// pageIDs is a row set's ids, sorted.
func pageIDs(rows map[int64]map[string]any) []int64 {
	ids := make([]int64, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

// TestTheChiefReadsAPageItsOwnersWorkerMade: the dispatched chief lists and
// reads a page a worker of the same owner made, told it is the worker's; it
// lists exactly its owner's pages (a ledger: the set fails growing or
// shrinking), never another owner's, and changes nothing of the worker's.
func TestTheChiefReadsAPageItsOwnersWorkerMade(t *testing.T) {
	f := newPageFixture(t)
	chief := f.newPageChief(t, f.owner, "")
	// CONTROL: the fixture's chief IS the acting chief, and the worker is not
	// (else every assertion below is about something else).
	octx := f.as(f.owner, authz.ViaAgent)
	if !f.srv.chiefActing(octx, chief) || f.srv.chiefActing(octx, f.agent) {
		t.Fatalf("CONTROL: chief %d acting=%v, worker acting=%v", chief.ID, f.srv.chiefActing(octx, chief), f.srv.chiefActing(octx, f.agent))
	}
	worker := f.create(t, f.agent, "Worker's findings", `[{"type":"markdown","text":"worker-canary"}]`)
	own := f.create(t, chief, "Chief's summary", `[{"type":"markdown","text":"chief-canary"}]`)
	theirs := f.create(t, f.otherAgent, "Another owner's page", `[{"type":"markdown","text":"other-canary"}]`)

	rows := pageRows(t, f.tool(t, chief, pageListTool, map[string]any{}))
	if got, want := pageIDs(rows), sortedIDs(worker, own); !slices.Equal(got, want) {
		t.Errorf("the chief's page_list: ids %v, want %v (the worker's %d, its own %d; never another owner's %d)", got, want, worker, own, theirs)
	}
	if r := rows[worker]; r["made_by"] != f.agent.Name || r["yours"] != false {
		t.Errorf("the worker's row: %v (want made_by %q, yours false)", r, f.agent.Name)
	}
	if r := rows[own]; r["made_by"] != chief.Name || r["yours"] != true {
		t.Errorf("the chief's own row: %v (want made_by %q, yours true)", r, chief.Name)
	}

	got := f.tool(t, chief, pageGetTool, map[string]any{"page_id": worker})
	if pnum(got["page_id"]) != worker || got["title"] != "Worker's findings" || got["made_by"] != f.agent.Name || got["yours"] != false || got["yours_note"] != wantNotYours {
		t.Fatalf("the chief's page_get of the worker's page: %v", got)
	}
	if got := f.tool(t, chief, pageGetTool, map[string]any{"page_id": own}); pnum(got["page_id"]) != own || got["yours"] != true || got["yours_note"] != nil {
		t.Fatalf("the chief's page_get of its own page: %v", got)
	}
	sid := strconv.FormatInt(theirs, 10)
	if got := f.tool(t, chief, pageGetTool, map[string]any{"page_id": theirs}); got["error"] != "no such page: "+sid {
		t.Fatalf("the chief read another owner's page: %v", got)
	}

	// Every write, and page_responses, stays on the chief's own pages.
	wid := strconv.FormatInt(worker, 10)
	for name, args := range map[string]map[string]any{
		pageUpdateTool:       {"page_id": worker, "blocks": json.RawMessage(`[{"type":"markdown","text":"hijack"}]`)},
		pageShareRequestTool: {"page_id": worker},
		pageResponsesTool:    {"page_id": worker},
		pageLinkRevokeTool:   {"page_id": worker, "link_id": 1},
	} {
		if got := f.tool(t, chief, name, args); got["error"] != "no such page: "+wid {
			t.Errorf("%s by the chief on the worker's page: %v", name, got)
		}
	}
	p, err := f.pages.Page(f.as(f.owner, authz.ViaSession), worker)
	if err != nil || p.CurrentVersion != 1 {
		t.Fatalf("the worker's page after the chief's writes: %+v %v", p, err)
	}
	if ls, _ := f.pages.Links(f.as(f.owner, authz.ViaSession), worker); len(ls) != 0 {
		t.Fatalf("the chief made a link on the worker's page: %+v", ls)
	}
	// Its own page it still changes.
	if got := f.tool(t, chief, pageUpdateTool, map[string]any{"page_id": own, "blocks": json.RawMessage(`[{"type":"markdown","text":"v2"}]`)}); pnum(got["version"]) != 2 {
		t.Fatalf("the chief's update of its own page: %v", got)
	}
}

// TestOnlyTheChiefReadsWiderThanItsOwnPages: with a chief present, another
// agent of the same owner, a mirrored session, and the other owner's chief
// keep exactly what they had: their own pages.
func TestOnlyTheChiefReadsWiderThanItsOwnPages(t *testing.T) {
	f := newPageFixture(t)
	f.newPageChief(t, f.owner, "")
	otherChief := f.newPageChief(t, f.other, "")
	worker := f.create(t, f.agent, "Worker's findings", `[{"type":"markdown","text":"worker-canary"}]`)
	mine := f.create(t, f.agent2, "Second agent's page", `[{"type":"markdown","text":"second-canary"}]`)
	wid := strconv.FormatInt(worker, 10)

	if got := f.tool(t, f.agent2, pageGetTool, map[string]any{"page_id": worker}); got["error"] != "no such page: "+wid {
		t.Errorf("another agent of the owner read the worker's page: %v", got)
	}
	rows := pageRows(t, f.tool(t, f.agent2, pageListTool, map[string]any{}))
	if got := pageIDs(rows); !slices.Equal(got, []int64{mine}) {
		t.Errorf("another agent's page_list: %v, want [%d]", got, mine)
	}
	if _, ok := rows[mine]["made_by"]; ok {
		t.Errorf("a non-chief's row carries made_by: %v", rows[mine])
	}
	if got := f.tool(t, f.agent2, pageGetTool, map[string]any{"page_id": mine}); got["made_by"] != nil || got["yours"] != nil {
		t.Errorf("a non-chief's page_get carries the chief's fields: %v", got)
	}

	ws := mirrorCaller("workstation", "0d1e2f3a-aaaa-4bbb-8ccc-000000000011")
	mctx := f.as(f.owner, authz.ViaMirrorHost)
	if got := f.toolAs(t, mctx, ws, pageGetTool, map[string]any{"page_id": worker}); got["error"] != "no such page: "+wid {
		t.Errorf("a mirrored session read an agent's page: %v", got)
	}
	if rows := pageRows(t, f.toolAs(t, mctx, ws, pageListTool, map[string]any{})); len(rows) != 0 {
		t.Errorf("a mirrored session lists agents' pages: %v", pageIDs(rows))
	}

	// The other owner's chief is a chief, but of another owner: row-level
	// security keeps it out.
	if got := f.tool(t, otherChief, pageGetTool, map[string]any{"page_id": worker}); got["error"] != "no such page: "+wid {
		t.Errorf("another owner's chief read the page: %v", got)
	}
	if rows := pageRows(t, f.tool(t, otherChief, pageListTool, map[string]any{})); len(rows) != 0 {
		t.Errorf("another owner's chief lists the owner's pages: %v", pageIDs(rows))
	}
}

// TestTheHostChiefReadsItsOwnersPages: the chief running in its window on the
// owner's chosen machine (hostChiefCaller) reads the worker's page too; another
// session on the same machine does not.
func TestTheHostChiefReadsItsOwnersPages(t *testing.T) {
	const host, window, session = "workstation", "@41", "0d1e2f3a-aaaa-4bbb-8ccc-000000000021"
	f := newPageFixture(t)
	hosts := chiefpref.NewMemHost()
	f.srv.ext.ChiefHost, f.srv.ext.ChiefPrefs, f.srv.ext.Mirror = hosts, &memChiefPrefs{}, newHostOfficerMirror()
	f.newPageChief(t, f.owner, host)
	h, err := hosts.BeginChiefSpawn(context.Background(), f.owner, host, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := hosts.RecordChiefSpawnWindow(context.Background(), f.owner, h.SpawnID, host, window, session); !ok || err != nil {
		t.Fatalf("record the chief's window: %v %v", ok, err)
	}
	worker := f.create(t, f.agent, "Worker's findings", `[{"type":"markdown","text":"worker-canary"}]`)
	wid := strconv.FormatInt(worker, 10)
	mctx := f.as(f.owner, authz.ViaMirrorHost)
	chief := toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: session, Label: "chief on " + host}, mirrorWindow: window}
	// CONTROL: the caller resolves to the host chief.
	if _, ok := f.srv.hostChiefCaller(mctx, host, chief); !ok {
		t.Fatal("CONTROL: the fixture's window is not the host chief")
	}

	rows := pageRows(t, f.toolAs(t, mctx, chief, pageListTool, map[string]any{}))
	if got := pageIDs(rows); !slices.Equal(got, []int64{worker}) || rows[worker]["made_by"] != f.agent.Name || rows[worker]["yours"] != false {
		t.Fatalf("the host chief's page_list: %v", rows)
	}
	if got := f.toolAs(t, mctx, chief, pageGetTool, map[string]any{"page_id": worker}); pnum(got["page_id"]) != worker || got["yours"] != false {
		t.Fatalf("the host chief's page_get: %v", got)
	}
	if got := f.toolAs(t, mctx, chief, pageUpdateTool, map[string]any{"page_id": worker, "blocks": json.RawMessage(`[{"type":"markdown","text":"hijack"}]`)}); got["error"] != "no such page: "+wid {
		t.Fatalf("the host chief updated the worker's page: %v", got)
	}

	// Another session on the same machine, in another window: creator scope.
	other := toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: "0d1e2f3a-aaaa-4bbb-8ccc-000000000022", Label: "build on " + host}, mirrorWindow: "@57"}
	if got := f.toolAs(t, mctx, other, pageGetTool, map[string]any{"page_id": worker}); got["error"] != "no such page: "+wid {
		t.Errorf("another session on the chief's machine read the worker's page: %v", got)
	}
}

// TestAChiefTurnedOffReadsOnlyItsOwnPages: with its owner's chief switch off,
// the chief row keeps only its creator scope (chiefActing, as every chief-only
// tool).
func TestAChiefTurnedOffReadsOnlyItsOwnPages(t *testing.T) {
	f := newPageFixture(t)
	chief := f.newPageChief(t, f.owner, "")
	f.srv.ext.ChiefPrefs = &memChiefPrefs{choice: map[int64]bool{f.owner: false}}
	octx := f.as(f.owner, authz.ViaAgent)
	// CONTROL: still the chief, but not acting.
	if !f.srv.isChiefAgent(octx, chief) || f.srv.chiefActing(octx, chief) {
		t.Fatalf("CONTROL: chief=%v acting=%v", f.srv.isChiefAgent(octx, chief), f.srv.chiefActing(octx, chief))
	}
	worker := f.create(t, f.agent, "Worker's findings", `[{"type":"markdown","text":"worker-canary"}]`)
	own := f.create(t, chief, "Chief's summary", `[{"type":"markdown","text":"chief-canary"}]`)
	if got := pageIDs(pageRows(t, f.tool(t, chief, pageListTool, map[string]any{}))); !slices.Equal(got, []int64{own}) {
		t.Errorf("a chief turned off lists %v, want [%d]", got, own)
	}
	if got := f.tool(t, chief, pageGetTool, map[string]any{"page_id": worker}); got["error"] != "no such page: "+strconv.FormatInt(worker, 10) {
		t.Errorf("a chief turned off read the worker's page: %v", got)
	}
}

// dressAssetBytes is the size dressTeamPage's asset records.
const dressAssetBytes = 37

// dressTeamPage gives team A's page id a live link, one response and one
// asset, as the team.
func (f *teamPageFixture) dressTeamPage(t *testing.T, id int64) {
	t.Helper()
	team := f.asTeam(f.teamA)
	p, err := f.pages.Page(team, id)
	if err != nil {
		t.Fatal(err)
	}
	l, err := f.pages.CreateLink(team, id, pages.LinkLive, "you", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pages.AddResponse(team, l, p.CurrentVersion, "q1", pages.KindSubmit, []byte(`{"value":"Tuesday"}`), ""); err != nil {
		t.Fatal(err)
	}
	pid, err := uploads.NewPublicID()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pages.AddAsset(team, p.Creator, id, pages.Asset{PublicID: pid, Filename: "chart.png", ContentType: "image/png", Size: dressAssetBytes}); err != nil {
		t.Fatal(err)
	}
}

// doorAs is ctx as the agent door builds it for uid: principalFor, the real
// resolution, so the principal carries uid's team memberships exactly as a
// live call's does (the fixtures' f.as carries none, which would make a team
// read vacuous).
func doorAs(s *Server, uid int64, via authz.Via) context.Context {
	return authz.WithPrincipal(context.Background(), s.principalFor(context.Background(), uid, via))
}

// TestTheChiefReadsItsOwnersTeamsPages: the chief of a person who belongs to
// team A lists and reads a page team A's agent made, as read-only; it never
// reaches a page of team B, which its owner is not in; and a non-chief agent
// of the same person, whose principal carries the same memberships, reads
// neither team page.
func TestTheChiefReadsItsOwnersTeamsPages(t *testing.T) {
	f := newTeamPageFixture(t)
	chief := f.newPageChief(t, f.creator, "")
	worker := f.newAgent(t, f.creator, "tcw-"+lettersSuffix())
	ctx := doorAs(f.srv, f.creator, authz.ViaAgent)
	// CONTROLS: the door's principal carries team A and not team B, the chief
	// is acting, and the worker is not the chief.
	p := authz.MustFrom(ctx)
	if _, in := p.Teams.RoleIn(f.teamA); !in {
		t.Fatalf("CONTROL: the creator's principal carries no team A membership: %q", p.Teams)
	}
	if _, in := p.Teams.RoleIn(f.teamB); in {
		t.Fatalf("CONTROL: the creator's principal carries team B: %q", p.Teams)
	}
	if !f.srv.chiefActing(ctx, chief) || f.srv.chiefActing(ctx, worker) {
		t.Fatal("CONTROL: the chief is not acting, or the worker is")
	}
	teamA := f.teamPage(t, "Team plan")
	// Team A's page holds a link, a response and an asset, so page_get's reads
	// of each are seen to carry the team scope too.
	f.dressTeamPage(t, teamA)
	bAgent, err := agents.NewPG(f.pool).Create(f.asTeam(f.teamB), agents.Agent{Name: "tcb-" + lettersSuffix(), Namespace: "devpod-tcb-" + lettersSuffix(),
		Status: agents.StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	out := f.toolAs(t, f.asTeam(f.teamB), callerOfAgent(bAgent), pageCreateTool, map[string]any{"title": "Other team", "blocks": json.RawMessage(`[{"type":"markdown","text":"b-canary"}]`)})
	teamB := pnum(out["page_id"])
	if teamB <= 0 {
		t.Fatalf("team B's page_create: %v", out)
	}
	own := f.toolAs(t, ctx, callerOfAgent(chief), pageCreateTool, map[string]any{"title": "Chief's own", "blocks": json.RawMessage(`[{"type":"markdown","text":"c"}]`)})
	ownID := pnum(own["page_id"])

	rows := pageRows(t, f.toolAs(t, ctx, callerOfAgent(chief), pageListTool, map[string]any{}))
	if got, want := pageIDs(rows), sortedIDs(teamA, ownID); !slices.Equal(got, want) {
		t.Errorf("the chief's page_list: %v, want %v (team A's %d and its own %d; never team B's %d)", got, want, teamA, ownID, teamB)
	}
	if r := rows[teamA]; r["made_by"] != f.teamAgent.Name || r["yours"] != false {
		t.Errorf("team A's row: %v (want made_by %q, yours false)", r, f.teamAgent.Name)
	}
	got := f.toolAs(t, ctx, callerOfAgent(chief), pageGetTool, map[string]any{"page_id": teamA})
	if pnum(got["page_id"]) != teamA || got["title"] != "Team plan v2" || got["yours"] != false || pnum(got["versions_total"]) != 2 {
		t.Errorf("the chief's page_get of team A's page: %v", got)
	}
	if ls, _ := got["links"].([]any); len(ls) != 1 || pnum(got["responses"]) != 1 || pnum(got["asset_bytes"]) != dressAssetBytes {
		t.Errorf("the chief's page_get of team A's page: links %v, responses %v, asset_bytes %v (want 1, 1, %d)", got["links"], got["responses"], got["asset_bytes"], dressAssetBytes)
	}
	bid := strconv.FormatInt(teamB, 10)
	if got := f.toolAs(t, ctx, callerOfAgent(chief), pageGetTool, map[string]any{"page_id": teamB}); got["error"] != "no such page: "+bid {
		t.Errorf("the chief read team B's page: %v", got)
	}

	// Writes on the team page stay refused.
	aid := strconv.FormatInt(teamA, 10)
	for name, args := range map[string]map[string]any{
		pageUpdateTool:       {"page_id": teamA, "blocks": json.RawMessage(`[{"type":"markdown","text":"hijack"}]`)},
		pageShareRequestTool: {"page_id": teamA},
		pageResponsesTool:    {"page_id": teamA},
		pageLinkRevokeTool:   {"page_id": teamA, "link_id": 1},
	} {
		if got := f.toolAs(t, ctx, callerOfAgent(chief), name, args); got["error"] != "no such page: "+aid {
			t.Errorf("%s by the chief on team A's page: %v", name, got)
		}
	}
	if pg, err := f.pages.Page(f.asTeam(f.teamA), teamA); err != nil || pg.CurrentVersion != 2 {
		t.Errorf("team A's page after the chief's writes: %+v %v", pg, err)
	}

	// A non-chief agent of the same person: no team page.
	if rows := pageRows(t, f.toolAs(t, ctx, callerOfAgent(worker), pageListTool, map[string]any{})); len(rows) != 0 {
		t.Errorf("a non-chief agent lists %v", pageIDs(rows))
	}
	for _, id := range []int64{teamA, teamB} {
		if got := f.toolAs(t, ctx, callerOfAgent(worker), pageGetTool, map[string]any{"page_id": id}); got["error"] != "no such page: "+strconv.FormatInt(id, 10) {
			t.Errorf("a non-chief agent read team page %d: %v", id, got)
		}
	}
}

// TestTheHostChiefReadsATeamPageAsNotItsOwn: the host chief's window, on the
// mirror door, reads team A's pages — and a team page made from a machine of
// the SAME NAME as the chief's (a creator clause names a host by its name
// alone) is still not its own: yours false, with the note, in page_get and
// page_list, and its writes refused.
func TestTheHostChiefReadsATeamPageAsNotItsOwn(t *testing.T) {
	const host, window, session = "workstation", "@41", "0d1e2f3a-aaaa-4bbb-8ccc-000000000031"
	f := newTeamPageFixture(t)
	hosts := chiefpref.NewMemHost()
	f.srv.ext.ChiefHost, f.srv.ext.ChiefPrefs, f.srv.ext.Mirror = hosts, &memChiefPrefs{}, newHostOfficerMirror()
	f.newPageChief(t, f.creator, host)
	h, err := hosts.BeginChiefSpawn(context.Background(), f.creator, host, "claude")
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := hosts.RecordChiefSpawnWindow(context.Background(), f.creator, h.SpawnID, host, window, session); !ok || err != nil {
		t.Fatalf("record the chief's window: %v %v", ok, err)
	}
	ctx := doorAs(f.srv, f.creator, authz.ViaMirrorHost)
	chief := toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: session, Label: "chief on " + host}, mirrorWindow: window}
	// CONTROL: the caller is the host chief, and the door's principal carries
	// team A.
	if _, ok := f.srv.hostChiefCaller(ctx, host, chief); !ok {
		t.Fatal("CONTROL: the fixture's window is not the host chief")
	}
	if _, in := authz.MustFrom(ctx).Teams.RoleIn(f.teamA); !in {
		t.Fatal("CONTROL: the creator's principal carries no team A membership")
	}
	agentMade := f.teamPage(t, "Team plan")
	b, n, err := pages.Parse([]byte(`[{"type":"markdown","text":"same-host-canary"}]`))
	if err != nil {
		t.Fatal(err)
	}
	hp, _, err := f.pages.Create(f.asTeam(f.teamA), pages.Creator{MirrorHost: host, Label: "build on " + host}, "Same machine name", b, n)
	if err != nil {
		t.Fatal(err)
	}
	hostMade := hp.ID

	rows := pageRows(t, f.toolAs(t, ctx, chief, pageListTool, map[string]any{}))
	if got, want := pageIDs(rows), sortedIDs(agentMade, hostMade); !slices.Equal(got, want) {
		t.Errorf("the host chief's page_list: %v, want %v", got, want)
	}
	for _, id := range []int64{agentMade, hostMade} {
		if r := rows[id]; r["yours"] != false {
			t.Errorf("page_list row %d: %v (want yours false)", id, r)
		}
	}
	got := f.toolAs(t, ctx, chief, pageGetTool, map[string]any{"page_id": hostMade})
	if pnum(got["page_id"]) != hostMade || got["made_by"] != "build on "+host || got["yours"] != false || got["yours_note"] != wantNotYours {
		t.Errorf("the host chief's page_get of the same-named machine's team page: %v", got)
	}
	if got := f.toolAs(t, ctx, chief, pageGetTool, map[string]any{"page_id": agentMade}); pnum(got["page_id"]) != agentMade || got["yours"] != false {
		t.Errorf("the host chief's page_get of team A's agent's page: %v", got)
	}
	hid := strconv.FormatInt(hostMade, 10)
	if got := f.toolAs(t, ctx, chief, pageUpdateTool, map[string]any{"page_id": hostMade, "blocks": json.RawMessage(`[{"type":"markdown","text":"hijack"}]`)}); got["error"] != "no such page: "+hid {
		t.Errorf("the host chief updated the team page: %v", got)
	}
}

// TestOnlyTheChiefIsToldItReadsWider: on the agent door, page_get's and
// page_list's descriptions carry the chief sentence for the acting chief and
// for no other agent; the mirror door, which lists every session of a host
// alike, carries it conditionally. Pinned whole.
func TestOnlyTheChiefIsToldItReadsWider(t *testing.T) {
	const core = "this reads every page your owner can read, whoever made it: their own (made by them, their agents, officers or sessions) " +
		"and their teams', each with made_by (who made it) and yours (whether you did); you can still change, share and read responses only on yours."
	f := newPageFixture(t)
	chief := f.newPageChief(t, f.owner, "")
	ctx := f.as(f.owner, authz.ViaAgent)
	descs := func(defs []agents.ToolDef) map[string]string {
		out := map[string]string{}
		for _, d := range defs {
			if d.Name == pageGetTool || d.Name == pageListTool {
				out[d.Name] = d.Description
			}
		}
		return out
	}
	base := descs(pageToolDefs())
	if len(base) != 2 {
		t.Fatalf("CONTROL: the page tools hold %d of page_get and page_list", len(base))
	}
	for _, name := range []string{pageGetTool, pageListTool} {
		if strings.Contains(base[name], "chief") {
			t.Errorf("the agent door's base %s names the chief: %q", name, base[name])
		}
	}
	for door, list := range map[string][]agents.ToolDef{"gateway": f.srv.AgentToolDefsFor(ctx, chief), "mcp": f.srv.MCPToolDefsFor(ctx, chief)} {
		got := descs(list)
		for _, name := range []string{pageGetTool, pageListTool} {
			if got[name] != base[name]+" As your owner's chief, "+core {
				t.Errorf("the chief's %s %s: %q", door, name, got[name])
			}
		}
	}
	for door, list := range map[string][]agents.ToolDef{"gateway": f.srv.AgentToolDefsFor(ctx, f.agent), "mcp": f.srv.MCPToolDefsFor(ctx, f.agent)} {
		got := descs(list)
		for _, name := range []string{pageGetTool, pageListTool} {
			if got[name] != base[name] {
				t.Errorf("a worker's %s %s: %q", door, name, got[name])
			}
		}
	}
	mirror := descs(mirrorPageToolDefs())
	for _, name := range []string{pageGetTool, pageListTool} {
		if mirror[name] != base[name]+" If you are your owner's chief, "+core {
			t.Errorf("the mirror door's %s: %q", name, mirror[name])
		}
	}
}
