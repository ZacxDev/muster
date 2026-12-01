package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
)

// The device tier's confinement, over the principal walk's fakes: an mdv_
// credential opens /api/device/* and nothing else, nothing else opens
// /api/device/*, and a device cannot mint a pairing code (the design's server
// change 27, and "a token cannot mint a token").

// deviceRoutes is the device tier as routes.golden spells it.
func deviceRoutes() map[string]bool {
	out := map[string]bool{}
	for _, r := range routeVias[authz.ViaDevice] {
		out[r] = true
	}
	return out
}

// TestADeviceCredentialIsRefusedOutsideTheDeviceTier drives EVERY route in
// routes.golden outside the device tier with a valid device credential, on a
// server whose hook tier is UNARMED. Session routes are driven with a valid
// session cookie, so only admit's shape check (refuseDeviceTokenElsewhere)
// stands between the credential and the handler. Hook-tier routes are refused
// either by that check or by the hook tier itself, which fails closed unarmed
// (an armed server's 401). None may reach a handler.
//
// The positive controls: the same credential on the device tier reaches its
// handlers as the device's owner, and the shape refusal (DeviceTokenElsewhere)
// answered at least every session route, and every hook-tier route was refused
// by one of those two — so the zero above is the checks working, not every
// request failing for another reason.
func TestADeviceCredentialIsRefusedOutsideTheDeviceTier(t *testing.T) {
	s, h, seen := newPrincipalTestServerWith(t, AuthConfig{UIPassword: pPassword})
	tier := deviceRoutes()
	session := map[string]bool{}
	for _, r := range routeVias[authz.ViaSession] {
		session[r] = true
	}
	hookish := map[string]bool{}
	for _, r := range routeVias[authz.ViaHook] {
		hookish[r] = true
	}
	shapeRefused, driven, unarmed, unarmedHook, hookRefused := 0, 0, 0, 0, 0
	for _, pattern := range readGolden(t) {
		if tier[pattern] {
			continue
		}
		method, path := concretePath(pattern)
		t.Run(pattern, func(t *testing.T) {
			*seen = nil
			req := httptest.NewRequest(method, path, strings.NewReader(""))
			req.Header.Set("Authorization", "Bearer "+pDeviceToken)
			if session[pattern] {
				req.Header.Set("Cookie", sessionCookieFor(s))
				req.Header.Set("Origin", "http://"+req.Host)
			}
			rec := httptest.NewRecorder()
			aborted := func() (aborted bool) {
				defer func() {
					if r := recover(); r != nil {
						aborted = r == errProbeAbort //nolint:errorlint // identity of the sentinel
					}
				}()
				h.ServeHTTP(rec, req)
				return false
			}()
			driven++
			if aborted || len(*seen) != 0 {
				t.Fatalf("a device credential reached the handler of %s as %v", pattern, *seen)
			}
			if strings.Contains(rec.Body.String(), DeviceTokenElsewhere) {
				if rec.Code != http.StatusUnauthorized {
					t.Fatalf("the shape refusal answered %d; want 401", rec.Code)
				}
				shapeRefused++
			} else if hookish[pattern] && rec.Code == http.StatusUnauthorized {
				// The unarmed hook tier fails closed (a 401, whichever of its
				// wrappers answered) before admit is reached.
				hookRefused++
			} else if rec.Code == http.StatusServiceUnavailable && strings.Contains(rec.Body.String(), `"`+HookUnarmedField+`":true`) {
				// The fail-closed hook routes (requireArmedHookToken) refuse an
				// unarmed server before any credential is looked at, and so does
				// the service tier (requireServiceToken: POST/GET /api/jobs).
				unarmed++
				if hookish[pattern] {
					unarmedHook++
				}
			} else if session[pattern] || hookish[pattern] {
				t.Fatalf("%s was refused (%d %s) by something other than the device shape check — on an unarmed "+
					"hook tier or with a valid session, that check is the only wall", pattern, rec.Code, truncate(rec.Body.String(), 160))
			}
		})
	}
	// Only an unarmed HOOK route is excused from the session-and-hook floor (the
	// nine requireArmedHookToken routes; the seventh was GET /api/doctor, the eighth POST /api/agents, the ninth GET /api/pr-sessions);
	// an unarmed service route was never in it, and at most the service tier's own routes may answer that way.
	// The built-in officer store's admin API (officer_admin.go) is behind
	// requireArmedHookToken too, every route of it, and so is the plugin
	// binding's admin door (PUT /api/plugins/{id}/deliver-to): both counted below.
	armedHook := 9
	for _, r := range routeVias[authz.ViaHook] {
		// `muster agent rm` (agent_rm.go) is the armed hook tier too.
		if strings.Contains(r, " /api/officers/") || strings.HasSuffix(r, "/deliver-to") || r == "DELETE /api/agents/{name}" {
			armedHook++
		}
	}
	if want := len(routeVias[authz.ViaSession]) + len(routeVias[authz.ViaHook]) - unarmedHook - hookRefused; shapeRefused < want || driven < 200 ||
		hookRefused == 0 ||
		unarmedHook > armedHook || unarmed-unarmedHook > len(routeVias[authz.ViaService]) {
		t.Fatalf("CONTROL: the shape refusal answered %d of %d routes; want at least the %d session and hook routes "+
			"(unarmed: %d hook, %d other; at most %d and %d)",
			shapeRefused, driven, want, unarmedHook, unarmed-unarmedHook, armedHook, len(routeVias[authz.ViaService]))
	}
	// Positive control: the device tier admits it, as user 1 through ViaDevice.
	for pattern := range tier {
		method, path := concretePath(pattern)
		*seen = nil
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+pDeviceToken)
		if aborted, code := serve(t, h, req); !aborted || len(*seen) != 1 || (*seen)[0].Via != authz.ViaDevice {
			t.Fatalf("CONTROL: %s with the device credential: aborted=%v status %d saw %v", pattern, aborted, code, *seen)
		}
	}
}

