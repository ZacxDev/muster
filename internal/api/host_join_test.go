package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/hostjoin"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/users"
)

// `muster host join` and Account → Hosts (host_join.go), end to end through
// the real routes and session wrappers of a password-mode server, over a fake
// token store that records every mint and the principal it ran under.

// fakeHostTokens is a mirror token store that mints, lists and records.
type fakeHostTokens struct {
	mu     sync.Mutex
	minted []mintRecord
}

type mintRecord struct {
	host      string
	token     string
	by        authz.Principal
	revoked   bool
	revokedBy authz.Principal
}

func (f *fakeHostTokens) Authenticate(context.Context, string) (mirror.Token, error) {
	return mirror.Token{}, mirror.ErrBadToken
}

func (f *fakeHostTokens) CreateToken(ctx context.Context, host string) (string, mirror.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, _ := authz.From(ctx)
	id := int64(len(f.minted) + 1)
	tok := "mmt_" + strings.Repeat("t", 40) + strconv.FormatInt(100+id, 10)
	f.minted = append(f.minted, mintRecord{host: host, token: tok, by: p})
	return tok, mirror.Token{ID: id, OwnerID: p.UserID, Host: host, CreatedAt: time.Now()}, nil
}

func (f *fakeHostTokens) ListTokens(ctx context.Context) ([]mirror.Token, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []mirror.Token
	for i, m := range f.minted {
		t := mirror.Token{ID: int64(i + 1), OwnerID: m.by.UserID, Host: m.host}
		if m.revoked {
			now := time.Now()
			t.RevokedAt = &now
		}
		out = append(out, t)
	}
	return out, nil
}

// CreateTokenIfFree is CreateToken refusing a host the acting owner has a
// live token for (mirror.PGStore's contract; its SQL is pinned in
// internal/mirror's host_free_pg_test.go).
func (f *fakeHostTokens) CreateTokenIfFree(ctx context.Context, host string) (string, mirror.Token, error) {
	p, _ := authz.From(ctx)
	f.mu.Lock()
	for i, m := range f.minted {
		if m.host == host && !m.revoked && m.by.UserID == p.UserID {
			f.mu.Unlock()
			return "", mirror.Token{}, &mirror.HostTakenError{ID: int64(i + 1)}
		}
	}
	f.mu.Unlock()
	return f.CreateToken(ctx, host)
}

// RevokeToken records the revocation and the principal it ran under.
func (f *fakeHostTokens) RevokeToken(ctx context.Context, id int64) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if id < 1 || int(id) > len(f.minted) || f.minted[id-1].revoked {
		return false, nil
	}
	p, _ := authz.From(ctx)
	f.minted[id-1].revoked, f.minted[id-1].revokedBy = true, p
	return true, nil
}

func (f *fakeHostTokens) mints() []mintRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mintRecord(nil), f.minted...)
}

// auditingUsers is stubUsers with the audit write recorded.
type auditingUsers struct {
	stubUsers
	mu   sync.Mutex
	rows []auditRow
}

type auditRow struct {
	by             users.Actor
	action, object string
	detail         map[string]any
}

func (a *auditingUsers) Audit(_ context.Context, by users.Actor, action, object string, detail map[string]any) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.rows = append(a.rows, auditRow{by, action, object, detail})
	return nil
}

func (a *auditingUsers) audits() []auditRow {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]auditRow(nil), a.rows...)
}

type joinRig struct {
	s    *Server
	h    http.Handler
	toks *fakeHostTokens
	aud  *auditingUsers
}

func newJoinRig(t *testing.T) *joinRig {
	t.Helper()
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	r := &joinRig{s: s, toks: &fakeHostTokens{}, aud: &auditingUsers{}}
	s.UseExtensions(Extensions{MirrorTokens: r.toks, Users: r.aud, APITokens: principalAPITokens{}})
	s.hostJoin.hold = time.Millisecond
	r.h = s.Handler()
	return r
}

type joinStart struct {
	Code       string `json:"code"`
	Binding    string `json:"binding"`
	ApproveURL string `json:"approve_url"`
	ExpiresIn  int    `json:"expires_in"`
}

