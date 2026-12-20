package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/users"
)

// AN OFFICER'S OWN PAGE (officer_page.go, migration 0203): officer_page_publish
// through the real officer doors — a pod instance's agent door and a host
// instance's mirror door — on real Postgres, and the officer screen's embed.

// officerPageWorld is newOutboundWorldWith with the pages store, and every
// officer page wiped before and after.
func officerPageWorld(t *testing.T, fx outboundFixture) *outboundWorld {
	t.Helper()
	dsn := dbtest.DSN(t)
	wipe := func() { dbtest.OwnerExec(t, dsn, `DELETE FROM pages WHERE officer_id IS NOT NULL OR title LIKE 'officer-page-fixture%'`) }
	wipe()
	t.Cleanup(wipe)
	fx.pages = true
	return newOutboundWorldWith(t, false, fx)
}

// publishArgs is officer_page_publish's arguments: title and one markdown
// block saying text.
func publishArgs(title, text string) string {
	b, _ := json.Marshal(map[string]any{"title": title, "blocks": []map[string]any{{"type": "markdown", "text": text}}})
	return string(b)
}

// publishResult is officer_page_publish's answer.
type publishResult struct {
	PageID  int64 `json:"page_id"`
	Version int   `json:"version"`
	Created bool  `json:"created"`
}

// publishAs runs officer_page_publish as agent a (a pod instance's agent door)
// and reads its answer; it fails the test on a refusal.
func (w *outboundWorld) publishAs(a agents.Agent, title, text string) publishResult {
	w.t.Helper()
	out := w.srv.dispatchAgentTool(w.ctx, a, officers.ToolPagePublish, publishArgs(title, text))
	var r publishResult
	if isToolErr(out) || json.Unmarshal([]byte(out), &r) != nil || r.PageID <= 0 {
		w.t.Fatalf("%s as %s: %s", officers.ToolPagePublish, a.Name, out)
	}
	return r
}

// officerPageRow is the page row officer's page is, read as the system:
// its id, owner, current version, creating agent, rolling flag and version
// count. ok false: none.
type officerPageRow struct {
	id, owner, agent int64
	current, held    int
	rolling          bool
}

