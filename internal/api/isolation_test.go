package api

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/ccusage"
	"github.com/ZacxDev/muster/internal/chiefpref"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/credentials"
	"github.com/ZacxDev/muster/internal/db"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/gotrue/gotruetest"
	"github.com/ZacxDev/muster/internal/hostjobs"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/morning"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/notifypref"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/pins"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/provision"
	"github.com/ZacxDev/muster/internal/push"
	"github.com/ZacxDev/muster/internal/recents"
	"github.com/ZacxDev/muster/internal/sendqueue"
	"github.com/ZacxDev/muster/internal/sessiontags"
	"github.com/ZacxDev/muster/internal/sse"
	"github.com/ZacxDev/muster/internal/suggest"
	"github.com/ZacxDev/muster/internal/uploads"
	"github.com/ZacxDev/muster/internal/uploads/uploadstest"
	"github.com/ZacxDev/muster/internal/users"
	"github.com/ZacxDev/muster/internal/waitdone"
)

// ---------------------------------------------------------------------------
// THE ISOLATION WALK (accounts plan §4; PR 3c). This is the gate that says a
// second user cannot see or change the first user's data THROUGH ANY ROUTE.
//
// Row-level security (3a) is the mechanism; this test is the proof, and it is
// deliberately not a list of spot checks. It reads routes.golden, demands a
// CLASS for every route in it (an unclassified route fails — a new route must
// say what it is before it ships), fills every path parameter with USER A's
// ids, and drives each route as USER B through each of B's credentials: B's
// browser session, B's agent's own token on the main port, and the same token
// on the dedicated connect port (OnlyConnectSurface). It then asserts:
//
//   - no response carries A's CANARY strings (seeded into every object A owns:
//     task title/body, comment, attachment name, agent display name and chat,
//     connector auth username, grant reason, GitHub login) — and, on routes
//     that take no A id, not A's identifiers either (agent and connector name);
//   - a route that names A's object answers no 2xx (403/404/401/...);
//   - the SSE leg: B's open /events stream receives nothing while A writes;
//   - the mutation leg: every row A owns is byte-identical after B's walk —
//     B's writes against A's ids changed nothing;
//   - the connect leg: B's agent never gets A's secret injected upstream,
//     even holding an APPROVED grant for A's connector's NAME (#61's note: the
//     grant→connector link is a name, not a foreign key);
//   - nothing B (a member) did reached the operator's router (push / mirror),
//     and B's agent cannot file approval cards (503 → in-terminal prompt).
//
// The ADMIN leg repeats the param and list checks as user 1 — the operator,
// through its session AND the shared machine (hook) token — against the
// MEMBER A's objects: an admin's ordinary routes are scoped to its own rows
// too ("see all" is for /admin/* only, and there is none yet).
//
// 🔴 THE NEGATIVE CONTROL IS THE SAME WALK AS A. Every request B made against
// A's ids is re-sent as A, identically except for the identity, and must NOT
// be refused the way B was (or must show A's canary). Without it a refusal
// could be a malformed request — a 404 for a wrong path is indistinguishable
// from a 404 for "not yours". The control is what makes each refusal a fact
// about identity. And the list routes that render data must show A its canary
// (wantCanaryForA), so "B saw no canary" is a fact about B, not about a
// renderer that shows nobody anything.
// ---------------------------------------------------------------------------

// routeClass is what a route IS, for the walk.
type routeClass string

const (
	classPublic     routeClass = "public"      // no credential; must leak nothing
	classList       routeClass = "list"        // a session route naming no object
	classParam      routeClass = "param"       // a session route naming an object by id/name
	classAdmin      routeClass = "admin"       // the shared machine (hook/service) tier: acts as user 1
	classAgentToken routeClass = "agent-token" // an agent's own token: /agent/task, /agent/approvals, ...
	classConnect    routeClass = "connect"     // the connector surface (also served on the connect port)
	classMirror     routeClass = "mirror"      // the mirrored terminal (#63), addressed by ?host=&session=
	classAPIToken   routeClass = "api-token"   // a user's own PERSONAL token only: the token API (accounts PR 6)
	// classAdminOnly is a SESSION route served to role=admin only — the admin
	// pages (/admin/*, accounts PR 5), the one place "see all" exists. It is
	// NOT classAdmin: that class is the shared MACHINE tier acting as user 1.
	// A member must be refused every one (TestAMemberCannotReachAnyAdminRoute,
	// which also holds the admin's control); the generic walk drives them as
	// B and A, and keeps them out of the admin leg, whose writes would act on A.
	classAdminOnly routeClass = "admin-only"
	// classRunner is a browser-flow RUNNER token's door (/runner/flows/*,
	// 0012): no session, agent, hook or personal credential opens it, and a
	// runner token acts as its owner — so B's runner must reach nothing of A's.
	classRunner routeClass = "runner"
	// classPlugin is a PLUGIN token's door (/plugin/v1/*, 0015): no other
	// credential opens it, and a plugin token acts as its owner — so B's plugin
	// must reach nothing of A's.
	classPlugin routeClass = "plugin"
	// classMirrorHost is a mirror HOST token's MCP door (POST /mirror/mcp): no
	// other credential opens it, and it names no object in its path — a session
	// is claimed by header and checked against the token's own host
	// (mirror_mcp_pg_test.go walks that refusal across hosts and owners).
	classMirrorHost routeClass = "mirror-host"
	// classDevice is a paired DEVICE credential's tier (/api/device/*, 0039): no
	// other credential opens it, it acts as the device's owner, and it names no
	// object — a device acts on itself — so B's device must reach nothing of A's.
	classDevice routeClass = "device"
)

