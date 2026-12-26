package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/users"
)

// teamUsers is a users store in which user `team` is a TEAM (users.kind =
// 'team') and everyone else a person: user 1 admin, the rest members.
type teamUsers struct{ team int64 }

func (u teamUsers) Role(_ context.Context, id int64) (authz.Role, error) {
	if id == authz.OperatorUserID && id != u.team {
		return authz.RoleAdmin, nil
	}
	return authz.RoleMember, nil
}

func (u teamUsers) Account(ctx context.Context, id int64) (users.Account, error) {
	r, _ := u.Role(ctx, id)
	return users.Account{Role: r, Team: id == u.team}, nil
}

// HoldTeamRole: teamUsers holds no memberships, so the send fence REFUSES.
func (teamUsers) HoldTeamRole(context.Context, int64, int64) (authz.TeamRole, bool, func(), error) {
	return "", false, func() {}, nil
}

// doorAdmitsATeam is EVERY door a route is reached through (routeVias' keys)
// and whether it admits a TEAM's credential. Only an agent's own token does:
// there the team is the agent row's owner (a team-owned agent acting as its
// owner, through the team acting principal), never a sign-in. It fails when
// the door set grows OR shrinks, so a new door decides here, and the walk
// below holds admit to it by behaviour. A team host's mirror token (2b.2) is
// the other: there the team is the token's owner.
var doorAdmitsATeam = map[authz.Via]bool{
	authz.ViaAgent:        true,  // /agent/*, /mcp: requireAgentToken
	authz.ViaConnect:      true,  // /connect/*: requireConnectorAgent
	authz.ViaRelay:        true,  // the approval relay: requireRelayAgent
	authz.ViaSession:      false, // a person, in the browser
	authz.ViaHook:         false, // the shared machine token
	authz.ViaService:      false, // the service token
	authz.ViaToken:        false, // a person's API token
	authz.ViaRunner:       false, // a host's flow runner
	authz.ViaMirrorHost:   true,  // a mirror host: a TEAM HOST's token (2b.2) acts as the team, through teamHostTools
	authz.ViaPageLink:     false, // a page share link
	authz.ViaSessionLink:  false, // a session share link
	authz.ViaPreviewChat:  false, // a preview's chat token: a team-owned preview has no chat
	authz.ViaDevice:       false, // a paired phone
	authz.ViaPlugin:       true,  // a plugin: a TEAM VIEWER PLUGIN's token (2b.3b) acts as the team, through teamPluginRoutes
	authz.ViaServerPlugin: false, // a server app acting for one PERSON: never a team (serverGrantLive admits persons only)
}