func (w *outboundWorld) officerPageRowOf(officer string) (officerPageRow, bool) {
	w.t.Helper()
	var r officerPageRow
	err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT p.id, p.owner_id, p.agent_id, p.current_version, p.rolling_versions,
		(SELECT count(*) FROM page_versions v WHERE v.page_id = p.id) FROM pages p WHERE p.officer_id = $1`, officer).
		Scan(&r.id, &r.owner, &r.agent, &r.current, &r.rolling, &r.held)
	if err != nil {
		return officerPageRow{}, false
	}
	return r, true
}

// currentText is the markdown text of page id's current version.
func (w *outboundWorld) currentText(id int64) string {
	w.t.Helper()
	var blocks string
	if err := w.f.pool.QueryRow(authz.System(context.Background()), `SELECT v.blocks::text FROM page_versions v JOIN pages p ON p.id = v.page_id
		WHERE p.id = $1 AND v.version = p.current_version`, id).Scan(&blocks); err != nil {
		w.t.Fatal(err)
	}
	return blocks
}

// TestAnOfficersFirstPublishMakesItsPageAndTheNextAddsAVersion (a): the
// first officer_page_publish makes the officer's page (version 1, rolling,
// keyed to the officer, owned by its owner); the second adds version 2 to the
// SAME page, which then shows the second text.
func TestAnOfficersFirstPublishMakesItsPageAndTheNextAddsAVersion(t *testing.T) {
	w := officerPageWorld(t, outboundFixture{})
	if _, ok := w.officerPageRowOf(builtinOfficerID); ok {
		t.Fatal("fixture: the officer has a page before it published one")
	}
	first := w.publishAs(w.agent, "Weekly dashboard", "first run")
	if !first.Created || first.Version != 1 {
		t.Fatalf("the first publish: %+v; want created, version 1", first)
	}
	second := w.publishAs(w.agent, "Weekly dashboard", "second run")
	if second.Created || second.Version != 2 || second.PageID != first.PageID {
		t.Fatalf("the second publish: %+v; want version 2 of page %d, not created", second, first.PageID)
	}
	row, ok := w.officerPageRowOf(builtinOfficerID)
	if !ok || row.id != first.PageID || row.owner != 1 || row.current != 2 || row.held != 2 || !row.rolling {
		t.Fatalf("the officer's page row: %+v (found %v); want page %d of user 1 at version 2 of 2, rolling", row, ok, first.PageID)
	}
	if got := w.currentText(row.id); !strings.Contains(got, "second run") {
		t.Fatalf("the page's current version holds %s; want the second run's text", got)
	}
	// A refused input publishes nothing.
	if out := w.srv.dispatchAgentTool(w.ctx, w.agent, officers.ToolPagePublish, `{"title":"x"}`); !isToolErr(out) || !strings.Contains(out, "blocks is required") {
		t.Fatalf("a publish with no blocks: %s", out)
	}
	if row, _ := w.officerPageRowOf(builtinOfficerID); row.current != 2 {
		t.Fatalf("a refused publish moved the page to version %d", row.current)
	}
}

// TestAReplacementInstancePublishesToTheSameOfficerPage (b): the page is the
// OFFICER's, not the instance's. Another instance of the same officer (a
// second agent row), and the first instance started again on a NEW agent row
// after its old row is gone (a restart, a replacement), each add a version to
// the one page; the page's creator follows the newest publisher.
func TestAReplacementInstancePublishesToTheSameOfficerPage(t *testing.T) {
	w := officerPageWorld(t, outboundFixture{officerExtra: `,"max_instances":2`})
	first := w.publishAs(w.agent, "Dashboard", "from instance one")
	two := startPoolInstance(t, w.f, w.srv, builtinOfficerID, "", 2, "fixture-officer-page-two")
	if two.ID == w.agent.ID {
		t.Fatal("fixture: instance two is instance one's row")
	}
	got := w.publishAs(two, "Dashboard", "from instance two")
	if got.PageID != first.PageID || got.Version != 2 || got.Created {
		t.Fatalf("instance two's publish: %+v; want version 2 of page %d", got, first.PageID)
	}
	if row, _ := w.officerPageRowOf(builtinOfficerID); row.agent != two.ID {
		t.Fatalf("the page's creator is agent %d after instance two published; want %d", row.agent, two.ID)
	}
	// Instance one replaced: its row deleted, the instance started again on
	// a new row.
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `DELETE FROM agents WHERE id = $1`, w.agent.ID); err != nil {
		t.Fatal(err)
	}
	again := startPoolInstance(t, w.f, w.srv, builtinOfficerID, "", 1, "fixture-officer-page-again")
	if again.ID == w.agent.ID {
		t.Fatal("fixture: the restarted instance kept its old row id")
	}
	got = w.publishAs(again, "Dashboard", "from the replacement")
	if got.PageID != first.PageID || got.Version != 3 || got.Created {
		t.Fatalf("the replacement instance's publish: %+v; want version 3 of page %d", got, first.PageID)
	}
	var n int
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT count(*) FROM pages WHERE officer_id = $1`, builtinOfficerID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("the officer has %d pages (%v); want exactly one", n, err)
	}
}

