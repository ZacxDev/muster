package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// token_relay.go: the officer-relay key. Every expected value here is a
// literal; the file runs against the commit before the feature too, where
// the routes and the scope do not exist and every test fails.

// relayWorld is an isolation world whose owner A defines three officers of
// one type — rX (the key's read officer), rY (its queue officer) and rZ (an
// officer of A's the key is NOT bound to) — each with one item and one
// contact, and B defines officers of the SAME ids.
type relayWorld struct {
	*isoWorld
	x, y, z string
}

func newRelayWorld(t *testing.T) *relayWorld {
	t.Helper()
	w := &relayWorld{isoWorld: newIsoWorld(t)}
	typ := "relay" + w.suffix
	w.x, w.y, w.z = typ+":x", typ+":y", typ+":z"
	for _, u := range []isoUser{w.a, w.b} {
		ctx := w.ownerSession(u)
		if err := w.officerStore.PutType(ctx, u.uid, builtin.Type{Key: typ, Name: "relay fixture", Charter: "fixture"}); err != nil {
			t.Fatal(err)
		}
		for _, o := range []string{w.x, w.y, w.z} {
			if err := w.officerStore.PutDef(ctx, u.uid, builtin.Def{Officer: o, Enabled: true, Mode: "shadow"}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := w.officerStore.Enqueue(ctx, u.uid, builtin.NewItem{Officer: o, Kind: "plugin.message",
				SubjectKey: "msg-" + u.name + "-" + o}, time.Now()); err != nil {
				t.Fatal(err)
			}
			if _, err := w.pool.Exec(ctx, `INSERT INTO officer_contacts (owner_id, officer, venue, handle, display) VALUES ($1, $2, 'wa', $3, $4)`,
				u.uid, o, "h-"+u.name+"-"+o[len(typ)+1:], "person of "+u.name+" "+o); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		for _, q := range []string{`DELETE FROM officer_contacts WHERE officer LIKE $1`, `DELETE FROM officer_items WHERE officer LIKE $1`,
			`DELETE FROM officer_defs WHERE officer LIKE $1`} {
			_, _ = w.pool.Exec(sys, q, typ+":%")
		}
		_, _ = w.pool.Exec(sys, `DELETE FROM officer_types WHERE key = $1`, typ)
	})
	return w
}

// mintRelay stores an officer-relay key of u's bound to read and queue (what
// a phone-approved request mints; written directly, as the store's mint
// needs a machine and a phone) and returns it with its id.
func (w *isoWorld) mintRelay(t *testing.T, u isoUser, read, queue string) (string, int64) {
	t.Helper()
	tok, err := apitokens.New()
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := w.pool.QueryRow(authz.System(context.Background()), `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
		VALUES ($1, 'relay', $2, 'officer-relay', $3, $4) RETURNING id`, u.uid, apitokens.Hash(tok), read, queue).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return tok, id
}

// relayItems is the subject keys of the items an answer lists.
func relayItems(t *testing.T, body []byte) []string {
	t.Helper()
	var out struct {
		Items []struct {
			SubjectKey string `json:"subject_key"`
		} `json:"items"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("items %s: %v", body, err)
	}
	var keys []string
	for _, it := range out.Items {
		keys = append(keys, it.SubjectKey)
	}
	return keys
}

// itemCount is how many items owner's officer has, and how many of them a
// relay key queued.
func (w *isoWorld) itemCount(t *testing.T, owner int64, officer string) (all, relayed int) {
	t.Helper()
	if err := w.pool.QueryRow(authz.System(context.Background()), `SELECT count(*), count(api_token_id) FROM officer_items WHERE owner_id = $1 AND officer = $2`,
		owner, officer).Scan(&all, &relayed); err != nil {
		t.Fatal(err)
	}
	return all, relayed
}

// TestAnOfficerRelayKeyReadsOneOfficerAndQueuesForAnother: the key bound to
// (X, Y) reads X's items and contact with exactly the admin routes' JSON,
// queues a relay.* item into Y (judgement, normal, not the owner's origin,
// recording the key), dedupes a repeat, reads Y's queue — and never sees or
// touches Z, nor B's officers of the same ids.
func TestAnOfficerRelayKeyReadsOneOfficerAndQueuesForAnother(t *testing.T) {
	w := newRelayWorld(t)
	key, keyID := w.mintRelay(t, w.a, w.x, w.y)
	full := w.apiTokens[w.a.uid]

	// Items: X's only, the admin route's JSON byte for byte.
	rec := w.apiJSON(http.MethodGet, "/api/token-relay/items", "", key)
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
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/items?status=nope", "", key); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad status: %d", rec.Code)
	}

	// Contacts: X's person, as the admin route answers it; Z's person and B's
	// are the 404 of no such contact.
	rec = w.apiJSON(http.MethodGet, "/api/token-relay/contacts/wa/h-a-x", "", key)
	adminC := w.apiJSON(http.MethodGet, "/api/officers/defs/"+w.x+"/contacts/wa/h-a-x", "", full)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"person of a `+w.x+`"`) || adminC.Body.String() != rec.Body.String() {
		t.Fatalf("X's contact: %d %s; admin %d %s", rec.Code, rec.Body, adminC.Code, adminC.Body)
	}
	for _, h := range []string{"h-a-z", "h-a-y", "h-b-x"} {
		if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts/wa/"+h, "", key); rec.Code != http.StatusNotFound {
			t.Errorf("the contact %s (not officer X's of A's): %d %s; want 404", h, rec.Code, rec.Body)
		}
	}

	// The contact list: X's people only (the admin route's JSON and
	// filters), so an item's contact_id maps to a venue and handle.
	rec = w.apiJSON(http.MethodGet, "/api/token-relay/contacts?venue=wa&limit=100", "", key)
	adminL := w.apiJSON(http.MethodGet, "/api/officers/defs/"+w.x+"/contacts?venue=wa&limit=100", "", full)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"handle":"h-a-x"`) || strings.Contains(rec.Body.String(), `"handle":"h-a-z"`) ||
		strings.Contains(rec.Body.String(), `"handle":"h-b-x"`) || adminL.Body.String() != rec.Body.String() {
		t.Fatalf("the key's contact list: %d %s; admin %d %s", rec.Code, rec.Body, adminL.Code, adminL.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_since=not-a-time", "", key); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad engaged_since: %d %s; want 400", rec.Code, rec.Body)
	}
	if _, err := w.pool.Exec(w.sys, `UPDATE officer_contacts SET last_engaged = now() WHERE owner_id = $1 AND officer = $2`, w.a.uid, w.x); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_since="+since, "", key); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"handle":"h-a-x"`) {
		t.Errorf("engaged since an hour ago: %d %s; want X's person", rec.Code, rec.Body)
	}
	// engaged_before pages back: an exclusive upper bound on last_engaged.
	var engaged time.Time
	if err := w.pool.QueryRow(w.sys, `SELECT last_engaged FROM officer_contacts WHERE owner_id = $1 AND officer = $2`, w.a.uid, w.x).Scan(&engaged); err != nil {
		t.Fatal(err)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_before="+engaged.UTC().Format(time.RFC3339Nano), "", key); rec.Code != http.StatusOK ||
		rec.Body.String() != `{"contacts":[]}`+"\n" {
		t.Errorf("engaged before the person's own last engagement (exclusive): %d %q; want none", rec.Code, rec.Body.String())
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_before="+engaged.Add(time.Microsecond).UTC().Format(time.RFC3339Nano), "", key); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"handle":"h-a-x"`) {
		t.Errorf("engaged before a microsecond after it: %d %s; want X's person", rec.Code, rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_before=yesterday", "", key); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad engaged_before: %d; want 400", rec.Code)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts?engaged_since="+time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "", key); rec.Code != http.StatusOK ||
		rec.Body.String() != `{"contacts":[]}`+"\n" {
		t.Errorf("engaged since an hour from now: %d %q; want none", rec.Code, rec.Body.String())
	}

	// The queue: a relay item into Y.
	body := `{"kind":"relay.judge","subject_key":"wa:h-a-x:1","payload":{"why":"needs judgement","n":1}}`
	rec = w.apiJSON(http.MethodPost, "/api/token-relay/queue", body, key)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"created":true`) {
		t.Fatalf("queue: %d %s", rec.Code, rec.Body)
	}
	id := tokenAskID(t, rec.Body.Bytes())
	var officer, kind, tier, prio, origin string
	var stored int64
	var payload string
	if err := w.pool.QueryRow(w.sys, `SELECT officer, kind, tier, priority, origin, api_token_id, payload::text FROM officer_items WHERE id = $1 AND owner_id = $2`, id, w.a.uid).
		Scan(&officer, &kind, &tier, &prio, &origin, &stored, &payload); err != nil {
		t.Fatal(err)
	}
	if officer != w.y || kind != "relay.judge" || tier != "judgement" || prio != "normal" || origin != "" || stored != keyID ||
		payload != `{"n": 1, "why": "needs judgement"}` {
		t.Fatalf("the queued item: officer %s kind %s tier %s priority %s origin %q key %d payload %s", officer, kind, tier, prio, origin, stored, payload)
	}
	// A repeat of the subject is the same item.
	rec = w.apiJSON(http.MethodPost, "/api/token-relay/queue", body, key)
	if rec.Code != http.StatusOK || tokenAskID(t, rec.Body.Bytes()) != id || !strings.Contains(rec.Body.String(), `"created":false`) {
		t.Fatalf("a repeat: %d %s; want 200, the same id %d", rec.Code, rec.Body, id)
	}
	// The queue read is THIS KEY's items only: not Y's plugin item, not an
	// item the owner queued into Y (canary), not another key's.
	if rec := w.apiJSON(http.MethodPost, "/api/officers/defs/"+w.y+"/items", `{"kind":"relay.owner","subject_key":"owner-canary"}`, full); rec.Code != http.StatusCreated {
		t.Fatalf("the owner queues a canary into Y: %d %s", rec.Code, rec.Body)
	}
	sibling, _ := w.mintRelay(t, w.a, w.x, w.y)
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"sibling-canary"}`, sibling); rec.Code != http.StatusCreated {
		t.Fatalf("a sibling key queues: %d %s", rec.Code, rec.Body)
	}
	rec = w.apiJSON(http.MethodGet, "/api/token-relay/queue", "", key)
	if got := relayItems(t, rec.Body.Bytes()); rec.Code != http.StatusOK || strings.Join(got, ",") != "wa:h-a-x:1" {
		t.Fatalf("the key's queue read: %d %v; want only the item it queued", rec.Code, got)
	}
	for _, o := range []string{w.x, w.z} {
		if all, relayed := w.itemCount(t, w.a.uid, o); all != 1 || relayed != 0 { // Y now holds the canaries too
			t.Errorf("A's officer %s: %d items, %d relayed; want its one own", o, all, relayed)
		}
	}
	for _, o := range []string{w.x, w.y, w.z} {
		if all, relayed := w.itemCount(t, w.b.uid, o); all != 1 || relayed != 0 {
			t.Errorf("B's officer %s: %d items, %d relayed; want its one own", o, all, relayed)
		}
	}
}

