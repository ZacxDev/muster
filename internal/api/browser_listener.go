package api

import (
	"net/http"
	"strings"
	"sync"

	"github.com/ZacxDev/muster/internal/authz"
)

// --- what the browser listener serves ----------------------------------------
//
// 🔴 THE BROWSER LISTENER (MUSTER_BROWSER_PORT) IS THE PORT A PUBLIC DEPLOYMENT
// EXPOSES, SO IT SERVES AN ALLOWLIST AND NOTHING ELSE. It used to run the main
// listener's handler with only a mark on the request, so every machine door —
// an agent's own token on /mcp, /agent/* and /connect/*, the officer LLM proxy,
// the flow runners, the plugins, the mirror hosts — answered from the internet,
// and a token leaked out of a worker running untrusted code was usable from
// anywhere. Machine clients belong on the main port (MUSTER_PORT), which a
// deployment keeps on its own network.
//
// The rule is ONE predicate in two halves, because a request reaches a handler
// in exactly one of two ways — and in front of both, a route no browser door
// opens is refused before any credential is read, so the refusal says nothing
// about whether the credential was live (browserListenerMachinePrefixes,
// below):
//
//   - THROUGH A DOOR. Every wrapper that authenticates a credential hands the
//     request on through admit (principal.go), so the door is known there:
//     browserListenerDoors is the allowlist of doors the browser listener
//     admits. A door that is not on it — any machine door, and any door added
//     later — is refused on every route, whatever route it guards.
//   - WITHOUT A DOOR. A route that attaches no principal (the sign-in pages,
//     static files, a signed attachment link, the mirror hub's own
//     authentication) never reaches admit, so the route itself is the unit:
//     browserListenerDoorlessRoutes names EVERY such route with its grant, and
//     browserListenerGate applies it, in front of the mux, before the handler runs.
//
// (admitServerPlugin's one path that hands a request on with no principal runs
// the door half too.)
//
// TestTheBrowserListenerServesOnlyItsAllowlist walks every registered route
// with every credential kind on both listeners; TestTheDoorlessLedgerIsEveryRouteWithoutADoor
// pins the doorless table to the routes that attach no principal, both ways, so a
// new doorless route cannot be added without a decision here.
// TestTheBrowserListenerIsNotALiveTokenOracle sends every credential kind, live
// and dead, to every machine-only route and wants one answer and no lookup.
//
// ⚠ THE DOOR HALF FAILS CLOSED AT RUN TIME; THE DOORLESS HALF FAILS CLOSED IN
// CI. Go cannot say whether a handler will reach admit before it runs, so a
// doorless route missing from the table would be served here (as a route with a
// door, which admit never sees). The ledger test is what refuses that change.
//
// ⚠ WHAT THIS DOES NOT DO: it does not make the main port safe to expose. The
// main port still serves every door. Keep it off the public edge.

// browserGrant is whether the browser listener serves a door or a route.
type browserGrant int

const (
	// browserRefused: never on the browser listener. The zero value, so a
	// door missing from browserListenerDoors is refused.
	browserRefused browserGrant = iota
	// browserServed: always.
	browserServed
)

// browserListenerDoors is EVERY door the browser listener admits. A door absent
// from it is refused there (browserRefused is the zero value).
//
//   - a browser session: what the listener is for;
//   - a personal token (mst_): minted only in a signed-in browser, it acts as
//     its user, and an off-network `muster` CLI reaches muster through the
//     public edge (docs/cli.md);
//   - a paired phone's device credential (mdv_): the Android app reaches muster
//     through the public edge, and the credential opens /api/device/* only
//     (docs/design/android.md);
//   - a page's share link: a viewer opens it in a browser.
//
// Refused: the shared hook and service secrets (already refused before their
// compare, refuseSharedTokenOnBrowserListener), an agent's own token (agent
// self-service, /mcp, connectors, the LLM proxy, the approval relay), flow
// runners, plugins, server apps and mirror hosts. A muster-mirror host dials
// the main port, over a private network when it is not on muster's own.
var browserListenerDoors = map[authz.Via]browserGrant{
	authz.ViaSession:  browserServed,
	authz.ViaToken:    browserServed,
	authz.ViaDevice:   browserServed,
	authz.ViaPageLink: browserServed,
	// A mirrored session's share link (session_share.go): its holder opens
	// it in a browser, with no account.
	authz.ViaSessionLink: browserServed,
	// A preview's chat token (preview_chat.go): the chat frame runs in the
	// viewer's browser, inside the preview page.
	authz.ViaPreviewChat: browserServed,
}

