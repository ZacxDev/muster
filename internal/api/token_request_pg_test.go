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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/mirror"
)

// A NARROW KEY REQUESTED BY A MACHINE AND APPROVED ON THE OWNER'S PHONE
// (token_request.go), over Postgres, the GoTrue session tier, a paired phone
// with a step-up key and the machine port. Every expectation is a literal
// (the routes, the card's words, the scopes, the audit actions), so the file
// runs against the commit before the feature too: there the routes do not
// exist and every test fails — the red half of the PR's matrix.

const (
	tokReqPath   = "/mirror/token-requests"
	tokReqHost   = "build-box"
	tokReqPushEP = "https://" + devNtfyHost + "/upTokReq1?up=1"
)

// tokReqRig is one owner with a keyed phone registered for push, personal
// tokens and mirror tokens on, and a mirror token for host tokReqHost.
type tokReqRig struct {
	*actionRig
	tokens *apitokens.PGStore
	mt     string // the host's mirror token
}

func newTokReqRig(t *testing.T) *tokReqRig {
	t.Helper()
	r := &tokReqRig{actionRig: &actionRig{}}
	a := r.actionRig
	a.deviceRig = newDeviceRig(t, func(ext *Extensions, pool *pgxpool.Pool) {
		a.attn = attention.NewPG(pool)
		ext.Attention = a.attn
		r.tokens = apitokens.NewPG(pool)
		ext.APITokens = r.tokens
		ext.MirrorTokens = mirror.NewPG(pool)
	})
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		for _, q := range []string{`DELETE FROM attention_asks WHERE owner_id = $1`, `DELETE FROM api_tokens WHERE user_id = $1`,
			`DELETE FROM mirror_tokens WHERE owner_id = $1`} {
			_, _ = a.pool.Exec(bg, q, a.uid)
		}
	})
	a.key, a.tok, a.dev = a.pairKeyedAs(t, "keyed phone", devices.KeyBiometric)
	reg := `{"endpoint":"` + tokReqPushEP + `","p256dh":"BPk","auth":"au"}`
	if w := a.call(a.edge, "PUT", devicePushPath, a.tok, reg); w.Code != http.StatusOK {
		t.Fatalf("push register: %d %s", w.Code, w.Body.String())
	}
	r.mt = r.mirrorToken(t, tokReqHost)
	return r
}

// mirrorToken mints the owner a mirror token for host.
func (r *tokReqRig) mirrorToken(t *testing.T, host string) string {
	t.Helper()
	tok, _, err := mirror.NewPG(r.pool).CreateToken(asUser(r.uid), host)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// file is POST /mirror/token-requests with bearer and body.
func (r *tokReqRig) file(bearer, body string) *httptest.ResponseRecorder {
	return r.call(r.mach, "POST", tokReqPath, bearer, body)
}

type filedReq struct {
	ID     int64  `json:"id"`
	Secret string `json:"secret"`
	Status string `json:"status"`
	Card   int64  `json:"card"`
}

// mustFile files a task-delivery request with the host's token.
func (r *tokReqRig) mustFile(t *testing.T) filedReq {
	t.Helper()
	w := r.file(r.mt, `{"scope":"task-delivery","name":"delivery key"}`)
	var out filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.ID == 0 || out.Secret == "" || out.Card == 0 {
		t.Fatalf("file a request: %d %s", w.Code, w.Body)
	}
	return out
}

// collect is POST /mirror/token-requests/{id}/collect.
func (r *tokReqRig) collect(bearer string, id int64, secret string) (int, map[string]any) {
	b, _ := json.Marshal(map[string]string{"secret": secret})
	w := r.call(r.mach, "POST", tokReqPath+"/"+strconv.FormatInt(id, 10)+"/collect", bearer, string(b))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

// decide answers card on the paired phone, signed.
func (r *tokReqRig) decide(t *testing.T, card int64, answer string) {
	t.Helper()
	nonce, msg := r.challenge(t, r.tok, actionAskAnswer, card, &answer)
	if code, body := r.act(t, r.tok, "answer", card, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg), "answer": answer}); code != http.StatusOK {
		t.Fatalf("the phone's %s: %d %s", answer, code, body)
	}
}