// isolationClasses classifies EVERY route in routes.golden. Exhaustive both
// ways (TestEveryRouteIsClassifiedForIsolation).
var isolationClasses = map[string]routeClass{
	"GET /apple-touch-icon-precomposed.png": classPublic,
	"GET /apple-touch-icon.png":             classPublic,
	"GET /favicon.ico":                      classPublic,
	"GET /health":                           classPublic,
	"GET /login":                            classPublic,
	"GET /manifest.webmanifest":             classPublic,
	"GET /.well-known/assetlinks.json":      classPublic,
	"GET /api/device/web":                   classPublic,
	"GET /readyz":                           classPublic,
	"GET /static/":                          classPublic,
	"GET /sw.js":                            classPublic,
	"POST /login":                           classPublic,
	"POST /logout":                          classPublic,
	// Instance branding (branding.go): the server's public name and logo,
	// read before sign-in; nothing per-user.
	"GET /api/instance":       classPublic,
	"GET /brand/logo.png":     classPublic,
	"GET /brand/icon-192.png": classPublic,
	"GET /brand/icon-512.png": classPublic,
	// The plugin UI kit (theme.go): the components and the server's theme,
	// nothing per-user.
	"GET /ui-kit/v1/kit.css":        classPublic,
	"GET /ui-kit/v1/theme.css":      classPublic,
	"GET /ui-kit/v1/icons.svg":      classPublic,
	"GET /ui-kit/v1/kit.js":         classPublic,
	"GET /ui-kit/v1/pdf.mjs":        classPublic,
	"GET /ui-kit/v1/pdf.worker.mjs": classPublic,
	"GET /embed/preview-chat":       classPublic,
	// accounts PR 4: the admin claim (token in a form field) and the account page.
	"GET /auth/claim":  classPublic,
	"POST /auth/claim": classPublic,
	"GET /account":     classList,
	// notify_owner's tap target (notify_owner.go): names no object — a
	// redirect to the address in its own query, re-checked against the
	// server's allowlist; it reads nobody's rows.
	"GET /notify/open": classList,
	// The step-up confirm names no object: it re-proves the CALLER (stepup.go).
	"POST /auth/confirm": classList,
	// Its passkey form names no object either: the options are for the caller's
	// own passkeys, and verify refuses an assertion that is not the caller's.
	"POST /auth/confirm/passkey/options": classList,
	"POST /auth/confirm/passkey/verify":  classList,
	// Bring-your-own credentials: the caller's own page and writes (list), and
	// the delete that names an account (param, by NAME — A's is the canary).
	"GET /account/credentials":                       classList,
	"POST /account/credentials/claude":               classList,
	"POST /account/credentials/openrouter":           classList,
	"POST /account/credentials/openrouter/delete":    classList,
	"POST /account/credentials/claude/{name}/delete": classParam,

	// Personal API tokens (accounts PR 6). The page lists the CALLER's tokens
	// (A's carry the canary in their names); revoke names a token by id.
	"GET /account/tokens":              classList,
	"POST /account/tokens":             classList,
	"POST /account/tokens/{id}/revoke": classParam,
	// Passkeys. The sign-in pair is public (like POST /login). The account
	// routes act on the caller's OWN passkeys at GoTrue with the caller's own
	// access token, so GoTrue — not muster's database — scopes them; delete
	// names a passkey by id (param: A's passkey id).
	"POST /auth/passkey/options": classPublic,
	"POST /auth/passkey/verify":  classPublic,
	// The sign-in pages' background cache clear: a header to the asking
	// browser, no cookie read, nothing returned.
	"POST /auth/clear-caches": classPublic,
	"POST /login/app":         classPublic,
	"GET /login/app/status":   classPublic,
	"POST /login/app/redeem":  classPublic,
	"GET /auth/qr":            classPublic,
	"POST /auth/qr":           classPublic,
	// Single sign-on: the start and the callback are public like /login; the
	// account routes act on the caller's OWN link (the store keys every one
	// on the session's user).
	"GET /auth/oidc/start":       classPublic,
	"GET /auth/oidc/callback":    classPublic,
	"POST /account/oidc/link":    classList,
	"POST /account/oidc/confirm": classList,
	"GET /account/passkeys":      classList,
	// The feature registry's page: server configuration, the same for every user.
	"GET /account/features":                classList,
	"POST /account/passkeys/options":       classList,
	"POST /account/passkeys/verify":        classList,
	"POST /account/passkeys/proof/options": classList,
	"POST /account/passkeys/proof/verify":  classList,
	"POST /account/passkeys/proof/phone":   classList,
	"GET /account/passkeys/proof/status":   classList,
	"POST /account/passkeys/{id}/delete":   classParam,
	"GET /api/whoami":                      classAdmin,
	// `muster doctor` (doctor.go): the hook tier, armed; it reports the
	// caller's own mirror hosts and server-wide booleans.
	"GET /api/doctor":         classAdmin,
	"GET /api/tokens":         classAPIToken,
	"DELETE /api/tokens/{id}": classAPIToken,
	// The attention summary: the token owner's own queue and hosts.
	"GET /api/attention/summary": classAPIToken,
	// Reading the ask log (ask_log_read.go): the token owner's own asks.
	"GET /api/asks/log":     classAPIToken,
	"GET /api/asks/summary": classAPIToken,
	// The error log (errors.go): the install's, an admin's token only.
	"GET /api/errors":        classAPIToken,
	"GET /api/errors/export": classAPIToken,
	// The error-report intake (error_reports.go): another install's report,
	// keyed by its own install id; an error-report key only.
	"POST /api/error-reports": classAPIToken,
	// Creating an agent (agent_create_api.go): an agent-create token only. Its
	// note_id is read under the caller's row-level security, so B naming A's
	// task is "no such task" (TestAnAgentCreateNamingAnotherUsersTaskIsNotFound).
	// Not in namesObject: the walk's full tokens are refused at its door.
	"POST /api/agents": classAPIToken,
	// muster-native Web Push (migration 0013). The key and the subscribe /
	// unsubscribe writes act on the CALLER's own devices (list); the account
	// page's remove names a device by id (param, A's is the object). A's device
	// carries the canary in its user agent and its endpoint.
	// Paired devices (0039): minting a code is the caller's own; removing
	// names a device; pairing is public (the code is the authority); the
	// device tier is the device credential's alone.
	"POST /account/devices/pair":        classList,
	"POST /account/devices/{id}/remove": classParam,
	// What one phone's summary may say (phone_summary.go).
	"POST /account/devices/{id}/summary": classParam,
	"GET /account/devices/live":         classList, // the caller's paired phones (A's is canary-named) and, out of band, push devices
	"POST /api/device/pair":             classPublic,
	"DELETE /api/device":                classDevice,
	"GET /api/device/config":            classDevice,
	// The phone's summary (phone_summary.go), read under the device owner's
	// principal: TestThePhoneReadsItsOwnersSummaryAndNoOneElses.
	"GET /api/device/state":  classDevice,
	"PUT /api/device/push":              classDevice,
	"DELETE /api/device/push":           classDevice,
	// The stale-notification sweep's device door (push_sweep.go): the tags
	// are judged under the device owner's principal (row-level security).
	"POST /api/device/push/stale-tags": classDevice,
	// An officer's draft on its phone decision card, as a draft_media phone
	// draws it (phone_draft_content.go): {id} names a card, read under the
	// device owner's principal (row-level security), the draft through it.
	"GET /api/device/decisions/{id}":                classDevice,
	"GET /api/device/decisions/{id}/media/{sha256}": classDevice,
	// The signed ask actions (device_actions.go): {id} names an ask, answered
	// under the device owner's principal (row-level security), and nothing
	// is done without a challenge THIS device asked for and signed.
	"POST /api/device/challenge":                          classDevice,
	// The signed message to the chief (device_chief_message.go): it names no
	// id; the chief is the device owner's.
	"POST /api/device/chief/message": classDevice,
	"POST /api/device/actions/attention/asks/{id}/answer": classDevice,
	"POST /api/device/actions/attention/asks/{id}/cancel": classDevice,
	// A connector request's signed Approve and Deny
	// (device_connector_actions.go): {id} names a request, decided under the
	// device owner's principal (row-level security), signed as the asks are.
	"POST /api/device/actions/connectors/requests/{id}/approve": classDevice,
	"POST /api/device/actions/connectors/requests/{id}/deny":    classDevice,
	"GET /api/push/vapid-public-key":                            classList,
	"POST /api/push/subscribe":                                  classList,
	"POST /api/push/unsubscribe":                                classList,
	"POST /api/push/stale-tags":                                 classList,
	"POST /account/push/test":                                   classList,
	"POST /account/push/{id}/remove":                            classParam,
	"POST /account/push/preferences":                            classList,
	// accounts PR 5: invite redemption and the password reset (tokens in form
	// fields, like the claim), and the admin pages.
	"GET /invite":      classPublic,
	"POST /invite":     classPublic,
	"GET /auth/reset":  classPublic,
	"POST /auth/reset": classPublic,

	"GET /admin/invites":                           classAdminOnly,
	"GET /admin/teams":                             classAdminOnly,
	"POST /admin/teams":                            classAdminOnly,
	"POST /admin/teams/{id}/members":               classAdminOnly,
	"POST /admin/teams/{id}/members/{user}/remove": classAdminOnly,
	"GET /admin/users":                             classAdminOnly,
	"POST /admin/invites":                          classAdminOnly,
	"POST /admin/invites/{id}/revoke":              classAdminOnly,
	"POST /admin/users/{id}/disable":               classAdminOnly,
	"POST /admin/users/{id}/enable":                classAdminOnly,
	"POST /admin/users/{id}/reset-link":            classAdminOnly,
	"POST /admin/users/{id}/role":                  classAdminOnly,
	"POST /admin/users/{id}/passkeys/delete":       classAdminOnly,
	"POST /admin/users/{id}/oidc/unlink":           classAdminOnly,
	// Instance branding's writes (branding.go, requireAdminRole): an admin's
	// session only, in either sign-in mode.
	"PUT /api/instance/branding":             classAdminOnly,
	"DELETE /api/instance/branding/logo":     classAdminOnly,
	"DELETE /api/instance/branding/app-icon": classAdminOnly,
	// The server's theme's save (theme.go, requireAdminRole).
	"PUT /api/instance/theme": classAdminOnly,
	// The page those two are set on (appearance.go, requireAdminRole).
	"GET /account/appearance": classAdminOnly,
	// The update page and its start (updates.go, requireAdminRole): the
	// server's own version, no person's row.
	"GET /account/update":         classAdminOnly,
	"POST /account/update":        classAdminOnly,
	"POST /account/update/cancel": classAdminOnly,
	// The error log's page (errors.go): the install's, admins only.
	"GET /errors": classAdminOnly,
	// The intake's page (error_reports.go): the server's, admins only.
	"GET /admin/error-reports": classAdminOnly,

	// Server-installed apps (admin_apps.go): an admin's page; the rotate and
	// uninstall name a server app by id, which no person owns.
	"GET /admin/apps":                 classAdminOnly,
	"POST /admin/apps":                classAdminOnly,
	"POST /admin/apps/{id}/rotate":    classAdminOnly,
	"POST /admin/apps/{id}/uninstall": classAdminOnly,
	// Account → Apps (account_apps.go): lists every server app (everyone's,
	// owned by no one) with the principal's OWN state; Hide and Show write
	// the principal's own grant row, keyed on its id.
	"GET /account/apps":            classList,
	"POST /account/apps/{id}/hide": classList,
	"POST /account/apps/{id}/show": classList,

	"GET /{$}":                   classList,
	"GET /agents":                classList,
	"GET /api/directories":       classList,
	"GET /api/openrouter/models": classList,
	// The chief sessions' model search (chief_session_llm.go): names no
	// object, reads the public catalogue; served only to the owner whose chief
	// the spend door serves (ChiefLLMOwner), 403 to anyone else.
	"GET /api/chief/openrouter-models":         classList,
	"GET /api/chief/openrouter-models/options": classList,
	"GET /connectors":                          classList,
	"GET /events":                              classList,
	// The browser telemetry relay (faro_relay.go): names no object; it
	// forwards the caller's own batch, rate-limited per user.
	"POST /telemetry/faro": classList,
	// The error log's browser door (errors.go): the poster's own report.
	"POST /telemetry/errors": classList,
	"GET /share":             classList,
	"GET /tasks":             classList,
	"GET /ui/nav/agents":     classList,
	// The ☰ button's waiting badge: a count over the caller's own entries
	// (agentsListEntries, as the list above).
	"GET /ui/nav/waiting": classList,
	// The sidebar as its own document (handleNavFrame): the caller's own nav,
	// its rows loaded by the partials above; it names no object.
	"GET /ui/nav/frame": classList,
	// The sidebar's Asks tab: the caller's own open asks, the Asks page's
	// read and visibility (asksCounted, nav_asks.go), naming no object.
	"GET /ui/nav/asks": classList,
	// Its Pages tab: the Pages list's own read (nav_pages.go), naming no
	// object; owner isolation is TestTheSidebarsPagesAreTheViewersOwn's.
	"GET /ui/nav/pages": classList,
	// The palette's server search (palette.go): a session route naming no
	// object — its live set is the caller's own entries; owner isolation is
	// pinned by TestThePaletteServerSearchIsOwnerScoped and focus's
	// TestSearchTitlesIsPerOwner.
	"GET /ui/palette/history": classList,
	// The palette's asks and pages search (palette_find.go): an id in ?q=
	// is looked up only among the caller's own asks (attention.Search names
	// the owner; askHasPage) and the pages their Pages screen lists (row-level
	// security); pinned by TestThePaletteFindsOnlyTheCallersAsksAndPages.
	"GET /ui/palette/find":         classList,
	"GET /ui/agents/repos":         classList,
	"GET /ui/chief/panel":          classList,
	"GET /ui/chief/threads/search": classList,
	// The fleet digest (fleet_digest.go): the caller's own fleet reader. The
	// drill-in's ?id= and the Fleet chat's about= are resolved only inside the
	// caller's own fleet (TestTheDigestIsTheOwnersOwnFleet).
	"GET /ui/chief/fleet":         classList,
	"GET /ui/chief/fleet/session": classList,
	"POST /ui/chief/fleet/chat":   classList,
	"GET /ui/connector-requests":  classList,
	"GET /ui/connectors":          classList,
	"GET /ui/connectors/new":      classList,
	"GET /ui/notifications":       classList,
	"GET /ui/tags":                classList,
	"GET /ui/tasks":               classList,
	"GET /ui/tasks/new":           classList,
	"GET /ui/tasks/review-count":  classList,
	"POST /chief/provision":       classList,
	"POST /connectors":            classList,
	"POST /tasks":                 classList,
	"POST /tasks/merge":           classList, // the form names A's task as the loser

	"DELETE /agents/{id}":           classParam,
	"DELETE /connector-grants/{id}": classParam,
	// A shared approval (0043) is named by id; A's is the object.
	"DELETE /connector-standing-grants/{id}":   classParam,
	"DELETE /connectors/{name}":                classParam,
	"DELETE /tasks/{id}":                       classParam,
	"DELETE /tasks/{id}/comments/{cid}":        classParam,
	"DELETE /tasks/{id}/tags/{tag}":            classParam,
	"GET /agents/{name}":                       classParam,
	"GET /agents/{name}/logs/stream":           classParam,
	"GET /agents/{name}/terminal":              classParam,
	"GET /agents/{name}/terminal/ws":           classParam,
	"GET /agents/{name}/ws":                    classParam,
	"GET /tasks/{id}":                          classParam,
	"GET /tasks/{id}/attachments/{aid}":        classParam,
	"GET /ui/agents/{id}/header":               classParam,
	"GET /ui/focus/history":                    classParam,
	"GET /ui/agents/{id}/status":               classParam,
	"GET /ui/agents/{name}/chat-log":           classParam,
	"GET /ui/dispatch-card":                    classParam,
	"GET /ui/ask-cards":                        classParam, // by id, as the viewer (Attention.Get under RLS, then askHasPage)
	"GET /ui/agents/{name}/task":               classParam,
	"GET /ui/agents/{name}/open-button":        classParam, // by name, as the viewer (GetByName, then the pages store)
	"GET /ui/agents/{name}/session-pages":      classParam,
	"GET /ui/agents/{name}/session-asks":       classParam, // by name, as the viewer (GetByName, then the asks store, which names the owner)
	"GET /ui/connectors/{name}/rotate":         classParam,
	"GET /ui/tasks/{id}/card":                  classParam,
	"GET /ui/tasks/{id}/edit":                  classParam,
	"PATCH /tasks/{id}/status":                 classParam,
	"POST /agents/sessions/{sid}/read":         classParam,
	"POST /agents/{id}/model":                  classParam,
	"POST /agents/{id}/name":                   classParam,
	"POST /agents/{id}/outcome/dismiss":        classParam,
	"POST /agents/{id}/sessions":               classParam,
	"POST /agents/{id}/sessions/{sid}/default": classParam,
	// The chief's primary and side chats (chief_chats.go): A's chief, A's chat.
	"POST /agents/{id}/sessions/side":              classParam,
	"POST /agents/{id}/sessions/fresh-primary":     classParam,
	"POST /agents/{id}/sessions/primary-model":     classParam,
	"POST /agents/{id}/sessions/{sid}/continue":    classParam,
	"POST /agents/{id}/sessions/{sid}/fallback":    classParam,
	"POST /agents/{id}/sessions/{sid}/switch-back": classParam,
	"POST /agents/{id}/sessions/{sid}/archive":     classParam,
	"POST /agents/{id}/sessions/{sid}/unarchive":   classParam,
	"POST /agents/{id}/sessions/{sid}/rename":      classParam,
	"GET /ui/agents/{name}/chat-context":           classParam,
	"POST /ui/agents/{name}/chat-presence":         classParam,
	"POST /agents/{id}/start":                      classParam,
	"POST /agents/{id}/stop":                       classParam,
	"POST /agents/{id}/wake":                       classParam,
	"POST /agents/waiting-starts/{id}/cancel":      classParam,
	"POST /connectors/{name}/rotate":               classParam,
	"POST /tasks/{id}/comments":                    classParam,
	"POST /tasks/{id}/edit":                        classParam,
	"POST /tasks/{id}/complete":                    classParam,
	"POST /tasks/{id}/attachments":                 classParam,
	"POST /tasks/{id}/tags":                        classParam,
	"POST /tasks/{id}/start-agent":                 classParam,
	"POST /ui/connector-grants/{id}/rerun":         classParam,
	"POST /ui/connector-requests/{id}/approve":     classParam,
	"POST /ui/connector-requests/{id}/deny":        classParam,
	// A failed reference write's Retry and Dismiss (0076): {id} is A's
	// reference, {wid} A's write on it (fill).
	"POST /tasks/{id}/ref-writes/{wid}/retry":   classParam,
	"POST /tasks/{id}/ref-writes/{wid}/dismiss": classParam,
	// Move one of your own tasks into a team (team sharing 4.3): {id} is A's
	// task, the form's team is A's team.
	"POST /tasks/{id}/move": classParam,

	"DELETE /api/tasks/{id}":                   classAdmin,
	"DELETE /api/tasks/{id}/comments/{cid}":    classAdmin,
	"GET /api/agents":                          classAdmin,
	"GET /api/agents/{name}/account-failovers": classAdmin,
	"GET /api/agents/{name}/messages":          classAdmin,
	"GET /api/projects":                        classAdmin,
	"GET /api/sessions/{id}/tasks":             classAdmin,
	"GET /api/tags":                            classAdmin,
	"GET /api/tasks":                           classAdmin,
	"GET /api/tasks/{id}":                      classAdmin,
	"PATCH /api/tasks/{id}":                    classAdmin,
	"PATCH /api/tasks/{id}/status":             classAdmin,
	"POST /api/agents/{name}/messages":         classAdmin,
	// Chief replacement (chief_replace.go), hook tier, acting as the caller.
	"POST /api/chief/replace": classAdmin,
	"POST /api/tasks":         classAdmin,
	// Session routing (0021): a mirrored session's answer, on the hook tier
	// (requireArmedHookToken), acting as the route's owner.
	"POST /api/routes/{id}/reply": classAdmin,
	// A thread a mirrored session started (thread_routes.go): route reply's
	// door, acting as the owner.
	"POST /api/plugin-threads": classAdmin,
	// A pull request a session authored (pr_routes.go): route reply's door,
	// acting as the owner.
	"POST /api/pr-sessions": classAdmin,
	// …and the read over those rows (handlePRSessionList), on the same door;
	// row-level security answers B's query with B's rows only.
	"GET /api/pr-sessions": classAdmin,
	// Retrying an unconfirmed plugin message (plugin_retry.go), hook tier, as its owner.
	"POST /api/plugins/messages/{id}/retry": classAdmin,
	// Binding a plugin to a builtin officer (plugin_outbound.go), hook tier, as its owner.
	"PUT /api/plugins/{id}/deliver-to": classAdmin,
	// Approved content sets (content_sets.go), hook tier, as their owner.
	"POST /api/plugins/{plugin}/content-sets": classAdmin,
	"GET /api/content-sets":                   classAdmin,
	// The owner's read of their post metrics (plugin_post_metrics.go), the
	// same door: the store reads only the principal's own rows.
	"GET /api/post-metrics": classAdmin,
	"POST /api/content-entries/{id}/media":    classAdmin,
	// Auto-approval policies (content_policies.go), hook tier, as their
	// owner: the store reads and writes only the principal's own policies.
	"POST /api/plugins/{plugin}/content-policies": classAdmin,
	"GET /api/content-policies":                   classAdmin,
	"POST /api/content-policies/{id}/disable":     classAdmin,
	// The agent door of content sets (content_policies.go): the agent's own
	// token, its chain read under its owner's principal; another owner's
	// entry is the same 404 (TestOnlyTheAuthoringAgentBindsItsPinnedMedia).
	"POST /agent/content-sets/{plugin}":      classAgentToken,
	"POST /agent/content-entries/{id}/media": classAgentToken,
	// The built-in officer store's admin API (officer_admin.go): hook tier
	// (personal token: its owner; shared hook token: the operator), every
	// store call naming the caller's owner and under its principal.
	// `muster agent rm` (agent_rm.go): hook tier, as its owner — the row is
	// read and destroyed under the caller's principal.
	"DELETE /api/agents/{name}":                            classAdmin,
	"GET /api/officers/types":                              classAdmin,
	"GET /api/officers/types/{key}":                        classAdmin,
	"PUT /api/officers/types/{key}":                        classAdmin,
	"DELETE /api/officers/types/{key}":                     classAdmin,
	"GET /api/officers/defs":                               classAdmin,
	"PUT /api/officers/defs/{officer}":                     classAdmin,
	"PUT /api/officers/defs/{officer}/ask-contract":        classAdmin,
	"DELETE /api/officers/defs/{officer}":                  classAdmin,
	"GET /api/officers/defs/{officer}/items":               classAdmin,
	"POST /api/officers/defs/{officer}/items":              classAdmin,
	"POST /api/officers/defs/{officer}/items/{id}/resolve": classAdmin,
	"GET /api/officers/defs/{officer}/schedules":           classAdmin,
	// The Lander (lander.go): the operator's alone. Every other owner gets the
	// same 404 as on a server without one (TestTheLanderIsItsOwnersAlone drives
	// both with one configured).
	"GET /api/lander":                       classAdmin,
	"GET /api/lander/changes/{pr}":          classAdmin,
	"POST /api/lander/changes":              classAdmin,
	"POST /api/lander/changes/{pr}/hold":    classAdmin,
	"POST /api/lander/stop":                 classAdmin,
	"POST /api/lander/reviews/claim":        classAdmin,
	"POST /api/lander/reviews/{id}/verdict": classAdmin,
	// Scheduled host jobs (hostjobs.go): requireArmedHookToken, as the caller.
	"GET /api/host-jobs":                                               classAdmin,
	"GET /api/host-jobs/{name}/runs":                                   classAdmin,
	"POST /api/host-jobs/{name}/run":                                   classAdmin,
	"POST /api/host-jobs/{name}/pause":                                 classAdmin,
	"POST /api/host-jobs/{name}/resume":                                classAdmin,
	"DELETE /api/host-jobs/{name}":                                     classAdmin,
	"GET /api/officers/defs/{officer}/usage":                           classAdmin,
	"GET /api/officers/defs/{officer}/scoreboard":                      classAdmin,
	"POST /api/officers/defs/{officer}/scoreboard/baseline":            classAdmin,
	"PUT /api/officers/defs/{officer}/schedules/{name}":                classAdmin,
	"DELETE /api/officers/defs/{officer}/schedules/{name}":             classAdmin,
	"GET /api/officers/defs/{officer}/contacts":                        classAdmin,
	"GET /api/officers/defs/{officer}/contacts/{venue}/{handle}":       classAdmin,
	"PUT /api/officers/defs/{officer}/contacts/{venue}/{handle}/flags": classAdmin,
	"DELETE /api/officers/defs/{officer}/contacts/{venue}/{handle}":    classAdmin,
	"POST /api/tasks/{id}/comments":                                    classAdmin,
	// Officers declared in the database (0136, officer_declared.go): the
	// caller's own; {officer} is A's def, which declares no runtime, so A's
	// own answer is 409 and the ghost's (and B's) 404.
	"GET /api/officers/declared":                   classAdmin,
	"POST /api/officers/declared":                  classAdmin,
	"GET /api/officers/declared/{officer}":         classAdmin,
	"PUT /api/officers/declared/{officer}":         classAdmin,
	"DELETE /api/officers/declared/{officer}":      classAdmin,
	"POST /api/officers/declared/{officer}/pause":  classAdmin,
	"POST /api/officers/declared/{officer}/resume": classAdmin,
	"GET /api/officers/runtime-options":            classAdmin,
	// The machine job API (jobs.go): the service tier, acting as user 1.
	"GET /api/jobs/{id}": classAdmin,
	"POST /api/jobs":     classAdmin,
	// Claude account usage (cc_usage.go): the service tier as user 1, or a
	// personal token (account-usage or full) as its owner; owner-scoped reads.
	"GET /api/cc-accounts/usage": classAdmin,

	"DELETE /agent/approvals/{id}": classAgentToken,
	"GET /agent/approvals/{id}":    classAgentToken,
	"GET /agent/muster":            classAgentToken,
	"GET /agent/task":              classAgentToken,
	"PATCH /agent/task/status":     classAgentToken,
	"POST /agent/approvals":        classAgentToken,
	"POST /agent/blocked":          classAgentToken,
	// An officer instance's workspace image for an ask (officers.go): its own
	// token decides the officer; any other agent is refused.
	"POST /agent/officer/ask-images": classAgentToken,
	// A locked officer instance fetching a file attached in a person's chat
	// (officer_chat_files.go): its own token, then a credential scoped to
	// that file and that chat of its own officer; anything else is 404.
	"GET /agent/officer/chat-files/{id}": classAgentToken,
	// A dispatched agent's ask attachment (ask_media.go): stored as the
	// agent's owner's own upload; it names no object.
	"POST /agent/ask-attachments": classAgentToken,
	"POST /agent/work":            classAgentToken,
	"POST /agent/task/comment":    classAgentToken,

	"/connect/{connector}/{host}/{path...}": classConnect,
	"GET /agent/connectors":                 classConnect,
	"GET /agent/connectors/{name}":          classConnect,
	"POST /agent/connectors/{name}/request": classConnect,
	"POST /mcp":                             classConnect,
	"GET /mcp/ready":                        classConnect,
	"POST /llm/v1/messages":                 classConnect,
	"POST /llm/v1/responses":                classConnect,
	// Refused 404 for every caller, before any credential is read.
	"/llm/": classPublic,

	// The mirrored terminal names its object in the QUERY (?host=&session=),
	// and fill() puts A's mirrored host there. The tunnel door is public to
	// the principal walk (only a mirror token opens it): B's credentials must
	// open nothing on it and leak nothing.
	"GET /mirror/connect": classPublic,
	// The AskUserQuestion hook's door: like the tunnel, a mirror token only.
	"POST /mirror/ask": classPublic,
	// `muster host join` (host_join.go): an attempt is anonymous until an
	// owner approves it; the wait reads only by the machine's own binding.
	"POST /mirror/join":        classPublic,
	"POST /mirror/join/wait":   classPublic,
	"POST /mirror/join/cancel": classPublic,
	// Account → Hosts: an owner's (admin's) session only.
	"GET /account/hosts":              classAdminOnly,
	"POST /account/hosts/add":         classAdminOnly,
	"POST /account/hosts/add/approve": classAdminOnly,
	"POST /account/hosts/add/deny":    classAdminOnly,
	"POST /mirror/mcp":                classMirrorHost,
	// A session's ask attachment, sent by its host (ask_media.go): the host's
	// token, a session it lists; it names no object.
	"POST /mirror/ask-attachments":   classMirrorHost,
	"POST /mirror/pages/{id}/assets": classMirrorHost,
	// …and its take-back (the host owner's own upload, by id, under row-level
	// security; mirror_mcp_pg_test-style refusal walked in ask_media_mirror_pg_test.go).
	"DELETE /mirror/ask-attachments/{id}": classMirrorHost,
	"GET /mirror/host":                    classMirrorHost,
	// A machine's request for a narrow key and its collect (token_request.go):
	// the request is in memory, keyed by the presenting mirror token and the
	// requester's secret.
	"POST /mirror/token-requests":              classMirrorHost,
	"POST /mirror/token-requests/{id}/collect": classMirrorHost,
	"GET /mirror/terminal":                     classMirror,
	"GET /mirror/terminal/ws":                  classMirror,

	// Browser flows (0012). The page and its forms are the session tier; the
	// JSON API is a personal token only; the runner door is a runner token
	// only. Each names A's job (or A's runner token) by id.
	"GET /flows":                            classList,
	"POST /flows/runner-tokens":             classList,
	"POST /flows/jobs/{id}/cancel":          classParam,
	"POST /flows/runner-tokens/{id}/revoke": classParam,
	// Running a task by hand from the page is an admin's (requireAdminRole,
	// operator decision 2026-11-18); connecting one's own browser is not.
	"POST /flows/jobs": classAdminOnly,
	// An agent's request is decided by its owner only (PR 4).
	"POST /flows/requests/{id}/approve": classParam,
	"POST /flows/requests/{id}/deny":    classParam,
	"GET /api/flows/jobs":               classAPIToken,
	"GET /api/flows/jobs/{id}":          classAPIToken,
	"POST /api/flows/jobs":              classAPIToken,
	"POST /api/flows/jobs/{id}/cancel":  classAPIToken,
	"POST /runner/flows/claim":          classRunner,
	"POST /runner/flows/{id}/heartbeat": classRunner,
	"POST /runner/flows/{id}/result":    classRunner,

	// Plugins (0015). The page and its forms are the session tier and the
	// revoke names A's plugin by id; the message route is a plugin token only
	// and names no object (a message lands in the token owner's own rows).
	"GET /plugins":  classList,
	"POST /plugins": classList,
	// A viewer hand-off (plugin_handoffs.go) names its plugin and window in the
	// BODY, not the path, so the walk's A-ids never reach it: another owner's
	// plugin and host are refused by TestAHandoffNamesOnlyTheOwnersPluginAndWindow.
	"POST /plugin-handoffs": classList,
	// An app tab's page and its alive poll (plugin_app.go) name A's plugin by
	// id: B's session gets the one 404 (liveAppPlugins reads the principal's
	// own rows; TestTheAppPageIsTheOwnersAlone).
	"GET /apps/{id}":            classParam,
	"GET /ui/apps/{id}/alive":   classParam,
	"POST /plugins/{id}/revoke": classParam,
	// Checks replies on an existing plugin names A's plugin by id: B's session
	// must get the ghost's 404 (row-level security).
	"POST /plugins/{id}/draft-checks": classParam,
	"POST /plugins/{id}/deliver-to":   classParam,
	// Files tasks on an existing plugin (0167) names A's plugin by id: B's
	// session must get the ghost's 404 (row-level security).
	"POST /plugins/{id}/tasks": classParam,
	// Whether the chief may choose sessions names A's plugin by id: B's session
	// must get the ghost's 404 (the store's owner filter).
	"POST /plugins/{id}/chief-judges": classParam,
	// Threads and Trusted senders (0196) name A's plugin by id: B's session
	// must get the ghost's 404 (the store's owner filter).
	"POST /plugins/{id}/threads":         classParam,
	"POST /plugins/{id}/trusted-senders": classParam,
	// Post metrics (0247) names A's plugin by id: B's session must get the
	// ghost's 404 (the store's owner filter).
	"POST /plugins/{id}/post-metrics": classParam,
	// A plugin's chief instructions (0141): the toggle and the approval name
	// A's plugin by id; B's session must get the ghost's 404 (row-level
	// security and the store's owner filter).
	"POST /plugins/{id}/chief-extension":            classParam,
	"POST /plugins/{id}/autostart":                  classParam,
	"POST /plugins/{id}/approve-chief-instructions": classParam,
	// A pairing request's decisions name it by id; another owner's is the
	// ghost's 404 (row-level security).
	"POST /plugins/pair/{id}/approve": classParam,
	"POST /plugins/pair/{id}/deny":    classParam,
	// The pairing door: no credential (the request) or a poll secret no walker
	// holds (the poll).
	"POST /plugin/v1/pair":             classPublic,
	"GET /plugin/v1/pair/{request_id}": classPublic,
	// An outbound draft's medium, its owner's (row-level security).
	"GET /plugins/drafts/{id}/media/{n}": classParam,
	// Routing rules (routing_rules.go, 0107): the page lists the caller's own
	// rules; each write names a rule by id, and another owner's is not found.
	// The usage page reads the caller's own telemetry rows only.
	"GET /rules":               classList,
	"POST /rules/{id}/disable": classParam,
	"POST /rules/{id}/enable":  classParam,
	"POST /rules/{id}/delete":  classParam,
	"GET /usage":               classList,
	"GET /answers":             classList,
	// The morning report (morning_report.go): the caller's own report; a
	// date names a day, not an object, and is read under row-level security.
	"GET /morning":        classList,
	"GET /morning/{date}": classList,
	// The Work report's page (fleet_report_read.go): the caller's own
	// sessions, read under their principal as the chief's tool reads them.
	"GET /fleet-report": classList,
	// Pins (0017): the form names A's agent as agent_id. B's pin of it is
	// refused (the owner trigger) and B's unpin deletes only B's rows; A's
	// seeded pins are in the snapshot, so either reaching A's would show.
	"POST /agents/pins":        classList,
	"POST /agents/pins/delete": classList,
	// Session tags (internal/sessiontags): pins' shape. The form (the list's
	// query) names A's agent as agent_id: B's add is refused as no such agent
	// (the owner trigger, as a ghost's), B's remove deletes only B's rows, and
	// B's read is B's own (none); A's seeded tags spell the canary and are in
	// the snapshot, so either reaching A's would show.
	"GET /sessions/tags":         classList,
	"POST /sessions/tags":        classList,
	"POST /sessions/tags/delete": classList,
	// A mirrored session's name (session_names.go): addressed by
	// host=&session=&window=, which B's hub does not list — B's post is a 404,
	// as for a ghost.
	"POST /sessions/name": classMirror,
	// "Keep the name" (name_drift.go): the form names A's agent as
	// agent_id; B's post is a 404, as for a ghost, and writes nothing.
	"POST /sessions/name/drift-dismiss": classList,
	// The send queue (0019): the queue form, the list and the plain confirm
	// page name A's mirrored window; Cancel, Retry and Delete name A's queued
	// message by id.
	// Each must answer B exactly as for a ghost, and A's queued message (its
	// body carries the canary) is in the snapshot.
	"GET /send-queue":              classMirror,
	"POST /send-queue":             classMirror,
	"POST /send-queue/{id}/cancel": classParam,
	"POST /send-queue/{id}/retry":  classParam,
	// Delete of a finished message (A's seeded message is queued, so A's own
	// control is refused 409 and nothing of A's is removed; B's is 404).
	"POST /send-queue/{id}/delete": classParam,
	// The Retry's plain confirm page form (a stale Retry with no script).
	"POST /send-queue/{id}/retry/confirm": classParam,
	// Send now of a queued message, and its plain confirm page's form.
	"POST /send-queue/{id}/send-now":         classParam,
	"POST /send-queue/{id}/send-now/confirm": classParam,
	// Edit of a queued message (it holds A's message), its Save and Cancel,
	// and the plain confirm pages' forms for a stale Edit and Save.
	"POST /send-queue/{id}/edit":              classParam,
	"POST /send-queue/{id}/edit/confirm":      classParam,
	"POST /send-queue/{id}/edit/save":         classParam,
	"POST /send-queue/{id}/edit/save/confirm": classParam,
	"POST /send-queue/{id}/edit/cancel":       classParam,
	"POST /send-queue/confirm":                classMirror,
	"POST /plugin/v1/messages":                classPlugin,
	// Who the presented plugin token is: it names nothing, and answers only
	// the token's own plugin and owner.
	"GET /plugin/v1/self": classPlugin,
	// A hand-off redeem names a code, which RLS and the plugin id confine.
	"POST /plugin/v1/handoffs/redeem": classPlugin,
	"POST /plugin/v1/shares/check":    classPlugin,
	// The gateway's chat tokens and closes name a preview id, which the
	// token's own owner's RLS confines (preview_chat.go).
	"POST /plugin/v1/preview-chat/tokens": classPlugin,
	"POST /plugin/v1/preview-chat/close":  classPlugin,
	// The knock notification and its withdrawal (plugin_notify.go): they name
	// a ref in the token's own plugin's tag, and push to the token's owner.
	"POST /plugin/v1/notify":         classPlugin,
	"DELETE /plugin/v1/notify/{ref}": classPlugin,
	// A server app's owners/check (plugin_server.go): it names subjects, which
	// the app's own id confines; answered for no one else's.
	"POST /plugin/v1/owners/check": classPlugin,
	// Reply drafts (PR C): the owner's decisions name A's draft by id; the
	// plugin's claim names nothing (it leases the token owner's own drafts) and
	// its result names A's draft — which B's plugin must not settle.
	"POST /plugins/drafts/{id}/approve":          classParam,
	"POST /plugins/drafts/{id}/reject":           classParam,
	"POST /plugins/drafts/{id}/retry":            classParam,
	"POST /plugins/outreach-batches/{id}/decide": classParam,
	"POST /plugins/messages/{id}/retry":          classParam,
	"POST /plugin/v1/drafts/claim":               classPlugin,
	"POST /plugin/v1/drafts/{id}/result":         classPlugin,
	"POST /plugin/v1/drafts/{id}/renew":          classPlugin,
	// The pre-approval check (draft_checks): the listing names nothing (the
	// token owner's own plugin's drafts) and the verdict names A's draft — which
	// B's plugin must not decide (CheckDraft joins the draft to its plugin).
	"GET /plugin/v1/drafts/checks":                              classPlugin,
	"POST /plugin/v1/drafts/{id}/check":                         classPlugin,
	"POST /plugin/v1/drafts/{id}/media":                         classPlugin,
	"GET /plugin/v1/content-entries/{id}/media/{n}":             classPlugin,
	"GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}": classPlugin,
	// approved content sets (content_sets.go, content_sets_ui.go); the
	// owner's API routes are classed with the other hook-tier routes above
	"POST /plugins/content-sets/{id}/decide":       classParam,
	"POST /plugins/content-sets/{id}/suspend":      classParam,
	"POST /plugins/content-entries/{id}/veto":      classParam,
	"POST /plugins/content-templates/{id}/suspend": classParam,
	"POST /plugins/content-templates/{id}/resume":  classParam,
	"GET /plugins/content-entries/{id}/media/{n}":  classParam,
	// An entry's detail (content_entry_detail.go): A's entry by id; B's
	// session reads it as the ghost's 404.
	"GET /plugins/content-entries/{id}": classParam,
	// Auto-approval policies' page and its forms (content_policies.go): the
	// page lists the reader's own; A's policy by id is B's 404.
	"GET /plugins/content-policies":               classList,
	"POST /plugins/content-policies/{id}/enable":  classParam,
	"POST /plugins/content-policies/{id}/disable": classParam,
	// A plugin's chief instructions (0141): it names nothing — the token's
	// own plugin's one section (TestAnotherOwnersChiefSectionNeverRenders).
	"PUT /plugin/v1/chief/instructions": classPlugin,
	// The plugin's keyed task (plugin_tasks.go): it names a key, never an id;
	// B's plugin finds only B's tasks by it (row-level security).
	"POST /plugin/v1/tasks": classPlugin,
	// Plugin task references (plugin_task_refs.go): the listing names a
	// namespace and the claim names nothing — both see only the token owner's
	// rows (row-level security) and the claim only this plugin's writes; the
	// result names A's write by id, which B's plugin must not settle (404).
	"GET /plugin/v1/tasks":                    classPlugin,
	"POST /plugin/v1/task-writes/claim":       classPlugin,
	"POST /plugin/v1/task-writes/{id}/result": classPlugin,
	// A stamped direct reply (owner_replies.go): it names A's message by id,
	// which B's plugin must not settle (404, as a missing one).
	"POST /plugin/v1/messages/{id}/owner-answered": classPlugin,
	// An officer's read-backs (plugin_readbacks.go): the claim names nothing
	// and sees only this plugin's rows; the answer names A's read-back by id,
	// which B's plugin must not answer (404, as a missing one).
	"POST /plugin/v1/readbacks/claim":       classPlugin,
	"POST /plugin/v1/readbacks/{id}/answer": classPlugin,
	// Post-metric reads (plugin_post_metrics.go): the claim names nothing and
	// sees only this plugin's rows; the answer names A's read by id, which B's
	// plugin must not answer (404, as a missing one).
	"POST /plugin/v1/post-metrics/claim":       classPlugin,
	"POST /plugin/v1/post-metrics/{id}/answer": classPlugin,

	// The mirrored rendered view (tunnel v2) addresses its session like the
	// mirrored terminal above (?host=&session=); the
	// send carries host and session in its FORM, which fill() also sets.
	"GET /mirror/view": classMirror,
	// A session view's Preview button (plugin_chip.go): the window's counts,
	// addressed like the view (?host=&session=&window=), read from the hub's
	// OWNER-SCOPED host list. NOT an object route (namesObject): it answers an
	// empty 200 alike for a window with nothing to preview, one it does not
	// list and one of another owner's, by design — so it cannot tell A's
	// window from a ghost even to A, and the walk holds it to the stricter
	// rule instead: no identifier of A's in an outsider's answer.
	"GET /ui/mirror/preview-button": classMirror,
	// Its panel's Pages tab: the same address; the pages are the viewer's
	// own rows (the store's row-level security), and an outsider's request
	// for A's window answers the empty list, as one for a ghost does.
	"GET /ui/mirror/session-pages": classMirror,
	// Its Asks tab: the same address; the asks are the viewer's own (the
	// store names the owner), and an outsider's request answers the empty
	// list.
	"GET /ui/mirror/session-asks": classMirror,
	"GET /mirror/view/ws":         classMirror,
	"POST /mirror/view/send":      classMirror,
	// The Terminal view's composer: the same handler, the same form fields.
	"POST /mirror/terminal/send": classMirror,
	// Drag-to-scroll: the same address fields, plus `lines`.
	"POST /mirror/terminal/scroll": classMirror,
	// A send that came back from a sign-in as a GET: the address is in the query.
	"GET /mirror/view/send":     classMirror,
	"GET /mirror/terminal/send": classMirror,
	// The plain confirm page's form: the same address fields, plus `kind`.
	"POST /mirror/confirm-send": classMirror,
	// AskUserQuestion (mirror_ask.go): the live region (address in the query)
	// and the answers (address in the form, plus the call's tool id).
	"GET /mirror/view/asks":         classMirror,
	"POST /mirror/view/ask":         classMirror,
	"POST /mirror/view/ask/cancel":  classMirror,
	"POST /mirror/view/ask/message": classMirror,
	// An opencode ask's answer (attention_opencode.go): addressed by the
	// window's host and session in the form, like a send.
	"POST /asks/opencode/answer": classMirror,
	// The Rendered view composer's `/` and `:` menu data: the same address in
	// the query; B asking for A's window's catalog must 404 before the plugin.
	"GET /mirror/view/complete": classMirror,
	// An opened subagent card's steps: the same address in the query, plus
	// the agent id.
	"GET /mirror/view/subagent": classMirror,
	// The view's chief mode (view_chief.go): addressed by the window like a
	// send (form for the POST, query for the GETs). B naming A's window must
	// 404 before anything is stored or read.
	"POST /mirror/view/chief":    classMirror,
	"GET /mirror/view/chief":     classMirror,
	"GET /mirror/view/chief/log": classMirror,
	// A succession of a view's session (succession.go): its read and the
	// card's tap, both naming the window by its address (mirrorEntry).
	"GET /mirror/view/successor": classMirror,
	"POST /mirror/view/proposal": classMirror,
	// A proposal read by id (an ended session's view): the principal's own row.
	"GET /mirror/view/proposal": classMirror,
	// Suggested replies (suggest.go): the window's set (address in the query)
	// — B naming A's window must 404; the toggle is the caller's own row (list).
	"GET /mirror/view/suggest": classMirror,
	"POST /account/suggest":    classList,
	// The chief's on/off switch (chief_toggle.go): the caller's own row, and
	// the caller's own chief (list).
	"POST /account/chief": classList,
	// Runs on (chief_host.go): the caller's own row and own hosts (list).
	"POST /account/chief/host": classList,
	// "Show tmux sessions" (notify_prefs.go): the caller's own
	// row (list).
	"POST /account/notifications/tmux": classList,
	// "Start notification titles with the tmux name" (notify_prefs.go): the
	// caller's own row (list).
	"POST /account/notifications/codename": classList,
	"POST /account/pages/agent-share":      classList,
	// "Let sessions answer routed requests without confirming"
	// (route_reply_pref.go): the caller's own row (list).
	"POST /account/sessions/route-reply": classList,
	// The chip row's reports (numbers only): the window's address in the
	// form — B naming A's window must 404.
	"POST /mirror/view/suggest/event": classMirror,
	// A message to an agent as a form post, and the GET it can come back as.
	"POST /agents/{name}/send": classParam,
	"GET /agents/{name}/send":  classParam,
	// The attention queue (0025). The page, its live list and the badge name
	// no object (each reads the caller's own queue); the answer and dismiss
	// forms name A's ask by id.
	"GET /asks":        classList,
	"GET /asks/items":  classList,
	"GET /asks/drafts": classList,
	// The Asks History page (asks_history.go): the caller's own.
	"GET /asks/history": classList,
	// The Log tab's panel reads the caller's own asks (row-level security;
	// TestTheAskLogReadsAreTheCallersOwn drives B against A's rows).
	"GET /asks/log": classList,
	// A session page's asks badge names its asker by query (?from=agent:): A's
	// agent's asks, never B's view of them. The tap route names an item by key.
	"GET /asks/asker":      classParam,
	"GET /asks/open/{key}": classParam,
	// An ask's own page names A's ask by id (row-level security, and an
	// explicit owner check).
	"GET /asks/asks/{id}": classParam,
	// An ask's attachment (ask_media.go): A's ask by id, and A's upload it
	// carries by its public id — row-level security on the ask, an explicit
	// owner-or-team check, and only an upload the ask names.
	"GET /asks/asks/{id}/attachments/{upload}": classParam,
	"GET /asks/badge":                          classList,
	"POST /asks/asks/{id}/answer":              classParam,
	"POST /asks/asks/{id}/cancel":              classParam,
	// A step-up card's passkey decision (stepup_web_confirm.go): A's card by
	// id — row-level security, and the pending decision's own owner check.
	"POST /asks/asks/{id}/stepup/passkey/options": classParam,
	"POST /asks/asks/{id}/stepup/passkey/verify":  classParam,
	// An unconfirmed answer delivery's Retry (migration 0031): one of the
	// caller's asks by id, under row-level security.
	"POST /asks/asks/{id}/redeliver": classParam,
	// A scheduled job's notice's buttons (hostjobs_notice.go): one of the
	// caller's items by id, its job found through the run that recorded it —
	// both under row-level security, and the item's owner checked.
	"POST /asks/asks/{id}/job": classParam,
	// A row's Stop on the chief's slots card (chief_slots_card.go): the
	// caller's own open card by id (row-level security and its owner checked)
	// and an agent of the caller's own chief budget.
	"POST /asks/chief-slots/{ask}/agents/{id}/stop": classParam,
	// The Lander's page and its buttons (lander_page.go): the operator's
	// alone, 404 to everyone else.
	"GET /lander":        classList,
	"GET /lander/live":   classList,
	"POST /lander/do":    classList,
	"POST /lander/allow": classList,
	// Account → Scheduled jobs' Pause / Resume (hostjobs_account.go): one of
	// the caller's jobs by id, under row-level security, its owner checked.
	"POST /account/jobs/{id}": classParam,
	// A session wake's Retry delivery (migration 0177): one of the caller's
	// wakes by id, under row-level security.
	"POST /asks/wakes/{id}/retry": classParam,
	// The Asks page's OLD address (asks_legacy.go): its GETs redirect (no
	// object read); its form routes are the /asks routes' own handlers.
	"GET /attention":                                     classList,
	"GET /attention/{rest...}":                           classParam,
	"POST /attention/asks/{id}/answer":                   classParam,
	"POST /attention/asks/{id}/cancel":                   classParam,
	"POST /attention/asks/{id}/stepup/passkey/options":   classParam,
	"POST /attention/asks/{id}/stepup/passkey/verify":    classParam,
	"POST /attention/asks/{id}/redeliver":                classParam,
	"POST /attention/asks/{id}/job":                      classParam,
	"POST /attention/opencode/answer":                    classMirror,
	"POST /attention/wakes/{id}/retry":                   classParam,
	"POST /attention/chief-slots/{ask}/agents/{id}/stop": classParam,
	// A waiting window's Done (asks_inline.go): the window is the session's
	// own, read as it (waitingSessions); another's key is not found.
	"POST /asks/sessions/done": classList,
	// A stalled row's Dismiss (asks_inline.go): the episode read under the
	// session's row-level security and checked to be its own.
	"POST /asks/episodes/{id}/dismiss": classParam,
	// Dictation (transcribe.go) names no object: it turns the caller's recording
	// into text for the caller and reads or writes no row.
	"POST /transcribe": classList,
	// File attachments (uploads.go). The upload names no object (it creates the
	// caller's own); the owner's view and the revoke name A's upload by its
	// public id; the signed link is public — its HMAC is the credential, which
	// no walker holds (sideEffectControlled).
	"POST /uploads":             classList,
	"GET /uploads/{id}/file":    classParam,
	"POST /uploads/{id}/revoke": classParam,
	"GET /f/{id}":               classPublic,
	// Shareable pages (pages.go). The owner's screen lists the caller's pages;
	// a page, the owner's view of it, a version's content and the writes —
	// the owner's own responses from that view included — name A's page (and
	// link, version) by id. The four share-link routes are public:
	// the token in the path is the credential, which no walker holds
	// (sideEffectControlled).
	"GET /pages":      classList,
	"GET /pages/{id}": classParam,
	// A team's manager pages (phase 2a): {id} is a team A manages.
	"GET /teams/{id}":                        classParam,
	"POST /teams/{id}/members":               classParam,
	"POST /teams/{id}/members/{user}/remove": classParam,
	// Account -> Teams (phase 2b.1): the caller's own teams (list), and the
	// notify switch of a team {id} A is a member of (param).
	"GET /account/teams":              classList,
	"POST /account/teams/{id}/notify": classParam,
	// A team's officers (phase 3): {id} is a team A manages, {key} and
	// {officer} A's team's type and officer.
	"GET /teams/{id}/officers":                 classParam,
	"POST /teams/{id}/officers/types/{key}":    classParam,
	"POST /teams/{id}/officers/defs/{officer}": classParam,
	"GET /teams/{id}/chief":                    classParam,
	"POST /teams/{id}/chief/provision":         classParam,
	"POST /teams/{id}/chief/stop":              classParam,
	"POST /teams/{id}/chief/restart":           classParam,
	// A team's connector requests (slice 4.8): {id} is a team A manages,
	// {grant} one of that team's requests.
	"GET /teams/{id}/connectors":                             classParam,
	"POST /teams/{id}/connectors/{grant}/approve":            classParam,
	"POST /teams/{id}/connectors/{grant}/deny":               classParam,
	"POST /teams/{id}/connectors/standing/{standing}/revoke": classParam,
	"POST /agents/{id}/credentials/rotate":                   classParam,
	// A team's host tokens (phase 2b.2): {id} is a team A manages, {token} a
	// token of that team's.
	"GET /teams/{id}/hosts":                 classParam,
	"POST /teams/{id}/hosts":                classParam,
	"POST /teams/{id}/hosts/{token}/revoke": classParam,
	"POST /teams/{id}/hosts/replace":        classParam,
	// A team's viewer plugins (2b.3b): {id} is a team A manages.
	"GET /teams/{id}/plugins":                  classParam,
	"POST /teams/{id}/plugins":                 classParam,
	"POST /teams/{id}/plugins/{plugin}/revoke": classParam,
	// Host officer spawns and their team lend (phase 3): the list shows the
	// caller's own (and those lent to their teams); {id} is A's spawn.
	"GET /officers/spawns":               classList,
	"POST /officers/spawns/{id}/share":   classParam,
	"POST /officers/spawns/{id}/unshare": classParam,
	// The Officers pages (officers O-C): the list is the caller's own (and
	// their teams'); every other route names A's officer {officer} (and a
	// schedule {name} of it), or creates the caller's own (new).
	"GET /officers":                                    classList,
	"GET /officers/new":                                classList,
	"POST /officers/new":                               classList,
	"GET /officers/{officer}":                          classParam,
	"GET /officers/{officer}/edit":                     classParam,
	"POST /officers/{officer}/edit":                    classParam,
	"POST /officers/{officer}/pause":                   classParam,
	"POST /officers/{officer}/progress/baseline":       classParam,
	"POST /officers/{officer}/resume":                  classParam,
	"POST /officers/{officer}/mode":                    classParam,
	"POST /officers/{officer}/run":                     classParam,
	"POST /officers/{officer}/raise-cap":               classParam,
	"POST /officers/{officer}/daily-limit":             classParam,
	"POST /officers/{officer}/model":                   classParam,
	"GET /officers/{officer}/chat-log":                 classParam,
	"GET /officers/{officer}/chat-questions":           classParam,
	"POST /officers/{officer}/charter":                 classParam,
	"POST /officers/{officer}/instructions/apply":      classParam,
	"POST /officers/{officer}/instructions/decline":    classParam,
	"POST /officers/{officer}/instructions/revert":     classParam,
	"POST /officers/{officer}/delete":                  classParam,
	"POST /officers/{officer}/schedules":               classParam,
	"POST /officers/{officer}/schedules/{name}/delete": classParam,
	"GET /pages/{id}/view":                             classParam,
	"GET /pages/{id}/live":                             classParam,
	"GET /pages/{id}/switcher":                         classParam,
	"GET /pages/{id}/preview":                          classParam,
	"GET /pages/{id}/versions/{v}/content":             classParam,
	"GET /pages/{id}/responses/{rid}/raw":              classParam,
	// A script of the owner's reads a page's responses (page_responses_api.go):
	// a personal token only; another user's page is a 404.
	"GET /api/pages/{id}/responses": classAPIToken,
	// The fleet report with no chief turn (fleet_report_read.go): a personal
	// token only; the token's owner's sessions, never another's.
	"GET /api/fleet-report": classAPIToken,
	// ...and publishes its next version (page_publish_api.go): the same door.
	"POST /api/pages/{id}/versions":  classAPIToken,
	"PUT /api/pages/{id}/data/{key}": classAPIToken,
	// ...and attaches a file to it (page_asset_api.go): the same door.
	"POST /api/pages/{id}/assets": classAPIToken,
	// The owner's token adds a file to their task (task_attach.go): the same
	// door; another user's task is a 404.
	"POST /api/tasks/{id}/attachments": classAPIToken,
	// An owner-asks key's asks and pages (token_asks.go): a personal token of
	// that scope only; another key's ask or page is a 404, which
	// token_asks_pg_test.go pins for two keys of ONE owner too.
	"POST /api/token-asks":                classAPIToken,
	"GET /api/token-asks/{id}":            classAPIToken,
	"POST /api/token-asks/{id}/cancel":    classAPIToken,
	"POST /api/token-pages":               classAPIToken,
	"POST /api/token-pages/{id}/versions": classAPIToken,
	// An officer-relay key's reads and queue (token_relay.go): a personal
	// token of that scope only; the routes take no officer id (the key's two
	// bound officers are its whole reach), which token_relay_pg_test.go pins
	// for a key of another officer pair and another owner.
	"GET /api/token-relay/items":                     classAPIToken,
	"GET /api/token-relay/contacts":                  classAPIToken,
	"GET /api/token-relay/contacts/{venue}/{handle}": classAPIToken,
	"GET /api/token-relay/templates":                 classAPIToken,
	"POST /api/token-relay/queue":                    classAPIToken,
	"GET /api/token-relay/queue":                     classAPIToken,
	// An officer-items-read key's one read (token_officer_items.go): a
	// personal token of that scope only; the route takes no officer id (the
	// key's one bound officer is its whole reach), which
	// token_officer_items_pg_test.go pins for another officer and another owner.
	"GET /api/token-officer-items":                classAPIToken,
	"POST /pages/{id}/versions/{v}/submit":        classParam,
	"POST /pages/{id}/versions/{v}/upload":        classParam,
	"GET /pages/{id}/versions/{v}/assets/{asset}": classParam,
	"POST /pages/{id}/links/{link}/revoke":        classParam,
	"POST /pages/{id}/share":                      classParam,
	"POST /pages/{id}/share/rotate":               classParam,
	"POST /pages/{id}/share/revoke":               classParam,
	"GET /pages/{id}/card":                        classParam,
	"GET /pages/{id}/link-picture":                classParam,
	"POST /pages/{id}/rollback":                   classParam,
	"POST /pages/{id}/capabilities":               classParam,
	"POST /pages/{id}/capabilities/request":       classParam,
	"POST /pages/{id}/delete":                     classParam,
	"GET /s/{token}":                              classPublic,
	"GET /s/{token}/content":                      classPublic,
	"GET /s/{token}/live":                         classPublic,
	"GET /s/{token}/card.png":                     classPublic,
	"GET /s/{token}/card.jpg":                     classPublic,
	"GET /s/{token}/preview.mp4":                  classPublic,
	"POST /s/{token}/submit":                      classPublic,
	"POST /s/{token}/upload":                      classPublic,
	"GET /s/{token}/assets/{asset}":               classPublic,

	// A video's stream: the owner's view's cap, the asset's own read; a
	// link's cap and the stream it names, a token and then an HMAC no walker
	// holds (page_asset_stream.go).
	"GET /pages/{id}/versions/{v}/assets/{asset}/stream": classParam,
	"GET /s/{token}/assets/{asset}/stream":               classPublic,
	"GET /page-media/{cap}":                              classPublic,

	// A mirrored session's share links (session_share.go): the owner's Share
	// page and its writes name a window by host, session and window — another
	// user's is the ghost's 404 — and a revoke names a link id RLS scopes.
	"GET /session-shares":              classParam,
	"POST /session-shares":             classParam,
	"POST /session-shares/{id}/revoke": classParam,
	// Pointing an ended link at the page's window: the link id is RLS-scoped
	// and the window is the owner's own (sessionShareTarget).
	"POST /session-shares/{id}/repoint": classParam,
	// Managed sessions (managed_sessions_ui.go): a window is named by host,
	// session and window (another user's is a 404, managedTarget), a managed
	// session by an id row-level security scopes; with neither, the page lists
	// the caller's own.
	"GET /managed-sessions":              classParam,
	"GET /managed-sessions/line":         classParam,
	"POST /managed-sessions":             classParam,
	"POST /managed-sessions/{id}/pause":  classParam,
	"POST /managed-sessions/{id}/resume": classParam,
	"POST /managed-sessions/{id}/off":    classParam,
	"GET /w/{token}":                     classPublic,
	// A preview chat token is a bearer capability no walker holds; its
	// isolation is controlled in preview_chat_pg_test.go.
	"POST /embed/preview-chat/api/open":       classPublic,
	"POST /embed/preview-chat/api/turn":       classPublic,
	"POST /embed/preview-chat/api/model":      classPublic,
	"POST /embed/preview-chat/api/read-image": classPublic,
	"GET /w/{token}/watch":                    classPublic,
	"GET /w/{token}/ws":                       classPublic,
	"GET /w/{token}/terminal/ws":              classPublic,
	"GET /w/{token}/subagent":                 classPublic,
	// Full-access links and guest accounts (session_guest.go).
	"GET /shared":                         classList,
	"GET /shared/{id}":                    classParam,
	"GET /shared/{id}/asks":               classParam,
	"POST /shared/{id}/asks/{ask}/answer": classParam,
	"POST /shared/redeem":                 classParam,
	"POST /shared/join":                   classPublic,
	"POST /shared/{id}/preview-handoff":   classParam,
	"POST /w/{token}/preview-handoff":     classPublic,

	// Needs you (officer_needs_you.go): {item} is a refusal of A's officer.
	"POST /officers/{officer}/refusals/{item}/refile":    classParam,
	"POST /officers/{officer}/refusals/{item}/drop":      classParam,
	"POST /officers/{officer}/chat":                      classParam,
	"POST /officers/{officer}/chat/read":                 classParam,
	"POST /officers/{officer}/chat/cards/{card}/approve": classParam,
	"POST /officers/{officer}/chat/cards/{card}/reject":  classParam,
}