// browserListenerDoorlessRoutes is EVERY route that attaches no principal,
// with whether the browser listener serves it. A route that is not here is
// one a door guards, and admit decides it.
var browserListenerDoorlessRoutes = map[string]browserGrant{
	// Sign-in, invites, the admin claim, the password reset, passkeys, sign-in
	// with the app: how a browser stops being anonymous.
	"GET /login":                 browserServed,
	"POST /login":                browserServed,
	"POST /logout":               browserServed,
	"GET /auth/claim":            browserServed,
	"POST /auth/claim":           browserServed,
	"GET /invite":                browserServed,
	"POST /invite":               browserServed,
	"GET /auth/reset":            browserServed,
	"POST /auth/reset":           browserServed,
	"POST /auth/passkey/options": browserServed,
	"POST /auth/passkey/verify":  browserServed,
	"POST /auth/clear-caches":    browserServed,
	"POST /login/app":            browserServed,
	"GET /login/app/status":      browserServed,
	"POST /login/app/redeem":     browserServed,
	"GET /auth/qr":               browserServed,
	"POST /auth/qr":              browserServed,
	// Single sign-on (oidc_signin.go): the start and the provider's callback
	// (its link and confirm routes have the session door).
	"GET /auth/oidc/start":    browserServed,
	"GET /auth/oidc/callback": browserServed,
	// The shell's files, the PWA, the brand and the plugin UI kit.
	"GET /static/":                          browserServed,
	"GET /sw.js":                            browserServed,
	"GET /manifest.webmanifest":             browserServed,
	"GET /favicon.ico":                      browserServed,
	"GET /apple-touch-icon.png":             browserServed,
	"GET /apple-touch-icon-precomposed.png": browserServed,
	"GET /api/instance":                     browserServed,
	"GET /brand/logo.png":                   browserServed,
	"GET /brand/icon-192.png":               browserServed,
	"GET /brand/icon-512.png":               browserServed,
	"GET /ui-kit/v1/kit.css":                browserServed,
	"GET /ui-kit/v1/theme.css":              browserServed,
	"GET /ui-kit/v1/icons.svg":              browserServed,
	"GET /ui-kit/v1/kit.js":                 browserServed,
	"GET /ui-kit/v1/pdf.mjs":                browserServed,
	"GET /ui-kit/v1/pdf.worker.mjs":         browserServed,
	// The preview chat's frame (preview_chat.go): framed by a preview page.
	"GET /embed/preview-chat": browserServed,
	// The Android app: its asset links, its sign-in origins and redeeming a
	// pairing code (the code is the authority).
	"GET /.well-known/assetlinks.json": browserServed,
	"GET /api/device/web":              browserServed,
	"POST /api/device/pair":            browserServed,
	// A file attachment's signed link: a browser or the app opens it.
	"GET /f/{id}": browserServed,
	// A page's media stream (page_asset_stream.go): its HMAC cap is the
	// credential, as /f/{id}'s is; a link's video plays wherever its shell is.
	"GET /page-media/{cap}": browserServed,
	// Liveness and the version (the CLI's version-skew check): no data.
	"GET /health": browserServed,
	// A new guest account through a full-access session link
	// (session_guest.go): no account yet; the link in the body is the
	// authority, as an invite's.
	"POST /shared/join": browserServed,

	// Machine-only: the mirror hub (it authenticates its own host token,
	// internal/mirror), a deployment's probe, a plugin pairing itself, and the
	// officer LLM proxy's catch-all (it serves nothing but a 404). All but
	// /readyz are under a machine prefix too, which refuses them first; the
	// rows stay so this table decides every doorless route.
	"GET /mirror/connect": browserRefused,
	"POST /mirror/ask":    browserRefused,
	// `muster host join` (host_join.go): a joining machine dials the main
	// port, as muster-mirror does; its owner approves on the browser port.
	"POST /mirror/join":                browserRefused,
	"POST /mirror/join/wait":           browserRefused,
	"POST /mirror/join/cancel":         browserRefused,
	"GET /readyz":                      browserRefused,
	"POST /plugin/v1/pair":             browserRefused,
	"GET /plugin/v1/pair/{request_id}": browserRefused,
	"/llm/":                            browserRefused,
}

