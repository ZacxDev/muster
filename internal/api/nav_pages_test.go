package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE SIDE NAV ON EVERY SIGNED-IN PAGE — the api half.
//
// internal/api writes some documents itself, as strings: through
// writeAuthDocument (BARE — no navigation) or writeNavDocument (inside
// ui.NavDocument, the app's navigation). The ui package's ledger
// (TestEveryDocumentIsNavOrNamedBare) cannot see these; this one does.

// apiNavWriters are the functions that write a signed-in page through
// writeNavDocument — each draws the side nav.
var apiNavWriters = []string{
	"renderAccountPage",            // /account (handleAccountPage, and the Runs on gate's refusal)
	"handleAppPage",                // /apps/{id}'s one 404 (the page itself is ui.AppPage)
	"handleFeaturesPage",           // /account/features
	"handleAppearancePage",         // /account/appearance (the server's name, logo and theme)
	"renderFeatureOff",             // a route whose feature is off, as a page (always signed in)
	"refuseSessionLink",            // a tag, pin or title-drift link naming no session, as a page (always signed in)
	"handleAccountTeams",           // /account/teams (your teams, each one's notify switch)
	"handleAccountApps",            // /account/apps (the server's apps, Hide and Show)
	"handleAppSignInDecide",        // POST /auth/qr signed in (sign in with the muster app: approve or deny)
	"renderAccountTokens",          // /account/tokens
	"renderAccountHosts",           // /account/hosts (add a machine by its join code)
	"renderCredentials",            // /account/credentials
	"renderAccountPasskeys",        // /account/passkeys
	"renderAsksPage",               // /asks (the Asks page)
	"renderAsksHistory",            // /asks/history (the Asks page's History: Done, decided drafts, Nudges, Log)
	"renderAskPageAt",              // /asks/asks/{id} (one ask, an app screen)
	"renderPluginsPage",            // /plugins
	"renderFlowsPage",              // /flows
	"renderRulesPage",              // /rules (the chief's routing rules)
	"renderPagesList",              // /pages (shareable pages)
	"renderPageDetail",             // /pages/{id} (one page: versions, links, responses)
	"writeManaged",                 // /managed-sessions (one session kept going, and the list)
	"renderSessionSharesStatus",    // /session-shares (one mirrored session's share links)
	"renderLanderPage",             // /lander (the merge queue)
	"handleUsagePage",              // /usage (what the chief costs)
	"handleAnswersPage",            // /answers (how answering question cards went)
	"handleErrorsPage",             // /errors (the error log, admins)
	"handleErrorReportsPage",       // /admin/error-reports (the error-report intake, admins)
	"handleMorningReport",          // /morning, /morning/{date} (the morning report)
	"handleFleetReportPage",        // /fleet-report (the Work report: the fleet report with no chief turn)
	"writeAdminDocument",           // /admin/users, /admin/invites
	"renderNotice",                 // a notice, when its reader is signed in (it is in apiBareWriters too)
	"renderTeamPage",               // /teams/{id} (a team's manager page)
	"renderTeamOfficers",           // /teams/{id}/officers (a team's officers, phase 3)
	"renderTeamChief",              // /teams/{id}/chief (a team's chief, phase 4)
	"renderTeamConnectors",         // /teams/{id}/connectors (the team agents' connector requests, 4.8)
	"renderTeamHosts",              // /teams/{id}/hosts (a team's host tokens, phase 2b.2)
	"renderTeamPlugins",            // /teams/{id}/plugins (a team's viewer plugins, 2b.3b)
	"renderUpdatePage",             // /account/update (an admin's update page, updates.go)
	"handleAgentRotateCredentials", // a rotation's outcome page (team_admin.go)
	"renderOfficerSpawns",          // /officers/spawns (host officer spawns and their team lend)
	"handleContentEntryDetail",     // /plugins/content-entries/{id} (one content entry, from an officer's Content tab)
	"renderContentPoliciesPage",    // /plugins/content-policies (the owner's auto-approval policies)
	"handleOfficersPage",           // /officers (the person's and their teams' officers, O-C)
	"renderOfficerForm",            // /officers/new and /officers/{officer}/edit (the wizard, the edit form)
	"renderOfficerDetail",          // /officers/{officer} (one officer)
}