// wantCanaryForA: list routes that render A's data to A. The negative control
// demands A sees its canary (or an identifier) on each, so B's clean body on
// the same route is a fact about B.
var wantCanaryForA = []string{
	// The morning report: A's newest report names the canary.
	"GET /morning",
	// Host officer spawns (phase 3): A's spawn's host is the canary.
	"GET /officers/spawns",
	"GET /ui/nav/agents", "GET /ui/connector-requests", "GET /ui/connectors",
	"GET /ui/tasks", "GET /ui/chief/panel",
	// The AGGREGATES — vocabularies, suggestion lists, unread rolls — read
	// across rows rather than by id, which is exactly where a missing scope
	// hides (plan §Recon 4). A's tag and project are identities, its unread
	// assistant message names its agent.
	// (/ui/tasks/new carries no per-user aggregate: it lists the router's
	// directories, admin-only and checked by the operator canary.)
	"GET /ui/tags", "GET /ui/notifications",
	// The caller's own credentials: A's Claude account is NAMED with the canary,
	// so it shows on A's credentials page.
	"GET /account/credentials",
	// Accounts PR 6: A's tokens are canary-named, so the token page and the
	// token API must show A its own — and a machine-tier list read through A's
	// personal token must show A's tasks (the hook tier had no such control
	// before: only the operator held a machine credential).
	"GET /account/tokens", "GET /api/tokens", "GET /api/tasks",
	// Browser flows: A's jobs carry the canary in a parameter, so A's page, A's
	// token list and A's runner's claim (of A's second job) each show it.
	"GET /flows", "GET /api/flows/jobs", "POST /runner/flows/claim",
	// Web Push: the account page lists the caller's devices, and A's carries
	// the canary in its user agent. The Devices list's re-fetch shows A's
	// canary-named paired phone.
	"GET /account", "GET /account/devices/live",
	// Plugins: A's second plugin is canary-labelled, so A's page shows it.
	"GET /plugins",
	// The attention asks: A's agent's asks badge (its link names the agent)
	// and A's ask's own page (its canary-carrying question) show A's data.
	// (The tap on A's ask opens that page, by its id — controlMarkers has its
	// own control.)
	"GET /asks/asker", "GET /asks/asks/{id}",
	// The attention summary through A's personal token: A's canary-carrying
	// ask is on it (its why is the question).
	"GET /api/attention/summary",
	// Shareable pages: A's page is canary-titled, so A's Pages screen and A's
	// page show it.
	"GET /pages", "GET /pages/{id}",
}

