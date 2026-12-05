package api

import (
	"net/http"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// SERVER APPEARANCE (the UI audit's Account page finding): the server-wide
// cards — its name and logo (branding.go) and its theme (theme.go) — are an
// admin's settings for EVERYONE on the server, not the viewer's own account.
// They made Account a long column of cards; they live on a page of their own,
// one link from Account.
//
// 🔴 AN ADMIN'S PAGE, AS THE CARDS WERE. Both sections were drawn for an admin
// only (authz.IsAdmin) and their writes are requireAdminRole: the page is
// behind the same gate (refuseNonAdmin answers a member with "Admins only"),
// and Account draws its link only for an admin on a server with a branding
// store — the condition the sections themselves draw under
// (TestServerAppearanceLinkIsAnAdminsOnly).

// appearancePath is the page. The branding and theme forms' redirects come
// back to it (branding.go, theme.go).
const appearancePath = "/account/appearance"

// AppearanceHeading is the page's title and its Account link's text.
const AppearanceHeading = "Server appearance"

// AppearanceLead is the page's one line.
const AppearanceLead = "How this server looks to everyone on it: its name, logo and colours."

func (s *Server) registerAppearanceRoutes(mux Mux) {
	mux.HandleFunc("GET "+appearancePath, s.requireAdminRole(s.handleAppearancePage))
}

// appearanceServed is whether the page has anything to draw: a branding
// store (the sections' own condition).
func (s *Server) appearanceServed() bool { return s.ext.Branding != nil }

// accountAppearanceLink is Account's link to the page: an admin's only, and
// only when the page is served.
func (s *Server) accountAppearanceLink(r *http.Request) string {
	if !s.appearanceServed() || !authz.IsAdmin(r.Context()) {
		return ""
	}
	return `<a href="` + appearancePath + `" id="account-appearance" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">` + AppearanceHeading + `</a>`
}

func (s *Server) handleAppearancePage(w http.ResponseWriter, r *http.Request) {
	if !s.appearanceServed() {
		http.NotFound(w, r)
		return
	}
	s.writeNavDocument(w, r, http.StatusOK, AppearanceHeading, ui.NavAccount, false, `<div class="flex flex-col gap-4" data-appearance-page>
<section class="flex flex-col gap-3 rounded-2xl border border-line bg-s1/70 px-5 py-6 ring-1 ring-line">
<h1 class="text-balance text-base font-semibold text-fg">`+AppearanceHeading+`</h1>
<p class="text-sm text-fg2">`+AppearanceLead+`</p>
</section>
`+s.accountBrandingSection(r)+`
`+s.accountThemeSection(r)+`
<a href="`+accountPath+`" id="appearance-back" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Back to account</a></div>`)
}
