package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/oidc"
	"github.com/ZacxDev/muster/internal/oidc/oidctest"
	"github.com/ZacxDev/muster/internal/users"
)

// Single sign-on (oidc_signin.go), driven end to end against the in-memory
// provider (internal/oidc/oidctest, ES256 id_tokens) and the in-memory GoTrue,
// on GoTrue's clock. The links live in memIdentities, the store's in-memory
// twin; the Postgres store's own rules (the transaction, the uniqueness, the
// member role) are internal/users identities_test.go's.

const oidcRole = "internal-tools"

// memIdentities is an in-memory IdentityStore over a memUsers.
type memIdentities struct {
	mu     sync.Mutex
	users  *memUsers
	rows   map[int64]*users.Identity
	nextID int64
	audit  []memAudit
}

type memAudit struct {
	action, object string
	detail         map[string]any
}

func (m *memIdentities) find(match func(*users.Identity) bool) (users.Identity, error) {
	for _, r := range m.rows {
		if match(r) {
			return *r, nil
		}
	}
	return users.Identity{}, users.ErrNotFound
}

func (m *memIdentities) IdentityBySubject(_ context.Context, issuer, subject string) (users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.find(func(r *users.Identity) bool { return r.Issuer == issuer && r.Subject == subject })
}

func (m *memIdentities) IdentityOf(_ context.Context, uid int64, issuer string) (users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.find(func(r *users.Identity) bool { return r.UserID == uid && r.Issuer == issuer })
}

func (m *memIdentities) insertLocked(uid int64, in users.NewIdentity, created bool) (users.Identity, error) {
	sealed, err := in.Seal(uid)
	if err != nil {
		return users.Identity{}, err
	}
	m.nextID++
	now := time.Now()
	r := &users.Identity{ID: m.nextID, UserID: uid, Issuer: in.Issuer, Subject: in.Subject, Username: in.Username,
		RefreshSealed: sealed, CreatedUser: created, LinkedAt: now, LastOKAt: now, LastCheckedAt: now}
	if m.rows == nil {
		m.rows = map[int64]*users.Identity{}
	}
	m.rows[r.ID] = r
	return *r, nil
}

func (m *memIdentities) CreateMemberWithIdentity(ctx context.Context, email, name string, in users.NewIdentity,
	create func(context.Context) (string, error), undo func(string)) (users.User, users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.find(func(r *users.Identity) bool { return r.Issuer == in.Issuer && r.Subject == in.Subject }); err == nil {
		return users.User{}, users.Identity{}, users.ErrIdentityTaken
	}
	if _, taken, _ := m.users.IDByEmail(ctx, email); taken {
		return users.User{}, users.Identity{}, users.ErrEmailTaken
	}
	sub, err := create(ctx)
	if err != nil {
		return users.User{}, users.Identity{}, err
	}
	m.users.mu.Lock()
	id := int64(100)
	for m.users.rows[id] != nil {
		id++
	}
	m.users.mu.Unlock()
	u := users.User{ID: id, GotrueSub: sub, Email: email, DisplayName: name}
	m.users.add(u)
	idn, err := m.insertLocked(id, in, true)
	m.audit = append(m.audit, memAudit{action: "oidc.account_create", object: users.UserObject(id)})
	return u, idn, err
}

func (m *memIdentities) LinkIdentity(_ context.Context, _ users.Actor, uid int64, in users.NewIdentity) (users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.find(func(r *users.Identity) bool { return r.Issuer == in.Issuer && r.Subject == in.Subject }); err == nil {
		return users.Identity{}, users.ErrIdentityTaken
	}
	if _, err := m.find(func(r *users.Identity) bool { return r.UserID == uid && r.Issuer == in.Issuer }); err == nil {
		return users.Identity{}, users.ErrAlreadyLinked
	}
	m.audit = append(m.audit, memAudit{action: "oidc.link", object: users.UserObject(uid)})
	return m.insertLocked(uid, in, false)
}

func (m *memIdentities) UnlinkIdentity(_ context.Context, _ users.Actor, uid int64, issuer string) (users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idn, err := m.find(func(r *users.Identity) bool { return r.UserID == uid && r.Issuer == issuer })
	if err != nil {
		return idn, err
	}
	delete(m.rows, idn.ID)
	m.audit = append(m.audit, memAudit{action: "oidc.unlink", object: users.UserObject(uid)})
	return idn, nil
}

func (m *memIdentities) IdentitySignedIn(_ context.Context, id int64, username string, sealed []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok {
		return users.ErrNotFound
	}
	r.RefreshSealed, r.Username, r.LastOKAt, r.LastCheckedAt, r.CheckFailures = sealed, username, time.Now(), time.Now(), 0
	return nil
}

func (m *memIdentities) IdentitiesDue(_ context.Context, issuer string, before time.Time, limit int) ([]users.Identity, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []users.Identity
	for _, r := range m.rows {
		u, err := m.users.ByID(context.Background(), r.UserID)
		if r.Issuer == issuer && !r.LastCheckedAt.After(before) && err == nil && !u.Disabled() && len(out) < limit {
			out = append(out, *r)
		}
	}
	return out, nil
}