// TestTheDeviceTierRefusesEveryOtherCredential: a session cookie, the shared
// hook and service tokens, a personal token, a plugin token and a mirror token
// each reach no device-tier handler — in password mode and on gotrue mode's
// browser listener, where the device tier is served.
func TestTheDeviceTierRefusesEveryOtherCredential(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	others := []authz.Via{authz.ViaSession, authz.ViaHook, authz.ViaService, authz.ViaToken, authz.ViaPlugin,
		authz.ViaMirrorHost, authz.ViaRunner, authz.ViaAgent}
	// 🔴 EACH ROUTE IS DRIVEN FROM ITS OWN CLIENT ADDRESS. Every request here is
	// a refusal, and refusals are charged to their address
	// (deviceRefusalsPerAddr): one shared address answers 429, not 401, once
	// routes × credentials × listeners passes that budget — which the tier's
	// ninth route did. A per-route address keeps the walk a check of the
	// refusal, however many routes the tier grows to.
	if per := len(others) * 2; per > deviceRefusalsPerAddr {
		t.Fatalf("one route's walk is %d refusals, over the %d an address may make", per, deviceRefusalsPerAddr)
	}
	n := 0
	for pattern := range deviceRoutes() {
		n++
		addr := fmt.Sprintf("198.51.100.%d:40000", n)
		method, path := concretePath(pattern)
		for _, via := range others {
			for _, edge := range []bool{false, true} {
				*seen = nil
				req := httptest.NewRequest(method, path, nil)
				req.RemoteAddr = addr
				credential(s, req, via)
				hh := h
				if edge {
					hh = BrowserListener(h)
				}
				aborted, code := serve(t, hh, req)
				if aborted || len(*seen) != 0 {
					t.Fatalf("%s with a %s credential (browser listener %v) reached the handler as %v", pattern, via, edge, *seen)
				}
				if code != http.StatusUnauthorized {
					t.Fatalf("%s with a %s credential: %d; want 401", pattern, via, code)
				}
			}
		}
	}
}

