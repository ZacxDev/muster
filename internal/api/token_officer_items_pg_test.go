package api

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
)

// token_officer_items.go: the officer-items-read key (migration 0250). Every
// expected value is a literal; the file runs against the commit before the
// feature too, where the route and the scope do not exist and every test
// fails.

// mintItemsRead stores an officer-items-read key of u's bound to read (what a
// phone-approved request mints; written directly, as the store's mint needs a
// machine and a phone) and returns it with its id.
func (w *isoWorld) mintItemsRead(t *testing.T, u isoUser, read string) (string, int64) {
	t.Helper()
	tok, err := apitokens.New()
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer)
		VALUES ($1, 'items', $2, 'officer-items-read', $3) RETURNING id`, u.uid, apitokens.Hash(tok), read).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return tok, id
}

// TestAnOfficerItemsReadKeyReadsItsOneOfficersItems: the key bound to X reads
// X's items with exactly the admin route's JSON, honours status and limit,
// and never lists Z's items nor B's officer of the same id.
func TestAnOfficerItemsReadKeyReadsItsOneOfficersItems(t *testing.T) {
	w := newRelayWorld(t)
	key, _ := w.mintItemsRead(t, w.a, w.x)
	full := w.apiTokens[w.a.uid]
	rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", key)
	if rec.Code != http.StatusOK {
		t.Fatalf("items: %d %s", rec.Code, rec.Body)
	}
	if got := relayItems(t, rec.Body.Bytes()); strings.Join(got, ",") != "msg-a-"+w.x {
		t.Fatalf("the key's items: %v; want only A's officer X's", got)
	}
	admin := w.apiJSON(http.MethodGet, "/api/officers/defs/"+w.x+"/items", "", full)
	if admin.Code != http.StatusOK || admin.Body.String() != rec.Body.String() {
		t.Fatalf("the key's items differ from the admin route's:\n key:   %s\n admin: %d %s", rec.Body, admin.Code, admin.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items?status=done", "", key); rec.Code != http.StatusOK || rec.Body.String() != `{"items":[]}`+"\n" {
		t.Errorf("status=done (X has only an open item): %d %q; want none", rec.Code, rec.Body.String())
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items?status=nope", "", key); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad status: %d; want 400", rec.Code)
	}
	// A query naming another officer is not read: the route takes none.
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items?officer="+w.z, "", key); strings.Join(relayItems(t, rec.Body.Bytes()), ",") != "msg-a-"+w.x {
		t.Errorf("?officer=Z: %s; want X's items still", rec.Body)
	}
}

// TestAnOfficerItemsReadKeyNeverReachesAnotherOfficer: THE BINDING. Two keys
// of ONE owner bound to different officers, and B's key bound to B's officer
// of the same id: each reads its own officer's items, and nothing else.
func TestAnOfficerItemsReadKeyNeverReachesAnotherOfficer(t *testing.T) {
	w := newRelayWorld(t)
	kx, _ := w.mintItemsRead(t, w.a, w.x)
	kz, _ := w.mintItemsRead(t, w.a, w.z)
	kb, _ := w.mintItemsRead(t, w.b, w.x)
	for name, c := range map[string]struct{ key, want string }{
		"A's key on X": {kx, "msg-a-" + w.x}, "A's key on Z": {kz, "msg-a-" + w.z}, "B's key on X": {kb, "msg-b-" + w.x},
	} {
		rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", c.key)
		if got := strings.Join(relayItems(t, rec.Body.Bytes()), ","); rec.Code != http.StatusOK || got != c.want {
			t.Errorf("%s: %d %s; want only %s", name, rec.Code, got, c.want)
		}
	}
}

// itemsReadDenialPath is pattern (a registered mux pattern) as a concrete
// request path against w.
func itemsReadDenialPath(w *relayWorld, pattern string) (method, path string) {
	method, path, _ = strings.Cut(pattern, " ")
	path = strings.NewReplacer("{id}", "1", "{plugin}", "p", "{venue}", "wa", "{handle}", "h-a-x").Replace(path)
	return method, path
}

// TestTheOfficerItemsReadScopeReachesItsRouteOnly: the key is refused 403
// (a) on every route any OTHER narrow scope reaches, (b) on the admin
// officer routes for its own officer and another (read, enqueue, resolve,
// contacts, define, pause), and (c) on any write, its own path included; and
// nothing moves. Every other credential is refused its route. CONTROL: the
// key reads its route, and the full key reads X's items on the admin route.
func TestTheOfficerItemsReadScopeReachesItsRouteOnly(t *testing.T) {
	w := newRelayWorld(t)
	key, _ := w.mintItemsRead(t, w.a, w.x)
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", key); rec.Code != http.StatusOK {
		t.Fatalf("control: the key on its route: %d %s", rec.Code, rec.Body)
	}
	// (a) every route the other narrow scopes reach, from THE table.
	var others []string
	for scope, routes := range tokenScopeRoutes {
		if scope == apitokens.ScopeOfficerItemsRead {
			continue
		}
		for p := range routes {
			others = append(others, p)
		}
	}
	sort.Strings(others)
	// 20, POST /api/error-reports (the error-report scope, 0259) and GET
	// /api/post-metrics (the content-sets scope's read of its posts).
	if len(others) != 22 {
		t.Fatalf("%d other narrow-scope routes; want 22 (the table changed: read it)", len(others))
	}
	for _, p := range others {
		m, path := itemsReadDenialPath(w, p)
		body := ""
		if m != http.MethodGet {
			body = `{"kind":"relay.judge","subject_key":"s","question":"x"}`
		}
		if rec := w.apiJSON(m, path, body, key); rec.Code != http.StatusForbidden {
			t.Errorf("the items key on %s: %d %.200s; want 403", p, rec.Code, rec.Body)
		}
	}
	// (b) and (c): the admin officer routes, and writes.
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/officers/defs/" + w.x + "/items", ""},
		{http.MethodGet, "/api/officers/defs/" + w.z + "/items", ""},
		{http.MethodPost, "/api/officers/defs/" + w.x + "/items", `{"kind":"relay.judge","subject_key":"s"}`},
		{http.MethodPost, "/api/officers/defs/" + w.x + "/items/1/resolve", `{"outcome":"done","summary":"x"}`},
		{http.MethodGet, "/api/officers/defs/" + w.x + "/contacts", ""},
		{http.MethodPut, "/api/officers/defs/" + w.x, `{"enabled":false}`},
		{http.MethodPost, "/api/officers/declared/" + w.x + "/pause", ""},
		{http.MethodGet, "/api/whoami", ""}, {http.MethodGet, "/api/tasks", ""},
	} {
		rec := w.apiJSON(c.method, c.path, c.body, key)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "an officer-items-read token reaches only GET /api/token-officer-items") {
			t.Errorf("the items key on %s %s: %d %.200s; want 403 naming what it reaches", c.method, c.path, rec.Code, rec.Body)
		}
	}
	for _, m := range []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete} {
		if rec := w.apiJSON(m, "/api/token-officer-items", `{"kind":"relay.judge","subject_key":"s"}`, key); rec.Code != http.StatusMethodNotAllowed {
			t.Errorf("the items key %s on its own path: %d %.200s; want 405", m, rec.Code, rec.Body)
		}
	}
	for _, o := range []string{w.x, w.y, w.z} {
		if all, relayed := w.itemCount(t, w.a.uid, o); all != 1 || relayed != 0 {
			t.Errorf("officer %s has %d items (%d relayed) after refused calls; want 1 (0)", o, all, relayed)
		}
	}
	// Every other credential on its route.
	full := w.apiTokens[w.a.uid]
	asks, _ := w.mintFor(t, w.a, "asks", apitokens.ScopeOwnerAsks)
	relay, _ := w.mintRelay(t, w.a, w.x, w.y)
	for name, tok := range map[string]string{"a full key": full, "an owner-asks key": asks, "an officer-relay key": relay} {
		if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", tok); rec.Code != http.StatusForbidden ||
			!strings.Contains(rec.Body.String(), "this route takes an officer-items-read token") {
			t.Errorf("%s on GET /api/token-officer-items: %d %.200s; want 403", name, rec.Code, rec.Body)
		}
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", isoHookToken); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "this route takes an officer-items-read access key") {
		t.Errorf("the hook token: %d %.200s; want 403", rec.Code, rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-officer-items", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("no credential: %d; want 401", rec.Code)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/officers/defs/"+w.x+"/items", "", full); rec.Code != http.StatusOK {
		t.Fatalf("control: the full key on X's items: %d", rec.Code)
	}
}

// TestAnOfficerItemsReadKeyIsRequestedBoundToOneOfficer: the whole flow. The
// request names one read officer; the card says in plain words that the key
// reads that officer's items and nothing else; the phone's Confirm approves
// it; the collected key is stored bound to exactly that officer and no queue
// officer, and reads its items.
func TestAnOfficerItemsReadKeyIsRequestedBoundToOneOfficer(t *testing.T) {
	r, _ := newRelayReqRig(t)
	w := r.file(r.mt, `{"scope":"officer-items-read","name":"status-page","read_officer":"`+relayReqRead+`"}`)
	var req filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &req) != nil || req.Card == 0 {
		t.Fatalf("file an officer-items-read request: %d %s", w.Code, w.Body)
	}
	card := r.status(t, r.uid, req.Card)
	if card.StepUp == nil || card.StepUp.Title != "Allow a key that reads an officer's items?" ||
		card.StepUp.Why != "build-box asks for a key that can only read officer inbox:relayreq's items. Allow?" {
		t.Fatalf("the card: %+v", card.StepUp)
	}
	if !strings.HasPrefix(card.StepUp.Preview, "It can read officer inbox:relayreq's items, and nothing else: no contacts, no templates, "+
		"and it cannot add, answer or change anything.\n") {
		t.Fatalf("the card's first line: %q", card.StepUp.Preview)
	}
	r.decide(t, req.Card, hostDecisionConfirm)
	code, out := r.collect(r.mt, req.ID, req.Secret)
	tok, _ := out["token"].(string)
	if code != http.StatusOK || out["scope"] != "officer-items-read" || !apitokens.ShapeOK(tok) {
		t.Fatalf("the collect: %d %v", code, out)
	}
	var read string
	var queue *string
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT relay_read_officer, relay_queue_officer FROM api_tokens WHERE token_hash = $1`,
		apitokens.Hash(tok)).Scan(&read, &queue); err != nil {
		t.Fatal(err)
	}
	if read != relayReqRead || queue != nil {
		t.Fatalf("the stored binding: read %q queue %v; want %q and no queue officer", read, queue, relayReqRead)
	}
	got, err := r.tokens.Authenticate(authz.System(context.Background()), tok)
	raw, _ := json.Marshal(got)
	if err != nil || got.Scope != "officer-items-read" || !strings.Contains(string(raw), `"relayReadOfficer":"inbox:relayreq"`) ||
		strings.Contains(string(raw), "relayQueueOfficer") {
		t.Fatalf("the authenticated key: %s (%v)", raw, err)
	}
}