func (m *memIdentities) ClaimIdentityCheck(_ context.Context, id int64, before time.Time) (users.Identity, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.LastCheckedAt.After(before) {
		return users.Identity{}, false, nil
	}
	claimed := *r
	r.LastCheckedAt = before.Add(OIDCRecheckAge) // "now" on the caller's clock
	return claimed, true, nil
}

func (m *memIdentities) RecordIdentityCheck(_ context.Context, id int64, ok bool, sealed []byte, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.rows[id]
	if r == nil {
		return users.ErrNotFound
	}
	if sealed != nil {
		r.RefreshSealed = sealed
	}
	if ok {
		r.LastOKAt, r.CheckFailures, r.LastError = r.LastCheckedAt, 0, ""
	} else {
		r.CheckFailures++
		r.LastError = reason
	}
	return nil
}

func (m *memIdentities) Audit(_ context.Context, _ users.Actor, action, object string, detail map[string]any) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.audit = append(m.audit, memAudit{action: action, object: object, detail: detail})
	return nil
}

func (m *memIdentities) actions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, a := range m.audit {
		out = append(out, a.action)
	}
	return out
}

func (m *memIdentities) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// setChecked moves link id's last check (and last good one) to at.
func (m *memIdentities) setChecked(id int64, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[id].LastCheckedAt, m.rows[id].LastOKAt = at, at
}

type oidcFixture struct {
	*gtFixture
	idp    *oidctest.Fake
	ids    *memIdentities
	sealer *oidc.Sealer
}

const oidcCallbackURL = "https://muster.example.com" + OIDCCallbackPath

func newOIDCFixture(t *testing.T) *oidcFixture {
	t.Helper()
	f := newGoTrueFixture(t)
	idp := oidctest.New(t)
	idp.SetClock(f.fake.Now)
	p, err := oidc.New(oidc.Config{Issuer: idp.Issuer(), ClientID: oidctest.ClientID, ClientSecret: oidctest.ClientSecret,
		RedirectURL: oidcCallbackURL, Now: f.fake.Now})
	if err != nil {
		t.Fatal(err)
	}
	sealer, err := oidc.NewSealer([]byte(strings.Repeat("s", 32)))
	if err != nil {
		t.Fatal(err)
	}
	ids := &memIdentities{users: f.store}
	f.s.UseOIDC(OIDCWiring{Provider: p, Store: ids, Sealer: sealer, Label: "Example ID", RequiredRole: oidcRole})
	return &oidcFixture{gtFixture: f, idp: idp, ids: ids, sealer: sealer}
}

func (o *oidcFixture) addIDPUser(sub, email string, roles ...string) {
	o.idp.AddUser(oidctest.User{Sub: sub, Email: email, EmailVerified: true, Username: "user" + sub, Roles: roles})
}

func withRawCookie(name, value string) reqOpt {
	return func(r *http.Request) { r.AddCookie(&http.Cookie{Name: name, Value: value}) }
}

// start is GET /auth/oidc/start; it must answer the redirect to the provider.
func (o *oidcFixture) start(t *testing.T, opts ...reqOpt) *httptest.ResponseRecorder {
	t.Helper()
	w := do(o.edge, "GET", OIDCStartPath, nil, opts...)
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), o.idp.Issuer()+"/authorize?") {
		t.Fatalf("start: %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	return w
}

// flowCookie is the flow's binding cookie a start (or a link) set.
func flowCookie(t *testing.T, w *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	c := setCookies(w)[oidcFlowCookie]
	if c == nil || c.Value == "" {
		t.Fatalf("no %s cookie set: %v", oidcFlowCookie, w.Result().Cookies())
	}
	if !c.HttpOnly || !c.Secure || c.Path != "/" || c.Domain != "" || c.SameSite != http.SameSiteLaxMode || !strings.HasPrefix(c.Name, "__Host-") {
		t.Fatalf("the flow cookie is not a __Host-, HttpOnly, Secure, Lax cookie: %+v", c)
	}
	return c
}

// callback plays the provider for sub on the redirect started returned, and
// the browser coming back with the flow cookie.
func (o *oidcFixture) callback(t *testing.T, started *httptest.ResponseRecorder, sub string, opts ...reqOpt) *httptest.ResponseRecorder {
	t.Helper()
	q := o.idp.Authorize(t, started.Header().Get("Location"), sub)
	c := flowCookie(t, started)
	return do(o.edge, "GET", OIDCCallbackPath+"?"+q.Encode(), nil, append([]reqOpt{withRawCookie(c.Name, c.Value)}, opts...)...)
}

func signedInAs(t *testing.T, o *oidcFixture, w *httptest.ResponseRecorder) (users.User, gotrue.Claims) {
	t.Helper()
	ck := setCookies(w)
	at := ck[accessCookieName]
	if at == nil || at.Value == "" {
		t.Fatalf("no session cookie: %d %s", w.Code, w.Body.String())
	}
	c, err := o.fake.Verifier().Verify(at.Value)
	if err != nil {
		t.Fatal(err)
	}
	u, err := o.store.BySub(context.Background(), c.Subject)
	if err != nil {
		t.Fatal(err)
	}
	return u, c
}

func noSession(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if at := setCookies(w)[accessCookieName]; at != nil && at.Value != "" && at.MaxAge >= 0 {
		t.Fatalf("a session cookie was set: %d %s", w.Code, w.Body.String())
	}
}

func TestAFirstSingleSignOnCreatesAMemberAndSignsItIn(t *testing.T) {
	o := newOIDCFixture(t)
	o.addIDPUser("1001", "alice@example.test", oidcRole)
	w := o.callback(t, o.start(t), "1001")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("callback: %d %q %s", w.Code, w.Header().Get("Location"), w.Body.String())
	}
	u, _ := signedInAs(t, o, w)
	if u.Email != "alice@example.test" || u.ID == 1 {
		t.Fatalf("signed in as %+v; want a new account for the provider's email, not user 1", u)
	}
	idn, err := o.ids.IdentityBySubject(context.Background(), o.idp.Issuer(), "1001")
	if err != nil || idn.UserID != u.ID || !idn.CreatedUser {
		t.Fatalf("link = %+v, %v", idn, err)
	}
	if setCookies(w)[knownDeviceCookieName] == nil {
		t.Fatal("a single sign-on did not mark the browser a known device")
	}
	// The session works, as a MEMBER.
	ck := setCookies(w)
	r := do(o.edge, "GET", "/account", nil, withCookies(ck[accessCookieName].Value, ck[refreshCookieName].Value))
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "alice@example.test") {
		t.Fatalf("/account with the new session: %d", r.Code)
	}
	ps := o.principals()
	if p := ps[len(ps)-1]; p.UserID != u.ID || p.Role != authz.RoleMember {
		t.Fatalf("principal = %+v; want user %d as a member", p, u.ID)
	}
	if got := strings.Join(o.ids.actions(), ","); got != "oidc.account_create,oidc.signin" {
		t.Fatalf("audit = %s", got)
	}
}

