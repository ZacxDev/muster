package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// token_asks.go: the owner-asks key. Every expected value here is a literal.

func tokenAskID(t *testing.T, body []byte) int64 {
	t.Helper()
	var out struct {
		ID     int64 `json:"id"`
		PageID int64 `json:"page_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("answer %s: %v", body, err)
	}
	if out.ID > 0 {
		return out.ID
	}
	return out.PageID
}

func (w *isoWorld) ownerSession(u isoUser) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: u.uid, Role: authz.RoleMember, Via: authz.ViaSession})
}

// TestAnOwnerAsksKeyAsksReadsBackAndCancels: the key raises an ask with
// options to its owner, labelled with the key's name and stored as muster's
// own ask; reads back its status and, once the owner answered, the answer;
// cancels an open one (and a second cancel says it is no longer open).
func TestAnOwnerAsksKeyAsksReadsBackAndCancels(t *testing.T) {
	w := newIsoWorld(t)
	tok, tokID := w.mintFor(t, w.a, "zavria-account-health", apitokens.ScopeOwnerAsks)
	rec := w.apiJSON(http.MethodPost, "/api/token-asks",
		`{"question":"WhatsApp business device: fine -> not connected.","options":["Seen, on it","Expected"],"headline":"ZAVRIA account health: 1 new","timeout_seconds":7200}`, tok)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %.300s", rec.Code, rec.Body)
	}
	id := tokenAskID(t, rec.Body.Bytes())
	var label string
	var system bool
	var keyID int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT asker_label, system_asker, api_token_id FROM attention_asks WHERE id = $1`, id).
		Scan(&label, &system, &keyID); err != nil {
		t.Fatal(err)
	}
	if label != "access key zavria-account-health" || !system || keyID != tokID {
		t.Fatalf("the stored ask: label %q system %v key %d; want access key zavria-account-health, true, %d", label, system, keyID, tokID)
	}
	path := "/api/token-asks/" + strconv.FormatInt(id, 10)
	rec = w.apiJSON(http.MethodGet, path, "", tok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"open"`) ||
		!strings.Contains(rec.Body.String(), `"options":["Seen, on it","Expected"]`) || strings.Contains(rec.Body.String(), `"answer"`) {
		t.Fatalf("read back, open: %d %s", rec.Code, rec.Body)
	}
	if _, err := attention.NewPG(w.pool).Answer(w.ownerSession(w.a), id, "Expected"); err != nil {
		t.Fatalf("the owner answers: %v", err)
	}
	rec = w.apiJSON(http.MethodGet, path, "", tok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"answered"`) || !strings.Contains(rec.Body.String(), `"answer":"Expected"`) {
		t.Fatalf("read back, answered: %d %s", rec.Code, rec.Body)
	}
	// Cancel: a second ask, withdrawn; a cancel of the answered one is 409.
	rec = w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"TEST: answer Expected","options":["Seen, on it","Expected"]}`, tok)
	id2 := tokenAskID(t, rec.Body.Bytes())
	rec = w.apiJSON(http.MethodPost, "/api/token-asks/"+strconv.FormatInt(id2, 10)+"/cancel", "", tok)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"cancelled"`) {
		t.Fatalf("cancel: %d %s", rec.Code, rec.Body)
	}
	rec = w.apiJSON(http.MethodPost, path+"/cancel", "", tok)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "no longer open (it is answered)") {
		t.Fatalf("cancel an answered ask: %d %s; want 409", rec.Code, rec.Body)
	}
	// One key holds at most 5 open asks: its sixth is refused 409 while the
	// owner's other askers are untouched. (id2 was cancelled, the first is
	// answered: none of these count.)
	for i := 1; i <= 5; i++ {
		if rec := w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"open ask `+strconv.Itoa(i)+`"}`, tok); rec.Code != http.StatusCreated {
			t.Fatalf("open ask %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"the sixth"}`, tok); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "this key already has 5 open asks") {
		t.Fatalf("a key's sixth open ask: %d %s; want 409", rec.Code, rec.Body)
	}
	other, _ := w.mintFor(t, w.a, "another-job", apitokens.ScopeOwnerAsks)
	if rec := w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"another key still asks"}`, other); rec.Code != http.StatusCreated {
		t.Fatalf("another key of the same owner: %d %s; want 201", rec.Code, rec.Body)
	}
	// A body field the route does not know is refused, not ignored.
	rec = w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"x","task_id":7}`, tok)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("an unknown field: %d %s; want 400", rec.Code, rec.Body)
	}
}

