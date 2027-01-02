package api

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/devices"
	"github.com/ZacxDev/muster/internal/flows"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/previewchat"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// Accounts PR 2/6: every authenticated route reaches its handler carrying an
// authz.Principal, and the Principal names the door that admitted it.
//
// 🔴 THE CLASSIFICATION BELOW IS EXHAUSTIVE OVER routes.golden, BOTH WAYS. A
// route in the golden that is not classified fails (a new route must say
// which door it is behind, or that it is deliberately public); a route
// classified here that is not in the golden fails (a stale entry would keep
// vouching for a route that no longer exists). Public is an ALLOWLIST, not
// the default.

const (
	pHookToken    = "principal-test-hook-token-0123456789abcdef"
	pServiceToken = "principal-test-service-token-0123456789abcd"
	pPassword     = "principal-test-operator-password"
	// pAPIToken is shaped like a minted personal token (apitokens.ShapeOK) so
	// it reaches the store; principalAPITokens resolves it to user 1.
	pAPIToken = "mst_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// pOwnerAsksToken is the walk's owner-asks key: the token-tier routes
	// only that scope reaches (ownerAsksRoutes) are walked with it, since a
	// full key is refused them by design (explicitScopeRoutes).
	pOwnerAsksToken = "mst_BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	// pOfficerRelayToken is the walk's officer-relay key, for the routes
	// only that scope reaches (officerRelayRoutes).
	pOfficerRelayToken = "mst_CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC"
	// pOfficerItemsToken is the walk's officer-items-read key, for the one
	// route only that scope reaches (explicitScopeRoutes).
	pOfficerItemsToken = "mst_DDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDDD"
	// pErrorReportToken is the walk's error-report key, for the intake's one
	// route (explicitScopeRoutes: no other key reaches it).
	pErrorReportToken = "mst_EEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEE"
	pAgentToken       = "principal-test-agent-own-token-0123456789"
	// pRunnerToken is shaped like a minted flow runner token
	// (flows.RunnerTokenShapeOK); principalFlows resolves it to user 1.
	pRunnerToken = "mfr_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// pPluginToken is shaped like a minted plugin token (plugins.TokenShapeOK);
	// principalPlugins resolves it to user 1.
	pPluginToken = "mpl_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// pServerPluginToken is a SERVER app's token (migration 0172), and
	// pServerSubject the subject its act-for header names; principalPlugins
	// resolves the subject to a live grant of user 1.
	pServerPluginToken = "mpl_SSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSSS"
	pServerSubject     = "c3ViamVjdC1mb3ItdGVzdA"
	// A mirror host token's shape (mirror.TokenShapeOK): mmt_ + 43 base64url.
	pMirrorToken = "mmt_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// A paired device's credential (devices.ShapeOK): mdv_ + 43 base64url;
	// principalDevices resolves it to user 1.
	pDeviceToken = "mdv_AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	// A page's share-link token (pages.TokenShapeOK): 43 base64url;
	// principalPages resolves it to a link of user 1's.
	pPageToken = "PPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPP"
	// A session share link's token (sessionshare.TokenShapeOK): 43 base64url;
	// principalSessionShares resolves it to a live link of user 1's.
	pSessionLinkToken = "WWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWWW"
	// pPreviewChatToken is a preview chat token (previewchat.TokenShapeOK).
	pPreviewChatToken = "mpc_PPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPPP"
)

// serverNobodyRoutes are served ONLY to a server app's token and act as
// NOBODY: no request principal at all (admitServerPlugin with no subject).
// They are bearer routes, not public ones; TestServerAppNobodyRoutesCarryNoPrincipal
// drives them.
var serverNobodyRoutes = []string{
	"POST /plugin/v1/owners/check",
}

// publicRoutes are served with no credential and therefore no Principal.
var publicRoutes = []string{
	// Plugin pairing (plugin_pairing.go): a plugin with no token asks for one,
	// and collects it with its poll secret. A request only waits for its
	// owner's approval, which must name the code the plugin printed.
	"POST /plugin/v1/pair",
	"GET /plugin/v1/pair/{request_id}",
	// The admin claim (accounts PR 4): how an anonymous visitor holding a
	// single-use link stops being anonymous, like /login.
	"GET /auth/claim",
	"POST /auth/claim",
	// Invite redemption and the password reset (accounts PR 5): the same
	// shape — a single-use link held by a visitor with no session yet.
	"GET /invite",
	"POST /invite",
	// A guest account through a full-access session link (session_guest.go):
	// the link in the body is the authority, as an invite's.
	"POST /shared/join",
	"GET /auth/reset",
	"POST /auth/reset",
	// Passkey sign-in: like POST /login, how a visitor with no session stops
	// being anonymous (browser listener + same-origin only).
	"POST /auth/passkey/options",
	"POST /auth/passkey/verify",
	// The sign-in pages' background cache clear: answers Clear-Site-Data to
	// the asking browser, reads no cookie and touches no state (same-origin
	// only).
	"POST /auth/clear-caches",
	// Sign in with the muster app (signin_app.go): a signed-out browser starts
	// a request, polls it by its binding cookie and redeems the approval; the
	// phone's page only moves the code out of the fragment. POST /auth/qr
	// shows a signed-out phone a sign-in link and hands a signed-in one to
	// requireOperatorWrite.
	"POST /login/app",
	"GET /login/app/status",
	"POST /login/app/redeem",
	"GET /auth/qr",
	"POST /auth/qr",
	// Single sign-on (oidc_signin.go): the start sends a signed-out browser to
	// the provider; the callback is where the provider sends it back, and
	// finds its user by the link (or makes a member).
	"GET /auth/oidc/start",
	"GET /auth/oidc/callback",
	"GET /apple-touch-icon-precomposed.png",
	"GET /apple-touch-icon.png",
	"GET /favicon.ico",
	"GET /health",
	"GET /login",
	"GET /manifest.webmanifest",
	// The Android app's Digital Asset Links: fetched by Android's verifier
	// with no session; configuration only, nothing per-user (assetlinks.go).
	"GET /.well-known/assetlinks.json",
	// The Android shell's sign-in origins: read before the first sign-in (so
	// before pairing) with no credential; configuration only (device_web.go).
	"GET /api/device/web",
	// Instance branding (branding.go): the server's name and logo, read on the
	// sign-in page and by the apps before they sign in; nothing per-user.
	"GET /api/instance",
	"GET /brand/logo.png",
	"GET /brand/icon-192.png",
	"GET /brand/icon-512.png",
	// The plugin UI kit (theme.go, docs/ui-kit.md): the build's components and
	// the server's theme, linked by plugins on other origins; nothing
	// per-user (TestTheKitCarriesNoSessionOrUserData).
	"GET /ui-kit/v1/kit.css",
	"GET /ui-kit/v1/theme.css",
	"GET /ui-kit/v1/icons.svg",
	"GET /ui-kit/v1/kit.js",
	"GET /ui-kit/v1/pdf.mjs",
	"GET /ui-kit/v1/pdf.worker.mjs",
	// The preview chat's frame: it reads no credential; the chat token
	// reaches its API routes in a header (preview_chat.go).
	"GET /embed/preview-chat",
	// ⚠ NOT UNAUTHENTICATED: the mirror plugin's host connection. No muster door
	// admits it and no request Principal is attached — internal/mirror
	// authenticates its own per-host mirror token (mirror_tokens, looked up under
	// authz.System), and the token's OWNER is what its sessions are registered
	// under. It 404s with the plugin off.
	"GET /mirror/connect",
	// ⚠ NOT UNAUTHENTICATED either: the AskUserQuestion hook's door
	// (mirror_ask.go). Like /mirror/connect, the plugin authenticates its own
	// mirror token (mirror.Service.AuthenticateHost); no request Principal.
	"POST /mirror/ask",
	// `muster host join` (host_join.go): a machine with no token yet starts
	// an attempt, waits on it by its binding and cancels it. No door, no
	// Principal: the token the wait hands over is minted by an owner's fresh
	// browser session (POST /account/hosts/add/approve), under THAT principal.
	"POST /mirror/join",
	"POST /mirror/join/wait",
	"POST /mirror/join/cancel",
	"GET /readyz",
	// ⚠ NOT UNAUTHENTICATED EITHER: a file attachment's signed link (uploads.go).
	// No door admits it and no Principal is attached — the HMAC over the id and
	// expiry in its query IS the credential (internal/uploads.Signer.Verify),
	// and the one row it names is read under the system principal after that.
	// It 404s with uploads off.
	"GET /f/{id}",
	// ⚠ NOT UNAUTHENTICATED EITHER: a page's media stream (page_asset_stream.go).
	// No door admits it: the HMAC over the cap's fields IS the credential, and
	// only then does the route admit the cap's user through the share link's
	// own door (ViaPageLink) for that one asset's read. It 404s with uploads
	// off.
	"GET /page-media/{cap}",
	"GET /static/",
	"GET /sw.js",
	"POST /login",
	"POST /logout",
	// ⚠ NOT UNAUTHENTICATED: the Android app redeeming a pairing code
	// (devices.go). No door admits it and no Principal is attached — the
	// single-use code, minted by a signed-in session, IS the authority
	// (devices.PGStore.Redeem, under System). Throttled per client address.
	"POST /api/device/pair",
	// The officer LLM proxy's catch-all (officer_llm.go): every path under
	// /llm/ but POST /llm/v1/messages and /responses is refused 404 before any credential is
	// read, so it attaches no Principal and serves nothing.
	"/llm/",
}

