package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// A machine's request for an OFFICER-RELAY key (token_request.go, migration
// 0232): bound at request time to two of the owner's built-in officers. Every
// expected value is a literal.

const (
	relayReqRead  = "inbox:relayreq"
	relayReqQueue = "inbox-judge:relayreq"
)

// relayReqRig is a key-request rig whose owner defines relayReqRead and
// relayReqQueue in the built-in store.
func newRelayReqRig(t *testing.T) (*tokReqRig, *builtin.Store) {
	t.Helper()
	r := newTokReqRig(t)
	store := builtin.NewStore(r.pool)
	r.s.EnableOfficerStore(store)
	ctx := asUser(r.uid)
	for _, typ := range []string{"inbox", "inbox-judge"} {
		if err := store.PutType(ctx, r.uid, builtin.Type{Key: typ, Name: typ, Charter: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	for _, o := range []string{relayReqRead, relayReqQueue} {
		if err := store.PutDef(ctx, r.uid, builtin.Def{Officer: o, Enabled: true, Mode: "shadow"}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = r.pool.Exec(sys, `DELETE FROM officer_items WHERE owner_id = $1`, r.uid)
		_, _ = r.pool.Exec(sys, `DELETE FROM officer_defs WHERE owner_id = $1`, r.uid)
		_, _ = r.pool.Exec(sys, `DELETE FROM officer_types WHERE owner_id = $1`, r.uid)
	})
	return r, store
}

// cardCount is how many asks the owner has.
func (r *tokReqRig) cardCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE owner_id = $1`, r.uid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestAnOfficerRelayKeyIsRequestedBoundToTwoOfficers: the whole flow. The
// request names a read and a queue officer; the card names both in plain
// words; the phone's Confirm approves it; the collected key is stored bound
// to exactly those two officers (read and queue NOT swapped), and the
// authenticated key carries them.
func TestAnOfficerRelayKeyIsRequestedBoundToTwoOfficers(t *testing.T) {
	r, _ := newRelayReqRig(t)
	w := r.file(r.mt, `{"scope":"officer-relay","name":"zavria-inbox-relay","read_officer":"`+relayReqRead+`","queue_officer":"`+relayReqQueue+`"}`)
	var req filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &req) != nil || req.Card == 0 {
		t.Fatalf("file an officer-relay request: %d %s", w.Code, w.Body)
	}
	card := r.status(t, r.uid, req.Card)
	if card.StepUp == nil || card.StepUp.Title != "Allow an officer relay key?" ||
		card.StepUp.Why != "build-box asks for a key that can only read officer inbox:relayreq's items, contacts and approved templates, "+
			"and queue items for officer inbox-judge:relayreq. Allow?" {
		t.Fatalf("the card: %+v", card.StepUp)
	}
	if !strings.HasPrefix(card.StepUp.Preview, "It can read officer inbox:relayreq's items, contacts and approved templates, "+
		"and queue relay items (at most 48 a day) for officer inbox-judge:relayreq, and nothing else.\n") {
		t.Fatalf("the card's first line: %q", card.StepUp.Preview)
	}
	r.decide(t, req.Card, hostDecisionConfirm)
	code, out := r.collect(r.mt, req.ID, req.Secret)
	tok, _ := out["token"].(string)
	if code != http.StatusOK || out["scope"] != "officer-relay" || !apitokens.ShapeOK(tok) {
		t.Fatalf("the collect: %d %v", code, out)
	}
	var read, queue string
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT relay_read_officer, relay_queue_officer FROM api_tokens WHERE token_hash = $1`,
		apitokens.Hash(tok)).Scan(&read, &queue); err != nil {
		t.Fatal(err)
	}
	if read != relayReqRead || queue != relayReqQueue {
		t.Fatalf("the stored binding: read %q queue %q; want %q, %q", read, queue, relayReqRead, relayReqQueue)
	}
	got, err := r.tokens.Authenticate(authz.System(context.Background()), tok)
	raw, _ := json.Marshal(got)
	if err != nil || got.Scope != "officer-relay" || !strings.Contains(string(raw), `"relayReadOfficer":"inbox:relayreq","relayQueueOfficer":"inbox-judge:relayreq"`) {
		t.Fatalf("the authenticated key: %s (%v)", raw, err)
	}
}

// TestAnOfficerRelayRequestNamingBadOfficersIsRefused: refused at the
// filing (400), with no card and no key: an officer the owner does not
// define, the same officer twice, a missing one, a formatting character in
// one, and officers on another scope. CONTROL: the good request files a card.
func TestAnOfficerRelayRequestNamingBadOfficersIsRefused(t *testing.T) {
	r, _ := newRelayReqRig(t)
	for name, c := range map[string]struct{ body, want string }{
		"an officer the owner does not define": {`{"scope":"officer-relay","read_officer":"inbox:nobody","queue_officer":"` + relayReqQueue + `"}`,
			"must each be one of your built-in officers"},
		"no such queue officer": {`{"scope":"officer-relay","read_officer":"` + relayReqRead + `","queue_officer":"inbox-judge:nobody"}`,
			"must each be one of your built-in officers"},
		"the same officer twice": {`{"scope":"officer-relay","read_officer":"` + relayReqRead + `","queue_officer":"` + relayReqRead + `"}`,
			"names read_officer and a different queue_officer"},
		"no queue officer": {`{"scope":"officer-relay","read_officer":"` + relayReqRead + `"}`, "names read_officer and a different queue_officer"},
		"a bidi override in an officer id": {`{"scope":"officer-relay","read_officer":"` + relayReqRead + "‮" + `","queue_officer":"` + relayReqQueue + `"}`,
			"names read_officer and a different queue_officer"},
		"officers on a task-delivery request": {`{"scope":"task-delivery","read_officer":"` + relayReqRead + `","queue_officer":"` + relayReqQueue + `"}`,
			"no other key names officers"},
	} {
		w := r.file(r.mt, c.body)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), c.want) {
			t.Errorf("%s: %d %s; want 400 saying %q", name, w.Code, w.Body, c.want)
		}
	}
	if n := r.cardCount(t); n != 0 {
		t.Fatalf("%d cards filed by refused requests", n)
	}
	if w := r.file(r.mt, `{"scope":"officer-relay","read_officer":"`+relayReqRead+`","queue_officer":"`+relayReqQueue+`"}`); w.Code != http.StatusCreated {
		t.Fatalf("control: the good request: %d %s", w.Code, w.Body)
	}
}

// TestAnOfficerDeletedBeforeTheConfirmApprovesNothing: the officers must
// exist when the card is CONFIRMED too. The queue officer deleted after the
// filing: the Confirm approves nothing, and the collect gets no key.
func TestAnOfficerDeletedBeforeTheConfirmApprovesNothing(t *testing.T) {
	r, store := newRelayReqRig(t)
	w := r.file(r.mt, `{"scope":"officer-relay","read_officer":"`+relayReqRead+`","queue_officer":"`+relayReqQueue+`"}`)
	var req filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &req) != nil {
		t.Fatalf("file: %d %s", w.Code, w.Body)
	}
	if err := store.DeleteDef(asUser(r.uid), r.uid, relayReqQueue); err != nil {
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
