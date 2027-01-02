package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/stepup"
	"github.com/ZacxDev/muster/internal/ui"
)

// PAIRED DEVICES: the native Android app's server side, Phase 1
// (docs/design/android.md, "The device credential" and "Server changes").
//
// THREE DOORS, AND WHICH CREDENTIAL OPENS WHICH IS THE DESIGN:
//
//   - The SESSION tier (a signed-in browser, same-origin writes):
//     POST /account/devices/pair mints a one-time pairing code for a signed-in
//     browser session whose sign-in is FRESH (stepup.Fresh: a password or
//     passkey within stepup.Window(), requireFreshSignIn). It used to take any
//     valid session however old its sign-in; that let a stolen session cookie
//     pair a phone whose credential outlives the session, so it is a step-up
//     action now. The session's sign-in time is stored with the code, so Sign
//     out everywhere and the session cutoff still reach the phone it pairs.
//     POST /account/devices/{id}/remove and the Account → Devices section.
//   - The PUBLIC pairing route, POST /api/device/pair: the app redeems the code
//     for the device credential. The code is the authority, so no credential
//     is asked for; it is throttled per client address.
//   - The DEVICE tier, /api/device/*: a DEVICE credential (mdv_…) through
//     requireDeviceToken and nothing else. It acts as the device's owner
//     (authz.ViaDevice). 🔴 THE SHARED HOOK AND SERVICE TOKENS, A PERSONAL
//     TOKEN, A PLUGIN TOKEN AND A SESSION COOKIE ARE ALL REFUSED HERE, and it
//     is served on the browser listener in gotrue mode (the phone reaches
//     muster through the public edge) without opening that listener to the
//     shared tokens: requireDeviceToken never compares one.
//
// 🔴 AND THE CONVERSE: AN mdv_ CREDENTIAL IS REFUSED ON EVERY OTHER ROUTE.
// admit refuses a request carrying a device-shaped credential unless the
// wrapper that admitted it is the device door (refuseDeviceTokenElsewhere,
// TestADeviceCredentialIsRefusedOutsideTheDeviceTier). A device cannot ask for
// a pairing code — that route is the session tier — so a device credential
// cannot mint another.
//
// 🔴 REVOCATION IS READ ON EVERY REQUEST (devices.PGStore.Authenticate):
// removing the device, disabling the account, the session cutoff, and Sign out
// everywhere (gotrue mode; the design's recommendation) each refuse the
// credential on its next request.

const (
	accountDevicesPairPath = "/account/devices/pair"
	deviceAPIPrefix        = "/api/device"
	devicePairPath         = deviceAPIPrefix + "/pair"
	deviceConfigPath       = deviceAPIPrefix + "/config"
	devicePushPath         = deviceAPIPrefix + "/push"
	deviceStaleTagsPath    = devicePushPath + "/stale-tags"

	// maxDeviceBody bounds every device-tier JSON body (a pairing request with
	// its step-up key, or a push subscription, is well under 2 KB).
	maxDeviceBody = 8 << 10

	// The device routes' throttles, per window (deviceWindow), each a
	// boundedWindow so a flood of distinct keys cannot grow them without bound.
	// A code and a credential are 256 bits, so they bound database work and
	// outbound requests, not guessing. The address is clientIP: the TCP peer,
	// or the client a trusted proxy names (MUSTER_TRUSTED_PROXIES,
	// docs/configuration.md#client-addresses-behind-a-proxy).
	deviceWindow = time.Minute
	// devicePairPerAddr: pairing attempts per client address.
	devicePairPerAddr = 10
	// deviceRefusalsPerAddr: refused device-tier requests (no, a malformed or
	// an unknown or revoked credential) per client address; past it, 429.
	// deviceRoutePerDevice: requests with a valid credential, per device — the
	// only budget a working phone is charged.
	deviceRefusalsPerAddr = 120
	deviceRoutePerDevice  = 60
	// devicePushPerDevice: PUT /api/device/push registrations that reach the
	// OUTBOUND test push, per device.
	devicePushPerDevice = 5

	// deviceProbeTimeout bounds the test push a registration must pass.
	deviceProbeTimeout = 10 * time.Second
)

// DeviceTokenRefusal is the 401 body for every refused credential on the
// device tier: another kind of credential, a malformed one, an unknown or
// removed device, or a revoked one (disabled owner, cutoff, sign-out) — so a
// refusal says nothing about which.
const DeviceTokenRefusal = "this route takes a paired device credential (" + devices.TokenPrefix + "…)"

// DeviceTokenElsewhere is the 401 body when a device credential is presented on
// any route outside the device tier.
const DeviceTokenElsewhere = "a device credential (" + devices.TokenPrefix + "…) opens " + deviceAPIPrefix + "/* only"

