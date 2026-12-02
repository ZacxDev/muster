package api

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/push"
)

// A PAIRED PHONE APPROVES OR DENIES A CONNECTOR REQUEST FROM ITS NOTIFICATION
// (device_connector_actions.go; docs/design/android.md "The signed connector
// actions, as built"), over the real stores, a real gotrue session and the
// browser listener: the push's two buttons, the challenge, the step-up key's
// signature, the spend, and the Connectors tab's own decision.

// connectorActionRig is an action rig whose owner has connectors and agents,
// and whose paired phone is sent payload v2.
type connectorActionRig struct {
	*actionRig
	conns  *connectors.PGStore
	pusher *v2Pusher
	conn   string
}

func newConnectorActionRig(t *testing.T) *connectorActionRig {
	t.Helper()
	r := &connectorActionRig{actionRig: &actionRig{}}
	a := r.actionRig
	a.deviceRig = newDeviceRig(t, func(ext *Extensions, pool *pgxpool.Pool) {
		a.attn = attention.NewPG(pool)
		ext.Attention = a.attn
		cs, err := connectors.NewPG(pool, bytes.Repeat([]byte{5}, 32))
		if err != nil {
			t.Fatal(err)
		}
		r.conns = cs
		ext.Connectors = cs
		ext.Agents = agents.NewPG(pool)
	})
	a.key, a.tok, a.dev = a.pairKeyedAs(t, "keyed phone", devices.KeyBiometric)
	store, pusher := androidPush{&memPush{}}, &v2Pusher{}
	a.s.ext.Push = push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, nil)
	claim(t, store, a.uid, ep("connector-actions-"+strconv.FormatInt(time.Now().UnixNano(), 36)))
	r.pusher = pusher
	r.conn = r.connectorFor(t, a.uid)
	return r
}

// unique is a name no other test run uses.
func unique(prefix string) string { return prefix + strconv.FormatInt(time.Now().UnixNano(), 36) }

// connectorFor creates a bearer connector owned by owner: its name.
func (r *connectorActionRig) connectorFor(t *testing.T, owner int64) string {
	t.Helper()
	name := unique("svc-")
	if _, err := r.conns.CreateConnector(asUser(owner), connectors.NewConnector{Name: name, Hosts: []string{"api.example.com"},
		Scheme: connectors.SchemeBearer, Secret: connTestSecret}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		_, _ = r.pool.Exec(sys, `DELETE FROM connector_grants WHERE connector = $1`, name)
		_, _ = r.pool.Exec(sys, `DELETE FROM connector_standing_grants WHERE connector = $1`, name)
		_, _ = r.pool.Exec(sys, `DELETE FROM connectors WHERE name = $1`, name)
	})
	return name
}

// request files a pending request for connector conn by a new agent of
// owner's, as the agent's request does (its owner's principal), and sends its
// notification: the request.
func (r *connectorActionRig) request(t *testing.T, owner int64, conn, reason string) connectors.Grant {
	t.Helper()
	name := unique("worker-")
	ag, err := agents.NewPG(r.pool).Create(asUser(owner), agents.Agent{Name: name, Namespace: "devpod-" + name,
		Status: agents.StatusRunning, HooksToken: unique("hooks-")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = r.pool.Exec(authz.System(context.Background()), `DELETE FROM agents WHERE id = $1`, ag.ID)
	})
	g, created, err := r.conns.RequestGrant(asUser(owner), ag.ID, conn, reason)
	if err != nil || !created || g.Status != connectors.StatusPending {
		t.Fatalf("request: %+v created=%v err=%v", g, created, err)
	}
	r.s.onConnectorRequested(asUser(owner), g)
	r.s.WaitForPushes()
	return g
}

