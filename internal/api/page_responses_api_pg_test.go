package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// GET /api/pages/{id}/responses (page_responses_api.go) through the real
// server against a real Postgres: the owner's personal token and session read
// their own page's responses after a cursor; another person's token and every
// shared or non-personal bearer do not. Every name is invented.

// withPersonalTokens serves personal API tokens on f's server (the page
// fixture leaves the store unset).
func withPersonalTokens(f *pageFixture) { f.srv.ext.APITokens = apitokens.NewPG(f.pool) }

// responsesPage is a page of the owner's with three answers from a link's
// viewer; its id and the three response ids, oldest first.
func responsesPage(t *testing.T, f *pageFixture) (int64, []int64) {
	t.Helper()
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Responses over the API", formBlocks)
	l := f.liveLink(t, f.owner, id)
	for _, a := range []string{"first", "second", "third"} {
		if w := f.submit(t, l.Token, "q1", `{"answer":"`+a+`"}`); w.Code != http.StatusOK {
			t.Fatalf("submit %s: %d %s", a, w.Code, w.Body.String())
		}
	}
	got, err := f.pages.Responses(f.as(f.owner, authz.ViaSession), id, 0, 10)
	if err != nil || len(got) != 3 {
		t.Fatalf("the fixture's responses: %v %v", got, err)
	}
	return id, []int64{got[0].ID, got[1].ID, got[2].ID}
}

type responsesAnswer struct {
	PageID    int64             `json:"page_id"`
	Count     int               `json:"count"`
	Next      int64             `json:"next_after_id"`
	More      bool              `json:"more"`
	Responses []json.RawMessage `json:"responses"`
	Error     string            `json:"error"`
}

func readResponses(t *testing.T, f *pageFixture, path string, hdr map[string]string) (*httptest.ResponseRecorder, responsesAnswer) {
	t.Helper()
	w := f.get(t, path, hdr)
	var a responsesAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatalf("%s: not JSON: %d %q", path, w.Code, w.Body.String())
	}
	return w, a
}

func responsesPath(id int64, q string) string {
	p := "/api/pages/" + strconv.FormatInt(id, 10) + "/responses"
	if q != "" {
		p += "?" + q
	}
	return p
}

func pageBearer(tok string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + tok}
}

// TestTheOwnersPersonalTokenReadsItsPagesResponsesAfterACursor: the owner's
// mst_ token reads all three, in order, as page_responses' items (same
// fields, the viewer's data inside); after_id returns only the newer ones and
// next_after_id advances; past the last, count 0 keeps the cursor; limit
// bounds a read and is refused outside 1..100.
func TestTheOwnersPersonalTokenReadsItsPagesResponsesAfterACursor(t *testing.T) {
	f := newPageFixture(t)
	id, rid := responsesPage(t, f)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))

	w, a := readResponses(t, f, responsesPath(id, ""), tok)
	if w.Code != http.StatusOK || a.PageID != id || a.Count != 3 || len(a.Responses) != 3 || a.Next != rid[2] || a.More {
		t.Fatalf("a full read: %d %+v", w.Code, a)
	}
	var first map[string]any
	_ = json.Unmarshal(a.Responses[0], &first)
	data, _ := first["data"].(map[string]any)
	if pnum(first["id"]) != rid[0] || first["component"] != "q1" || first["kind"] != "submit" || first["by_owner"] != false ||
		pnum(first["link_id"]) <= 0 || data["answer"] != "first" {
		t.Fatalf("the first item: %v", first)
	}
	// The same item page_responses fences (one encoder for both).
	if want := f.srv.pageResponseJSON(context.Background(), mustResponse(t, f, id, rid[0])); string(a.Responses[0]) != want {
		t.Fatalf("the API item %s is not page_responses' %s", a.Responses[0], want)
	}

	w, a = readResponses(t, f, responsesPath(id, "after_id="+strconv.FormatInt(rid[0], 10)), tok)
	if w.Code != http.StatusOK || a.Count != 2 || a.Next != rid[2] || !strings.Contains(string(a.Responses[0]), `"answer":"second"`) {
		t.Fatalf("after the first: %d %+v", w.Code, a)
	}
	w, a = readResponses(t, f, responsesPath(id, "after_id="+strconv.FormatInt(rid[2], 10)), tok)
	if w.Code != http.StatusOK || a.Count != 0 || a.Next != rid[2] || len(a.Responses) != 0 {
		t.Fatalf("past the last (cursor kept): %d %+v", w.Code, a)
	}
	w, a = readResponses(t, f, responsesPath(id, "limit=2"), tok)
	if w.Code != http.StatusOK || a.Count != 2 || a.Next != rid[1] {
		t.Fatalf("limit=2: %d %+v", w.Code, a)
	}
	for _, q := range []string{"limit=0", "limit=101", "limit=x", "after_id=-1", "after_id=x"} {
		if w, _ := readResponses(t, f, responsesPath(id, q), tok); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, w.Code)
		}
	}
}