func TestEveryRouteIsClassifiedForIsolation(t *testing.T) {
	golden := map[string]bool{}
	for _, r := range readGolden(t) {
		golden[r] = true
	}
	var unclassified, stale []string
	for r := range golden {
		if _, ok := isolationClasses[r]; !ok {
			unclassified = append(unclassified, r)
		}
	}
	for r := range isolationClasses {
		if !golden[r] {
			stale = append(stale, r)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(stale)
	if len(unclassified) > 0 {
		t.Errorf("routes in %s with no isolation class (public|list|param|admin|admin-only|agent-token|connect|mirror|api-token|runner):\n  %s",
			goldenPath, strings.Join(unclassified, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("classified routes not in %s:\n  %s", goldenPath, strings.Join(stale, "\n  "))
	}
	// The public allowlist is principal_test.go's: one list, two tests.
	for _, r := range publicRoutes {
		if isolationClasses[r] != classPublic {
			t.Errorf("%s is public for the principal walk but %q here", r, isolationClasses[r])
		}
	}
}

// --- the world ---------------------------------------------------------------

const (
	isoHookToken    = "iso-walk-hook-token-0123456789abcdef"
	isoServiceToken = "iso-walk-service-token-0123456789abcd"
	isoPassword     = "iso-walk-operator-password"
	isoUserHeader   = "X-Iso-Test-User"
)

type isoUser struct {
	name  string
	uid   int64
	token string // the user's agent's own token
	agent agents.Agent
	task  notes.Note
}

type isoWorld struct {
	// uploads and uploadSvc are the file attachments' object store and service
	// (0024): A's upload's bytes live in the former.
	uploads   *uploadstest.Objects
	uploadSvc *uploads.Service

	t        *testing.T
	pool     *pgxpool.Pool
	srv      *Server
	h        http.Handler
	connectH http.Handler
	bus      *sse.Broadcaster
	sys      context.Context
	a, b, op isoUser
	suffix   string
	// A's canary strings (data) and identifiers.
	canary      string
	aIdentities []string
	opCanary    string
	// A's ids, by path placeholder.
	aTask2       notes.Note
	aComment     notes.Comment
	aAttachment  notes.Attachment
	aTag         string
	aChatSession agents.ChatSession
	aConnName    string
	aTeam        int64 // a team A manages (phase 2a), its name carrying the canary
	aGrantID     int64
	aSessionLink string
	aChief       agents.Agent
	opApproval   string
	aProject     string
	objA, ghost  isoObjs
	creds        *credentials.PGStore
	upHost       string
	up           *isoUpstream
	router       *isoRouter
	// rechecks holds the server's deferred re-checks (recheckLater: the
	// re-sent withdrawal of an ask or a connector request the walk settled),
	// run at each waitForPushes instead of on a 15-second timer.
	rechecks *capturedAfter
	prov     *isoProvisioner
	// gt is the fake GoTrue the admin pages talk to (accounts PR 5); opInvite
	// is a pending invite the operator created.
	gt       *gotruetest.Fake
	opInvite users.Invite
	// The REAL gotrue-session leg (accounts PR 4): a second server in gotrue
	// mode over the SAME stores, signing users in through the fake GoTrue
	// issuer — no sessionUserOverride. gtTokens is each user's minted pair.
	gtH http.Handler
	// gtSrv is the gotrue twin's server, for a test that changes its
	// extensions (the admin walk serves /admin/apps).
	gtSrv    *Server
	gtFake   *gotruetest.Fake
	gtTokens map[int64][2]string
	aSub     string // A's GoTrue subject in the twin's fake
	bSub     string // B's
	// Personal API tokens (accounts PR 6): each user's own credential, and A's
	// SECOND token — the object the token routes name (so revoking it never
	// revokes the credential A's control walk is using).
	apiTokens map[int64]string
	aToken2   apitokens.Token
	aTokTask  notes.Note // A's task (with aTokComment) for A's personal-token control
	// Web Push: the recording pusher every send goes through, and A's device
	// (its endpoint carries the canary).
	pusher      *isoPusher
	aEndpoint   string
	aTokComment notes.Comment // see TestNoRouteLetsOneUserReachAnothersData's objTok
	// Browser flows (0012): each user's runner token (for the SAME host, so
	// B's claim is a real attempt at A's queue), A's two queued jobs (the
	// first is the object the {id} routes name; the second is what A's own
	// runner claims), and A's SECOND runner token (the revoke route's object,
	// so revoking it never revokes the credential A's runner control uses).
	runnerTokens map[int64]string
	flowHost     string
	aJob, aJob2  flows.Job
	aRunner2     flows.RunnerToken
	aFlowReq     flows.FlowRequest // A's agent's pending browser-flow request (PR 4)
	// Plugins (0015): each user's plugin token, and A's SECOND plugin
	// (canary-labelled) — the revoke route's object, so revoking it never
	// revokes a credential.
	pluginTokens map[int64]string
	// Paired devices (0039): each user's device credential, and A's device
	// (canary-named), the object Remove names.
	deviceTokens map[int64]string
	aDevice      devices.Device
	// officerStore is the built-in officer store both servers serve.
	officerStore *builtin.Store
	aPlugin2     plugins.Plugin
	aDraft       plugins.Draft
}

func newIsoWorld(t *testing.T) *isoWorld {
	t.Helper()
	dsn := dbtest.DSN(t)
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	t.Cleanup(cancel)
	pool, err := db.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	w := &isoWorld{t: t, pool: pool, sys: authz.System(ctx)}
	w.suffix = strings.ReplaceAll(time.Now().Format("150405.000000"), ".", "")
	w.canary = "cnrya" + w.suffix
	w.opCanary = "cnryop" + w.suffix

	mkUser := func(name, role string) isoUser {
		var id int64
		if err := pool.QueryRow(w.sys, `INSERT INTO users (role, display_name) VALUES ($1, $2) RETURNING id`, role, name+w.suffix).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return isoUser{name: name, uid: id}
	}
	w.a = mkUser("a", "member")
	w.b = mkUser("b", "member")
	w.op = isoUser{name: "op", uid: authz.OperatorUserID}

	ns := notes.NewPG(pool)
	as := agents.NewPG(pool)
	cs, err := connectors.NewPG(pool, bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatal(err)
	}
	as2 := func(u isoUser) context.Context {
		role := authz.RoleMember
		if u.uid == authz.OperatorUserID {
			role = authz.RoleAdmin
		}
		return authz.WithPrincipal(ctx, authz.Principal{UserID: u.uid, Role: role, Via: authz.ViaSession})
	}
	must := func(err error, what string) {
		t.Helper()
		if err != nil {
			t.Fatalf("seed %s: %v", what, err)
		}
	}

	// Every user: one task and one agent (with its own token) on it.
	for _, u := range []*isoUser{&w.a, &w.b, &w.op} {
		uc := as2(*u)
		title, body := u.name+"-task-"+w.suffix, u.name+" body"
		if u == &w.a {
			title, body = w.canary+" title", w.canary+" body"
		}
		if u == &w.op {
			title = w.opCanary + " title"
		}
		nt := notes.Note{Title: title, Body: body, Status: notes.StatusOpen}
		if u == &w.a {
			nt.Repo, nt.Directory = w.canary+"/repo", "/srv/"+w.canary
		}
		u.task, err = ns.Create(uc, nt)
		must(err, u.name+" task")
		u.token = "iso-" + u.name + "-agent-token-" + w.suffix
		display := u.name + " agent"
		if u == &w.a {
			display = w.canary + " agent"
		}
		u.agent, err = as.Create(uc, agents.Agent{Name: "iso" + u.name + w.suffix, DisplayName: display,
			Namespace: "ns-iso" + u.name + w.suffix, HooksToken: u.token, NoteID: &u.task.ID, Status: agents.StatusRunning})
		must(err, u.name+" agent")
	}

	// A's every other object, each carrying the canary.
	ua := as2(w.a)
	// A's second task is READY FOR REVIEW: the review-count aggregate.
	w.aTask2, err = ns.Create(ua, notes.Note{Title: w.canary + " second", Status: notes.StatusReadyForReview})
	must(err, "a task2")
	_, err = ns.SetStatus(ua, w.aTask2.ID, notes.StatusReadyForReview) // Create files every task open
	must(err, "a task2 review")
	w.aComment, err = ns.AddComment(ua, notes.Comment{NoteID: w.a.task.ID, Author: "a", Body: w.canary + " comment"})
	must(err, "a comment")
	w.aAttachment, err = ns.AddAttachment(ua, w.a.task.ID, notes.Attachment{Filename: w.canary + ".txt",
		ContentType: "text/plain", SizeBytes: int64(len(w.canary)), Data: []byte(w.canary)})
	must(err, "a attachment")
	w.aTag = "isotag" + w.suffix
	w.aProject = "isoproj" + w.suffix
	_, err = ns.AddTags(ua, w.a.task.ID, []string{w.aTag, "project:" + w.aProject})
	must(err, "a tag")
	w.aSessionLink = "isosess-" + w.suffix
	_, _, err = ns.LinkSession(ua, w.a.task.ID, notes.SessionLink{SessionID: w.aSessionLink, Role: "created", Project: w.canary}, false)
	must(err, "a session link")
	w.aChatSession, err = as.LatestOrCreateSession(ua, w.a.agent.ID, w.a.agent.Name)
	must(err, "a chat session")
	_, err = as.AddChatMessage(ua, agents.ChatMessage{AgentID: w.a.agent.ID, SessionID: w.aChatSession.ID, Role: "user", Content: w.canary + " chat"})
	must(err, "a chat message")
	// An UNREAD assistant reply: the notifications roll-up.
	_, err = as.AddChatMessage(ua, agents.ChatMessage{AgentID: w.a.agent.ID, SessionID: w.aChatSession.ID, Role: "assistant", Kind: "text", Content: w.canary + " reply"})
	must(err, "a chat reply")

	// A's own model-provider credentials (bring-your-own): a Claude account
	// whose NAME is the canary, and an OpenRouter API key. B has none; the
	// operator runs on the environment pool.
	w.creds, err = credentials.NewPG(pool, bytes.Repeat([]byte{3}, 32))
	must(err, "credential store")
	w.objA.ccAccount = w.canary
	must(w.creds.PutClaude(ua, w.canary, isoATok), "a claude account")
	must(w.creds.PutOpenRouter(ua, isoAORKey), "a openrouter key")

	w.up = newIsoUpstream(t)
	w.upHost = "iso.fake.test:" + w.up.port
	w.aConnName = "isoconn" + w.suffix
	_, err = cs.CreateConnector(ua, connectors.NewConnector{Name: w.aConnName, Hosts: []string{w.upHost},
		Scheme: connectors.SchemeBasic, Username: w.canary + "-user", Secret: w.canary + "-SECRET"})
	must(err, "a connector")
	// A's agent: an APPROVED grant (the positive control for the proxy), and a
	// PENDING request with a canary reason (the approve/deny/revoke target).
	_, err = pool.Exec(w.sys, `INSERT INTO connector_grants (agent_id, owner_id, connector_name, status, reason)
		VALUES ($1, $2, $3, 'approved', 'ok')`, w.a.agent.ID, w.a.uid, w.aConnName)
	must(err, "a approved grant")
	// A second connector whose NAME is the canary: the one no other user ever
	// names in a request, so its name on any of B's pages is A's data. (The
	// path connector's name is not a canary — B's walk sends it, and a grant B
	// files for a name is B's own row.)
	_, err = cs.CreateConnector(ua, connectors.NewConnector{Name: w.canary + "c", Hosts: []string{"api.example.test"},
		Scheme: connectors.SchemeBearer, Secret: "iso-list-secret-0123456789"})
	must(err, "a canary-named connector")
	must(cs.Audit(ua, connectors.AuditEntry{Kind: "proxy", AgentID: w.a.agent.ID, AgentName: w.a.agent.Name,
		Connector: w.aConnName, Method: "GET", Host: w.upHost, Path: "/", Status: 200, Detail: w.canary + " audit"}), "a audit")

	// Personal tokens: one credential each for A and B, and A's second token
	// (canary-named) as the object. Minted through the real store as each
	// user, so row-level security decides the owner.
	ts := apitokens.NewPG(pool)
	w.apiTokens = map[int64]string{}
	for _, u := range []isoUser{w.a, w.b} {
		tok, _, err := ts.Create(as2(u), u.name+" cli", 0, apitokens.ScopeFull)
		must(err, u.name+" api token")
		w.apiTokens[u.uid] = tok
	}
	_, w.aToken2, err = ts.Create(ua, w.canary+" token", 0, apitokens.ScopeFull)
	must(err, "a second api token")
	w.aTokTask, err = ns.Create(ua, notes.Note{Title: w.canary + " token-control", Status: notes.StatusOpen})
	must(err, "a token-control task")
	w.aTokComment, err = ns.AddComment(ua, notes.Comment{NoteID: w.aTokTask.ID, Author: "a", Body: w.canary + " token comment"})
	must(err, "a token-control comment")

	// Browser flows: a runner token each (one host, so B's runner addresses
	// the queue A's jobs are in), A's two queued jobs with the canary in a
	// parameter, and A's second runner token.
	fs := flows.NewPG(pool)
	w.flowHost = "iso" + w.suffix
	w.runnerTokens = map[int64]string{}
	for _, u := range []isoUser{w.a, w.b} {
		tok, _, err := fs.CreateRunnerToken(as2(u), w.flowHost)
		must(err, u.name+" runner token")
		w.runnerTokens[u.uid] = tok
	}
	_, w.aRunner2, err = fs.CreateRunnerToken(ua, w.flowHost)
	must(err, "a second runner token")
	for _, j := range []*flows.Job{&w.aJob, &w.aJob2} {
		*j, err = fs.Enqueue(ua, flows.Request{Flow: "muse.poll", Host: w.flowHost, Instance: "isoinst",
			Params: map[string]string{"thread": w.canary + " thread"}}, "session", "iso")
		must(err, "a flow job")
	}

	// A's agent asks for a flow (the canary in its reason and params): the
	// object the approve/deny routes name.
	w.aFlowReq, err = fs.FileRequest(ua, w.a.agent.ID, w.a.uid, w.a.agent.Name, flows.Request{Flow: "muse.poll",
		Host: w.flowHost, Instance: "isoinst", Params: map[string]string{"thread": w.canary + " asked"}}, w.canary+" because")
	must(err, "a flow request")

	// Plugins: a token each, and A's canary-labelled second plugin.
	ps := plugins.NewPG(pool)
	w.pluginTokens = map[int64]string{}
	var aPlugin1 plugins.Plugin
	for _, u := range []isoUser{w.a, w.b} {
		// With draft_checks too, so the check routes are walked past the
		// capability: A's own check of A's draft (awaiting it) differs from a
		// ghost's, and B's plugin must get the ghost's answer.
		tok, p, err := ps.CreatePlugin(as2(u), plugins.NewPlugin{Name: "iso-inbox", Label: "Iso inbox", DataScope: "iso",
			Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapDraftChecks, plugins.CapPostMetrics}})
		must(err, u.name+" plugin")
		w.pluginTokens[u.uid] = tok
		if u.uid == w.a.uid {
			aPlugin1 = p
		}
	}
	_, w.aPlugin2, err = ps.Create(ua, "iso-second", w.canary+" plugin", "iso")
	must(err, "a second plugin")
	// A's routing rules (0107), approved: the Rules page's write routes name
	// them by id (isoObjs.rule, ruleOff, ruleDel).
	aRule := func(sender string, off bool) int64 {
		r, err := ps.CreateRuleProposal(ua, plugins.RuleNew{PluginID: w.aPlugin2.ID, PluginName: w.aPlugin2.Name,
			Match: plugins.RuleMatch{Sender: sender + "@iso.example.test"}, Action: plugins.RuleSettle, SettleReason: w.canary + " rule",
			ChiefAgent: w.a.agent.ID, SourceMessage: 1})
		must(err, "a rule "+sender)
		_, err = ps.ApproveRule(ua, r.ID)
		must(err, "approve a rule "+sender)
		if off {
			must(ps.SetRuleEnabled(ua, r.ID, false), "disable a rule "+sender)
		}
		return r.ID
	}
	aRuleOn, aRuleOff, aRuleDel := aRule("on", false), aRule("off", true), aRule("del", false)
	// A's agent was handed a message (the canary in its body) and drafted a
	// reply (the canary in it too): the object the draft routes name. Through
	// A's FIRST plugin, the one whose token the walk holds, so A's own result
	// call reaches its own draft (409: not claimed) where a ghost's is 404.
	aMsg, _, err := ps.Submit(ua, aPlugin1.ID, plugins.MessageIn{ExternalID: "iso-a-msg", Sender: "iso",
		Body: w.canary + " asks"})
	must(err, "a plugin message")
	_, err = ps.BeginDelivery(ua, aMsg.ID, w.a.agent.ID)
	must(err, "a plugin message being delivered")
	_, err = ps.RecordDelivery(ua, aMsg.ID, w.a.agent.ID, plugins.StatusDelivered)
	must(err, "a plugin message delivered")
	w.aDraft, _, err = ps.FileDraft(ua, w.a.agent.ID, w.a.uid, w.a.agent.Name, aMsg.ID, w.canary+" reply")
	must(err, "a reply draft")
	// A's plugin task REFERENCE (0072), owned by A's FIRST plugin, with a write
	// on it that plugin holds leased: the object POST
	// /plugin/v1/task-writes/{id}/result names. A's own result settles it (200)
	// where a ghost's is 404; B's plugin must get the ghost's answer.
	aRef, err := ns.UpsertReference(ua, notes.RefUpsertIn{Key: "isoref:a" + w.suffix, PluginID: aPlugin1.ID, Create: true,
		Snapshot: notes.RefSnapshot{Title: w.canary + " reference", Status: notes.StatusOpen, UpdatedAt: time.Now()}})
	must(err, "a plugin task reference")
	aRefWrite, _, err := ns.EnqueueRefWrite(ua, notes.RefWrite{NoteID: aRef.Note.ID, Kind: notes.RefWriteComment,
		Body: w.canary + " queued", Author: "user"})
	must(err, "a write queued on the reference")
	_, err = ns.ClaimRefWrites(ua, aPlugin1.ID, 1, time.Hour)
	must(err, "the reference's write leased to A's plugin")
	// A's officer's read-back for A's FIRST plugin (0210): the object POST
	// /plugin/v1/readbacks/{id}/answer names (the canary in the text it asks
	// for). A's own plugin answering reaches it (the walk wires no officer
	// store, so 409) where a ghost's is 404; B's plugin must get the ghost's.
	var aReadback int64
	err = pool.QueryRow(ua, `INSERT INTO plugin_readbacks (plugin_id, officer, instance, request) VALUES ($1, 'marketing:a', 'officer-marketing-a-1', $2) RETURNING id`,
		aPlugin1.ID, `{"venue":"x","text":"`+w.canary+` post"}`).Scan(&aReadback)
	must(err, "a read-back")
	// A pending post-metric read for A's FIRST plugin (0248, post_metrics
	// above): the object POST /plugin/v1/post-metrics/{id}/answer names. A's
	// own plugin answering an unclaimed read is 409 where a ghost's is 404;
	// B's plugin must get the ghost's answer.
	var aPostMetric int64
	err = pool.QueryRow(ua, `INSERT INTO plugin_post_metrics (plugin_id, draft_id, venue, post_id, post_ref, sent_at, offset_label, due_at)
		VALUES ($1, $2, 'x', $3, $3, now(), '24h', now() + interval '1 day') RETURNING id`, aPlugin1.ID, w.aDraft.ID, "iso-"+w.suffix).Scan(&aPostMetric)
	must(err, "a post-metric read")
	// A's chief routed that message to a mirrored session (0021): the object
	// POST /api/routes/{id}/reply names.
	aRoute, err := ps.CreateRoute(ua, w.a.agent.ID, w.a.uid, aMsg.ID,
		plugins.RouteTarget{Kind: "mirror", Key: "iso-session", Label: w.canary + " window"}, time.Hour)
	must(err, "a session route")

	// A's pins (0017): A's agent, and a window on A's mirrored host. B's pin
	// routes must not remove either (the snapshot holds them).
	pinStore := pins.NewPG(pool)
	must(pinStore.PinAgent(ua, w.a.agent.ID), "a agent pin")
	must(pinStore.PinMirror(ua, pins.MirrorKey{Host: w.canary + "-host", Session: "main", Window: "@1"}), "a mirror pin")
	// A's recently viewed entries (0018): B's page visits record B's own rows,
	// never A's (the snapshot holds them).
	recentStore := recents.NewPG(pool)
	must(recentStore.VisitAgent(ua, w.a.agent.ID), "a agent visit")
	must(recentStore.VisitMirror(ua, pins.MirrorKey{Host: w.canary + "-host", Session: "main", Window: "@1"}), "a mirror visit")
	// A's session tags (internal/sessiontags): on A's agent and on A's mirrored
	// session, each spelling the canary. B's tag routes read and write B's own
	// rows only (the snapshot holds A's; a read leaking one shows the canary).
	tagStore := sessiontags.NewPG(pool)
	_, terr := tagStore.Add(ua, sessiontags.Target{AgentID: w.a.agent.ID}, w.canary+"-tag")
	must(terr, "a agent tag")
	_, terr = tagStore.Add(ua, sessiontags.Target{Host: w.canary + "-host", Session: "main"}, w.canary+"-tag")
	must(terr, "a mirror tag")
	// A's session focus (0020): B's tools and pages read and write B's own.
	_, ferr := focus.NewPG(pool).Upsert(ua, focus.AgentSubject(w.a.agent.ID), focus.Write{Title: w.canary + " focus", Source: focus.SourceSummarizer})
	must(ferr, "a focus")

	// A's queued message (0019), for a window on A's mirrored host, its body
	// carrying the canary.
	// A's file attachment (0024): its bytes and its filename carry the canary,
	// so A's own view of it is told apart from the ghost's by the body.
	w.uploads = &uploadstest.Objects{}
	upSigner, err := uploads.NewSigner("iso-walk-upload-signing-key-0123456789abcdef")
	must(err, "upload signer")
	w.uploadSvc = &uploads.Service{Store: uploads.NewPG(pool), Objects: w.uploads, Signer: upSigner,
		PublicURL: "https://muster.test", MaxBytes: 1 << 20, LinkTTL: time.Hour}
	aUpload, err := w.uploadSvc.Put(ua, strings.NewReader(w.canary+" attached notes\n"), w.canary+"-notes.txt")
	must(err, "a upload")

	aQueued, err := sendqueue.NewPG(pool).Enqueue(ua, sendqueue.Item{
		Target: sendqueue.Target{Host: w.canary + "-host", Session: "main", Window: "@1"}, Body: w.canary + " queued", StepUpAt: time.Now()})
	must(err, "a queued message")
	// A's open ask (0025), asked by A's agent, its question carrying the canary.
	// It carries A's upload as an attachment (0145), which its attachment
	// route names.
	aAsk, err := attention.NewPG(pool).Create(ua, attention.New{Asker: attention.Asker{AgentID: w.a.agent.ID, Label: w.a.agent.Name},
		Question: w.canary + " asks", Options: []string{"yes", "no"},
		Attachments: []attention.Attachment{{ID: aUpload.PublicID, Name: aUpload.Filename, Type: aUpload.ContentType, Size: aUpload.Size}}})
	must(err, "an ask")
	// A's shareable page (0116): canary-titled, two versions (so A's rollback
	// has one to move to), a live link and a canary-carrying response — the
	// objects the Pages routes name by id.
	pgs := pages.NewPG(pool)
	pgBlocks, pgSize, err := pages.Parse([]byte(`[{"type":"question","id":"q1","label":"` + w.canary + ` question"}]`))
	must(err, "a page's blocks")
	aPage, _, err := pgs.Create(ua, pages.Creator{AgentID: w.a.agent.ID, Label: w.a.agent.Name}, w.canary+" page", pgBlocks, pgSize)
	must(err, "a page")
	_, _, err = pgs.AddVersion(ua, pages.Creator{AgentID: w.a.agent.ID, Label: w.a.agent.Name}, aPage.ID, w.canary+" page", pgBlocks, pgSize)
	must(err, "a page's second version")
	aPageLink, err := pgs.CreateLink(ua, aPage.ID, pages.LinkLive, w.a.agent.Name, true)
	must(err, "a page link")
	aPageResp, err := pgs.AddResponse(ua, aPageLink, 2, "q1", pages.KindSubmit, []byte(`{"answer":"`+w.canary+` answered"}`), "")
	must(err, "a page response")
	// …and a second page of A's, the one POST /pages/{id}/delete names, so A's
	// own delete (the control) leaves the first for every other route.
	{
		tm, err := users.NewPG(pool).CreateTeam(w.sys, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession},
			"iso-a-team "+w.canary, w.a.uid)
		if err != nil {
			t.Fatal(err)
		}
		w.aTeam = tm.ID
		t.Cleanup(func() {
			bg := authz.System(context.Background())
			_, _ = pool.Exec(bg, `DELETE FROM team_members WHERE team_id = $1`, tm.ID)
			_, _ = pool.Exec(bg, `DELETE FROM audit_log WHERE team_id = $1 OR object = $2`, tm.ID, users.TeamObject(tm.ID))
			_, _ = pool.Exec(bg, `DELETE FROM users WHERE id = $1`, tm.ID)
		})
	}
	aPageDel, _, err := pgs.Create(ua, pages.Creator{AgentID: w.a.agent.ID, Label: w.a.agent.Name}, w.canary+" page to delete", pgBlocks, pgSize)
	must(err, "a page to delete")

	// A's built-in officer (0118): a type whose charter, and an item whose
	// payload, carry the canary — what the /api/officers routes name.
	ost := builtin.NewStore(pool)
	aOffType := "iso-" + w.suffix
	must(ost.PutType(ua, w.a.uid, builtin.Type{Key: aOffType, Name: isoOfficerName, Charter: w.canary + " charter"}), "an officer type")
	must(ost.PutDef(ua, w.a.uid, builtin.Def{Officer: aOffType + ":a", Enabled: true}), "an officer")
	aOffItem, _, err := ost.Enqueue(ua, w.a.uid, builtin.NewItem{Officer: aOffType + ":a", Kind: "iso", SubjectKey: "iso",
		Payload: json.RawMessage(`{"note":"` + w.canary + ` item"}`)}, time.Now())
	must(err, "an officer item")
	_, err = ost.PutSchedule(ua, w.a.uid, aOffType+":a", builtin.Schedule{Name: "nightly", Cron: "0 6 * * *", Kind: "iso",
		SubjectKey: w.canary + "-sched", SkipIfLive: true, Enabled: true}, time.Now())
	must(err, "an officer schedule")
	// A's officer's model spend (0075): numbers only, so the owner's answer is
	// told from the ghost's by a request count no other row carries
	// (controlMarkers). Today, so the route's default window holds it.
	_, err = pool.Exec(ua, `INSERT INTO officer_llm_usage (owner_id, officer, pool, instance, day, requests)
		VALUES ($1, $2, 'judgement', 1, (now() AT TIME ZONE 'UTC')::date, 4242421)`, w.a.uid, aOffType+":a")
	must(err, "an officer's usage row")
	t.Cleanup(func() {
		_, _ = pool.Exec(authz.System(context.Background()), `DELETE FROM officer_llm_usage WHERE officer = $1`, aOffType+":a")
	})
	// A's officer's people (0132): one the read and flag routes name (its
	// display carries the canary) and one the erase route names.
	for _, h := range []string{"isoperson", "isodelete"} {
		_, err = pool.Exec(ua, `INSERT INTO officer_contacts (owner_id, officer, venue, handle, display) VALUES ($1, $2, 'iso', $3, $4)`,
			w.a.uid, aOffType+":a", h, w.canary+" person")
		must(err, "an officer contact")
	}
	w.officerStore = ost
	// A's host officer spawn (0125): its host carries the canary, so the
	// spawns page shows it to A and to nobody else.
	aSpawn, err := officers.NewPGHostSpawnStore(pool).InsertHostSpawn(ua, aOffType+":a", "officer-iso-1", w.canary, "claude")
	must(err, "a host spawn")

	w.aIdentities = []string{w.a.agent.Name, agents.ChiefNameFor(w.a.uid), w.aSessionLink, w.aTag, w.aProject}
	// The invite token is random: one byte repeated 32 times has only 256
	// values, so two worlds alive at once in one package database (test
	// processes sharing it) collided on invites_token_hash_key.
	opToken := make([]byte, 32)
	_, err = rand.Read(opToken)
	must(err, "op invite token")
	w.opInvite, err = users.NewPG(pool).CreateInvite(ctx, users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession},
		opToken, "", time.Now().Add(time.Hour))
	must(err, "op invite")
	// A scheduled host job of A's (0166), as A's host would have reported it:
	// the object GET /api/host-jobs/{name}/runs and its run route name.
	aHostJob := "isojob-" + w.suffix
	must(hostjobs.NewPG(pool).Report(ua, w.canary+"-host", []mirror.HostJob{{Name: aHostJob, Cron: "0 6 * * *",
		Command: []string{"/usr/bin/env", w.canary}}}, time.Now()), "a host job")
	aHostJobs, err := hostjobs.NewPG(pool).JobsNamed(ua, aHostJob, w.canary+"-host")
	must(err, "a host job's id")
	if len(aHostJobs) != 1 {
		t.Fatalf("A's host job: %d rows", len(aHostJobs))
	}
	w.objA = isoObjs{hostJob: aHostJob, hostJobID: aHostJobs[0].ID, ccAccount: w.objA.ccAccount, user: w.a.uid, invite: w.opInvite.ID, task: w.a.task.ID, agent: w.a.agent.ID, grant: w.aGrantID, comment: w.aComment.ID,
		attach: w.aAttachment.ID, chat: w.aChatSession.ID, agentName: w.a.agent.Name, connName: w.aConnName,
		tag: w.aTag, link: w.aSessionLink, mirrorHost: w.canary + "-host", mirrorSession: "main", token: w.aToken2.ID,
		pushDevice: w.objA.pushDevice, flowJob: w.aJob.ID, runnerTok: w.aRunner2.ID, flowReq: w.aFlowReq.ID,
		plugin: w.aPlugin2.ID, draft: w.aDraft.ID, queued: aQueued.ID, route: aRoute.RouteID, upload: aUpload.PublicID, ask: aAsk.ID,
		pluginMsg: aMsg.ID, readback: aReadback, postMetric: aPostMetric, refWrite: aRefWrite.ID, refTask: aRef.Note.ID, rule: aRuleOn, ruleOff: aRuleOff, ruleDel: aRuleDel,
		page: aPage.ID, pageLink: aPageLink.ID, pageDel: aPageDel.ID, pageResp: aPageResp.ID, team: w.aTeam,
		officerType: aOffType, officer: aOffType + ":a", officerItem: aOffItem, spawn: aSpawn.ID, morningDate: isoMorningDate}
	// The ghost: ids and names that exist for NOBODY. A refusal of A's object
	// must be indistinguishable from the answer about the ghost.
	const ghostID = 9_000_000_000
	w.ghost = isoObjs{hostJob: "ghostjob", hostJobID: ghostID, team: ghostID, spawn: ghostID, user: ghostID, invite: ghostID, task: ghostID, agent: ghostID, grant: ghostID, comment: ghostID, attach: ghostID, chat: ghostID,
		agentName: "ghost-agent" + w.suffix, connName: "ghostconn" + w.suffix, tag: "ghosttag", link: "ghost-sess-" + w.suffix,
		mirrorHost: "ghost-host", mirrorSession: "main", ccAccount: "ghostacct", token: ghostID, pushDevice: ghostID,
		flowJob: ghostID, runnerTok: ghostID, flowReq: ghostID, plugin: ghostID, draft: ghostID, passkey: "00000000-0000-4000-a000-00000000ghost",
		queued: ghostID, route: "rt_000000000000000000000000", upload: "GhostGhostGhostGhost00", ask: ghostID, pluginMsg: ghostID, standing: ghostID,
		device: ghostID, readback: ghostID, postMetric: ghostID, refWrite: ghostID, refTask: ghostID, rule: ghostID, ruleOff: ghostID, ruleDel: ghostID,
		chief: ghostID, chiefChat: ghostID, chiefName: "ghost-agent" + w.suffix,
		page: ghostID, pageLink: ghostID, pageDel: ghostID, pageResp: ghostID,
		officerType: "ghostofficer", officer: "ghostofficer:a", officerItem: ghostID, morningDate: "1999-01-01"}
	// The morning report (0161): A's report of isoMorningDate names the canary
	// in a done line, so A's own page is told from the ghost day's by its body.
	if _, err := morning.NewPG(pool).Insert(ua, morning.Row{Date: isoMorningDate, Since: time.Date(2001, 2, 2, 14, 0, 0, 0, time.UTC),
		Until: time.Date(2001, 2, 3, 14, 0, 0, 0, time.UTC), Body: morning.Body{Done: []morning.Done{{Kind: morning.DoneTaskChanged, Label: w.canary + " morning"}}}}); err != nil {
		t.Fatalf("A's morning report: %v", err)
	}

	// Paired devices (0039): each user pairs one, through the real store and a
	// real pairing code; A's is canary-named (Account → Devices shows it).
	ds := devices.NewPG(pool)
	w.deviceTokens = map[int64]string{}
	for _, u := range []isoUser{w.a, w.b} {
		code, _, err := ds.CreatePairingCode(as2(u), time.Now())
		must(err, u.name+" pairing code")
		name := "iso phone"
		if u.uid == w.a.uid {
			name = w.canary + " phone"
		}
		tok, d, err := ds.Redeem(context.Background(), code, devices.PairIn{Name: name, AppVersion: "1.0"})
		must(err, u.name+" device")
		w.deviceTokens[u.uid] = tok
		if u.uid == w.a.uid {
			w.aDevice = d
		}
	}
	w.objA.device = w.aDevice.ID

	// A's push device: through the real store, as the claim the subscribe route
	// makes. Its user agent and endpoint carry the canary.
	pushStore := push.NewPG(pool)
	w.aEndpoint = "https://fcm.googleapis.com/fcm/send/" + w.canary
	var aSub push.Subscription
	aSub.Endpoint, aSub.Keys.P256dh, aSub.Keys.Auth = w.aEndpoint, "p256-"+w.canary, "auth-"+w.canary
	_, err = pushStore.Claim(ctx, w.a.uid, aSub, w.canary+" browser")
	must(err, "a push device")
	aDevs, err := pushStore.Devices(ua)
	must(err, "a push devices")
	w.objA.pushDevice = aDevs[0].ID
	w.pusher = &isoPusher{}

	// The server, fully wired over the real stores.
	w.bus = sse.New(64)
	srv := New(w.bus, AuthConfig{HookToken: isoHookToken, ServiceToken: isoServiceToken, UIPassword: isoPassword},
		log.New(io.Discard, "", 0))
	w.prov = &isoProvisioner{store: as}
	envPool, err := ccpool.NewStatic(map[string]string{isoEnvAccount: isoEnvToken})
	must(err, "env pool")
	plane := &credentials.Plane{EnvClaude: envPool, EnvOpenRouterKey: "sk-or-v1-iso-ENV-operator-key-000000",
		Personal: w.creds, Roles: users.NewPG(pool)}
	ccp, err := ccpool.New(plane, ccpool.NewPG(pool))
	must(err, "account pool")
	ext := Extensions{
		Kinds: isoKinds{pool: ccp, plane: plane}, Credentials: isoCredPage{PGStore: w.creds, plane: plane},
		CCUsage: ccusage.NewPG(pool),
		Notes:   ns, Agents: as, Users: users.NewPG(pool), APITokens: apitokens.NewPG(pool),
		PublicURL:   "http://muster.test",
		Provisioner: w.prov, Gateway: w.prov, Connectors: cs,
		Mirror: &isoMirror{owner: w.a.uid, host: w.canary + "-host"},
		Flows:  flows.NewPG(pool),
		// Plugins ON, with no gateway: a message B's plugin posts is stored as
		// B's and stays queued.
		Plugins:     plugins.NewPG(pool),
		Pins:        pins.NewPG(pool),
		SessionTags: sessiontags.NewPG(pool),
		Recents:     recents.NewPG(pool),
		// A waiting window's Done (0243): A's Done must not hide B's window.
		WaitDone: waitdone.NewPG(pool),
		// Session routing (0021), on: A's route is a real object B must not reach.
		Routes:    plugins.NewPG(pool),
		Routing:   &Routing{},
		Focus:     focus.NewPG(pool),
		SendQueue: sendqueue.NewPG(pool),
		Uploads:   w.uploadSvc,
		// Shareable pages (0116): A's page is a real object B must not reach.
		Pages: pages.NewPG(pool),
		// The attention queue (0025): A's ask is a real object B must not reach.
		Attention: attention.NewPG(pool),
		Devices:   devices.NewPG(pool),
		Push:      push.NewService(pushStore, w.pusher, push.VAPIDConfig{PublicKey: "iso-walk-vapid-public"}, log.New(io.Discard, "", 0)),
		ConnectorPolicy: connectors.Policy{AllowLoopback: true, InsecureHTTP: true,
			Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
				if strings.HasSuffix(host, ".fake.test") {
					return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
				}
				return nil, fmt.Errorf("no such host %s", host)
			}},
	}
	// Suggested replies (0048): A's window's set and A's toggle are A's.
	ext.Suggest = &suggest.Engine{Gen: isoNoSuggestions{}, Prefs: suggest.NewPGPrefs(pool), Usage: suggest.NewPGUsage(pool)}
	// The chief's on/off switch (0060): A's choice is A's.
	ext.ChiefPrefs = chiefpref.NewPG(pool)
	// "Show tmux sessions" (0094): A's switch is A's.
	ext.NotifyPrefs = notifypref.NewPG(pool)
	// The morning report (0161): A's report is a real object B must not reach.
	ext.MorningReport = &MorningReport{Store: morning.NewPG(pool), Schedule: morning.Schedule{Hour: 8, Loc: time.UTC}}
	srv.UseExtensions(ext)
	srv.EnableOfficerStore(w.officerStore)
	srv.EnableHostSpawnLending(officers.NewPGHostSpawnStore(pool))
	srv.EnableHostJobs(hostjobs.NewPG(pool))
	w.router = &isoRouter{dirs: []string{"/srv/projects/" + w.opCanary}}
	srv.UseRouter(w.router)
	// The admin pages need GoTrue and the account store; the session tier stays
	// password mode (sessionUserOverride below).
	w.gt = gotruetest.New(t, bytes.Repeat([]byte{5}, 40))
	acct := users.NewPG(pool)
	srv.UseGoTrue(GoTrueAuth{Client: w.gt.Client(), Verifier: w.gt.Verifier(), Users: acct, Accounts: acct})
	srv.auth.PublicURL = "https://muster.test"
	srv.UseApprovalGate(&isoGate{})

	// The gotrue-mode twin: same stores, same router and gate, its sessions
	// resolved by the real session tier (requireGoTrueSession → users.gotrue_sub
	// → users row) from cookies the fake issuer signed. A and B are bound to
	// GoTrue subjects the way a claim or an invite binds them.
	w.gtFake = gotruetest.New(t, []byte("iso-walk-gotrue-secret-0123456789abcdef"))
	gtSrv := New(w.bus, AuthConfig{Mode: AuthModeGoTrue, HookToken: isoHookToken, ServiceToken: isoServiceToken},
		log.New(io.Discard, "", 0))
	gtSrv.UseExtensions(ext)
	gtSrv.EnableOfficerStore(w.officerStore)
	gtSrv.EnableHostSpawnLending(officers.NewPGHostSpawnStore(pool))
	gtSrv.UseRouter(w.router)
	gtSrv.UseApprovalGate(&isoGate{})
	// Accounts too, so the twin SERVES the admin pages (accounts PR 5): a
	// member's real gotrue session must be refused them by its role, not by a
	// 503 for a missing store (TestAMemberCannotReachAnyAdminRoute).
	gtStore := users.NewPG(pool)
	gtSrv.UseGoTrue(GoTrueAuth{Client: w.gtFake.Client(), Verifier: w.gtFake.Verifier(), Users: gtStore, Accounts: gtStore})
	w.gtH = BrowserListener(gtSrv.Handler())
	w.gtSrv = gtSrv
	w.gtTokens = map[int64][2]string{}
	for _, u := range []isoUser{w.a, w.b} {
		sub := w.gtFake.AddUser(u.name+w.suffix+"@example.com", "iso-walk-password-0123")
		if _, err := pool.Exec(w.sys, `UPDATE users SET gotrue_sub = $1 WHERE id = $2`, sub, u.uid); err != nil {
			t.Fatal(err)
		}
		at, rt, _ := w.gtFake.Mint(sub)
		w.gtTokens[u.uid] = [2]string{at, rt}
		if u.uid == w.a.uid {
			w.aSub = sub
		} else {
			w.bSub = sub
		}
	}
	// Passkeys on in the twin's GoTrue, and A holds one: the target of B's
	// POST /account/passkeys/{id}/delete. GoTrue — not muster's database —
	// owns passkeys, so sameRows cannot see them; the walk's end checks B
	// cannot remove A's (TestNoRouteLetsOneUserReachAnothersData).
	w.gtFake.EnablePasskeys()
	w.objA.passkey = w.gtFake.AddPasskey(w.aSub, "iso-a-credential-"+w.suffix)
	srv.sessionUserOverride = func(r *http.Request) int64 {
		if v, err := strconv.ParseInt(r.Header.Get(isoUserHeader), 10, 64); err == nil && v > 0 {
			return v
		}
		return authz.OperatorUserID
	}
	// The deferred re-checks run when the walk waits, never on a timer: one
	// firing during waitForPushes' Wait did pushInFlight.Add from zero
	// concurrently with it (the race detector, CI run 51974280032).
	w.rechecks = &capturedAfter{}
	srv.clearRetry.after = w.rechecks.after
	w.srv = srv
	w.h = srv.Handler()
	w.connectH = OnlyConnectSurface(w.h)

	// A's chief, through the REAL provision path (POST /chief/provision as A's
	// session) — not a hand-set display name, so the walk sees the chief a
	// member actually gets.
	if rec := w.do(w.h, "POST", "/chief/provision", url.Values{"model": {""}}.Encode(), cred{sessionUser: w.a.uid}); rec.Code != http.StatusOK {
		t.Fatalf("seed: A's chief provision: %d %s", rec.Code, rec.Body)
	}
	w.aChief, err = as.GetByName(ua, agents.ChiefNameFor(w.a.uid))
	must(err, "a chief")
	// A side chat of A's chief, carrying the canary (chief_chats.go's routes).
	aSide, err := as.CreateSession(ua, w.aChief.ID, w.aChief.Name)
	must(err, "a chief side chat")
	_, err = as.AddChatMessage(ua, agents.ChatMessage{AgentID: w.aChief.ID, SessionID: aSide.ID, Role: "user", Content: w.canary + " side chat", TypedBy: w.a.uid})
	must(err, "a chief side chat line")
	w.objA.chief, w.objA.chiefChat, w.objA.chiefName = w.aChief.ID, aSide.ID, w.aChief.Name
	must(pool.QueryRow(w.sys, `INSERT INTO connector_grants (agent_id, owner_id, connector_name, status, reason)
		VALUES ($1, $2, $3, 'pending', $4) RETURNING id`, w.aChief.ID, w.a.uid, w.aConnName, w.canary+" reason").Scan(&w.aGrantID), "a pending grant")
	w.objA.grant = w.aGrantID
	// A's shared approval (a standing grant, 0043): the target B's revoke names.
	must(pool.QueryRow(w.sys, `INSERT INTO connector_standing_grants (owner_id, connector_name, source)
		VALUES ($1, $2, 'stored') RETURNING id`, w.a.uid, w.aConnName).Scan(&w.objA.standing), "a standing grant")
	// An ACTIVE TURN of A's chief (round-2 audit 🟡1): the notifications
	// panel's ACTIVE section reads a SERVER-WIDE in-memory registry, not a
	// table, so row-level security never sees it. The chief has no unread
	// messages, so its name on a panel can only come from this registry.
	// (markAgentActive is exactly what handleAgentWS calls at turn start.)
	srv.markAgentActive(w.a.uid, w.aChief.Name, "thinking")
	// The operator's own tag and project: the positive control for the admin's
	// vocabulary routes, whose leak check looks for A's.
	_, err = ns.AddTags(authz.Operator(ctx), w.op.task.ID, []string{"isoop" + w.suffix, "project:isoopproj" + w.suffix})
	must(err, "op tags")

	// The operator's agent files one approval: the only kind of id there is,
	// and the target for B's GET/DELETE /agent/approvals/{id}.
	rec := w.do(w.h, "POST", "/agent/approvals", `{"tool":"Bash","command":"ls"}`, cred{agentToken: w.op.token})
	var filed struct {
		RequestID string `json:"requestId"`
	}
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &filed) != nil || filed.RequestID == "" {
		t.Fatalf("control: the operator's agent could not file an approval: %d %s", rec.Code, rec.Body)
	}
	w.opApproval = filed.RequestID

	// A signs in through the gotrue twin BEFORE anyone else, so anything in the
	// session tier that keys a user by the wrong thing (a cache, a lookup) would
	// hand A's identity to the next caller — which the B walk below then is.
	if rec := w.do(w.h, "GET", "/tasks", "", cred{gotrueUser: w.a.uid}); rec.Code != http.StatusOK {
		t.Fatalf("seed: A's gotrue session: %d %s", rec.Code, truncate(rec.Body.String(), 200))
	}

	t.Cleanup(func() {
		bg := authz.System(context.Background())
		ids := []int64{w.a.uid, w.b.uid}
		for _, q := range []string{
			`DELETE FROM connector_audit WHERE owner_id = ANY($1)`, `DELETE FROM connector_grants WHERE owner_id = ANY($1)`,
			`DELETE FROM connector_standing_grants WHERE owner_id = ANY($1)`,
			`DELETE FROM connectors WHERE owner_id = ANY($1)`, `DELETE FROM chat_messages WHERE owner_id = ANY($1)`,
			`DELETE FROM chat_sessions WHERE owner_id = ANY($1)`, `DELETE FROM agents WHERE owner_id = ANY($1)`,
			`DELETE FROM task_sessions WHERE owner_id = ANY($1)`, `DELETE FROM note_attachments WHERE owner_id = ANY($1)`,
			`DELETE FROM note_comments WHERE owner_id = ANY($1)`, `DELETE FROM notes WHERE owner_id = ANY($1)`,
			`DELETE FROM user_credentials WHERE owner_id = ANY($1)`,
			`DELETE FROM cc_account_marks WHERE owner_id = ANY($1)`,
			`DELETE FROM push_subscriptions WHERE owner_id = ANY($1)`, `DELETE FROM push_preferences WHERE owner_id = ANY($1)`,
			`DELETE FROM device_pairing_codes WHERE owner_id = ANY($1)`, `DELETE FROM devices WHERE owner_id = ANY($1)`,
			`DELETE FROM api_tokens WHERE user_id = ANY($1)`, `DELETE FROM audit_log WHERE user_id = ANY($1)`,
			`DELETE FROM flow_requests WHERE owner_id = ANY($1)`, `DELETE FROM flow_jobs WHERE owner_id = ANY($1)`, `DELETE FROM flow_runner_tokens WHERE owner_id = ANY($1)`,
			`DELETE FROM plugins WHERE owner_id = ANY($1)`,
			`DELETE FROM users WHERE id = ANY($1)`,
		} {
			_, _ = pool.Exec(bg, q, ids)
		}
		_, _ = pool.Exec(bg, `DELETE FROM invites WHERE id=$1`, w.opInvite.ID)
		_, _ = pool.Exec(bg, `DELETE FROM agents WHERE id=$1`, w.op.agent.ID)
		_, _ = pool.Exec(bg, `DELETE FROM notes WHERE id=$1`, w.op.task.ID)
	})
	return w
}