// grant is request id read straight from its row.
func (r *connectorActionRig) grant(t *testing.T, id int64) grantRow {
	t.Helper()
	var g grantRow
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT status, decided_by, source,
		coalesce(decided_via, ''), coalesce(decided_via_host, ''), coalesce(decided_via_session, '')
		FROM connector_grants WHERE id = $1`, id).Scan(&g.status, &g.by, &g.source, &g.via, &g.host, &g.session); err != nil {
		t.Fatalf("read grant %d: %v", id, err)
	}
	return g
}

// pushes is every payload v2 the phone got under request id's tag.
func (r *connectorActionRig) pushes(id int64) []push.PayloadV2 {
	r.s.WaitForPushes()
	r.pusher.mu.Lock()
	defer r.pusher.mu.Unlock()
	var out []push.PayloadV2
	for _, p := range r.pusher.got {
		if p.Tag == connectorTag(id) {
			out = append(out, p)
		}
	}
	return out
}

// connectorChallenge asks for a challenge for action on request id (with
// textHex as text_sha256 when not ""): the status, nonce, message and
// `confirms` (whether present, and its text).
func (r *connectorActionRig) connectorChallenge(t *testing.T, tok, action string, id int64, textHex string) (int, string, string, bool, string) {
	t.Helper()
	body := map[string]string{"action": action, "target": strconv.FormatInt(id, 10)}
	if textHex != "" {
		body["text_sha256"] = textHex
	}
	b, _ := json.Marshal(body)
	w := r.call(r.edge, "POST", deviceChallengePath, tok, string(b))
	var raw map[string]json.RawMessage
	_ = json.Unmarshal(w.Body.Bytes(), &raw)
	var nonce, msg, confirms string
	_ = json.Unmarshal(raw["nonce"], &nonce)
	_ = json.Unmarshal(raw["message"], &msg)
	c, present := raw["confirms"]
	if present {
		_ = json.Unmarshal(c, &confirms)
	}
	return w.Code, nonce, msg, present, confirms
}

// mustChallenge is connectorChallenge that must succeed: nonce and message.
func (r *connectorActionRig) mustChallenge(t *testing.T, tok, action string, id int64) (string, string) {
	t.Helper()
	code, nonce, msg, _, _ := r.connectorChallenge(t, tok, action, id, "")
	if code != http.StatusOK || nonce == "" {
		t.Fatalf("challenge %s %d: %d", action, id, code)
	}
	return nonce, msg
}

// decide POSTs a signed connector action (verb "approve" or "deny") on
// request id: the status, the refusal code, and the answer's body.
func (r *connectorActionRig) decide(t *testing.T, tok, verb string, id int64, body map[string]string) (int, string, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	w := r.call(r.edge, "POST", deviceActionsPrefix+"/connectors/requests/"+strconv.FormatInt(id, 10)+"/"+verb, tok, string(b))
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	code, _ := out["code"].(string)
	return w.Code, code, out
}

// signedDecide is a whole tap: the challenge for verb's action on id, signed
// by key, posted.
func (r *connectorActionRig) signedDecide(t *testing.T, tok string, key *ecdsa.PrivateKey, verb string, id int64) (int, string, map[string]any) {
	t.Helper()
	action := actionConnectorApprove
	if verb == "deny" {
		action = actionConnectorDeny
	}
	nonce, msg := r.mustChallenge(t, tok, action, id)
	return r.decide(t, tok, verb, id, map[string]string{"nonce": nonce, "signature": sign(t, key, msg)})
}

// grantAudit is every grant audit line about agent name, oldest first.
func (r *connectorActionRig) grantAudit(t *testing.T, agent string) []string {
	t.Helper()
	rows, err := r.pool.Query(authz.System(context.Background()), `SELECT detail FROM connector_audit
		WHERE kind = 'grant' AND agent_name = $1 ORDER BY id`, agent)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		out = append(out, d)
	}
	return out
}

// TestAPhoneApprovesAConnectorRequestFromItsNotification is the feature: the
// request's push carries Approve and Deny as signed actions on the request;
// the challenge for Approve is the documented message, and hands back who
// asks for what; the signed Approve is the Connectors tab's approval —
// approved, by the operator, shared with the request already waiting for the
// same connector from another agent — with an audit line naming the phone, a
// device.action row with the outcome, and every settled request's
// notification withdrawn. The same nonce sent again is refused.
func TestAPhoneApprovesAConnectorRequestFromItsNotification(t *testing.T) {
	r := newConnectorActionRig(t)
	g := r.request(t, r.uid, r.conn, "to read the widget API")
	other := r.request(t, r.uid, r.conn, "more work")
	target := strconv.FormatInt(g.ID, 10)

	// The push: Approve, then Deny, each on this request, labelled, no text.
	ps := r.pushes(g.ID)
	if len(ps) != 1 {
		t.Fatalf("the request's pushes: %+v; want one", ps)
	}
	p := ps[0]
	if p.Type != "connector" || p.ID != target {
		t.Fatalf("the push: type %q id %q; want connector %s", p.Type, p.ID, target)
	}
	want := []push.V2Action{{ID: "connector_approve", Label: "Approve", Target: target}, {ID: "connector_deny", Label: "Deny", Target: target}}
	if got, _ := json.Marshal(p.Actions); string(got) != asJSON(t, want) {
		t.Fatalf("the push's actions: %s; want %s", got, asJSON(t, want))
	}

	// The challenge: the documented message (no text: an empty last line),
	// and the request as the prompt shows it.
	code, nonce, msg, present, confirms := r.connectorChallenge(t, r.tok, actionConnectorApprove, g.ID, "")
	if code != http.StatusOK {
		t.Fatalf("the challenge: %d", code)
	}
	if wantMsg := strings.Join([]string{"muster-device-action-v1", nonce, "connector_approve", target, ""}, "\n"); msg != wantMsg {
		t.Fatalf("the message to sign:\n%q\nwant\n%q", msg, wantMsg)
	}
	if wantConfirms := g.AgentName + " asks for connector " + r.conn + ": to read the widget API"; !present || confirms != wantConfirms {
		t.Fatalf("the challenge's confirms: present %v %q; want %q", present, confirms, wantConfirms)
	}

	// The tap.
	body := map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}
	st, rc, out := r.decide(t, r.tok, "approve", g.ID, body)
	if st != http.StatusOK || out["status"] != "approved" || out["shared"] != float64(1) {
		t.Fatalf("the signed approve: %d %s %v", st, rc, out)
	}
	if got := r.grant(t, g.ID); got.status != connectors.StatusApproved || got.by != "operator" || got.via != "" {
		t.Fatalf("the request after the phone's approve: %+v; want approved by the operator, as the tab records it", got)
	}
	if got := r.grant(t, other.ID); got.status != connectors.StatusApproved {
		t.Fatalf("the request waiting for the same connector: %+v; want approved by the shared approval", got)
	}
	// The decision's own line names the phone (the shared approval's line
	// follows it).
	wantLine := "approved from paired phone " + devices.Object(r.dev) + ", signed by its step-up key"
	if got := r.grantAudit(t, g.AgentName); len(got) == 0 || got[0] != wantLine {
		t.Fatalf("the request's audit lines: %q; want the first %q", got, wantLine)
	}
	var n int
	if err := r.pool.QueryRow(authz.System(context.Background()), `SELECT count(*) FROM audit_log WHERE user_id = $1 AND action = 'device.action'
		AND object = $2 AND detail->>'action' = 'connector_approve' AND detail->>'target' = $3 AND detail->>'outcome' = 'approved'`,
		r.uid, devices.Object(r.dev), target).Scan(&n); err != nil || n != 1 {
		t.Fatalf("device.action audit rows: %d (%v)", n, err)
	}
	for _, id := range []int64{g.ID, other.ID} {
		withdrawn := 0
		for _, p := range r.pushes(id) {
			if p.Type == push.TypeResolved {
				withdrawn++
			}
		}
		if withdrawn != 1 {
			t.Errorf("request %d's notification: %d withdrawals, want 1", id, withdrawn)
		}
	}

	// The replay: refused, and the request stays as it was.
	if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, body); st != http.StatusUnauthorized || rc != actionCodeUsed {
		t.Fatalf("the replay: %d %s; want 401 %s", st, rc, actionCodeUsed)
	}
}

func asJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestAPhoneDeniesAConnectorRequest: the signed Deny is the tab's denial —
// denied, never shared (the request waiting from another agent stays
// pending), audited as from the phone.
func TestAPhoneDeniesAConnectorRequest(t *testing.T) {
	r := newConnectorActionRig(t)
	g := r.request(t, r.uid, r.conn, "work")
	other := r.request(t, r.uid, r.conn, "more work")
	if st, rc, out := r.signedDecide(t, r.tok, r.key, "deny", g.ID); st != http.StatusOK || out["status"] != "denied" || out["shared"] != float64(0) {
		t.Fatalf("the signed deny: %d %s %v", st, rc, out)
	}
	if got := r.grant(t, g.ID); got.status != connectors.StatusDenied {
		t.Fatalf("the request after the phone's deny: %+v", got)
	}
	if got := r.grant(t, other.ID); got.status != connectors.StatusPending {
		t.Fatalf("a denial was shared: the other request is %+v", got)
	}
	wantLine := "denied from paired phone " + devices.Object(r.dev) + ", signed by its step-up key"
	if got := r.grantAudit(t, g.AgentName); len(got) == 0 || got[len(got)-1] != wantLine {
		t.Fatalf("the request's audit lines: %q; want the last %q", got, wantLine)
	}
	// Decided: a second tap, even freshly signed, is not_open.
	if st, rc, _ := r.signedDecide(t, r.tok, r.key, "approve", g.ID); st != http.StatusConflict || rc != actionCodeNotOpen {
		t.Fatalf("approving a denied request: %d %s; want 409 %s", st, rc, actionCodeNotOpen)
	}
	if got := r.grant(t, g.ID); got.status != connectors.StatusDenied {
		t.Fatalf("the denied request moved: %+v", got)
	}
}

// TestASignedConnectorActionIsRefusedForEachWayItIsWrong: each case differs
// from the happy path in ONE thing, is refused with its own code, and leaves
// the request pending.
func TestASignedConnectorActionIsRefusedForEachWayItIsWrong(t *testing.T) {
	r := newConnectorActionRig(t)
	intruder, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pending := func(t *testing.T, id int64) {
		t.Helper()
		if got := r.grant(t, id); got.status != connectors.StatusPending {
			t.Fatalf("request %d moved: %+v", id, got)
		}
	}
	t.Run("a signature by another key", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		nonce, msg := r.mustChallenge(t, r.tok, actionConnectorApprove, g.ID)
		if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce, "signature": sign(t, intruder, msg)}); st != http.StatusUnauthorized || rc != actionCodeBadSignature {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeBadSignature)
		}
		pending(t, g.ID)
		// Burnt: the right signature on it now is a replay.
		if _, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); rc != actionCodeUsed {
			t.Fatalf("the good signature after a bad one: %s; want %s", rc, actionCodeUsed)
		}
		pending(t, g.ID)
	})
	t.Run("another request than the one signed for", func(t *testing.T) {
		a, b := r.request(t, r.uid, r.conn, "a"), r.request(t, r.uid, r.conn, "b")
		nonce, msg := r.mustChallenge(t, r.tok, actionConnectorApprove, a.ID)
		if st, rc, _ := r.decide(t, r.tok, "approve", b.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); st != http.StatusUnauthorized || rc != actionCodeInvalid {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeInvalid)
		}
		pending(t, a.ID)
		pending(t, b.ID)
	})
	t.Run("Deny signed, Approve posted", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		nonce, msg := r.mustChallenge(t, r.tok, actionConnectorDeny, g.ID)
		if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); st != http.StatusUnauthorized || rc != actionCodeInvalid {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeInvalid)
		}
		pending(t, g.ID)
	})
	t.Run("an ask's challenge for the same number", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		nonce, msg := r.challenge(t, r.tok, actionAskDismiss, g.ID, nil)
		if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); st != http.StatusUnauthorized || rc != actionCodeInvalid {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeInvalid)
		}
		pending(t, g.ID)
	})
	t.Run("an expired challenge", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		nonce, msg := r.mustChallenge(t, r.tok, actionConnectorApprove, g.ID)
		if _, err := r.pool.Exec(authz.System(context.Background()), `UPDATE device_challenges SET expires_at = now() - interval '1 second' WHERE device_id = $1 AND used_at IS NULL`, r.dev); err != nil {
			t.Fatal(err)
		}
		if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); st != http.StatusUnauthorized || rc != actionCodeExpired {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeExpired)
		}
		pending(t, g.ID)
	})
	t.Run("no signature at all", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		nonce, _ := r.mustChallenge(t, r.tok, actionConnectorApprove, g.ID)
		if st, rc, _ := r.decide(t, r.tok, "approve", g.ID, map[string]string{"nonce": nonce}); st != http.StatusUnauthorized || rc != actionCodeBadSignature {
			t.Fatalf("%d %s; want 401 %s", st, rc, actionCodeBadSignature)
		}
		pending(t, g.ID)
	})
	t.Run("another owner's request", func(t *testing.T) {
		var other int64
		if err := r.pool.QueryRow(authz.System(context.Background()), `INSERT INTO users (role, display_name) VALUES ('member', 'someone else') RETURNING id`).Scan(&other); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = r.pool.Exec(authz.System(context.Background()), `DELETE FROM users WHERE id = $1`, other)
		})
		theirs := r.request(t, other, r.connectorFor(t, other), "theirs")
		// This phone's challenge names their request, and carries none of it.
		code, nonce, msg, present, confirms := r.connectorChallenge(t, r.tok, actionConnectorApprove, theirs.ID, "")
		if code != http.StatusOK || present {
			t.Fatalf("the challenge for another owner's request: %d, confirms %v %q; want 200 and no confirms", code, present, confirms)
		}
		// Deny first: it has no approval rule of its own in the way, so only
		// the owner scoping stands between this phone and their request.
		if st, rc, _ := r.signedDecide(t, r.tok, r.key, "deny", theirs.ID); st != http.StatusNotFound || rc != actionCodeNotFound {
			t.Fatalf("deny: %d %s; want 404 %s", st, rc, actionCodeNotFound)
		}
		pending(t, theirs.ID)
		if st, rc, _ := r.decide(t, r.tok, "approve", theirs.ID, map[string]string{"nonce": nonce, "signature": sign(t, r.key, msg)}); st != http.StatusNotFound || rc != actionCodeNotFound {
			t.Fatalf("approve: %d %s; want 404 %s", st, rc, actionCodeNotFound)
		}
		pending(t, theirs.ID)
	})
	t.Run("a phone paired read-only", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		at, rt := r.login()
		ro, _ := r.pair(at, rt, "read-only phone")
		if code, _, _, _, _ := r.connectorChallenge(t, ro, actionConnectorApprove, g.ID, ""); code != http.StatusForbidden {
			t.Fatalf("a read-only phone's challenge: %d; want 403", code)
		}
		pending(t, g.ID)
	})
	t.Run("a challenge that carries text", func(t *testing.T) {
		g := r.request(t, r.uid, r.conn, "work")
		if code, _, _, _, _ := r.connectorChallenge(t, r.tok, actionConnectorApprove, g.ID, strings.Repeat("ab", 32)); code != http.StatusBadRequest {
			t.Fatalf("a connector challenge with text_sha256: %d; want 400", code)
		}
	})
}

// TestAConnectorChallengeNeverCarriesACardsText: a connector request's id and
// a step-up card's are separate sequences, so the same number can name both.
// The challenge for a connector action carries the REQUEST's text, never the
// card's; the control is an ask action's challenge for the same number, which
// carries the card's.
func TestAConnectorChallengeNeverCarriesACardsText(t *testing.T) {
	r := newConnectorActionRig(t)
	g := r.request(t, r.uid, r.conn, "work")
	const cardText = "Confirm this request? A CARD'S TEXT"
	r.s.hostDecisions.put(g.ID, hostDecision{owner: r.uid, question: cardText})
	t.Cleanup(func() { r.s.hostDecisions.take(g.ID) })
	if _, _, _, present, got := r.connectorChallenge(t, r.tok, actionAskDismiss, g.ID, ""); !present || got != cardText {
		t.Fatalf("CONTROL: an ask action's challenge for card %d: present %v %q; want the card's text", g.ID, present, got)
	}
	_, _, _, present, got := r.connectorChallenge(t, r.tok, actionConnectorApprove, g.ID, "")
	if !present || strings.Contains(got, "CARD") || !strings.Contains(got, r.conn) {
		t.Fatalf("a connector challenge for request %d: present %v %q; want the request's text, not the card's", g.ID, present, got)
	}
}

// TestARequestNoDecisionCouldApproveOffersThePhoneDenyAlone: the push offers
// Approve only where the decision behind it could approve
// (connectorApprovalRefusal). A request for a connector that does not exist,
// and a worker-pool member's request for a GitHub-reaching connector, carry
// Deny alone — and the Approve the push no longer offers is, when signed
// anyway, refused not_approvable, so the push and the decision agree. The
// controls: an ordinary request, and a pool worker's request for a connector
// that does not reach GitHub, carry both. The Deny offered alone works.
func TestARequestNoDecisionCouldApproveOffersThePhoneDenyAlone(t *testing.T) {
	r := newConnectorActionRig(t)
	gh := unique("gh-")
	if _, err := r.conns.CreateConnector(asUser(r.uid), connectors.NewConnector{Name: gh, Hosts: []string{"api.github.com"},
		Scheme: connectors.SchemeBearer, Secret: connTestSecret}); err != nil {
		t.Fatal(err)
	}
	absent := unique("absent-")
	t.Cleanup(func() {
		sys := authz.System(context.Background())
		for _, name := range []string{gh, absent} {
			_, _ = r.pool.Exec(sys, `DELETE FROM connector_grants WHERE connector = $1`, name)
			_, _ = r.pool.Exec(sys, `DELETE FROM connectors WHERE name = $1`, name)
		}
	})
	// requestBy files a pending request for conn by a new agent of the owner's
	// (pool its worker pool, "" for none) and sends its push, as request does.
	requestBy := func(pool, conn string) connectors.Grant {
		t.Helper()
		name := unique("worker-")
		ag, err := agents.NewPG(r.pool).Create(asUser(r.uid), agents.Agent{Name: name, Namespace: "devpod-" + name,
			Status: agents.StatusRunning, HooksToken: unique("hooks-"), Kind: agents.KindClaudeCode, CCAccount: "acct-a", WorkerPool: pool})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_, _ = r.pool.Exec(authz.System(context.Background()), `DELETE FROM agents WHERE id = $1`, ag.ID)
		})
		g, created, err := r.conns.RequestGrant(asUser(r.uid), ag.ID, conn, "work")
		if err != nil || !created || g.Status != connectors.StatusPending {
			t.Fatalf("request %s by pool %q: %+v created=%v err=%v", conn, pool, g, created, err)
		}
		r.s.onConnectorRequested(asUser(r.uid), g)
		r.s.WaitForPushes()
		return g
	}
	for _, c := range []struct {
		name       string
		pool, conn string
		approvable bool
	}{
		{"an ordinary request (control)", "", r.conn, true},
		{"a pool worker's request off GitHub (control)", "render-pool", r.conn, true},
		{"a connector that does not exist", "", absent, false},
		{"a pool worker's request for a GitHub-reaching connector", "render-pool", gh, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			g := requestBy(c.pool, c.conn)
			target := strconv.FormatInt(g.ID, 10)
			want := `[{"id":"connector_deny","label":"Deny","target":"` + target + `"}]`
			if c.approvable {
				want = `[{"id":"connector_approve","label":"Approve","target":"` + target + `"},` + want[1:]
			}
			ps := r.pushes(g.ID)
			if len(ps) != 1 {
				t.Fatalf("the request's pushes: %+v; want one", ps)
			}
			if got, _ := json.Marshal(ps[0].Actions); string(got) != want {
				t.Fatalf("the push's actions: %s; want %s", got, want)
			}
			if c.approvable {
				return
			}
			if st, rc, out := r.signedDecide(t, r.tok, r.key, "approve", g.ID); st != http.StatusConflict || rc != actionCodeNotApprovable {
				t.Fatalf("a signed approve of a request the push offered no Approve: %d %s %v; want 409 %s", st, rc, out, actionCodeNotApprovable)
			}
			if st, rc, out := r.signedDecide(t, r.tok, r.key, "deny", g.ID); st != http.StatusOK || out["status"] != "denied" {
				t.Fatalf("the Deny offered alone: %d %s %v", st, rc, out)
			}
		})
	}
}