// TestAnotherOfficerAndANonOfficerCannotTouchAnOfficersPage (c): a second
// officer of the same owner publishes to ITS OWN page, never the first's; it
// cannot name the first officer; an agent that is no officer's instance is
// refused the tool, and its page_update of the officer's page finds no such
// page. The first officer's page is unchanged throughout.
func TestAnotherOfficerAndANonOfficerCannotTouchAnOfficersPage(t *testing.T) {
	const second = "marketing:second"
	w := officerPageWorld(t, outboundFixture{moreOfficers: func(*testing.T, *connFixture) string {
		return `,{"id":"` + second + `","backend":"builtin"}`
	}})
	t.Cleanup(func() {
		_, _ = w.f.pool.Exec(authz.System(context.Background()), `DELETE FROM agents WHERE name LIKE 'officer-marketing-second%' OR name = 'officer-page-plain'`)
	})
	mine := w.publishAs(w.agent, "First's dashboard", "the first officer's")
	other := startPoolInstance(t, w.f, w.srv, second, "", 1, "fixture-officer-page-second")
	theirs := w.publishAs(other, "Second's dashboard", "the second officer's")
	if theirs.PageID == mine.PageID || !theirs.Created || theirs.Version != 1 {
		t.Fatalf("the second officer's publish: %+v; want its own new page, not page %d", theirs, mine.PageID)
	}
	named := `{"officer":"` + builtinOfficerID + `","title":"x","blocks":[{"type":"markdown","text":"overwrite"}]}`
	if out := w.srv.dispatchAgentTool(w.ctx, other, officers.ToolPagePublish, named); !isToolErr(out) || !strings.Contains(out, "cannot name another officer") {
		t.Fatalf("the second officer naming the first: %s", out)
	}
	// An agent of the same owner that is no officer's instance.
	plain, err := agents.NewPG(w.f.pool).Create(authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}),
		agents.Agent{Name: "officer-page-plain", Namespace: "devpod-officer-page-plain", Status: agents.StatusRunning})
	if err != nil {
		t.Fatal(err)
	}
	if out := w.srv.dispatchAgentTool(w.ctx, plain, officers.ToolPagePublish, publishArgs("x", "overwrite")); !isToolErr(out) || !strings.Contains(out, "officer instances only") {
		t.Fatalf("a non-officer agent's officer_page_publish: %s", out)
	}
	update := `{"page_id":` + strconv.FormatInt(mine.PageID, 10) + `,"blocks":[{"type":"markdown","text":"overwrite"}]}`
	if out := w.srv.dispatchAgentTool(w.ctx, plain, pageUpdateTool, update); !isToolErr(out) || !strings.Contains(out, "no such page") {
		t.Fatalf("a non-officer agent's page_update of the officer's page: %s", out)
	}
	row, ok := w.officerPageRowOf(builtinOfficerID)
	if !ok || row.id != mine.PageID || row.current != 1 || row.held != 1 || row.agent != w.agent.ID {
		t.Fatalf("the first officer's page after the others: %+v; want page %d at version 1 by agent %d", row, mine.PageID, w.agent.ID)
	}
	if got := w.currentText(mine.PageID); !strings.Contains(got, "the first officer's") || strings.Contains(got, "overwrite") {
		t.Fatalf("the first officer's page now holds %s", got)
	}
}

// TestAHostOfficerInstanceIsLetThroughToPublishItsPage (d): the mirror door
// admits officer_page_publish for a host officer's instance (hostInstanceTool)
// and the instance publishes its officer's page through it, as the officer's
// owner; a session on the same host that is not the instance is refused.
func TestAHostOfficerInstanceIsLetThroughToPublishItsPage(t *testing.T) {
	if !hostInstanceTool("officer_page_publish") {
		t.Fatal("hostInstanceTool refuses officer_page_publish")
	}
	w := officerPageWorld(t, outboundFixture{onHost: true})
	out := w.call(officers.ToolPagePublish, publishArgs("Host dashboard", "from the host"))
	var r publishResult
	if isToolErr(out) || json.Unmarshal([]byte(out), &r) != nil || !r.Created {
		t.Fatalf("the host instance's officer_page_publish: %s", out)
	}
	row, ok := w.officerPageRowOf(builtinOfficerID)
	if !ok || row.id != r.PageID || row.owner != 1 || row.agent != w.agent.ID {
		t.Fatalf("the host officer's page: %+v (found %v); want page %d of user 1 by its instance %d", row, ok, r.PageID, w.agent.ID)
	}
	if out := w.call(officers.ToolPagePublish, publishArgs("Host dashboard", "again")); isToolErr(out) || !strings.Contains(out, `"version":2`) {
		t.Fatalf("the host instance's second publish: %s", out)
	}
	stranger := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: "not-the-instance"}, mirrorWindow: "@99"}
	out, routed := w.srv.hostOfficerMirrorTool(w.mirrorCtx(), hostOffHost, stranger, officers.ToolPagePublish, publishArgs("x", "overwrite"))
	if !routed || !isToolErr(out) {
		t.Fatalf("another session on the host: routed %v, %s; want a refusal", routed, out)
	}
	if row, _ := w.officerPageRowOf(builtinOfficerID); row.current != 2 {
		t.Fatalf("after the stranger's call the page is at version %d; want 2", row.current)
	}
}