// jsonPost posts body as JSON from addr.
func (j *joinRig) jsonPost(path, addr string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(string(b)))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("User-Agent", "muster-host-join/1.2.3 (linux/amd64)")
	if addr != "" {
		r.RemoteAddr = addr
	}
	w := httptest.NewRecorder()
	j.h.ServeHTTP(w, r)
	return w
}

func (j *joinRig) start(t *testing.T, host string) joinStart {
	t.Helper()
	w := j.jsonPost(HostJoinStartPath, "", map[string]string{"host": host})
	var s joinStart
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &s) != nil || s.Code == "" || !hostjoin.BindingShapeOK(s.Binding) {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	return s
}

type joinWait struct {
	State string `json:"state"`
	Host  string `json:"host"`
	Token string `json:"token"`
}

func (j *joinRig) wait(t *testing.T, binding string) joinWait {
	t.Helper()
	w := j.jsonPost(HostJoinWaitPath, "", map[string]string{"binding": binding})
	var out joinWait
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		t.Fatalf("wait: %d %s", w.Code, w.Body)
	}
	return out
}

// fresh is the operator's password-mode session, signed in now.
func (j *joinRig) fresh() reqOpt { return passwordCookie(j.s, time.Now()) }

func (j *joinRig) approve(code, host string, opts ...reqOpt) *httptest.ResponseRecorder {
	return do(j.h, http.MethodPost, accountHostsApprove, url.Values{"code": {code}, "host": {host}}, opts...)
}

// TestAHostJoinApprovalTakesOnlyAnOwnersFreshBrowserSession: the hazard
// mirror_cli.go names — a credential that merely REACHES muster minting one
// that reaches the owner's terminals — is closed. The shared hook token, a
// live personal access key of the owner's, no credential, a stale sign-in, a
// sign-in another device approved and a cross-origin form each mint nothing;
// an owner's fresh browser session mints exactly once, as that owner.
func TestAHostJoinApprovalTakesOnlyAnOwnersFreshBrowserSession(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	bearer := func(tok string) reqOpt {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+tok) }
	}
	for _, c := range []struct {
		name string
		opts []reqOpt
		want int
	}{
		{"the shared hook token", []reqOpt{bearer(testHookToken)}, http.StatusUnauthorized},
		{"the hook token as X-Muster-Token", []reqOpt{func(r *http.Request) { r.Header.Set("X-Muster-Token", testHookToken) }}, http.StatusUnauthorized},
		{"the owner's own live personal access key", []reqOpt{bearer(pAPIToken)}, http.StatusUnauthorized},
		{"no credential", nil, http.StatusUnauthorized},
		{"a stale sign-in", []reqOpt{passwordCookie(j.s, time.Now().Add(-stepup.Window()-time.Minute))}, http.StatusForbidden},
		{"a sign-in another device approved", []reqOpt{delegatedCookie(j.s)}, http.StatusForbidden},
		{"a fresh session from another origin", []reqOpt{j.fresh(), func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }}, http.StatusForbidden},
	} {
		w := j.approve(a.Code, "laptop", c.opts...)
		if w.Code != c.want {
			t.Errorf("%s: %d, want %d: %s", c.name, w.Code, c.want, w.Body)
		}
		if n := len(j.toks.mints()); n != 0 {
			t.Fatalf("%s minted %d token(s)", c.name, n)
		}
	}
	if got := j.wait(t, a.Binding); got.State != string(hostjoin.StatePending) || got.Token != "" {
		t.Fatalf("after the refused approvals the machine reads %+v; want pending", got)
	}
	// The control: the owner's fresh browser session.
	w := j.approve(a.Code, "laptop", j.fresh())
	if w.Code != http.StatusOK || !says(w.Body.String(), "Approved. laptop receives its key now") {
		t.Fatalf("CONTROL: a fresh owner session: %d %s", w.Code, w.Body)
	}
	m := j.toks.mints()
	if len(m) != 1 || m[0].host != "laptop" || m[0].by.UserID != authz.OperatorUserID || m[0].by.Via != authz.ViaSession {
		t.Fatalf("mints %+v; want one, for laptop, as the owner's session", m)
	}
	if got := j.wait(t, a.Binding); got.State != string(hostjoin.StateApproved) || got.Token != m[0].token || got.Host != "laptop" {
		t.Fatalf("the waiting machine read %+v; want the minted token", got)
	}
}