// liveTokens is how many of the owner's api_tokens rows exist.
func (r *tokReqRig) tokenRows(t *testing.T) int {
	t.Helper()
	var n int
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM api_tokens WHERE user_id = $1`, r.uid).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// audits is the owner's audit actions about request id, in order.
func (r *tokReqRig) audits(t *testing.T, object string) []string {
	t.Helper()
	rows, err := r.pool.Query(authz.System(context.Background()), `SELECT action FROM audit_log WHERE user_id = $1 AND object = $2 ORDER BY id`, r.uid, object)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			t.Fatal(err)
		}
		out = append(out, a)
	}
	return out
}

// TestATokenRequestIsConfirmedOnThePhoneAndCollectedOnce: the whole flow. A
// request files a step-up card — its words name the machine and what the key
// can do — pushed to the phone with Confirm and Refuse; nothing is minted
// while it waits. The phone's signed Confirm approves it; the requester
// collects a task-delivery key ONCE with its secret and the same mirror
// token (a wrong secret, and another token of the same owner, are 404); a
// second collect gets nothing. Only the key's sha256 is stored, the key reaches
// only the task-delivery routes, the token list says how it was minted, and
// every step is an audit row.
func TestATokenRequestIsConfirmedOnThePhoneAndCollectedOnce(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	if req.Status != "pending" {
		t.Fatalf("a new request's status: %q", req.Status)
	}
	card := r.status(t, r.uid, req.Card)
	if card.StepUp == nil || card.Status != attention.Open || card.StepUp.Title != "Allow a task delivery key?" ||
		card.StepUp.Why != "build-box asks for a key that can only add files, comments and status to your tasks. Allow?" {
		t.Fatalf("the card: %+v %+v", card, card.StepUp)
	}
	if strings.Join(card.Options, "|") != "Confirm|Refuse" {
		t.Fatalf("the card's options: %v", card.Options)
	}
	r.s.WaitForPushes()
	pushed := ""
	r.pusher.mu.Lock()
	for i, e := range r.pusher.sent {
		if e == tokReqPushEP && strings.Contains(r.pusher.bodies[i], "Allow a task delivery key?") {
			pushed = r.pusher.bodies[i]
		}
	}
	r.pusher.mu.Unlock()
	if !strings.Contains(pushed, `"Confirm"`) || !strings.Contains(pushed, `"Refuse"`) {
		t.Fatalf("the phone's push carries no Confirm and Refuse: %q", pushed)
	}
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusAccepted || out["status"] != "pending" {
		t.Fatalf("a collect before the card is answered: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) minted before the Confirm", n)
	}
	r.decide(t, req.Card, hostDecisionConfirm)

	if code, out := r.collect(r.mt, req.ID, req.Secret+"x"); code != http.StatusNotFound {
		t.Fatalf("a collect with a wrong secret: %d %v", code, out)
	}
	other := r.mirrorToken(t, "other-box")
	if code, out := r.collect(other, req.ID, req.Secret); code != http.StatusNotFound {
		t.Fatalf("a collect with another machine's token of the same owner: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) minted by refused collects", n)
	}
	code, out := r.collect(r.mt, req.ID, req.Secret)
	tok, _ := out["token"].(string)
	if code != http.StatusOK || out["status"] != "collected" || out["scope"] != "task-delivery" || !apitokens.ShapeOK(tok) {
		t.Fatalf("the collect: %d %v", code, out)
	}
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "collected" || out["token"] != nil {
		t.Fatalf("a second collect: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 1 {
		t.Fatalf("%d keys after two collects, want 1", n)
	}
	// Only its sha256 is stored, and it is the key's.
	var stored []byte
	var approvedFor string
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT token_hash, approved_for FROM api_tokens WHERE user_id = $1`, r.uid).
		Scan(&stored, &approvedFor); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(apitokens.Hash(tok)) || approvedFor != tokReqHost {
		t.Fatalf("the stored key: hash matches %v, approved_for %q", string(stored) == string(apitokens.Hash(tok)), approvedFor)
	}
	// The key reaches the task-delivery routes and nothing else.
	if w := r.call(r.mach, "GET", "/api/whoami", tok, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "a task-delivery token reaches only") {
		t.Fatalf("whoami with the key: %d %s", w.Code, w.Body)
	}
	if w := r.call(r.mach, "GET", "/api/tokens", tok, ""); w.Code != http.StatusForbidden {
		t.Fatalf("the token list with the key: %d %s", w.Code, w.Body)
	}
	if w := r.call(r.mach, "POST", "/api/tasks/1/comments", tok, `{"body":"hi"}`); w.Code == http.StatusUnauthorized ||
		strings.Contains(w.Body.String(), "a task-delivery token reaches only") {
		t.Fatalf("a task comment with the key was refused at the door: %d %s", w.Code, w.Body)
	}
	// The list says how it was minted.
	list, err := r.tokens.List(asUser(r.uid))
	if err != nil || len(list) != 1 || list[0].ApprovedFor != tokReqHost || list[0].Scope != "task-delivery" {
		t.Fatalf("the token list: %+v %v", list, err)
	}
	if list[0].ApprovedVia != "phone" {
		t.Fatalf("approved via %q, want phone", list[0].ApprovedVia)
	}
	if got := TokenApprovedForText(list[0]); got != "Approved on your phone for build-box" {
		t.Fatalf("the list's words: %q", got)
	}
	reqObj := "api_token_request:" + strconv.FormatInt(req.ID, 10)
	if got := strings.Join(r.audits(t, reqObj), ","); got != "api_token_request.filed,api_token_request.approved,api_token_request.collected" {
		t.Fatalf("the request's audit rows: %s", got)
	}
	if got := strings.Join(r.audits(t, "ask:"+strconv.FormatInt(req.Card, 10)), ","); got != "stepup.decided" {
		t.Fatalf("the card's audit rows: %s", got)
	}
	if got := strings.Join(r.audits(t, "api_token:"+strconv.FormatInt(list[0].ID, 10)), ","); got != "api_token.create" {
		t.Fatalf("the key's audit rows: %s", got)
	}
}