// TestAnOfficersPagePublishPushesNothing (e): neither the first publish nor a
// new version pushes anything. CONTROL: the same page as any other agent's
// publish pushes "Page ready" to the same device, so the instrument sees a
// push when there is one.
func TestAnOfficersPagePublishPushesNothing(t *testing.T) {
	w := officerPageWorld(t, outboundFixture{pushes: true})
	pageTagged := func() []push.Payload {
		w.srv.WaitForPushes()
		var out []push.Payload
		for _, p := range w.pusher.to(retryEP) {
			if strings.HasPrefix(p.Tag, "page-") {
				out = append(out, p)
			}
		}
		return out
	}
	r := w.publishAs(w.agent, "Quiet dashboard", "first")
	w.publishAs(w.agent, "Quiet dashboard", "second")
	if got := pageTagged(); len(got) != 0 {
		t.Fatalf("an officer's page publish pushed %+v; want nothing", got)
	}
	p, err := w.srv.ext.Pages.Page(w.srv.officerPrincipal(w.ctx, 1), r.PageID)
	if err != nil {
		t.Fatal(err)
	}
	w.srv.pagePublished(p, false)
	if got := pageTagged(); len(got) != 1 || !strings.HasPrefix(got[0].Title, "Page ready") {
		t.Fatalf("control: a non-officer publish pushed %+v; want one \"Page ready\"", got)
	}
}

// officerSection is the officer screen's "Its page" section, "" for none.
func officerSection(page string) string {
	i := strings.Index(page, `id="officer-page"`)
	if i < 0 {
		return ""
	}
	rest := page[i:]
	if j := strings.Index(rest, "</section>"); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestTheOfficerScreenEmbedsItsPage (f): with no page, the screen draws no
// "Its page" section; once the officer publishes, the Overview draws it right
// after the Budget card and Needs you and above How it runs and its instances —
// titled by the page's own title, saying when it was updated, with an Open
// button to the page's own view and the newest version framed (the owner
// view, embedded) in the session panel's sandbox.
//
// 🔴 RED at origin/main: the section came after How it runs, headed "Its
// page" with no title of its own.
func TestTheOfficerScreenEmbedsItsPage(t *testing.T) {
	w := officerPageWorld(t, outboundFixture{})
	if s := officerSection(w.officerPage()); s != "" {
		t.Fatalf("an officer with no page draws: %s", s)
	}
	r := w.publishAs(w.agent, "Screen dashboard", "on the screen")
	page := w.officerPage()
	sec := officerSection(page)
	id := strconv.FormatInt(r.PageID, 10)
	for _, want := range []string{
		`data-officer-page="` + id + `"`,
		`data-officer-page-title>Screen dashboard</h2>`,
		`data-officer-page-updated>Updated `,
		`<iframe src="/pages/` + id + `/view?embed=1" sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"`,
		`<a href="/pages/` + id + `/view" `,
		`id="officer-page-open">Open</a>`,
		// the frame, sized by a ui constant Tailwind sees (a utility written
		// here in internal/api was never emitted: a 150px frame)
		`class="block h-[75dvh] min-h-[480px] w-full rounded-lg border border-line bg-bg" data-officer-page-frame></iframe>`,
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("the officer's page section lacks %q:\n%s", want, sec)
		}
	}
	if ins, its := strings.Index(page, `id="`+officerCharterID+`"`), strings.Index(page, `id="officer-page"`); ins < 0 || its < ins {
		t.Errorf("the page section (at %d) is not after the Instructions (at %d)", its, ins)
	}
	its := strings.Index(page, `id="officer-page"`)
	budget := strings.Index(page, `id="officer-budget"`)
	if budget < 0 || budget > its {
		t.Errorf("the Budget card (at %d) is not above the officer's page (at %d)", budget, its)
	}
	for _, next := range []string{`id="officer-schedules"`, `id="officer-instances"`} {
		at := strings.Index(page, next)
		if at < 0 {
			t.Errorf("control: no %s to order against", next)
		} else if at < its {
			t.Errorf("%s (at %d) is drawn above the officer's page (at %d)", next, at, its)
		}
	}
	// The frame's address serves the page to the owner, embedded.
	rec := w.do("GET", "/pages/"+id+"/view?embed=1", "", func(r *http.Request) {
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("Sec-Fetch-Dest", "iframe")
		r.Header.Set("Sec-Fetch-Mode", "navigate")
	})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Screen dashboard") {
		t.Fatalf("the embedded view: %d %.300s", rec.Code, rec.Body.String())
	}
}