// TestARelayKeysQueueIsRelayKindsOnly: what the queue refuses, 400 and
// nothing queued — a kind not under relay. (a plugin.* or draft.* forgery,
// "relay." alone), an officer, tier or priority field (the route takes no
// officer: the key's is the one), a payload that is not an object, an
// empty subject. CONTROL: the same body with a relay kind is queued.
func TestARelayKeysQueueIsRelayKindsOnly(t *testing.T) {
	w := newRelayWorld(t)
	key, _ := w.mintRelay(t, w.a, w.x, w.y)
	for name, c := range map[string]struct{ body, want string }{
		"a plugin kind":           {`{"kind":"plugin.message","subject_key":"s"}`, "kind starts with relay."},
		"a draft kind":            {`{"kind":"draft.refused","subject_key":"s"}`, "kind starts with relay."},
		"relay. alone":            {`{"kind":"relay.","subject_key":"s"}`, "kind starts with relay."},
		"a prefix-like kind":      {`{"kind":"relayx.judge","subject_key":"s"}`, "kind starts with relay."},
		"a pull-request fix kind": {`{"kind":"relay.x.pr_fix","subject_key":"s"}`, "kind must not end in .pr_fix"},
		"an officer field":        {`{"kind":"relay.judge","subject_key":"s","officer":"` + w.x + `"}`, "unknown field"},
		"a tier field":            {`{"kind":"relay.judge","subject_key":"s","tier":"routine"}`, "unknown field"},
		"an array payload":        {`{"kind":"relay.judge","subject_key":"s","payload":[1]}`, "payload is one JSON object"},
		"no subject":              {`{"kind":"relay.judge","subject_key":""}`, "subject_key is 1 to 200 characters"},
	} {
		if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", c.body, key); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), c.want) {
			t.Errorf("%s: %d %s; want 400 saying %q", name, rec.Code, rec.Body, c.want)
		}
	}
	for _, o := range []string{w.x, w.y, w.z} {
		if all, _ := w.itemCount(t, w.a.uid, o); all != 1 {
			t.Errorf("officer %s has %d items after refused queues; want 1", o, all)
		}
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"s"}`, key); rec.Code != http.StatusCreated {
		t.Fatalf("control: a relay kind: %d %s", rec.Code, rec.Body)
	}
}

// TestTheOfficerRelayScopeReachesItsRoutesOnly: the key is refused 403 on
// every other route, naming what it reaches; every other credential is
// refused the relay routes — a FULL key included (explicitScopeRoutes), an
// owner-asks key, the hook token, and no credential at all. CONTROL: the
// full key reaches X's items on the admin route.
func TestTheOfficerRelayScopeReachesItsRoutesOnly(t *testing.T) {
	w := newRelayWorld(t)
	key, _ := w.mintRelay(t, w.a, w.x, w.y)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/officers/defs/" + w.x + "/items", ""},
		{http.MethodPost, "/api/officers/defs/" + w.y + "/items", `{"kind":"relay.judge","subject_key":"s"}`},
		{http.MethodGet, "/api/officers/defs/" + w.x + "/contacts/wa/h-a-x", ""},
		{http.MethodGet, "/api/whoami", ""}, {http.MethodGet, "/api/tasks", ""},
	} {
		rec := w.apiJSON(c.method, c.path, c.body, key)
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "an officer-relay token reaches only GET /api/token-relay/items") {
			t.Errorf("the relay key on %s %s: %d %.200s; want 403 naming what it reaches", c.method, c.path, rec.Code, rec.Body)
		}
	}
	// Another narrow scope's own route answers in THAT scope's words.
	if rec := w.apiJSON(http.MethodPost, "/api/token-asks", `{"question":"x"}`, key); rec.Code != http.StatusForbidden ||
		!strings.Contains(rec.Body.String(), "take an owner-asks token") {
		t.Errorf("the relay key on POST /api/token-asks: %d %.200s; want 403", rec.Code, rec.Body)
	}
	full := w.apiTokens[w.a.uid]
	if rec := w.apiJSON(http.MethodGet, "/api/officers/defs/"+w.x+"/items", "", full); rec.Code != http.StatusOK {
		t.Fatalf("control: the full key on X's items: %d", rec.Code)
	}
	asks, _ := w.mintFor(t, w.a, "asks", apitokens.ScopeOwnerAsks)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/token-relay/items", ""}, {http.MethodGet, "/api/token-relay/contacts", ""}, {http.MethodGet, "/api/token-relay/contacts/wa/h-a-x", ""},
		{http.MethodGet, "/api/token-relay/templates", ""}, {http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"s"}`},
		{http.MethodGet, "/api/token-relay/queue", ""},
	} {
		if rec := w.apiJSON(c.method, c.path, c.body, full); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "take an officer-relay token") {
			t.Errorf("a FULL key on %s %s: %d %.200s; want 403", c.method, c.path, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(c.method, c.path, c.body, asks); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "take an officer-relay token") {
			t.Errorf("an owner-asks key on %s %s: %d %.200s; want 403", c.method, c.path, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(c.method, c.path, c.body, isoHookToken); rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "take an officer-relay access key") {
			t.Errorf("the hook token on %s %s: %d %.200s; want 403", c.method, c.path, rec.Code, rec.Body)
		}
		if rec := w.apiJSON(c.method, c.path, c.body, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("no credential on %s %s: %d; want 401", c.method, c.path, rec.Code)
		}
	}
	for _, o := range []string{w.x, w.y, w.z} {
		if all, _ := w.itemCount(t, w.a.uid, o); all != 1 {
			t.Errorf("officer %s has %d items after refused calls; want 1", o, all)
		}
	}
}