// DevicePairRefusal is the 401 body for a pairing code that cannot be used:
// unknown, used, expired, or minted by a session that has since been ended.
const DevicePairRefusal = "this pairing code cannot be used: pair again from a signed-in session"

// DevicesNotServed is the 503 body when the server has no device store.
const DevicesNotServed = "this server does not serve paired devices (no database)"

func (s *Server) registerDeviceRoutes(mux Mux) {
	// The session tier.
	// 🔴 A FRESH SIGN-IN (stepup_gate.go): the device credential the code
	// pairs outlives the session that asked for it.
	mux.HandleFunc(devicePairGate.route, s.requireOperatorWrite(s.requireFreshSignIn(s.handleDevicePairCode, devicePairGate)))
	mux.HandleFunc("POST /account/devices/{id}/remove", s.requireOperatorWrite(s.handleDeviceRemove))
	// What a phone's summary may say (phone_summary.go). 🔴 THE SESSION TIER, and
	// no device route: a stolen credential cannot turn the names back on.
	mux.HandleFunc("POST /account/devices/{id}/summary", s.requireOperatorWrite(s.handleDeviceSummaryDetail))
	mux.HandleFunc("GET "+accountDevicesLivePath, s.requireSession(s.handleAccountDevicesLive))
	// The public pairing route.
	mux.HandleFunc("POST "+devicePairPath, s.handleDevicePair)
	// The shell's sign-in origins (device_web.go): OPEN, configuration only, read
	// before the first sign-in and so before pairing.
	mux.HandleFunc("GET "+DeviceWebPath, s.handleDeviceWeb)
	// The device tier.
	mux.HandleFunc("DELETE "+deviceAPIPrefix, s.requireDeviceToken(s.handleDeviceUnpair))
	mux.HandleFunc("GET "+deviceConfigPath, s.requireDeviceToken(s.handleDeviceConfig))
	mux.HandleFunc("GET "+deviceStatePath, s.requireDeviceToken(s.handleDeviceState))
	mux.HandleFunc("PUT "+devicePushPath, s.requireDeviceToken(s.handleDevicePushPut))
	mux.HandleFunc("DELETE "+devicePushPath, s.requireDeviceToken(s.handleDevicePushDelete))
	// The stale-notification sweep's device door (push_sweep.go): the SAME
	// handler as the browser's POST /api/push/stale-tags, under the device
	// owner's principal.
	mux.HandleFunc("POST "+deviceStaleTagsPath, s.requireDeviceToken(s.handlePushStaleTags))
	// The signed actions (Phase 2, asks: device_actions.go).
	s.registerDeviceActionRoutes(mux)
	// An officer's draft on its phone decision card, as a draft_media phone
	// draws it (phone_draft_content.go).
	s.registerDeviceDecisionRoutes(mux)
}

// --- the device door ---------------------------------------------------------------

type deviceCtxKey struct{}

func deviceFromContext(ctx context.Context) devices.Device {
	d, _ := ctx.Value(deviceCtxKey{}).(devices.Device)
	return d
}

// requireDeviceToken admits a DEVICE credential and nothing else, acting as the
// device's owner through authz.ViaDevice. See the file header.
//
// ⚠ NO FAILURE LIMITER, AS FOR admitAPIToken: a 256-bit credential cannot be
// guessed, and the shape check refuses junk before any database read.
func (s *Server) requireDeviceToken(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.ext.Devices == nil {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": DevicesNotServed})
			return
		}
		// 🔴 ONLY A REFUSED REQUEST IS CHARGED TO ITS ADDRESS. A request with a
		// VALID credential is charged to its device alone, so junk sent from an
		// address a phone shares (a carrier NAT, an office, the edge's own
		// address on a misconfigured proxy) can exhaust only the address's
		// refusal budget, never lock the phone out
		// (TestTheDeviceRoutesAreThrottled). A malformed credential is refused
		// before any database read; a well-formed unknown one costs one
		// indexed lookup.
		refuse := func() {
			if !s.deviceLimits.addr.take(clientIP(r), s.now(), deviceWindow, deviceRefusalsPerAddr) {
				s.refuseDeviceThrottled(w)
				return
			}
			s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": DeviceTokenRefusal})
		}
		tok := hookTokenFromRequest(r)
		if !devices.ShapeOK(tok) {
			refuse()
			return
		}
		d, err := s.ext.Devices.Authenticate(r.Context(), tok)
		switch {
		case err == nil:
		case errors.Is(err, devices.ErrBadToken), errors.Is(err, devices.ErrUserDisabled),
			errors.Is(err, devices.ErrSessionEnded), errors.Is(err, devices.ErrSignedOut):
			refuse()
			return
		default:
			// The lookup FAILED; nothing was judged. 503 so the app keeps a good
			// credential.
			s.logger.Printf("devices: credential lookup failed: %v", err)
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "could not check the device credential"})
			return
		}
		if !s.deviceLimits.device.take(strconv.FormatInt(d.ID, 10), s.now(), deviceWindow, deviceRoutePerDevice) {
			s.refuseDeviceThrottled(w)
			return
		}
		ctx := context.WithValue(r.Context(), deviceCtxKey{}, d)
		s.admit(w, r.WithContext(ctx), next, s.principalFor(r.Context(), d.OwnerID, authz.ViaDevice))
	}
}

