package connectors_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
)

// Expiring grants (migration 0229): an approval may carry a time to live. The
// proxy refuses a grant past it, the row is marked expired (audited, nobody
// prompted), and the agent renews by asking again. A grant with no expiry
// works exactly as before.

// TestGrantExpiredAtIsTheOneExpiryRule pins the predicate Usable and
// ReconcileGrant share: no expiry never expires; an expiry is reached AT its
// instant (not one nanosecond before); and Usable refuses an approved grant
// past it — and a pending one whatever its expiry.
func TestGrantExpiredAtIsTheOneExpiryRule(t *testing.T) {
	at := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	exp := connectors.Grant{Status: connectors.StatusApproved, ExpiresAt: &at}
	if exp.ExpiredAt(at.Add(-time.Nanosecond)) {
		t.Error("a grant is expired one nanosecond before its expiry")
	}
	if !exp.ExpiredAt(at) || !exp.ExpiredAt(at.Add(time.Hour)) {
		t.Error("a grant is not expired at (or after) its expiry")
	}
	none := connectors.Grant{Status: connectors.StatusApproved}
	if none.ExpiredAt(at.Add(100 * 365 * 24 * time.Hour)) {
		t.Error("a grant with no expiry expired")
	}
	if !none.Usable() {
		t.Error("an approved grant with no expiry is not usable")
	}
	if exp.Usable() {
		t.Errorf("an approved grant whose expiry (%s) passed is usable", at)
	}
	future := time.Now().Add(time.Hour)
	if g := (connectors.Grant{Status: connectors.StatusApproved, ExpiresAt: &future}); !g.Usable() {
		t.Error("an approved grant an hour before its expiry is not usable")
	}
	if g := (connectors.Grant{Status: connectors.StatusPending, ExpiresAt: &future}); g.Usable() {
		t.Error("a pending grant is usable")
	}
	if g := (connectors.Grant{Status: connectors.StatusExpired, ExpiresAt: &future}); g.Usable() {
		t.Error("an expired grant is usable")
	}
}

func TestValidateGrantTTLBounds(t *testing.T) {
	for _, c := range []struct {
		d  time.Duration
		ok bool
	}{
		{0, true},
		{connectors.MinGrantTTL - time.Second, false},
		{connectors.MinGrantTTL, true},
		{time.Hour, true},
		{connectors.MaxGrantTTL, true},
		{connectors.MaxGrantTTL + time.Second, false},
		{-time.Second, false},
		{time.Hour + 500*time.Millisecond, false},
	} {
		err := connectors.ValidateGrantTTL(c.d)
		if (err == nil) != c.ok || (err != nil && !errors.Is(err, connectors.ErrInvalid)) {
			t.Errorf("ValidateGrantTTL(%s) = %v; want ok=%v (an ErrInvalid refusal otherwise)", c.d, err, c.ok)
		}
	}
	if connectors.MinGrantTTL != 300*time.Second || connectors.MaxGrantTTL != 2592000*time.Second {
		t.Errorf("the bounds are %s..%s; migration 0229's CHECK states 300..2592000 seconds", connectors.MinGrantTTL, connectors.MaxGrantTTL)
	}
}

// expireNow moves grant id's expiry into the past (the test cannot wait the
// five-minute minimum out).
func (f *fixture) expireNow(t *testing.T, id int64) {
	t.Helper()
	if tag, err := f.pool.Exec(f.ctx, `UPDATE connector_grants SET expires_at = now() - interval '1 minute' WHERE id = $1`, id); err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("move grant %d's expiry into the past: %v (%d rows)", id, err, tag.RowsAffected())
	}
}