// TestOnlyTheAgentDoorsAdmitATeam is the ledger over every authenticated
// entry point: each route in routes.golden, through its REAL wrapper, with
// EACH door's credential (routeVias, which
// TestEveryRouteIsClassifiedForItsPrincipal pins to the golden — so a new
// route or door is walked here without anyone remembering to add it). Every
// door's credential resolves to user 1 in this harness; here user 1 is a
// TEAM. On an agent's own token (doorAdmitsATeam) the request reaches the
// handler as the TEAM ACTING PRINCIPAL — user 1, Team, member, no Teams;
// on every other door it is refused with the team refusal and reaches no
// handler. The CONTROL is the same request with user 1 a person: it reaches
// admit's hand-off, so each outcome is a fact about the kind, not about a
// malformed request.
func TestOnlyTheAgentDoorsAdmitATeam(t *testing.T) {
	var missing, stale []string
	for v := range routeVias {
		if _, ok := doorAdmitsATeam[v]; !ok {
			missing = append(missing, string(v))
		}
	}
	for v := range doorAdmitsATeam {
		if _, ok := routeVias[v]; !ok {
			stale = append(stale, string(v))
		}
	}
	sort.Strings(missing)
	sort.Strings(stale)
	if len(missing) > 0 || len(stale) > 0 {
		t.Fatalf("doorAdmitsATeam is out of step with routeVias: doors with no entry %v; entries that are no door %v", missing, stale)
	}
	s, h, seen := newPrincipalTestServer(t)
	refused, admitted := 0, 0
	for _, v := range sortedVias() {
		via := authz.Via(v)
		for _, pattern := range routeVias[via] {
			method, path := concretePath(pattern)
			t.Run(string(via)+" "+pattern, func(t *testing.T) {
				// Control: a person reaches the handler.
				s.ext.Users = teamUsers{team: -1}
				*seen = nil
				req := httptest.NewRequest(method, path, nil)
				credential(s, req, via)
				if aborted, code := serve(t, h, req); !aborted || len(*seen) != 1 {
					t.Fatalf("control: user 1 as a person did not reach the handler (status %d)", code)
				}
				if (*seen)[0].Team {
					t.Fatalf("control: user 1 as a person arrived as a team: %+v", (*seen)[0])
				}
				// User 1 is a team.
				s.ext.Users = teamUsers{team: authz.OperatorUserID}
				*seen = nil
				req = httptest.NewRequest(method, path, nil)
				credential(s, req, via)
				if doorAdmitsATeam[via] {
					if aborted, code := serve(t, h, req); !aborted || len(*seen) != 1 {
						t.Fatalf("a team-owned agent's %s credential did not reach the handler (status %d)", via, code)
					}
					want := authz.Principal{UserID: authz.OperatorUserID, Team: true, Role: authz.RoleMember, Via: via}
					if got := (*seen)[0]; got != want {
						t.Fatalf("a team-owned agent's %s credential arrived as %+v; want the team acting principal %+v", via, got, want)
					}
					admitted++
					return
				}
				rec := httptest.NewRecorder()
				func() {
					defer func() {
						if r := recover(); r == errProbeAbort { //nolint:errorlint // identity of the sentinel
							t.Fatalf("a team's %s credential reached the handler", via)
						} else if r != nil {
							t.Fatalf("the request panicked instead of being refused: %v", r)
						}
					}()
					h.ServeHTTP(rec, req)
				}()
				if len(*seen) != 0 {
					t.Fatalf("a team's %s credential reached the handler as %v", via, *seen)
				}
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), TeamSignInRefusal) {
					t.Fatalf("a team's %s credential: %d %q; want 403 with the team refusal", via, rec.Code, rec.Body.String())
				}
				refused++
			})
		}
	}
	// Positive controls on the walk: the golden's non-public routes were
	// driven, and BOTH outcomes were observed.
	if nonPublic := len(readGolden(t)) - len(publicRoutes); refused+admitted < nonPublic || nonPublic < 90 {
		t.Fatalf("walked %d route/door pairs (%d refused, %d admitted); the golden has %d non-public routes", refused+admitted, refused, admitted, nonPublic)
	}
	if admitted == 0 || refused == 0 {
		t.Fatalf("admitted %d, refused %d: the walk observed only one outcome", admitted, refused)
	}
}