// routeVias is, for every non-public route, each door that admits it.
// A route behind requireHookOrServiceToken has two.
var routeVias = map[authz.Via][]string{
	authz.ViaSession: {
		// Plugins (0015): the page and its forms (404 while plugins are off).
		"GET /plugins",
		"POST /plugins",
		// A viewer hand-off's mint (plugin_handoffs.go).
		"POST /plugin-handoffs",
		// An app tab's page and its alive poll (plugin_app.go).
		"GET /apps/{id}",
		"GET /ui/apps/{id}/alive",
		"POST /plugins/{id}/revoke",
		"POST /plugins/{id}/draft-checks",
		"POST /plugins/{id}/chief-judges",
		"POST /plugins/{id}/tasks",
		"POST /plugins/{id}/threads",
		"POST /plugins/{id}/trusted-senders",
		"POST /plugins/{id}/post-metrics",
		"POST /plugins/{id}/deliver-to",
		"POST /plugins/{id}/chief-extension",
		"POST /plugins/{id}/autostart",
		"POST /plugins/{id}/approve-chief-instructions",
		"POST /plugins/pair/{id}/approve",
		"POST /plugins/pair/{id}/deny",
		"GET /plugins/drafts/{id}/media/{n}",
		"GET /plugins/content-entries/{id}/media/{n}",
		"GET /plugins/content-entries/{id}",
		"POST /plugins/content-sets/{id}/decide",
		"POST /plugins/content-sets/{id}/suspend",
		"POST /plugins/content-entries/{id}/veto",
		"GET /plugins/content-policies",
		"POST /plugins/content-policies/{id}/enable",
		"POST /plugins/content-policies/{id}/disable",
		"POST /plugins/content-templates/{id}/suspend",
		"POST /plugins/content-templates/{id}/resume",
		"POST /plugins/drafts/{id}/approve",
		"POST /plugins/drafts/{id}/reject",
		"POST /plugins/drafts/{id}/retry",
		"POST /plugins/outreach-batches/{id}/decide",
		"POST /plugins/messages/{id}/retry",
		// Shareable pages (pages.go): the owner's Pages screen, their own view
		// of a page (and its former address), and writes — their own
		// responses from that view included.
		"GET /pages",
		"GET /pages/{id}",
		"GET /pages/{id}/view",
		"GET /pages/{id}/live",
		"GET /pages/{id}/switcher",
		"GET /pages/{id}/preview",
		// notify_owner's tap target (notify_owner.go).
		"GET /notify/open",
		"GET /pages/{id}/versions/{v}/content",
		"GET /pages/{id}/responses/{rid}/raw",
		"POST /pages/{id}/versions/{v}/submit",
		"POST /pages/{id}/versions/{v}/upload",
		// An author's asset, as the owner's view of a version reads it
		// (page_assets.go).
		"GET /pages/{id}/versions/{v}/assets/{asset}",
		// Its stream's cap, for a video or audio asset (page_asset_stream.go).
		"GET /pages/{id}/versions/{v}/assets/{asset}/stream",
		"POST /pages/{id}/links/{link}/revoke",
		"POST /pages/{id}/share",
		// A person's shared sessions: their full-access grants (session_guest.go).
		"GET /shared",
		"GET /shared/{id}",
		"GET /shared/{id}/asks",
		"POST /shared/{id}/asks/{ask}/answer",
		"POST /shared/redeem",
		"POST /shared/{id}/preview-handoff",
		// A mirrored session's share links, the owner's side (session_share.go).
		"GET /session-shares",
		"POST /session-shares",
		"POST /session-shares/{id}/revoke",
		"POST /session-shares/{id}/repoint",
		// Managed sessions (managed_sessions_ui.go).
		"GET /managed-sessions",
		"GET /managed-sessions/line",
		"POST /managed-sessions",
		"POST /managed-sessions/{id}/pause",
		"POST /managed-sessions/{id}/resume",
		"POST /managed-sessions/{id}/off",
		"POST /pages/{id}/share/rotate",
		"POST /pages/{id}/share/revoke",
		"GET /pages/{id}/card",
		"GET /pages/{id}/link-picture",
		"POST /pages/{id}/rollback",
		"POST /pages/{id}/capabilities",
		"POST /pages/{id}/capabilities/request",
		"POST /pages/{id}/delete",
		// Routing rules (routing_rules.go) and the usage page (usage.go).
		"GET /rules",
		"POST /rules/{id}/disable",
		"POST /rules/{id}/enable",
		"POST /rules/{id}/delete",
		"GET /usage",
		// The answer-attempt log's page (answers_page.go).
		"GET /answers",
		// The morning report's page (morning_report.go).
		"GET /morning",
		"GET /morning/{date}",
		// The Work report's page (fleet_report_read.go): the fleet report
		// with no chief turn.
		"GET /fleet-report",
		// The attention queue (0023): the page, its list, the badge and the forms.
		"GET /asks",
		"GET /asks/items",
		"GET /asks/drafts",
		// The Asks History page (asks_history.go): the caller's own Done,
		// decided drafts, nudges and log.
		"GET /asks/history",
		// The Asks page's Log tab (ask_log_read.go): the caller's own asks.
		"GET /asks/log",
		// A session page's asks badge (attention_asker.go).
		"GET /asks/asker",
		// A notification's tap: its item's target, resolved when tapped.
		"GET /asks/open/{key}",
		// An ask's own page, where its tap lands (attention_ask_page.go).
		"GET /asks/asks/{id}",
		// An ask's attachment (ask_media.go), to who may read the ask.
		"GET /asks/asks/{id}/attachments/{upload}",
		"GET /asks/badge",
		"POST /asks/asks/{id}/answer",
		"POST /asks/asks/{id}/cancel",
		// A step-up card decided in the browser behind a passkey ceremony made
		// for it (stepup_web_confirm.go): the session's own user, re-proven.
		"POST /asks/asks/{id}/stepup/passkey/options",
		"POST /asks/asks/{id}/stepup/passkey/verify",
		"POST /asks/asks/{id}/redeliver",
		// A scheduled job's notice's buttons (hostjobs_notice.go): Run again,
		// Pause, Resume, on the job the session's own item names.
		"POST /asks/asks/{id}/job",
		// A row's Stop on the chief's slots card (chief_slots_card.go): the
		// session's own card and one of its own chief's slots.
		"POST /asks/chief-slots/{ask}/agents/{id}/stop",
		"POST /asks/wakes/{id}/retry",
		"POST /asks/opencode/answer",
		// The Asks page's OLD address (asks_legacy.go): its GETs redirect to
		// /asks, and its form routes are still taken, each behind the door
		// its /asks route has.
		"GET /attention",
		"GET /attention/{rest...}",
		"POST /attention/asks/{id}/answer",
		"POST /attention/asks/{id}/cancel",
		"POST /attention/asks/{id}/stepup/passkey/options",
		"POST /attention/asks/{id}/stepup/passkey/verify",
		"POST /attention/asks/{id}/redeliver",
		"POST /attention/asks/{id}/job",
		"POST /attention/wakes/{id}/retry",
		"POST /attention/opencode/answer",
		"POST /attention/chief-slots/{ask}/agents/{id}/stop",
		// A waiting window's Done and a stalled row's Dismiss on the Asks
		// page (asks_inline.go): the session's own window and episode.
		"POST /asks/sessions/done",
		"POST /asks/episodes/{id}/dismiss",
		"GET /account",
		// The step-up confirm (stepup.go): the SESSION's user, re-proven.
		"POST /auth/confirm",
		// …and its passkey form: the same session's user, re-proven by a
		// passkey that must be THAT user's (handleStepUpPasskeyVerify).
		"POST /auth/confirm/passkey/options",
		"POST /auth/confirm/passkey/verify",
		"GET /account/credentials",
		"POST /account/credentials/claude",
		"POST /account/credentials/claude/{name}/delete",
		"POST /account/credentials/openrouter",
		"POST /account/credentials/openrouter/delete",
		"GET /account/tokens",
		"POST /account/tokens",
		"POST /account/tokens/{id}/revoke",
		// Account → Hosts (host_join.go): an OWNER's browser session only
		// (requireHostsOwner refuses any other principal), the approval with
		// a fresh sign-in; the token is minted as the session's user.
		"GET /account/hosts",
		"POST /account/hosts/add",
		"POST /account/hosts/add/approve",
		"POST /account/hosts/add/deny",
		// Paired devices: minting a pairing code and removing a device are the
		// session's own (a device credential cannot reach either).
		"POST /account/devices/pair",
		"POST /account/devices/{id}/remove",
		"POST /account/devices/{id}/summary",
		// …and Account → Devices' live list, the session's own devices.
		"GET /account/devices/live",
		// Passkeys: the caller's own, acted on AS the caller at GoTrue.
		"GET /account/passkeys",
		// The feature registry (features.go): the session's own view of it.
		"GET /account/features",
		"POST /account/passkeys/options",
		"POST /account/passkeys/verify",
		// The enrolment gate's proofs (passkey_enrol.go): the session's own
		// account, re-proven by its passkey or its phone.
		"POST /account/passkeys/proof/options",
		"POST /account/passkeys/proof/verify",
		"POST /account/passkeys/proof/phone",
		"GET /account/passkeys/proof/status",
		"POST /account/passkeys/{id}/delete",
		"POST /admin/users/{id}/passkeys/delete",
		// Single sign-on (oidc_signin.go): the session's own link — make it,
		// or confirm through it — and an admin's removal of a user's link.
		"POST /account/oidc/link",
		"POST /account/oidc/confirm",
		"POST /admin/users/{id}/oidc/unlink",
		// muster-native Web Push: the subscribe flow and the account page's
		// Notifications section — the session tier only.
		"GET /api/push/vapid-public-key",
		"POST /api/push/subscribe",
		"POST /api/push/unsubscribe",
		"POST /api/push/stale-tags",
		"POST /account/push/test",
		"POST /account/push/{id}/remove",
		"POST /account/push/preferences",
		// The admin pages (accounts PR 5): requireAdmin is requireSession plus
		// a role check AFTER the principal is attached.
		"GET /admin/invites",
		"GET /admin/teams",
		// Server-installed apps (admin_apps.go, account_apps.go, core PR 1h.2).
		"GET /admin/apps",
		"POST /admin/apps",
		"POST /admin/apps/{id}/rotate",
		"POST /admin/apps/{id}/uninstall",
		"GET /account/apps",
		"POST /account/apps/{id}/hide",
		"POST /account/apps/{id}/show",
		"GET /admin/users",
		"POST /admin/teams",
		"POST /admin/teams/{id}/members",
		"POST /admin/teams/{id}/members/{user}/remove",
		// A team's manager pages (teams_pages.go): requireSession, and
		// requireOperatorWrite for the writes; the manager check is AFTER the
		// principal is attached.
		"GET /teams/{id}",
		"POST /teams/{id}/members",
		"POST /teams/{id}/members/{user}/remove",
		// Account -> Teams and a member's own notify switch (phase 2b.1):
		// requireSession, and requireOperatorWrite for the write; the
		// membership check is the store's, on the caller's own row.
		"GET /account/teams",
		"POST /account/teams/{id}/notify",
		// A team's officers page and the host spawns' team lend (team sharing
		// phase 3): requireSession, and requireOperatorWrite for the writes;
		// the member/manager check and lendHostSpawn's gate are AFTER the
		// principal is attached.
		"GET /teams/{id}/officers",
		"POST /teams/{id}/officers/types/{key}",
		"POST /teams/{id}/officers/defs/{officer}",
		// A team's chief (team sharing phase 4, team_admin.go) and an agent's
		// credential rotation: requireSession (+ same-origin for the writes);
		// the member/manager check and the team acting context
		// (teamAdminContext, a fresh role read) are AFTER the principal.
		"GET /teams/{id}/chief",
		"POST /teams/{id}/chief/provision",
		"POST /teams/{id}/chief/stop",
		"POST /teams/{id}/chief/restart",
		// A team's connector requests (slice 4.8, team_connectors.go): the
		// same door, the manager check and teamAdminContext after it.
		"GET /teams/{id}/connectors",
		"POST /teams/{id}/connectors/{grant}/approve",
		"POST /teams/{id}/connectors/{grant}/deny",
		"POST /teams/{id}/connectors/standing/{standing}/revoke",
		"POST /agents/{id}/credentials/rotate",
		// A team's host tokens (team sharing 2b.2, team_hosts_page.go):
		// requireSession (+ same-origin for the writes); the manager check and
		// the team acting context (teamAdminContext) are AFTER the principal.
		"GET /teams/{id}/hosts",
		"POST /teams/{id}/hosts",
		"POST /teams/{id}/hosts/{token}/revoke",
		"POST /teams/{id}/hosts/replace",
		// A team's viewer plugins (team sharing 2b.3b, team_plugins_page.go):
		// the hosts page's gate.
		"GET /teams/{id}/plugins",
		"POST /teams/{id}/plugins",
		"POST /teams/{id}/plugins/{plugin}/revoke",
		"GET /officers/spawns",
		"POST /officers/spawns/{id}/share",
		"POST /officers/spawns/{id}/unshare",
		// The Officers pages (officers O-C, officers_pages.go): the session
		// tier, writes same-origin (requireOperatorWrite).
		"GET /officers",
		"GET /officers/new",
		"POST /officers/new",
		"GET /officers/{officer}",
		"GET /officers/{officer}/edit",
		"POST /officers/{officer}/edit",
		"POST /officers/{officer}/pause",
		"POST /officers/{officer}/progress/baseline",
		"POST /officers/{officer}/resume",
		"POST /officers/{officer}/mode",
		"POST /officers/{officer}/run",
		"POST /officers/{officer}/raise-cap",
		"POST /officers/{officer}/daily-limit",
		"POST /officers/{officer}/model",
		"GET /officers/{officer}/chat-log",
		"GET /officers/{officer}/chat-questions",
		"POST /officers/{officer}/charter",
		"POST /officers/{officer}/instructions/apply",
		"POST /officers/{officer}/instructions/decline",
		"POST /officers/{officer}/instructions/revert",
		"POST /officers/{officer}/delete",
		"POST /officers/{officer}/schedules",
		"POST /officers/{officer}/schedules/{name}/delete",
		"POST /officers/{officer}/refusals/{item}/refile",
		"POST /officers/{officer}/refusals/{item}/drop",
		"POST /officers/{officer}/chat",
		"POST /officers/{officer}/chat/read",
		"POST /officers/{officer}/chat/cards/{card}/approve",
		"POST /officers/{officer}/chat/cards/{card}/reject",
		"POST /admin/invites",
		"POST /admin/invites/{id}/revoke",
		"POST /admin/users/{id}/disable",
		// Instance branding's writes: requireAdminRole is requireSession plus
		// the same role check (branding.go).
		"PUT /api/instance/branding",
		"DELETE /api/instance/branding/logo",
		"DELETE /api/instance/branding/app-icon",
		// The server's theme's save (theme.go): requireAdminRole, like the branding.
		"PUT /api/instance/theme",
		// …and the page they are set on (appearance.go): requireAdminRole.
		"GET /account/appearance",
		// The update page and its start (updates.go): requireAdminRole, the
		// start also on a fresh sign-in.
		"GET /account/update",
		"POST /account/update",
		"POST /account/update/cancel",
		// The error log's page (errors.go): requireAdminRole.
		"GET /errors",
		// The error-report intake's page (error_reports.go): requireAdminRole.
		"GET /admin/error-reports",
		"POST /admin/users/{id}/enable",
		"POST /admin/users/{id}/reset-link",
		"POST /admin/users/{id}/role",
		"DELETE /agents/{id}",
		"GET /mirror/terminal",
		"GET /mirror/terminal/ws",
		"GET /mirror/view",
		"GET /mirror/view/ws",
		// A session view's Preview button (plugin_chip.go).
		"GET /ui/mirror/preview-button",
		// Its panel's Pages tab, and its Asks tab.
		"GET /ui/mirror/session-pages",
		"GET /ui/mirror/session-asks",
		// The composer menu's data (mirror_complete.go): the session tier.
		"GET /mirror/view/complete",
		// Suggested replies (suggest.go): the composer's set and its counts,
		// and the caller's own toggle — the session tier.
		"GET /mirror/view/suggest",
		"POST /mirror/view/suggest/event",
		"POST /account/suggest",
		// The chief's on/off switch (chief_toggle.go): the session tier.
		"POST /account/chief",
		// Runs on (chief_host.go): the session tier.
		"POST /account/chief/host",
		// "Show tmux sessions" (notify_prefs.go): the session tier.
		"POST /account/notifications/tmux",
		// "Start notification titles with the tmux name" (notify_prefs.go):
		// the session tier.
		"POST /account/notifications/codename",
		"POST /account/pages/agent-share",
		// "Let sessions answer routed requests without confirming"
		// (route_reply_pref.go): the session tier.
		"POST /account/sessions/route-reply",
		// The Lander's page and buttons (lander_page.go): the session tier.
		"GET /lander",
		"GET /lander/live",
		"POST /lander/do",
		"POST /lander/allow",
		// Account → Scheduled jobs' Pause / Resume (hostjobs_account.go): the
		// session's own job by id.
		"POST /account/jobs/{id}",
		"GET /mirror/view/subagent",
		"POST /mirror/view/send",
		"POST /mirror/terminal/send",
		"POST /mirror/terminal/scroll",
		"GET /mirror/view/send",
		"GET /mirror/terminal/send",
		"POST /mirror/confirm-send",
		// The view's chief mode (view_chief.go): the owner's line, a send that
		// came back as a GET, and the chief strip — the session tier only.
		"POST /mirror/view/chief",
		"GET /mirror/view/chief",
		"GET /mirror/view/chief/log",
		// A succession (succession.go): the view's read and the card's tap —
		// the session tier only (the tap is the owner's own door).
		"GET /mirror/view/successor",
		"POST /mirror/view/proposal",
		"GET /mirror/view/proposal",
		// AskUserQuestion: the live region and the answers (mirror_ask.go).
		"GET /mirror/view/asks",
		"POST /mirror/view/ask",
		"POST /mirror/view/ask/cancel",
		"POST /mirror/view/ask/message",
		"GET /agents/{name}/send",
		"POST /agents/{name}/send",
		// Dictation: the session tier only (requireOperatorWrite), like a send.
		"POST /transcribe",
		// File attachments (uploads.go): the upload and the revoke are
		// requireOperatorWrite, the owner's view requireSession.
		"POST /uploads",
		"GET /uploads/{id}/file",
		"POST /uploads/{id}/revoke",
		"DELETE /connector-grants/{id}",
		"DELETE /connector-standing-grants/{id}",
		"DELETE /connectors/{name}",
		"DELETE /tasks/{id}",
		"DELETE /tasks/{id}/comments/{cid}",
		"DELETE /tasks/{id}/tags/{tag}",
		// A failed reference write's Retry and Dismiss (task_ref_write_actions.go):
		// requireOperatorWrite, the session tier only.
		"POST /tasks/{id}/ref-writes/{wid}/retry",
		"POST /tasks/{id}/ref-writes/{wid}/dismiss",
		// Move a task into a team (team_tasks.go): requireOperatorWrite.
		"POST /tasks/{id}/move",
		"GET /agents",
		"GET /agents/{name}",
		"GET /agents/{name}/logs/stream",
		"GET /agents/{name}/terminal",
		"GET /agents/{name}/terminal/ws",
		"GET /agents/{name}/ws",
		"GET /api/directories",
		"GET /api/openrouter/models",
		// The chief sessions' model search (chief_session_llm.go): requireSession.
		"GET /api/chief/openrouter-models",
		"GET /api/chief/openrouter-models/options",
		"GET /connectors",
		"GET /events",
		// The browser telemetry relay (faro_relay.go): a session, same-origin.
		"POST /telemetry/faro",
		// The error log's browser door (errors.go): a session, same-origin.
		"POST /telemetry/errors",
		"GET /share",
		"GET /tasks",
		"GET /tasks/{id}",
		"GET /tasks/{id}/attachments/{aid}",
		"GET /ui/nav/agents",
		"GET /ui/nav/waiting",
		// The sidebar's own document, framed by a page's view: requireSession.
		"GET /ui/nav/frame",
		// The sidebar's Asks tab (nav_asks.go): requireSession.
		"GET /ui/nav/asks",
		// Its Pages tab (nav_pages.go): requireSession.
		"GET /ui/nav/pages",
		"GET /ui/agents/repos",
		"GET /ui/agents/{id}/header",
		"GET /ui/focus/history",
		"GET /ui/palette/history",
		// The palette's asks and pages search (palette_find.go): requireSession.
		"GET /ui/palette/find",
		"GET /ui/agents/{id}/status",
		"GET /ui/agents/{name}/chat-log",
		"GET /ui/agents/{name}/chat-context",
		// An open chief chat says whether it is on screen (chief_reply_push.go).
		"POST /ui/agents/{name}/chat-presence",
		"GET /ui/dispatch-card",
		// The inline ask cards' live read (ask_cards.go): requireSession.
		"GET /ui/ask-cards",
		"GET /ui/agents/{name}/task",
		// The agent page's Open button, its Pages tab and its Asks tab.
		"GET /ui/agents/{name}/open-button",
		"GET /ui/agents/{name}/session-pages",
		"GET /ui/agents/{name}/session-asks",
		"GET /ui/chief/panel",
		"GET /ui/chief/threads/search",
		"GET /ui/chief/fleet",
		"GET /ui/chief/fleet/session",
		"POST /ui/chief/fleet/chat",
		"GET /ui/connector-requests",
		"GET /ui/connectors",
		"GET /ui/connectors/new",
		"GET /ui/connectors/{name}/rotate",
		"GET /ui/notifications",
		"GET /ui/tags",
		"GET /ui/tasks",
		"GET /ui/tasks/new",
		"GET /ui/tasks/review-count",
		"GET /ui/tasks/{id}/card",
		"GET /ui/tasks/{id}/edit",
		"GET /{$}",
		"PATCH /tasks/{id}/status",
		"POST /agents/pins",
		"POST /agents/pins/delete",
		"GET /sessions/tags",
		"POST /sessions/tags",
		"POST /sessions/tags/delete",
		"POST /sessions/name",
		"POST /sessions/name/drift-dismiss",
		"POST /send-queue",
		"POST /send-queue/{id}/cancel",
		"POST /send-queue/{id}/delete",
		"POST /send-queue/{id}/retry",
		"POST /send-queue/{id}/retry/confirm",
		"POST /send-queue/{id}/send-now",
		"POST /send-queue/{id}/send-now/confirm",
		"POST /send-queue/{id}/edit",
		"POST /send-queue/{id}/edit/confirm",
		"POST /send-queue/{id}/edit/save",
		"POST /send-queue/{id}/edit/save/confirm",
		"POST /send-queue/{id}/edit/cancel",
		"POST /send-queue/confirm",
		"GET /send-queue",
		"POST /agents/sessions/{sid}/read",
		"POST /agents/{id}/model",
		"POST /agents/{id}/name",
		"POST /agents/{id}/outcome/dismiss",
		"POST /agents/{id}/sessions",
		"POST /agents/{id}/sessions/{sid}/default",
		"POST /agents/{id}/sessions/side",
		"POST /agents/{id}/sessions/fresh-primary",
		"POST /agents/{id}/sessions/primary-model",
		"POST /agents/{id}/sessions/{sid}/continue",
		"POST /agents/{id}/sessions/{sid}/fallback",
		"POST /agents/{id}/sessions/{sid}/switch-back",
		"POST /agents/{id}/sessions/{sid}/archive",
		"POST /agents/{id}/sessions/{sid}/unarchive",
		"POST /agents/{id}/sessions/{sid}/rename",
		"POST /agents/{id}/start",
		"POST /agents/{id}/stop",
		"POST /agents/{id}/wake",
		"POST /agents/waiting-starts/{id}/cancel",
		"POST /chief/provision",
		"POST /connectors",
		"POST /connectors/{name}/rotate",
		"POST /tasks",
		"POST /tasks/merge",
		"POST /tasks/{id}/attachments",
		"POST /tasks/{id}/comments",
		"POST /tasks/{id}/complete",
		"POST /tasks/{id}/edit",
		"POST /tasks/{id}/start-agent",
		"POST /tasks/{id}/tags",
		"POST /ui/connector-grants/{id}/rerun",
		"POST /ui/connector-requests/{id}/approve",
		"POST /ui/connector-requests/{id}/deny",
		// Browser flows (0012): the page and its forms.
		"GET /flows",
		"POST /flows/jobs",
		"POST /flows/jobs/{id}/cancel",
		"POST /flows/runner-tokens",
		"POST /flows/runner-tokens/{id}/revoke",
		"POST /flows/requests/{id}/approve",
		"POST /flows/requests/{id}/deny",
	},
	authz.ViaHook: {
		"DELETE /api/tasks/{id}",
		"DELETE /api/tasks/{id}/comments/{cid}",
		"GET /api/agents",
		"GET /api/agents/{name}/account-failovers",
		"GET /api/agents/{name}/messages",
		"GET /api/projects",
		"GET /api/sessions/{id}/tasks",
		"GET /api/tags",
		"GET /api/tasks",
		"GET /api/tasks/{id}",
		"PATCH /api/tasks/{id}",
		"PATCH /api/tasks/{id}/status",
		"POST /api/agents/{name}/messages",
		// Creating an agent (agent_create_api.go): requireArmedHookToken, so
		// the hook secret is ADMITTED with a principal — and the handler then
		// refuses it (TestTheSharedHookSecretCannotCreateAgents). A personal
		// token reaches it only with scope agent-create, which this walk's full
		// token is not, so it is absent from ViaToken below on purpose
		// (TestAFullTokenCannotCreateAgents).
		"POST /api/agents",
		"POST /api/chief/replace",
		"POST /api/tasks",
		"POST /api/tasks/{id}/comments",
		"GET /api/whoami",
		// `muster doctor`'s server half (doctor.go): requireArmedHookToken.
		"GET /api/doctor",
		"POST /api/routes/{id}/reply",
		"POST /api/plugin-threads",
		"POST /api/pr-sessions",
		"GET /api/pr-sessions",
		"POST /api/plugins/messages/{id}/retry",
		"PUT /api/plugins/{id}/deliver-to",
		// Approved content sets (content_sets.go): the owner's API, requireArmedHookToken / requireHookToken.
		"POST /api/plugins/{plugin}/content-sets",
		"GET /api/content-sets",
		// The owner's read of their post metrics (plugin_post_metrics.go): requireHookToken.
		"GET /api/post-metrics",
		"POST /api/content-entries/{id}/media",
		// Auto-approval policies (content_policies.go): propose, read, disable.
		"POST /api/plugins/{plugin}/content-policies",
		"GET /api/content-policies",
		"POST /api/content-policies/{id}/disable",
		// `muster agent rm` (agent_rm.go): requireArmedHookToken.
		"DELETE /api/agents/{name}",
		// The built-in officer store's admin API (officer_admin.go): requireArmedHookToken.
		"GET /api/officers/types",
		"GET /api/officers/types/{key}",
		"PUT /api/officers/types/{key}",
		"DELETE /api/officers/types/{key}",
		"GET /api/officers/defs",
		"PUT /api/officers/defs/{officer}",
		"PUT /api/officers/defs/{officer}/ask-contract",
		"DELETE /api/officers/defs/{officer}",
		"GET /api/officers/defs/{officer}/items",
		"POST /api/officers/defs/{officer}/items",
		"POST /api/officers/defs/{officer}/items/{id}/resolve",
		"GET /api/officers/defs/{officer}/schedules",
		"GET /api/officers/defs/{officer}/usage",
		"GET /api/officers/defs/{officer}/scoreboard",
		"POST /api/officers/defs/{officer}/scoreboard/baseline",
		"PUT /api/officers/defs/{officer}/schedules/{name}",
		"DELETE /api/officers/defs/{officer}/schedules/{name}",
		// The Lander (lander.go): requireArmedHookToken.
		"GET /api/lander",
		"GET /api/lander/changes/{pr}",
		"POST /api/lander/changes",
		"POST /api/lander/changes/{pr}/hold",
		"POST /api/lander/stop",
		"POST /api/lander/reviews/claim",
		"POST /api/lander/reviews/{id}/verdict",
		// Scheduled host jobs (hostjobs.go): requireArmedHookToken.
		"GET /api/host-jobs",
		"GET /api/host-jobs/{name}/runs",
		"POST /api/host-jobs/{name}/run",
		"POST /api/host-jobs/{name}/pause",
		"POST /api/host-jobs/{name}/resume",
		"DELETE /api/host-jobs/{name}",
		"GET /api/officers/defs/{officer}/contacts",
		"GET /api/officers/defs/{officer}/contacts/{venue}/{handle}",
		"PUT /api/officers/defs/{officer}/contacts/{venue}/{handle}/flags",
		"DELETE /api/officers/defs/{officer}/contacts/{venue}/{handle}",
		// Officers declared in the database (officer_declared.go): requireArmedHookToken.
		"GET /api/officers/declared",
		"POST /api/officers/declared",
		"GET /api/officers/declared/{officer}",
		"PUT /api/officers/declared/{officer}",
		"DELETE /api/officers/declared/{officer}",
		"POST /api/officers/declared/{officer}/pause",
		"POST /api/officers/declared/{officer}/resume",
		"GET /api/officers/runtime-options",
	},
	authz.ViaService: {
		// The machine job API (jobs.go): requireServiceToken, the service tier ONLY.
		"GET /api/jobs/{id}",
		// Claude account usage (cc_usage.go): the service tier or a personal token.
		"GET /api/cc-accounts/usage",
		"GET /api/tasks",
		"GET /api/whoami",
		"PATCH /api/tasks/{id}/status",
		"POST /api/jobs",
	},
	// A PERSONAL token (accounts PR 6) opens every hook-tier route (each
	// hook-tier wrapper takes one first) plus the token API, acting as its
	// owner — user 1 here, because principalAPITokens says so.
	authz.ViaToken: {
		// A page's responses for the owner's script (page_responses_api.go):
		// this door only; the hook token is refused 403, a session 401.
		"GET /api/pages/{id}/responses",
		// The fleet report with no chief turn (fleet_report_read.go): the
		// same door; the hook token is refused 403, a session 401.
		"GET /api/fleet-report",
		// And its next version, published by that script (page_publish_api.go):
		// the same door.
		"POST /api/pages/{id}/versions",
		// And a key of its live data (page_live.go): the same door.
		"PUT /api/pages/{id}/data/{key}",
		// And a file attached to that page (page_asset_api.go): the same door.
		"POST /api/pages/{id}/assets",
		// A file added to the owner's task (task_attach.go): the same door.
		"POST /api/tasks/{id}/attachments",
		// An owner-asks key's asks and pages (token_asks.go): the same door,
		// and ONLY that scope (explicitScopeRoutes).
		"POST /api/token-asks",
		"GET /api/token-asks/{id}",
		"POST /api/token-asks/{id}/cancel",
		"POST /api/token-pages",
		"POST /api/token-pages/{id}/versions",
		// An officer-relay key's reads and queue (token_relay.go): the same
		// door, and ONLY that scope (explicitScopeRoutes).
		"GET /api/token-relay/items",
		"GET /api/token-relay/contacts",
		"GET /api/token-relay/contacts/{venue}/{handle}",
		"GET /api/token-relay/templates",
		"POST /api/token-relay/queue",
		"GET /api/token-relay/queue",
		// An officer-items-read key's one read (token_officer_items.go): the
		// same door, and ONLY that scope (explicitScopeRoutes).
		"GET /api/token-officer-items",
		"DELETE /api/tasks/{id}",
		"DELETE /api/tasks/{id}/comments/{cid}",
		"DELETE /api/tokens/{id}",
		"GET /api/agents",
		"GET /api/agents/{name}/account-failovers",
		"GET /api/agents/{name}/messages",
		"GET /api/projects",
		"GET /api/sessions/{id}/tasks",
		"GET /api/tags",
		"GET /api/tasks",
		"GET /api/tasks/{id}",
		"GET /api/tokens",
		"GET /api/whoami",
		"PATCH /api/tasks/{id}",
		"PATCH /api/tasks/{id}/status",
		"POST /api/agents/{name}/messages",
		"POST /api/chief/replace",
		"POST /api/tasks",
		"POST /api/tasks/{id}/comments",
		"GET /api/doctor",
		"POST /api/routes/{id}/reply",
		"POST /api/plugin-threads",
		"POST /api/pr-sessions",
		"GET /api/pr-sessions",
		"POST /api/plugins/messages/{id}/retry",
		"PUT /api/plugins/{id}/deliver-to",
		// Approved content sets (content_sets.go): the owner's API, requireArmedHookToken / requireHookToken.
		"POST /api/plugins/{plugin}/content-sets",
		"GET /api/content-sets",
		// The owner's read of their post metrics (plugin_post_metrics.go): requireHookToken.
		"GET /api/post-metrics",
		"POST /api/content-entries/{id}/media",
		// Auto-approval policies (content_policies.go): propose, read, disable.
		"POST /api/plugins/{plugin}/content-policies",
		"GET /api/content-policies",
		"POST /api/content-policies/{id}/disable",
		// `muster agent rm` (agent_rm.go): requireArmedHookToken.
		"DELETE /api/agents/{name}",
		// The built-in officer store's admin API (officer_admin.go): requireArmedHookToken.
		"GET /api/officers/types",
		"GET /api/officers/types/{key}",
		"PUT /api/officers/types/{key}",
		"DELETE /api/officers/types/{key}",
		"GET /api/officers/defs",
		"PUT /api/officers/defs/{officer}",
		"PUT /api/officers/defs/{officer}/ask-contract",
		"DELETE /api/officers/defs/{officer}",
		"GET /api/officers/defs/{officer}/items",
		"POST /api/officers/defs/{officer}/items",
		"POST /api/officers/defs/{officer}/items/{id}/resolve",
		"GET /api/officers/defs/{officer}/schedules",
		"GET /api/officers/defs/{officer}/usage",
		"GET /api/officers/defs/{officer}/scoreboard",
		"POST /api/officers/defs/{officer}/scoreboard/baseline",
		"PUT /api/officers/defs/{officer}/schedules/{name}",
		"DELETE /api/officers/defs/{officer}/schedules/{name}",
		// The Lander (lander.go): requireArmedHookToken.
		"GET /api/lander",
		"GET /api/lander/changes/{pr}",
		"POST /api/lander/changes",
		"POST /api/lander/changes/{pr}/hold",
		"POST /api/lander/stop",
		"POST /api/lander/reviews/claim",
		"POST /api/lander/reviews/{id}/verdict",
		// Scheduled host jobs (hostjobs.go): requireArmedHookToken.
		"GET /api/host-jobs",
		"GET /api/host-jobs/{name}/runs",
		"POST /api/host-jobs/{name}/run",
		"POST /api/host-jobs/{name}/pause",
		"POST /api/host-jobs/{name}/resume",
		"DELETE /api/host-jobs/{name}",
		"GET /api/officers/defs/{officer}/contacts",
		"GET /api/officers/defs/{officer}/contacts/{venue}/{handle}",
		"PUT /api/officers/defs/{officer}/contacts/{venue}/{handle}/flags",
		"DELETE /api/officers/defs/{officer}/contacts/{venue}/{handle}",
		// Officers declared in the database (officer_declared.go): requireArmedHookToken.
		"GET /api/officers/declared",
		"POST /api/officers/declared",
		"GET /api/officers/declared/{officer}",
		"PUT /api/officers/declared/{officer}",
		"DELETE /api/officers/declared/{officer}",
		"POST /api/officers/declared/{officer}/pause",
		"POST /api/officers/declared/{officer}/resume",
		"GET /api/officers/runtime-options",
		// Browser flows (0012): a personal token ONLY — the hook and service
		// tiers are absent above on purpose (requireAPIToken).
		"GET /api/flows/jobs",
		"GET /api/flows/jobs/{id}",
		"POST /api/flows/jobs",
		"POST /api/flows/jobs/{id}/cancel",
		// The attention summary (attention_summary.go): a personal token ONLY.
		"GET /api/attention/summary",
		// Reading the ask log (ask_log_read.go): a personal token ONLY.
		"GET /api/asks/log",
		"GET /api/asks/summary",
		// Reading the error log (errors.go): a personal token ONLY, and the
		// handler refuses one whose owner is not an admin.
		"GET /api/errors",
		"GET /api/errors/export",
		// The error-report intake (error_reports.go): an error-report key ONLY
		// (explicitScopeRoutes).
		"POST /api/error-reports",
		// Claude account usage (cc_usage.go): a full or account-usage token.
		"GET /api/cc-accounts/usage",
	},
	// A browser-flow RUNNER token (0012) opens exactly the runner door.
	authz.ViaRunner: {
		"POST /runner/flows/claim",
		"POST /runner/flows/{id}/heartbeat",
		"POST /runner/flows/{id}/result",
	},
	// A MIRROR HOST token opens exactly the mirrored sessions' MCP door.
	authz.ViaMirrorHost: {
		"POST /mirror/mcp",
		// A session's ask attachment, sent by its host (ask_media.go).
		"POST /mirror/ask-attachments",
		"DELETE /mirror/ask-attachments/{id}",
		// A page's asset, sent by the host of the session that made the page
		// (page_assets.go).
		"POST /mirror/pages/{id}/assets",
		// `muster doctor`'s this-host check (doctor.go): the token's own host.
		"GET /mirror/host",
		// A machine's request for a narrow key, and its one collect
		// (token_request.go).
		"POST /mirror/token-requests",
		"POST /mirror/token-requests/{id}/collect",
	},
	// A page's SHARE LINK (0116) opens exactly the share-link routes; the
	// token is in the path (credential rewrites the path's placeholder).
	authz.ViaPageLink: {
		"GET /s/{token}",
		"GET /s/{token}/content",
		// The shell's live stream (page_live.go).
		"GET /s/{token}/live",
		// The picture of the link's preview, at both its addresses
		// (page_link_card.go), and its video (page_preview.go).
		"GET /s/{token}/card.png",
		"GET /s/{token}/card.jpg",
		"GET /s/{token}/preview.mp4",
		"POST /s/{token}/submit",
		"POST /s/{token}/upload",
		// An author's asset the page's current version uses (page_assets.go).
		"GET /s/{token}/assets/{asset}",
		// Its stream's cap, for a video or audio asset (page_asset_stream.go).
		"GET /s/{token}/assets/{asset}/stream",
	},
	// A mirrored SESSION's share link (0210) opens exactly the holder's
	// routes (session_share.go sessionLinkRoutes); the token is in the path.
	authz.ViaSessionLink: {
		"GET /w/{token}",
		"GET /w/{token}/watch",
		"GET /w/{token}/ws",
		"GET /w/{token}/terminal/ws",
		"GET /w/{token}/subagent",
		"POST /w/{token}/preview-handoff",
	},
	// A PREVIEW's chat token (0228) opens exactly the chat frame's API
	// (preview_chat.go).
	authz.ViaPreviewChat: {
		"POST /embed/preview-chat/api/open",
		"POST /embed/preview-chat/api/turn",
		"POST /embed/preview-chat/api/model",
		"POST /embed/preview-chat/api/read-image",
	},
	// A DEVICE credential (0039) opens exactly the device tier.
	authz.ViaDevice: {
		"DELETE /api/device",
		"GET /api/device/config",
		"GET /api/device/state",
		"PUT /api/device/push",
		"DELETE /api/device/push",
		"POST /api/device/push/stale-tags",
		"GET /api/device/decisions/{id}",
		"GET /api/device/decisions/{id}/media/{sha256}",
		"POST /api/device/challenge",
		"POST /api/device/chief/message",
		"POST /api/device/actions/attention/asks/{id}/answer",
		"POST /api/device/actions/attention/asks/{id}/cancel",
		"POST /api/device/actions/connectors/requests/{id}/approve",
		"POST /api/device/actions/connectors/requests/{id}/deny",
	},
	// A PLUGIN token (0015) opens exactly the plugin door.
	authz.ViaPlugin: {
		"GET /plugin/v1/self",
		"POST /plugin/v1/handoffs/redeem",
		"POST /plugin/v1/preview-chat/tokens",
		"POST /plugin/v1/preview-chat/close",
		"POST /plugin/v1/messages",
		"POST /plugin/v1/drafts/claim",
		"POST /plugin/v1/drafts/{id}/result",
		"POST /plugin/v1/drafts/{id}/renew",
		"POST /plugin/v1/readbacks/claim",
		"POST /plugin/v1/readbacks/{id}/answer",
		"POST /plugin/v1/post-metrics/claim",
		"POST /plugin/v1/post-metrics/{id}/answer",
		"GET /plugin/v1/drafts/checks",
		"POST /plugin/v1/drafts/{id}/check",
		"POST /plugin/v1/drafts/{id}/media",
		"GET /plugin/v1/content-entries/{id}/media/{n}",
		"GET /plugin/v1/drafts/{id}/task-media/{task}/{attachment}",
		"PUT /plugin/v1/chief/instructions",
		"POST /plugin/v1/tasks",
		"GET /plugin/v1/tasks",
		"POST /plugin/v1/task-writes/claim",
		"POST /plugin/v1/task-writes/{id}/result",
		"POST /plugin/v1/messages/{id}/owner-answered",
		"POST /plugin/v1/notify",
		"DELETE /plugin/v1/notify/{ref}",
		// A preview gateway's pull of the session shares it admitted
		// (session_preview.go): viewer.
		"POST /plugin/v1/shares/check",
	},
	// A SERVER app's token acting for one person (Muster-Act-For, core PR
	// 1h): the act-for routes alone. Its other served routes act as NOBODY
	// and carry no principal (serverNobodyRoutes).
	authz.ViaServerPlugin: {
		"POST /plugin/v1/notify",
		"DELETE /plugin/v1/notify/{ref}",
		"POST /plugin/v1/tasks",
	},
	authz.ViaAgent: {
		"GET /agent/muster",
		"GET /agent/task",
		"PATCH /agent/task/status",
		"POST /agent/task/comment",
		// The agent door of content sets (content_policies.go).
		"POST /agent/content-sets/{plugin}",
		"POST /agent/content-entries/{id}/media",
	},
	authz.ViaConnect: {
		"/connect/{connector}/{host}/{path...}",
		"GET /agent/connectors",
		"GET /agent/connectors/{name}",
		"POST /agent/connectors/{name}/request",
		"POST /mcp",
		"GET /mcp/ready",
		// The officer LLM proxy (officer_llm.go): the calling agent's own token.
		"POST /llm/v1/messages",
		"POST /llm/v1/responses",
	},
	authz.ViaRelay: {
		"DELETE /agent/approvals/{id}",
		"GET /agent/approvals/{id}",
		"POST /agent/approvals",
		"POST /agent/blocked",
		"POST /agent/officer/ask-images",
		"GET /agent/officer/chat-files/{id}",
		"POST /agent/ask-attachments",
		"POST /agent/work",
	},
}

