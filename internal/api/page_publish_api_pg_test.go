package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/ui"
)

// POST /api/pages/{id}/versions (page_publish_api.go) through the real
// server against a real Postgres: the owner's personal token publishes the
// next version of their own page — current at once, served by its links,
// quiet unless asked, always rolling, guarded by if_version —
// and every other credential is refused at the responses API's door. Every
// name is invented.

type publishAnswer struct {
	PageID     int64    `json:"page_id"`
	Version    int      `json:"version"`
	Title      string   `json:"title"`
	Size       string   `json:"size"`
	Current    int      `json:"current_version"`
	ErrorCode  string   `json:"error_code"`
	PhoneNotes []string `json:"phone_notes"`
	Error      string   `json:"error"`
}

func publishPath(id int64) string { return "/api/pages/" + strconv.FormatInt(id, 10) + "/versions" }

func (f *pageFixture) publish(t *testing.T, id int64, body string, hdr map[string]string) (*httptest.ResponseRecorder, publishAnswer) {
	t.Helper()
	h := map[string]string{"Content-Type": "application/json"}
	for k, v := range hdr {
		h[k] = v
	}
	w := f.call(t, http.MethodPost, publishPath(id), strings.NewReader(body), h)
	var a publishAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("publish %d: not JSON: %d %q", id, w.Code, w.Body.String())
	}
	return w, a
}

func mdBody(text string, extra string) string {
	b, _ := json.Marshal(text)
	return `{"blocks":[{"type":"markdown","text":` + string(b) + `}]` + extra + `}`
}

// qBody is mdBody with the question q1 kept on the page, so a viewer can
// answer every version.
func qBody(text string, extra string) string {
	b, _ := json.Marshal(text)
	return `{"blocks":[{"type":"markdown","text":` + string(b) + `},{"type":"question","id":"q1","label":"Anything?"}]` + extra + `}`
}

// updatedPushes is how many page_updated pushes page id's owner was sent.
func (f *pageFixture) updatedPushes(id int64) int {
	f.srv.WaitForPushes()
	sent, _ := f.pushes.snapshot()
	n := 0
	for _, p := range sent {
		if p.Tag == "page-"+strconv.FormatInt(id, 10)+"-updated" {
			n++
		}
	}
	return n
}

// TestAPersonalTokenPublishesTheCurrentVersionQuietly: the owner's mst_
// token publishes version 2 (201), which is current at once — the page's
// share link serves it, its label names the token — and the owner is not
// pushed; with notify: true the next one pushes exactly once ("Page updated:
// … (v3)", naming the token). The pair: 0 quiet, 1 asked.
//
// 🔴 REGRESSION TEST: at the base there is no such route (404).
func TestAPersonalTokenPublishesTheCurrentVersionQuietly(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Sign-ups", `[{"type":"markdown","text":"Sign-ups: 1"}]`)
	l := f.liveLink(t, f.owner, id)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))

	w, a := f.publish(t, id, mdBody("Sign-ups: 42", ""), tok)
	if w.Code != http.StatusCreated || a.PageID != id || a.Version != 2 || a.Title != "Sign-ups" ||
		!regexp.MustCompile(`^1 KiB of 512 KiB$`).MatchString(a.Size) || a.Error != "" {
		t.Fatalf("the publish: %d %+v", w.Code, a)
	}
	p, err := f.pages.Page(f.as(f.owner, authz.ViaSession), id)
	if err != nil || p.CurrentVersion != 2 {
		t.Fatalf("the page after the publish: %+v %v; want current version 2", p, err)
	}
	cur, err := f.pages.Version(f.as(f.owner, authz.ViaSession), id, 0)
	if err != nil || cur.Version != 2 || cur.CreatedBy != "API (token outbound-test)" {
		t.Fatalf("the current version: %d by %q (%v); want 2 by the token", cur.Version, cur.CreatedBy, err)
	}
	if body := f.get(t, pages.LinkPath(l.Token)+"/content", nil).Body.String(); !strings.Contains(body, "Sign-ups: 42") || strings.Contains(body, "Sign-ups: 1<") {
		t.Fatalf("the share link does not serve the published version:\n%s", body)
	}
	if n := f.updatedPushes(id); n != 0 {
		t.Fatalf("a quiet publish pushed the owner %d time(s)", n)
	}

	w, a = f.publish(t, id, mdBody("Sign-ups: 43", `,"notify":true,"title":"Sign-ups today"`), tok)
	if w.Code != http.StatusCreated || a.Version != 3 || a.Title != "Sign-ups today" {
		t.Fatalf("the notified publish: %d %+v", w.Code, a)
	}
	if n := f.updatedPushes(id); n != 1 {
		t.Fatalf("a publish with notify: true pushed %d time(s); want 1", n)
	}
	sent, to := f.pushes.snapshot()
	var got []string
	for i, pl := range sent {
		if pl.Tag == "page-"+strconv.FormatInt(id, 10)+"-updated" {
			got = append(got, pl.Title+" | "+pl.Body+" | "+pl.Data["url"]+" | "+strconv.FormatInt(to[i], 10))
		}
	}
	if want := "Page updated: Sign-ups today (v3) | From your API token outbound-test. Tap to open this version. | /pages/" +
		strconv.FormatInt(id, 10) + "/view?v=3 | " + strconv.FormatInt(f.owner, 10); len(got) != 1 || got[0] != want {
		t.Fatalf("the push: %q; want %q", got, want)
	}
}

