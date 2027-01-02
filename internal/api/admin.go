package api

import (
	"github.com/jackc/pgx/v5"

	"context"
	"crypto/sha256"
	"errors"
	"html"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/auth"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
	"github.com/ZacxDev/muster/internal/users"
)

// --- accounts PR 5: the admin pages ------------------------------------------
//
// /admin/users and /admin/invites: the one place an admin acts on OTHER users.
// Every route is requireAdmin — a session whose principal's role is admin —
// and every write leaves an audit_log row naming who did it.
//
// 🔴 "ADMIN SEES ALL" EXISTS ONLY HERE. An admin's ordinary routes are scoped
// to its own rows by row-level security like anyone's; the store calls behind
// these pages run as authz.System (internal/users), so the ROLE CHECK BELOW IS
// THE WHOLE GATE. The isolation walk classifies each route "admin-only" and
// asserts a member is refused every one, with the admin's own session as the
// control (TestAMemberCannotReachAnyAdminRoute).

// AccountStore is what invites and the admin pages need from internal/users.
type AccountStore interface {
	CreateInvite(ctx context.Context, by users.Actor, tokenHash []byte, email string, expiresAt time.Time) (users.Invite, error)
	ListInvites(ctx context.Context) ([]users.Invite, error)
	RevokeInvite(ctx context.Context, by users.Actor, id int64) error
	OpenInvite(ctx context.Context, tokenHash []byte) (users.Invite, error)
	RedeemInvite(ctx context.Context, tokenHash []byte, email, displayName string,
		create func(context.Context) (string, error), undo func(sub string)) (users.User, error)
	// CreateGuest makes a guest account through a full-access session link
	// (session_guest.go handleSharedJoin), bind binding the link in the same
	// transaction.
	CreateGuest(ctx context.Context, email, displayName string,
		create func(context.Context) (string, error), undo func(sub string),
		bind func(ctx context.Context, tx pgx.Tx, uid int64) error) (users.User, error)
	ListUsers(ctx context.Context) ([]users.User, error)
	SetDisabledAs(ctx context.Context, by *users.Actor, id int64, disabled bool) (users.User, error)
	ResetCredentials(ctx context.Context, id int64) (time.Time, error)
	SetRole(ctx context.Context, by users.Actor, id int64, role authz.Role) (users.User, error)
	Audit(ctx context.Context, by users.Actor, action, object string, detail map[string]any) error
	Audited(ctx context.Context, by users.Actor, action, object string, detail map[string]any, fn func() error) error
	RecentAudit(ctx context.Context, limit int) ([]users.AuditEntry, error)
	// Teams (admin_teams.go; docs/design/team-sharing.md phase 1).
	CreateTeam(ctx context.Context, by users.Actor, name string, firstManager int64) (users.Team, error)
	SetTeamMember(ctx context.Context, by users.Actor, team, user int64, role authz.TeamRole) error
	RemoveTeamMember(ctx context.Context, by users.Actor, team, user int64) error
	ListTeams(ctx context.Context) ([]users.Team, error)
	// A team's own manager (teams_pages.go; phase 2a).
	ReroleTeamMemberAsManager(ctx context.Context, by users.Actor, team, user int64, role authz.TeamRole) error
	AddTeamMemberByEmailAsManager(ctx context.Context, by users.Actor, team int64, email string, role authz.TeamRole) error
	RemoveTeamMemberAsManager(ctx context.Context, by users.Actor, team, user int64) error
	TeamMembers(ctx context.Context, team int64) ([]users.TeamMember, error)
	TeamAudit(ctx context.Context, team int64, limit int) ([]users.AuditEntry, error)
}

// InviteTTL is an invite link's default lifetime; inviteTTLChoices are the
// lifetimes the create form offers.
const InviteTTL = 72 * time.Hour

var inviteTTLChoices = []int{24, 72, 168}

// InvitePath is the invitee's page. The token rides in the URL FRAGMENT
// (`/invite#<token>`), for the reason ClaimPath gives.
const InvitePath = "/invite"