// principalAgents resolves the one test agent by its own token. Every other
// method is the nil embedded interface: the probe aborts the request before
// any handler could call one.
type principalAgents struct{ agents.Store }

func (principalAgents) GetByHooksToken(_ context.Context, tok string) (agents.Agent, error) {
	if tok == pAgentToken {
		return agents.Agent{ID: 7, Name: "principal-test-agent", OwnerID: authz.OperatorUserID}, nil
	}
	return agents.Agent{}, errors.New("no such agent")
}

type principalConnectors struct{ connectors.Store }

// principalFlows resolves the one test runner token to user 1.
type principalFlows struct{ flows.Store }

func (principalFlows) AuthenticateRunner(_ context.Context, tok string) (flows.RunnerToken, error) {
	if tok == pRunnerToken {
		return flows.RunnerToken{ID: 5, OwnerID: authz.OperatorUserID, Host: "principal-test"}, nil
	}
	return flows.RunnerToken{}, flows.ErrBadRunnerToken
}

// principalPlugins resolves the one test plugin token to user 1.
type principalPlugins struct{ plugins.Store }

func (principalPlugins) Authenticate(_ context.Context, tok string) (plugins.Plugin, error) {
	if tok == pPluginToken {
		return plugins.Plugin{ID: 9, Name: "principal-test",
			// Every capability, so the probe reaches every plugin route's handler.
			Capabilities: []plugins.Capability{plugins.CapMessages, plugins.CapViewer, plugins.CapDraftChecks, plugins.CapChiefExtension, plugins.CapApp,
				plugins.CapPostMetrics}}.OwnedBy(authz.OperatorUserID), nil
	}
	if tok == pServerPluginToken {
		origin, entry := "https://*.plugin.example.test", "https://app.plugin.example.test/enter"
		return plugins.Plugin{ID: 11, Name: "principal-server", Scope: plugins.ScopeServer, Origin: &origin, EntryURL: &entry,
			Capabilities: []plugins.Capability{plugins.CapApp, plugins.CapTasks}}, nil
	}
	return plugins.Plugin{}, plugins.ErrBadToken
}