// TestAPublishNotifiesUnderItsOwnTokensBucket: notify: true is capped per
// TOKEN — an agent that spent its own page_update bucket does not silence a
// script, one token past its cap is dropped, and another token of the same
// owner still pushes.
func TestAPublishNotifiesUnderItsOwnTokensBucket(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Campaign", `[{"type":"markdown","text":"v1"}]`)
	for i := 0; i < notifySenderBurst+1; i++ {
		f.tool(t, f.agent, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(`[{"type":"markdown","text":"agent ` + strconv.Itoa(i) + `"}]`)})
	}
	if n := f.updatedPushes(id); n != notifySenderBurst {
		t.Fatalf("CONTROL: the agent's updates pushed %d; want its cap, %d", n, notifySenderBurst)
	}
	first := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	for i := 0; i < notifySenderBurst+1; i++ {
		if w, a := f.publish(t, id, mdBody("script "+strconv.Itoa(i), `,"notify":true`), first); w.Code != http.StatusCreated {
			t.Fatalf("script publish %d: %d %+v", i, w.Code, a)
		}
	}
	if n := f.updatedPushes(id) - notifySenderBurst; n != notifySenderBurst {
		t.Fatalf("one token's %d notified publishes pushed %d; want its own cap, %d (the agent's spent bucket not shared)", notifySenderBurst+1, n, notifySenderBurst)
	}
	second := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, a := f.publish(t, id, mdBody("another script", `,"notify":true`), second); w.Code != http.StatusCreated {
		t.Fatalf("the second token's publish: %d %+v", w.Code, a)
	}
	if n := f.updatedPushes(id) - 2*notifySenderBurst; n != 1 {
		t.Fatalf("another token's notified publish pushed %d; want 1 (its own bucket)", n)
	}
}