// TestADeviceCannotMintAPairingCode: a device credential cannot ask for a
// pairing code — alone it is not a session, and beside a valid session cookie
// the request carries a device credential and is refused by its shape — so a
// device credential cannot lead to another. The control is the session alone,
// which is admitted.
func TestADeviceCannotMintAPairingCode(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	method, path := "POST", accountDevicesPairPath
	*seen = nil
	alone := httptest.NewRequest(method, path, nil)
	alone.Header.Set("Authorization", "Bearer "+pDeviceToken)
	alone.Header.Set("Origin", "http://"+alone.Host)
	if aborted, code := serve(t, h, alone); aborted || len(*seen) != 0 {
		t.Fatalf("a device credential alone minted a pairing code (status %d, principal %v)", code, *seen)
	}
	*seen = nil
	both := httptest.NewRequest(method, path, nil)
	credential(s, both, authz.ViaSession)
	both.Header.Set("Authorization", "Bearer "+pDeviceToken)
	if aborted, code := serve(t, h, both); aborted || len(*seen) != 0 || code != http.StatusUnauthorized {
		t.Fatalf("a device credential beside a session minted a pairing code (status %d, principal %v)", code, *seen)
	}
	*seen = nil
	ctl := httptest.NewRequest(method, path, nil)
	credential(s, ctl, authz.ViaSession)
	if aborted, _ := serve(t, h, ctl); !aborted || len(*seen) != 1 || (*seen)[0].Via != authz.ViaSession {
		t.Fatalf("CONTROL: the session alone was not admitted to %s (saw %v)", path, *seen)
	}
}

// codeStore is a devices.Store that mints codes and records the sign-in time
// each was asked for with. Nothing else is reached by these tests.
type codeStore struct {
	devices.Store
	mu      sync.Mutex
	signins []time.Time
}

func (c *codeStore) CreatePairingCode(_ context.Context, signin time.Time) (string, time.Time, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.signins = append(c.signins, signin)
	return "mdp_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", time.Now().Add(devices.PairingCodeTTL), nil
}