// TestARefusedTokenRequestMintsNothing: the phone's Refuse ends the request;
// the requester's collect is told so and no key exists.
func TestARefusedTokenRequestMintsNothing(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	r.decide(t, req.Card, hostDecisionRefuse)
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "refused" || out["token"] != nil {
		t.Fatalf("a collect after the Refuse: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) after a Refuse", n)
	}
	if got := strings.Join(r.audits(t, "api_token_request:"+strconv.FormatInt(req.ID, 10)), ","); got != "api_token_request.filed,api_token_request.refused" {
		t.Fatalf("the request's audit rows: %s", got)
	}
}

// TestAnExpiredTokenRequestMintsNothing: a card confirmed after the request's
// window approves nothing, and a key approved but not collected within its
// window is gone.
func TestAnExpiredTokenRequestMintsNothing(t *testing.T) {
	r := newTokReqRig(t)
	clock := time.Now()
	r.s.tokenRequests.now = func() time.Time { return clock }

	late := r.mustFile(t)
	clock = clock.Add(10*time.Minute + time.Second)
	r.decide(t, late.Card, hostDecisionConfirm)
	if code, out := r.collect(r.mt, late.ID, late.Secret); code != http.StatusGone || out["status"] != "expired" {
		t.Fatalf("a request confirmed after its window: %d %v", code, out)
	}

	slow := r.mustFile(t)
	r.decide(t, slow.Card, hostDecisionConfirm)
	clock = clock.Add(10*time.Minute + time.Second)
	if code, out := r.collect(r.mt, slow.ID, slow.Secret); code != http.StatusGone || out["status"] != "expired" {
		t.Fatalf("a key collected after its window: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) from expired requests", n)
	}
}

// TestASignOutEverywhereAfterTheConfirmMintsNothing: an approval at or before
// the owner's session cutoff is refused at the collect.
func TestASignOutEverywhereAfterTheConfirmMintsNothing(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	r.decide(t, req.Card, hostDecisionConfirm)
	if _, err := r.pool.Exec(authz.System(context.Background()), `UPDATE users SET sessions_not_before = now() + interval '2 seconds' WHERE id = $1`, r.uid); err != nil {
		t.Fatal(err)
	}
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "refused" {
		t.Fatalf("a collect after a sign-out everywhere: %d %v", code, out)
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) after a sign-out everywhere", n)
	}
}