// TestAPublishIsRefusedToEveryOtherCredential: the responses API's door,
// exactly — a session cookie or none 401, the hook token (on user 1's own
// page too) and any other bearer 403, another member's own personal token
// the 404 of no such page — and none of them writes a version.
func TestAPublishIsRefusedToEveryOtherCredential(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Owner's board", `[{"type":"markdown","text":"v1"}]`)
	body := mdBody("intruder", `,"notify":true`)
	for name, hdr := range map[string]map[string]string{
		"the owner's session":  {"Cookie": sessionCookieFor(f.srv)},
		"the owner's browser":  f.ownerHdr(),
		"no credential at all": nil,
	} {
		if w, a := f.publish(t, id, body, hdr); w.Code != http.StatusUnauthorized || a.Error != PagePublishNeedPersonalToken {
			t.Errorf("%s: %d %+v, want 401 %q", name, w.Code, a, PagePublishNeedPersonalToken)
		}
	}
	other := pageBearer(mintPersonalToken(t, f.connFixture, f.other))
	w, a := f.publish(t, id, body, other)
	missing, b := f.publish(t, id+1_000_000, body, other)
	if w.Code != http.StatusNotFound || a.Error != pageResponsesNotFound || missing.Code != w.Code || b.Error != a.Error {
		t.Fatalf("another member's token: %d %+v (no such page: %d %+v); want the 404 of no such page", w.Code, a, missing.Code, b)
	}
	if p, _ := f.pages.Page(f.as(f.owner, authz.ViaSession), id); p.CurrentVersion != 1 {
		t.Fatalf("a refused publish wrote a version: current %d", p.CurrentVersion)
	}

	// The hook token acts as user 1: refused on user 1's own page.
	opName := "pgpub-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	opAgent := f.newAgent(t, authz.OperatorUserID, opName)
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM pages WHERE agent_id = $1`, opAgent.ID)
		_, _ = f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, opAgent.ID)
	})
	opPage := f.create(t, opAgent, "User one's board", `[{"type":"markdown","text":"v1"}]`)
	for name, hdr := range map[string]map[string]string{
		"hook bearer":      pageBearer(connTestHookToken),
		"hook X-Muster":    {"X-Muster-Token": connTestHookToken},
		"hook with cookie": merge(pageBearer(connTestHookToken), map[string]string{"Cookie": sessionCookieFor(f.srv)}),
		"an agent's token": pageBearer(opName + "-token"),
		"a wrong secret":   pageBearer("not-the-hook-token-0123456789"),
	} {
		if w, a := f.publish(t, opPage, body, hdr); w.Code != http.StatusForbidden || a.Error != PagePublishNeedPersonalToken {
			t.Errorf("%s: %d %+v, want 403 %q", name, w.Code, a, PagePublishNeedPersonalToken)
		}
	}
	if p, _ := f.pages.Page(f.as(authz.OperatorUserID, authz.ViaSession), opPage); p.CurrentVersion != 1 {
		t.Fatalf("a refused hook publish wrote a version: current %d", p.CurrentVersion)
	}
	if n := f.updatedPushes(id) + f.updatedPushes(opPage); n != 0 {
		t.Fatalf("refused publishes pushed %d time(s)", n)
	}
	// The control: user 1's own personal token publishes that page.
	if w, a := f.publish(t, opPage, mdBody("v2", ""), pageBearer(mintPersonalToken(t, f.connFixture, authz.OperatorUserID))); w.Code != http.StatusCreated || a.Version != 2 {
		t.Fatalf("the control, user 1's own personal token: %d %+v", w.Code, a)
	}
}

// TestATeamsPageIsNotPublishedByItsMembers: a team's page is the 404 of no
// such page to every member's own personal token, its creator's included,
// and gains no version.
func TestATeamsPageIsNotPublishedByItsMembers(t *testing.T) {
	f := newTeamPageFixture(t)
	withPersonalTokens(f.pageFixture)
	id := f.teamPage(t, "Team dashboard")
	for name, uid := range map[string]int64{"the creator": f.creator, "a viewer": f.viewer, "a member of both": f.both, "an outsider": f.outsider} {
		w, a := f.publish(t, id, mdBody("from a script", ""), pageBearer(mintPersonalToken(t, f.connFixture, uid)))
		if w.Code != http.StatusNotFound || a.Error != pageResponsesNotFound {
			t.Errorf("%s's token on the team's page: %d %+v, want the 404 of no such page", name, w.Code, a)
		}
	}
	sys := authz.System(context.Background())
	var cur int
	if err := f.pool.QueryRow(sys, `SELECT current_version FROM pages WHERE id = $1`, id).Scan(&cur); err != nil || cur != 2 {
		t.Fatalf("the team's page is at %d (%v); want 2, nothing published", cur, err)
	}
}

// TestAnAPIPublishAlwaysRollsAtTheCap: with the cap lowered to 4 (the real
// one is 1000), an API publish on a full page drops its oldest version
// nothing references — never the current one, never one a response names.
// There is no opt-out: a "rolling" field is an unknown field (400), and
// writes nothing.
func TestAnAPIPublishAlwaysRollsAtTheCap(t *testing.T) {
	defer func(v int) { pages.MaxRollingVersions = v }(pages.MaxRollingVersions)
	pages.MaxRollingVersions = 4
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Rolling board", `[{"type":"question","id":"q1","label":"Anything?"}]`)
	l := f.liveLink(t, f.owner, id)
	if w := f.submit(t, l.Token, "q1", `{"answer":"at version one"}`); w.Code != http.StatusOK {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	held := func() string {
		t.Helper()
		vs, err := f.pages.Versions(f.as(f.owner, authz.ViaSession), id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, v := range vs {
			out = append(out, strconv.Itoa(v.Version))
		}
		return strings.Join(out, ",")
	}
	for v := 2; v <= 5; v++ {
		if w, a := f.publish(t, id, qBody("run "+strconv.Itoa(v), ""), tok); w.Code != http.StatusCreated || a.Version != v {
			t.Fatalf("publish %d: %d %+v", v, w.Code, a)
		}
	}
	if got := held(); got != "5,4,3,1" {
		t.Fatalf("held %s; want 5,4,3,1 (2 dropped; 1 has a response)", got)
	}
	if _, err := f.pages.SetCurrent(f.as(f.owner, authz.ViaSession), id, 3); err != nil {
		t.Fatal(err)
	}
	if w, a := f.publish(t, id, qBody("run 6", ""), tok); w.Code != http.StatusCreated || a.Version != 6 {
		t.Fatalf("publish 6: %d %+v", w.Code, a)
	}
	if got := held(); got != "6,5,3,1" {
		t.Fatalf("held %s; want 6,5,3,1 (4 dropped; 3 was current, 1 has a response)", got)
	}
	w, a := f.publish(t, id, qBody("run 7", `,"rolling":false`), tok)
	if w.Code != http.StatusBadRequest || !strings.Contains(a.Error, `unknown field "rolling"`) || a.Version != 0 {
		t.Fatalf("a rolling field: %d %+v; want 400 naming the unknown field", w.Code, a)
	}
	// Responses at 5 and 3 too: every older version is referenced, so the
	// next publish can drop none — a 409 of its own kind, page_full.
	owner := f.as(f.owner, authz.ViaSession)
	for _, v := range []int{5, 3, 6} {
		if _, err := f.pages.SetCurrent(owner, id, v); err != nil {
			t.Fatal(err)
		}
		if v != 6 {
			if w := f.submit(t, l.Token, "q1", `{"answer":"at `+strconv.Itoa(v)+`"}`); w.Code != http.StatusOK {
				t.Fatalf("submit at %d: %d %s", v, w.Code, w.Body.String())
			}
		}
	}
	w, a = f.publish(t, id, qBody("run 7", ""), tok)
	if w.Code != http.StatusConflict || a.ErrorCode != "page_full" || a.Current != 0 || a.Version != 0 {
		t.Fatalf("a rolling page with nothing to drop: %d %+v; want 409 error_code page_full", w.Code, a)
	}
	if got := held(); got != "6,5,3,1" {
		t.Fatalf("a refused publish changed the page: held %s", got)
	}
}

// TestAPublishIsGuardedByIfVersion: if_version equal to the current version
// publishes; a stale one is a 409 with the current version, creating
// nothing.
func TestAPublishIsGuardedByIfVersion(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Guarded", `[{"type":"markdown","text":"v1"}]`)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, a := f.publish(t, id, mdBody("v2", `,"if_version":1`), tok); w.Code != http.StatusCreated || a.Version != 2 {
		t.Fatalf("if_version 1 on a page at 1: %d %+v", w.Code, a)
	}
	w, a := f.publish(t, id, mdBody("v3", `,"if_version":1,"notify":true`), tok)
	if w.Code != http.StatusConflict || a.Current != 2 || a.ErrorCode != "stale_version" || a.Version != 0 || !strings.Contains(a.Error, "nothing was published") {
		t.Fatalf("a stale if_version: %d %+v; want 409 with current_version 2", w.Code, a)
	}
	if p, _ := f.pages.Page(f.as(f.owner, authz.ViaSession), id); p.CurrentVersion != 2 {
		t.Fatalf("a stale publish moved the page to %d", p.CurrentVersion)
	}
	if vs, _ := f.pages.Versions(f.as(f.owner, authz.ViaSession), id); len(vs) != 2 {
		t.Fatalf("a stale publish wrote a version: %d held", len(vs))
	}
	if n := f.updatedPushes(id); n != 0 {
		t.Fatalf("a stale publish pushed %d time(s)", n)
	}
}

// TestIfVersionIsCheckedUnderThePageLock: a publish expecting version 2
// waits on the page row's lock while another transaction, holding it, rolls
// the page back to 1; when that commits, the publish is a 409 at 1 — what
// it read before the lock was 2, so a check made before taking the lock
// would publish over the rollback.
func TestIfVersionIsCheckedUnderThePageLock(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Raced", `[{"type":"markdown","text":"v1"}]`)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, a := f.publish(t, id, mdBody("v2", ""), tok); w.Code != http.StatusCreated || a.Version != 2 {
		t.Fatalf("v2: %d %+v", w.Code, a)
	}
	owner := f.as(f.owner, authz.ViaSession)
	tx, err := f.pool.Begin(owner)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(owner) }()
	if _, err := tx.Exec(owner, `SELECT 1 FROM pages WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	var holder int
	if err := tx.QueryRow(owner, `SELECT pg_backend_pid()`).Scan(&holder); err != nil {
		t.Fatal(err)
	}
	type result struct {
		code int
		a    publishAnswer
	}
	done := make(chan result, 1)
	go func() {
		r := httptest.NewRequest(http.MethodPost, publishPath(id), strings.NewReader(mdBody("v3", `,"if_version":2`)))
		r.Header.Set("Authorization", tok["Authorization"])
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, r)
		var a publishAnswer
		_ = json.Unmarshal(w.Body.Bytes(), &a)
		done <- result{w.Code, a}
	}()
	// Wait until a backend is blocked by THIS transaction: the publish, on
	// the row lock (pg_locks is readable by any role; pg_blocking_pids names
	// the holder, so no other test's lock wait is mistaken for it).
	deadline := time.Now().Add(15 * time.Second)
	for {
		var waiting int
		if err := f.pool.QueryRow(owner, `SELECT count(DISTINCT pid) FROM pg_locks WHERE NOT granted AND $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting > 0 {
			break
		}
		select {
		case r := <-done:
			t.Fatalf("the publish did not wait on the page's lock: it answered %d %+v", r.code, r.a)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatal("the publish never waited on the page's lock")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := tx.Exec(owner, `UPDATE pages SET current_version = 1 WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(owner); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.code != http.StatusConflict || r.a.Current != 1 {
		t.Fatalf("the publish after the rollback: %d %+v; want 409 at current_version 1", r.code, r.a)
	}
	if vs, _ := f.pages.Versions(owner, id); len(vs) != 2 {
		t.Fatalf("the raced publish wrote a version: %d held", len(vs))
	}
}

// TestAPublishSharesPageUpdatesRefusals: blocks past a cap get the very
// sentence page_update gets (pageVersionInput, one check for both) — too
// many blocks, a version over 512 KiB — as a 400; a body past the request
// bound is a 413; an unknown field is a 400, so a misspelt if_version never
// publishes unguarded. None writes a version.
func TestAPublishSharesPageUpdatesRefusals(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Checked", `[{"type":"markdown","text":"v1"}]`)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	blocks := func(n, size int) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = `{"type":"markdown","text":"` + strings.Repeat("a", size) + `"}`
		}
		return "[" + strings.Join(parts, ",") + "]"
	}
	long := strings.Repeat("t", pages.MaxTitleRunes+1)
	for _, c := range []struct {
		name  string
		title *string
		raw   string
	}{
		{"too many blocks", nil, blocks(pages.MaxBlocks+1, 1)},
		{"over 512 KiB", nil, blocks(90, 6000)},
		{"a field the block does not take", nil, `[{"type":"markdown","text":"x","colour":"red"}]`},
		{"a title too long", &long, `[{"type":"markdown","text":"x"}]`},
	} {
		_, _, _, want := pageVersionInput(c.title, false, json.RawMessage(c.raw))
		if want == "" {
			t.Fatalf("%s: CONTROL: the shared check takes it", c.name)
		}
		in := map[string]any{"blocks": json.RawMessage(c.raw)}
		if c.title != nil {
			in["title"] = *c.title
		}
		body, _ := json.Marshal(in)
		w, a := f.publish(t, id, string(body), tok)
		if w.Code != http.StatusBadRequest || a.Error != want {
			t.Errorf("%s: %d %q; want 400 %q", c.name, w.Code, a.Error, want)
		}
		in["page_id"] = id
		if upd := f.tool(t, f.agent, pageUpdateTool, in); upd["error"] != want {
			t.Errorf("%s: page_update says %q, the API %q: one check, two sentences", c.name, upd["error"], want)
		}
	}
	huge := `{"blocks":[{"type":"markdown","text":"` + strings.Repeat("a", pagePublishMaxBody) + `"}]}`
	if w, a := f.publish(t, id, huge, tok); w.Code != http.StatusRequestEntityTooLarge || !strings.Contains(a.Error, "larger than") {
		t.Errorf("a body past the bound: %d %+v; want 413", w.Code, a)
	}
	if w, a := f.publish(t, id, mdBody("x", `,"if-version":1`), tok); w.Code != http.StatusBadRequest || !strings.Contains(a.Error, "if-version") {
		t.Errorf("an unknown field: %d %+v; want 400 naming it", w.Code, a)
	}
	if w, a := f.publish(t, id, `{"title":"No blocks"}`, tok); w.Code != http.StatusBadRequest || !strings.Contains(a.Error, "blocks is required") {
		t.Errorf("no blocks: %d %+v; want 400", w.Code, a)
	}
	if p, _ := f.pages.Page(f.as(f.owner, authz.ViaSession), id); p.CurrentVersion != 1 {
		t.Fatalf("a refused publish wrote a version: current %d", p.CurrentVersion)
	}
}