// LiveServerGrants answers the one test subject live, as user 1.
func (principalPlugins) LiveServerGrants(_ context.Context, app plugins.Plugin, _ []plugins.OriginPattern, subjects []string, _ time.Time) (map[string]plugins.ServerGrant, error) {
	out := map[string]plugins.ServerGrant{}
	for _, s := range subjects {
		out[s] = plugins.ServerGrant{State: plugins.GrantRevoked}
		if s == pServerSubject && app.ID == 11 {
			out[s] = plugins.ServerGrant{State: plugins.GrantLive, Owner: authz.OperatorUserID}
		}
	}
	return out, nil
}

// principalDevices resolves the one test device credential to user 1.
type principalDevices struct{ devices.Store }

func (principalDevices) Authenticate(_ context.Context, tok string) (devices.Device, error) {
	if tok == pDeviceToken {
		return devices.Device{ID: 6, OwnerID: authz.OperatorUserID, Name: "principal-test"}, nil
	}
	return devices.Device{}, devices.ErrBadToken
}

// principalPages resolves the one test share-link token to a live link of
// user 1's page.
type principalPages struct{ pages.Store }

// principalSessionShares resolves the one test session link to a live read
// link of user 1's.
type principalSessionShares struct{ sessionshare.Store }

func (principalSessionShares) ByToken(_ context.Context, tok string) (sessionshare.Share, error) {
	if tok == pSessionLinkToken {
		return sessionshare.Share{ID: 9, OwnerID: authz.OperatorUserID, Target: sessionshare.Target{Host: "principal-test", Session: "s"},
			Kind: sessionshare.KindRead, ExpiresAt: time.Now().Add(time.Hour), Token: tok}, nil
	}
	return sessionshare.Share{}, sessionshare.ErrNotFound
}