func mustResponse(t *testing.T, f *pageFixture, page, rid int64) pages.Response {
	t.Helper()
	got, err := f.pages.Responses(f.as(f.owner, authz.ViaSession), page, rid-1, 1)
	if err != nil || len(got) != 1 || got[0].ID != rid {
		t.Fatalf("response %d: %v %v", rid, got, err)
	}
	return got[0]
}

// TestTheOwnersSessionOpensNothingHere: the route is a script's, so the
// owner's own signed-in session is refused 401 (the same answer as no
// credential at all), while the owner's personal token reads the page.
func TestTheOwnersSessionOpensNothingHere(t *testing.T) {
	f := newPageFixture(t)
	id, _ := responsesPage(t, f)
	for name, hdr := range map[string]map[string]string{
		"the owner's session":  {"Cookie": sessionCookieFor(f.srv)},
		"the owner's browser":  f.ownerHdr(),
		"no credential at all": nil,
	} {
		w, a := readResponses(t, f, responsesPath(id, ""), hdr)
		if w.Code != http.StatusUnauthorized || a.Error != PageResponsesNeedPersonalToken || a.Count != 0 {
			t.Errorf("%s: %d %+v, want 401 %q", name, w.Code, a, PageResponsesNeedPersonalToken)
		}
	}
	if w, a := readResponses(t, f, responsesPath(id, ""), pageBearer(mintPersonalToken(t, f.connFixture, f.owner))); w.Code != http.StatusOK || a.Count != 3 {
		t.Fatalf("the control, the owner's personal token: %d %+v", w.Code, a)
	}
}

// TestAnotherPersonsTokenGetsNotFound: another member's own personal token
// answers the same 404 as a page that does not exist, so the page's
// existence does not show; their session opens nothing here (401).
func TestAnotherPersonsTokenGetsNotFound(t *testing.T) {
	f := newPageFixture(t)
	id, _ := responsesPage(t, f)
	other := pageBearer(mintPersonalToken(t, f.connFixture, f.other))
	w, a := readResponses(t, f, responsesPath(id, ""), other)
	if w.Code != http.StatusNotFound || a.Error != pageResponsesNotFound || a.Count != 0 {
		t.Fatalf("another person's token: %d %+v", w.Code, a)
	}
	missing, b := readResponses(t, f, responsesPath(id+1_000_000, ""), other)
	if missing.Code != w.Code || b.Error != a.Error {
		t.Fatalf("not yours (%d %q) differs from no such page (%d %q)", w.Code, a.Error, missing.Code, b.Error)
	}
	f.session = f.other
	if w, a := readResponses(t, f, responsesPath(id, ""), map[string]string{"Cookie": sessionCookieFor(f.srv)}); w.Code != http.StatusUnauthorized || a.Count != 0 {
		t.Fatalf("another person's session: %d %+v", w.Code, a)
	}
}