// ResetPath is the password-reset page; its token rides in the fragment too.
const ResetPath = "/auth/reset"

// registerAdminRoutes wires the admin pages. Literal patterns, for the reason
// registerLoginRoutes gives.
func (s *Server) registerAdminRoutes(mux Mux) {
	mux.HandleFunc("GET /admin/users", s.requireAdmin(s.handleAdminUsers))
	mux.HandleFunc("POST /admin/users/{id}/disable", s.requireAdmin(s.handleAdminUserDisable))
	mux.HandleFunc("POST /admin/users/{id}/enable", s.requireAdmin(s.handleAdminUserEnable))
	mux.HandleFunc("POST /admin/users/{id}/role", s.requireAdmin(s.handleAdminUserRole))
	// 🔴 A FRESH SIGN-IN (stepup_gate.go) for both links that let someone in:
	// a reset link and an invite outlive the session that made them. It is the
	// acting admin's credential proof even when neither account has a factor
	// (adminProof asks for more only when one has).
	mux.HandleFunc(adminResetLinkGate.route, s.requireAdmin(s.requireFreshSignIn(s.handleAdminUserResetLink, adminResetLinkGate)))
	mux.HandleFunc("POST /admin/users/{id}/passkeys/delete", s.requireAdmin(s.handleAdminUserPasskeysDelete))
	mux.HandleFunc("GET /admin/invites", s.requireAdmin(s.handleAdminInvites))
	mux.HandleFunc(adminInviteGate.route, s.requireAdmin(s.requireFreshSignIn(s.handleAdminInviteCreate, adminInviteGate)))
	mux.HandleFunc("POST /admin/invites/{id}/revoke", s.requireAdmin(s.handleAdminInviteRevoke))
	s.registerAdminTeamRoutes(mux)
	s.registerAdminAppRoutes(mux)
	s.registerAccountAppRoutes(mux)
}

// adminPagesServed reports whether this server has what the admin pages need.
func (s *Server) adminPagesServed() bool { return s.gt != nil && s.gt.Accounts != nil }

// AdminNoAccounts is what /admin/* says on a server with no account store:
// everyone signs in with the one shared password.
const AdminNoAccounts = "This server uses one shared password, so there are no accounts to manage."

// AdminOnlyRefusal is what a non-admin principal gets from /admin/*.
const AdminOnlyRefusal = "this page is for admins"

// requireAdmin is requireSession plus: the principal's role is admin, the
// admin store is wired, and a write comes from muster's own pages.
func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		if s.refuseNonAdmin(w, r) {
			return
		}
		if !s.adminPagesServed() {
			// Only an admin reaches this (refuseNonAdmin above), so the
			// setup is in the sheet unwithheld (the jargon audit's F095).
			s.renderNotice(w, r, http.StatusServiceUnavailable, "No accounts to manage", AdminNoAccounts,
				noticeExtra{Sheet: ui.SetupSheet("admin-accounts-setup", "How to turn on separate accounts",
					"Separate accounts need a sign-in service (GoTrue); the server reads its address from:", "MUSTER_GOTRUE_URL", true)})
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.isSameOrigin(r) {
			s.refuseCrossOrigin(w, r)
			return
		}
		next(w, r)
	})
}