func (principalPages) LinkByToken(_ context.Context, tok string) (pages.Link, error) {
	if tok == pPageToken {
		return pages.Link{ID: 8, OwnerID: authz.OperatorUserID, PageID: 5, Token: tok, State: pages.LinkLive}, nil
	}
	return pages.Link{}, pages.ErrLinkNotFound
}

// principalMirrorTokens resolves the one test mirror token to user 1's host.
type principalMirrorTokens struct{}

func (principalMirrorTokens) Authenticate(_ context.Context, tok string) (mirror.Token, error) {
	if tok == pMirrorToken {
		return mirror.Token{ID: 4, OwnerID: authz.OperatorUserID, Host: "principal-test"}, nil
	}
	return mirror.Token{}, mirror.ErrBadToken
}

// principalAPITokens resolves the one test personal token to user 1.
type principalAPITokens struct{ apitokens.Store }

func (principalAPITokens) Authenticate(_ context.Context, tok string) (apitokens.Token, error) {
	if tok == pAPIToken {
		return apitokens.Token{ID: 3, UserID: authz.OperatorUserID, Name: "principal-test", Scope: apitokens.ScopeFull}, nil
	}
	if tok == pOwnerAsksToken {
		return apitokens.Token{ID: 4, UserID: authz.OperatorUserID, Name: "principal-test-asks", Scope: apitokens.ScopeOwnerAsks}, nil
	}
	if tok == pOfficerRelayToken {
		return apitokens.Token{ID: 5, UserID: authz.OperatorUserID, Name: "principal-test-relay", Scope: apitokens.ScopeOfficerRelay,
			RelayReadOfficer: "inbox:principal", RelayQueueOfficer: "inbox-judge:principal"}, nil
	}
	if tok == pOfficerItemsToken {
		return apitokens.Token{ID: 6, UserID: authz.OperatorUserID, Name: "principal-test-items", Scope: apitokens.ScopeOfficerItemsRead,
			RelayReadOfficer: "inbox:principal"}, nil
	}
	if tok == pErrorReportToken {
		return apitokens.Token{ID: 7, UserID: authz.OperatorUserID, Name: "principal-test-error-report", Scope: apitokens.ScopeErrorReport}, nil
	}
	return apitokens.Token{}, apitokens.ErrBadToken
}