// TestTheHostsDoorRefusesAnyPrincipalButAnOwnersSession: requireHostsOwner,
// behind whichever wrapper admitted the request, refuses a principal that is
// not a browser session's (even an admin's access key) and a session that is
// not an owner's — or whose role could not be read.
func TestTheHostsDoorRefusesAnyPrincipalButAnOwnersSession(t *testing.T) {
	j := newJoinRig(t)
	reached := 0
	h := j.s.requireHostsOwner(func(http.ResponseWriter, *http.Request) { reached++ })
	for _, c := range []struct {
		p    authz.Principal
		want string
	}{
		{authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaToken}, HostsSessionOnly},
		{authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaHook}, HostsSessionOnly},
		{authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaDevice}, HostsSessionOnly},
		{authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession}, HostsOwnerOnly},
		{authz.Principal{UserID: 1, Role: authz.RoleMember, Via: authz.ViaSession, RoleUncertain: true}, HostsOwnerOnly},
	} {
		r := httptest.NewRequest(http.MethodPost, accountHostsApprove, nil).WithContext(authz.WithPrincipal(context.Background(), c.p))
		w := httptest.NewRecorder()
		h(w, r)
		if w.Code != http.StatusForbidden || !says(w.Body.String(), c.want) {
			t.Errorf("%+v: %d %s; want 403 %q", c.p, w.Code, w.Body, c.want)
		}
	}
	r := httptest.NewRequest(http.MethodPost, accountHostsApprove, nil).WithContext(authz.WithPrincipal(context.Background(),
		authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession}))
	h(httptest.NewRecorder(), r)
	if reached != 1 {
		t.Fatalf("the handler ran %d times; want once, for the owner's session only", reached)
	}
}

// TestAHostJoinTokenGoesOnlyToTheWaitingConnection: the token is handed to the
// wait that holds the attempt's binding — not to its code, another attempt's
// binding or an invented one. A second wait on the binding is handed the SAME
// token (the first answer may never have reached the machine), and nothing
// more is minted.
func TestAHostJoinTokenGoesOnlyToTheWaitingConnection(t *testing.T) {
	j := newJoinRig(t)
	a, b := j.start(t, "laptop"), j.start(t, "desk")
	if w := j.approve(a.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	for _, other := range []string{b.Binding, a.Code, hostjoin.BindingPrefix + strings.Repeat("A", 43), ""} {
		if got := j.wait(t, other); got.Token != "" || got.State == string(hostjoin.StateApproved) {
			t.Fatalf("a wait with %q collected %+v", other, got)
		}
	}
	got := j.wait(t, a.Binding)
	if got.State != string(hostjoin.StateApproved) || got.Token == "" {
		t.Fatalf("the bound wait: %+v", got)
	}
	if again := j.wait(t, a.Binding); again.State != string(hostjoin.StateApproved) || again.Token != got.Token {
		t.Fatalf("a second wait on the binding: %+v; want the same token again", again)
	}
	for _, other := range []string{b.Binding, a.Code} {
		if got := j.wait(t, other); got.Token != "" || got.State == string(hostjoin.StateApproved) {
			t.Fatalf("after the hand-over, a wait with %q collected %+v", other, got)
		}
	}
	if m := j.toks.mints(); len(m) != 1 || m[0].revoked {
		t.Fatalf("mints %+v; want one, live", m)
	}
}

// TestAHostJoinCodeWorksOnceAndExpires: a used code approves nothing more, and
// a code past its ten minutes neither shows nor approves.
func TestAHostJoinCodeWorksOnceAndExpires(t *testing.T) {
	j := newJoinRig(t)
	var mu sync.Mutex
	now := time.Now()
	j.s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	a := j.start(t, "laptop")
	if w := j.approve(a.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d", w.Code)
	}
	// Under another name, so the code (not the taken name) is what refuses it.
	if w := j.approve(a.Code, "laptop-b", j.fresh()); w.Code != http.StatusConflict || !says(w.Body.String(), HostJoinNoCode) {
		t.Fatalf("a second approval: %d; want 409 saying no machine waits", w.Code)
	}
	if n := len(j.toks.mints()); n != 1 {
		t.Fatalf("%d mints; want 1", n)
	}
	b := j.start(t, "desk")
	mu.Lock()
	now = now.Add(hostjoin.TTL)
	mu.Unlock()
	if w := do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {b.Code}}, j.fresh()); w.Code != http.StatusConflict {
		t.Fatalf("an expired code's card: %d; want 409", w.Code)
	}
	if w := j.approve(b.Code, "desk", j.fresh()); w.Code != http.StatusConflict {
		t.Fatalf("an expired code's approval: %d; want 409", w.Code)
	}
	if got := j.wait(t, b.Binding); got.State != string(hostjoin.StateExpired) {
		t.Fatalf("the expired attempt's wait: %+v", got)
	}
	if n := len(j.toks.mints()); n != 1 {
		t.Fatalf("the expired code minted: %d mints", n)
	}
}