// grantAudit is every grant-kind audit detail, oldest first.
func (f *fixture) grantAudit(t *testing.T) []string {
	t.Helper()
	rows, err := f.pool.Query(f.ctx, `SELECT detail FROM connector_audit WHERE kind = 'grant' ORDER BY id`)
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

// approveFor approves agent c's request for svc with time to live ttl.
func (f *fixture) approveFor(t *testing.T, c connectors.Caller, ttl time.Duration) connectors.Grant {
	t.Helper()
	g, _, err := f.store.RequestGrant(f.ctx, c.AgentID, "svc", "")
	if err != nil {
		t.Fatal(err)
	}
	g, err = f.store.DecideGrantTTL(f.ctx, g.ID, true, "operator", "", "", connectors.DecisionSource{}, ttl)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// TestTheProxyRefusesAnExpiredGrant: approved for an hour, then past it. The
// proxy answers 403 naming the expiry and how to renew, sends NOTHING
// upstream, marks the row expired, audits the expiry and the refusal, and
// prompts nobody. The control is the same grant before its expiry: served.
func TestTheProxyRefusesAnExpiredGrant(t *testing.T) {
	f := newFixture(t, connectors.SchemeBearer)
	g := f.approveFor(t, f.agentA, time.Hour)
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil); w.Code != 200 {
		t.Fatalf("control: before its expiry the grant was refused: %d %s", w.Code, w.Body)
	}
	hits := f.up.hits.Load()
	f.expireNow(t, g.ID)

	w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil)
	if w.Code != 403 {
		t.Fatalf("an expired grant was answered %d: %s", w.Code, w.Body)
	}
	var body connectors.RefusalBody
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Grant != connectors.StatusExpired || body.GrantID != g.ID ||
		!strings.Contains(body.Error, "the grant expired at ") || !strings.Contains(body.Error, "/agent/connectors/svc/request") {
		t.Fatalf("the refusal does not say the grant expired and how to renew it: %+v", body)
	}
	if n := f.up.hits.Load(); n != hits {
		t.Fatalf("an expired grant reached the upstream (%d requests, want %d)", n, hits)
	}
	got, err := f.store.GetGrant(f.ctx, g.ID)
	if err != nil || got.Status != connectors.StatusExpired || got.ExpiresAt == nil || got.DecidedBy != "operator" {
		t.Fatalf("the grant after its expiry: %+v %v; want status expired, keeping its expiry and who approved it", got, err)
	}
	audit := f.grantAudit(t)
	if len(audit) != 1 || !strings.HasPrefix(audit[0], "expired: the approval ran until ") {
		t.Fatalf("the grant audit lines: %q; want one expiry line", audit)
	}
	var proxyDetail string
	if err := f.pool.QueryRow(f.ctx, `SELECT detail FROM connector_audit WHERE kind = 'proxy' ORDER BY id DESC LIMIT 1`).Scan(&proxyDetail); err != nil || proxyDetail != "no grant: expired" {
		t.Fatalf("the refusal's audit detail is %q (%v); want %q", proxyDetail, err, "no grant: expired")
	}
	if n := f.filed.Load(); n != 0 {
		t.Fatalf("an expiry prompted the owner %d time(s)", n)
	}
	// Retrying does not file a request (as for a denial): renewing is asked.
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil); w.Code != 403 || f.filed.Load() != 0 {
		t.Fatalf("a retry after the expiry: %d, %d prompt(s)", w.Code, f.filed.Load())
	}
	if latest, _ := f.store.LatestGrant(f.ctx, f.agentA.AgentID, "svc"); latest.ID != g.ID {
		t.Fatalf("a retry filed grant %d", latest.ID)
	}
}

// TestAnUnmarkedExpiredApprovalIsNotUsable: the row still reads approved
// (ReconcileGrant never ran) but its expiry passed; Usable alone refuses it.
// This is the shape a database whose clock is behind muster-server's leaves.
func TestAnUnmarkedExpiredApprovalIsNotUsable(t *testing.T) {
	f := newFixture(t, connectors.SchemeBearer)
	g := f.approveFor(t, f.agentA, time.Hour)
	f.expireNow(t, g.ID)
	got, err := f.store.GetGrant(f.ctx, g.ID)
	if err != nil || got.Status != connectors.StatusApproved {
		t.Fatalf("control: the row is %+v %v; want still approved", got, err)
	}
	if got.Usable() {
		t.Fatal("an approved grant past its expiry is Usable")
	}
}

// TestAGrantBeforeItsExpiryOrWithNoneIsServed: an hour's approval is served
// and stores an expiry an hour from the decision; an approval with no time to
// live (every grant before 0229) stores none and is served.
func TestAGrantBeforeItsExpiryOrWithNoneIsServed(t *testing.T) {
	f := newFixture(t, connectors.SchemeBearer)
	before := time.Now()
	g := f.approveFor(t, f.agentA, time.Hour)
	after := time.Now()
	if g.ExpiresAt == nil || g.ExpiresAt.Before(before.Add(time.Hour-5*time.Second)) || g.ExpiresAt.After(after.Add(time.Hour+5*time.Second)) {
		t.Fatalf("an hour's approval expires at %v; want about an hour after the decision (%s .. %s)", g.ExpiresAt, before, after)
	}
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil); w.Code != 200 {
		t.Fatalf("a grant an hour before its expiry was refused: %d %s", w.Code, w.Body)
	}
	plain := f.approve(t, f.agentB)
	if plain.ExpiresAt != nil {
		t.Fatalf("an approval with no time to live has an expiry: %v", plain.ExpiresAt)
	}
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", map[string][]string{"X-Test-Agent": {"b"}}); w.Code != 200 {
		t.Fatalf("a grant with no expiry was refused: %d %s", w.Code, w.Body)
	}
	for _, id := range []int64{g.ID, plain.ID} {
		if cur, _ := f.store.GetGrant(f.ctx, id); cur.Status != connectors.StatusApproved {
			t.Fatalf("grant %d is %s after use; want still approved", id, cur.Status)
		}
	}
}