// publicRouteTeamGuard says, for EVERY route that no muster door admits
// (publicRoutes), why a team cannot use it. It is pinned to publicRoutes in
// both directions, so a new unauthenticated entry point cannot ship without
// someone stating, here, how it keeps a team out.
//
// ⚠ A FORCING FUNCTION, NOT COVERAGE. It checks that a sentence exists, never
// that the route behaves as the sentence says. The behavioural tests are
// TestATeamRowIsNeverASignInIdentity (the sign-in rows) and
// TestATeamMirrorTokenAuthenticatesAsTheTeam (the mirror rows).
var publicRouteTeamGuard = map[string]string{
	// No identity at all: nothing for a team to be.
	"GET /apple-touch-icon-precomposed.png": guardNoIdentity,
	"GET /apple-touch-icon.png":             guardNoIdentity,
	"GET /favicon.ico":                      guardNoIdentity,
	"GET /ui-kit/v1/pdf.mjs":                guardNoIdentity,
	"GET /ui-kit/v1/pdf.worker.mjs":         guardNoIdentity,
	// The chat frame reads no credential; its API's chat token resolves to
	// a team never (a team-owned preview has no chat: admit refuses it).
	"GET /embed/preview-chat":          guardNoIdentity,
	"GET /health":                      guardNoIdentity,
	"GET /login":                       guardNoIdentity,
	"POST /auth/clear-caches":          guardNoIdentity,
	"GET /manifest.webmanifest":        guardNoIdentity,
	"GET /.well-known/assetlinks.json": guardNoIdentity,
	"GET /api/device/web":              guardNoIdentity,
	"GET /api/instance":                guardNoIdentity,
	"GET /brand/logo.png":              guardNoIdentity,
	"GET /brand/icon-192.png":          guardNoIdentity,
	"GET /brand/icon-512.png":          guardNoIdentity,
	"GET /ui-kit/v1/kit.css":           guardNoIdentity,
	"GET /ui-kit/v1/theme.css":         guardNoIdentity,
	"GET /ui-kit/v1/icons.svg":         guardNoIdentity,
	"GET /ui-kit/v1/kit.js":            guardNoIdentity,
	"GET /readyz":                      guardNoIdentity,
	"GET /static/":                     guardNoIdentity,
	"GET /sw.js":                       guardNoIdentity,
	"POST /logout":                     guardNoIdentity,
	"/llm/":                            guardNoIdentity,
	"GET /auth/claim":                  guardNoIdentity,
	"GET /invite":                      guardNoIdentity,
	"GET /auth/reset":                  guardNoIdentity,
	// Sign-in doors: each yields a session for a user found by GoTrue
	// subject or email, which never names a team (users.BySub, IDByEmail,
	// CreateClaimInvite and the users_team_no_login CHECK:
	// TestATeamRowIsNeverASignInIdentity) — and the session then passes admit.
	"POST /login":                guardSignIn,
	"POST /auth/claim":           guardSignIn,
	"POST /invite":               guardSignIn,
	"POST /shared/join":          guardSignIn,
	"POST /auth/reset":           guardSignIn,
	"POST /auth/passkey/options": guardSignIn,
	"POST /auth/passkey/verify":  guardSignIn,
	// Sign in with the muster app: starting, polling and the phone's page
	// carry no identity; a signed-in phone's POST goes through admit, which
	// refuses a team; the redeem issues a session for the approver, who
	// signinreq.Redeem checks is a person (users.PersonIDs) in gotrue mode.
	"POST /login/app":        guardNoIdentity,
	"GET /login/app/status":  guardNoIdentity,
	"POST /login/app/redeem": guardSignIn,
	"GET /auth/qr":           guardNoIdentity,
	"POST /auth/qr":          guardNoIdentity,
	// Single sign-on: the start only sends a signed-out browser to the
	// provider; the callback signs in the user a link names (users.ByID,
	// persons only) or makes a member, a person.
	"GET /auth/oidc/start":    guardNoIdentity,
	"GET /auth/oidc/callback": guardSignIn,
	// Pairing is started by an ANONYMOUS caller naming its owner by email or
	// display name — a team's name is one — so the owner lookup finds persons
	// only (users.PersonIDs): a team's name yields a decoy
	// (TestAPairingRequestNamingATeamIsADecoy). The poll reads the request the
	// first call filed, so it can name no one else.
	"POST /plugin/v1/pair":             guardPairOwner,
	"GET /plugin/v1/pair/{request_id}": guardPairOwner,
	"POST /api/device/pair":            guardMintedByASession,
	"GET /f/{id}":                      "an HMAC over one upload's id; it names no user",
	"GET /page-media/{cap}":            "an HMAC over one asset's stream: its user is the link's owner or the viewer who minted it, a person (a team owner's link is refused at the share link's door, as GET /s/{token} is)",
	// The mirror plugin's own doors: a team-owned token is a TEAM HOST's
	// (2b.2), and registers its host and its questions under the team, never
	// as a sign-in (mirror.PGStore.Authenticate:
	// TestATeamMirrorTokenAuthenticatesAsTheTeam); a second connection for a
	// live team host waits for a manager (TestASecondTeamHostConnectionWaitsForAManager).
	"GET /mirror/connect": guardMirrorToken,
	"POST /mirror/ask":    guardMirrorToken,
	// `muster host join` (host_join.go): starting and cancelling an attempt
	// carry no identity; the wait hands over a token an owner's browser
	// session minted as itself (POST /account/hosts/add/approve), and admit
	// refuses that session to a team.
	"POST /mirror/join":        guardNoIdentity,
	"POST /mirror/join/cancel": guardNoIdentity,
	"POST /mirror/join/wait":   guardMintedByASession,
}