// BrowserListenerRefusal is what the browser listener answers a machine door
// or a machine-only route: 403, before any handler runs.
const BrowserListenerRefusal = "this is muster's browser port: it serves browser sign-in, browser sessions, " +
	"personal (mst_) and device tokens and share links; machine credentials and machine routes are served " +
	"on the main port"

// BrowserListenerRefusedField is the JSON key every browser-listener refusal
// sets to true: the ONE thing a client branches on to tell "this is the browser
// port, use the main one" from a bad credential (muster-mirror, `muster doctor`).
// The clients do not import this package; a test pins each one's spelling to
// this constant.
const BrowserListenerRefusedField = "browser_listener_refused"

// BrowserListenerRefusalLogPrefix prefixes the log line every browser-listener
// refusal writes: the line to grep for when a client is still pointed at the
// wrong port.
const BrowserListenerRefusalLogPrefix = "browser-listener-refusal: "

// browserServes reports whether the browser listener serves something granted g.
func (s *Server) browserServes(g browserGrant) bool {
	return g == browserServed
}

// refuseOnBrowserListener writes the browser listener's one refusal.
//
// 🔴 ITS LOG LINE IS AT MOST ONE A MINUTE PER what (a route pattern or a door,
// so the key set is bounded by the route table, never by what a caller
// sends). A refused route takes no credential (/readyz, /llm/…), so an
// unthrottled line per request would let anyone on the internet fill the log.
// The first refusal of a minute is logged with the count skipped since.
func (s *Server) refuseOnBrowserListener(w http.ResponseWriter, r *http.Request, what string) {
	s.browserRefusalLog(what).do(s.now(), func(suppressed int) {
		s.logger.Printf(BrowserListenerRefusalLogPrefix+"refusing %s %s from %s: %s is not served on the browser listener%s",
			r.Method, accessLogPath(r.URL), clientIP(r), what, suppressedNote(suppressed))
	})
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": BrowserListenerRefusal, BrowserListenerRefusedField: true})
}

// browserRefusalLogs is one everyMinute per refused route or door.
//
// The same limiter as every other unauthenticated refusal line (everyMinute,
// known_device.go: loginRefusedLog, and llmRefusedLog for the main port's /llm/
// catch-all), under a per-key map. On this listener /llm/ is refused here,
// before the mux, so officer_llm.go's line never runs for it: one refused
// request is one throttled line, never two.
type browserRefusalLogs struct {
	mu   sync.Mutex
	byWh map[string]*everyMinute
}

func (s *Server) browserRefusalLog(what string) *everyMinute {
	l := &s.browserRefusals
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byWh == nil {
		l.byWh = map[string]*everyMinute{}
	}
	e := l.byWh[what]
	if e == nil {
		e = &everyMinute{}
		l.byWh[what] = e
	}
	return e
}

// refuseDoorOnBrowserListener answers 403 and reports true when a request on
// the browser listener was admitted through a door the listener does not serve.
// admit calls it for every door, and admitServerPlugin for the one path that
// hands a request on with no principal.
func (s *Server) refuseDoorOnBrowserListener(w http.ResponseWriter, r *http.Request, via authz.Via) bool {
	if !viaBrowserListener(r) {
		return false
	}
	g := browserListenerDoors[via]
	if s.browserServes(g) {
		return false
	}
	s.refuseOnBrowserListener(w, r, "the "+string(via)+" door")
	return true
}