// cred is one way of authenticating a request.
type cred struct {
	sessionUser int64  // a browser session acting as this user
	gotrueUser  int64  // a REAL gotrue session (cookies the fake issuer signed) of this user
	agentToken  string // an agent's own token
	hook        bool   // the shared machine hook token (user 1)
	apiToken    string // a user's own personal API token (mst_…)
	runnerToken string // a user's own browser-flow runner token (mfr_…)
	pluginToken string // a user's own plugin token (mpl_…)
	deviceToken string // a user's own paired device credential (mdv_…)
}

func (c cred) String() string {
	switch {
	case c.sessionUser > 0:
		return fmt.Sprintf("session(user %d)", c.sessionUser)
	case c.gotrueUser > 0:
		return fmt.Sprintf("gotrue-session(user %d)", c.gotrueUser)
	case c.agentToken != "":
		return "agent-token"
	case c.hook:
		return "hook"
	case c.apiToken != "":
		return "api-token"
	case c.runnerToken != "":
		return "runner-token"
	case c.pluginToken != "":
		return "plugin-token"
	case c.deviceToken != "":
		return "device-token"
	}
	return "none"
}

func (w *isoWorld) do(h http.Handler, method, path, body string, c cred) *httptest.ResponseRecorder {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ctype := ""
	switch {
	case strings.HasPrefix(body, "multipart:"):
		vals, _ := url.ParseQuery(strings.TrimPrefix(body, "multipart:"))
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, vs := range vals {
			for _, v := range vs {
				_ = mw.WriteField(k, v)
			}
		}
		_ = mw.Close()
		body, ctype = buf.String(), mw.FormDataContentType()
	case strings.HasPrefix(body, "{"):
		ctype = "application/json"
	case body != "":
		ctype = "application/x-www-form-urlencoded"
	}
	if c.gotrueUser > 0 {
		h = w.gtH // the gotrue twin, on its browser listener
	}
	r := httptest.NewRequest(method, path, strings.NewReader(body)).WithContext(ctx)
	r.Host = "muster.test"
	if ctype != "" {
		r.Header.Set("Content-Type", ctype)
	}
	switch {
	case c.sessionUser > 0:
		r.Header.Set("Cookie", sessionCookieFor(w.srv))
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set(isoUserHeader, strconv.FormatInt(c.sessionUser, 10))
		r.Header.Set("HX-Request", "true")
	case c.gotrueUser > 0:
		tk := w.gtTokens[c.gotrueUser]
		r.Header.Set("Cookie", accessCookieName+"="+tk[0]+"; "+refreshCookieName+"="+tk[1])
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set("HX-Request", "true")
	case c.agentToken != "":
		r.Header.Set("X-Muster-Token", c.agentToken)
	case c.hook:
		r.Header.Set("X-Muster-Token", isoHookToken)
	case c.apiToken != "":
		r.Header.Set("Authorization", "Bearer "+c.apiToken)
	case c.runnerToken != "":
		r.Header.Set("Authorization", "Bearer "+c.runnerToken)
	case c.pluginToken != "":
		r.Header.Set("Authorization", "Bearer "+c.pluginToken)
	case c.deviceToken != "":
		r.Header.Set("Authorization", "Bearer "+c.deviceToken)
	}
	rec := httptest.NewRecorder()
	func() {
		defer func() { _ = recover() }() // a handler panic is a 500, as recoverMiddleware makes it
		h.ServeHTTP(rec, r)
	}()
	return rec
}

// isoObjs names one set of objects a request can point at.
type isoObjs struct {
	// morningDate is a day with a morning report (morning_report.go): A's
	// carries the canary.
	morningDate string
	// The built-in officer store (officer_admin.go): a type key, an officer
	// id (<type>:a) and an item of it.
	officerType, officer                      string
	officerItem                               int64
	ccAccount                                 string
	user, invite                              int64
	task, agent, grant, comment, attach, chat int64
	// The chief's chats (chief_chats.go): the chief's id and name, and a side
	// chat of it — the routes only a CHIEF answers (o.agent is a worker).
	chief, chiefChat               int64
	chiefName                      string
	token                          int64  // a personal API token's id
	flowJob, runnerTok, flowReq    int64  // a browser-flow job's, runner token's and agent request's id
	plugin                         int64  // a plugin's id (0015)
	draft                          int64  // a plugin reply draft's id (0015/0016)
	passkey                        string // a GoTrue passkey id (the gotrue twin's fake)
	pushDevice                     int64  // a Web Push device's id
	device                         int64  // a paired device's id (0039)
	agentName, connName, tag, link string
	mirrorHost, mirrorSession      string
	// mirrorOwner, when set, is a TEAM whose host the mirror routes name
	// (`owner=`, team sharing 2b.3): the team-host leg of teamRoleWalks.
	mirrorOwner int64
	queued      int64  // a queued message's id (0019)
	upload      string // a file attachment's public id (0024)
	route       string // a session route's id (0021)
	pluginMsg   int64  // a plugin message's id (its retry route)
	readback    int64  // an officer's read-back for A's first plugin (0210)
	postMetric  int64  // a pending post-metric read for A's first plugin (0248)
	refWrite    int64  // a write queued on a plugin task reference (0072)
	refTask     int64  // the reference refWrite is on (its retry/dismiss routes' {id})
	ask         int64  // an attention ask's id (0025)
	standing    int64  // a shared approval's id (0043)
	// Routing rules (0107): one per write route, so the walk's order cannot
	// make A's own answer the ghost's — rule is active (Disable's), ruleOff
	// disabled (Enable's), ruleDel active (Delete's).
	rule, ruleOff, ruleDel int64
	// Shareable pages (0116): a page's id and one of its links', and the
	// page the delete route names (its own, for ruleDel's reason).
	page, pageLink, pageDel int64
	// pageResp is a response of A's page (its raw download's {rid}).
	pageResp int64
	// A team (phase 2a): one A manages, whose name carries the canary.
	team int64
	// A host officer spawn of A's (0125), its host the canary (phase 3's
	// lend routes).
	spawn int64
	// hostJob is the name of A's scheduled host job (0166).
	hostJob string
	// hostJobID is that job's id (Account's Pause / Resume).
	hostJobID int64
}

// fill turns a route pattern into a concrete request naming objects o, with a
// body that would succeed for o's owner (actor's own task is the merge winner).
func (w *isoWorld) fill(pattern string, o isoObjs, actor isoUser) (method, path, body string) {
	method, path = http.MethodGet, pattern
	if i := strings.IndexByte(pattern, ' '); i > 0 {
		method, path = pattern[:i], pattern[i+1:]
	}
	if strings.HasPrefix(path, "/api/officers/") {
		// The built-in officer store's admin API: its own path names, and a
		// body each route accepts, so a refusal is about WHOSE row.
		path = strings.NewReplacer("{key}", o.officerType, "{officer}", url.PathEscape(o.officer),
			"{id}", strconv.FormatInt(o.officerItem, 10), "{name}", "nightly", "{venue}", "iso").Replace(path)
		handle := "isoperson"
		if method == http.MethodDelete {
			handle = "isodelete"
		}
		path = strings.ReplaceAll(path, "{handle}", handle)
		switch {
		case method == http.MethodGet || method == http.MethodDelete:
			return method, path, ""
		case strings.HasSuffix(path, "/resolve"):
			return method, path, `{"outcome":"no_action","summary":"iso"}`
		case strings.HasSuffix(path, "/items"):
			return method, path, `{"kind":"iso-write","subject_key":"iso-` + strconv.FormatInt(actor.uid, 10) + `"}`
		case strings.Contains(path, "/types/"):
			return method, path, `{"name":"iso","charter":"iso-write","policy":{"starter_prompts":` + tStartersJSON + `}}`
		case strings.HasSuffix(path, "/flags"):
			return method, path, `{"bot":true}`
		case strings.Contains(path, "/schedules/"):
			return method, path, `{"cron":"0 6 * * *","kind":"iso","subject_key":"iso"}`
		}
		return method, path, `{}`
	}
	id := strconv.FormatInt(o.task, 10)
	sid := strconv.FormatInt(o.chat, 10)
	name := o.agentName
	switch {
	// The chief's chats (chief_chats.go): A's CHIEF and its side chat, named
	// before the generic /agents/{id} below, which names A's worker.
	case strings.HasSuffix(path, "/sessions/side") || strings.HasSuffix(path, "/sessions/fresh-primary") ||
		strings.HasSuffix(path, "/sessions/primary-model") ||
		strings.HasSuffix(path, "/sessions/{sid}/continue") || strings.HasSuffix(path, "/sessions/{sid}/fallback") ||
		strings.HasSuffix(path, "/sessions/{sid}/switch-back") ||
		strings.HasSuffix(path, "/sessions/{sid}/archive") || strings.HasSuffix(path, "/sessions/{sid}/unarchive") ||
		strings.HasSuffix(path, "/sessions/{sid}/rename"):
		id, sid = strconv.FormatInt(o.chief, 10), strconv.FormatInt(o.chiefChat, 10)
	// The failed-turn notice's × (agent_outcome_dismiss.go) names a CHIEF:
	// any other agent is a 404 even to its owner, so A's own answer would not
	// differ from the ghost's.
	case path == "/agents/{id}/outcome/dismiss":
		id = strconv.FormatInt(o.chief, 10)
	case path == "/ui/agents/{name}/chat-context" || path == "/ui/agents/{name}/chat-presence":
		name = o.chiefName
		path += "?" + url.Values{"session": {strconv.FormatInt(o.chiefChat, 10)}}.Encode()
	case strings.Contains(path, "/agents/{id}") || strings.HasPrefix(path, "/ui/agents/{id}"):
		id = strconv.FormatInt(o.agent, 10)
	case strings.Contains(path, "connector-standing-grants/{id}"):
		// Before "connector-grants/{id}" below, which it does not contain, but
		// kept apart so a rename cannot fold it into the per-agent grant.
		id = strconv.FormatInt(o.standing, 10)
	case strings.Contains(path, "connector-grants/{id}") || strings.Contains(path, "connector-requests/{id}"):
		id = strconv.FormatInt(o.grant, 10)
	case strings.Contains(path, "/agent/approvals/{id}"):
		id = w.opApproval
		if o.task == w.ghost.task {
			id = "ghost-card"
		}
	case strings.Contains(path, "/api/sessions/{id}"):
		id = o.link
	case strings.Contains(path, "/runner-tokens/{id}"):
		// Before "tokens/{id}" below, which would otherwise match it.
		id = strconv.FormatInt(o.runnerTok, 10)
	case strings.HasPrefix(path, "/plugins/{id}"):
		id = strconv.FormatInt(o.plugin, 10)
	case strings.HasPrefix(path, "/rules/{id}/enable"):
		id = strconv.FormatInt(o.ruleOff, 10)
	case strings.HasPrefix(path, "/rules/{id}/delete"):
		id = strconv.FormatInt(o.ruleDel, 10)
	case strings.HasPrefix(path, "/rules/{id}"):
		id = strconv.FormatInt(o.rule, 10)
	case strings.HasPrefix(path, "/plugins/drafts/{id}") || strings.HasPrefix(path, "/plugin/v1/drafts/{id}"):
		id = strconv.FormatInt(o.draft, 10)
	case strings.HasPrefix(path, "/plugin/v1/task-writes/{id}"):
		id = strconv.FormatInt(o.refWrite, 10)
	case strings.HasPrefix(path, "/plugin/v1/readbacks/{id}"):
		id = strconv.FormatInt(o.readback, 10)
	case strings.HasPrefix(path, "/plugin/v1/post-metrics/{id}"):
		id = strconv.FormatInt(o.postMetric, 10)
	case strings.Contains(path, "/ref-writes/{wid}"):
		// The owner's retry/dismiss: {id} is the reference the write is on
		// ({wid} is replaced below). A's write is leased (then settled by A's
		// own result walk), so A's answer is a 409 where the ghost's is a 404.
		id = strconv.FormatInt(o.refTask, 10)
	case strings.Contains(path, "/flows/requests/{id}"):
		id = strconv.FormatInt(o.flowReq, 10)
	case strings.Contains(path, "flows/jobs/{id}") || strings.HasPrefix(path, "/runner/flows/{id}"):
		id = strconv.FormatInt(o.flowJob, 10)
	case strings.Contains(path, "tokens/{id}"):
		id = strconv.FormatInt(o.token, 10)
	case strings.HasPrefix(path, "/account/passkeys/{id}"):
		id = o.passkey
	case strings.Contains(path, "/account/push/{id}"):
		id = strconv.FormatInt(o.pushDevice, 10)
	case strings.HasPrefix(path, "/account/devices/{id}"):
		id = strconv.FormatInt(o.device, 10)
	case strings.HasPrefix(path, "/admin/users/{id}"):
		id = strconv.FormatInt(o.user, 10)
	case strings.HasPrefix(path, "/admin/invites/{id}"):
		id = strconv.FormatInt(o.invite, 10)
	case strings.HasPrefix(path, "/send-queue/{id}"):
		id = strconv.FormatInt(o.queued, 10)
	case strings.HasPrefix(path, "/api/routes/{id}"):
		id = o.route
	case strings.HasPrefix(path, "/plugins/messages/{id}") || strings.HasPrefix(path, "/api/plugins/messages/{id}") ||
		strings.HasPrefix(path, "/plugin/v1/messages/{id}"):
		id = strconv.FormatInt(o.pluginMsg, 10)
	case strings.HasPrefix(path, "/uploads/{id}") || strings.HasPrefix(path, "/f/{id}"):
		id = o.upload
	case strings.HasPrefix(path, "/account/jobs/{id}"):
		id = strconv.FormatInt(o.hostJobID, 10)
	case strings.HasPrefix(path, "/asks/asks/{id}") || strings.HasPrefix(path, "/attention/asks/{id}"):
		// (/attention/…: the Asks page's old address, asks_legacy.go.)
		id = strconv.FormatInt(o.ask, 10)
	case path == "/pages/{id}/delete":
		id = strconv.FormatInt(o.pageDel, 10)
	case strings.HasPrefix(path, "/pages/{id}") || strings.HasPrefix(path, "/api/pages/{id}"):
		id = strconv.FormatInt(o.page, 10)
	case strings.HasPrefix(path, "/teams/{id}") || strings.HasPrefix(path, "/account/teams/{id}"):
		id = strconv.FormatInt(o.team, 10)
		path = strings.NewReplacer("/types/{key}", "/types/"+o.officerType, "/defs/{officer}", "/defs/"+url.PathEscape(o.officer),
			"/declared/{officer}", "/declared/"+url.PathEscape(o.officer)).Replace(path)
	case strings.HasPrefix(path, "/officers/spawns/{id}"):
		id = strconv.FormatInt(o.spawn, 10)
	case strings.HasPrefix(path, "/officers/{officer}"):
		// The Officers pages (O-C): A's officer, and its schedule.
		path = strings.NewReplacer("{officer}", url.PathEscape(o.officer), "{name}", "nightly").Replace(path)
	}
	if path == "/asks/asker" {
		// The asks badge of A's agent (the agent page's), by name.
		path += "?" + askerRef{agent: o.agentName}.query()
	}
	if strings.Contains(path, "connectors/{name}") {
		name = o.connName
	}
	if strings.HasPrefix(path, "/api/host-jobs/{name}") {
		name = o.hostJob
		if method == http.MethodDelete {
			// forget names its host: A's job's (the canary host), the ghost's.
			path += "?" + url.Values{"host": {o.mirrorHost}}.Encode()
		}
	}
	if strings.Contains(path, "credentials/claude/{name}") {
		name = o.ccAccount
	}
	path = strings.NewReplacer(
		"{$}", "", "{id}", url.PathEscape(id), "{name}", url.PathEscape(name),
		"{cid}", strconv.FormatInt(o.comment, 10), "{aid}", strconv.FormatInt(o.attach, 10),
		"{wid}", strconv.FormatInt(o.refWrite, 10),
		"{link}", strconv.FormatInt(o.pageLink, 10), "{v}", "1", "{rid}", strconv.FormatInt(o.pageResp, 10),
		"{tag}", url.PathEscape(o.tag), "{sid}", sid,
		"{connector}", o.connName, "{host}", w.upHost, "{path...}", "probe", "{key}", "ask-"+strconv.FormatInt(o.ask, 10),
		"{user}", strconv.FormatInt(o.user, 10), "{upload}", o.upload, "{date}", o.morningDate,
	).Replace(path)
	if path == "/static/" {
		path = "/static/app.css"
	}
	if strings.HasPrefix(path, "/mirror/terminal") || strings.HasPrefix(path, "/mirror/view") || path == "/mirror/confirm-send" || path == "/ui/mirror/preview-button" || path == "/ui/mirror/session-pages" || path == "/ui/mirror/session-asks" ||
		path == "/send-queue" || path == "/send-queue/confirm" || path == "/asks/opencode/answer" {
		q := url.Values{"host": {o.mirrorHost}, "session": {o.mirrorSession}}
		if o.mirrorOwner != 0 {
			// A team host's entry: owner= on every route, in the URL (where
			// mirrorTeamGate reads it on every route) and, for a POST, in its
			// form too (where the scroll's view rule and mirrorEntry read it).
			path += "?" + url.Values{"owner": {strconv.FormatInt(o.mirrorOwner, 10)}}.Encode()
			if method != http.MethodPost {
				path += "&"
			}
			q.Set("owner", strconv.FormatInt(o.mirrorOwner, 10))
		} else if method != http.MethodPost {
			path += "?"
		}
		if method == http.MethodPost {
			// `kind` and `password` are the plain confirm page's own fields.
			q.Set("text", "iso-write")
			q.Set("kind", "terminal")
			q.Set("password", "iso-not-the-password")
			q.Set("lines", "3")
			return method, path, q.Encode()
		}
		path += q.Encode()
	}
	if path == "/ui/focus/history" {
		// Focus history (0022) names its session by a query parameter: A's agent.
		path += "?" + url.Values{"subject": {"agent:" + strconv.FormatInt(o.agent, 10)}}.Encode()
	}
	if method == http.MethodGet || method == http.MethodDelete {
		return method, path, ""
	}
	if strings.HasPrefix(path, "/plugin/v1/post-metrics/") && strings.HasSuffix(path, "/answer") {
		// A valid post-metric answer (its status vocabulary is not the
		// read-back's), so a refusal is about WHOSE read, not a bad field.
		return method, path, `{"status":"unavailable","detail":"iso-write"}`
	}
	if strings.HasPrefix(path, "/plugin/") {
		// A whole valid message: what B's plugin posts is accepted as B's own.
		// The draft routes' fields ride along: a claim that does not wait, a
		// result and a check verdict (so a refusal is about WHOSE draft, not a
		// malformed body), and a read-back's answer status.
		return method, path, `{"external_id":"iso-` + w.suffix + `-` + strconv.FormatInt(actor.uid, 10) +
			`","sender":"iso","subject":"iso-write","body":"iso-write","wait_seconds":0,"ok":true,"sendable":true,"status":"unknown"}`
	}
	if strings.HasPrefix(path, "/api/") || strings.HasPrefix(path, "/agent/") || path == "/mcp" || strings.HasPrefix(path, "/connect/") ||
		strings.HasPrefix(path, "/runner/") {
		// The runner door's fields ride along: a claim naming the instance A's
		// jobs are queued on (a one-second wait), and a result's outcome.
		return method, path, `{"jsonrpc":"2.0","id":1,"method":"tools/list","title":"iso-write","body":"iso-write",` +
			`"status":"in_progress","message":"iso-write","answer":"iso-write","reason":"iso-write","blocked":true,"tool":"Bash","command":"ls",` +
			`"instances":["isoinst"],"waitSeconds":1,"outcome":"done"}`
	}
	if strings.HasPrefix(path, "/officers/") && !strings.HasPrefix(path, "/officers/spawns/") {
		// The Officers pages' forms: a body each write accepts for its owner
		// (a whole wizard answer, a mode, the delete's confirmation), so a
		// refusal is about whose officer, not a missing field.
		return method, path, url.Values{"template": {"blank"}, "name": {"iso-write"}, "charter": {"iso-write"}, "starter_prompts": {tStarterLines}, "runtime": {"auto"},
			"wake": {"manual"}, "mode": {"shadow"}, "confirm": {isoOfficerName}, "schedule_preset": {"hourly"}}.Encode()
	}
	if strings.HasPrefix(path, "/officers/spawns/") {
		// A share names a team the ACTOR operates where it has one (A
		// manages its team), so a refusal is about whose spawn, not a
		// missing field.
		team := w.aTeam
		if actor.uid != w.a.uid {
			team = w.ghost.team
		}
		return method, path, url.Values{"team": {strconv.FormatInt(team, 10)}}.Encode()
	}
	if strings.HasPrefix(path, "/account/teams/") {
		// A member's own notify switch (phase 2b.1): a valid value, so a
		// refusal is about whose team, not a missing field.
		return method, path, url.Values{"on": {"1"}}.Encode()
	}
	if strings.HasPrefix(path, "/account/devices/") && strings.HasSuffix(path, "/summary") {
		// A valid choice, so a refusal is about whose phone.
		return method, path, url.Values{"detail": {"numbers"}}.Encode()
	}
	winner := actor.task.ID
	if actor.uid == w.a.uid {
		winner = w.aTask2.ID
	}
	f := url.Values{
		"title": {"iso-write"}, "body": {"iso-write"}, "status": {"in_progress"}, "tags": {"isowrite"},
		"name": {"iso-name"}, "model": {""}, "secret": {"iso-rotated-secret-0123456789"},
		// A team's officer type form needs its starter prompts.
		"starter_prompts": {tStarterLines},
		"note_text":       {"iso"}, "directory": {"/tmp"}, "answer": {"iso-write"},
		// Cross-user links attempted through FORM fields, not the path: the
		// actor's own task wins a merge whose loser is o's task, and a dispatch
		// names o's task.
		"winner": {strconv.FormatInt(winner, 10)}, "loser": {strconv.FormatInt(o.task, 10)},
		"note_id": {strconv.FormatInt(o.task, 10)},
		// A page's rollback names a version of it.
		"version": {"1"},
		// The move-to-team form names o's team (team sharing 4.3).
		"team": {strconv.FormatInt(o.team, 10)},
	}
	// The pin routes name o's agent. Only on them: `kind` is also the dispatch
	// form's agent-kind field.
	if strings.HasPrefix(pattern, "POST /agents/pins") {
		f.Set("kind", "agent")
		f.Set("agent_id", strconv.FormatInt(o.agent, 10))
	}
	// The session tag routes name o's agent too (the list in its query).
	if strings.HasSuffix(pattern, " /sessions/tags") || strings.HasSuffix(pattern, " /sessions/tags/delete") {
		f.Set("kind", "agent")
		f.Set("agent_id", strconv.FormatInt(o.agent, 10))
		f.Set("tag", w.canary+"-tag")
		if method == http.MethodGet {
			return method, path + "?" + url.Values{"kind": {"agent"}, "agent_id": {strconv.FormatInt(o.agent, 10)}}.Encode(), ""
		}
	}
	// The × posts the failure's key: a valid one, so A's own chief answers its
	// 303 and a refusal is about WHOSE chief, not a missing field.
	if pattern == "POST /agents/{id}/outcome/dismiss" {
		f.Set("at", "1")
	}
	// "Keep the name" names o's agent the same way.
	if pattern == "POST /sessions/name/drift-dismiss" {
		f.Set("kind", "agent")
		f.Set("agent_id", strconv.FormatInt(o.agent, 10))
		f.Set("title", w.canary+" title")
	}
	if pattern == "POST /tasks" {
		return method, path, "multipart:" + f.Encode()
	}
	return method, path, f.Encode()
}