// apiBareWriters are the functions that write through writeAuthDocument — no
// navigation — and why each is bare.
var apiBareWriters = map[string]string{
	"renderLoginPage":       "the password sign-in form: shown to someone who is not signed in",
	"handleSessionLinkPage": "a full-access session link's join page: its reader has no account here yet, or is about to use the one they have",
	"handleSharedJoin":      "the join page again, with what was wrong: no account yet",
	"handleSharedList":      "a guest's list of the sessions shared with them: a guest has no navigation (guestRoutes)",
	"beginOIDC": "single sign-on's continue page after a Link or Confirm POST: it only moves the browser to the " +
		"provider, at once (a form POST may not redirect there under form-action 'self'); drawn keepSignedIn, so it " +
		"purges nothing of the signed-in reader's",
	"renderGoTrueLogin": "the GoTrue sign-in form: shown to someone who is not signed in",
	"renderClaimForm":   "the admin-claim form: its reader has no account yet",
	"handleInvitePage":  "the invite page: its reader has no account yet",
	"handleAppSignInPhonePage": "the page a sign-in QR opens: it only moves the code from the fragment into a form " +
		"and posts it, signed in or not (the POST decides)",
	"appSignInSignInPrompt": "the phone that opened a sign-in QR has no session: a link to sign in and come back",
	"renderInviteForm":      "the create-your-account form an invite opens: no account yet",
	"renderResetForm":       "the set-a-new-password form a reset link opens: its reader cannot sign in",
	"renderNotice": "a one-message notice, when its reader has NO browser session — a refused or expired " +
		"link, a sign-in that is not configured, a sign-out that did not finish (its session is already revoked): " +
		"every nav link would answer with the sign-in form. A signed-in reader's notice has the nav " +
		"(TestANoticeHasTheNavOnlyForASignedInReader)",
	"refuseLoopbackSignIn": "the sign-in-at-the-public-URL page a loopback http sign-in gets on a __Host- " +
		"deployment: its reader cannot be signed in here (cookie_names.go)",
	"writeNavDocument": "a signed-in page drawn for a GUEST (a session-share account): every link the side nav " +
		"draws is a 404 to them (refuseGuestElsewhere), so theirs is bare, like their other pages " +
		"(TestAGuestIsNeverDrawnTheAppsNavigation)",
	"plainNotFound": "the not-found page, swapped in for Go's bare 404 text: it runs outside every route's sign-in " +
		"check, so it cannot know who is reading, and names nothing a signed-out visitor should not see " +
		"(TestABrowserNeverSeesGosBareNotFoundText)",
}

// TestEveryAPIDocumentIsNavOrNamedBare reads this package's source: every
// function calling writeNavDocument must be in apiNavWriters, every function
// calling writeAuthDocument must be in apiBareWriters — failing when either set
// grows or shrinks — and no other function may spell a document itself.
func TestEveryAPIDocumentIsNavOrNamedBare(t *testing.T) {
	nav, bare, doctype := apiDocumentWriters(t, ".")
	// POSITIVE CONTROL: a scan wired to nothing would report two empty sets.
	if len(nav) < 2 || len(bare) < 2 {
		t.Fatalf("the source scan found %d nav and %d bare writers — it is not observing this package", len(nav), len(bare))
	}
	want := append([]string(nil), apiNavWriters...)
	sort.Strings(want)
	if strings.Join(nav, ",") != strings.Join(want, ",") {
		t.Errorf("writeNavDocument is called from %v; the ledger names %v.\n"+
			"A signed-in page added or removed without updating apiNavWriters.", nav, want)
	}
	var wantBare []string
	for fn := range apiBareWriters {
		wantBare = append(wantBare, fn)
	}
	sort.Strings(wantBare)
	if strings.Join(bare, ",") != strings.Join(wantBare, ",") {
		t.Errorf("writeAuthDocument (no side nav) is called from %v; apiBareWriters names %v.\n"+
			"🔴 A page behind requireSession written this way has no way back to the rest of the app: write it "+
			"with writeNavDocument. A genuinely signed-out page goes in apiBareWriters with its reason.", bare, wantBare)
	}
	if strings.Join(doctype, ",") != "writeAuthDocument" {
		t.Errorf("a <!doctype> is spelled in %v; only writeAuthDocument may write a document by hand — every "+
			"other one goes through it or through internal/ui, where its ledger sees it", doctype)
	}
}