// TestOnlyATaskDeliveryKeyCanBeRequested: 🔴 the scope allowlist. A full
// key, every other scope, an empty one and an unknown one are refused when
// the request is filed — 400, no card, nothing asked of the owner. CONTROL:
// task-delivery is filed.
func TestOnlyATaskDeliveryKeyCanBeRequested(t *testing.T) {
	r := newTokReqRig(t)
	for _, scope := range []string{"full", "", "summary", "agent-create", "account-usage", "content-sets", "no-such-scope"} {
		w := r.file(r.mt, `{"scope":"`+scope+`"}`)
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "only a task-delivery, an owner-asks, an officer-relay or an officer-items-read key can be requested") {
			t.Errorf("scope %q: %d %s, want 400", scope, w.Code, w.Body)
		}
	}
	var cards int
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE owner_id = $1`, r.uid).Scan(&cards); err != nil {
		t.Fatal(err)
	}
	if cards != 0 {
		t.Fatalf("%d card(s) filed for refused scopes", cards)
	}
	r.mustFile(t)
}

// TestAnOwnerAsksKeyCanBeRequestedAndItsCardSaysWhatItReaches: owner-asks is
// the second phone-approvable scope (migration 0226). Its card is ITS OWN
// words — the title, the why and the fixed first line — never the
// task-delivery card's, which would tell the owner the key can do something
// else than it can.
func TestAnOwnerAsksKeyCanBeRequestedAndItsCardSaysWhatItReaches(t *testing.T) {
	r := newTokReqRig(t)
	w := r.file(r.mt, `{"scope":"owner-asks","name":"zavria-account-health"}`)
	var out filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Card == 0 {
		t.Fatalf("file an owner-asks request: %d %s", w.Code, w.Body)
	}
	var q string
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT question FROM attention_asks WHERE id = $1`, out.Card).Scan(&q); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Allow a key that asks you?", "asks for a key that can only ask you questions and keep its own pages. Allow?",
		"It can ask you questions, read back and withdraw its own questions, and create and update its own pages, and nothing else.",
		"Key name (the machine's words): zavria-account-health"} {
		if !strings.Contains(q, want) {
			t.Errorf("the owner-asks card lacks %q:\n%s", want, q)
		}
	}
	if strings.Contains(q, "files") || strings.Contains(q, "task delivery") {
		t.Errorf("the owner-asks card names what a task-delivery key does:\n%s", q)
	}
}

// TestOnlyAPersonsMirrorTokenCanRequestAKey: who may ask. The shared hook
// secret, a personal token (even a full one), a paired phone's credential and
// a team host's mirror token are refused; a person's mirror token is the
// CONTROL that files.
func TestOnlyAPersonsMirrorTokenCanRequestAKey(t *testing.T) {
	r := newTokReqRig(t)
	body := `{"scope":"task-delivery"}`
	full, _, err := r.tokens.Create(asUser(r.uid), "full", 0, apitokens.ScopeFull)
	if err != nil {
		t.Fatal(err)
	}
	for name, cred := range map[string]string{"the hook secret": gtHook, "a full personal token": full, "a device credential": r.tok, "none": ""} {
		if w := r.file(cred, body); w.Code != http.StatusUnauthorized {
			t.Errorf("%s: %d %s, want 401", name, w.Code, w.Body)
		}
	}
	sys := authz.System(context.Background())
	var team int64
	if err := r.pool.QueryRow(sys, `INSERT INTO users (kind, role, display_name) VALUES ('team', 'member', 'tokreq-team') RETURNING id`).Scan(&team); err != nil {
		t.Fatal(err)
	}
	teamTok, err := mirror.NewToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.pool.Exec(sys, `INSERT INTO mirror_tokens (owner_id, host, token_hash) VALUES ($1, 'team-box', $2)`, team, mirror.HashToken(teamTok)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(authz.System(context.Background()), `DELETE FROM mirror_tokens WHERE owner_id = $1`, team)
		_, _ = r.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, team)
	})
	if w := r.file(teamTok, body); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "a team has no phone") {
		t.Errorf("a team host's token: %d %s, want 403", w.Code, w.Body)
	}
	r.mustFile(t)
}

// TestTokenRequestsAreRateLimited: at most three open at once, six an hour.
func TestTokenRequestsAreRateLimited(t *testing.T) {
	r := newTokReqRig(t)
	var open []filedReq
	for range 3 {
		open = append(open, r.mustFile(t))
	}
	if w := r.file(r.mt, `{"scope":"task-delivery"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a fourth open request: %d %s", w.Code, w.Body)
	}
	// The limit is the machine's: another machine of the same owner still
	// files, up to the owner's ceiling of six open.
	second := r.mirrorToken(t, "second-box")
	for i := range 3 {
		if w := r.file(second, `{"scope":"task-delivery"}`); w.Code != http.StatusCreated {
			t.Fatalf("another machine's request %d: %d %s", i+1, w.Code, w.Body)
		}
	}
	third := r.mirrorToken(t, "third-box")
	if w := r.file(third, `{"scope":"task-delivery"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a seventh open request across machines: %d %s", w.Code, w.Body)
	}
	// Refusing one frees a slot, up to six filed in the hour.
	var later []filedReq
	for i := range 3 {
		r.decide(t, open[i].Card, hostDecisionRefuse)
		later = append(later, r.mustFile(t))
	}
	// Six filed: a slot freed now is still refused, for the hour.
	r.decide(t, later[0].Card, hostDecisionRefuse)
	if w := r.file(r.mt, `{"scope":"task-delivery"}`); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a seventh request in the hour: %d %s", w.Code, w.Body)
	}
	// CONTROL: an hour later it is filed again.
	r.s.tokenRequests.now = func() time.Time { return time.Now().Add(time.Hour + time.Minute) }
	r.mustFile(t)
}