// refuseDeviceTokenElsewhere is admit's half of "mdv_ opens /api/device/* only":
// true (and the request answered) when a request admitted by any door but the
// device door carries a device-shaped credential.
func (s *Server) refuseDeviceTokenElsewhere(w http.ResponseWriter, r *http.Request, via authz.Via) bool {
	if via == authz.ViaDevice || !devices.LooksLike(hookTokenFromRequest(r)) {
		return false
	}
	s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": DeviceTokenElsewhere})
	return true
}

// --- the session tier ----------------------------------------------------------------

// handleDevicePairCode mints a pairing code for the signed-in user. The page
// (in the app's WebView) hands it to the app over the bridge.
func (s *Server) handleDevicePairCode(w http.ResponseWriter, r *http.Request) {
	if s.ext.Devices == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": DevicesNotServed})
		return
	}
	// 🔴 A FRESH SIGN-IN WAS REQUIRED BEFORE THIS RAN (requireFreshSignIn,
	// stepup_gate.go). The sign-in TIME is still needed here: it becomes the
	// device's paired_signin_at, which Authenticate and Redeem compare with
	// Sign out everywhere and the cutoff. (A session with none recorded is
	// stale, so the gate refused it already; this stays as the store's own
	// precondition.)
	signin, ok := stepup.AuthTime(r.Context())
	if !ok {
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": PasskeyReauthRequired,
			"detail": "this session records no sign-in time; sign in again to pair a phone"})
		return
	}
	code, expires, err := s.ext.Devices.CreatePairingCode(r.Context(), signin)
	if err != nil {
		s.logger.Printf("devices: pairing code for user %d: %v", requestOwner(r.Context()), err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the pairing code could not be created"})
		return
	}
	// 🔴 May this code pair a phone that confirms requests (pairing_gate.go)?
	stepUp := s.pairingStepUpAllowed(r)
	if stepUp {
		s.pairingPermits.allow(code, expires)
	}
	w.Header().Set("Cache-Control", "no-store")
	out := map[string]any{
		"code": code, "expires_at": expires.UTC().Format(time.RFC3339),
		"expires_in": int(devices.PairingCodeTTL / time.Second), "stepup_allowed": stepUp,
	}
	if !stepUp {
		out["stepup_note"] = PairStepUpProofNeeded
	}
	s.writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleDeviceRemove(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || s.ext.Devices == nil {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	// The phone first: a removal of one that is not there spends no ticket
	// and tells nobody anything.
	list, err := s.ext.Devices.List(r.Context())
	if err != nil {
		s.logger.Printf("devices: remove %d: %v", id, err)
		http.Error(w, "the device could not be removed", http.StatusInternalServerError)
		return
	}
	i := slices.IndexFunc(list, func(d devices.Device) bool { return d.ID == id })
	if i < 0 {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	if list[i].HasStepUpKey {
		// The account has a step-up phone: marked (migration 0189), so
		// removing it never reopens the first-factor tier.
		if err := s.markStrongFactor(r.Context(), requestOwner(r.Context())); err != nil {
			http.Error(w, "the device could not be removed", http.StatusServiceUnavailable)
			return
		}
	}
	// 🔴 Not with the password alone where the account can prove more
	// (passkey_removal.go).
	if !s.gateCredentialRemoval(w, r, PhoneRemovedTitle) {
		return
	}
	found, err := s.ext.Devices.Remove(r.Context(), id)
	if err != nil {
		s.logger.Printf("devices: remove %d: %v", id, err)
		http.Error(w, "the device could not be removed", http.StatusInternalServerError)
		return
	}
	if !found {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	http.Redirect(w, r, "/account?devices=removed#devices", http.StatusSeeOther)
}

// handleDeviceSummaryDetail is POST /account/devices/{id}/summary
// (detail=summary|numbers): what one phone's summary may say.
func (s *Server) handleDeviceSummaryDetail(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 || s.ext.Devices == nil {
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	found, err := s.ext.Devices.SetSummaryDetail(r.Context(), id, r.PostFormValue("detail"))
	switch {
	case errors.Is(err, devices.ErrInvalid):
		http.Error(w, strings.TrimPrefix(err.Error(), "devices: "), http.StatusBadRequest)
		return
	case err != nil:
		s.logger.Printf("devices: summary detail of %d: %v", id, err)
		http.Error(w, "the setting could not be saved", http.StatusInternalServerError)
		return
	case !found:
		http.Error(w, "no such device", http.StatusNotFound)
		return
	}
	// The phone is told, and redraws with what it may now say.
	s.phoneChanged(requestOwner(r.Context()))
	http.Redirect(w, r, "/account?devices=summary-saved#devices", http.StatusSeeOther)
}

// --- the public pairing route ---------------------------------------------------------

// deviceLimits are the device routes' throttles (see deviceWindow).
type deviceLimits struct {
	pair, addr, device, pushDevice boundedWindow
}

// DeviceThrottled is the 429 body for a throttled device-tier request.
const DeviceThrottled = "too many requests from this device or address; wait a minute"

func (s *Server) refuseDeviceThrottled(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(int(deviceWindow/time.Second)))
	s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": DeviceThrottled})
}

func (s *Server) handleDevicePair(w http.ResponseWriter, r *http.Request) {
	if s.ext.Devices == nil {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": DevicesNotServed})
		return
	}
	// 🔴 THE CODE IS CHECKED FIRST; ONLY A FAILED ATTEMPT IS COUNTED. The count
	// used to be taken before Redeem, so ten junk attempts from an address a
	// phone shares (a proxy, a NAT) refused a VALID code without asking about
	// it. A code is 256 bits: a limit in front of it buys nothing, and the
	// failure count still answers a guesser 429 past devicePairPerAddr
	// (TestAValidPairingCodeIsRedeemedAfterJunkFromItsAddress).
	failed := func(status int, body map[string]any) {
		if !s.deviceLimits.pair.take(clientIP(r), s.now(), deviceWindow, devicePairPerAddr) {
			s.refuseDeviceThrottled(w)
			return
		}
		s.writeJSON(w, status, body)
	}
	var body struct {
		Code           string `json:"code"`
		Name           string `json:"name"`
		AppVersion     string `json:"app_version"`
		StepUpPubkey   string `json:"stepup_pubkey"`
		StepUpKeyType  string `json:"stepup_key_type"`
		StepUpKeyLevel string `json:"stepup_key_level"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxDeviceBody)).Decode(&body); err != nil {
		failed(http.StatusBadRequest, map[string]any{
			"error": `the body is {"code","name","app_version","stepup_pubkey" (base64 SubjectPublicKeyInfo, EC P-256),` +
				`"stepup_key_type","stepup_key_level"}; the three step-up fields are all present or all absent`})
		return
	}
	// 🔴 A STEP-UP KEY ONLY ON A CODE MINTED WITH PERMISSION (pairing_gate.go).
	// Refused before the code is redeemed, so it is not used up.
	// Counted as a failed attempt, as a bad code is: a code this server did
	// not mint with permission may be no code at all.
	if body.StepUpPubkey != "" && !s.pairingPermits.allowed(body.Code) {
		failed(http.StatusForbidden, map[string]any{"error": PairStepUpProofNeeded, "code": "stepup_proof_required"})
		return
	}
	tok, d, err := s.ext.Devices.Redeem(r.Context(), body.Code, devices.PairIn{
		Name: body.Name, AppVersion: body.AppVersion, StepUpKey: body.StepUpPubkey,
		KeyType: body.StepUpKeyType, KeyLevel: body.StepUpKeyLevel, AllowPINKeys: s.ext.AllowPINKeys})
	switch {
	case err == nil:
	case errors.Is(err, devices.ErrKeyNotAllowed):
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": strings.TrimPrefix(err.Error(), "devices: ")})
		return
	case errors.Is(err, devices.ErrInvalid):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": strings.TrimPrefix(err.Error(), "devices: ")})
		return
	case errors.Is(err, devices.ErrTooMany):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": strings.TrimPrefix(err.Error(), "devices: ")})
		return
	case errors.Is(err, devices.ErrBadCode), errors.Is(err, devices.ErrUserDisabled),
		errors.Is(err, devices.ErrSessionEnded), errors.Is(err, devices.ErrSignedOut):
		failed(http.StatusUnauthorized, map[string]any{"error": DevicePairRefusal})
		return
	default:
		s.logger.Printf("devices: pair: %v", err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the device could not be paired"})
		return
	}
	// The permission is NOT dropped here: it expires with the code, and a
	// spent code is then refused by Redeem itself (401), as any spent code is.
	s.logger.Printf("devices: user %d paired device %d (step-up key: %v)", d.OwnerID, d.ID, d.HasStepUpKey)
	// A step-up key marked the account (the sticky tier) in Redeem's own
	// statement: migration 0190's trigger on devices. This best-effort mark is
	// belt-and-braces for a schema whose trigger was dropped (0190's
	// rollback note); the trigger is the guarantee.
	if d.HasStepUpKey {
		_ = s.markStrongFactor(r.Context(), d.OwnerID)
	}
	// Every device already registered is told (pairing_gate.go).
	s.notifySecurity(r.Context(), d.OwnerID, PhonePairedTitle, PhonePairedBody, "/account#devices")
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusCreated, map[string]any{
		"token": tok,
		"device": map[string]any{"id": d.ID, "name": d.Name, "stepup_key": d.HasStepUpKey,
			"stepup_key_type": d.KeyType, "stepup_key_level": d.KeyLevel},
	})
}

// --- the device tier ------------------------------------------------------------------

// handleDeviceUnpair is the app removing its own pairing: the same delete as
// Account → Devices' Remove, under the device's owner.
func (s *Server) handleDeviceUnpair(w http.ResponseWriter, r *http.Request) {
	d := deviceFromContext(r.Context())
	// A step-up phone leaving marks its account first (migration 0189): its
	// own unpair must not reopen the first-factor tier. Fail closed.
	if d.HasStepUpKey {
		if err := s.markStrongFactor(r.Context(), d.OwnerID); err != nil {
			s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "the device could not be unpaired; try again"})
			return
		}
	}
	if _, err := s.ext.Devices.Remove(r.Context(), d.ID); err != nil {
		s.logger.Printf("devices: unpair %d: %v", d.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the device could not be unpaired"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeviceConfig is what a paired device needs to register for push: the
// VAPID public key it registers with (so its distributor can tell muster's
// pushes from others) and the operator's push hosts.
//
// It also carries the server's version, the pairing policy (whether PIN keys
// are accepted) and the feature switches the app branches on. A switch for a
// later phase is false until that phase's routes exist, so the app never
// offers something the server would 404.
func (s *Server) handleDeviceConfig(w http.ResponseWriter, r *http.Request) {
	push := map[string]any{"served": false, "vapid_public_key": "", "hosts": []string{}}
	if s.pushServed() {
		push = map[string]any{"served": true, "vapid_public_key": s.ext.Push.PublicKey(), "hosts": s.ext.Push.Allowlist().ExtraHosts()}
	}
	w.Header().Set("Cache-Control", "no-store")
	s.writeJSON(w, http.StatusOK, map[string]any{
		"server_version": s.version(),
		"push":           push,
		"pairing":        map[string]any{"pin_keys_allowed": s.ext.AllowPINKeys},
		// Push, Phase 2's signed actions for asks (the ids are the app's fixed
		// table; which ones a push offers is in the push itself,
		// device_actions.go), the summary (phone_summary.go) and the signed
		// message to the chief (device_chief_message.go); bubbles (Phase 3) are
		// not served yet.
		"features": map[string]any{"push": s.pushServed(), "actions": s.ext.Attention != nil, "bubbles": false, "state": true,
			"chief_message": s.chiefMessageServed()},
	})
}

// devicePushProbe is the payload of the test push a registration must pass.
var devicePushProbe = []byte(`{"v":2,"type":"test"}`)

// handleDevicePushPut registers (or replaces) the device's UnifiedPush
// endpoint. It is kept only after muster has sent it a VAPID test push and got
// a 2xx (UnifiedPush's guidance): a registration whose endpoint does not work
// is refused here rather than failing silently later.
//
// 🔴 THE ALLOWLIST IS CHECKED BEFORE THE TEST PUSH. The probe POSTs to the
// endpoint, so an endpoint muster would refuse to store must not be POSTed to
// first.
func (s *Server) handleDevicePushPut(w http.ResponseWriter, r *http.Request) {
	if !s.pushServed() {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": pushUnconfigured})
		return
	}
	var body struct {
		Endpoint string `json:"endpoint"`
		P256dh   string `json:"p256dh"`
		Auth     string `json:"auth"`
		// Capabilities is what the app can show (push.Caps): optional, and an
		// app that predates it sends none. Unknown names are dropped.
		Capabilities []string `json:"capabilities"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, maxDeviceBody)).Decode(&body); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"endpoint","p256dh","auth","capabilities"?}`})
		return
	}
	caps, ok := push.ParseCaps(body.Capabilities)
	if !ok {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": fmt.Sprintf("capabilities is a list of at most %d names", push.MaxCapabilities)})
		return
	}
	var sub push.Subscription
	sub.Endpoint, sub.Keys.P256dh, sub.Keys.Auth = body.Endpoint, body.P256dh, body.Auth
	if err := sub.Check(); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	if !s.ext.Push.Allowlist().Allows(sub.Endpoint) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": push.ErrPushServiceNotAllowed.Error()})
		return
	}
	d := deviceFromContext(r.Context())
	// The test push is an OUTBOUND request, so the registrations that reach it
	// have their own, tighter throttle on top of the device tier's.
	if !s.deviceLimits.pushDevice.take(strconv.FormatInt(d.ID, 10), s.now(), deviceWindow, devicePushPerDevice) {
		s.refuseDeviceThrottled(w)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), deviceProbeTimeout)
	res := s.ext.Push.Probe(ctx, sub, devicePushProbe)
	cancel()
	if res.Err != nil || res.StatusCode < 200 || res.StatusCode >= 300 {
		why := fmt.Sprintf("status %d", res.StatusCode)
		if res.Err != nil {
			why = push.Redact(res.Err, sub.Endpoint)
		}
		s.logger.Printf("devices: device %d's push endpoint %s refused the test push: %s", d.ID, push.Short(sub.Endpoint), why)
		s.writeJSON(w, http.StatusUnprocessableEntity, map[string]any{"error": "the push endpoint did not accept a test push (" + why + ")"})
		return
	}
	err := s.ext.Push.Store().ClaimNative(r.Context(), d.OwnerID, d.ID, sub, "muster app: "+d.Name, caps)
	switch {
	case err == nil:
	case errors.Is(err, push.ErrBadSubscription), errors.Is(err, push.ErrPushServiceNotAllowed):
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	case errors.Is(err, push.ErrTooManyDevices):
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error()})
		return
	case errors.Is(err, push.ErrDeviceGone):
		// Revoked between authentication and the claim.
		s.writeJSON(w, http.StatusUnauthorized, map[string]any{"error": DeviceTokenRefusal})
		return
	default:
		s.logger.Printf("devices: device %d push register %s: %s", d.ID, push.Short(sub.Endpoint), push.Redact(err, sub.Endpoint))
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the push registration could not be saved"})
		return
	}
	if caps.Has(push.CapStatus) {
		s.phoneRegistered(d.OwnerID)
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleDevicePushDelete(w http.ResponseWriter, r *http.Request) {
	if !s.pushServed() {
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": pushUnconfigured})
		return
	}
	d := deviceFromContext(r.Context())
	removed, err := s.ext.Push.Store().ForgetNative(r.Context(), d.OwnerID, d.ID)
	if err != nil {
		s.logger.Printf("devices: device %d push remove: %v", d.ID, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the push registration could not be removed"})
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// --- Account → Devices ---------------------------------------------------------------

// accountDevicesSection renders Account → Devices: the caller's paired phones
// (row-level security), each with Remove, and — only inside the app's WebView,
// where ui.AppBridgeName exists — "Pair this phone" and the app's notification
// settings. Its script and the page's "Confirm it's you" dialog follow the
// card, never inside it: the settings filter hides a card that does not match
// (ui.SettingsCardAttr), and the Chief card's Runs on form opens this dialog
// too.
func (s *Server) accountDevicesSection(r *http.Request) string {
	var b strings.Builder
	b.WriteString(`<section id="devices" data-testid="paired-devices" data-settings-card class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h2 class="text-base font-semibold text-fg">Devices</h2>
`)
	if s.ext.Devices == nil {
		b.WriteString(`<p class="text-sm text-fg2">` + html.EscapeString(DevicesNotServed) + `</p></section>`)
		return b.String()
	}
	switch r.URL.Query().Get("devices") {
	case "removed":
		b.WriteString(`<p role="status" class="text-sm font-semibold text-fg">Device removed. It is signed out.</p>`)
	case "summary-saved":
		b.WriteString(`<p role="status" class="text-sm font-semibold text-fg">Saved.</p>`)
	}
	b.WriteString(s.accountDeviceList(r))
	b.WriteString(`<div id="app-bridge" class="hidden flex-col gap-2">
<button type="button" id="pair-this-phone" class="press min-h-[44px] w-full rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent">Pair this phone</button>
<button type="button" id="app-notification-settings" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-base font-semibold text-fg ring-1 ring-inset ring-edge">Notification settings</button>
<p id="pair-status" role="status" class="text-sm text-fg2"></p>
</div>
</section>
<script>` + appBridgeJS + `</script>
` + s.stepUpFormsHTML(r, DevicePairStepUpWhy()))
	return b.String()
}

// --- the live device list ------------------------------------------------------------
//
// THE PAGE NOTICES A PHONE'S PUSH REGISTRATION BY ITSELF. A phone registers
// its push endpoint (PUT /api/device/push) a few seconds AFTER it pairs, while
// the person is still looking at Account → Devices, so the list is an htmx
// fragment (GET accountDevicesLivePath) that re-fetches itself:
//
//   - every devicePollInterval, while the tab is visible, ONLY WHILE
//     SOMETHING IS PENDING (devicesPending): a phone paired in the last
//     devicePushWait with no push registration, on a server that serves push. Each response re-decides, so the polling
//     stops by itself once nothing is pending; a page with nothing pending
//     never polls.
//   - on visibilitychange to visible, always — one request when the person
//     comes back (from the app's notification settings, say).
//
// A NEWLY PAIRED PHONE IS NOT WAITED FOR HERE: the app reloads its WebView as
// soon as it has paired, and that page load lists the phone and starts the
// polling.
//
// Each response carries the Notifications section's device list too (an
// out-of-band swap), since that is where "Send a test notification" appears.
// It is read under the caller's principal, as the page is: row-level security
// scopes both lists to the caller's own rows. Nothing here depends on the
// Android shell — any client's registration shows up.

const (
	accountDevicesLivePath = "/account/devices/live"
	// devicePollInterval is how often the list re-fetches while pending.
	devicePollInterval = 3 * time.Second
	// devicePushWait is how long after pairing a phone with no push
	// registration counts as pending. The app registers seconds after it
	// pairs; one that has not after this long (notifications denied, or no
	// distributor) is not waited on, and visibilitychange still catches a
	// later registration.
	devicePushWait = 10 * time.Minute
)

// deviceListTrigger is the list's hx-trigger: polling only while pending.
func deviceListTrigger(pending bool) string {
	visible := `[document.visibilityState === 'visible']`
	t := `visibilitychange` + visible + ` from:document`
	if pending {
		t = `every ` + strconv.Itoa(int(devicePollInterval/time.Second)) + `s ` + visible + `, ` + t
	}
	return t
}

// devicesPending is the polling condition (see the block comment above).
func (s *Server) devicesPending(list []devices.Device) bool {
	if !s.pushServed() {
		return false
	}
	for _, d := range list {
		if !d.PushRegistered && s.now().Sub(d.CreatedAt) < devicePushWait {
			return true
		}
	}
	return false
}

// handleAccountDevicesLive answers the list's own re-fetch: the device list,
// and the Notifications device list out of band.
func (s *Server) handleAccountDevicesLive(w http.ResponseWriter, r *http.Request) {
	if s.ext.Devices == nil {
		http.Error(w, DevicesNotServed, http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	out := s.accountDeviceList(r)
	if s.pushServed() {
		out += s.accountPushDeviceList(r, true)
	}
	_, _ = io.WriteString(w, out)
}

// accountDeviceList is the live part of Account → Devices.
func (s *Server) accountDeviceList(r *http.Request) string {
	var b strings.Builder
	list, err := s.ext.Devices.List(r.Context())
	b.WriteString(`<div id="device-list" data-testid="device-list" hx-get="` + accountDevicesLivePath + `" hx-swap="outerHTML" hx-trigger="` +
		html.EscapeString(deviceListTrigger(err == nil && s.devicesPending(list))) + `">`)
	if err != nil {
		s.logger.Printf("devices: list: %v", err)
		b.WriteString(problemNode("The device list could not be read."))
		return b.String() + `</div>`
	}
	if len(list) == 0 {
		b.WriteString(`<p class="text-sm text-fg2">No phone is paired. Open muster in the Android app to pair one.</p>`)
		return b.String() + `</div>`
	}
	b.WriteString(`<ul class="flex flex-col gap-2">`)
	for _, d := range list {
		name := d.Name
		if name == "" {
			name = "(unnamed phone)"
		}
		seen := "never"
		if d.LastSeenAt != nil {
			seen = d.LastSeenAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		// The type is the APP's report: until key attestation exists the
		// server cannot verify it, and the label says so.
		key := "step-up: none (read-only)"
		switch d.KeyType {
		case devices.KeyBiometric:
			key = "step-up: biometric (reported)"
		case devices.KeyBiometricOrCredential:
			key = "step-up: biometric or PIN (reported)"
		}
		pushState := "push not registered"
		if d.PushRegistered {
			pushState = "push registered"
		}
		version := ""
		if d.AppVersion != "" {
			version = ` · app ` + html.EscapeString(d.AppVersion)
		}
		b.WriteString(`<li data-testid="paired-device" data-device-id="` + strconv.FormatInt(d.ID, 10) + `" class="flex flex-col gap-1 rounded-md bg-bg px-3 py-2 ring-1 ring-inset ring-edge">
<span class="break-all text-sm font-semibold text-fg">` + html.EscapeString(truncate(name, 80)) + `</span>
<span class="text-xs text-fg2">paired ` + d.CreatedAt.UTC().Format("2006-01-02 15:04 UTC") + ` · last seen ` + html.EscapeString(seen) +
			version + ` · ` + pushState + ` · ` + key + `</span>
` + deviceSummaryForm(d) + `<form method="POST" action="/account/devices/` + strconv.FormatInt(d.ID, 10) + `/remove">
<button type="submit" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge">Remove</button></form>
</li>`)
	}
	b.WriteString(`</ul>`)
	return b.String() + `</div>`
}

// deviceSummaryForm is phone d's "Names and questions / Numbers only" choice:
// what its home screen may show, as a sentence and the one button that changes
// it (the notification switches' shape, notifySwitchHTML).
func deviceSummaryForm(d devices.Device) string {
	state, help := "Names and questions.", "Its home screen can show your agents' names, the first line of each question, the titles of what your chief is working on, and your pages' titles. "+
		"Anyone who takes this phone's access can read the same, until you remove the phone."
	next, button := devices.SummaryNumbers, "Show numbers only"
	if d.SummaryDetail != devices.SummaryNames {
		state, help = "Numbers only.", "Its home screen shows how many things need you, and no names, questions or titles. Pairing the phone again sets this back."
		next, button = devices.SummaryNames, "Show names and questions"
	}
	name := d.Name
	if name == "" {
		name = "(unnamed phone)"
	}
	return `<div data-testid="device-summary" data-state="` + html.EscapeString(d.SummaryDetail) + `" class="flex flex-col gap-2">
<p class="text-sm font-medium text-fg">On its home screen: <span>` + state + `</span></p>
<p class="text-sm text-fg2">` + help + `</p>
<form method="POST" action="/account/devices/` + strconv.FormatInt(d.ID, 10) + `/summary"><input type="hidden" name="detail" value="` + next + `">
<button type="submit" aria-label="` + button + `: ` + html.EscapeString(truncate(name, 80)) + `" class="press min-h-[44px] w-full rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge">` + button + `</button></form>
</div>
`
}

// appBridgeJS shows the app-only controls when the page is inside the app's
// WebView (ui.AppBridgeName exists) and drives them. The code goes to the app and
// nowhere else; the request is same-origin with the session cookie.
const appBridgeJS = `(function () {
  var bridge = window.` + ui.AppBridgeName + `;
  var box = document.getElementById('app-bridge');
  if (!bridge || typeof bridge.postMessage !== 'function' || !box) return;
  box.classList.remove('hidden'); box.classList.add('flex');
  var status = document.getElementById('pair-status');
  document.getElementById('app-notification-settings').addEventListener('click', function () {
    bridge.postMessage(JSON.stringify({ type: 'open-notification-settings' }));
  });
  document.getElementById('pair-this-phone').addEventListener('click', async function () {
    status.textContent = 'Pairing…';
    try {
      var res = await fetch('` + accountDevicesPairPath + `', { method: 'POST', credentials: 'same-origin' });
      var data = await res.json().catch(function () { return {}; });
      // 🔴 A STALE SIGN-IN (403 + X-Muster-Step-Up, requireFreshSignIn):
      // "Confirm it's you" with the section's dialog, then pair again.
      if (res.status === 403 && res.headers.get('X-Muster-Step-Up') && window.musterStepUp) {
        status.textContent = data.error || '';
        window.musterStepUp.stale();
        window.musterStepUp.ask('', function () { document.getElementById('pair-this-phone').click(); });
        return;
      }
      if (!res.ok || !data.code) { status.textContent = data.error || ('Pairing failed (' + res.status + ').'); return; }
      bridge.postMessage(JSON.stringify({ type: 'pair', code: data.code, expires_at: data.expires_at, stepup_allowed: data.stepup_allowed === true }));
      // A code minted without the enrolment proof pairs a phone that cannot
      // confirm requests (pairing_gate.go): say so, and how to do better.
      status.textContent = data.stepup_allowed === false && data.stepup_note
        ? 'The app is finishing the pairing. ' + data.stepup_note
        : 'The app is finishing the pairing.';
    } catch (e) { status.textContent = 'Pairing failed: ' + e.message; }
  });
})();`