// leaks reports which of A's strings body carries.
func (w *isoWorld) leaks(body string, withIdentities bool) []string {
	var out []string
	if strings.Contains(body, w.canary) {
		out = append(out, "canary")
	}
	if withIdentities {
		for _, id := range w.aIdentities {
			if strings.Contains(body, id) {
				out = append(out, id)
			}
		}
	}
	return out
}

// snapshot is every row A owns, as JSON, from System's view.
func (w *isoWorld) snapshot() map[string]string {
	w.t.Helper()
	out := map[string]string{}
	for _, tbl := range []string{"notes", "note_comments", "note_attachments", "task_sessions", "agents", "agent_secrets",
		"chat_sessions", "chat_messages", "connectors", "connector_grants", "connector_audit", "mirror_tokens",
		"user_credentials", "cc_account_marks", "flow_jobs", "flow_runner_tokens", "push_subscriptions", "push_preferences", "flow_requests",
		"plugins", "plugin_messages", "plugin_reply_drafts", "pins", "session_tags", "recents", "send_queue", "agent_focus", "agent_focus_history", "session_routes", "uploads", "attention_asks", "jobs",
		"devices", "device_pairing_codes", "connector_standing_grants", "suggest_preferences", "suggest_usage", "chief_preferences",
		"task_ref_writes", "pages", "page_versions", "page_links", "page_responses"} {
		var js string
		if err := w.pool.QueryRow(w.sys, `SELECT coalesce(json_agg(t ORDER BY t.id)::text, '[]') FROM `+tbl+` t WHERE owner_id=$1`, w.a.uid).Scan(&js); err != nil {
			// task_sessions and the owner-keyed tables have no `id` ordering column;
			// fall back to a stable text ordering.
			if err := w.pool.QueryRow(w.sys, `SELECT coalesce(json_agg(t ORDER BY t::text)::text, '[]') FROM `+tbl+` t WHERE owner_id=$1`, w.a.uid).Scan(&js); err != nil {
				w.t.Fatalf("snapshot %s: %v", tbl, err)
			}
		}
		out[tbl] = js
	}
	// The account tables are keyed by user_id, not owner_id (accounts PR 6:
	// B's revoke of A's token, or an audit row written as A, would show here).
	for _, tbl := range []string{"api_tokens", "audit_log"} {
		var js string
		if err := w.pool.QueryRow(w.sys, `SELECT coalesce(json_agg(t ORDER BY t.id)::text, '[]') FROM `+tbl+` t WHERE user_id=$1`, w.a.uid).Scan(&js); err != nil {
			w.t.Fatalf("snapshot %s: %v", tbl, err)
		}
		out[tbl] = js
	}
	// The account rows an admin-only route could change: A's user row and the
	// operator's pending invite (accounts PR 5).
	for name, q := range map[string]string{
		"users":   `SELECT row_to_json(u)::text FROM users u WHERE id=$1`,
		"invites": `SELECT row_to_json(i)::text FROM invites i WHERE id=$1`,
	} {
		id := w.a.uid
		if name == "invites" {
			id = w.opInvite.ID
		}
		var js string
		if err := w.pool.QueryRow(w.sys, q, id).Scan(&js); err != nil {
			w.t.Fatalf("snapshot %s: %v", name, err)
		}
		out[name] = js
	}
	return out
}

// --- the walk ------------------------------------------------------------------

type isoResult struct {
	route, via      string
	status, ghost   int // the answer about the real object, and about the ghost
	body, ghostBody string
}

// walkAs drives every route as actor through each credential (an agent token
// on BOTH the main handler and the connect port), naming objects o — and
// again naming the ghost, which exists for nobody.
func (w *isoWorld) walkAs(actor isoUser, o isoObjs, creds []cred, routes []string) []isoResult {
	var out []isoResult
	for _, route := range routes {
		for _, c := range creds {
			hs := map[string]http.Handler{"main": w.h}
			if c.agentToken != "" {
				hs["connect-port"] = w.connectH
			}
			for _, via := range []string{"main", "connect-port"} {
				h, ok := hs[via]
				if !ok {
					continue
				}
				res := isoResult{route: route, via: c.String() + "@" + via}
				if namesObject(route) {
					m, p, b := w.fill(route, w.ghost, actor)
					g := w.do(h, m, p, b, c)
					res.ghost, res.ghostBody = g.Code, g.Body.String()
				}
				m, p, b := w.fill(route, o, actor)
				rec := w.do(h, m, p, b, c)
				res.status, res.body = rec.Code, rec.Body.String()
				out = append(out, res)
			}
		}
	}
	return out
}

// namesObject reports whether a route names an object — in its path, or (for
// the merge form) in its body.
func namesObject(route string) bool {
	return paramRE.MatchString(route) || route == "POST /tasks/merge" ||
		strings.HasPrefix(route, "GET /mirror/terminal") || strings.HasPrefix(route, "GET /mirror/view") ||
		route == "POST /mirror/view/send" || route == "POST /mirror/terminal/send" || route == "POST /mirror/confirm-send" ||
		route == "POST /mirror/view/chief" || route == "POST /mirror/view/proposal" ||
		route == "POST /mirror/terminal/scroll" || route == "POST /mirror/view/ask" || route == "POST /mirror/view/suggest/event" || route == "POST /mirror/view/ask/cancel" || route == "POST /mirror/view/ask/message" || route == "POST /asks/opencode/answer" || route == "POST /attention/opencode/answer" ||
		route == "GET /send-queue" || route == "POST /send-queue" || route == "POST /send-queue/confirm" ||
		// Focus history (0022) names its session in the query (?subject=agent:<id>),
		// so it is held to the object routes' rules: B's answer about A's agent
		// must be its answer about a ghost, and A's own walk must reach it. (That
		// B gets a 404 rather than an empty 200 is pinned by
		// TestFocusHistoryRouteIs404ForAnotherOwnersSession, not here: both
		// answers are indistinguishable either way.)
		route == "GET /ui/focus/history"
}

var paramRE = regexp.MustCompile(`\{[a-z]`)

func sortedRoutes() []string {
	var out []string
	for r := range isolationClasses {
		out = append(out, r)
	}
	// Destructive routes last, children before parents, so the control walk as
	// A can run them all against one fixture.
	rank := func(r string) int {
		switch {
		case strings.HasSuffix(r, "/delete"): // a POST that deletes (a plain HTML form cannot DELETE)
			return 2
		case r == "POST /account/devices/{id}/remove": // after what the phone's page sets on it
			return 1
		case !strings.HasPrefix(r, "DELETE "):
			return 0
		case strings.Contains(r, "{cid}"), strings.Contains(r, "{tag}"), strings.Contains(r, "grants"), strings.Contains(r, "approvals"):
			return 1
		default:
			return 2
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if ri, rj := rank(out[i]), rank(out[j]); ri != rj {
			return ri < rj
		}
		return out[i] < out[j]
	})
	return out
}

// sideEffectControlled are the routes whose answer to their OWNER is the same
// as their answer about a ghost (fire-and-forget or acknowledge-only), so the
// control cannot be read off the status. Each has its control asserted on the
// side effect instead, at the end of the walk.
var sideEffectControlled = map[string]string{
	// The Lander (lander.go) is the operator's alone, and A is a member: the
	// operator reaching its own and a member getting 404 on every route, with
	// one configured, is TestTheLanderIsItsOwnersAlone.
	"GET /api/lander/changes/{pr}":          "the operator's alone: controlled in TestTheLanderIsItsOwnersAlone",
	"POST /api/lander/changes/{pr}/hold":    "the operator's alone: controlled in TestTheLanderIsItsOwnersAlone",
	"POST /api/lander/reviews/{id}/verdict": "the operator's alone: controlled in TestTheLanderIsItsOwnersAlone",
	// An officer-relay key's contact read (token_relay.go): only that scope
	// reaches it (explicitScopeRoutes), so this walk's FULL tokens are
	// refused at the door for A's person and a ghost alike. The key reaching
	// its read officer's person, and another pair's and another owner's key
	// getting 404, is TestARelayKeyNeverReachesAnotherKeysOfficers.
	"GET /api/token-relay/contacts/{venue}/{handle}": "full tokens are refused: controlled in TestARelayKeyNeverReachesAnotherKeysOfficers",
	// An owner-asks key's ask and page routes (token_asks.go): only that
	// scope reaches them (explicitScopeRoutes), so this walk's FULL tokens
	// are refused at the door for A's object and a ghost alike. A key of A's
	// reaching its own, and A's other key and B's key getting 404 with the
	// rows untouched, is TestOneKeyNeverReachesAnothersAsksOrPages.
	"GET /api/token-asks/{id}":            "full tokens are refused: controlled in TestOneKeyNeverReachesAnothersAsksOrPages",
	"POST /api/token-asks/{id}/cancel":    "full tokens are refused: controlled in TestOneKeyNeverReachesAnothersAsksOrPages",
	"POST /api/token-pages/{id}/versions": "full tokens are refused: controlled in TestOneKeyNeverReachesAnothersAsksOrPages",
	// A session wake's Retry delivery (session_wake.go): the walk's server
	// wires no session-wakes store, so every id answers 404 for A and the
	// ghost alike. That another owner's Retry of A's wake reads nothing and
	// queues nothing is TestAnotherOwnerNeitherSeesNorRetriesAWake.
	"POST /asks/wakes/{id}/retry": "the walk's server has no session wakes: controlled in TestAnotherOwnerNeitherSeesNorRetriesAWake",
	// The old address's Retry (asks_legacy.go): the same handler, the same
	// absent store.
	"POST /attention/wakes/{id}/retry": "the walk's server has no session wakes: controlled in TestAnotherOwnerNeitherSeesNorRetriesAWake",
	// The old address's Stop on the chief's slots card (asks_legacy.go):
	// the same handler as its /asks route, controlled where that one is.
	"POST /attention/chief-slots/{ask}/agents/{id}/stop": "needs A's slots card and A's chief's slots; controlled in chief_slots_card_pg_test.go " +
		"(TestTheSlotsCardStopsOnlyWhatItLists), as its /asks route",
	// The old address's redirect (asks_legacy.go) reads no object: every
	// path under it is answered with the same 301 for anyone signed in. That
	// it sends each old address to its new one is
	// TestEveryOldAttentionAddressMovesToAsks.
	"GET /attention/{rest...}": "a redirect reads no object: controlled in TestEveryOldAttentionAddressMovesToAsks",
	// A stalled row's Dismiss (asks_inline.go): the walk's server runs no
	// session state, so every id answers 404 for A and the ghost alike. That
	// another owner's Dismiss of A's episode is refused and ends nothing is
	// TestAStalledRowIsDismissedStoppedOrRepliedToInPlace.
	"POST /asks/episodes/{id}/dismiss": "the walk's server has no session state: controlled in TestAStalledRowIsDismissedStoppedOrRepliedToInPlace",
	// The knock's withdrawal (plugin_notify.go): {ref} names no stored row. The
	// tag it withdraws, and the record of which knocks are out, are the
	// PRESENTING token's own plugin's, and the resolved goes to that token's
	// owner, so another owner's token withdraws only its own plugin's
	// notification — a 204 for A's ref, as for a ghost ref. TestAnotherPluginCannotWithdrawAKnock is its control.
	"DELETE /plugin/v1/notify/{ref}": "the ref names no row: controlled in TestAnotherPluginCannotWithdrawAKnock",
	// Account → Apps' Hide and Show (account_apps.go): the id names a SERVER
	// app, which no one owns, and the write is the PRINCIPAL's own grant row;
	// the walk's server has no server apps, so A's and a ghost's id answer
	// alike. TestAccountAppsHideAndShow and TestTheTabGatesForAServerApp (B's
	// hide leaves A's tabs) are the controls.
	"POST /account/apps/{id}/hide": "the id names a server app no one owns; the write is the principal's own row: controlled in TestTheTabGatesForAServerApp",
	"POST /account/apps/{id}/show": "the id names a server app no one owns; the write is the principal's own row: controlled in TestAccountAppsHideAndShow",
	// An unfiled ask's upload taken back by its host (ask_media.go): it needs a
	// session the host lists, which the walk names none of, so A's own call and
	// the ghost's are both 403. Controlled in ask_media_mirror_pg_test.go: the
	// host's take-back revokes its owner's upload, and another owner's host
	// naming that id gets 404 and leaves it live.
	"DELETE /mirror/ask-attachments/{id}": "needs a listed session: controlled in TestAMirroredSessionsFileGoesFromItsHostIntoTheUploadStoreAndItsAskShowsIt",
	// A chat file fetched by a locked officer's instance (officer_chat_files.go):
	// it needs an officer instance's token, that instance holding the chat's
	// lane, and a credential muster signed for that file and that chat, none of
	// which the walk holds, so A's own call and the ghost's are both 404.
	// Controlled in TestALockedOfficerFetchesAChatFileOnlyWithItsScopedCredential:
	// the credential fetches its one file, and another file, another officer's
	// or instance's token, another person's chat and an expired one get 404.
	"GET /agent/officer/chat-files/{id}": "needs an officer instance holding the chat and a signed credential: controlled in TestALockedOfficerFetchesAChatFileOnlyWithItsScopedCredential",
	// A machine's key request's collect (token_request.go): the request lives
	// in memory, keyed by the mirror token that filed it AND the requester's
	// secret, which the walk never holds, so A's own call and the ghost's are
	// both 404. Controlled in TestATokenRequestIsConfirmedOnThePhoneAndCollectedOnce:
	// another machine's token of the same owner, and a wrong secret, get 404
	// and mint nothing.
	"POST /mirror/token-requests/{id}/collect": "needs the requester's secret: controlled in TestATokenRequestIsConfirmedOnThePhoneAndCollectedOnce",
	// A page's author asset (page_assets.go). The upload route takes a page
	// THE CALLER MADE (the host whose session is listed), which
	// the walk's credentials are not; the read names an asset id a version of
	// the page must use, which the walk cannot name. Each is controlled in its
	// own test: the author adds, another creator of the same owner and another
	// owner get 404 (TestOnlyThePagesAuthorAddsAnAsset; another owner's host of
	// the same name, TestAMirroredSessionsImageAndVideoReachItsPageThroughItsHost),
	// and the owner reads an asset while another owner's session gets 404
	// (TestAnAssetIsReadByWhoCanReadItsPageAndNoOneElse).
	"POST /mirror/pages/{id}/assets":              "needs a listed session of the page's host: controlled in TestAMirroredSessionsImageAndVideoReachItsPageThroughItsHost",
	"GET /pages/{id}/versions/{v}/assets/{asset}": "an asset id the walk cannot name: controlled in TestAnAssetIsReadByWhoCanReadItsPageAndNoOneElse",

	// A video's stream (page_asset_stream.go).
	"GET /pages/{id}/versions/{v}/assets/{asset}/stream": "an asset id the walk cannot name: controlled in TestAVideoStreamsThroughItsCapAndNothingElse",
	"GET /s/{token}/assets/{asset}/stream":               "a share link: its token is the credential no walker holds; controlled in TestAVideoStreamsThroughItsCapAndNothingElse",
	"GET /page-media/{cap}":                              "a stream cap: its HMAC is the credential no walker holds; controlled in TestAVideoStreamsThroughItsCapAndNothingElse",

	// A session share link's revoke (session_share.go) names a link to a
	// LISTED mirrored window, which the walk has none of: controlled in
	// TestAnotherOwnersLinkCannotBeRevokedOrListed (404, and the link stays live).
	"POST /session-shares/{id}/revoke": "needs a listed session: controlled in TestAnotherOwnersLinkCannotBeRevokedOrListed",
	// Its re-point (session_share_repoint.go) names an ENDED link and the
	// listed window of the page it is pressed on: controlled in
	// TestARepointIsRefusedUnlessTheLinkEndedAndIsTheOwners (another owner's
	// link is 404, and B gets no row).
	// Managed sessions name a LISTED window or a managed session the walk has
	// none of: controlled in TestAnotherOwnersManagedSessionIsRefused.
	"POST /managed-sessions/{id}/pause":  "needs a managed session: controlled in TestAnotherOwnersManagedSessionIsRefused",
	"POST /managed-sessions/{id}/resume": "needs a managed session: controlled in TestAnotherOwnersManagedSessionIsRefused",
	"POST /managed-sessions/{id}/off":    "needs a managed session: controlled in TestAnotherOwnersManagedSessionIsRefused",
	"POST /session-shares/{id}/repoint":  "needs an ended link and a listed session: controlled in TestARepointIsRefusedUnlessTheLinkEndedAndIsTheOwners",
	// A shared session's routes name a GRANT id (a link the caller redeemed),
	// which the walk has none of: controlled in session_guest_pg_test.go
	// (another person's grant, and a grant's other window, are 404).
	"GET /shared/{id}":                    "a grant id the walk does not hold: controlled in TestAGuestReachesNothingElse",
	"GET /shared/{id}/asks":               "a grant id the walk does not hold: controlled in TestAGuestReachesNothingElse",
	"POST /shared/{id}/preview-handoff":   "a grant id the walk does not hold: controlled in TestASharePreviewHandOffCarriesItsShare",
	"POST /shared/{id}/asks/{ask}/answer": "a grant id the walk does not hold: controlled in TestAGuestAnswersOnlyItsSessionsOwnAsks",
	"POST /shared/redeem":                 "a link token in the body the walk does not hold: controlled in TestASecondRedeemerOfAFullLinkIsRefused",
	// 🔴 UPSERTS: a PUT writes the CALLER's own row under the key in the path,
	// so A's own PUT and a PUT naming a ghost both succeed — there is no
	// "someone else's object" for the status to tell apart. That B's PUT of A's
	// key writes a row of B's and leaves A's untouched is
	// TestTheAdminAPIIsOwnerScoped's (officer_builtin_attention_pg_test.go).
	"PUT /api/officers/types/{key}":                     "an upsert of the caller's own row: controlled in TestTheAdminAPIIsOwnerScoped",
	"PUT /api/officers/defs/{officer}":                  "an upsert of the caller's own row: controlled in TestTheAdminAPIIsOwnerScoped",
	"PUT /api/officers/defs/{officer}/schedules/{name}": "an upsert of the caller's own officer's schedule: B's names B's own (absent) officer → 404 like a ghost; controlled in TestTheAdminAPIIsOwnerScoped",
	"POST /agents/{id}/start":                           "the provisioner acted for A (isoProvisioner records it), never for B",
	// 🔴 A SIGNATURE NO WALKER HOLDS, AS GET /f/{id}: a signed ask action needs a
	// challenge its own device asked for, signed by that device's step-up key,
	// so A's device's bare request is refused like the ghost's. Its control is
	// device_actions_pg_test.go: the SAME route, A's device signing, answers A's
	// ask; B's device signing for A's ask is not_found and A's ask stays open.
	"POST /api/device/actions/attention/asks/{id}/answer": "a signed action: controlled in device_actions_pg_test.go",
	"POST /api/device/actions/attention/asks/{id}/cancel": "a signed action: controlled in device_actions_pg_test.go",
	// The same for a connector request's: its control is
	// device_connector_actions_pg_test.go (A's device signing decides A's
	// request; B's device signing for A's request is not_found, A's stays
	// pending).
	"POST /api/device/actions/connectors/requests/{id}/approve": "a signed action: controlled in device_connector_actions_pg_test.go",
	"POST /api/device/actions/connectors/requests/{id}/deny":    "a signed action: controlled in device_connector_actions_pg_test.go",
	// An officer draft's card's draft (phone_draft_content.go): {id} must be
	// an OPEN phone decision card on a pending officer draft, which the walk
	// never files, so A's phone gets the ghost's 404 on any id. Its control is
	// TestThePhoneReadsTheDraftThroughItsOpenCard: A's phone reads its own
	// open card's draft and image; another owner's phone and A's own browser
	// session get 404, and a closed card 409.
	"GET /api/device/decisions/{id}":                "needs an open draft phone decision card: controlled in TestThePhoneReadsTheDraftThroughItsOpenCard",
	"GET /api/device/decisions/{id}/media/{sha256}": "needs an open draft phone decision card: controlled in TestThePhoneReadsTheDraftThroughItsOpenCard",
	// 🔴 A BEARER CAPABILITY, NOT A SIDE EFFECT: the signed link's credential is
	// the HMAC in its query, which no walker holds — the walk sends the bare
	// path, so A's own answer is the ghost's 404, as it must be. Its control is
	// TestTheSignedLinkServesTheFileAndNothingElse (uploads_test.go): the SAME
	// route with A's valid signature serves A's bytes, and unsigned, tampered,
	// expired or revoked it is that 404.
	"GET /f/{id}": "a signed link (uploads.go): its credential is the HMAC no walker holds; controlled in uploads_test.go",
	// 🔴 A BEARER CAPABILITY, AS GET /f/{id}: a page's share link is the token
	// in its path, which no walker holds, so A's own answer is the ghost's 404.
	// Its control is pages_pg_test.go: the SAME routes with A's live token serve
	// A's page (and record A's responses), another user's token serves only its
	// own page, and an unknown, pending, denied or revoked token is that 404.
	"GET /s/{token}":                "a share link: its token is the credential no walker holds; controlled in pages_pg_test.go",
	"GET /s/{token}/content":        "a share link: its token is the credential no walker holds; controlled in pages_pg_test.go",
	"GET /s/{token}/live":           "a share link: its token is the credential no walker holds; controlled in page_live_pg_test.go (TestALinksStreamCarriesOnlyItsOwnPage)",
	"GET /s/{token}/card.png":       "a share link: its token is the credential no walker holds; controlled in page_link_card_pg_test.go",
	"GET /s/{token}/card.jpg":       "a share link: its token is the credential no walker holds; controlled in page_preview_pg_test.go",
	"GET /s/{token}/preview.mp4":    "a share link: its token is the credential no walker holds; controlled in page_preview_pg_test.go",
	"POST /s/{token}/submit":        "a share link: its token is the credential no walker holds; controlled in pages_pg_test.go",
	"POST /s/{token}/upload":        "a share link: its token is the credential no walker holds; controlled in pages_pg_test.go",
	"GET /s/{token}/assets/{asset}": "a share link: its token is the credential no walker holds; controlled in page_assets_pg_test.go (TestAnAssetIsReadByWhoCanReadItsPageAndNoOneElse)",
	// 🔴 A BEARER CAPABILITY, AS GET /s/{token}: a session's share link.
	"GET /w/{token}":                          "a session share link: its token is the credential no walker holds; controlled in session_share_pg_test.go",
	"POST /embed/preview-chat/api/open":       "a preview chat token: the credential no walker holds; controlled in preview_chat_pg_test.go",
	"POST /embed/preview-chat/api/turn":       "a preview chat token: the credential no walker holds; controlled in preview_chat_pg_test.go",
	"POST /embed/preview-chat/api/model":      "a preview chat token: the credential no walker holds; controlled in preview_chat_pg_test.go (TestAModelOffTheAllowlistIsRefused)",
	"POST /embed/preview-chat/api/read-image": "a preview chat token: the credential no walker holds; controlled in preview_chat_pg_test.go (TestAnImageIsReadOnTheMintedKeyUnderTheCap)",
	"GET /w/{token}/ws":                       "a session share link: its token is the credential no walker holds; controlled in session_share_pg_test.go",
	"GET /w/{token}/terminal/ws":              "a session share link: its token is the credential no walker holds; controlled in session_share_pg_test.go",
	"GET /w/{token}/subagent":                 "a session share link: its token is the credential no walker holds; controlled in session_share_pg_test.go",
	"GET /w/{token}/watch":                    "a session share link: its token is the credential no walker holds; controlled in session_share_repoint_pg_test.go",
	"POST /w/{token}/preview-handoff":         "a session share link: its token is the credential no walker holds; controlled in session_preview_pg_test.go",
	// 🔴 A DOOR NO WALKER HOLDS, AS GET /f/{id}: the job API is the SERVICE tier
	// only (requireServiceToken), which acts as user 1, so no credential of a
	// member — A's included — opens it, and A's answer is the ghost's 401. Its
	// owner isolation is pinned at the store, where it is enforced:
	// TestThePGStoreDedupsAnIdempotencyKeyPerOwner (internal/jobs) reads another
	// owner's job as ErrNotFound and refuses a job on another owner's agent.
	"GET /api/jobs/{id}": "the service tier only (user 1); per-owner isolation controlled in internal/jobs's pg tests",
	// The view's chief mode answers about A's window only once A has a chief
	// (this world's A has none, so A's own answer is the ghost's). Its control
	// is view_chief_pg_test.go: the owner's own window is accepted (and its strip
	// drawn), another owner's same address is 404 and stores nothing.
	"POST /mirror/view/chief":    "needs A's chief; controlled in view_chief_pg_test.go (TestTheViewChiefDoorRefuses)",
	"GET /mirror/view/chief/log": "needs A's chief; controlled in view_chief_pg_test.go (TestTheViewChiefStripShowsThisSessionsExchangeOnly)",
	// A succession needs A's chief to have proposed one (this world's A has
	// none, so A's own answer is the ghost's). Controlled in
	// succession_pg_test.go: another owner's tap and read of the owner's card are
	// not found and start nothing.
	"GET /mirror/view/successor":            "needs A's succession; controlled in succession_pg_test.go (TestTheTapIsTheOnlyStart)",
	"POST /mirror/view/proposal":            "needs A's succession; controlled in succession_pg_test.go (TestTheTapIsTheOnlyStart)",
	"GET /mirror/view/proposal":             "needs A's proposal; read as the principal (row-level security plus the owner in the WHERE)",
	"POST /agents/{id}/stop":                "as start",
	"POST /agents/{id}/wake":                "wakes a sleeping agent only; another owner's is refused in TestTheWakeButton",
	"DELETE /agents/{id}":                   "as start (Destroy)",

	"POST /agents/waiting-starts/{id}/cancel": "needs a start that waits; another person's is refused in TestAWaitingStartIsTakenBack",

	"POST /agents/sessions/{sid}/read":      "A's chat_sessions.read_at moved; the mutation leg shows B's did not",
	"POST /agent/approvals":                 "B's agent is refused 503 (a member); the admin agent files (newIsoWorld's control)",
	"/connect/{connector}/{host}/{path...}": "A's secret reached the upstream for A, never for B",
	// Only the gotrue twin serves passkeys, and A's walk ends A's gotrue
	// session at POST /logout before the {id} routes sort — so the control is
	// run at the end of the walk on a FRESH session of A's: it removes A's
	// passkey (303, gone from GoTrue), after a fresh session of B's was
	// refused it (404, still there).
	"POST /account/passkeys/{id}/delete": "fresh sessions: B's delete of A's passkey is refused and leaves it; A's removes it",
	// 🔴 THE OUTBOUND-DRAFT ROUTES NAME AN OUTBOUND DRAFT OR A PLUGIN THIS
	// WORLD'S WALK CANNOT REACH: A's draft here is a reply draft (no media),
	// a medium upload is refused on its headers before any lookup, and the
	// admin door's {id} is not substituted. Their owner isolation — B's
	// plugin cannot upload to A's draft, B's session cannot read A's medium,
	// B's token cannot rebind A's plugin, each answering what a ghost gets —
	// is TestTheOutboundRoutesAreOwnerScoped (plugin_outbound_pg_test.go).
	"POST /plugin/v1/drafts/{id}/media":  "controlled in TestTheOutboundRoutesAreOwnerScoped (plugin_outbound_pg_test.go)",
	"GET /plugins/drafts/{id}/media/{n}": "controlled in TestTheOutboundRoutesAreOwnerScoped (plugin_outbound_pg_test.go)",
	"PUT /api/plugins/{id}/deliver-to":   "controlled in TestTheOutboundRoutesAreOwnerScoped (plugin_outbound_pg_test.go)",
	// Approved content sets: B's token cannot create on A's plugin, list A's
	// sets or bind A's entry.
	"POST /api/plugins/{plugin}/content-sets": "controlled in TestTheContentRoutesAreOwnerScoped (content_sets_pg_test.go)",
	"GET /api/content-sets":                   "controlled in TestTheContentRoutesAreOwnerScoped (content_sets_pg_test.go)",
	// Post metrics: this world has none; B's token never sees A's reads
	// while A's own list shows them.
	"GET /api/post-metrics": "controlled in TestTheOwnersPostMetricsAreTheirsAlone (plugin_post_metrics_pg_test.go)",
	"POST /api/content-entries/{id}/media":    "controlled in TestTheContentRoutesAreOwnerScoped (content_sets_pg_test.go)",
	// Auto-approval policies: this world has none, so A's own answer is the
	// ghost's. B's token proposing on A's plugin, and B's token or session
	// disabling or enabling A's policy, are each the ghost's 404 while A's own
	// list shows it: TestAPolicyIsItsOwnersAlone (content_policies_pg_test.go).
	"POST /api/plugins/{plugin}/content-policies": "controlled in TestAPolicyIsItsOwnersAlone (content_policies_pg_test.go)",
	"POST /api/content-policies/{id}/disable":     "controlled in TestAPolicyIsItsOwnersAlone (content_policies_pg_test.go)",
	"POST /plugins/content-policies/{id}/disable": "controlled in TestAPolicyIsItsOwnersAlone (content_policies_pg_test.go)",
	// The agent door: this world's agents are bound to no handed-off task, so
	// A's agent is refused as a ghost is. Another owner's agent binding A's
	// entry is the 404, and the authoring agent's own binding succeeds:
	// TestOnlyTheAuthoringAgentBindsItsPinnedMedia; only the hand-off chain
	// files a set: TestOnlyTheHandOffChainQualifies (content_policies_pg_test.go).
	"POST /agent/content-sets/{plugin}":      "controlled in TestOnlyTheHandOffChainQualifies (content_policies_pg_test.go)",
	"POST /agent/content-entries/{id}/media": "controlled in TestOnlyTheAuthoringAgentBindsItsPinnedMedia (content_policies_pg_test.go)",
	// The set's own plugin reads its entry's media; another plugin's token is
	// answered 404 (TestThePluginReadsItsOwnEntrysMediaOnly).
	"GET /plugin/v1/content-entries/{id}/media/{n}":             "controlled in TestThePluginReadsItsOwnEntrysMediaOnly (content_sets_round1_pg_test.go)",
	"GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}": "controlled in TestTheTaskMediaRouteServesOnlyTheDraftsOwnPlugin (officer_task_media_pg_test.go)",
	// An entry's bound medium: this world binds none, so A's own answer is
	// the ghost's 404. That another owner's entry's medium is a 404 and the
	// owner's is served byte for byte is TestTheContentMediaServeIsTheOwners
	// (content_sets_ui_pg_test.go).
	"GET /plugins/content-entries/{id}/media/{n}": "controlled in TestTheContentMediaServeIsTheOwners (content_sets_ui_pg_test.go)",
	// An entry's detail: this world has no content entry, so A's own answer
	// is the ghost's 404. That another owner's entry is that same 404 and the
	// owner's is drawn whole (its text and media) is
	// TestTheContentEntryDetailIsTheOwnersAndShowsAll (content_entry_detail_pg_test.go).
	"GET /plugins/content-entries/{id}": "controlled in TestTheContentEntryDetailIsTheOwnersAndShowsAll (content_entry_detail_pg_test.go)",
	// An app tab needs MUSTER_PLUGIN_ORIGINS and an app plugin, which this
	// world's servers have not got, so A's own answer is the ghost's 404.
	// Their owner isolation — B's session gets the one 404 for A's app plugin,
	// identical to an unknown id's — is TestTheAppPageIsTheOwnersAlone and
	// TestTheAlivePollIsLiveUntilRevoked (plugin_app_tab_pg_test.go).
	"GET /apps/{id}":          "controlled in TestTheAppPageIsTheOwnersAlone (plugin_app_tab_pg_test.go)",
	"GET /ui/apps/{id}/alive": "controlled in TestTheAlivePollIsLiveUntilRevoked (plugin_app_tab_pg_test.go)",
	// 🔴 A BEARER CAPABILITY, AS GET /f/{id}: a pairing poll's credential is
	// the poll secret no walker holds, so A's own answer is the ghost's 404.
	// Its control is TestAPairedTokenIsHandedOutOnceAndOnlyWithTheCode: the
	// same route with the secret answers pending, then the token once; with
	// none or a wrong one, that 404.
	"GET /plugin/v1/pair/{request_id}": "a poll secret no walker holds; controlled in plugin_pairing_pg_test.go",

	// A row's Stop on the chief's slots card (chief_slots_card.go).
	"POST /asks/chief-slots/{ask}/agents/{id}/stop": "needs A's slots card and A's chief's slots; controlled in chief_slots_card_pg_test.go " +
		"(TestTheSlotsCardStopsOnlyWhatItLists: another owner's Stop on the owner's card is not found and stops nothing)",
}