// errProbeAbort stops a request at admit's hand-off, so no handler body runs:
// the test observes the principal, not the handler's dependencies.
var errProbeAbort = errors.New("principal probe: abort before the handler")

// concretePath turns a mux pattern into a request path that matches it.
var wildcard = regexp.MustCompile(`\{[^}]*\}`)

func concretePath(pattern string) (method, path string) {
	method, path = http.MethodGet, pattern
	if i := strings.IndexByte(pattern, ' '); i > 0 {
		method, path = pattern[:i], pattern[i+1:]
	}
	path = strings.ReplaceAll(path, "{$}", "")
	path = wildcard.ReplaceAllString(path, "x1")
	if strings.HasSuffix(path, "/") && path != "/" {
		path += "x1"
	}
	return method, path
}

func newPrincipalTestServer(t *testing.T) (*Server, http.Handler, *[]authz.Principal) {
	t.Helper()
	return newPrincipalTestServerWith(t, AuthConfig{HookToken: pHookToken, ServiceToken: pServiceToken, UIPassword: pPassword})
}

func newPrincipalTestServerWith(t *testing.T, cfg AuthConfig) (*Server, http.Handler, *[]authz.Principal) {
	t.Helper()
	s := New(nil, cfg, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Agents: principalAgents{}, Connectors: principalConnectors{}, APITokens: principalAPITokens{},
		Flows: principalFlows{}, Plugins: principalPlugins{}, MirrorTokens: principalMirrorTokens{}, Devices: principalDevices{},
		Pages: principalPages{}, SessionShares: principalSessionShares{},
		// The viewer routes are on, so their doors are probed too.
		PluginOrigins: []plugins.OriginPattern{{Wildcard: true, Host: "plugin.example.test"}}})
	// Preview chats are on, so the chat token's door is probed too.
	s.previewChat = &previewChatRuntime{store: principalPreviewChats{}, limiter: previewchat.NewLimiter()}
	seen := &[]authz.Principal{}
	s.principalProbe = func(r *http.Request) {
		p, ok := authz.From(r.Context())
		if !ok {
			t.Errorf("%s %s: admit handed on a request with no principal", r.Method, r.URL.Path)
		}
		*seen = append(*seen, p)
		panic(errProbeAbort)
	}
	// routedMux, not a bare registerAll: the browser listener's doorless rule
	// sits in front of the mux in production (Handler), so it does here too.
	return s, s.routedMux(), seen
}