// TestOnlyAFreshSignInMayPair: POST /account/devices/pair needs a sign-in
// within the step-up window (devicePairGate, stepup_gate.go) — it used to take
// any valid session however old, which let a stolen cookie pair a phone whose
// credential outlives it. Sessions signed in two and twenty minutes ago (inside
// the default 30) each get a code, recorded with THAT session's sign-in time —
// the device's paired_signin_at, the input to every later revocation check.
// Sessions two hours and 29 days old (the cookie lives 30 days) are refused 403
// with the step-up header, and the store is never asked.
func TestOnlyAFreshSignInMayPair(t *testing.T) {
	store := &codeStore{}
	s := New(nil, AuthConfig{UIPassword: pPassword}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Devices: store})
	h := s.Handler()
	post := func(age time.Duration) (*httptest.ResponseRecorder, time.Time) {
		signedIn := time.Now().Add(-age).Truncate(time.Second)
		req := httptest.NewRequest("POST", accountDevicesPairPath, nil)
		req.Header.Set("Cookie", sessionCookieName+"="+auth.SignSession(s.auth.uiSessionSecret(), signedIn, sessionTTL))
		req.Header.Set("Origin", "http://"+req.Host)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec, signedIn
	}
	for i, age := range []time.Duration{2 * time.Minute, 20 * time.Minute} {
		rec, signedIn := post(age)
		var out struct {
			Code      string `json:"code"`
			ExpiresIn int    `json:"expires_in"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil || !devices.CodeShapeOK(out.Code) || out.ExpiresIn != 60 {
			t.Fatalf("a sign-in %v old: %d %s; want 200 and a code", age, rec.Code, rec.Body.String())
		}
		if rec.Header().Get("Cache-Control") != "no-store" {
			t.Error("the pairing code response is cacheable")
		}
		if len(store.signins) != i+1 || !store.signins[i].Equal(signedIn) {
			t.Fatalf("a sign-in %v old: the code was minted with sign-ins %v; want the session's %v last", age, store.signins, signedIn)
		}
	}
	for _, age := range []time.Duration{2 * time.Hour, 29 * 24 * time.Hour} {
		rec, _ := post(age)
		if rec.Code != http.StatusForbidden || rec.Header().Get("X-Muster-Step-Up") == "" || !strings.Contains(rec.Body.String(), DevicePairStepUp) {
			t.Errorf("a sign-in %v old: %d %s; want 403 %q with X-Muster-Step-Up", age, rec.Code, rec.Body.String(), DevicePairStepUp)
		}
	}
	if len(store.signins) != 2 {
		t.Fatalf("a stale session reached the store: %v", store.signins)
	}
}

// TestPairingStillNeedsAValidBrowserSession: requireSession is the first wall
// (the recent-sign-in gate is behind it). No credential, an expired session cookie,
// a cookie signed by another server, a personal mst_ token and the shared hook
// token (as X-Muster-Token and as a bearer) are each refused by requireSession
// itself ("not signed in", not the handler's reauth_required), and the store is
// never asked. The control is a valid session signed in a minute ago, admitted.
func TestPairingStillNeedsAValidBrowserSession(t *testing.T) {
	store := &codeStore{}
	s := New(nil, AuthConfig{UIPassword: pPassword, HookToken: pHookToken, ServiceToken: pServiceToken}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Devices: store})
	h := s.Handler()
	secret := s.auth.uiSessionSecret()
	cookie := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Cookie", sessionCookieName+"="+v) }
	}
	header := func(k, v string) func(*http.Request) { return func(r *http.Request) { r.Header.Set(k, v) } }
	post := func(set func(*http.Request)) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", accountDevicesPairPath, nil)
		req.Header.Set("Origin", "http://"+req.Host)
		set(req)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	other := []byte("another server's session secret")
	for name, set := range map[string]func(*http.Request){
		"no credential":           func(*http.Request) {},
		"an expired session":      cookie(auth.SignSession(secret, time.Now().Add(-2*time.Hour), time.Hour)),
		"another server's cookie": cookie(auth.SignSession(other, time.Now().Add(-time.Minute), sessionTTL)),
		"a personal mst_ token":   header("Authorization", "Bearer "+pAPIToken),
		"the hook token (header)": header("X-Muster-Token", pHookToken),
		"the hook token (bearer)": header("Authorization", "Bearer "+pHookToken),
		"the service token":       header("Authorization", "Bearer "+pServiceToken),
	} {
		rec := post(set)
		var body struct {
			Error string `json:"error"`
		}
		if rec.Code != http.StatusUnauthorized || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Error != "not signed in" {
			t.Errorf("%s: %d %s; want 401 not signed in (requireSession's refusal)", name, rec.Code, rec.Body.String())
		}
	}
	if len(store.signins) != 0 {
		t.Fatalf("the store was asked for a code without a valid session: %v", store.signins)
	}
	if rec := post(cookie(auth.SignSession(secret, time.Now().Add(-time.Minute), sessionTTL))); rec.Code != http.StatusOK {
		t.Fatalf("CONTROL: a valid session signed in a minute ago: %d %s", rec.Code, rec.Body.String())
	}
}

// TestPairingWithNoRecordedSignInTimeAsksForASignIn: a session the wrapper
// admitted without a sign-in time (a GoTrue token with no amr) gets
// reauth_required and never reaches the store, so no phone is paired with a
// paired_signin_at that Sign out everywhere could not compare.
func TestPairingWithNoRecordedSignInTimeAsksForASignIn(t *testing.T) {
	store := &codeStore{}
	s := New(nil, AuthConfig{UIPassword: pPassword}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Devices: store})
	rec := httptest.NewRecorder()
	s.handleDevicePairCode(rec, httptest.NewRequest("POST", accountDevicesPairPath, nil))
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), PasskeyReauthRequired) {
		t.Fatalf("no sign-in time: %d %s; want 401 %s", rec.Code, rec.Body.String(), PasskeyReauthRequired)
	}
	if len(store.signins) != 0 {
		t.Fatalf("the store was asked for a code with no sign-in time: %v", store.signins)
	}
}