// --- machine-only routes: refused before any credential is read --------------
//
// 🔴 A MACHINE-ONLY ROUTE IS REFUSED ON THE BROWSER LISTENER BEFORE ITS DOOR
// RUNS, OR THE REFUSAL IS A LIVE-TOKEN ORACLE. admit's door check runs after a
// wrapper has looked its credential up, and the wrapper answers a credential it
// cannot find itself: a live agent token on /agent/task met admit's 403, a dead
// one requireAgentToken's 401 "invalid agent token" (and a server app's token
// its own 403 naming what it is). Anyone on the public port could tell a live
// leaked or guessed token from a dead one. So every route no browser door opens
// is refused here, in front of the mux, with the one refusal, whatever was
// presented: live, dead, absent or malformed get the same status, body and
// headers, and no store is read (TestTheBrowserListenerIsNotALiveTokenOracle).
//
// admit's door check stays behind this as the run-time backstop for a machine
// door added outside these prefixes; TestTheMachineRouteTableIsEveryMachineOnlyRoute
// is what keeps such a route from shipping as an oracle.

// browserListenerMachinePrefixes are the path prefixes every route under which
// is machine-only: an agent's own token (/agent, /mcp, /connect, /llm), the
// mirror hub and a mirror host's own routes, plugins and server apps
// (/plugin/v1) and flow runners (/runner). A prefix matches the path itself and
// anything below it at a "/" boundary, so /agent does not match /agents and
// /mirror/ask does not match /mirror/ask-attachments. A route added under one
// later is refused here by default.
//
// ⚠ NOT ALL OF /mirror: /mirror/view and /mirror/terminal (and
// /mirror/confirm-send) are a signed-in browser's view of a mirrored session.
var browserListenerMachinePrefixes = []string{
	"/agent", "/connect", "/llm", "/mcp",
	"/mirror/connect", "/mirror/ask", "/mirror/ask-attachments", "/mirror/mcp", "/mirror/host", "/mirror/pages",
	"/mirror/join", "/mirror/token-requests",
	"/plugin/v1", "/runner",
}

// browserListenerMachineRoutes are the machine-only routes under a prefix the
// browser shares (/api/), by mux pattern: the service tier's job API, which
// takes MUSTER_SERVICE_TOKEN and nothing else.
//
// ⚠ POST /api/agents IS NOT HERE: an agent-create personal (mst_) token opens
// it (api_tokens.go, tokenScopeRoutes), and mst_ is a browser credential. Its
// hook-secret half is refused before the compare (refuseSharedTokenOnBrowserListener).
var browserListenerMachineRoutes = map[string]bool{
	"POST /api/jobs":     true,
	"GET /api/jobs/{id}": true,
}

// browserMachinePrefix is the machine prefix p is under, or "".
func browserMachinePrefix(p string) string {
	for _, pre := range browserListenerMachinePrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return pre
		}
	}
	return ""
}

// patternPath is a mux pattern's path: "POST /agent/task" -> "/agent/task".
func patternPath(pattern string) string {
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		return pattern[i+1:]
	}
	return pattern
}

// browserListenerGate puts the route half of the rule in front of mux: on the
// browser listener a machine-only route is refused before anything reads a
// credential (see above), and a request whose route has no door is served
// only when browserListenerDoorlessRoutes grants it. It asks mux itself which
// pattern the request matches, so the decision is about the exact route mux
// would run; the machine prefixes are also matched on the request's own path,
// so a path mux would redirect or 404 is refused the same way. A route with a
// browser door passes through, and admit decides it.
func (s *Server) browserListenerGate(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if viaBrowserListener(r) {
			_, pattern := mux.Handler(r)
			pre := browserMachinePrefix(r.URL.Path)
			if pre == "" {
				pre = browserMachinePrefix(patternPath(pattern))
			}
			if pre != "" {
				s.refuseOnBrowserListener(w, r, "the machine prefix "+pre)
				return
			}
			if browserListenerMachineRoutes[pattern] {
				s.refuseOnBrowserListener(w, r, "the machine route "+pattern)
				return
			}
			if pattern != "" {
				if g, doorless := browserListenerDoorlessRoutes[pattern]; doorless && !s.browserServes(g) {
					s.refuseOnBrowserListener(w, r, "the route "+pattern)
					return
				}
			}
		}
		mux.ServeHTTP(w, r)
	})
}