// TestPageGetListsABoundedSetOfVersions: page_get lists the newest
// pages.VersionListLimit versions (lowered to 3 here) with the page's total
// and a note saying so; a page within the bound has no note.
func TestPageGetListsABoundedSetOfVersions(t *testing.T) {
	defer func(v int) { pages.VersionListLimit = v }(pages.VersionListLimit)
	pages.VersionListLimit = 3
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Long history", `[{"type":"markdown","text":"v1"}]`)
	get := func() map[string]any { return f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": id}) }
	if out := get(); pnum(out["versions_total"]) != 1 || out["versions_note"] != nil {
		t.Fatalf("a page of one version: %v", out)
	}
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	for v := 2; v <= 6; v++ {
		if w, a := f.publish(t, id, mdBody("v"+strconv.Itoa(v), ""), tok); w.Code != http.StatusCreated {
			t.Fatalf("publish %d: %d %+v", v, w.Code, a)
		}
	}
	out := get()
	vs, _ := out["versions"].([]any)
	var nums []string
	for _, v := range vs {
		m, _ := v.(map[string]any)
		nums = append(nums, strconv.FormatInt(pnum(m["version"]), 10))
	}
	if strings.Join(nums, ",") != "6,5,4" || pnum(out["versions_total"]) != 6 ||
		out["versions_note"] != "versions lists 3 of the page's 6 versions: the newest 3 and the current one. Open an older one in the owner's view with ?v=<version>." {
		t.Fatalf("page_get of six versions: versions %v, total %v, note %q", nums, out["versions_total"], out["versions_note"])
	}
}

// manyVersions is a page of the owner's with n versions (1..n), version 2
// made current, so the current one is among the OLDEST.
func (f *pageFixture) manyVersions(t *testing.T, n int) int64 {
	t.Helper()
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Long history", `[{"type":"markdown","text":"v1"}]`)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	for v := 2; v <= n; v++ {
		if w, a := f.publish(t, id, mdBody("v"+strconv.Itoa(v), ""), tok); w.Code != http.StatusCreated {
			t.Fatalf("publish %d: %d %+v", v, w.Code, a)
		}
	}
	if _, err := f.pages.SetCurrent(f.as(f.owner, authz.ViaSession), id, 2); err != nil {
		t.Fatal(err)
	}
	return id
}