// apiDocumentWriters scans dir's non-test Go files and returns, sorted, the
// functions that call writeNavDocument, those that call writeAuthDocument, and
// those whose body holds a "<!doctype" string literal.
func apiDocumentWriters(t *testing.T, dir string) (nav, bare, doctype []string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	navSet, bareSet, docSet := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					switch fn := x.Fun.(type) {
					case *ast.Ident:
						if fn.Name == "writeAuthDocument" {
							bareSet[fd.Name.Name] = true
						}
					case *ast.SelectorExpr:
						if fn.Sel.Name == "writeNavDocument" {
							navSet[fd.Name.Name] = true
						}
					}
				case *ast.BasicLit:
					if x.Kind == token.STRING && strings.Contains(strings.ToLower(x.Value), "<!doctype") {
						docSet[fd.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	keys := func(m map[string]bool) []string {
		out := make([]string, 0, len(m))
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	return keys(navSet), keys(bareSet), keys(docSet)
}

// navCount is how many side navs (and hamburgers) a response body draws.
func navCount(body string) (roots, opens int) {
	return strings.Count(body, `id="sidebar-root"`), strings.Count(body, `id="sidebar-open"`)
}

// assertDocHeaders: both document writers send no-store and same-origin
// referrers — the split must not have dropped them from either half.
func assertDocHeaders(t *testing.T, what string, h http.Header) {
	t.Helper()
	if got := h.Get("Cache-Control"); got != "no-store" {
		t.Errorf("%s: Cache-Control = %q, want no-store", what, got)
	}
	if got := h.Get("Referrer-Policy"); got != "same-origin" {
		t.Errorf("%s: Referrer-Policy = %q, want same-origin (the page's forms are refused without it)", what, got)
	}
}

// TestEverySignedInPageDrawsTheSideNav requests each signed-in server-authored
// page as a signed-in admin and reads the nav off the response — and each bare
// page signed out, which must draw none.
func TestEverySignedInPageDrawsTheSideNav(t *testing.T) {
	f := newGoTrueFixtureWith(t, &Extensions{
		Attention:   emptyAttention{},
		Plugins:     &countingPlugins{},
		Credentials: &memCreds{},
		// No API-token or flows store: those two pages then render their
		// "this server has no database" state — still the page, which is all
		// this asks about.
	})
	f.fake.EnablePasskeys()
	f.s.gt.Accounts = &memAccounts{rows: f.store}
	sub := f.member("admin@example.com", authz.OperatorUserID, authz.RoleAdmin)
	at, rt, _ := f.fake.Mint(sub)

	// Each page, and the nav entry it must mark as current (the link's id), or
	// "" for a page no entry names.
	// faro: whether the page loads the RUM script. A page that shows or takes a
	// secret loads none (TestEveryNavPageStatesItsTelemetry states why per
	// writer); this reads it off the served page with a collect URL set.
	ui.SetFaroConfig(ui.FaroSettings{URL: "https://faro.example.test/collect"})
	t.Cleanup(func() { ui.SetFaroConfig(ui.FaroSettings{}) })
	pages := []struct {
		path, current string
		faro          bool
	}{
		{"/asks", "sidebar-attention", true},
		{"/account", "sidebar-account", true},
		{"/account/tokens", "sidebar-account", false},
		{ui.CredentialsPath, "sidebar-account", false},
		{"/account/passkeys", "sidebar-account", false},
		{"/plugins", "", false},
		{"/flows", "", false},
		{"/admin/users", "sidebar-admin", false},
		{"/admin/invites", "sidebar-admin", false},
	}
	faroSeen := 0
	for _, p := range pages {
		w := do(f.edge, "GET", p.path, nil, withCookies(at, rt), asNavigation)
		body := w.Body.String()
		if w.Code != http.StatusOK || !strings.Contains(body, "<!doctype") && !strings.Contains(body, "<!DOCTYPE") {
			t.Errorf("GET %s = %d, not a document: %.300s", p.path, w.Code, body)
			continue
		}
		if roots, opens := navCount(body); roots != 1 || opens != 1 {
			t.Errorf("GET %s draws %d side nav(s) and %d hamburger(s), want one of each", p.path, roots, opens)
			continue
		}
		assertDocHeaders(t, "GET "+p.path, w.Header())
		if got := strings.Contains(body, "faro.example.test"); got != p.faro {
			t.Errorf("GET %s loads the RUM script = %v, want %v", p.path, got, p.faro)
		} else if got {
			faroSeen++
		}
		// The nav opens no stream: /asks holds exactly the one its own
		// list script opens, every other page none — as before the nav.
		if n, want := streamCount(body), map[bool]int{true: 1, false: 0}[p.path == "/asks"]; n != want {
			t.Errorf("GET %s opens %d /events stream(s), want %d", p.path, n, want)
		}
		nav := body[strings.Index(body, `id="sidebar"`):]
		nav = nav[:strings.Index(nav, "</nav>")]
		if n := strings.Count(nav, `aria-current="page"`); n != map[bool]int{true: 1, false: 0}[p.current != ""] {
			t.Errorf("GET %s: %d nav links carry aria-current, want %v", p.path, n, p.current)
		}
		if p.current != "" {
			i := strings.Index(nav, `id="`+p.current+`"`)
			if i < 0 {
				t.Errorf("GET %s: the nav has no #%s", p.path, p.current)
				continue
			}
			tag := nav[strings.LastIndex(nav[:i], "<"):]
			if tag = tag[:strings.Index(tag, ">")]; !strings.Contains(tag, `aria-current="page"`) {
				t.Errorf("GET %s: #%s is not the current entry: %s", p.path, p.current, tag)
			}
		}
	}

	// POSITIVE CONTROL for the RUM needle: it was found where it is loaded.
	if faroSeen == 0 {
		t.Error("no page loaded the configured RUM script — the needle is blind")
	}

	// BARE: the pages a signed-out caller is shown. No nav — and still the
	// no-store / same-origin headers.
	for _, path := range []string{"/login", ClaimPath, InvitePath, ResetPath} {
		w := do(f.edge, "GET", path, nil, asNavigation)
		body := w.Body.String()
		if !strings.Contains(body, "<!doctype") {
			t.Errorf("GET %s signed out = %d, not a document: %.300s", path, w.Code, body)
			continue
		}
		if roots, opens := navCount(body); roots != 0 || opens != 0 {
			t.Errorf("GET %s (signed out) draws %d side nav(s) — it is a bare page", path, roots)
		}
		assertDocHeaders(t, "GET "+path, w.Header())
	}
}

// TestTheFrameableViewsDrawTheNavFramedOrNot: the views the view swap opens in
// its frame draw their nav whether the browser loads them as the page or into
// the frame (Sec-Fetch-Dest says which) — the frame covers the whole page, so
// its own nav is the only one reachable while it is on screen — and open no
// /events stream for it.
func TestTheFrameableViewsDrawTheNavFramedOrNot(t *testing.T) {
	ms, mts := viewServer(t, &fakeMirror{online: true, v2: &fakeMirrorV2{}})
	tsrv, tts := terminalServer(t, newFakeTerminal())
	cases := []struct {
		name string
		s    *Server
		base string
		path string
	}{
		{"the mirrored Rendered view", ms, mts.URL, ui.MirrorViewPath("ws", "main")},
		{"the mirrored terminal", ms, mts.URL, ui.MirrorTerminalPath("ws", "main")},
		{"an agent's terminal", tsrv, tts.URL, ui.AgentTerminalPath("keen-wren")},
	}
	for _, c := range cases {
		for _, dest := range []string{"document", "iframe"} {
			req, _ := http.NewRequest(http.MethodGet, c.base+c.path, nil)
			req.Header.Set("Cookie", sessionCookieFor(c.s))
			req.Header.Set("Sec-Fetch-Dest", dest)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			body := string(raw)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s (%s) = %d: %.300s", c.name, dest, resp.StatusCode, body)
			}
			if roots, opens := navCount(body); roots != 1 || opens != 1 {
				t.Errorf("%s loaded as %s draws %d side nav(s) and %d hamburger(s), want one of each", c.name, dest, roots, opens)
			}
			if n := streamCount(body); n != 0 {
				t.Errorf("%s loaded as %s opens %d /events stream(s); it opened none before the side nav", c.name, dest, n)
			}
		}
	}
}

// streamCount counts the /events streams a response's markup opens: an htmx
// sse-connect attribute, or a script constructing an EventSource on /events.
// Both are spelled here as the CODE spells them (attribute with its value, the
// call with its argument), which a comment describing them does not.
func streamCount(body string) int {
	return strings.Count(body, `sse-connect="/events"`) + strings.Count(body, `new EventSource('/events')`)
}

// TestANoticeHasTheNavOnlyForASignedInReader: renderNotice draws the side nav
// for a reader with a browser session (a member refused an admin page, a
// passkeys failure) and none for a signed-out one (a link opened at the wrong
// address) — decided by the request's principal, not by the caller.
func TestANoticeHasTheNavOnlyForASignedInReader(t *testing.T) {
	f := newGoTrueFixtureWith(t, nil)
	f.s.gt.Accounts = &memAccounts{rows: f.store}
	_ = f.member("admin@example.com", authz.OperatorUserID, authz.RoleAdmin)
	msub := f.member("member@example.com", 7, authz.RoleMember)
	at, rt, _ := f.fake.Mint(msub)

	signedIn := []struct{ what, path, says string }{
		{"a member opening an admin page", "/admin/users", "Admins only"},
		{"passkeys switched off in GoTrue", "/account/passkeys", "Passkeys are not available"},
	}
	for _, c := range signedIn {
		w := do(f.edge, "GET", c.path, nil, withCookies(at, rt), asNavigation)
		body := w.Body.String()
		if !strings.Contains(body, c.says) {
			t.Fatalf("%s: GET %s = %d, not the notice %q: %.300s", c.what, c.path, w.Code, c.says, body)
		}
		if roots, opens := navCount(body); roots != 1 || opens != 1 {
			t.Errorf("%s (signed in): the notice draws %d side nav(s) and %d hamburger(s), want one of each", c.what, roots, opens)
		}
		assertDocHeaders(t, c.what, w.Header())
	}

	// Signed out: a claim link opened on the machine port is refused with a
	// notice, and the reader has no session.
	w := do(f.machine, "GET", ClaimPath, nil, asNavigation)
	body := w.Body.String()
	if !strings.Contains(body, "Open this link at the public address") {
		t.Fatalf("GET %s on the machine port = %d, not the notice: %.300s", ClaimPath, w.Code, body)
	}
	if roots, opens := navCount(body); roots != 0 || opens != 0 {
		t.Errorf("the signed-out notice draws %d side nav(s) — it is bare", roots)
	}
	assertDocHeaders(t, "the signed-out notice", w.Header())
}

// apiNavSecret is every writeNavDocument caller's `secret` argument: true for a
// page that SHOWS a one-time secret (a minted token, a reset or invite link)
// or TAKES one (an OAuth token or API key typed in, a passkey ceremony) — it
// then loads no RUM script.
var apiNavSecret = map[string]bool{
	"renderAccountTokens":          true,  // shows a minted API token once
	"renderPluginsPage":            true,  // shows a minted plugin token once
	"renderFlowsPage":              true,  // shows a minted runner token once
	"renderTeamHosts":              true,  // shows a minted team host token once
	"renderAccountHosts":           true,  // takes a join code, which with its machine's binding collects a host token
	"renderTeamPlugins":            true,  // shows a minted team viewer plugin token once
	"renderUpdatePage":             false, // versions and commands, no secret
	"writeAdminDocument":           true,  // shows reset and invite links once
	"renderCredentials":            true,  // takes a Claude OAuth token / an OpenRouter key
	"renderAccountPasskeys":        true,  // runs passkey ceremonies
	"renderAccountPage":            false, // sign-out forms only
	"handleAppPage":                false, // the app page's 404: no secret
	"handleFeaturesPage":           false, // variable names and states, never a value
	"handleAppearancePage":         false, // the server's name, logo and theme: no secret
	"renderFeatureOff":             false, // the feature's plain name; an admin's ⓘ holds variable names, never a value
	"renderAsksPage":               false, // the queue; the shell beside it has Faro already
	"renderAsksHistory":            false, // closed asks, decided drafts, nudge decisions, the ask log: no secret
	"renderAskPageAt":              false, // one ask and its answer box
	"renderNotice":                 false, // one sentence
	"refuseSessionLink":            false, // the bad-link card: two sentences and the way back
	"renderRulesPage":              false, // the owner's rules: matches, actions, counts; no secret
	"renderPagesList":              true,  // each row's Share button carries its live link: a bearer capability
	"renderPageDetail":             true,  // shows each live share link: a bearer capability
	"writeManaged":                 true,  // shows a prompt its owner saved: their words, which no RUM script records
	"renderSessionSharesStatus":    true,  // shows a new session share link once: a bearer capability
	"renderLanderPage":             true,  // change titles and reviewers' findings about code, which no RUM script records
	"handleUsagePage":              false, // token counts and senders the owner already sees; no secret
	"handleAnswersPage":            false, // reason codes, shapes and redacted pane snapshots the owner's own terminal showed; no secret
	"handleErrorsPage":             false, // error kinds, redacted messages, code locations and versions; no secret
	"handleErrorReportsPage":       false, // other installs' normalised error reports; no secret
	"handleMorningReport":          false, // the owner's own questions, done and stuck lines, usage; no secret
	"handleFleetReportPage":        false, // the owner's sessions' names, projects, focus titles and pull requests; no secret
	"renderTeamPage":               false, // members, roles and activity; no secret shown or taken
	"handleAccountTeams":           false, // your teams, roles and notify switches; no secret shown or taken
	"handleAccountApps":            false, // the server's apps and your own state under each; no secret shown or taken
	"handleAppSignInDecide":        true,  // carries a sign-in code in its Approve / Deny forms
	"handleContentEntryDetail":     false, // a post's text, venue, state and schedule; no secret shown or taken
	"renderContentPoliciesPage":    false, // a policy's officers, venues, caps and expiry; no secret shown or taken
	"renderTeamOfficers":           false, // officer types, charters and definitions; no secret shown or taken (a charter holds none: officers-builtin.md)
	"renderTeamChief":              false, // the team chief's status and account name; no secret shown or taken
	"renderTeamConnectors":         false, // agent names, connector names, repositories; the App's token is never shown or taken
	"handleAgentRotateCredentials": false, // a rotation's outcome sentence; the new credentials are never shown, nothing is typed
	"renderOfficerSpawns":          false, // spawn rows: officer, instance, host, window; no secret shown or taken
	"handleOfficersPage":           false, // officer rows and where they can run; no secret shown or taken
	"renderOfficerForm":            false, // a declaration (name, instructions, runtime, schedule); holds no secret: a DB officer has none
	"renderOfficerDetail":          false, // queue, instances, asks, drafts, schedules; no secret shown or taken
}

// TestEveryNavPageStatesItsTelemetry reads every writeNavDocument call in this
// package and holds its literal `secret` argument to apiNavSecret — failing
// for a caller with no entry, an entry with no caller, a value that differs,
// and an argument that is not a literal (a computed one could not be stated).
func TestEveryNavPageStatesItsTelemetry(t *testing.T) {
	got := map[string]string{}
	fset := token.NewFileSet()
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "writeNavDocument" {
					return true
				}
				v := "<not a literal>"
				if len(call.Args) >= 7 { // 8 with an app screen (ui.NavApp)
					if id, ok := call.Args[5].(*ast.Ident); ok && (id.Name == "true" || id.Name == "false") {
						v = id.Name
					}
				}
				if prev, dup := got[fd.Name.Name]; dup && prev != v {
					v = prev + " and " + v
				}
				got[fd.Name.Name] = v
				return true
			})
		}
	}
	if len(got) < 2 {
		t.Fatalf("found %d writeNavDocument callers — the scan is not observing this package", len(got))
	}
	for fn, v := range got {
		want, ok := apiNavSecret[fn]
		switch {
		case !ok:
			t.Errorf("%s writes a nav page with secret=%s and apiNavSecret has no entry for it: state whether it "+
				"shows or takes a secret (no RUM script) or not", fn, v)
		case v != map[bool]string{true: "true", false: "false"}[want]:
			t.Errorf("%s passes secret=%s; apiNavSecret says %v", fn, v, want)
		}
	}
	for fn := range apiNavSecret {
		if _, ok := got[fn]; !ok {
			t.Errorf("apiNavSecret names %s, which no longer calls writeNavDocument", fn)
		}
	}
}