// TestAnOwnerApprovesAMachine: the typed code shows what is asking — its
// address, program and proposed name — with the warning; the owner renames
// it, and the machine receives the token under that name; the approval is
// audited as the owner, with the code's fingerprint and never the code. A
// denial tells the machine and is audited; a cancel ends the code.
func TestAnOwnerApprovesAMachine(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	if !strings.HasSuffix(a.ApproveURL, AccountHostsPath) || a.ExpiresIn != int(hostjoin.TTL/time.Second) {
		t.Fatalf("start: %+v", a)
	}
	typed := strings.ToLower(strings.ReplaceAll(a.Code, "-", ""))
	// The owner's browser is somewhere else than the machine: the card shows
	// both addresses, side by side.
	fromOwner := func(r *http.Request) { r.RemoteAddr = "203.0.113.50:4444" }
	w := do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {typed}}, j.fresh(), asNavigation, fromOwner)
	body := w.Body.String()
	for _, want := range []string{`id="host-join-card"`, `id="host-join-ip">192.0.2.1<`, `id="host-join-you">203.0.113.50<`,
		"muster-host-join/1.2.3 (linux/amd64)", `value="laptop"`,
		`action="` + accountHostsApprove + `"`, "data-step-up-form", "window.musterStepUpForms"} {
		if !says(body, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	// 🔴 WHAT APPROVING GRANTS, PINNED WHOLE (literals, not the constants): a
	// mirror token is the tunnel AND the operator tools on /mirror/mcp, and
	// the card must say so, and say to approve only your own code.
	const grant = "Approving lets that machine act as you on muster. Its terminal windows show here as yours, and anyone signed in here can type into them when typing is on. " +
		"Its sessions can use muster's tools as you: answer your questions, approve your agents' connector requests, send plugin replies, start and stop agents, and restart your chief."
	const warning = "Approve only a code you started yourself with `muster host join`, on a machine you control, that shows this same code. If you did not start it, deny it."
	if !strings.Contains(body, `id="host-join-grant">`+html.EscapeString(grant)+`<`) {
		t.Errorf("the card does not state the grant whole: want %q", grant)
	}
	if !strings.Contains(body, `id="host-join-warning">`+html.EscapeString(warning)+`<`) {
		t.Errorf("the card does not state the warning whole: want %q", warning)
	}
	if w.Code != http.StatusOK {
		t.Fatalf("lookup: %d", w.Code)
	}
	if w := j.approve(typed, "Not A Host!", j.fresh()); w.Code != http.StatusBadRequest || !says(w.Body.String(), HostJoinBadName) {
		t.Fatalf("a bad name: %d", w.Code)
	}
	if w := j.approve(typed, "build-box", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d %s", w.Code, w.Body)
	}
	if got := j.wait(t, a.Binding); got.Host != "build-box" || got.Token == "" {
		t.Fatalf("the machine read %+v; want build-box's token", got)
	}
	rows := j.aud.audits()
	if len(rows) != 1 || rows[0].action != "host.join.approve" || rows[0].object != "mirror_token:1" || rows[0].by.UserID != authz.OperatorUserID ||
		rows[0].by.Via != authz.ViaSession || rows[0].detail["host"] != "build-box" || rows[0].detail["proposed_host"] != "laptop" ||
		rows[0].detail["ip"] != "192.0.2.1" || rows[0].detail["code_fingerprint"] != hostjoin.Fingerprint(a.Code) {
		t.Fatalf("audit rows %+v", rows)
	}
	for _, r := range rows {
		for _, v := range r.detail {
			if s, ok := v.(string); ok && (strings.Contains(s, a.Code) || strings.Contains(s, "mmt_")) {
				t.Fatalf("the audit row carries the code or the token: %+v", r)
			}
		}
	}
	page := do(j.h, http.MethodGet, AccountHostsPath, nil, j.fresh(), asNavigation)
	if page.Code != http.StatusOK || strings.Contains(page.Body.String(), "mmt_") || !strings.Contains(page.Body.String(), `id="host-join-add"`) {
		t.Fatalf("Account → Hosts: %d (or it shows a token):\n%.600s", page.Code, page.Body.String())
	}

	// Deny.
	d := j.start(t, "stranger")
	if w := do(j.h, http.MethodPost, accountHostsDenyPath, url.Values{"code": {d.Code}}, j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("deny: %d", w.Code)
	}
	if got := j.wait(t, d.Binding); got.State != string(hostjoin.StateDenied) || got.Token != "" {
		t.Fatalf("the denied machine read %+v", got)
	}
	if rows := j.aud.audits(); len(rows) != 2 || rows[1].action != "host.join.deny" {
		t.Fatalf("audit rows after the denial: %+v", rows)
	}

	// Cancel: the machine gave up; its code shows nothing.
	c := j.start(t, "gone")
	if w := j.jsonPost(HostJoinCancelPath, "", map[string]string{"binding": c.Binding}); w.Code != http.StatusOK {
		t.Fatalf("cancel: %d", w.Code)
	}
	if w := do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {c.Code}}, j.fresh()); w.Code != http.StatusConflict {
		t.Fatalf("a cancelled code's card: %d; want 409", w.Code)
	}
	if n := len(j.toks.mints()); n != 1 {
		t.Fatalf("%d mints; want 1", n)
	}
}