// versionRows is the data-version numbers in html, in order.
func versionRows(html, attr string) []string {
	var out []string
	for _, m := range regexp.MustCompile(attr+`="(\d+)"`).FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

// TestThePageScreenFoldsItsOlderVersions: with the list limit lowered to 3
// and a page of 7 versions whose current one is 2, the page's screen draws
// the newest 3 and the current one (never only inside the fold) and folds
// the other 3 behind "Show 3 older versions" (a <details>, opening in place)
// — each folded one with its own Make current; a page within the limit
// draws no fold.
func TestThePageScreenFoldsItsOlderVersions(t *testing.T) {
	defer func(v int) { pages.VersionListLimit = v }(pages.VersionListLimit)
	pages.VersionListLimit = 3
	f := newPageFixture(t)
	id := f.manyVersions(t, 7)
	w := f.get(t, "/pages/"+strconv.FormatInt(id, 10), f.ownerHdr())
	body := w.Body.String()
	i := strings.Index(body, `data-testid="page-versions"`)
	j := strings.Index(body, `<details data-page-versions-older>`)
	if w.Code != http.StatusOK || i < 0 || j < i {
		t.Fatalf("the page's screen has no fold after its version list (%d):\n%s", w.Code, body)
	}
	k := strings.Index(body[j:], `</details>`)
	shown, folded := body[i:j], body[j:j+k]
	if got := strings.Join(versionRows(shown, "data-version"), ","); got != "7,6,5,2" {
		t.Fatalf("the screen draws versions %s; want the newest 3 and the current one, 7,6,5,2", got)
	}
	if !strings.Contains(folded, `data-page-versions-older-summary>Show 3 older versions</summary>`) {
		t.Fatalf("the fold's control does not say Show 3 older versions:\n%s", folded)
	}
	if got := strings.Join(versionRows(folded, "data-version"), ","); got != "4,3,1" {
		t.Fatalf("the fold holds versions %s; want 4,3,1 (the current 2 drawn above it)", got)
	}
	for _, v := range []string{"4", "3", "1"} {
		if !strings.Contains(folded, `<input type="hidden" name="version" value="`+v+`"><button type="submit" class="`+ui.PageMenuItemClass+`" data-version-current>Make current</button>`) {
			t.Errorf("folded version %s has no Make current", v)
		}
	}
	if strings.Contains(shown, `name="version" value="2"`) || !strings.Contains(shown, `data-version="2"`) {
		t.Error("the current version (2) is not drawn above the fold, or offers Make current")
	}
	// A page within the limit: no fold.
	pages.VersionListLimit = 50
	if b := f.get(t, "/pages/"+strconv.FormatInt(id, 10), f.ownerHdr()).Body.String(); strings.Contains(b, "data-page-versions-older") ||
		strings.Join(versionRows(b[strings.Index(b, `data-testid="page-versions"`):], "data-version"), ",") != "7,6,5,4,3,2,1" {
		t.Fatal("a page within the limit drew a fold, or not every version")
	}
}

// TestTheViewsVersionPickerFoldsItsOlderVersions: the owner's view's
// version popover lists the newest 3 (limit lowered) and the current one
// (2), and folds the rest behind "Show 3 older versions", each still a link
// to its version.
func TestTheViewsVersionPickerFoldsItsOlderVersions(t *testing.T) {
	defer func(v int) { pages.VersionListLimit = v }(pages.VersionListLimit)
	pages.VersionListLimit = 3
	f := newPageFixture(t)
	id := f.manyVersions(t, 7)
	w := f.get(t, "/pages/"+strconv.FormatInt(id, 10)+"/view", f.ownerHdr())
	body := w.Body.String()
	i := strings.Index(body, `id="page-versions"`)
	j := strings.Index(body, `<details data-versions-older>`)
	if w.Code != http.StatusOK || i < 0 || j < i {
		t.Fatalf("the view's picker has no fold (%d):\n%s", w.Code, body)
	}
	k := strings.Index(body[j:], `</details>`)
	if got := strings.Join(versionRows(body[i:j], "data-version-link"), ","); got != "7,6,5,2" {
		t.Fatalf("the picker lists %s before the fold; want 7,6,5,2 (the current one never only folded)", got)
	}
	folded := body[j : j+k]
	if !strings.Contains(folded, `<summary data-versions-older-summary>Show 3 older versions</summary>`) ||
		strings.Join(versionRows(folded, "data-version-link"), ",") != "4,3,1" {
		t.Fatalf("the picker's fold:\n%s", folded)
	}
	if !strings.Contains(folded, `href="/pages/`+strconv.FormatInt(id, 10)+`/view?v=1"`) {
		t.Fatalf("the oldest folded version is not a link to itself:\n%s", folded)
	}
}