// serve runs one request and reports whether it was stopped by the probe.
func serve(t *testing.T, h http.Handler, req *http.Request) (aborted bool, code int) {
	t.Helper()
	rec := httptest.NewRecorder()
	func() {
		defer func() {
			// Any OTHER panic means a handler body ran — against the fakes'
			// nil methods — which is itself the observation "no principal was
			// handed on". It is reported as not-aborted so the caller's own
			// assertion names the failure, rather than crashing the binary.
			if r := recover(); r != nil {
				aborted = r == errProbeAbort //nolint:errorlint // identity of the sentinel
				if !aborted {
					t.Logf("%s %s: the handler ran and panicked: %v", req.Method, req.URL.Path, r)
					rec.Code = http.StatusInternalServerError
				}
			}
		}()
		h.ServeHTTP(rec, req)
	}()
	return aborted, rec.Code
}

// doorRole is the role user 1 (the admin) acts with through via: admin,
// except through a session share link, which acts as the session's owner
// with role MEMBER whatever the owner is (sessionLinkPrincipal), so nothing an
// admin's request may see reaches a link's anonymous holder.
func doorRole(via authz.Via) authz.Role {
	if via == authz.ViaSessionLink || via == authz.ViaPreviewChat {
		return authz.RoleMember
	}
	return authz.RoleAdmin
}