// TestASignInWithAnExistingUsersEmailIsRefused: NO TAKEOVER BY EMAIL. A muster
// user's address at the provider signs nothing in, links nothing, and leaves
// the user's row as it was — in any case of the address.
func TestASignInWithAnExistingUsersEmailIsRefused(t *testing.T) {
	for _, email := range []string{"bob@example.test", "BOB@Example.test"} {
		t.Run(email, func(t *testing.T) {
			o := newOIDCFixture(t)
			o.member("bob@example.test", 7, authz.RoleMember)
			before, _ := o.store.ByID(context.Background(), 7)
			o.addIDPUser("1002", email, oidcRole)
			w := o.callback(t, o.start(t), "1002")
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "link this sign-in from Account") {
				t.Fatalf("callback: %d %s; want 403 and %q", w.Code, w.Body.String(), OIDCEmailInUse)
			}
			noSession(t, w)
			if o.ids.count() != 0 {
				t.Fatal("a refused sign-in left a link")
			}
			if after, _ := o.store.ByID(context.Background(), 7); after.GotrueSub != before.GotrueSub || after.Email != before.Email {
				t.Fatalf("user 7 changed: %+v -> %+v", before, after)
			}
			// Refused BEFORE any account is attempted, naming the user whose
			// email it is (the store refuses again inside its transaction, and
			// that refusal could name nobody).
			if got := strings.Join(o.ids.actions(), ","); got != "oidc.signin_refused" || o.ids.audit[0].object != users.UserObject(7) {
				t.Fatalf("audit = %s on %q; want oidc.signin_refused on %s", got, o.ids.audit[0].object, users.UserObject(7))
			}
			if n := o.fake.UserCount(); n != 1 {
				t.Fatalf("GoTrue has %d logins; a refused sign-in made one", n)
			}
		})
	}
}