// TestHostJoinIsRateLimited: starting attempts is throttled per address; a
// wait with a binding naming nothing is counted per address; an owner typing
// codes that name nothing is throttled per owner.
func TestHostJoinIsRateLimited(t *testing.T) {
	j := newJoinRig(t)
	// Each start cancelled, so the per-address cap on LIVE attempts never
	// binds: the per-minute start limit is what refuses the eleventh.
	for i := 0; i < hostJoinStartLimit; i++ {
		w := j.jsonPost(HostJoinStartPath, "198.51.100.9:1000", map[string]string{"host": "h"})
		var st joinStart
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &st) != nil {
			t.Fatalf("start %d: %d", i, w.Code)
		}
		if c := j.jsonPost(HostJoinCancelPath, "198.51.100.9:1000", map[string]string{"binding": st.Binding}); c.Code != http.StatusOK {
			t.Fatalf("cancel %d: %d", i, c.Code)
		}
	}
	if w := j.jsonPost(HostJoinStartPath, "198.51.100.9:1000", nil); w.Code != http.StatusTooManyRequests || says(w.Body.String(), HostJoinAddrFull) {
		t.Fatalf("start past the limit: %d %s; want the per-minute 429", w.Code, w.Body)
	}
	if w := j.jsonPost(HostJoinStartPath, "198.51.100.10:1000", nil); w.Code != http.StatusOK {
		t.Fatalf("CONTROL: another address's start: %d", w.Code)
	}
	invented := hostjoin.BindingPrefix + strings.Repeat("B", 43)
	for i := 0; i < hostJoinMissLimit; i++ {
		if w := j.jsonPost(HostJoinWaitPath, "198.51.100.11:1000", map[string]string{"binding": invented}); w.Code != http.StatusOK {
			t.Fatalf("wait %d: %d", i, w.Code)
		}
	}
	if w := j.jsonPost(HostJoinWaitPath, "198.51.100.11:1000", map[string]string{"binding": invented}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("an invented binding past the limit: %d; want 429", w.Code)
	}
	for i := 0; i < hostJoinMissLimit; i++ {
		if w := do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {"AAAA-AAAA-AAAA"}}, j.fresh()); w.Code != http.StatusConflict {
			t.Fatalf("typed miss %d: %d", i, w.Code)
		}
	}
	if w := do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {"AAAA-AAAA-AAAA"}}, j.fresh()); w.Code != http.StatusTooManyRequests {
		t.Fatalf("typed misses past the limit: %d; want 429", w.Code)
	}
}