// TestTheOwnerAsksScopeReachesItsRoutesOnly: the key is refused 403 on every
// other route, naming what it reaches; every other credential is refused the
// owner-asks routes — a FULL key included (explicitScopeRoutes), the hook
// token, and no credential at all. CONTROL: the owner's full key reaches
// GET /api/tasks, so the 403s are the scope's.
func TestTheOwnerAsksScopeReachesItsRoutesOnly(t *testing.T) {
	w := newIsoWorld(t)
	tok, _ := w.mintFor(t, w.a, "job", apitokens.ScopeOwnerAsks)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/whoami", ""}, {http.MethodGet, "/api/tasks", ""}, {http.MethodGet, "/api/attention/summary", ""},
		{http.MethodPost, "/api/pages/1/versions", `{"blocks":[]}`}, {http.MethodGet, "/api/pages/1/responses", ""},
		{http.MethodPost, "/api/tasks/" + strconv.FormatInt(w.a.task.ID, 10) + "/comments", `{"body":"x"}`},
	} {
		rec := w.apiJSON(c.method, c.path, c.body, tok)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "an owner-asks token reaches only POST /api/token-asks") {
			t.Errorf("the owner-asks key on %s %s: %d %.200s; want 403 naming what it reaches", c.method, c.path, rec.Code, rec.Body)
		}
	}
	full := w.apiTokens[w.a.uid]
	if rec := w.apiJSON(http.MethodGet, "/api/tasks", "", full); rec.Code != http.StatusOK {
		t.Fatalf("control: the full key on GET /api/tasks: %d", rec.Code)
	}
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/token-asks", `{"question":"x"}`}, {http.MethodGet, "/api/token-asks/1", ""},
		{http.MethodPost, "/api/token-asks/1/cancel", ""}, {http.MethodPost, "/api/token-pages", `{"title":"t","blocks":[]}`},
		{http.MethodPost, "/api/token-pages/1/versions", `{"blocks":[]}`},
	} {
		if rec := w.apiJSON(c.method, c.path, c.body, full); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "take an owner-asks token") {
			t.Errorf("a FULL key on %s %s: %d %.200s; want 403", c.method, c.path, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(c.method, c.path, c.body, isoHookToken); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "take an owner-asks access key") {
			t.Errorf("the hook token on %s %s: %d %.200s; want 403", c.method, c.path, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(c.method, c.path, c.body, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("no credential on %s %s: %d; want 401", c.method, c.path, rec.Code)
		}
	}
	var n int
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE api_token_id IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("asks filed by refused calls: %d (%v); want 0", n, err)
	}
}