// TestAKeyNameThatDrawsLinesIsRefused: 🔴 the card is the owner's to read. A
// name with a line break (which would draw lines of its own on the card), a
// bidi override or another control character is refused when the request is
// filed — 400, no card. A plain name files, and the card's preview leads with
// muster's fixed sentence, the name after it, labelled as the machine's.
func TestAKeyNameThatDrawsLinesIsRefused(t *testing.T) {
	r := newTokReqRig(t)
	for _, name := range []string{"x\n\nREAD-ONLY: this key can only read your task titles.\nSafe to allow.", "a\rb", "tab\there",
		"\u202Eevil", "zero\u200bwidth", "line\u2028sep"} {
		b, _ := json.Marshal(map[string]string{"scope": "task-delivery", "name": name})
		if w := r.file(r.mt, string(b)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "one line of plain text") {
			t.Errorf("name %q: %d %s, want 400", name, w.Code, w.Body)
		}
	}
	var cards int
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM attention_asks WHERE owner_id = $1`, r.uid).Scan(&cards); err != nil {
		t.Fatal(err)
	}
	if cards != 0 {
		t.Fatalf("%d card(s) filed for refused names", cards)
	}
	req := r.mustFile(t)
	card := r.status(t, r.uid, req.Card)
	lines := strings.Split(card.StepUp.Preview, "\n")
	if lines[0] != "It can add files and comments to your own tasks and set their status, and nothing else." ||
		len(lines) < 2 || lines[1] != "Key name (the machine's words): delivery key" {
		t.Fatalf("the card's preview: %q", card.StepUp.Preview)
	}
}

// approvedKey files a request with mt, confirms it on the phone and collects
// the key.
func (r *tokReqRig) approvedKey(t *testing.T, mt string) string {
	t.Helper()
	w := r.file(mt, `{"scope":"task-delivery","name":"k"}`)
	var req filedReq
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &req) != nil {
		t.Fatalf("file: %d %s", w.Code, w.Body)
	}
	r.decide(t, req.Card, hostDecisionConfirm)
	code, out := r.collect(mt, req.ID, req.Secret)
	tok, _ := out["token"].(string)
	if code != http.StatusOK || tok == "" {
		t.Fatalf("collect: %d %v", code, out)
	}
	return tok
}

// admitted reports whether key reaches a task-delivery route (any answer but
// the door's 401).
func (r *tokReqRig) admitted(key string) bool {
	return r.call(r.mach, "POST", "/api/tasks/1/comments", key, `{"body":"hi"}`).Code != http.StatusUnauthorized
}

// TestRevokingTheMachineRevokesItsApprovedKey: 🔴 a phone-approved key lives
// and dies with the mirror token that requested it. Revoking one machine's
// token (as its owner, or as the server's CLI does, the system scope) refuses
// that machine's key on its next request and leaves another machine's key
// working; the list says "revoked with <machine>". CONTROL: both keys work
// before.
func TestRevokingTheMachineRevokesItsApprovedKey(t *testing.T) {
	r := newTokReqRig(t)
	otherMT := r.mirrorToken(t, "other-box")
	keyA, keyB := r.approvedKey(t, r.mt), r.approvedKey(t, otherMT)
	if !r.admitted(keyA) || !r.admitted(keyB) {
		t.Fatal("control: the approved keys do not work")
	}
	ms := mirror.NewPG(r.pool)
	idOf := func(host string) int64 {
		var id int64
		if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT id FROM mirror_tokens WHERE owner_id = $1 AND host = $2`, r.uid, host).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	if ok, err := ms.RevokeToken(asUser(r.uid), idOf(tokReqHost)); err != nil || !ok {
		t.Fatalf("revoke the machine: %v %v", ok, err)
	}
	if r.admitted(keyA) {
		t.Fatal("the revoked machine's key still works")
	}
	if !r.admitted(keyB) {
		t.Fatal("another machine's key stopped working")
	}
	list, err := r.tokens.List(asUser(r.uid))
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range list {
		if want := k.ApprovedFor == tokReqHost; k.RevokedWithMachine != want || k.Revoked() != want {
			t.Fatalf("key for %s: revoked %v, with machine %v", k.ApprovedFor, k.Revoked(), k.RevokedWithMachine)
		}
	}
	// The server's own revoke (`muster-server mirror token revoke`) runs as
	// the system scope.
	if ok, err := ms.RevokeToken(authz.System(context.Background()), idOf("other-box")); err != nil || !ok {
		t.Fatalf("revoke the other machine as the system: %v %v", ok, err)
	}
	if r.admitted(keyB) {
		t.Fatal("a key outlived its machine's revoke by the system scope")
	}
}