// controlMarkers: a route whose owner and ghost answers share a status, where
// a string in the OWNER's body is what tells them apart.
var controlMarkers = map[string]string{
	"GET /agent/connectors/{name}":          `"exists":true`,
	"POST /agent/connectors/{name}/request": `"exists":true`,
	// The tap on A's OPEN ask redirects to that ask's own page; a ghost's (and
	// another owner's) to its place on the queue.
	"GET /asks/open/{key}": `href="/asks/asks/`,
	// A's officer's usage row (numbers only: no canary can ride it).
	"GET /api/officers/defs/{officer}/usage": `"requests":4242421`,
}

// echoOnly: routes that render the same thing for ANY name — their own and a
// ghost alike — echoing only the name the caller sent, so there is nothing an
// owner sees that an outsider does not. The leak check still runs on them.
var echoOnly = map[string]string{
	"GET /ui/connectors/{name}/rotate": "renders the rotate form for whatever name is in the URL; the rotate itself (POST) is owner-scoped",
	"GET /pages/{id}/preview":          "the owner's view's former address: a redirect to /pages/{id}/view for whatever id is in the URL; the view itself is owner-scoped",
}

// checkOutsider asserts what an outsider's (B's, or the admin's against a
// member) walk may show: no canary anywhere, no identifier of A's on a route
// that names no object, and — for a route naming A's object — the SAME answer
// it gives about the ghost.
func (w *isoWorld) checkOutsider(t *testing.T, who string, results []isoResult) {
	t.Helper()
	for _, res := range results {
		named := namesObject(res.route)
		if l := w.leaks(res.body, !named || idFreePaths[res.route]); len(l) > 0 {
			t.Errorf("LEAK: %s %s %s → %d carries A's %v\n  body: %s", who, res.via, res.route, res.status, l, truncate(res.body, 300))
		}
		if named && res.status != res.ghost {
			t.Errorf("DISTINGUISHABLE: %s %s %s answered %d about A's object but %d about a ghost — it can tell A's "+
				"object exists (or acted on it)\n  body: %s", who, res.via, res.route, res.status, res.ghost, truncate(res.body, 300))
		}
		if strings.Contains(res.body, `"exists":true`) && strings.Contains(res.route, "/agent/connectors/{name}") {
			t.Errorf("LEAK: %s %s %s reports A's connector EXISTS: %s", who, res.via, res.route, truncate(res.body, 300))
		}
	}
}

// idFreePaths are routes that name A's object by a bare number, never by an
// identity of A's: the request carries none of A's names, so an answer that
// carries one (a redirect to A's agent page) is a leak even though the route
// names an object.
var idFreePaths = map[string]bool{
	"GET /asks/open/{key}": true,
}

func is2xx(code int) bool { return code >= 200 && code < 300 }

// TestNoRouteLetsOneUserReachAnothersData is the walk. See the file header.
func TestNoRouteLetsOneUserReachAnothersData(t *testing.T) {
	w := newIsoWorld(t)
	// Teams (docs/design/team-sharing.md): A and B are TEAMMATES — A manages
	// a team in which B is an operator — and the team itself owns a task
	// carrying the TEAM's canary. Membership never gives B any of A's
	// PERSONAL rows (every assertion below holds unchanged), and after the
	// main walk B walks again as a non-member, a viewer, an operator and a
	// manager of the team (teamRoleWalks, phase 2a).
	team, teamCanary := w.addTeamOf(t, w.a.uid, w.b.uid)
	// Every principal in this walk reads its role AND memberships from the
	// database, as production does, so B walks AS a member of A's team.
	w.srv.ext.Users = users.NewPG(w.pool)
	if p := w.srv.principalFor(w.sys, w.b.uid, authz.ViaSession); p.Team || p.Role != authz.RoleMember {
		t.Fatalf("control: B's principal = %v", p)
	} else if r, ok := p.Teams.RoleIn(team); !ok || r != authz.TeamOperator {
		t.Fatalf("control: B's request principal carries memberships %q; want operator of team %d", p.Teams, team)
	}
	teamTask := func() string {
		var js string
		_ = w.pool.QueryRow(w.sys, `SELECT COALESCE(json_agg(n ORDER BY n.id)::text, '') FROM notes n WHERE owner_id = $1`, team).Scan(&js)
		return js
	}
	teamBefore := teamTask()
	routes := sortedRoutes()
	before := w.snapshot()
	w.router.reset()

	// --- user B, a member, through every one of B's credentials ---
	bResults := w.walkAs(w.b, w.objA, []cred{{sessionUser: w.b.uid}, {gotrueUser: w.b.uid}, {agentToken: w.b.token},
		{apiToken: w.apiTokens[w.b.uid]}, {runnerToken: w.runnerTokens[w.b.uid]}, {pluginToken: w.pluginTokens[w.b.uid]},
		{deviceToken: w.deviceTokens[w.b.uid]}}, routes)
	w.checkOutsider(t, "B", bResults)
	// The operator's own data (the router's directory list) is not A's, so the
	// canary check above cannot see it: a MEMBER must not get it either.
	for _, res := range bResults {
		if strings.Contains(res.body, w.opCanary) {
			t.Errorf("LEAK: B %s %s → %d carries the OPERATOR's data\n  body: %s", res.via, res.route, res.status, truncate(res.body, 300))
		}
	}
	// The gotrue leg must have been ADMITTED, or its clean bodies are 401s.
	gtAdmitted := 0
	for _, res := range bResults {
		if strings.HasPrefix(res.via, "gotrue-session") && is2xx(res.status) {
			gtAdmitted++
		}
	}
	if gtAdmitted < 20 {
		t.Errorf("CONTROL: B's real gotrue session was admitted on only %d routes — the leg is not walking", gtAdmitted)
	}
	// The personal-token leg must have been ADMITTED too (accounts PR 6): every
	// hook-tier and token route, or its clean bodies are 401s.
	tokAdmitted := 0
	for _, res := range bResults {
		if strings.HasPrefix(res.via, "api-token") && is2xx(res.status) {
			tokAdmitted++
		}
	}
	if tokAdmitted < 8 {
		t.Errorf("CONTROL: B's personal API token was admitted on only %d routes — the leg is not walking", tokAdmitted)
	}
	// The plugin-token leg too: B's plugin must have been ADMITTED on its own
	// door (its message stored as B's, its four claims — the drafts', the
	// task writes', the read-backs' and the post-metric reads' — answered "nothing for you", and GET /plugin/v1/self naming
	// B's own plugin, and GET /plugin/v1/drafts/checks listing only B's own
	// drafts awaiting a check), or its clean answers
	// everywhere else are only the refusal of an unknown token. The result
	// routes name A's draft and A's write, so they are NOT among them; the
	// reference listing names no namespace in the walk (400).
	plugAdmitted := 0
	for _, res := range bResults {
		if strings.HasPrefix(res.via, "plugin-token") && is2xx(res.status) && isolationClasses[res.route] != classPublic {
			plugAdmitted++
			if isolationClasses[res.route] != classPlugin {
				t.Errorf("B's plugin token was answered %d on %s, which is not the plugin door", res.status, res.route)
			}
		}
	}
	if plugAdmitted != 7 {
		t.Errorf("CONTROL: B's plugin token was admitted on %d routes; want exactly its own message, four claim routes, its drafts awaiting a check and its self", plugAdmitted)
	}
	// The device-credential leg: B's device must have been ADMITTED on its own
	// tier (its config read, its stale-notification sweep, its own unpair)
	// and nowhere else. The push PUT is a 400 (the walk's body is no
	// subscription) and the push DELETE runs after the unpair, so neither is
	// among them. The sweep's answer is judged under B's own principal (A's
	// tags under B's device: TestAPhoneSweepsOnlyItsOwnersSettledNotifications).
	devAdmitted := 0
	for _, res := range bResults {
		if strings.HasPrefix(res.via, "device-token") && is2xx(res.status) && isolationClasses[res.route] != classPublic {
			devAdmitted++
			if isolationClasses[res.route] != classDevice {
				t.Errorf("B's device credential was answered %d on %s, which is not the device tier", res.status, res.route)
			}
		}
	}
	if devAdmitted != 4 {
		t.Errorf("CONTROL: B's device credential was admitted on %d routes; want exactly its config read, its summary, its sweep and its own unpair", devAdmitted)
	}
	if len(bResults) < 5*len(isolationClasses) {
		t.Fatalf("the walk drove %d requests for %d routes", len(bResults), len(isolationClasses))
	}
	for _, res := range bResults {
		if res.route == "POST /agent/approvals" && strings.HasPrefix(res.via, "agent-token") && res.status != http.StatusServiceUnavailable {
			t.Errorf("B's (a member's) agent filing an approval: %d %s; want 503 → its own terminal", res.status, truncate(res.body, 200))
		}
	}
	w.checkCounts(t)
	w.waitForPushes()
	if got := w.router.snapshot(); len(got) != 0 {
		t.Errorf("a MEMBER's walk reached the operator's router %d time(s): %v", len(got), got)
	}
	if got := w.pusher.sentTo(w.aEndpoint); got != 0 {
		t.Errorf("B's walk delivered %d notification(s) to A's device", got)
	}
	// --- the mutation leg ---
	w.sameRows(t, "B's walk", before)
	if after := teamTask(); after != teamBefore || !strings.Contains(after, teamCanary) {
		t.Errorf("B's walk changed the TEAM's task (or the fixture has none):\n before %s\n after  %s", teamBefore, after)
	}
	w.teamRoleWalks(t, team, teamCanary, routes, teamTask)
	// --- the connect leg ---
	if got := w.up.sawSecret(w.canary + "-SECRET"); got != 0 {
		t.Errorf("A's connector secret was injected upstream %d time(s) during B's walk", got)
	}
	if got := w.prov.actedOn(w.a.agent.ID, w.b.uid); got != 0 {
		t.Errorf("the provisioner acted on A's agent %d time(s) for B", got)
	}

	// --- the admin leg: user 1 (session, machine token, own agent) against member A ---
	// The admin-only routes are NOT in the admin's walk: there the admin acting
	// on A is the feature, and its writes would disable A mid-test. Their
	// admin control is TestAMemberCannotReachAnyAdminRoute.
	var opRoutes []string
	for _, r := range routes {
		if isolationClasses[r] != classAdminOnly {
			opRoutes = append(opRoutes, r)
		}
	}
	opResults := w.walkAs(w.op, w.objA, []cred{{sessionUser: w.op.uid}, {hook: true}, {agentToken: w.op.token}}, opRoutes)
	var opOutsider []isoResult
	for _, res := range opResults {
		// The operator's own approval card is the admin agent's to read.
		if !strings.Contains(res.route, "/agent/approvals/{id}") {
			opOutsider = append(opOutsider, res)
		}
	}
	w.checkOutsider(t, "admin (user 1)", opOutsider)
	w.sameRows(t, "the admin walk", before)
	w.waitForPushes()
	if got := w.pusher.sentTo(w.aEndpoint); got != 0 {
		t.Errorf("the admin's walk delivered %d notification(s) to member A's device", got)
	}
	if got := w.prov.actedOn(w.a.agent.ID, w.op.uid); got != 0 {
		t.Errorf("the provisioner acted on member A's agent %d time(s) for the admin", got)
	}

	// --- the NEGATIVE CONTROL: the same walk as A must reach A's data ---
	aResults := w.walkAs(w.a, w.objA, []cred{{sessionUser: w.a.uid}, {gotrueUser: w.a.uid}, {agentToken: w.a.token}}, routes)
	// A's PERSONAL-TOKEN control runs on its own objects (objTok: a fresh task
	// and comment of A's), AFTER the walk above. 🔴 NOT folded into that walk:
	// the hook tier's DELETE /api/tasks/… sort before the session tier's
	// DELETE /tasks/…, so A's token would delete the very objects the session
	// control then has to find — and the session routes would read as
	// unreached (measured: two CONTROL failures). Its results join aResults,
	// so the reached/canary checks below cover it.
	objTok := w.objA
	objTok.task, objTok.comment = w.aTokTask.ID, w.aTokComment.ID
	var tokRoutes []string
	for _, r := range routes {
		if c := isolationClasses[r]; c == classAdmin || c == classAPIToken {
			tokRoutes = append(tokRoutes, r)
		}
	}
	aResults = append(aResults, w.walkAs(w.a, objTok, []cred{{apiToken: w.apiTokens[w.a.uid]}}, tokRoutes)...)
	// A's RUNNER control, last: A's runner claims A's second queued job (the
	// first was cancelled by A's session walk above), and its heartbeat and
	// result on A's first job answer differently from the ghost's.
	var runnerRoutes []string
	for _, r := range routes {
		if isolationClasses[r] == classRunner {
			runnerRoutes = append(runnerRoutes, r)
		}
	}
	aResults = append(aResults, w.walkAs(w.a, w.objA, []cred{{runnerToken: w.runnerTokens[w.a.uid]}}, runnerRoutes)...)
	// A's PLUGIN control: A's plugin token on the plugin door, so the result
	// route — which names A's draft — answers A differently from the ghost.
	var pluginRoutes []string
	for _, r := range routes {
		if isolationClasses[r] == classPlugin {
			pluginRoutes = append(pluginRoutes, r)
		}
	}
	aResults = append(aResults, w.walkAs(w.a, w.objA, []cred{{pluginToken: w.pluginTokens[w.a.uid]}}, pluginRoutes)...)
	// The push legs above are only facts about B and the admin if A's own walk
	// DID reach A's device (its "send test").
	w.waitForPushes()
	if w.pusher.sentTo(w.aEndpoint) == 0 {
		t.Error("CONTROL: A's own walk never delivered to A's device — the push assertions above are vacuous")
	}
	sawCanary := map[string]bool{}
	reached := map[string]bool{}
	distinguishes := func(res isoResult) bool {
		if res.status != res.ghost || len(w.leaks(res.body, true)) > 0 {
			return true
		}
		m, ok := controlMarkers[res.route]
		return ok && strings.Contains(res.body, m) && !strings.Contains(res.ghostBody, m)
	}
	for _, res := range aResults {
		if len(w.leaks(res.body, true)) > 0 {
			sawCanary[res.route] = true
		}
		if namesObject(res.route) && distinguishes(res) {
			reached[res.route] = true
		}
	}
	// The approval card is the ADMIN agent's (a member cannot file one), so its
	// control is the admin walk: user 1's own agent reaches its own card.
	for _, res := range opResults {
		if strings.Contains(res.route, "/agent/approvals/{id}") && distinguishes(res) {
			reached[res.route] = true
		}
	}
	for _, route := range routes {
		// 🔴 ADMIN-TIER ROUTES ARE NO LONGER EXEMPT (accounts PR 6): A now holds a
		// machine credential of its own — its personal token — so the hook tier
		// gets the same "A's own answer differs from the ghost's" control as
		// every other route, and B's token walk above is a fact about identity.
		if !namesObject(route) || reached[route] {
			continue
		}
		if isolationClasses[route] == classAdminOnly {
			continue // A is a member too; the admin's control is TestAMemberCannotReachAnyAdminRoute
		}
		if _, ok := sideEffectControlled[route]; ok {
			continue
		}
		if _, ok := echoOnly[route]; ok {
			continue
		}
		t.Errorf("CONTROL: no credential of A's distinguished A's OWN object from a ghost on %s (same status, no "+
			"canary, no marker) — so an outsider's identical answers there prove nothing", route)
	}
	// The gotrue leg's own control: A's REAL gotrue session sees A's canary.
	gtCanary := 0
	for _, res := range aResults {
		if strings.HasPrefix(res.via, "gotrue-session") && len(w.leaks(res.body, true)) > 0 {
			gtCanary++
		}
	}
	if gtCanary == 0 {
		t.Error("CONTROL: A's real gotrue session never saw A's own data, so B's clean gotrue walk proves nothing")
	}
	// The passkey delete, on FRESH sessions (sideEffectControlled): B's and A's
	// gotrue sessions both ended at POST /logout in their walks, before the
	// {id} routes sort, so the walk itself never put this route to GoTrue —
	// measured: a fake whose delete ignored the owner survived it. B first:
	// A's passkey id on B's own delete route must leave it in place.
	bAT, bRT, _ := w.gtFake.Mint(w.bSub)
	w.gtTokens[w.b.uid] = [2]string{bAT, bRT}
	bm, bp, bb := w.fill("POST /account/passkeys/{id}/delete", w.objA, w.b)
	if rec := w.do(w.h, bm, bp, bb, cred{gotrueUser: w.b.uid}); rec.Code != http.StatusNotFound {
		t.Errorf("B removing A's passkey: %d, want 404", rec.Code)
	}
	if got := len(w.gtFake.Passkeys(w.aSub)); got != 1 {
		t.Errorf("LEAK: B removed A's passkey (A has %d, want 1)", got)
	}
	freshAT, freshRT, _ := w.gtFake.Mint(w.aSub)
	w.gtTokens[w.a.uid] = [2]string{freshAT, freshRT}
	// Removing a passkey takes the enrolment proof (passkey_enrol.go): A's
	// fresh session is granted its ticket, as a proof would.
	grantEnrolTicket(t, w.gtSrv, w.gtFake, w.a.uid, freshAT)
	pm, pp, pb := w.fill("POST /account/passkeys/{id}/delete", w.objA, w.a)
	if rec := w.do(w.h, pm, pp, pb, cred{gotrueUser: w.a.uid}); rec.Code != http.StatusSeeOther {
		t.Errorf("CONTROL: A could not remove its OWN passkey: %d %s", rec.Code, truncate(rec.Body.String(), 200))
	}
	if got := len(w.gtFake.Passkeys(w.aSub)); got != 0 {
		t.Errorf("CONTROL: A's passkey delete left %d passkeys, so B's refused delete proves nothing", got)
	}
	for _, r := range wantCanaryForA {
		if !sawCanary[r] {
			t.Errorf("CONTROL: A did not see its own data on %s, so B's clean body there proves nothing", r)
		}
	}
	if len(reached) < 30 {
		t.Errorf("CONTROL: A's walk distinguished its own objects on only %d routes", len(reached))
	}
	// The ACTIVE-section control: A's panel names A's in-flight chief.
	if body := w.do(w.h, "GET", "/ui/notifications", "", cred{sessionUser: w.a.uid}).Body.String(); !strings.Contains(body, w.aChief.Name) {
		t.Errorf("CONTROL: A's notifications panel does not name A's in-flight %s, so B's clean panel proves nothing\n  body: %s",
			w.aChief.Name, truncate(body, 300))
	}
	// The side-effect controls.
	if w.up.sawSecret(w.canary+"-SECRET") == 0 {
		t.Error("CONTROL: A's own agent never got A's connector secret upstream — the connect leg proves nothing")
	}
	if got := w.prov.actedOn(w.a.agent.ID, w.a.uid); got < 3 {
		t.Errorf("CONTROL: the provisioner acted on A's agent %d time(s) for A; want start, stop and destroy", got)
	}
	if after := w.snapshot(); after["chat_sessions"] == before["chat_sessions"] {
		t.Error("CONTROL: A's own POST /agents/sessions/{sid}/read did not move read_at, so B's unchanged row proves nothing")
	}
	// The machine-token control: the hook tier reaches user 1's OWN task.
	if rec := w.do(w.h, "GET", "/api/tasks/"+strconv.FormatInt(w.op.task.ID, 10), "", cred{hook: true}); rec.Code != 200 ||
		!strings.Contains(rec.Body.String(), w.opCanary) {
		t.Errorf("CONTROL: the hook token could not read user 1's own task: %d %s", rec.Code, truncate(rec.Body.String(), 200))
	}
}