// TestAFramedLoadWithoutASessionIsSentToSignIn: a load into the view swap's
// frame (Sec-Fetch-Dest: iframe) with no session is a document navigation —
// it gets the 303 to sign-in, which the swap's load check hands to the TOP
// window — never the XHR answer, a JSON error drawn full-screen in the frame.
// The `document` load is the control: both must answer alike.
func TestAFramedLoadWithoutASessionIsSentToSignIn(t *testing.T) {
	_, ts := viewServer(t, &fakeMirror{online: true, v2: &fakeMirrorV2{}})
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for _, path := range []string{ui.MirrorViewPath("ws", "main"), ui.MirrorTerminalPath("ws", "main")} {
		for _, dest := range []string{"document", "iframe"} {
			req, _ := http.NewRequest(http.MethodGet, ts.URL+path, nil)
			req.Header.Set("Sec-Fetch-Dest", dest)
			req.Header.Set("Sec-Fetch-Mode", "navigate")
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			want := loginPath + "?next=" + url.QueryEscape(path)
			if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
				t.Errorf("GET %s (Sec-Fetch-Dest: %s) signed out = %d Location %q, want 303 %q (body %.120s)",
					path, dest, resp.StatusCode, resp.Header.Get("Location"), want, raw)
			}
		}
	}
}