// TestALinkedAccountSignsInAsItsLinkedUser: the link decides, not the email —
// a provider account whose email changed (or never matched) still signs in as
// the user it is linked to.
func TestALinkedAccountSignsInAsItsLinkedUser(t *testing.T) {
	o := newOIDCFixture(t)
	o.member("carol@example.test", 7, authz.RoleMember)
	o.addIDPUser("1003", "someone-else@example.test", oidcRole)
	if _, err := o.ids.LinkIdentity(context.Background(), users.Actor{UserID: 7}, 7, users.NewIdentity{Issuer: o.idp.Issuer(), Subject: "1003",
		Seal: func(uid int64) ([]byte, error) { return o.sealer.Seal(uid, o.idp.Issuer(), "1003", "rt-old") }}); err != nil {
		t.Fatal(err)
	}
	w := o.callback(t, o.start(t), "1003")
	if w.Code != http.StatusSeeOther {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	if u, _ := signedInAs(t, o, w); u.ID != 7 {
		t.Fatalf("signed in as user %d, want 7", u.ID)
	}
	if n := o.userCount(); n != 2 {
		t.Fatalf("%d muster users; a linked sign-in made another", n)
	}
	// The new refresh token replaced the stored one, and the old was revoked.
	idn, _ := o.ids.IdentityOf(context.Background(), 7, o.idp.Issuer())
	if rt, err := o.sealer.Open(7, o.idp.Issuer(), "1003", idn.RefreshSealed); err != nil || rt == "rt-old" {
		t.Fatalf("stored refresh token = %q, %v; want the new one", rt, err)
	}
	if rev := o.idp.Revoked(); len(rev) != 1 || rev[0] != "rt-old" {
		t.Fatalf("revoked = %v, want [rt-old]", rev)
	}
}

// TestEachProviderRefusalSignsNothingIn: every check on the provider's answer
// refuses on its own, and a refusal signs nothing in and makes nobody.
func TestEachProviderRefusalSignsNothingIn(t *testing.T) {
	wrong, empty, other := "not-the-nonce", "", "2002"
	cases := []struct {
		name   string
		roles  []string
		tamper oidctest.Tamper
		want   string
	}{
		{"wrong issuer", []string{oidcRole}, oidctest.Tamper{Issuer: "https://idp.other.example.test"}, OIDCUnverified},
		{"wrong audience", []string{oidcRole}, oidctest.Tamper{Audience: []string{"another-client"}}, OIDCUnverified},
		{"expired id_token", []string{oidcRole}, oidctest.Tamper{ExpIn: -5 * time.Minute}, OIDCUnverified},
		{"another nonce", []string{oidcRole}, oidctest.Tamper{Nonce: &wrong}, OIDCUnverified},
		{"no nonce", []string{oidcRole}, oidctest.Tamper{Nonce: &empty}, OIDCUnverified},
		{"signed with another key", []string{oidcRole}, oidctest.Tamper{OtherKey: true}, OIDCUnverified},
		{"no id_token", []string{oidcRole}, oidctest.Tamper{NoIDToken: true}, OIDCUnverified},
		{"userinfo for another subject", []string{oidcRole}, oidctest.Tamper{UserinfoAs: other}, OIDCUnverified},
		{"no required role", []string{"tester"}, oidctest.Tamper{}, OIDCNoRole},
		{"a role that only contains the name", []string{oidcRole + "-old", "x-" + oidcRole}, oidctest.Tamper{}, OIDCNoRole},
		{"no refresh token", []string{oidcRole}, oidctest.Tamper{NoRefresh: true}, OIDCNoOffline},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := newOIDCFixture(t)
			o.addIDPUser("1004", "dave@example.test", c.roles...)
			o.addIDPUser(other, "other@example.test", oidcRole)
			o.idp.SetTamper(c.tamper)
			w := o.callback(t, o.start(t), "1004")
			if w.Code < 400 || !strings.Contains(w.Body.String(), c.want) {
				t.Fatalf("callback: %d %s; want a refusal saying %q", w.Code, w.Body.String(), c.want)
			}
			noSession(t, w)
			if o.ids.count() != 0 || o.userCount() != 1 {
				t.Fatalf("a refused sign-in made %d link(s) and %d user(s)", o.ids.count(), o.userCount())
			}
		})
	}
}

// TestTheFlowIsBoundAndSingleUse: the callback needs the state it was given,
// the browser that started it, and works once.
func TestTheFlowIsBoundAndSingleUse(t *testing.T) {
	o := newOIDCFixture(t)
	o.addIDPUser("1005", "erin@example.test", oidcRole)
	started := o.start(t)
	q := o.idp.Authorize(t, started.Header().Get("Location"), "1005")
	c := flowCookie(t, started)
	cb := func(q url.Values, opts ...reqOpt) *httptest.ResponseRecorder {
		return do(o.edge, "GET", OIDCCallbackPath+"?"+q.Encode(), nil, opts...)
	}
	bad := url.Values{"code": {q.Get("code")}, "state": {"not-the-state"}}
	if w := cb(bad, withRawCookie(c.Name, c.Value)); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), OIDCFlowInvalid) {
		t.Fatalf("wrong state: %d %s", w.Code, w.Body.String())
	}
	// Another browser (no cookie, or another flow's) cannot spend this state.
	other := flowCookie(t, o.start(t))
	if w := cb(q, withRawCookie(other.Name, other.Value)); w.Code != http.StatusBadRequest {
		t.Fatalf("another browser's cookie: %d %s", w.Code, w.Body.String())
	}
	// That attempt SPENT the state: the right browser now finds nothing.
	if w := cb(q, withRawCookie(c.Name, c.Value)); w.Code != http.StatusBadRequest {
		t.Fatalf("a state spent by a refused callback was honoured: %d", w.Code)
	}
	// A fresh flow completes once, then its replay is refused.
	started = o.start(t)
	q = o.idp.Authorize(t, started.Header().Get("Location"), "1005")
	c = flowCookie(t, started)
	if w := cb(q, withRawCookie(c.Name, c.Value)); w.Code != http.StatusSeeOther {
		t.Fatalf("control: the right browser: %d %s", w.Code, w.Body.String())
	}
	if w := cb(q, withRawCookie(c.Name, c.Value)); w.Code != http.StatusBadRequest {
		t.Fatalf("a replayed callback: %d %s", w.Code, w.Body.String())
	}
	// A flow older than its TTL is refused.
	started = o.start(t)
	q = o.idp.Authorize(t, started.Header().Get("Location"), "1005")
	c = flowCookie(t, started)
	o.fake.Advance(oidcFlowTTL + time.Second)
	if w := cb(q, withRawCookie(c.Name, c.Value)); w.Code != http.StatusBadRequest {
		t.Fatalf("an expired flow: %d", w.Code)
	}
}