// TestAnExpiredGrantIsRenewedByANewRequest: the expired row is history, so the
// agent's next explicit request files a NEW pending grant, which an approval
// makes usable again.
func TestAnExpiredGrantIsRenewedByANewRequest(t *testing.T) {
	f := newFixture(t, connectors.SchemeBearer)
	g := f.approveFor(t, f.agentA, time.Hour)
	f.expireNow(t, g.ID)
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil); w.Code != 403 {
		t.Fatalf("the expired grant was answered %d", w.Code)
	}
	n, created, err := f.store.RequestGrant(f.ctx, f.agentA.AgentID, "svc", "renew")
	if err != nil || !created || n.ID == g.ID || n.Status != connectors.StatusPending || n.ExpiresAt != nil {
		t.Fatalf("the renewal request: %+v created=%v err=%v; want a new pending grant with no expiry", n, created, err)
	}
	if _, err := f.store.DecideGrantTTL(f.ctx, n.ID, true, "operator", "", "", connectors.DecisionSource{}, 2*time.Hour); err != nil {
		t.Fatal(err)
	}
	if w := f.do(t, "GET", "/connect/svc/"+f.host+"/x", nil); w.Code != 200 {
		t.Fatalf("the renewed grant was refused: %d %s", w.Code, w.Body)
	}
}