// TestAPlainAnswerCannotDecideAKeyRequestCard: an answer that is neither the
// phone's signed action nor a passkey ceremony for the card is refused, the
// card stays open and the request pending, and the refusal does not send the
// owner to a web UI this card has none of.
func TestAPlainAnswerCannotDecideAKeyRequestCard(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	_, err := r.s.answerAskFrom(asUser(r.uid), req.Card, hostDecisionConfirm, attention.AnswerSource{})
	if err == nil || !strings.Contains(err.Error(), "only from your paired phone") || strings.Contains(err.Error(), "web UI") {
		t.Fatalf("a plain answer: %v", err)
	}
	if card := r.status(t, r.uid, req.Card); card.Status != attention.Open {
		t.Fatalf("the card after a plain answer: %s", card.Status)
	}
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusAccepted {
		t.Fatalf("the request after a plain answer: %d %v", code, out)
	}
}

// TestAPasskeyOnTheCardApprovesAKey: the browser's door — a passkey ceremony
// made for this card — approves it as the phone does, and the key says so.
func TestAPasskeyOnTheCardApprovesAKey(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	if _, err := r.s.answerAskFrom(withStepUpPasskeyDecision(asUser(r.uid), req.Card, r.fake.Now()), req.Card, hostDecisionConfirm, attention.AnswerSource{}); err != nil {
		t.Fatalf("the passkey's Confirm: %v", err)
	}
	code, out := r.collect(r.mt, req.ID, req.Secret)
	if code != http.StatusOK {
		t.Fatalf("collect after the passkey: %d %v", code, out)
	}
	list, err := r.tokens.List(asUser(r.uid))
	if err != nil || len(list) != 1 || list[0].ApprovedVia != "passkey" || TokenApprovedForText(list[0]) != "Approved with your passkey for build-box" {
		t.Fatalf("the key: %+v %v", list, err)
	}
}

// TestADismissedKeyRequestCardApprovesNothing: a card dismissed (withdrawn)
// before it is answered closes its request: the collect says so at once, the
// pending decision is dropped, and nothing is minted.
func TestADismissedKeyRequestCardApprovesNothing(t *testing.T) {
	r := newTokReqRig(t)
	req := r.mustFile(t)
	if _, err := r.s.cancelAsk(asUser(r.uid), req.Card); err != nil {
		t.Fatal(err)
	}
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "closed" {
		t.Fatalf("a collect after the dismissal: %d %v", code, out)
	}
	if _, pending := r.s.hostDecisions.peek(req.Card); pending {
		t.Fatal("the dismissed card's decision is still pending")
	}
	if n := r.tokenRows(t); n != 0 {
		t.Fatalf("%d key(s) after a dismissal", n)
	}
}

// TestAnExpiredKeyRequestCardDropsItsDecision: past the card's window, the
// next request or collect drops its pending decision.
func TestAnExpiredKeyRequestCardDropsItsDecision(t *testing.T) {
	r := newTokReqRig(t)
	clock := time.Now()
	r.s.tokenRequests.now = func() time.Time { return clock }
	req := r.mustFile(t)
	if _, pending := r.s.hostDecisions.peek(req.Card); !pending {
		t.Fatal("control: a new card has no pending decision")
	}
	clock = clock.Add(10*time.Minute + time.Second)
	if code, out := r.collect(r.mt, req.ID, req.Secret); code != http.StatusGone || out["status"] != "expired" {
		t.Fatalf("a collect after the window: %d %v", code, out)
	}
	if _, pending := r.s.hostDecisions.peek(req.Card); pending {
		t.Fatal("the expired card's decision is still pending")
	}
}