func TestTheProviderSayingNoSignsNothingIn(t *testing.T) {
	o := newOIDCFixture(t)
	started := o.start(t)
	c := flowCookie(t, started)
	loc, _ := url.Parse(started.Header().Get("Location"))
	q := url.Values{"error": {"access_denied"}, "state": {loc.Query().Get("state")}}
	w := do(o.edge, "GET", OIDCCallbackPath+"?"+q.Encode(), nil, withRawCookie(c.Name, c.Value))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), OIDCCancelled) {
		t.Fatalf("callback: %d %s", w.Code, w.Body.String())
	}
	noSession(t, w)
}

func TestSingleSignOnIsOffUntilConfiguredAndOnlyOnTheBrowserListener(t *testing.T) {
	f := newGoTrueFixture(t)
	for _, p := range []string{OIDCStartPath, OIDCCallbackPath} {
		if w := do(f.edge, "GET", p, nil); w.Code != http.StatusNotFound {
			t.Errorf("%s with single sign-on off: %d, want 404", p, w.Code)
		}
	}
	if strings.Contains(do(f.edge, "GET", "/login", nil).Body.String(), `id="oidc-signin"`) {
		t.Error("the sign-in page offers single sign-on while it is off")
	}
	o := newOIDCFixture(t)
	page := do(o.edge, "GET", "/login?next=/tasks", nil).Body.String()
	for _, want := range []string{`id="oidc-signin" href="/auth/oidc/start?next=%2Ftasks"`, `>Sign in with Example ID</a>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the sign-in page lacks %q while single sign-on is on", want)
		}
	}
	if w := do(o.machine, "GET", OIDCStartPath, nil); w.Code != http.StatusForbidden {
		t.Errorf("start on the machine listener: %d, want 403", w.Code)
	}
}

// sessionOf is a fresh session of sub: (access, refresh).
func (o *oidcFixture) sessionOf(sub string) (string, string) {
	at, rt, _ := o.fake.Mint(sub)
	return at, rt
}

func TestLinkAndUnlinkNeedASessionAndAFreshSignIn(t *testing.T) {
	o := newOIDCFixture(t)
	sub := o.member("frank@example.test", 7, authz.RoleMember)
	o.addIDPUser("1006", "frank-at-idp@example.test", oidcRole)

	if w := do(o.edge, "POST", accountOIDCLinkPath, url.Values{}); w.Code != http.StatusUnauthorized && w.Code != http.StatusSeeOther {
		t.Fatalf("link with no session: %d", w.Code)
	}
	// A stale sign-in is asked to confirm.
	sat, srt, ssid := o.fake.Mint(sub)
	o.fake.SetSessionAMR(ssid, gotrue.AMR{{Method: "password", Timestamp: o.fake.Now().Add(-25 * time.Hour).Unix()}})
	o.fake.Advance(16 * time.Minute)
	w := do(o.edge, "POST", accountOIDCLinkPath, url.Values{}, withCookies(sat, srt))
	if w.Code != http.StatusForbidden || w.Header().Get("X-Muster-Step-Up") != "required" {
		t.Fatalf("link on a stale sign-in: %d %q", w.Code, w.Header().Get("X-Muster-Step-Up"))
	}
	// A fresh one goes to the provider and comes back linked.
	at, rt := o.sessionOf(sub)
	w = do(o.edge, "POST", accountOIDCLinkPath, url.Values{}, withCookies(at, rt))
	if w.Code != http.StatusSeeOther || !strings.HasPrefix(w.Header().Get("Location"), o.idp.Issuer()+"/authorize?") {
		t.Fatalf("link on a fresh sign-in: %d %q", w.Code, w.Header().Get("Location"))
	}
	cb := o.callback(t, w, "1006", withCookies(at, rt))
	if cb.Code != http.StatusSeeOther || cb.Header().Get("Location") != "/account?oidc=linked" {
		t.Fatalf("link callback: %d %q %s", cb.Code, cb.Header().Get("Location"), cb.Body.String())
	}
	if idn, err := o.ids.IdentityOf(context.Background(), 7, o.idp.Issuer()); err != nil || idn.Subject != "1006" || idn.CreatedUser {
		t.Fatalf("link = %+v, %v", idn, err)
	}
	// The linked account now signs in as user 7.
	if u, _ := signedInAs(t, o, o.callback(t, o.start(t), "1006")); u.ID != 7 {
		t.Fatalf("the linked account signed in as user %d", u.ID)
	}
	// Unlink: stale is asked to confirm; fresh removes the link and revokes.
	sat, srt, ssid = o.fake.Mint(sub)
	o.fake.SetSessionAMR(ssid, gotrue.AMR{{Method: "password", Timestamp: o.fake.Now().Add(-25 * time.Hour).Unix()}})
	o.fake.Advance(16 * time.Minute)
	if w := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(sat, srt)); w.Code != http.StatusForbidden {
		t.Fatalf("unlink on a stale sign-in: %d", w.Code)
	}
	at, rt = o.sessionOf(sub)
	if w := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(at, rt)); w.Code != http.StatusSeeOther {
		t.Fatalf("unlink: %d %s", w.Code, w.Body.String())
	}
	if _, err := o.ids.IdentityOf(context.Background(), 7, o.idp.Issuer()); err == nil {
		t.Fatal("the link survived the unlink")
	}
	if len(o.idp.Revoked()) == 0 {
		t.Fatal("the unlinked refresh token was not revoked at the provider")
	}
	for _, want := range []string{"oidc.link", "oidc.unlink"} {
		if !strings.Contains(strings.Join(o.ids.actions(), ","), want) {
			t.Errorf("no %s audit row: %v", want, o.ids.actions())
		}
	}
}

// TestALinkCannotTakeAnotherUsersProviderAccount: a provider account already
// linked to user 7 cannot be linked by user 8.
func TestALinkCannotTakeAnotherUsersProviderAccount(t *testing.T) {
	o := newOIDCFixture(t)
	o.member("g7@example.test", 7, authz.RoleMember)
	sub8 := o.member("g8@example.test", 8, authz.RoleMember)
	o.addIDPUser("1007", "g@example.test", oidcRole)
	if _, err := o.ids.LinkIdentity(context.Background(), users.Actor{UserID: 7}, 7, users.NewIdentity{Issuer: o.idp.Issuer(), Subject: "1007",
		Seal: func(uid int64) ([]byte, error) { return []byte("x"), nil }}); err != nil {
		t.Fatal(err)
	}
	at, rt := o.sessionOf(sub8)
	w := do(o.edge, "POST", accountOIDCLinkPath, url.Values{}, withCookies(at, rt))
	cb := o.callback(t, w, "1007", withCookies(at, rt))
	if cb.Code != http.StatusConflict || !strings.Contains(cb.Body.String(), OIDCLinkTaken) {
		t.Fatalf("link of another user's account: %d %s", cb.Code, cb.Body.String())
	}
	if idn, _ := o.ids.IdentityBySubject(context.Background(), o.idp.Issuer(), "1007"); idn.UserID != 7 {
		t.Fatalf("the link moved to user %d", idn.UserID)
	}
}

// TestASingleSignOnIsAStepUpOnlyByTheProvidersAuthTime: the session a single
// sign-on mints is fresh by the id_token's auth_time and the window — never by
// the mint's own amr ("otp", now).
func TestASingleSignOnIsAStepUpOnlyByTheProvidersAuthTime(t *testing.T) {
	cases := []struct {
		name  string
		at    func(now time.Time) time.Time
		fresh bool
	}{
		{"auth_time now", func(now time.Time) time.Time { return now }, true},
		{"auth_time older than the window", func(now time.Time) time.Time { return now.Add(-25 * time.Hour) }, false},
		{"no auth_time", func(time.Time) time.Time { return time.Unix(0, 0) }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := newOIDCFixture(t)
			o.addIDPUser("1008", "hana@example.test", oidcRole)
			at := c.at(o.fake.Now())
			o.idp.SetTamper(oidctest.Tamper{AuthTime: &at})
			w := o.callback(t, o.start(t), "1008")
			if w.Code != http.StatusSeeOther {
				t.Fatalf("sign-in: %d %s", w.Code, w.Body.String())
			}
			ck := setCookies(w)
			// The probe: unlinking needs a fresh sign-in.
			r := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(ck[accessCookieName].Value, ck[refreshCookieName].Value))
			if fresh := r.Code == http.StatusSeeOther; fresh != c.fresh {
				t.Fatalf("unlink right after the sign-in: %d (fresh=%v), want fresh=%v", r.Code, fresh, c.fresh)
			}
		})
	}
}

// TestConfirmWithTheProviderMakesTheSessionFresh: a stale session of a linked
// user confirms through the provider and is fresh after; an account that is
// not the linked one confirms nothing.
func TestConfirmWithTheProviderMakesTheSessionFresh(t *testing.T) {
	o := newOIDCFixture(t)
	sub := o.member("ivy@example.test", 7, authz.RoleMember)
	o.addIDPUser("1009", "ivy-idp@example.test", oidcRole)
	o.addIDPUser("1010", "not-ivy@example.test", oidcRole)
	if _, err := o.ids.LinkIdentity(context.Background(), users.Actor{UserID: 7}, 7, users.NewIdentity{Issuer: o.idp.Issuer(), Subject: "1009",
		Seal: func(uid int64) ([]byte, error) { return o.sealer.Seal(uid, o.idp.Issuer(), "1009", "rt") }}); err != nil {
		t.Fatal(err)
	}
	at, rt, sid := o.fake.Mint(sub)
	o.fake.SetSessionAMR(sid, gotrue.AMR{{Method: "password", Timestamp: o.fake.Now().Add(-25 * time.Hour).Unix()}})
	o.fake.Advance(16 * time.Minute)
	// The refresh happens on the first request; keep the refreshed pair.
	w := do(o.edge, "GET", "/account", nil, withCookies(at, rt))
	ck := setCookies(w)
	at, rt = ck[accessCookieName].Value, ck[refreshCookieName].Value
	if !strings.Contains(w.Body.String(), `id="account-oidc-confirm"`) {
		t.Fatal("Account does not offer the confirm to a linked user")
	}
	if r := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(at, rt)); r.Code != http.StatusForbidden {
		t.Fatalf("control: the session is not stale: %d", r.Code)
	}
	// Another provider account confirms nothing.
	start := do(o.edge, "POST", accountOIDCConfirmPath, url.Values{"next": {"/tasks"}}, withCookies(at, rt))
	if cb := o.callback(t, start, "1010", withCookies(at, rt)); cb.Code != http.StatusForbidden || !strings.Contains(cb.Body.String(), OIDCNotLinked) {
		t.Fatalf("confirm as another account: %d %s", cb.Code, cb.Body.String())
	}
	if r := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(at, rt)); r.Code != http.StatusForbidden {
		t.Fatalf("a refused confirm made the session fresh: %d", r.Code)
	}
	start = do(o.edge, "POST", accountOIDCConfirmPath, url.Values{"next": {"/tasks"}}, withCookies(at, rt))
	cb := o.callback(t, start, "1009", withCookies(at, rt))
	if cb.Code != http.StatusSeeOther || cb.Header().Get("Location") != "/tasks" {
		t.Fatalf("confirm: %d %q %s", cb.Code, cb.Header().Get("Location"), cb.Body.String())
	}
	if r := do(o.edge, "POST", accountOIDCUnlinkPath, url.Values{}, withCookies(at, rt)); r.Code != http.StatusSeeOther {
		t.Fatalf("after the confirm the session is still stale: %d", r.Code)
	}
}

// TestTheAccountPageLinkConfirmsInPlace is the step-up ledger's proof for the
// link and unlink gates: their forms are marked data-step-up-form on a page
// that draws the confirm dialog.
func TestTheAccountPageLinkConfirmsInPlace(t *testing.T) {
	o := newOIDCFixture(t)
	sub := o.member("jo@example.test", 7, authz.RoleMember)
	at, rt := o.sessionOf(sub)
	body := do(o.edge, "GET", "/account", nil, withCookies(at, rt)).Body.String()
	for _, want := range []string{`action="` + accountOIDCLinkPath + `" data-step-up-form`, `id="term-confirm"`, "musterStepUpForms"} {
		if !strings.Contains(body, want) {
			t.Errorf("Account lacks %q", want)
		}
	}
	if _, err := o.ids.LinkIdentity(context.Background(), users.Actor{UserID: 7}, 7, users.NewIdentity{Issuer: o.idp.Issuer(), Subject: "1011",
		Seal: func(uid int64) ([]byte, error) { return []byte("x"), nil }}); err != nil {
		t.Fatal(err)
	}
	body = do(o.edge, "GET", "/account", nil, withCookies(at, rt)).Body.String()
	for _, want := range []string{`action="` + accountOIDCUnlinkPath + `" data-step-up-form`, `id="term-confirm-sso"`, "Confirm with Example ID"} {
		if !strings.Contains(body, want) {
			t.Errorf("Account (linked) lacks %q", want)
		}
	}
}

// linkWithGrant signs sub in once (creating its member), so its link holds a
// real refresh token of the provider's, and returns the link.
func (o *oidcFixture) linkWithGrant(t *testing.T, sub, email string) users.Identity {
	t.Helper()
	o.addIDPUser(sub, email, oidcRole)
	if w := o.callback(t, o.start(t), sub); w.Code != http.StatusSeeOther {
		t.Fatalf("sign-in: %d %s", w.Code, w.Body.String())
	}
	idn, err := o.ids.IdentityBySubject(context.Background(), o.idp.Issuer(), sub)
	if err != nil {
		t.Fatal(err)
	}
	return idn
}

func (o *oidcFixture) userCount() int {
	o.store.mu.Lock()
	defer o.store.mu.Unlock()
	return len(o.store.rows)
}

func (o *oidcFixture) disabled(t *testing.T, uid int64) bool {
	t.Helper()
	u, err := o.store.ByID(context.Background(), uid)
	if err != nil {
		t.Fatal(err)
	}
	return u.Disabled()
}

func (o *oidcFixture) lastDisableReason() string {
	o.ids.mu.Lock()
	defer o.ids.mu.Unlock()
	for i := len(o.ids.audit) - 1; i >= 0; i-- {
		if a := o.ids.audit[i]; a.action == "oidc.disable" {
			r, _ := a.detail["reason"].(string)
			return r
		}
	}
	return ""
}

func TestTheRecheckDisablesOnRoleLossAndOnARefusedAccount(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(o *oidcFixture, sub string)
		want   string
	}{
		{"role kept", func(*oidcFixture, string) {}, "ok"},
		{"role lost", func(o *oidcFixture, sub string) { o.idp.SetRoles(sub, "tester") }, OIDCDisableRoleLost},
		{"banned", func(o *oidcFixture, sub string) { o.idp.Ban(sub) }, OIDCDisableRefused},
	} {
		t.Run(c.name, func(t *testing.T) {
			o := newOIDCFixture(t)
			idn := o.linkWithGrant(t, "1012", "kim@example.test")
			c.change(o, "1012")
			ctx := context.Background()
			if got := o.s.oidcRecheck(ctx, idn); got != "" {
				t.Fatalf("a link checked moments ago was re-checked: %q", got)
			}
			o.ids.setChecked(idn.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
			o.fake.Advance(time.Minute)
			if got := o.s.oidcRecheck(ctx, idn); got != c.want {
				t.Fatalf("re-check = %q, want %q", got, c.want)
			}
			if dis := o.disabled(t, idn.UserID); dis != (c.want != "ok") {
				t.Fatalf("disabled = %v after %q", dis, c.want)
			}
			if c.want != "ok" && o.lastDisableReason() != c.want {
				t.Fatalf("audit reason = %q, want %q", o.lastDisableReason(), c.want)
			}
		})
	}
}

// TestARecheckThatFailsDisablesOnlyPastTheGrace: a refresh token the provider
// refuses is a failure, not a verdict, until OIDCRecheckGrace has passed since
// the last good check.
func TestARecheckThatFailsDisablesOnlyPastTheGrace(t *testing.T) {
	o := newOIDCFixture(t)
	idn := o.linkWithGrant(t, "1013", "lee@example.test")
	o.idp.RevokeRefreshTokens("1013")
	ctx := context.Background()
	o.ids.setChecked(idn.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
	if got := o.s.oidcRecheck(ctx, idn); got != "failed" || o.disabled(t, idn.UserID) {
		t.Fatalf("within the grace: %q, disabled=%v", got, o.disabled(t, idn.UserID))
	}
	o.ids.setChecked(idn.ID, o.fake.Now().Add(-OIDCRecheckGrace-time.Minute))
	if got := o.s.oidcRecheck(ctx, idn); got != OIDCDisableCheckFailures || !o.disabled(t, idn.UserID) {
		t.Fatalf("past the grace: %q, disabled=%v", got, o.disabled(t, idn.UserID))
	}
}

// TestTheRecheckPassReachesEveryDueLink: the loop's pass finds what is due
// (and only that), and a disabled user's link is no longer due.
func TestTheRecheckPassReachesEveryDueLink(t *testing.T) {
	o := newOIDCFixture(t)
	a := o.linkWithGrant(t, "1014", "m1@example.test")
	b := o.linkWithGrant(t, "1015", "m2@example.test")
	o.idp.SetRoles("1015")
	if n := o.s.oidcRecheckPass(context.Background()); n != 0 {
		t.Fatalf("a pass with nothing due checked %d", n)
	}
	o.ids.setChecked(a.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
	o.ids.setChecked(b.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
	if n := o.s.oidcRecheckPass(context.Background()); n != 2 {
		t.Fatalf("the pass checked %d, want 2", n)
	}
	if o.disabled(t, a.UserID) || !o.disabled(t, b.UserID) {
		t.Fatalf("disabled: a=%v b=%v; want only b (role lost)", o.disabled(t, a.UserID), o.disabled(t, b.UserID))
	}
	o.ids.setChecked(b.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
	if due, _ := o.ids.IdentitiesDue(context.Background(), o.idp.Issuer(), o.fake.Now().Add(-OIDCRecheckAge), 10); len(due) != 0 {
		t.Fatalf("a disabled user's link is due: %+v", due)
	}
}

// TestASessionRefreshRechecksADueLink: the muster session refresh of a linked
// user whose link is due re-checks it (in the background) and a lost role
// disables them.
func TestASessionRefreshRechecksADueLink(t *testing.T) {
	o := newOIDCFixture(t)
	idn := o.linkWithGrant(t, "1016", "nia@example.test")
	u, _ := o.store.ByID(context.Background(), idn.UserID)
	at, rt := o.sessionOf(u.GotrueSub)
	o.idp.SetRoles("1016")
	done := make(chan struct{}, 1)
	o.s.oidc.recheckDone = func() { done <- struct{}{} }
	o.ids.setChecked(idn.ID, o.fake.Now().Add(-OIDCRecheckAge-time.Minute))
	o.fake.Advance(16 * time.Minute)
	if w := do(o.edge, "GET", "/account", nil, withCookies(at, rt)); w.Code != http.StatusOK {
		t.Fatalf("/account: %d", w.Code)
	}
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("no re-check ran after the session refresh")
	}
	if !o.disabled(t, idn.UserID) {
		t.Fatal("the role was gone and the user is not disabled")
	}
}

// TestALinkCompletesOnlyOnTheSessionThatStartedIt: a link started by user 7's
// session and completed in a browser holding another session links nothing.
func TestALinkCompletesOnlyOnTheSessionThatStartedIt(t *testing.T) {
	o := newOIDCFixture(t)
	sub7 := o.member("p7@example.test", 7, authz.RoleMember)
	sub8 := o.member("p8@example.test", 8, authz.RoleMember)
	o.addIDPUser("1017", "p@example.test", oidcRole)
	at7, rt7 := o.sessionOf(sub7)
	at8, rt8 := o.sessionOf(sub8)
	w := do(o.edge, "POST", accountOIDCLinkPath, url.Values{}, withCookies(at7, rt7))
	cb := o.callback(t, w, "1017", withCookies(at8, rt8))
	if cb.Code != http.StatusForbidden || !strings.Contains(cb.Body.String(), OIDCSessionMoved) {
		t.Fatalf("a link completed on another session: %d %s", cb.Code, cb.Body.String())
	}
	if o.ids.count() != 0 {
		t.Fatal("a link was made")
	}
}