func credential(s *Server, req *http.Request, via authz.Via) {
	switch via {
	case authz.ViaSession:
		req.Header.Set("Cookie", sessionCookieFor(s))
		req.Header.Set("Origin", "http://"+req.Host) // requireOperatorWrite's same-origin half
	case authz.ViaHook:
		req.Header.Set("X-Muster-Token", pHookToken)
	case authz.ViaService:
		req.Header.Set("Authorization", "Bearer "+pServiceToken)
		req.Header.Set(ActorHeader, "principal-test-service")
	case authz.ViaAgent, authz.ViaConnect, authz.ViaRelay:
		req.Header.Set("X-Muster-Token", pAgentToken)
	case authz.ViaToken:
		tok := pAPIToken
		if strings.HasPrefix(req.URL.Path, "/api/token-asks") || strings.HasPrefix(req.URL.Path, "/api/token-pages") {
			tok = pOwnerAsksToken
		}
		if strings.HasPrefix(req.URL.Path, "/api/token-relay/") {
			tok = pOfficerRelayToken
		}
		if req.URL.Path == "/api/token-officer-items" {
			tok = pOfficerItemsToken
		}
		if req.URL.Path == "/api/error-reports" {
			tok = pErrorReportToken
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	case authz.ViaRunner:
		req.Header.Set("Authorization", "Bearer "+pRunnerToken)
	case authz.ViaPlugin:
		req.Header.Set("Authorization", "Bearer "+pPluginToken)
	case authz.ViaServerPlugin:
		req.Header.Set("Authorization", "Bearer "+pServerPluginToken)
		req.Header.Set(MusterActForHeader, pServerSubject)
	case authz.ViaMirrorHost:
		req.Header.Set("Authorization", "Bearer "+pMirrorToken)
	case authz.ViaDevice:
		req.Header.Set("Authorization", "Bearer "+pDeviceToken)
	case authz.ViaPageLink:
		// The credential IS the path: concretePath wrote its placeholder.
		req.URL.Path = strings.Replace(req.URL.Path, pages.SharePrefix+"x1", pages.SharePrefix+pPageToken, 1)
	case authz.ViaSessionLink:
		// The same: the session link's token is the path.
		req.URL.Path = strings.Replace(req.URL.Path, sessionshare.Prefix+"x1", sessionshare.Prefix+pSessionLinkToken, 1)
	case authz.ViaPreviewChat:
		req.Header.Set("Authorization", "Bearer "+pPreviewChatToken)
	}
}

func TestEveryRouteIsClassifiedForItsPrincipal(t *testing.T) {
	golden := map[string]bool{}
	for _, r := range readGolden(t) {
		golden[r] = true
	}
	classified := map[string]bool{}
	for _, r := range publicRoutes {
		classified[r] = true
	}
	for _, rs := range routeVias {
		for _, r := range rs {
			classified[r] = true
		}
	}
	for _, r := range serverNobodyRoutes {
		classified[r] = true
	}
	var unclassified, stale []string
	for r := range golden {
		if !classified[r] {
			unclassified = append(unclassified, r)
		}
	}
	for r := range classified {
		if !golden[r] {
			stale = append(stale, r)
		}
	}
	sort.Strings(unclassified)
	sort.Strings(stale)
	if len(unclassified) > 0 {
		t.Errorf("routes in %s with no principal classification (add each to routeVias under the door "+
			"that admits it, or to publicRoutes if it is deliberately unauthenticated):\n  %s",
			goldenPath, strings.Join(unclassified, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("classified routes that are not in %s:\n  %s", goldenPath, strings.Join(stale, "\n  "))
	}
	for _, r := range publicRoutes {
		for via, rs := range routeVias {
			for _, x := range rs {
				if x == r {
					t.Errorf("%s is listed public AND behind %s", r, via)
				}
			}
		}
	}
}

// TestEveryAuthenticatedRouteAttachesAPrincipal drives each classified route
// through its REAL registered wrapper chain with that door's credential and
// observes the principal at admit's hand-off to the handler.
//
// Per route and door it asserts: (1) with the credential, exactly one
// principal reaches the hand-off, and it is user 1 / admin / THAT door; (2)
// with NO credential, nothing reaches the hand-off — which is what makes (1)
// a fact about the credential rather than about a route that admits anyone.
func TestEveryAuthenticatedRouteAttachesAPrincipal(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	vias := make([]string, 0, len(routeVias))
	for v := range routeVias {
		vias = append(vias, string(v))
	}
	sort.Strings(vias)
	checked := 0
	for _, v := range vias {
		via := authz.Via(v)
		for _, pattern := range routeVias[via] {
			method, path := concretePath(pattern)
			t.Run(string(via)+" "+pattern, func(t *testing.T) {
				*seen = nil
				bare := httptest.NewRequest(method, path, nil)
				if aborted, _ := serve(t, h, bare); aborted || len(*seen) != 0 {
					t.Fatalf("with no credential the request reached a handler (principal %v)", *seen)
				}
				req := httptest.NewRequest(method, path, nil)
				credential(s, req, via)
				aborted, code := serve(t, h, req)
				if !aborted || len(*seen) != 1 {
					t.Fatalf("with the %s credential no principal reached the handler (status %d, saw %v)",
						via, code, *seen)
				}
				want := authz.Principal{UserID: authz.OperatorUserID, Role: doorRole(via), Via: via}
				if got := (*seen)[0]; got != want {
					t.Fatalf("principal = %v; want %v", got, want)
				}
			})
			checked++
		}
	}
	// Positive control on the walk, derived from the golden rather than from
	// the table it is checking: every non-public route must have been driven
	// at least once (the classification test pins that the table and the
	// golden agree; this pins that the loop actually ran them).
	if nonPublic := len(readGolden(t)) - len(publicRoutes) - len(serverNobodyRoutes); checked < nonPublic || nonPublic < 90 {
		t.Fatalf("drove %d route/door pairs; the golden has %d non-public routes", checked, nonPublic)
	}
}

// TestAnUnarmedHookTierAdmitsNobody covers the branch the main walk cannot
// reach: a server with NO MUSTER_HOOK_TOKEN, driven on every ViaHook route with
// no credential, from a loopback caller, an IPv6 loopback caller, a remote one
// and a forwarded one. No route may reach a handler or attach a principal, and
// every answer is a 401 — what an armed server gives a missing token, so
// nothing says the server is unarmed (no 503, no HookUnarmedField). The tier
// used to admit such a caller as user 1, the admin.
//
// The control: the same server armed admits the token on every route, so the
// refusals are the missing secret and not a route that refuses everything.
func TestAnUnarmedHookTierAdmitsNobody(t *testing.T) {
	_, h, seen := newPrincipalTestServerWith(t, AuthConfig{UIPassword: pPassword})
	routes := routeVias[authz.ViaHook]
	if len(routes) < 10 {
		t.Fatalf("instrument check: only %d ViaHook routes", len(routes))
	}
	for _, pattern := range routes {
		method, path := concretePath(pattern)
		t.Run(pattern, func(t *testing.T) {
			for _, caller := range []struct{ addr, forwardedFor string }{
				{"127.0.0.1:1234", ""}, {"[::1]:1234", ""}, {"192.0.2.1:1234", ""}, {"127.0.0.1:1234", "198.51.100.7"},
			} {
				*seen = nil
				req := httptest.NewRequest(method, path, nil)
				req.RemoteAddr = caller.addr
				if caller.forwardedFor != "" {
					req.Header.Set("X-Forwarded-For", caller.forwardedFor)
				}
				rec := httptest.NewRecorder()
				aborted := func() (aborted bool) {
					defer func() {
						if r := recover(); r != nil {
							aborted = true
						}
					}()
					h.ServeHTTP(rec, req)
					return false
				}()
				if aborted || len(*seen) != 0 {
					t.Fatalf("caller %v, unarmed: reached the handler as %v", caller, *seen)
				}
				if rec.Code != http.StatusUnauthorized || strings.Contains(rec.Body.String(), HookUnarmedField) ||
					strings.Contains(rec.Body.String(), "MUSTER_") {
					t.Fatalf("caller %v, unarmed: %d %s; want a 401 that says nothing about the configuration",
						caller, rec.Code, rec.Body.String())
				}
			}
		})
	}
	_, armed, seenArmed := newPrincipalTestServerWith(t, AuthConfig{UIPassword: pPassword, HookToken: pHookToken})
	for _, pattern := range routes {
		method, path := concretePath(pattern)
		*seenArmed = nil
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+pHookToken)
		want := authz.Principal{UserID: authz.OperatorUserID, Role: authz.RoleAdmin, Via: authz.ViaHook}
		if aborted, code := serve(t, armed, req); !aborted || len(*seenArmed) != 1 || (*seenArmed)[0] != want {
			t.Fatalf("CONTROL: %s armed, with the token: aborted=%v status %d saw %v; want %v", pattern, aborted, code, *seenArmed, want)
		}
	}
}

// TestPublicRoutesAreServedWithoutAPrincipal drives every allowlisted public
// route once with EACH door's credential. None may reach admit: a route that
// does is behind a wrapper, so listing it public is a misclassification that
// would exempt it from the walk above. (Driving it with NO credential would
// prove nothing — a mislabelled route simply refuses and attaches nothing.)
func TestPublicRoutesAreServedWithoutAPrincipal(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	doors := []authz.Via{authz.ViaSession, authz.ViaHook, authz.ViaService, authz.ViaAgent, authz.ViaToken, authz.ViaRunner, authz.ViaPlugin, authz.ViaMirrorHost, authz.ViaDevice}
	for _, pattern := range publicRoutes {
		method, path := concretePath(pattern)
		for _, via := range doors {
			t.Run(pattern+" as "+string(via), func(t *testing.T) {
				*seen = nil
				req := httptest.NewRequest(method, path, strings.NewReader(""))
				credential(s, req, via)
				if aborted, _ := serve(t, h, req); aborted || len(*seen) != 0 {
					t.Fatalf("a route listed public attached principal %v — it is behind a wrapper", *seen)
				}
			})
		}
	}
}