// TestAnOfficerItemsReadRequestNamingBadOfficersIsRefused: refused at the
// filing (400), with no card and no key: no read officer, a queue officer
// too, an officer the owner does not define, a formatting character in the
// id. CONTROL: the good request files a card.
func TestAnOfficerItemsReadRequestNamingBadOfficersIsRefused(t *testing.T) {
	r, _ := newRelayReqRig(t)
	for name, c := range map[string]struct{ body, want string }{
		"no read officer": {`{"scope":"officer-items-read"}`, "names read_officer (one line of plain text) and no queue_officer"},
		"a queue officer too": {`{"scope":"officer-items-read","read_officer":"` + relayReqRead + `","queue_officer":"` + relayReqQueue + `"}`,
			"names read_officer (one line of plain text) and no queue_officer"},
		"an officer the owner does not define": {`{"scope":"officer-items-read","read_officer":"inbox:nobody"}`, "must each be one of your built-in officers"},
		"a bidi override in the officer id": {`{"scope":"officer-items-read","read_officer":"` + relayReqRead + "‮" + `"}`,
			"names read_officer (one line of plain text) and no queue_officer"},
	} {
		w := r.file(r.mt, c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s; want 400 saying %q", name, w.Code, w.Body, c.want)
		}
	}
	if n := r.cardCount(t); n != 0 {
		t.Fatalf("%d cards filed by refused requests", n)
	}
	if w := r.file(r.mt, `{"scope":"officer-items-read","read_officer":"`+relayReqRead+`"}`); w.Code != http.StatusCreated {
		t.Fatalf("control: the good request: %d %s", w.Code, w.Body)
	}
}

// TestAnItemsReadOfficerDeletedBeforeTheConfirmApprovesNothing: the officer
// must exist when the card is CONFIRMED too.
func TestAnItemsReadOfficerDeletedBeforeTheConfirmApprovesNothing(t *testing.T) {
	r, store := newRelayReqRig(t)
	w := r.file(r.mt, `{"scope":"officer-items-read","read_officer":"`+relayReqRead+`"}`)
	var req filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &req) != nil {
		t.Fatalf("file: %d %s", w.Code, w.Body)
	}
	if err := store.DeleteDef(asUser(r.uid), r.uid, relayReqRead); err != nil {
		t.Fatal(err)
	}
	r.decide(t, req.Card, hostDecisionConfirm)
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "refused" || out["token"] != nil {
		t.Fatalf("the collect after a Confirm of a request whose officer is gone: %d %v; want 410 refused", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d keys minted", n)
	}
}