// TestATeamMemberSeesATeamOfficersPage (g): a TEAM officer's page is the
// team's; a viewer member of the team sees it on the officer's screen and
// the frame's address serves it to them. CONTROL: before they join, the same
// address is their 404.
func TestATeamMemberSeesATeamOfficersPage(t *testing.T) {
	const teamOfficer = "marketing:team"
	var team int64
	w := officerPageWorld(t, outboundFixture{moreOfficers: func(t *testing.T, f *connFixture) string {
		team = newTeam(t, f.pool, 1)
		return `,{"id":"` + teamOfficer + `","backend":"builtin","owner":` + strconv.FormatInt(team, 10) + `}`
	}})
	// Before newTeam's own cleanup (LIFO), which deletes the team's users row.
	t.Cleanup(func() { dbtest.OwnerExec(t, dbtest.DSN(t), `DELETE FROM pages WHERE owner_id = `+strconv.FormatInt(team, 10)) })
	inst := startPoolInstance(t, w.f, w.srv, teamOfficer, "", 1, "fixture-officer-page-team")
	r := w.publishAs(inst, "Team dashboard", "for the team")
	if row, ok := w.officerPageRowOf(teamOfficer); !ok || row.owner != team {
		t.Fatalf("the team officer's page: %+v (found %v); want the team's (%d)", row, ok, team)
	}
	id := strconv.FormatInt(r.PageID, 10)
	view := func() int {
		rec := w.do("GET", "/pages/"+id+"/view?embed=1", "", func(r *http.Request) {
			r.Header.Set("Cookie", sessionCookieFor(w.srv))
			r.Header.Set("Sec-Fetch-Dest", "iframe")
			r.Header.Set("Sec-Fetch-Mode", "navigate")
		})
		if rec.Code == http.StatusOK && !strings.Contains(rec.Body.String(), "Team dashboard") {
			w.t.Fatalf("the embedded view answered 200 without the page: %.300s", rec.Body.String())
		}
		return rec.Code
	}
	w.srv.sessionUserOverride = func(*http.Request) int64 { return w.other }
	t.Cleanup(func() { w.srv.sessionUserOverride = nil })
	if code := view(); code != http.StatusNotFound {
		t.Fatalf("control: a person outside the team opens the team officer's page: %d; want 404", code)
	}
	sys := authz.System(context.Background())
	if err := users.NewPG(w.f.pool).SetTeamMember(sys, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}, team, w.other, authz.TeamViewer); err != nil {
		t.Fatal(err)
	}
	screen := w.officerPageOf(teamOfficer, "?owner="+strconv.FormatInt(team, 10))
	if sec := officerSection(screen); !strings.Contains(sec, `<iframe src="/pages/`+id+`/view?embed=1"`) {
		t.Fatalf("a viewer member's officer screen has no embed of page %s: %q\n%.600s", id, sec, screen)
	}
	if code := view(); code != http.StatusOK {
		t.Fatalf("a viewer member opens the team officer's page: %d; want 200", code)
	}
}