// TestTheTimeToLiveAnApprovalApplies: the approver's time to live (only the
// approver sets one); none when it names none; none on a denial; bounds
// refused; and a re-opened grant loses its expiry with the rest of its
// decision.
func TestTheTimeToLiveAnApprovalApplies(t *testing.T) {
	ctx, pool := testPool(t)
	s := newStore(t, pool, key(1))
	agent := seedAgent(t, ctx, pool, "ttl-agent", "tok-ttl-agent-0123456789")
	near := func(g connectors.Grant, d time.Duration) bool {
		if g.ExpiresAt == nil {
			return false
		}
		left := time.Until(*g.ExpiresAt)
		return left > d-time.Minute && left <= d+5*time.Second
	}
	r, _, _ := s.RequestGrant(ctx, agent, "b", "")
	if g, err := s.DecideGrantTTL(ctx, r.ID, true, "operator", "", "", connectors.DecisionSource{}, 2*time.Hour); err != nil || !near(g, 2*time.Hour) {
		t.Fatalf("approved for two hours: expires %v (%v)", g.ExpiresAt, err)
	}
	r, _, _ = s.RequestGrant(ctx, agent, "a", "")
	if g, err := s.DecideGrant(ctx, r.ID, true, "operator", ""); err != nil || g.ExpiresAt != nil {
		t.Fatalf("approved with no time to live: expires %v (%v); want none", g.ExpiresAt, err)
	}
	r, _, _ = s.RequestGrant(ctx, agent, "c", "")
	if g, err := s.DecideGrantTTL(ctx, r.ID, false, "operator", "", "", connectors.DecisionSource{}, time.Hour); err != nil || g.ExpiresAt != nil {
		t.Fatalf("a denial: expires %v (%v); want no expiry", g.ExpiresAt, err)
	}

	r, _, _ = s.RequestGrant(ctx, agent, "d", "")
	if _, err := s.DecideGrantTTL(ctx, r.ID, true, "operator", "", "", connectors.DecisionSource{}, 90*time.Second); !errors.Is(err, connectors.ErrInvalid) {
		t.Fatalf("an approval for 90 seconds: %v; want ErrInvalid", err)
	}
	g, err := s.DecideGrantTTL(ctx, r.ID, true, "operator", "", "", connectors.DecisionSource{}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, expired, err := s.ExpireGrant(ctx, g.ID, time.Now()); err != nil || expired {
		t.Fatalf("ExpireGrant on a grant an hour from its expiry: expired=%v %v; want false", expired, err)
	}
	g, reopened, err := s.ReopenGrant(ctx, g.ID)
	if err != nil || !reopened || g.ExpiresAt != nil {
		t.Fatalf("a re-opened grant: %+v reopened=%v %v; want pending with no expiry", g, reopened, err)
	}
}

// TestExpireGrantLeavesAGrantWithNoExpiry: ExpireGrant is conditional — an
// approval with no expiry is never marked expired, however late the clock.
func TestExpireGrantLeavesAGrantWithNoExpiry(t *testing.T) {
	ctx, pool := testPool(t)
	s := newStore(t, pool, key(1))
	agent := seedAgent(t, ctx, pool, "noexp-agent", "tok-noexp-agent-0123456789")
	g := approved(t, ctx, s, agent, "svc")
	if got, expired, err := s.ExpireGrant(ctx, g.ID, time.Now().Add(100*365*24*time.Hour)); err != nil || expired || got.Status != connectors.StatusApproved {
		t.Fatalf("ExpireGrant on a grant with no expiry: %+v expired=%v %v", got, expired, err)
	}
}

// TestExpireGrantUsesTheCallersClock is the ONE-CLOCK rule: ExpireGrant marks
// against the now it is given (muster-server's, the one Usable reads), not
// the database's now(). A grant an hour from its expiry by the database's
// clock is marked when the caller's clock reads two hours on — and is not
// when it reads the present (the control).
func TestExpireGrantUsesTheCallersClock(t *testing.T) {
	ctx, pool := testPool(t)
	s := newStore(t, pool, key(1))
	agent := seedAgent(t, ctx, pool, "clock-agent", "tok-clock-agent-0123456789")
	r, _, _ := s.RequestGrant(ctx, agent, "svc", "")
	g, err := s.DecideGrantTTL(ctx, r.ID, true, "operator", "", "", connectors.DecisionSource{}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, expired, err := s.ExpireGrant(ctx, g.ID, time.Now()); err != nil || expired {
		t.Fatalf("control: marked at the present, an hour before its expiry: expired=%v %v", expired, err)
	}
	got, expired, err := s.ExpireGrant(ctx, g.ID, time.Now().Add(2*time.Hour))
	if err != nil || !expired || got.Status != connectors.StatusExpired {
		t.Fatalf("ExpireGrant with the caller's clock two hours on: %+v expired=%v %v; want marked expired", got, expired, err)
	}
}

// TestAStandingGrantRenewsAnExpiredGrant: an expiry is not a "no" — after an
// agent's grant expired, its renewal request is matched by its owner's
// standing grant (MatchStandingGrant counts only revoked and denied), and the
// automatic approval carries no expiry (a standing grant has none).
func TestAStandingGrantRenewsAnExpiredGrant(t *testing.T) {
	ctx, pool := testPool(t)
	s := newStore(t, pool, key(1))
	a := seedAgent(t, ctx, pool, "renew-a", "tok-renew-a-0123456789")
	b := seedAgent(t, ctx, pool, "renew-b", "tok-renew-b-0123456789")
	origin := approved(t, ctx, s, a, "svc")
	sg, _, err := s.CreateStandingGrant(ctx, "svc", connectors.SourceStored, "", origin.ID)
	if err != nil {
		t.Fatal(err)
	}
	r, _, _ := s.RequestGrant(ctx, b, "svc", "")
	g, err := s.DecideGrantTTL(ctx, r.ID, true, "operator", "", "", connectors.DecisionSource{}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, expired, err := s.ExpireGrant(ctx, g.ID, time.Now().Add(2*time.Hour)); err != nil || !expired {
		t.Fatalf("expire grant %d: expired=%v %v", g.ID, expired, err)
	}
	renewal, created, err := s.RequestGrant(ctx, b, "svc", "renew")
	if err != nil || !created {
		t.Fatalf("the renewal request: %+v created=%v %v", renewal, created, err)
	}
	m, err := s.MatchStandingGrant(ctx, b, "svc", connectors.SourceStored, "")
	if err != nil || m.ID != sg.ID {
		t.Fatalf("MatchStandingGrant after an expiry = %+v %v; want standing grant %d (an expiry is not a no)", m, err, sg.ID)
	}
	ng, err := s.ApproveFromStanding(ctx, renewal.ID, sg.ID)
	if err != nil || ng.Status != connectors.StatusApproved || ng.ExpiresAt != nil {
		t.Fatalf("the renewal approved from the standing grant: %+v %v; want approved with no expiry", ng, err)
	}
}