// TestTheHookTokenIsRefusedEvenOnUserOnesPage: the shared hook token acts
// as user 1 everywhere it is admitted, so it is refused here before any
// lookup — on a page user 1 owns too, the case it would otherwise read. Any
// other non-personal bearer (an agent's hooks token, a plugin's, junk) gets
// the same 403. The control: user 1's own personal token reads that page.
func TestTheHookTokenIsRefusedEvenOnUserOnesPage(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	opName := "pgop-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	opAgent := f.newAgent(t, authz.OperatorUserID, opName)
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = f.pool.Exec(sys, `DELETE FROM pages WHERE agent_id = $1`, opAgent.ID)
		_, _ = f.pool.Exec(sys, `DELETE FROM agents WHERE id = $1`, opAgent.ID)
	})
	id := f.create(t, opAgent, "User one's page", formBlocks)
	l := f.liveLink(t, authz.OperatorUserID, id)
	if w := f.submit(t, l.Token, "q1", `{"answer":"hello"}`); w.Code != http.StatusOK {
		t.Fatalf("submit: %d %s", w.Code, w.Body.String())
	}
	for name, hdr := range map[string]map[string]string{
		"hook bearer":      pageBearer(connTestHookToken),
		"hook X-Muster":    {"X-Muster-Token": connTestHookToken},
		"hook with cookie": merge(pageBearer(connTestHookToken), map[string]string{"Cookie": sessionCookieFor(f.srv)}),
		"an agent's token": pageBearer(opName + "-token"),
		"a wrong secret":   pageBearer("not-the-hook-token-0123456789"),
	} {
		w, a := readResponses(t, f, responsesPath(id, ""), hdr)
		if w.Code != http.StatusForbidden || a.Error != PageResponsesNeedPersonalToken || a.Count != 0 {
			t.Errorf("%s: %d %+v, want 403 %q", name, w.Code, a, PageResponsesNeedPersonalToken)
		}
	}
	// A plugin-shaped credential gets the shape refusal every other door
	// gives it (refusePluginTokenElsewhere): refused, never read.
	if w, a := readResponses(t, f, responsesPath(id, ""), pageBearer("mpl_"+strings.Repeat("a", 40))); w.Code != http.StatusUnauthorized ||
		a.Error != PluginTokenElsewhere || a.Count != 0 {
		t.Errorf("a plugin's token: %d %+v, want 401 %q", w.Code, a, PluginTokenElsewhere)
	}
	w, a := readResponses(t, f, responsesPath(id, ""), pageBearer(mintPersonalToken(t, f.connFixture, authz.OperatorUserID)))
	if w.Code != http.StatusOK || a.Count != 1 {
		t.Fatalf("the control, user 1's own personal token: %d %+v", w.Code, a)
	}
}

// TestATeamsPageIsNotFoundToItsMembers: a page team A's agent made belongs
// to the team. Every member's own personal token — the creator's, a viewer's,
// a member of both teams' — and an outsider's answer the 404 of no such page,
// and a member's session is refused (401). The owner check holds past the
// door too: under a member's SESSION principal, which carries the team scope,
// row-level security DOES show the team's page (the control), and ownPage
// still refuses it — so a session door, were one added, would be a 404 too.
func TestATeamsPageIsNotFoundToItsMembers(t *testing.T) {
	f := newTeamPageFixture(t)
	withPersonalTokens(f.pageFixture)
	id := f.teamPage(t, "Team responses")
	missing := responsesPath(id+1_000_000, "")
	for name, uid := range map[string]int64{"the creator": f.creator, "a viewer": f.viewer, "a member of both": f.both, "an outsider": f.outsider} {
		tok := pageBearer(mintPersonalToken(t, f.connFixture, uid))
		w, a := readResponses(t, f.pageFixture, responsesPath(id, ""), tok)
		g, b := readResponses(t, f.pageFixture, missing, tok)
		if w.Code != http.StatusNotFound || a.Error != pageResponsesNotFound || a.Count != 0 || g.Code != w.Code || b.Error != a.Error {
			t.Errorf("%s's token on the team's page: %d %+v (no such page: %d %q), want the 404 of no such page", name, w.Code, a, g.Code, b.Error)
		}
	}
	f.session = f.creator
	if w, a := readResponses(t, f.pageFixture, responsesPath(id, ""), f.ownerHdr()); w.Code != http.StatusUnauthorized || a.Count != 0 {
		t.Errorf("the creator's session: %d %+v, want 401", w.Code, a)
	}
	for name, uid := range map[string]int64{"the creator": f.creator, "a viewer": f.viewer} {
		p := f.srv.principalFor(context.Background(), uid, authz.ViaSession)
		ctx := authz.WithPrincipal(context.Background(), p)
		if pg, err := f.pages.Page(ctx, id); err != nil || pg.OwnerID != f.teamA {
			t.Fatalf("CONTROL: %s's session does not see the team's page (%+v %v): the owner check below is untested", name, pg, err)
		}
		if _, ok := f.srv.ownPage(ctx, p, id); ok {
			t.Errorf("%s's session principal: ownPage admits the team's page", name)
		}
	}
}