// TestARelayKeyNeverReachesAnotherKeysOfficers: two keys of ONE owner bound
// to different pairs, and B's key bound to B's officers of the same ids.
// Each key's reads and queue are its own pair's: K2 (Z, X) queues into X and
// reads Z, never Y; B's key reads and queues B's officers only; K1 cannot
// queue into its READ officer X (its queue officer is Y, whatever it asks).
func TestARelayKeyNeverReachesAnotherKeysOfficers(t *testing.T) {
	w := newRelayWorld(t)
	k1, _ := w.mintRelay(t, w.a, w.x, w.y)
	k2, _ := w.mintRelay(t, w.a, w.z, w.x)
	kb, _ := w.mintRelay(t, w.b, w.x, w.y)
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/items", "", k2); strings.Join(relayItems(t, rec.Body.Bytes()), ",") != "msg-a-"+w.z {
		t.Fatalf("K2 (Z, X) reads: %s; want Z's only", rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/items", "", kb); strings.Join(relayItems(t, rec.Body.Bytes()), ",") != "msg-b-"+w.x {
		t.Fatalf("B's key reads: %s; want B's X only", rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts/wa/h-a-x", "", kb); rec.Code != http.StatusNotFound {
		t.Fatalf("B's key reads A's X's person: %d %s; want 404", rec.Code, rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts", "", kb); !strings.Contains(rec.Body.String(), `"handle":"h-b-x"`) ||
		strings.Contains(rec.Body.String(), `"handle":"h-a-`) {
		t.Fatalf("B's key's contact list: %s; want B's X's people only", rec.Body)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/contacts", "", k2); !strings.Contains(rec.Body.String(), `"handle":"h-a-z"`) ||
		strings.Contains(rec.Body.String(), `"handle":"h-a-x"`) {
		t.Fatalf("K2's contact list: %s; want Z's people only", rec.Body)
	}
	for name, k := range map[string]string{"K1": k1, "K2": k2, "B": kb} {
		if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"from-`+name+`"}`, k); rec.Code != http.StatusCreated {
			t.Fatalf("%s queues: %d %s", name, rec.Code, rec.Body)
		}
	}
	// K1 queued into A's Y, K2 into A's X, B's key into B's Y — and nothing else moved.
	for _, c := range []struct {
		owner   int64
		officer string
		relayed int
	}{{w.a.uid, w.x, 1}, {w.a.uid, w.y, 1}, {w.a.uid, w.z, 0}, {w.b.uid, w.x, 0}, {w.b.uid, w.y, 1}, {w.b.uid, w.z, 0}} {
		if _, relayed := w.itemCount(t, c.owner, c.officer); relayed != c.relayed {
			t.Errorf("user %d's officer %s: %d relayed items; want %d", c.owner, c.officer, relayed, c.relayed)
		}
	}
	var sub string
	if err := w.pool.QueryRow(w.sys, `SELECT subject_key FROM officer_items WHERE owner_id = $1 AND officer = $2 AND api_token_id IS NOT NULL`, w.a.uid, w.x).Scan(&sub); err != nil || sub != "from-K2" {
		t.Fatalf("the relay item in A's X: %q (%v); want K2's", sub, err)
	}
	if rec := w.apiJSON(http.MethodGet, "/api/token-relay/queue", "", k1); strings.Join(relayItems(t, rec.Body.Bytes()), ",") != "from-K1" {
		t.Fatalf("K1's queue: %s; want only K1's own item in A's Y", rec.Body)
	}
}

// TestARelayKeyQueuesAtMost48ADay: the per-key cap. 48 new items in 24
// hours are queued; the 49th is 429 with its sentence and writes nothing; a
// repeat of a live subject is refused too once the cap is reached. Another
// key of the same owner is not held back by it; and once the key's oldest
// item is older than 24 hours, it queues again.
func TestARelayKeyQueuesAtMost48ADay(t *testing.T) {
	w := newRelayWorld(t)
	key, keyID := w.mintRelay(t, w.a, w.x, w.y)
	for i := 1; i <= 48; i++ {
		if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"s`+strconv.Itoa(i)+`"}`, key); rec.Code != http.StatusCreated {
			t.Fatalf("item %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"s49"}`, key)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "this key has queued 48 items in the last 24 hours, its cap") {
		t.Fatalf("the 49th: %d %s; want 429", rec.Code, rec.Body)
	}
	if _, relayed := w.itemCount(t, w.a.uid, w.y); relayed != 48 {
		t.Fatalf("%d relayed items after the 49th; want 48", relayed)
	}
	other, _ := w.mintRelay(t, w.a, w.x, w.y)
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"other-1"}`, other); rec.Code != http.StatusCreated {
		t.Fatalf("another key of the same owner: %d %s; want 201", rec.Code, rec.Body)
	}
	// The window rolls: the key's oldest item moved past 24 hours frees one.
	if _, err := w.pool.Exec(w.sys, `UPDATE officer_items SET created_at = created_at - interval '25 hours'
		WHERE id = (SELECT min(id) FROM officer_items WHERE api_token_id = $1)`, keyID); err != nil {
		t.Fatal(err)
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", `{"kind":"relay.judge","subject_key":"s49"}`, key); rec.Code != http.StatusCreated {
		t.Fatalf("after the oldest left the window: %d %s; want 201", rec.Code, rec.Body)
	}
}

// TestARelayPayloadIsBoundedAt240KiB: one relay item carries a batch of
// judgement contexts. A payload of exactly 240 KiB (245760 bytes) is queued;
// one byte more is 400 naming the bound, and nothing is queued.
func TestARelayPayloadIsBoundedAt240KiB(t *testing.T) {
	w := newRelayWorld(t)
	key, _ := w.mintRelay(t, w.a, w.x, w.y)
	payload := func(n int) string { // a JSON object of exactly n bytes
		return `{"p":"` + strings.Repeat("a", n-len(`{"p":""}`)) + `"}`
	}
	body := func(n int, subject string) string {
		return `{"kind":"relay.batch","subject_key":"` + subject + `","payload":` + payload(n) + `}`
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", body(245760, "at"), key); rec.Code != http.StatusCreated {
		t.Fatalf("a 245760-byte payload: %d %.300s; want 201", rec.Code, rec.Body)
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", body(245761, "over"), key); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "payload is one JSON object of at most 240 KiB (245760 bytes)") {
		t.Fatalf("a 245761-byte payload: %d %.300s; want 400 naming the bound", rec.Code, rec.Body)
	}
	if _, relayed := w.itemCount(t, w.a.uid, w.y); relayed != 1 {
		t.Fatalf("%d relayed items; want 1", relayed)
	}
}

// TestARelayKeyNeverDedupesOntoAnotherKeysItem: a repeat dedupes only onto
// the key's OWN live item. K2 posting K1's live subject, or the owner's, is
// 409 with nothing queued and no id; K1's own repeat is 200 created:false
// with its id.
func TestARelayKeyNeverDedupesOntoAnotherKeysItem(t *testing.T) {
	w := newRelayWorld(t)
	k1, _ := w.mintRelay(t, w.a, w.x, w.y)
	k2, _ := w.mintRelay(t, w.a, w.x, w.y)
	full := w.apiTokens[w.a.uid]
	body := `{"kind":"relay.judge","subject_key":"wa:shared"}`
	rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", body, k1)
	if rec.Code != http.StatusCreated {
		t.Fatalf("K1 queues: %d %s", rec.Code, rec.Body)
	}
	id := tokenAskID(t, rec.Body.Bytes())
	if rec := w.apiJSON(http.MethodPost, "/api/officers/defs/"+w.y+"/items", `{"kind":"relay.judge","subject_key":"wa:owners"}`, full); rec.Code != http.StatusCreated {
		t.Fatalf("the owner queues: %d %s", rec.Code, rec.Body)
	}
	for name, b := range map[string]string{"K1's live subject": body, "the owner's live subject": `{"kind":"relay.judge","subject_key":"wa:owners"}`} {
		rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", b, k2)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "exists that this key did not queue") || strings.Contains(rec.Body.String(), `"id"`) {
			t.Errorf("K2 posts %s: %d %s; want 409 naming no id", name, rec.Code, rec.Body)
		}
	}
	if rec := w.apiJSON(http.MethodPost, "/api/token-relay/queue", body, k1); rec.Code != http.StatusOK || tokenAskID(t, rec.Body.Bytes()) != id ||
		!strings.Contains(rec.Body.String(), `"created":false`) {
		t.Fatalf("K1's own repeat: %d %s; want 200, created:false, id %d", rec.Code, rec.Body, id)
	}
	if all, relayed := w.itemCount(t, w.a.uid, w.y); all != 3 || relayed != 1 {
		t.Fatalf("Y: %d items, %d relayed; want 3 (its own, K1's, the owner's) and 1", all, relayed)
	}
}

// TestARelayKeysReadsAreClampedAt100: the items and queue reads answer at
// most 100 items whatever limit asks (a larger limit is clamped, not
// refused); a smaller limit is honoured.
func TestARelayKeysReadsAreClampedAt100(t *testing.T) {
	w := newRelayWorld(t)
	key, keyID := w.mintRelay(t, w.a, w.x, w.y)
	if _, err := w.pool.Exec(w.sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key)
		SELECT $1, $2, 'plugin.message', 'bulk-' || g FROM generate_series(1, 120) g`, w.a.uid, w.x); err != nil {
		t.Fatal(err)
	}
	if _, err := w.pool.Exec(w.sys, `INSERT INTO officer_items (owner_id, officer, kind, subject_key, api_token_id)
		SELECT $1, $2, 'relay.judge', 'bulk-' || g, $3 FROM generate_series(1, 120) g`, w.a.uid, w.y, keyID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		path string
		want int
	}{
		{"/api/token-relay/items?limit=500", 100}, {"/api/token-relay/items", 100}, {"/api/token-relay/items?limit=5", 5},
		{"/api/token-relay/queue?limit=200", 100}, {"/api/token-relay/queue", 100}, {"/api/token-relay/queue?limit=7", 7},
	} {
		rec := w.apiJSON(http.MethodGet, c.path, "", key)
		if got := len(relayItems(t, rec.Body.Bytes())); rec.Code != http.StatusOK || got != c.want {
			t.Errorf("%s: %d, %d items; want 200 and %d", c.path, rec.Code, got, c.want)
		}
	}
}