// requireAdminRole is requireAdmin WITHOUT the account store: the
// principal's role is admin, and a write comes from muster's own pages. It is
// for the admin's settings that are not account management — the instance
// branding (branding.go) — which a password-mode server, whose operator is
// user 1 and an admin but which has no GoTrue, must reach too.
func (s *Server) requireAdminRole(next http.HandlerFunc) http.HandlerFunc {
	return s.requireSession(func(w http.ResponseWriter, r *http.Request) {
		if s.refuseNonAdmin(w, r) {
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && !s.isSameOrigin(r) {
			s.refuseCrossOrigin(w, r)
			return
		}
		next(w, r)
	})
}

// isAdminPrincipal reports whether r's principal's role is admin: THE one
// predicate refuseNonAdmin and the error-report key's mint share.
func isAdminPrincipal(r *http.Request) bool {
	p, ok := authz.From(r.Context())
	return ok && p.Role == authz.RoleAdmin
}

// refuseNonAdmin answers a principal whose role is not admin — the notice for
// a page, AdminOnlyRefusal for anything else — and reports whether it did.
// The ONE role check requireAdmin and requireAdminRole share.
func (s *Server) refuseNonAdmin(w http.ResponseWriter, r *http.Request) bool {
	if isAdminPrincipal(r) {
		return false
	}
	if isDocumentNavigation(r) {
		s.renderNotice(w, r, http.StatusForbidden, "Admins only", "Your account cannot open this page.")
		return true
	}
	s.writeJSON(w, http.StatusForbidden, map[string]any{"error": AdminOnlyRefusal})
	return true
}

func actorOf(r *http.Request) users.Actor {
	p := authz.MustFrom(r.Context())
	return users.Actor{UserID: p.UserID, Via: p.Via}
}

func pathID(r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	return id, err == nil && id > 0
}

// --- layout -------------------------------------------------------------------

const (
	adminCard   = `flex flex-col gap-4 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line`
	adminInput  = `min-h-[44px] rounded-md bg-bg px-3 py-2 text-base text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus`
	adminButton = `press min-h-[44px] rounded-md bg-accent px-3 py-2 text-base font-semibold text-on-accent transition hover:bg-accent/90`
	adminQuiet  = `press min-h-[44px] rounded-md bg-bg px-3 py-2 text-sm font-semibold text-fg ring-1 ring-inset ring-edge`
)

// writeAdminDocument is writeNavDocument with the admin pages' own top: the
// page's heading (title, the page's one <h1>, as the Account page's), the
// settings filter, then the Server section's tiles (the settings registry,
// ui.SettingsSectionsFor) — the admin pages and the server-wide account pages,
// the one being shown marked current — then the page's cards, which flow into
// columns as the screen widens.
//
// 🔴 THE FILTER NARROWS THE TILES ONLY (operator decision): the cards are the
// page's working forms and lists, and none carries ui.SettingsCardAttr — nor
// does the page's "Confirm it's you" dialog or its scripts, which sit in the
// same grid (ui.SettingsCardAttr says what hiding them broke).
func (s *Server) writeAdminDocument(w http.ResponseWriter, r *http.Request, code int, title, active, inner string) {
	tiles := ui.SettingsSectionsHTML(ui.SettingsSectionsFor(s.settingsFeatures(r.Context()), nil, active, ui.SettingsSectionServer))
	s.writeNavDocument(w, r, code, title, ui.NavAdmin, true, `<div class="flex min-w-0 flex-col gap-6" data-settings-scope id="admin-page">
`+settingsPageHeading(title)+`
`+ui.SettingsFilterHTML()+`
<nav aria-label="Admin">`+tiles+`</nav>
<div class="`+ui.NavCardGridClass+`" data-settings-cards>`+inner+`</div></div>`)
}

// settingsPageHeading is a settings page's one <h1>: the Account page's, the
// admin pages' and a team's, one spelling.
func settingsPageHeading(title string) string {
	return `<h1 class="text-balance text-lg font-semibold text-fg">` + html.EscapeString(title) + `</h1>`
}

// shownOnce renders a link that will never be shown again.
func shownOnce(heading, link, note string) string {
	return `<section class="` + adminCard + `" aria-labelledby="once-h">
<h2 id="once-h" class="text-base font-semibold text-fg">` + html.EscapeString(heading) + `</h2>
<p class="text-sm text-fg2">` + html.EscapeString(note) + ` It is shown only this once.</p>
<input id="once-link" readonly value="` + html.EscapeString(link) + `" class="` + adminInput + ` w-full font-mono text-sm" onclick="this.select()">
</section>`
}

func fmtTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// --- /admin/users ---------------------------------------------------------------

func (s *Server) handleAdminUsers(w http.ResponseWriter, r *http.Request) {
	s.renderAdminUsers(w, r, http.StatusOK, "", "")
}

func (s *Server) renderAdminUsers(w http.ResponseWriter, r *http.Request, code int, problem, once string) {
	ctx := r.Context()
	list, err := s.gt.Accounts.ListUsers(ctx)
	if err != nil {
		s.logger.Printf("admin: list users: %v", err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load users", "Try again in a moment.")
		return
	}
	me := authz.MustFrom(ctx).UserID
	passkeys := s.passkeysServed(ctx)
	var b strings.Builder
	gated := false
	b.WriteString(once)
	b.WriteString(problemNode(problem))
	b.WriteString(`<section class="` + adminCard + `"><h2 class="text-base font-semibold text-fg">Everyone with an account</h2><ul class="flex flex-col gap-3" id="admin-users">`)
	for _, u := range list {
		id := strconv.FormatInt(u.ID, 10)
		// The role shown is roleOf's — the ONE role read every principal uses
		// (users.User deliberately carries none; see internal/users).
		role := s.roleOf(ctx, u.ID)
		state := "active"
		switch {
		case u.Disabled():
			state = "disabled"
		case u.GotrueSub == "":
			state = "no login yet"
		}
		name := u.Email
		if name == "" {
			name = u.DisplayName
		}
		b.WriteString(`<li class="flex flex-col gap-2 rounded-lg border border-line px-3 py-3" data-user-id="` + id + `" data-user-email="` + html.EscapeString(u.Email) + `">
<div class="flex flex-wrap items-baseline gap-2"><span class="font-semibold text-fg">` + html.EscapeString(name) + `</span>
<span class="text-xs text-fg2"><span data-user-role>` + html.EscapeString(string(role)) + `</span> · <span data-user-state>` + state + `</span></span></div>`)
		if u.DisplayName != "" && u.Email != "" {
			b.WriteString(`<p class="text-sm text-fg2">` + html.EscapeString(u.DisplayName) + `</p>`)
		}
		b.WriteString(`<div class="flex flex-wrap gap-2">`)
		if u.ID != me {
			if u.Disabled() {
				b.WriteString(`<form method="POST" action="/admin/users/` + id + `/enable"><button type="submit" class="` + adminQuiet + `">Enable</button></form>`)
			} else {
				b.WriteString(`<form method="POST" action="/admin/users/` + id + `/disable"><button type="submit" class="` + adminQuiet + `">Disable</button></form>`)
			}
		}
		other := authz.RoleAdmin
		if role == authz.RoleAdmin {
			other = authz.RoleMember
		}
		b.WriteString(`<form method="POST" action="/admin/users/` + id + `/role"><input type="hidden" name="role" value="` + string(other) + `">
<button type="submit" class="` + adminQuiet + `">Make ` + string(other) + `</button></form>`)
		if u.GotrueSub != "" && u.Email != "" {
			b.WriteString(`<form method="POST" action="/admin/users/` + id + `/reset-link" data-step-up-form><button type="submit" class="` + adminQuiet + `">Reset link</button></form>`)
		}
		if u.GotrueSub != "" && passkeys {
			b.WriteString(`<form method="POST" action="/admin/users/` + id + `/passkeys/delete"><button type="submit" class="` + adminQuiet + `">Remove passkeys</button></form>`)
		}
		// Single sign-on: Remove <provider> link (oidc_signin.go).
		if f := s.adminOIDCHTML(r, u); f != "" {
			b.WriteString(f)
			gated = true
		}
		b.WriteString(`</div></li>`)
	}
	b.WriteString(`</ul></section>`)
	if gated {
		// The step-up gated form above confirms in place.
		b.WriteString(s.stepUpFormsHTML(r, OIDCUnlinkWhy()))
	}
	if entries, err := s.gt.Accounts.RecentAudit(ctx, 25); err == nil && len(entries) > 0 {
		people := auditPeople{me: me, users: map[int64]string{}}
		var teamIDs []int64
		for _, u := range list {
			people.users[u.ID] = personLabel(u.Email, u.DisplayName, u.ID)
		}
		for _, e := range entries {
			if k, v, ok := strings.Cut(e.Object, ":"); ok && k == "team" {
				if tid, err := strconv.ParseInt(v, 10, 64); err == nil {
					teamIDs = append(teamIDs, tid)
				}
			}
		}
		people.teams = s.teamNames(ctx, teamIDs)
		b.WriteString(`<section class="` + adminCard + `"><h2 class="text-base font-semibold text-fg">Recent account activity</h2><ul class="flex flex-col gap-1 text-sm text-fg2" id="admin-audit">`)
		now := s.now()
		for _, e := range entries {
			b.WriteString(`<li>` + auditLineHTML(e, people, now) + `</li>`)
		}
		b.WriteString(`</ul></section>`)
	}
	// The Reset link forms confirm in place (data-step-up-form), on the page's
	// ONE dialog. Drawn by the page, not by writeAdminDocument: /admin/apps
	// draws its own, and two would be two id="term-confirm" on one page.
	b.WriteString(s.stepUpFormsHTML(r, AdminStepUpWhy()))
	s.writeAdminDocument(w, r, code, "Users", "/admin/users", b.String())
}

// adminUserTarget reads {id} and refuses acting on an unknown user.
func (s *Server) adminUserTarget(w http.ResponseWriter, r *http.Request) (users.User, bool) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return users.User{}, false
	}
	u, err := s.gt.Users.ByID(r.Context(), id)
	if errors.Is(err, users.ErrNotFound) {
		http.NotFound(w, r)
		return users.User{}, false
	}
	if err != nil {
		s.logger.Printf("admin: read user %d: %v", id, err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load that user", "Try again in a moment.")
		return users.User{}, false
	}
	return u, true
}

func (s *Server) handleAdminUserDisable(w http.ResponseWriter, r *http.Request) {
	s.adminSetDisabled(w, r, true)
}

func (s *Server) handleAdminUserEnable(w http.ResponseWriter, r *http.Request) {
	s.adminSetDisabled(w, r, false)
}

// adminSetDisabled disables or enables a user through DisableUserAs — the
// same path the CLI takes: users.disabled_at (and, on disable, the session
// cutoff), the audit row IN THE SAME TRANSACTION, the GoTrue ban, and (on
// disable) the END of every stream the user has open, so the user's next
// request and every open SSE/terminal/chat stream is refused
// (TestDisablingAMemberEndsItsStreams).
func (s *Server) adminSetDisabled(w http.ResponseWriter, r *http.Request, disabled bool) {
	u, ok := s.adminUserTarget(w, r)
	if !ok {
		return
	}
	by := actorOf(r)
	if disabled && u.ID == by.UserID {
		s.renderAdminUsers(w, r, http.StatusConflict, "You cannot disable your own account.", "")
		return
	}
	err := s.DisableUserAs(r.Context(), by, u.ID, disabled)
	if errors.Is(err, users.ErrLastAdmin) {
		s.renderAdminUsers(w, r, http.StatusConflict, lastAdminRefusal, "")
		return
	}
	if err != nil {
		// The row change (and its audit row) committed or did not, together;
		// re-read to tell which. A committed change whose GoTrue ban failed is
		// reported, and SetUserDisabledAs has recorded user.ban_failed.
		if cur, rerr := s.gt.Users.ByID(r.Context(), u.ID); rerr != nil || cur.Disabled() != disabled {
			s.logger.Printf("admin: disable=%v user %d: %v", disabled, u.ID, err)
			s.renderAdminUsers(w, r, http.StatusInternalServerError, "That change could not be made. Try again.", "")
			return
		}
		s.renderAdminUsers(w, r, http.StatusBadGateway, err.Error(), "")
		return
	}
	s.logger.Printf("admin: user %d disabled=%v by user %d", u.ID, disabled, by.UserID)
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

// lastAdminRefusal is the page's answer to ErrLastAdmin.
const lastAdminRefusal = "That is the last enabled admin; make another admin first."

func (s *Server) handleAdminUserRole(w http.ResponseWriter, r *http.Request) {
	u, ok := s.adminUserTarget(w, r)
	if !ok {
		return
	}
	role := authz.Role(r.FormValue("role"))
	if role != authz.RoleAdmin && role != authz.RoleMember {
		s.renderAdminUsers(w, r, http.StatusBadRequest, "Choose admin or member.", "")
		return
	}
	// 🔴 A PROMOTION TAKES THE ACTING ADMIN'S PROOF (admin_proof.go).
	var giveBack func()
	if role == authz.RoleAdmin {
		var why string
		why, giveBack = s.adminProof(r, false, false)
		if why != "" {
			s.renderAdminUsers(w, r, http.StatusForbidden, why, "")
			return
		}
	}
	by := actorOf(r)
	_, err := s.gt.Accounts.SetRole(r.Context(), by, u.ID, role)
	if err != nil && giveBack != nil {
		giveBack() // nothing changed: the proof is not spent
	}
	if errors.Is(err, users.ErrLastAdmin) {
		s.renderAdminUsers(w, r, http.StatusConflict, lastAdminRefusal, "")
		return
	}
	if err != nil {
		s.logger.Printf("admin: role of user %d: %v", u.ID, err)
		s.renderAdminUsers(w, r, http.StatusInternalServerError, "The role could not be changed. Try again.", "")
		return
	}
	// No cache to drop: every principal's role is read by roleOf, per
	// request, so the change applies on the user's next request
	// (TestTheLastAdminCannotBeDemotedOrDisabled).
	s.logger.Printf("admin: user %d is now %s (by user %d)", u.ID, role, by.UserID)
	http.Redirect(w, r, "/admin/users", http.StatusSeeOther)
}

// handleAdminUserResetLink mints a password-reset link for a user: GoTrue's
// recovery token, hashed, in the fragment of <public>/auth/reset. Shown once.
func (s *Server) handleAdminUserResetLink(w http.ResponseWriter, r *http.Request) {
	u, ok := s.adminUserTarget(w, r)
	if !ok {
		return
	}
	// 🔴 NOT FOR THE ADMIN'S OWN ACCOUNT: a reset link the session mints
	// for itself would set a new password, and a reset revokes the paired
	// phones — a way around the proof the account pages ask for
	// (passkey_enrol.go). Your own password is changed on Account.
	if u.ID == requestOwner(r.Context()) {
		s.renderAdminUsers(w, r, http.StatusForbidden, AdminSelfRefusal, "")
		return
	}
	if strings.TrimSpace(s.auth.PublicURL) == "" {
		s.renderAdminUsers(w, r, http.StatusServiceUnavailable, "MUSTER_PUBLIC_URL is not set, so there is no address to put in the link.", "")
		return
	}
	if u.GotrueSub == "" || u.Email == "" {
		s.renderAdminUsers(w, r, http.StatusConflict, "That user has no login to reset.", "")
		return
	}
	// 🔴 A RESET LINK FOR AN ACCOUNT THAT HAS HAD A FACTOR takes the acting
	// admin's proof, from an account that has had one too (admin_proof.go): a
	// completed reset clears the target's mark.
	why, giveBack := s.adminProof(r, s.targetMarked(r, u), true)
	if why != "" {
		s.renderAdminUsers(w, r, http.StatusForbidden, why, "")
		return
	}
	by := actorOf(r)
	var hashed string
	// The audit row and the link are one fact: the row commits only if GoTrue
	// made the link, and the link is shown only if the row committed.
	err := s.gt.Accounts.Audited(r.Context(), by, "user.reset_link", users.UserObject(u.ID), nil, func() error {
		var err error
		hashed, err = s.gt.Client.AdminRecoveryLink(r.Context(), clientIP(r), u.Email)
		return err
	})
	if err != nil {
		if giveBack != nil {
			giveBack() // nothing was made: the proof is not spent
		}
		s.logger.Printf("admin: reset link for user %d: %v", u.ID, err)
		s.renderAdminUsers(w, r, http.StatusBadGateway, "A reset link could not be made right now.", "")
		return
	}
	// The account is told a link exists (and again when it is used).
	s.notifySecurity(r.Context(), u.ID, ResetLinkMintedTitle, ResetLinkBody, "/account")
	link := strings.TrimRight(s.auth.PublicURL, "/") + ResetPath + "#" + hashed
	s.renderAdminUsers(w, r, http.StatusOK, "", shownOnce("Reset link for "+u.Email, link,
		"Send this to them. It sets a new password once and then stops working."))
}

// --- /admin/invites -------------------------------------------------------------

func (s *Server) handleAdminInvites(w http.ResponseWriter, r *http.Request) {
	s.renderAdminInvites(w, r, http.StatusOK, "", "")
}

func (s *Server) renderAdminInvites(w http.ResponseWriter, r *http.Request, code int, problem, once string) {
	ctx := r.Context()
	list, err := s.gt.Accounts.ListInvites(ctx)
	if err != nil {
		s.logger.Printf("admin: list invites: %v", err)
		s.renderNotice(w, r, http.StatusInternalServerError, "Could not load invites", "Try again in a moment.")
		return
	}
	var b strings.Builder
	b.WriteString(once)
	b.WriteString(problemNode(problem))
	b.WriteString(`<form method="POST" action="/admin/invites" class="` + adminCard + `" data-step-up-form>
<h2 class="text-base font-semibold text-fg">New invite link</h2>
<label for="invite-email" class="text-sm font-medium text-fg">Email (optional — binds the link to it)</label>
<input id="invite-email" name="email" type="email" autocomplete="off" class="` + adminInput + `">
<p class="text-sm text-fg2">The new account is a <span class="font-semibold text-fg">member</span>. To make an admin, promote them on Users after they join.</p>
<label for="invite-ttl" class="text-sm font-medium text-fg">Expires after</label>
<select id="invite-ttl" name="expires_hours" class="` + adminInput + `">`)
	for _, h := range inviteTTLChoices {
		sel := ""
		if time.Duration(h)*time.Hour == InviteTTL {
			sel = " selected"
		}
		b.WriteString(`<option value="` + strconv.Itoa(h) + `"` + sel + `>` + strconv.Itoa(h) + ` hours</option>`)
	}
	b.WriteString(`</select><button type="submit" class="` + adminButton + `">Create link</button></form>`)
	b.WriteString(`<section class="` + adminCard + `"><h2 class="text-base font-semibold text-fg">Invites</h2><ul class="flex flex-col gap-3" id="admin-invites">`)
	now := s.now()
	me := authz.MustFrom(ctx).UserID
	if len(list) == 0 {
		b.WriteString(`<li class="text-sm text-fg2">No invites yet.</li>`)
	}
	for _, inv := range list {
		id := strconv.FormatInt(inv.ID, 10)
		st := inv.State(now)
		who := inv.Email
		if who == "" {
			who = "anyone with the link"
		}
		// Who made it and when, in words (the jargon audit's F120).
		maker := inv.CreatedByEmail
		if inv.CreatedBy == me {
			maker = "you"
		}
		b.WriteString(`<li class="flex flex-col gap-1 rounded-lg border border-line px-3 py-3" data-invite-id="` + id + `" data-invite-state="` + string(st) + `">
<div class="flex flex-wrap items-baseline gap-2"><span class="font-semibold text-fg">` + html.EscapeString(who) + `</span>
<span class="text-xs text-fg2">` + html.EscapeString(string(inv.Role)) + ` · ` + string(st) + `</span></div>
<p class="text-xs text-fg2">` + ui.PlainWhenHTML("Made ", inv.CreatedAt, now) + ` by ` + html.EscapeString(maker) + ` · ` + ui.PlainWhenHTML("expires ", inv.ExpiresAt, now) + `</p>`)
		if st == users.InviteRedeemed {
			b.WriteString(`<p class="text-xs text-fg2">redeemed by ` + html.EscapeString(inv.RedeemedByEmail) + `</p>`)
		}
		if st == users.InvitePending {
			b.WriteString(`<form method="POST" action="/admin/invites/` + id + `/revoke"><button type="submit" class="` + adminQuiet + `">Revoke</button></form>`)
		}
		b.WriteString(`</li>`)
	}
	b.WriteString(`</ul></section>`)
	// The New invite form confirms in place, on the page's one dialog (see
	// renderAdminUsers).
	b.WriteString(s.stepUpFormsHTML(r, AdminStepUpWhy()))
	s.writeAdminDocument(w, r, code, "Invites", "/admin/invites", b.String())
}

// handleAdminInviteCreate mints an invite: 32 random bytes, only their sha256
// stored, the link `<public>/invite#<token>` shown ONCE in this response.
func (s *Server) handleAdminInviteCreate(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(s.auth.PublicURL) == "" {
		s.renderAdminInvites(w, r, http.StatusServiceUnavailable, "MUSTER_PUBLIC_URL is not set, so there is no address to put in the link.", "")
		return
	}
	email := strings.TrimSpace(r.FormValue("email"))
	if email != "" {
		if a, err := mail.ParseAddress(email); err != nil || a.Address != email {
			s.renderAdminInvites(w, r, http.StatusBadRequest, "Enter a valid email address, or leave it empty.", "")
			return
		}
	}
	ttl := InviteTTL
	if v := r.FormValue("expires_hours"); v != "" {
		h, err := strconv.Atoi(v)
		if err != nil || h < 1 || h > 30*24 {
			s.renderAdminInvites(w, r, http.StatusBadRequest, "Choose an expiry between 1 hour and 30 days.", "")
			return
		}
		ttl = time.Duration(h) * time.Hour
	}
	token, err := auth.RandomToken(32)
	if err != nil {
		s.renderAdminInvites(w, r, http.StatusInternalServerError, "Could not make a token. Try again.", "")
		return
	}
	sum := sha256.Sum256([]byte(token))
	by := actorOf(r)
	inv, err := s.gt.Accounts.CreateInvite(r.Context(), by, sum[:], email, s.now().Add(ttl))
	if errors.Is(err, users.ErrEmailTaken) {
		s.renderAdminInvites(w, r, http.StatusConflict, "A muster account already uses that email.", "")
		return
	}
	if err != nil {
		s.logger.Printf("admin: create invite: %v", err)
		s.renderAdminInvites(w, r, http.StatusInternalServerError, "The invite could not be created. Try again.", "")
		return
	}
	s.logger.Printf("admin: invite %d created by user %d", inv.ID, by.UserID)
	link := strings.TrimRight(s.auth.PublicURL, "/") + InvitePath + "#" + token
	s.renderAdminInvites(w, r, http.StatusOK, "", shownOnce("Invite link", link,
		"Send this link to the person you are inviting. It works once."))
}

func (s *Server) handleAdminInviteRevoke(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	by := actorOf(r)
	err := s.gt.Accounts.RevokeInvite(r.Context(), by, id)
	if errors.Is(err, users.ErrNotRevocable) {
		s.renderAdminInvites(w, r, http.StatusConflict, "That invite is not pending any more.", "")
		return
	}
	if err != nil {
		s.logger.Printf("admin: revoke invite %d: %v", id, err)
		s.renderAdminInvites(w, r, http.StatusInternalServerError, "The invite could not be revoked. Try again.", "")
		return
	}
	s.logger.Printf("admin: invite %d revoked by user %d", id, by.UserID)
	http.Redirect(w, r, "/admin/invites", http.StatusSeeOther)
}