// TestAStaleApprovalKeepsItsCardForAPastedCode: a stale sign-in's approval is
// answered with the page (the step-up's plain-form path), and the card it came
// from is drawn again — for a code pasted with a trailing line break too,
// which every other handler trims.
func TestAStaleApprovalKeepsItsCardForAPastedCode(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	w := j.approve(a.Code+"\r\n", "laptop", passwordCookie(j.s, time.Now().Add(-stepup.Window()-time.Minute)), asNavigation)
	if w.Code != http.StatusForbidden || !says(w.Body.String(), HostJoinStepUp) {
		t.Fatalf("a stale approval: %d %.300s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `id="host-join-card"`) || !strings.Contains(w.Body.String(), `value="`+a.Code+`"`) {
		t.Fatalf("the refused approval lost its card:\n%.900s", w.Body)
	}
	if n := len(j.toks.mints()); n != 0 {
		t.Fatalf("a stale approval minted %d", n)
	}
}

// TestASecondKeyUnderATakenNameIsRefused: a newer connection for the same
// (owner, host) replaces the live one, so approving a name the owner already
// has a live key for would disconnect that machine. It is refused with the
// card kept and nothing minted; another name, or a revoked old key, goes
// through.
func TestASecondKeyUnderATakenNameIsRefused(t *testing.T) {
	j := newJoinRig(t)
	first := j.start(t, "laptop")
	if w := j.approve(first.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("first approval: %d", w.Code)
	}
	second := j.start(t, "laptop")
	w := j.approve(second.Code, "laptop", j.fresh(), asNavigation)
	if w.Code != http.StatusConflict || !says(w.Body.String(), HostJoinNameTaken("laptop", 1)) || !strings.Contains(w.Body.String(), `id="host-join-card"`) {
		t.Fatalf("a second key for laptop: %d %.600s", w.Code, w.Body)
	}
	if n := len(j.toks.mints()); n != 1 {
		t.Fatalf("%d mints; want only the first", n)
	}
	if w := j.approve(second.Code, "laptop-2", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("CONTROL: another name: %d %s", w.Code, w.Body)
	}
	if _, err := j.toks.RevokeToken(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	third := j.start(t, "laptop")
	if w := j.approve(third.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("CONTROL: the name after its key was revoked: %d %s", w.Code, w.Body)
	}
}

// TestAnApprovedTokenTheMachineDropsIsRevoked: the machine gives up after the
// approval (Ctrl-C: cancel); the minted token is revoked, as the approver, not
// left live and unused.
func TestAnApprovedTokenTheMachineDropsIsRevoked(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	if w := j.approve(a.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d", w.Code)
	}
	if w := j.jsonPost(HostJoinCancelPath, "", map[string]string{"binding": a.Binding}); w.Code != http.StatusOK {
		t.Fatalf("cancel: %d", w.Code)
	}
	m := j.toks.mints()
	if len(m) != 1 || !m[0].revoked || m[0].revokedBy.UserID != authz.OperatorUserID {
		t.Fatalf("mints %+v; want the uncollected token revoked as its approver", m)
	}
}

// TestOneAddressCannotHoldTheJoinStore: one address saturates its own cap of
// live attempts (429, saying so) and another address still starts one.
func TestOneAddressCannotHoldTheJoinStore(t *testing.T) {
	j := newJoinRig(t)
	for i := 0; i < hostjoin.MaxLivePerAddr; i++ {
		if w := j.jsonPost(HostJoinStartPath, "198.51.100.20:1", nil); w.Code != http.StatusOK {
			t.Fatalf("start %d: %d", i, w.Code)
		}
	}
	if w := j.jsonPost(HostJoinStartPath, "198.51.100.20:1", nil); w.Code != http.StatusTooManyRequests || !says(w.Body.String(), HostJoinAddrFull) {
		t.Fatalf("one address past its cap: %d %s", w.Code, w.Body)
	}
	if w := j.jsonPost(HostJoinStartPath, "198.51.100.21:1", nil); w.Code != http.StatusOK {
		t.Fatalf("another address: %d %s", w.Code, w.Body)
	}
}

// TestTheGlobalStartCapHolds: across distinct addresses, starts past
// hostJoinStartGlobal a minute are refused.
func TestTheGlobalStartCapHolds(t *testing.T) {
	j := newJoinRig(t)
	for i := 0; i < hostJoinStartGlobal; i++ {
		if w := j.jsonPost(HostJoinStartPath, fmt.Sprintf("198.18.%d.%d:1", i/200, i%200+1), nil); w.Code != http.StatusOK {
			t.Fatalf("start %d: %d %s", i, w.Code, w.Body)
		}
	}
	if w := j.jsonPost(HostJoinStartPath, "198.19.0.1:1", nil); w.Code != http.StatusTooManyRequests {
		t.Fatalf("a fresh address past the global cap: %d; want 429", w.Code)
	}
}

// TestCancelIsThrottledForUnknownBindings: cancels naming no attempt are
// counted per address; a machine's cancel of its own live attempt is not.
func TestCancelIsThrottledForUnknownBindings(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	invented := hostjoin.BindingPrefix + strings.Repeat("C", 43)
	for i := 0; i < hostJoinMissLimit; i++ {
		if w := j.jsonPost(HostJoinCancelPath, "", map[string]string{"binding": invented}); w.Code != http.StatusOK {
			t.Fatalf("cancel %d: %d", i, w.Code)
		}
	}
	if w := j.jsonPost(HostJoinCancelPath, "", map[string]string{"binding": invented}); w.Code != http.StatusTooManyRequests {
		t.Fatalf("an invented cancel past the limit: %d; want 429", w.Code)
	}
	if w := j.jsonPost(HostJoinCancelPath, "", map[string]string{"binding": a.Binding}); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "cancelled") {
		t.Fatalf("CONTROL: the machine's own cancel: %d %s", w.Code, w.Body)
	}
}

// brokenJoinWriter is a response whose body cannot be written: the waiting
// machine's connection broke as the token was handed over.
type brokenJoinWriter struct{ h http.Header }

func (f *brokenJoinWriter) Header() http.Header       { return f.h }
func (f *brokenJoinWriter) WriteHeader(int)           {}
func (f *brokenJoinWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }

// TestAnUndeliveredTokenIsRevoked: the approved token's hand-over fails to
// write, so the token waits for the machine's next wait; nobody comes, and at
// the attempt's end it is revoked, as its approver.
func TestAnUndeliveredTokenIsRevoked(t *testing.T) {
	j := newJoinRig(t)
	var mu sync.Mutex
	now := time.Now()
	j.s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	a := j.start(t, "laptop")
	if w := j.approve(a.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, HostJoinWaitPath, strings.NewReader(`{"binding":"`+a.Binding+`"}`))
	j.s.handleHostJoinWait(&brokenJoinWriter{h: http.Header{}}, r)
	if m := j.toks.mints(); len(m) != 1 || m[0].revoked {
		t.Fatalf("CONTROL: mints %+v; want the token kept for the machine's next wait", m)
	}
	mu.Lock()
	now = now.Add(hostjoin.TTL + hostjoin.CollectGrace)
	mu.Unlock()
	j.s.hostJoins().Sweep()
	m := j.toks.mints()
	if len(m) != 1 || !m[0].revoked || m[0].revokedBy.UserID != authz.OperatorUserID {
		t.Fatalf("mints %+v; want the undelivered token revoked as its approver", m)
	}
}

// TestAnUndeliveredTokenGoesToTheNextWait: the hand-over fails to write; the
// machine's next wait collects the same token, which then outlives the
// attempt's end.
func TestAnUndeliveredTokenGoesToTheNextWait(t *testing.T) {
	j := newJoinRig(t)
	var mu sync.Mutex
	now := time.Now()
	j.s.now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	a := j.start(t, "laptop")
	if w := j.approve(a.Code, "laptop", j.fresh()); w.Code != http.StatusOK {
		t.Fatalf("approve: %d", w.Code)
	}
	r := httptest.NewRequest(http.MethodPost, HostJoinWaitPath, strings.NewReader(`{"binding":"`+a.Binding+`"}`))
	j.s.handleHostJoinWait(&brokenJoinWriter{h: http.Header{}}, r)
	got := j.wait(t, a.Binding)
	m := j.toks.mints()
	if got.State != string(hostjoin.StateApproved) || len(m) != 1 || got.Token == "" {
		t.Fatalf("the next wait: %+v (mints %+v); want the token", got, m)
	}
	mu.Lock()
	now = now.Add(hostjoin.TTL + hostjoin.CollectGrace)
	mu.Unlock()
	j.s.hostJoins().Sweep()
	if m := j.toks.mints(); m[0].revoked {
		t.Fatal("a token its machine collected was revoked")
	}
}

// TestApproveAndDenyRefuseANullOrigin: the route's own same-origin check
// (requireOperatorWrite) refuses `Origin: null` even with Sec-Fetch-Site:
// same-origin, which the central check lets through: neither the approval
// nor the denial acts.
func TestApproveAndDenyRefuseANullOrigin(t *testing.T) {
	j := newJoinRig(t)
	a := j.start(t, "laptop")
	null := func(r *http.Request) { r.Header.Set("Origin", "null"); r.Header.Set("Sec-Fetch-Site", "same-origin") }
	if w := j.approve(a.Code, "laptop", j.fresh(), null); w.Code != http.StatusForbidden {
		t.Fatalf("approve with Origin null: %d", w.Code)
	}
	if w := do(j.h, http.MethodPost, accountHostsDenyPath, url.Values{"code": {a.Code}}, j.fresh(), null); w.Code != http.StatusForbidden {
		t.Fatalf("deny with Origin null: %d", w.Code)
	}
	if n := len(j.toks.mints()); n != 0 {
		t.Fatalf("a null-origin approval minted %d", n)
	}
	if got := j.wait(t, a.Binding); got.State != string(hostjoin.StatePending) {
		t.Fatalf("after the null-origin writes the machine reads %+v; want pending", got)
	}
}

// TestTheApproveAddressIsOneThePersonCanOpen: the machine is told to approve
// at MUSTER_PUBLIC_URL, except when that is the hub's own loopback (a fresh
// install's http://localhost:<port>) and the machine reached muster by
// another name — then that name.
func TestTheApproveAddressIsOneThePersonCanOpen(t *testing.T) {
	for _, c := range []struct{ public, host, want string }{
		{"https://muster.example.com", "hub.example.net:8105", "https://muster.example.com"},
		{"http://localhost:8105", "hub.example-tailnet.ts.net", "http://hub.example-tailnet.ts.net"},
		{"http://localhost:8105", "localhost:8105", "http://localhost:8105"},
		{"", "hub.example:8105", "http://hub.example:8105"},
	} {
		s := New(nil, AuthConfig{UIPassword: testUIPassword, PublicURL: c.public}, log.New(io.Discard, "", 0))
		r := httptest.NewRequest(http.MethodPost, HostJoinStartPath, nil)
		r.Host = c.host
		if got := s.hostJoinApproveBase(r); got != c.want {
			t.Errorf("public %q, host %q: %q; want %q", c.public, c.host, got, c.want)
		}
	}
}

// TestHostJoinIsOffWithoutTheMirror: with no mirror token store the machine
// is told 404, which `muster host join` reads as "this hub cannot".
func TestHostJoinIsOffWithoutTheMirror(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Users: stubUsers{}})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, HostJoinStartPath, strings.NewReader(`{"host":"x"}`)))
	if w.Code != http.StatusNotFound {
		t.Fatalf("start with no mirror: %d; want 404", w.Code)
	}
}