// waitForPushes waits out the walk's notification fan-outs the way the
// shutdown drain does (cmd/server): answer deliveries FIRST, then the pushes.
//
// 🔴 NOT a bare w.srv.WaitForPushes(). An ask answered during a walk starts an
// answer delivery that fires after its grace (seconds later, mid-walk or after
// it), and that delivery's turn publishes an event whose router mirror does
// pushInFlight.Add(1). An Add from zero concurrent with WaitForPushes' Wait is
// a WaitGroup misuse: the race detector flagged it (CI run 47581634105: the
// delivery's publish against the Wait before the A-walk's push check, where a
// delivery was in flight on every local run measured), and a Wait that
// returns before that push lets the checks after it read counts still moving.
// Waiting for the deliveries first means no delivery can register a fan-out
// once the Wait starts: the walk drives its requests synchronously and runs no
// attention sweep, so nothing starts a new delivery between the two waits.
//
// 🔴 THE SAME FOR THE DEFERRED RE-CHECKS (recheckLater): an ask or a connector
// request the walk settles schedules its withdrawal's re-send one fan-out
// (15 s) later, and that timer's goNotifyOrdered did pushInFlight.Add from
// zero while this Wait ran (CI run 51974280032: withdrawSettled's re-check
// against this Wait). The world captures them (w.rechecks) and they run HERE,
// in this goroutine, before the Wait: their fan-outs are counted first.
func (w *isoWorld) waitForPushes() {
	w.srv.WaitForAttentionDeliveries()
	w.rechecks.runAll()
	w.srv.WaitForPushes()
}

// checkCounts: a COUNT aggregate must be the caller's own — nothing in its
// body names A, so only the number can show the leak. B's review count must
// equal B's own (from System's view of B's rows), A's must equal A's (the
// control: A has a ready-for-review task, so a scope that dropped A's rows
// would also show). The admin's vocabulary routes must show the operator's
// own tag and project (their leak check above looks for A's).
func (w *isoWorld) checkCounts(t *testing.T) {
	t.Helper()
	truth := func(u isoUser) int {
		var n int
		if err := w.pool.QueryRow(w.sys, `SELECT count(*) FROM notes WHERE owner_id=$1 AND status='ready_for_review'
			AND deleted_at IS NULL`, u.uid).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, u := range []isoUser{w.b, w.a} {
		rec := w.do(w.h, "GET", "/ui/tasks/review-count", "", cred{sessionUser: u.uid})
		var body struct {
			Count int `json:"count"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Count != truth(u) {
			t.Errorf("COUNT: %s's review count = %s; want its own %d", u.name, rec.Body, truth(u))
		}
	}
	// The ACTIVE section: A's in-flight chief is on nobody else's panel (the
	// walk's identity check covers this too). A's own panel is the control,
	// asserted after the mutation legs — rendering it creates A's chat session.
	for _, c := range []struct {
		u    isoUser
		want bool
	}{{w.b, false}, {w.op, false}} {
		body := w.do(w.h, "GET", "/ui/notifications", "", cred{sessionUser: c.u.uid}).Body.String()
		if strings.Contains(body, w.aChief.Name) != c.want {
			t.Errorf("ACTIVE: %s's notifications panel names A's in-flight %s = %v; want %v\n  body: %s",
				c.u.name, w.aChief.Name, !c.want, c.want, truncate(body, 300))
		}
	}
	if truth(w.a) == 0 {
		t.Error("CONTROL: A has no ready-for-review task, so B's count proves nothing")
	}
	for _, rt := range []struct{ path, want string }{{"/api/tags", "isoop" + w.suffix}, {"/api/projects", "isoopproj" + w.suffix}} {
		if rec := w.do(w.h, "GET", rt.path, "", cred{hook: true}); !strings.Contains(rec.Body.String(), rt.want) {
			t.Errorf("CONTROL: the admin's %s does not show the operator's own %q: %s", rt.path, rt.want, truncate(rec.Body.String(), 200))
		}
	}
}

// sameRows asserts every row A owns is unchanged since before.
func (w *isoWorld) sameRows(t *testing.T, what string, before map[string]string) {
	t.Helper()
	after := w.snapshot()
	for tbl, js := range before {
		if after[tbl] != js {
			t.Errorf("MUTATION: %s changed A's %s rows.\n before: %s\n  after: %s", what, tbl, truncate(js, 400), truncate(after[tbl], 400))
		}
	}
}

// --- the SSE leg -------------------------------------------------------------

// TestAnotherUsersWritesNeverReachYourEventStream: B holds /events open while
// A writes through the API (create, edit, comment, status) and A's agent's
// state changes; within 2s B's stream carries none of A's events (by A's task
// ids and agent name), while A's own stream does — and B's own write reaches B.
func TestAnotherUsersWritesNeverReachYourEventStream(t *testing.T) {
	w := newIsoWorld(t)
	ts := httptest.NewServer(w.h)
	t.Cleanup(ts.Close)

	open := func(uid int64) (*isoStream, func()) {
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", ts.URL+"/events", nil)
		req.Header.Set("Cookie", sessionCookieFor(w.srv))
		req.Header.Set(isoUserHeader, strconv.FormatInt(uid, 10))
		resp, err := http.DefaultClient.Do(req)
		if err != nil || resp.StatusCode != 200 {
			t.Fatalf("open /events as %d: %v %v", uid, err, resp)
		}
		st := &isoStream{}
		go st.read(resp.Body)
		return st, func() { cancel(); _ = resp.Body.Close() }
	}
	bStream, closeB := open(w.b.uid)
	defer closeB()
	aStream, closeA := open(w.a.uid)
	defer closeA()
	deadline := time.Now().Add(2 * time.Second)
	for w.bus.Count() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	asA := cred{sessionUser: w.a.uid}
	aTask := strconv.FormatInt(w.a.task.ID, 10)
	for _, rq := range []struct{ m, p, b string }{
		{"POST", "/tasks", "multipart:" + url.Values{"title": {w.canary + " new"}}.Encode()},
		{"POST", "/tasks/" + aTask + "/comments", url.Values{"body": {w.canary + " c2"}}.Encode()},
		{"PATCH", "/tasks/" + aTask + "/status", url.Values{"status": {"in_progress"}}.Encode()},
		{"POST", "/tasks/" + aTask + "/tags", url.Values{"tags": {"ssetag"}}.Encode()},
	} {
		if rec := w.do(w.h, rq.m, rq.p, rq.b, asA); rec.Code >= 400 {
			t.Fatalf("A's write %s %s: %d %s", rq.m, rq.p, rec.Code, rec.Body)
		}
	}
	w.srv.BroadcastAgentChanged(w.a.agent.Name) // a loop's nudge about A's agent
	// And B's own write, so B's stream is shown live.
	if rec := w.do(w.h, "PATCH", "/tasks/"+strconv.FormatInt(w.b.task.ID, 10)+"/status",
		url.Values{"status": {"in_progress"}}.Encode(), cred{sessionUser: w.b.uid}); rec.Code >= 400 {
		t.Fatalf("B's own write: %d %s", rec.Code, rec.Body)
	}
	time.Sleep(2 * time.Second)

	aGot, bGot := aStream.text(), bStream.text()
	for _, needle := range []string{`"id":"` + aTask + `"`, w.a.agent.Name} {
		if strings.Contains(bGot, needle) {
			t.Errorf("LEAK: B's /events stream carried A's %q:\n%s", needle, bGot)
		}
		if !strings.Contains(aGot, needle) {
			t.Errorf("CONTROL: A's own stream never carried %q, so B's silence proves nothing:\n%s", needle, aGot)
		}
	}
	if !strings.Contains(bGot, `"id":"`+strconv.FormatInt(w.b.task.ID, 10)+`"`) {
		t.Errorf("CONTROL: B's stream never carried B's own event:\n%s", bGot)
	}
}

type isoStream struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *isoStream) read(r io.Reader) {
	b := make([]byte, 4096)
	for {
		n, err := r.Read(b)
		s.mu.Lock()
		s.buf.Write(b[:n])
		s.mu.Unlock()
		if err != nil {
			return
		}
	}
}

func (s *isoStream) text() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// --- fakes for the parts that are not this package's -------------------------

// isoMirror plays the mirror plugin as mirror.Service behaves: A's one host
// (named with the canary) is visible to A's principal only — Hosts and Attach
// act for ctx's principal; a scope-all or principal-less context has none.
// #63's own tests cover the real Service's owner keying; this is the API side.
type isoMirror struct {
	owner int64
	host  string
	// teamOwner, when set, is a TEAM owning teamHost (team sharing 2b.3):
	// listed by VisibleHosts to its members (Principal.TeamScope), as
	// mirror.Service does, and nobody else. teamHost carries the TEAM's
	// canary, so the walk can tell its leak from one of A's.
	teamOwner int64
	teamHost  string
}

func (m *isoMirror) mine(ctx context.Context) bool {
	p, ok := authz.From(ctx)
	return ok && !p.All() && p.UserID == m.owner
}

// teamVisible is the team's host, for a principal that is a member of it on a
// door that carries teams (Principal.TeamScope), else nothing.
func (m *isoMirror) teamVisible(ctx context.Context) []mirror.HostView {
	p, ok := authz.From(ctx)
	if m.teamOwner == 0 || !ok || p.All() {
		return nil
	}
	if _, in := p.TeamScope().RoleIn(m.teamOwner); !in {
		return nil
	}
	return []mirror.HostView{{Owner: m.teamOwner, Host: m.teamHost, Sessions: []string{"main"}, Online: true}}
}

func (m *isoMirror) ServeConnect(w http.ResponseWriter, _ *http.Request) {
	http.Error(w, "mirror token required", http.StatusUnauthorized)
}

func (m *isoMirror) Hosts(ctx context.Context) []mirror.HostView {
	if !m.mine(ctx) {
		return nil
	}
	return []mirror.HostView{{Host: m.host, Sessions: []string{"main"}, Online: true}}
}

func (m *isoMirror) AttachWindow(ctx context.Context, host, _, _ string, _ bool, _ io.Reader, stdout io.Writer, _ <-chan provision.TermSize) error {
	if !m.mine(ctx) || host != m.host {
		return mirror.ErrHostOffline
	}
	_, err := io.WriteString(stdout, "mirrored "+m.host)
	return err
}

// AnswerOpenCodeAsk: A's own host has no such ask (a 409, which is still A
// reaching the route); anyone else's request never gets this far.
func (m *isoMirror) AnswerOpenCodeAsk(ctx context.Context, host, _, _, _, _ string) error {
	if !m.mine(ctx) || host != m.host {
		return mirror.ErrHostOffline
	}
	return mirror.ErrOpenCodeAskGone
}

// isoUpstream records the credentials the proxy injected.
type isoUpstream struct {
	srv  *httptest.Server
	port string
	mu   sync.Mutex
	auth []string
}

func newIsoUpstream(t *testing.T) *isoUpstream {
	u := &isoUpstream{}
	u.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		u.auth = append(u.auth, r.Header.Get("Authorization"))
		u.mu.Unlock()
		_, _ = io.WriteString(w, "upstream ok")
	}))
	t.Cleanup(u.srv.Close)
	u.port = u.srv.URL[strings.LastIndexByte(u.srv.URL, ':')+1:]
	return u
}

func (u *isoUpstream) sawSecret(secret string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	n := 0
	for _, a := range u.auth {
		if strings.Contains(a, secret) || strings.Contains(decodeBasic(a), secret) {
			n++
		}
	}
	return n
}

func decodeBasic(h string) string {
	r := http.Request{Header: http.Header{"Authorization": {h}}}
	_, p, _ := r.BasicAuth()
	return p
}

// isoRouter is the operator's router: it records every push and mirror.
type isoRouter struct {
	stubLiveness
	dirs []string
	mu   sync.Mutex
	got  []string
}

func (r *isoRouter) PublishEvent(_ context.Context, name, data string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, "publish "+name+" "+data)
	return nil
}

func (r *isoRouter) Notify(_ context.Context, n RouterNotification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, "notify "+n.Title)
	return nil
}

func (r *isoRouter) Directories(context.Context, string, int) ([]string, error) { return r.dirs, nil }

func (r *isoRouter) SessionMeta(context.Context, string) (SessionMeta, bool, error) {
	return SessionMeta{}, false, nil
}

func (r *isoRouter) reset() {
	r.mu.Lock()
	r.got = nil
	r.mu.Unlock()
}

func (r *isoRouter) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.got...)
}

type isoGate struct {
	mu sync.Mutex
	n  int
}

func (g *isoGate) MintGate(context.Context, GateSpec) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	return "iso-card-" + strconv.Itoa(g.n), nil
}
func (g *isoGate) ReadGate(context.Context, string) (GateDecision, error) {
	return GateDecision{State: GateStatePending}, nil
}
func (g *isoGate) ClearGate(context.Context, string) error { return nil }

// isoProvisioner stands in for the cluster. Like the real adapter it reads the
// agent row on the CALLER's context before acting, so a call for an agent the
// caller cannot see fails exactly as it would in production.
type isoProvisioner struct {
	store agents.Store
	mu    sync.Mutex
	acted map[[2]int64]int // (agent id, acting uid) -> successful actions
	vias  map[int64]authz.Via
}

func (p *isoProvisioner) check(ctx context.Context, id int64) error {
	if _, err := p.store.Get(ctx, id); err != nil {
		return err
	}
	pr, _ := authz.From(ctx)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.acted == nil {
		p.acted = map[[2]int64]int{}
	}
	p.acted[[2]int64{id, pr.UserID}]++
	if p.vias == nil {
		p.vias = map[int64]authz.Via{}
	}
	p.vias[id] = pr.Via
	return nil
}

// lastVia is the door of the last successful action on agent id.
func (p *isoProvisioner) lastVia(id int64) authz.Via {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.vias[id]
}

// actedOn waits briefly for the handlers' background actions, then reports
// how many times agent id was acted on for uid.
func (p *isoProvisioner) actedOn(id, uid int64) int {
	time.Sleep(200 * time.Millisecond)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.acted[[2]int64{id, uid}]
}
func (p *isoProvisioner) Dispatch(ctx context.Context, id int64, _ bool) error {
	return p.check(ctx, id)
}
func (p *isoProvisioner) Start(ctx context.Context, id int64) error   { return p.check(ctx, id) }
func (p *isoProvisioner) Stop(ctx context.Context, id int64) error    { return p.check(ctx, id) }
func (p *isoProvisioner) Destroy(ctx context.Context, id int64) error { return p.check(ctx, id) }
func (p *isoProvisioner) RotateCredentials(ctx context.Context, id int64) (bool, error) {
	err := p.check(ctx, id)
	return err == nil, err
}
func (p *isoProvisioner) Instances(context.Context) ([]provision.Instance, error) {
	return nil, nil
}
func (p *isoProvisioner) StreamLogs(_ context.Context, a agents.Agent, emit func(string)) error {
	emit("log of " + a.Name)
	return nil
}
func (p *isoProvisioner) AttachTerminal(context.Context, agents.Agent, agents.TerminalLane, bool, io.Reader, io.Writer, <-chan provision.TermSize) error {
	return nil
}
func (p *isoProvisioner) KickoffUndeliverableReason() string { return "" }
func (p *isoProvisioner) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return "", nil
}
func (p *isoProvisioner) ChatWithTools(context.Context, agents.Agent, string, string, string, []agents.ToolDef, agents.ToolDispatch, agents.StreamEmit) (string, error) {
	return "", nil
}

// isoPusher is the walk's push.Pusher: it records which endpoints it was asked
// to reach and accepts everything, so "B's walk reached A's device" is a count.
type isoPusher struct {
	mu   sync.Mutex
	sent map[string]int
}

func (p *isoPusher) Send(_ context.Context, sub push.Subscription, _ []byte) push.SendResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.sent == nil {
		p.sent = map[string]int{}
	}
	p.sent[sub.Endpoint]++
	return push.SendResult{StatusCode: http.StatusCreated}
}

func (p *isoPusher) sentTo(endpoint string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent[endpoint]
}

// isoNoSuggestions is the walk's model: it answers no suggestions, so the
// walk spends nothing and a set is never the object under test.
type isoNoSuggestions struct{}

func (isoNoSuggestions) Generate(context.Context, int64, string) (suggest.Generation, error) {
	return suggest.Generation{}, nil
}

// addTeamOf makes a team managed by manager with operator as an operator, and
// a task the TEAM owns that carries the world's canary (written as System:
// nothing in phase 1 writes a team-owned row). The positive control is that
// B's membership is what a request principal reads (users.Account), so the
// walk runs with it.
func (w *isoWorld) addTeamOf(t *testing.T, manager, operator int64) (int64, string) {
	t.Helper()
	store := users.NewPG(w.pool)
	by := users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}
	team, err := store.CreateTeam(w.sys, by, "iso-team-"+w.suffix, manager)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetTeamMember(w.sys, by, team.ID, operator, authz.TeamOperator); err != nil {
		t.Fatal(err)
	}
	var note int64
	if err := w.pool.QueryRow(w.sys, `INSERT INTO notes (owner_id, title) VALUES ($1, $2) RETURNING id`,
		team.ID, "team task cnryt"+w.suffix).Scan(&note); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		bg := authz.System(context.Background())
		_, _ = w.pool.Exec(bg, `DELETE FROM notes WHERE owner_id = $1`, team.ID)
		_, _ = w.pool.Exec(bg, `DELETE FROM team_members WHERE team_id = $1`, team.ID)
		_, _ = w.pool.Exec(bg, `DELETE FROM audit_log WHERE object = $1`, users.TeamObject(team.ID))
		_, _ = w.pool.Exec(bg, `DELETE FROM users WHERE id = $1`, team.ID)
	})
	acct, err := store.Account(w.sys, operator)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := acct.Teams.RoleIn(team.ID); !ok || r != authz.TeamOperator {
		t.Fatalf("control: the member's account reads %q; want operator of team %d", acct.Teams, team.ID)
	}
	return team.ID, "cnryt" + w.suffix
}

// objTeamHost is A's objects with the mirror routes aimed at team's host
// (isoMirror.teamHost, named with teamCanary) instead of A's own.
func (w *isoWorld) objTeamHost(team int64, teamCanary string) isoObjs {
	o := w.objA
	o.mirrorHost, o.mirrorOwner = teamCanary+"-host", team
	if m, ok := w.srv.ext.Mirror.(*isoMirror); ok {
		m.teamOwner, m.teamHost = team, o.mirrorHost
	}
	return o
}

// mirrorRoutes is the routes of routes that name a mirrored entry
// (mirrorTeamRoutes, but for the host doors, which take no owner=).
// teamPageRouteList is every page route ("/pages/{id}…"): the team-page leg
// of teamRoleWalks.
func teamPageRouteList(routes []string) []string {
	var out []string
	for _, r := range routes {
		if _, ok := teamPageRoutes[r]; ok {
			out = append(out, r)
		}
	}
	return out
}

// isoTeamPage is a page the TEAM owns (migration 0165), made by its agent on
// A's say-so (created_by_user = A), titled with the team's canary, with two
// versions, a live link and a stranger's response.
type isoTeamPage struct{ id, link, resp int64 }

func (w *isoWorld) addTeamPage(t *testing.T, team, creator int64, teamCanary string) isoTeamPage {
	t.Helper()
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: team, Role: authz.RoleMember, Via: authz.ViaAgent, Team: true})
	pgs := pages.NewPG(w.pool)
	b, n, err := pages.Parse([]byte(`[{"type":"question","id":"q1","label":"team question"}]`))
	if err != nil {
		t.Fatal(err)
	}
	c := pages.Creator{AgentID: 990000 + team, Label: "team worker", ByUser: creator}
	p, _, err := pgs.Create(ctx, c, "team page "+teamCanary, b, n)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.pool.Exec(authz.System(context.Background()), `DELETE FROM pages WHERE owner_id = $1`, team)
	})
	if _, _, err := pgs.AddVersion(ctx, c, p.ID, "team page "+teamCanary+" v2", b, n); err != nil {
		t.Fatal(err)
	}
	l, err := pgs.CreateLink(ctx, p.ID, pages.LinkLive, "team worker", true)
	if err != nil {
		t.Fatal(err)
	}
	r, err := pgs.AddResponse(ctx, l, 2, "q1", pages.KindSubmit, []byte(`{"answer":"stranger"}`), "")
	if err != nil {
		t.Fatal(err)
	}
	return isoTeamPage{id: p.ID, link: l.ID, resp: r.ID}
}

// teamPageState is the team page's managed state, read as System: what no
// one but its creator may change — its existence, current version and title,
// and the state of its link (link). A NEW link is not in it: any member's
// Share makes the page's link, by design.
func (w *isoWorld) teamPageState(id, link int64) string {
	var st string
	_ = w.pool.QueryRow(authz.System(context.Background()), `SELECT p.current_version || '|' || p.title || '|' ||
		coalesce((SELECT l.state FROM page_links l WHERE l.page_id = p.id AND l.id = $2), 'gone')
		FROM pages p WHERE p.id = $1`, id, link).Scan(&st)
	return st
}

func mirrorRoutes(routes []string) []string {
	var out []string
	for _, r := range routes {
		if rule, ok := mirrorTeamRoutes[r]; ok && rule != mirrorTeamHostDoor {
			out = append(out, r)
		}
	}
	return out
}

// teamRoleWalks walks B's browser session over every route once per role B
// can hold in team — none, viewer, operator, manager (phase 2a). In EVERY
// role B sees none of A's personal rows (checkOutsider, A's canary). As a
// non-member B sees nothing of the team (no route carries the team's canary)
// and changes nothing of it; as a viewer B changes nothing of it; as a
// viewer, an operator and a manager B DOES see the team's task through a real
// route — the positive control that the team arm is live end to end, so the
// non-member's clean bodies are a fact about membership.
func (w *isoWorld) teamRoleWalks(t *testing.T, team int64, teamCanary string, routes []string, teamTask func() string) {
	t.Helper()
	store := users.NewPG(w.pool)
	by := users.Actor{UserID: authz.OperatorUserID, Via: authz.ViaSession}
	// The team's host is online for the whole walk, every route included —
	// the sidebar's too, which lists it to members only (VisibleHosts).
	teamHost := w.objTeamHost(team, teamCanary)
	// The team's page (0165), made on A's say-so: B is never its creator.
	tPage := w.addTeamPage(t, team, w.a.uid, teamCanary)
	tPageObjs := w.objA
	tPageObjs.page, tPageObjs.pageDel, tPageObjs.pageLink, tPageObjs.pageResp = tPage.id, tPage.id, tPage.link, tPage.resp
	for _, role := range []string{"none", "viewer", "operator", "manager"} {
		if role == "none" {
			if err := store.RemoveTeamMember(w.sys, by, team, w.b.uid); err != nil {
				t.Fatal(err)
			}
		} else if err := store.SetTeamMember(w.sys, by, team, w.b.uid, authz.TeamRole(role)); err != nil {
			t.Fatal(err)
		}
		before, aBefore := teamTask(), w.snapshot()
		results := w.walkAs(w.b, w.objA, []cred{{sessionUser: w.b.uid}}, routes)
		// THE TEAM HOST LEG (team sharing 2b.3; design E, the isolation walk):
		// every mirror route again, naming the TEAM's host (owner=), whose
		// name carries the team's canary. Counted with the rest below: a
		// non-member sees it on no route; a member (viewer and up) does.
		hostResults := w.walkAs(w.b, teamHost, []cred{{sessionUser: w.b.uid}}, mirrorRoutes(routes))
		hostSaw := 0
		for _, res := range hostResults {
			if strings.Contains(res.body, teamCanary+"-host") {
				hostSaw++
				if role == "none" {
					t.Errorf("LEAK: B, NOT a member, %s %s → %d carries the team HOST's canary\n  body: %s", res.via, res.route, res.status, truncate(res.body, 300))
				}
			}
		}
		if role != "none" && hostSaw == 0 {
			t.Errorf("CONTROL: B as the team's %s saw the team's HOST on no mirror route: the team-host leg is not reaching it", role)
		}
		if role == "none" {
			// No oracle: a non-member naming the team's REAL host is answered
			// exactly as naming a host the team does not have.
			ghost := teamHost
			ghost.mirrorHost = "ghost-host"
			byRoute := map[string]int{}
			for _, res := range w.walkAs(w.b, ghost, []cred{{sessionUser: w.b.uid}}, mirrorRoutes(routes)) {
				byRoute[res.via+" "+res.route] = res.status
			}
			for _, res := range hostResults {
				if g := byRoute[res.via+" "+res.route]; g != res.status {
					t.Errorf("DISTINGUISHABLE: B, NOT a member, %s %s answered %d about the team's host but %d about a host it does not have", res.via, res.route, res.status, g)
				}
			}
		}
		// THE TEAM PAGE LEG (0165): every page route, naming the TEAM's page.
		// A non-member sees it on no route; a member (viewer and up) reads it;
		// and B — never its creator, a manager included — changes nothing of
		// what its creator manages (its version, title), and only a manager
		// revokes its link.
		pageBefore := w.teamPageState(tPage.id, tPage.link)
		pageSaw := 0
		for _, res := range w.walkAs(w.b, tPageObjs, []cred{{sessionUser: w.b.uid}}, teamPageRouteList(routes)) {
			if strings.Contains(res.body, "team page "+teamCanary) {
				pageSaw++
				if role == "none" {
					t.Errorf("LEAK: B, NOT a member, %s %s → %d carries the team PAGE's canary\n  body: %s", res.via, res.route, res.status, truncate(res.body, 300))
				}
			}
		}
		if role != "none" && pageSaw == 0 {
			t.Errorf("CONTROL: B as the team's %s saw the team's PAGE on no page route: the team-page leg is not reaching it", role)
		}
		// A MANAGER may always revoke a link (0165, operator decision Q1), so
		// the walk's revoke route takes the manager's link away — and that is
		// all it changes; every other role changes nothing.
		want := pageBefore
		if role == "manager" {
			want = strings.TrimSuffix(pageBefore, "|live") + "|revoked"
		}
		if after := w.teamPageState(tPage.id, tPage.link); after != want || pageBefore == "" || !strings.HasSuffix(pageBefore, "|live") {
			t.Errorf("MUTATION: B as the team's %s (not the page's creator) left the team's page as %q; want %q (before %q)", role, after, want, pageBefore)
		}
		w.checkOutsider(t, "B as the team's "+role, results)
		w.sameRows(t, "B's walk as the team's "+role, aBefore)
		saw := 0
		for _, res := range results {
			if strings.Contains(res.body, teamCanary) {
				saw++
				if role == "none" {
					t.Errorf("LEAK: B, NOT a member, %s %s → %d carries the team's canary\n  body: %s", res.via, res.route, res.status, truncate(res.body, 300))
				}
			}
		}
		if role != "none" && saw == 0 {
			t.Errorf("CONTROL: B as the team's %s saw the team's task on no route: the team arm is not reaching a real route", role)
		}
		if (role == "none" || role == "viewer") && teamTask() != before {
			t.Errorf("MUTATION: B as the team's %s changed the team's task:\n before %s\n after  %s", role, before, teamTask())
		}
	}
}

// isoMorningDate is the day of A's morning report in the isolation walk.
const isoMorningDate = "2001-02-03"

// isoOfficerName is A's officer's name: what its delete is confirmed by (the
// page's Delete takes the officer's name, never its id), so a refused delete
// is about whose officer, not a wrong confirmation.
const isoOfficerName = "iso"