const (
	guardNoIdentity       = "no identity: serves the same thing to everyone, or only starts a sign-in"
	guardSignIn           = "a sign-in that finds persons only"
	guardMintedByASession = "its single-use code is minted by a signed-in session, which admit refuses to a team"
	guardMirrorToken      = "a team-owned mirror token is a team host's: the host registers under the team, which never signs in"
	guardPairOwner        = "an anonymous request whose owner lookup by name finds persons only"
)

func TestEveryPublicRouteSaysHowATeamIsKeptOut(t *testing.T) {
	listed := map[string]bool{}
	for _, r := range publicRoutes {
		listed[r] = true
		if publicRouteTeamGuard[r] == "" {
			t.Errorf("public route %s has no entry in publicRouteTeamGuard: say how it keeps a team out", r)
		}
	}
	for r := range publicRouteTeamGuard {
		if !listed[r] {
			t.Errorf("publicRouteTeamGuard lists %s, which is not a public route", r)
		}
	}
	if len(publicRoutes) < 20 {
		t.Fatalf("publicRoutes has %d entries; the ledger is reading nothing", len(publicRoutes))
	}
}

// TestAnUnreadableAccountIsRefusedAtEveryDoor (#654 round 1 🟢): when the
// account cannot be read, principalFor's fallback cannot know the kind, so
// every door fails CLOSED — a retryable 503, no handler reached — on every
// route/door pair. The CONTROL is the same request with the account readable.
func TestAnUnreadableAccountIsRefusedAtEveryDoor(t *testing.T) {
	s, h, seen := newPrincipalTestServer(t)
	var fail atomic.Bool
	s.ext.Users = failingUsers{fail: &fail}
	refused := 0
	for _, v := range sortedVias() {
		via := authz.Via(v)
		for _, pattern := range routeVias[via] {
			method, path := concretePath(pattern)
			fail.Store(false)
			*seen = nil
			req := httptest.NewRequest(method, path, nil)
			credential(s, req, via)
			if aborted, code := serve(t, h, req); !aborted || len(*seen) != 1 {
				t.Fatalf("control %s %s: a readable account did not reach the handler (status %d)", via, pattern, code)
			}
			fail.Store(true)
			*seen = nil
			req = httptest.NewRequest(method, path, nil)
			credential(s, req, via)
			rec := httptest.NewRecorder()
			func() {
				defer func() {
					if r := recover(); r == errProbeAbort { //nolint:errorlint // identity of the sentinel
						t.Fatalf("%s %s: an unreadable account reached the handler", via, pattern)
					} else if r != nil {
						t.Fatalf("%s %s: the request panicked instead of being refused: %v", via, pattern, r)
					}
				}()
				h.ServeHTTP(rec, req)
			}()
			if len(*seen) != 0 {
				t.Fatalf("%s %s: an unreadable account reached the handler", via, pattern)
			}
			// The connector door refuses an unreadable owner itself, before
			// admit, with its own retryable 503; every other door is admit's.
			if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "could not be read") ||
				(rec.Header().Get("Retry-After") == "" && !strings.Contains(rec.Body.String(), `"retryable":true`)) {
				t.Fatalf("%s %s: an unreadable account got %d %q; want a retryable 503 with the refusal", via, pattern, rec.Code, rec.Body.String())
			}
			refused++
		}
	}
	if nonPublic := len(readGolden(t)) - len(publicRoutes); refused < nonPublic || nonPublic < 90 {
		t.Fatalf("refused %d route/door pairs; the golden has %d non-public routes", refused, nonPublic)
	}
}

func sortedVias() []string {
	out := make([]string, 0, len(routeVias))
	for v := range routeVias {
		out = append(out, string(v))
	}
	sort.Strings(out)
	return out
}