// TestOneKeyNeverReachesAnothersAsksOrPages: two owner-asks keys of the SAME
// owner (A1, A2) and one of another owner (B). A1's ask and page are a 404 to
// A2 and B — read, cancel, new version — and are left exactly as they were.
// CONTROL: A1 itself reads its ask and adds a version.
func TestOneKeyNeverReachesAnothersAsksOrPages(t *testing.T) {
	w := newIsoWorld(t)
	a1, _ := w.mintFor(t, w.a, "a1", apitokens.ScopeOwnerAsks)
	a2, _ := w.mintFor(t, w.a, "a2", apitokens.ScopeOwnerAsks)
	b, _ := w.mintFor(t, w.b, "b", apitokens.ScopeOwnerAsks)
	rec := w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"A1's question","options":["Seen, on it","Expected"]}`, a1)
	if rec.Code != http.StatusCreated {
		t.Fatalf("A1's ask: %d %s", rec.Code, rec.Body)
	}
	ask := strconv.FormatInt(tokenAskID(t, rec.Body.Bytes()), 10)
	rec = w.apiJSON(http.MethodPost, "/api/token-pages", `{"title":"ZAVRIA account health","blocks":[{"type":"markdown","text":"v1"}]}`, a1)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"version":1`) {
		t.Fatalf("A1's page: %d %s", rec.Code, rec.Body)
	}
	page := strconv.FormatInt(tokenAskID(t, rec.Body.Bytes()), 10)
	for name, other := range map[string]string{"A2 (same owner)": a2, "B (another owner)": b} {
		if rec := w.apiJSON(http.MethodGet, "/api/token-asks/"+ask, "", other); rec.Code != http.StatusNotFound {
			t.Errorf("%s reads A1's ask: %d %s; want 404", name, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(http.MethodPost, "/api/token-asks/"+ask+"/cancel", "", other); rec.Code != http.StatusNotFound {
			t.Errorf("%s cancels A1's ask: %d %s; want 404", name, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(http.MethodPost, "/api/token-pages/"+page+"/versions", `{"blocks":[{"type":"markdown","text":"hijack"}]}`, other); rec.Code != http.StatusNotFound {
			t.Errorf("%s adds a version to A1's page: %d %s; want 404", name, rec.Code, rec.Body)
		}
	}
	var status string
	var versions int
	sys := authz.System(context.Background())
	if err := w.pool.QueryRow(sys, `SELECT status FROM attention_asks WHERE id = $1`, ask).Scan(&status); err != nil || status != "open" {
		t.Fatalf("A1's ask after the others: %q (%v); want open", status, err)
	}
	if err := w.pool.QueryRow(sys, `SELECT count(*) FROM page_versions WHERE page_id = $1`, page).Scan(&versions); err != nil || versions != 1 {
		t.Fatalf("A1's page's versions after the others: %d (%v); want 1", versions, err)
	}
	// CONTROL: the key that made them reaches both.
	if rec := w.apiJSON(http.MethodGet, "/api/token-asks/"+ask, "", a1); rec.Code != http.StatusOK {
		t.Fatalf("control: A1 reads its ask: %d %s", rec.Code, rec.Body)
	}
	rec = w.apiJSON(http.MethodPost, "/api/token-pages/"+page+"/versions", `{"blocks":[{"type":"markdown","text":"v2"}]}`, a1)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"version":2`) || !strings.Contains(rec.Body.String(), `"title":"ZAVRIA account health"`) {
		t.Fatalf("control: A1 adds version 2, keeping the title: %d %s", rec.Code, rec.Body)
	}
	var rolling bool
	if err := w.pool.QueryRow(sys, `SELECT rolling_versions FROM pages WHERE id = $1`, page).Scan(&rolling); err != nil || !rolling {
		t.Fatalf("a key's page is rolling: %v (%v); want true", rolling, err)
	}
	// A page needs its title to be made.
	if rec := w.apiJSON(http.MethodPost, "/api/token-pages", `{"blocks":[{"type":"markdown","text":"x"}]}`, a1); rec.Code != http.StatusBadRequest {
		t.Fatalf("a page with no title: %d %s; want 400", rec.Code, rec.Body)
	}
}

// TestAKeysUpdateWithNoTitleKeepsTheOneShown: as page_update's and the publish
// API's: after a rollback, the current version's title, not the last
// published one's.
func TestAKeysUpdateWithNoTitleKeepsTheOneShown(t *testing.T) {
	w := newIsoWorld(t)
	tok, _ := w.mintFor(t, w.a, "report-job", apitokens.ScopeOwnerAsks)
	rec := w.apiJSON(http.MethodPost, "/api/token-pages", `{"title":"First title","blocks":[{"type":"markdown","text":"v1"}]}`, tok)
	var made struct {
		PageID int64 `json:"page_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &made); err != nil || made.PageID <= 0 {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	route := "/api/token-pages/" + strconv.FormatInt(made.PageID, 10) + "/versions"
	if rec := w.apiJSON(http.MethodPost, route, `{"title":"Second title","blocks":[{"type":"markdown","text":"v2"}]}`, tok); rec.Code != http.StatusCreated {
		t.Fatalf("version 2: %d %s", rec.Code, rec.Body)
	}
	owner := authz.WithPrincipal(context.Background(), authz.Principal{UserID: w.a.uid, Role: authz.RoleMember, Via: authz.ViaSession})
	if _, err := w.srv.ext.Pages.SetCurrent(owner, made.PageID, 1); err != nil {
		t.Fatal(err)
	}
	rec = w.apiJSON(http.MethodPost, route, `{"blocks":[{"type":"markdown","text":"v3"}]}`, tok)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"title":"First title"`) {
		t.Errorf("version 3, no title: %d %s", rec.Code, rec.Body)
	}
}
