package api

import (
	"context"
	stdhtml "html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/suggest"
	"golang.org/x/net/html"
)

// THE ACCOUNT PAGES' LAYOUT (the UI audit's larger findings): Add a machine
// in plain steps, Suggested replies in one line, the server-wide cards on
// Server appearance, the Features page grouped by state, a way on from every
// signed-in notice, the not-found page's brand, and styled file pickers. Each
// test pins literals and states (ids, attributes, where an element sits),
// never the constants it checks.

// layoutElems is every element under n that match accepts, in order.
func layoutElems(n *html.Node, match func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && match(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func layoutAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func layoutParse(t *testing.T, page string) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

// layoutAncestor is n's nearest ancestor that match accepts, nil for none.
func layoutAncestor(n *html.Node, match func(*html.Node) bool) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.Type == html.ElementNode && match(p) {
			return p
		}
	}
	return nil
}

func layoutText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return strings.Join(strings.Fields(b.String()), " ")
}

// TestAddAMachineIsPlainStepsWithTheCommandInItsInfo (C1): Account → Hosts
// is ONE card, "Add a machine", in plain steps; the join command, the address
// it names and the installer's variable are only in the step's ⓘ sheet, whose
// Copy copies the exact command. While a machine's code is shown, its card is
// the page's one <h1> and Add a machine steps down to an <h2>.
//
// 🔴 RED on the base branch: the page drew a "Hosts" card and an "Add a
// machine" card, each spelling the command, its address and MUSTER_JOIN_URL in
// the top layer.
func TestAddAMachineIsPlainStepsWithTheCommandInItsInfo(t *testing.T) {
	j := newJoinRig(t)
	w := do(j.h, http.MethodGet, AccountHostsPath, nil, j.fresh(), asNavigation)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d", AccountHostsPath, w.Code)
	}
	main := mainOf(t, w.Body.String())
	top := stripSheets(main)
	for _, gone := range []string{"muster host join", "http://", "MUSTER_JOIN_URL", "install.sh", "<code", "tmux"} {
		if strings.Contains(top, gone) {
			t.Errorf("the top layer still says %q", gone)
		}
	}
	if n := noJargonInTopLayer(t, "Add a machine", main); n < 4 {
		t.Errorf("CONTROL: the scan read %d text(s)", n)
	}
	doc := layoutParse(t, main)
	if n := len(layoutElems(doc, func(n *html.Node) bool { return n.Data == "h1" })); n != 1 {
		t.Errorf("%d <h1>, want 1", n)
	}
	h1 := layoutElems(doc, func(n *html.Node) bool { return n.Data == "h1" })
	if len(h1) == 1 && layoutText(h1[0]) != "Add a machine" {
		t.Errorf("the page's heading is %q, want Add a machine", layoutText(h1[0]))
	}
	// One card: the form, and no card before or beside it.
	cards := layoutElems(doc, func(n *html.Node) bool {
		c, _ := layoutAttr(n, "class")
		return (n.Data == "section" || n.Data == "form") && strings.Contains(c, "rounded-2xl")
	})
	if len(cards) != 1 {
		t.Errorf("%d cards, want the one Add a machine card", len(cards))
	} else if id, _ := layoutAttr(cards[0], "id"); id != "host-join-add" {
		t.Errorf("the card is #%s, want #host-join-add", id)
	}
	steps := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return n.Data == "ol" && id == "host-join-steps" })
	if len(steps) != 1 || len(layoutElems(steps[0], func(n *html.Node) bool { return n.Data == "li" })) != 2 {
		t.Fatal("no two-step list #host-join-steps")
	}
	// The command is in the first step's ⓘ, copied whole.
	sheet := layoutElems(steps[0], func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "host-join-command" })
	if len(sheet) != 1 {
		t.Fatal("the first step has no ⓘ sheet #host-join-command")
	}
	if _, ok := layoutAttr(sheet[0], "data-info-sheet"); !ok {
		t.Error("#host-join-command is not an ⓘ sheet")
	}
	code := layoutElems(sheet[0], func(n *html.Node) bool { _, ok := layoutAttr(n, "data-info-code"); return ok })
	if len(code) != 1 || layoutText(code[0]) != "muster host join http://example.com" {
		t.Errorf("the sheet's code is not the exact command: %v", code)
	}
	if !strings.Contains(layoutText(sheet[0]), "MUSTER_JOIN_URL") {
		t.Error("the sheet does not keep the installer's way")
	}

	// A typed code: the asking machine's card is the page's <h1>.
	a := j.start(t, "laptop")
	w = do(j.h, http.MethodPost, accountHostsAddPath, url.Values{"code": {a.Code}}, j.fresh(), asNavigation)
	doc = layoutParse(t, mainOf(t, w.Body.String()))
	h1 = layoutElems(doc, func(n *html.Node) bool { return n.Data == "h1" })
	if len(h1) != 1 || layoutAncestor(h1[0], func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "host-join-card" }) == nil {
		t.Errorf("with a machine asking, the <h1> is not its card's (%d h1)", len(h1))
	}
	add := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "host-join-add" })
	if len(add) != 1 || len(layoutElems(add[0], func(n *html.Node) bool { return n.Data == "h2" && layoutText(n) == "Add a machine" })) != 1 {
		t.Error("with a machine asking, Add a machine is not an <h2>")
	}
}

// TestSuggestedRepliesSayOneLineAndKeepTheirDetailsInTheInfo (C8): the
// section's top layer is one plain line (what is sent, and on whose key, in
// words); how it works — the vendor's name included — and the caller's counts
// are in its ⓘ sheet, the counts' ids unchanged.
//
// 🔴 RED on the base branch: the description named OpenRouter and the counts'
// list was drawn under it, in the top layer.
func TestSuggestedRepliesSayOneLineAndKeepTheirDetailsInTheInfo(t *testing.T) {
	prefs := &suggestPrefs{off: true, saved: true}
	f := newSuggestFixture(t, func(_ *fakeMirror, ext *Extensions) { ext.Suggest.Prefs = prefs })
	r, _ := http.NewRequestWithContext(operatorCtx(), http.MethodGet, "/account", nil)
	sec := f.s.accountSuggestSection(r)
	top := stripSheets(sec)
	for _, gone := range []string{"OpenRouter", `id="suggest-usage"`, "Sets shown", "Mean edit"} {
		if strings.Contains(top, gone) {
			t.Errorf("the top layer still has %q", gone)
		}
	}
	if !strings.Contains(top, `<p class="text-sm text-fg2" id="suggest-lead">Reply ideas above the message box when a session hands back to you. `+
		`A tap fills the box and never sends; making them sends the conversation to an AI service on your key.</p>`) {
		t.Error("the section's one plain line is not drawn")
	}
	doc := layoutParse(t, sec)
	sheet := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "suggest-details" })
	if len(sheet) != 1 {
		t.Fatal("no ⓘ sheet #suggest-details")
	}
	if _, ok := layoutAttr(sheet[0], "data-info-sheet"); !ok {
		t.Error("#suggest-details is not an ⓘ sheet")
	}
	usage := layoutElems(sheet[0], func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "suggest-usage" })
	if len(usage) != 1 {
		t.Error("the counts are not in the sheet")
	}
	if !strings.Contains(layoutText(sheet[0]), "to OpenRouter on your key") {
		t.Error("the sheet does not say where the conversation goes")
	}
	if !strings.Contains(sec, `data-state="off"`) {
		t.Error("CONTROL: the section is not the switch's off state")
	}
}

// TestTheSuggestServerSettingIsInTheAdminsInfo (C8, decision 5): a state the
// server's own setting decides (the kill switch; on or off for everyone with
// no database) says so in words; the setting's name is only in the ADMIN's
// setup ⓘ, and a member's section carries it nowhere.
//
// 🔴 RED on the base branch: each of the three lines named MUSTER_SUGGEST in
// the top layer, for anyone.
func TestTheSuggestServerSettingIsInTheAdminsInfo(t *testing.T) {
	cases := []struct {
		name, state, words, code string
		mutate                   func(*suggest.Engine)
	}{
		{"kill switch", "server-off", "Off for everyone on this server.", "MUSTER_SUGGEST=off", func(e *suggest.Engine) { e.Off = true }},
		{"no database, on", "on", "On for everyone. This server has no database, so it cannot be turned off per user here.", "MUSTER_SUGGEST=on", func(e *suggest.Engine) {}},
		{"no database, off", "off", "Off for everyone: this server has no database, so there is no per-user switch here.", "MUSTER_SUGGEST=on", func(e *suggest.Engine) { e.On = false }},
	}
	for _, c := range cases {
		f := newSuggestFixture(t, func(_ *fakeMirror, ext *Extensions) { ext.Suggest.Prefs = nil; c.mutate(ext.Suggest) })
		for _, role := range []authz.Role{authz.RoleAdmin, authz.RoleMember} {
			r, _ := http.NewRequestWithContext(asRole(role), http.MethodGet, "/account", nil)
			sec := f.s.accountSuggestSection(r)
			if !strings.Contains(sec, `<p id="suggest-state" data-state="`+c.state+`" class="text-sm text-fg">`+stdhtml.EscapeString(c.words)+`</p>`) {
				t.Errorf("%s as %s: the state line is not %q:\n%s", c.name, role, c.words, sec)
			}
			if strings.Contains(stripSheets(sec), "MUSTER_") {
				t.Errorf("%s as %s: the top layer names the setting", c.name, role)
			}
			doc := layoutParse(t, sec)
			sheet := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "suggest-server-setup" })
			if len(sheet) != 1 {
				t.Errorf("%s as %s: no setup ⓘ #suggest-server-setup", c.name, role)
				continue
			}
			code := layoutElems(sheet[0], func(n *html.Node) bool { _, ok := layoutAttr(n, "data-info-code"); return ok })
			switch role {
			case authz.RoleAdmin:
				if len(code) != 1 || layoutText(code[0]) != c.code {
					t.Errorf("%s: the admin's ⓘ does not hold %s", c.name, c.code)
				}
			default:
				if len(code) != 0 || strings.Contains(sec, "MUSTER_SUGGEST") {
					t.Errorf("%s: a member's section carries the setting", c.name)
				}
			}
		}
	}
}

// TestServerAppearanceLinkIsAnAdminsOnly (C11): the server-wide cards (name
// and logo, theme) are on Server appearance, not Account; Account links there
// for an admin on a server with a branding store, and for no one else; the
// page refuses a member, and is not found without a store.
//
// 🔴 RED on the base branch: Account drew both cards and there was no page.
func TestServerAppearanceLinkIsAnAdminsOnly(t *testing.T) {
	_, h, _, cookie := brandingServer(t)
	as := func(path string, member bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(cookie)
		if member {
			req.Header.Set(testMemberHeader, "2")
		}
		req.Header.Set("Sec-Fetch-Dest", "document")
		req.Header.Set("Sec-Fetch-Mode", "navigate")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	admin := as("/account", false)
	if admin.Code != http.StatusOK {
		t.Fatalf("the admin's Account: %d", admin.Code)
	}
	acct := admin.Body.String()
	if !strings.Contains(acct, `<a href="/account/appearance" id="account-appearance" class="inline-flex min-h-[44px] items-center text-sm text-accent underline">Server appearance</a>`) {
		t.Error("the admin's Account has no Server appearance link")
	}
	for _, gone := range []string{`data-testid="branding"`, `data-testid="theme"`, `id="branding-form"`} {
		if strings.Contains(acct, gone) {
			t.Errorf("the admin's Account still draws %s", gone)
		}
	}
	page := as("/account/appearance", false)
	if page.Code != http.StatusOK {
		t.Fatalf("the admin's Server appearance: %d", page.Code)
	}
	body := mainOf(t, page.Body.String())
	for _, want := range []string{`>Server appearance</h1>`, `data-testid="branding"`, `data-testid="theme"`, `id="appearance-back"`, `href="/account"`} {
		if !strings.Contains(body, want) {
			t.Errorf("Server appearance lacks %s", want)
		}
	}
	if m := as("/account", true); m.Code != http.StatusOK || strings.Contains(m.Body.String(), `id="account-appearance"`) {
		t.Errorf("a member's Account (%d) links Server appearance", m.Code)
	}
	if m := as("/account/appearance", true); m.Code != http.StatusForbidden || strings.Contains(m.Body.String(), `data-testid="branding"`) {
		t.Errorf("a member's Server appearance: %d, want 403 with no card", m.Code)
	}

	// No branding store: no link, and no page.
	s := plainAccountServer(t)
	if acct := pageAs(t, s.handleAccountPage, "/account", authz.RoleAdmin); strings.Contains(acct, `id="account-appearance"`) {
		t.Error("an admin's Account links Server appearance on a server with no branding store")
	}
	rec := httptest.NewRecorder()
	s.handleAppearancePage(rec, httptest.NewRequest(http.MethodGet, "/account/appearance", nil).WithContext(asRole(authz.RoleAdmin)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("Server appearance with no branding store: %d, want 404", rec.Code)
	}
}

// TestTheFeaturesPageGroupsItsRowsByState (C12): what needs setup, then what
// is on, each an open group with its count; what is off in a disclosure that
// starts shut, "Off (N)". Every row is in exactly one group, the one its
// state names, and none is lost.
//
// 🔴 RED on the base branch: the rows were one flat list of cards.
func TestTheFeaturesPageGroupsItsRowsByState(t *testing.T) {
	s, h := featureServer(t, Extensions{}, testFeatureSet(t, nil))
	w := sessionGet(h, s, FeaturesPagePath, true)
	if w.Code != http.StatusOK {
		t.Fatalf("%d", w.Code)
	}
	doc := layoutParse(t, w.Body.String())
	rows := layoutElems(doc, func(n *html.Node) bool { _, ok := layoutAttr(n, "data-feature"); return ok && n.Data == "section" })
	if len(rows) != s.features.Len() {
		t.Fatalf("%d rows for %d features", len(rows), s.features.Len())
	}
	want := map[string]string{"misconfigured": "features-setup", "on": "features-on", "off": "features-off"}
	count := map[string]int{}
	for _, r := range rows {
		st, _ := layoutAttr(r, "data-state")
		id, _ := layoutAttr(r, "id")
		g := layoutAncestor(r, func(n *html.Node) bool { _, ok := layoutAttr(n, "data-features-group"); return ok })
		if g == nil {
			t.Errorf("%s (%s) is in no group", id, st)
			continue
		}
		gid, _ := layoutAttr(g, "id")
		if gid != want[st] {
			t.Errorf("%s (%s) is in #%s, want #%s", id, st, gid, want[st])
		}
		count[gid]++
	}
	// The fixture has all three states (a control: every group is reached).
	for _, gid := range []string{"features-setup", "features-on", "features-off"} {
		if count[gid] == 0 {
			t.Fatalf("CONTROL: no row in #%s", gid)
		}
	}
	off := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == "features-off" })
	if len(off) != 1 || off[0].Data != "details" {
		t.Fatal("the Off group is not a <details>")
	}
	if _, open := layoutAttr(off[0], "open"); open {
		t.Error("the Off group starts open")
	}
	sum := layoutElems(off[0], func(n *html.Node) bool { return n.Data == "summary" })
	if len(sum) != 1 || layoutText(sum[0]) != "Off ("+strconv.Itoa(count["features-off"])+")" {
		t.Errorf("the Off group's summary reads %q", layoutText(sum[0]))
	}
	for _, gid := range []string{"features-setup", "features-on"} {
		g := layoutElems(doc, func(n *html.Node) bool { id, _ := layoutAttr(n, "id"); return id == gid })
		if len(g) != 1 || g[0].Data != "section" {
			t.Errorf("#%s is not an open section", gid)
		}
	}
	// A hint's address opens the shut group before its sheet (the page's script).
	if !strings.Contains(w.Body.String(), "el.closest('details')") || !strings.Contains(w.Body.String(), "shut.open = true") {
		t.Error("the page's script does not open the group a sheet's address names")
	}
}

// TestASignedInNoticeAlwaysHasAWayOn (C14): a notice drawn for a signed-in
// reader that names no way on gets "Back to account"; one that names its own
// keeps only that; a guest's goes back to their shared sessions (they have
// no Account); a signed-out reader's notice gets none (every link inside the
// app answers them with the sign-in form).
//
// 🔴 RED on the base branch: a signed-in notice with no action was a dead end.
func TestASignedInNoticeAlwaysHasAWayOn(t *testing.T) {
	s := plainAccountServer(t)
	signedIn := asRole(authz.RoleMember)
	notice := func(ctx context.Context, extra ...noticeExtra) string {
		rec := httptest.NewRecorder()
		s.renderNotice(rec, httptest.NewRequest(http.MethodGet, "/x", nil).WithContext(ctx), http.StatusForbidden, "Admins only", "Your account cannot open this page.", extra...)
		return rec.Body.String()
	}
	back := `<a id="notice-back-account" class="inline-flex min-h-[44px] items-center font-semibold text-accent underline" href="/account">Back to account</a>`
	if page := notice(signedIn); !strings.Contains(page, back) {
		t.Error("a signed-in notice with no way on has no Back to account")
	}
	own := notice(signedIn, noticeExtra{Action: noticeAction{ID: "retry", Href: "/retry", Text: "Try again"}})
	if !strings.Contains(own, `id="retry"`) || strings.Contains(own, "notice-back-account") {
		t.Error("a notice's own way on was not kept alone")
	}
	if out := notice(context.Background()); strings.Contains(out, "notice-back-account") || strings.Contains(out, "notice-back-shared") || !strings.Contains(out, "Admins only") {
		t.Error("a signed-out notice got a link into the app (or is not the notice)")
	}
	// A guest (a session-share account) has no Account (/account is a 404 to
	// them): their notice goes back to their shared sessions, and that page is
	// one a guest may open.
	guest := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 9, Role: authz.RoleMember, Via: authz.ViaSession, Guest: true})
	g := mainOf(t, notice(guest))
	if !strings.Contains(g, `<a id="notice-back-shared" class="inline-flex min-h-[44px] items-center font-semibold text-accent underline" href="/shared">Back to your shared sessions</a>`) ||
		strings.Contains(g, `href="/account"`) {
		t.Error("a guest's notice does not go back to their shared sessions, or links Account")
	}
	if _, ok := guestRoutes["GET /shared"]; !ok {
		t.Error("CONTROL: GET /shared is not a guest's route")
	}
}

// TestTheNotFoundPageDrawsTheServersBrand (C20): the not-found page has the
// sign-in page's brand above its card — muster's lockup with nothing set, the
// server's logo once one is.
//
// 🔴 RED on the base branch: the card alone, no brand.
func TestTheNotFoundPageDrawsTheServersBrand(t *testing.T) {
	_, h, _, cookie := brandingServer(t)
	nf := func() string {
		req := httptest.NewRequest(http.MethodGet, "/no-such-page", nil)
		req.Header.Set("Sec-Fetch-Dest", "document")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("GET /no-such-page: %d", rec.Code)
		}
		return rec.Body.String()
	}
	page := nf()
	mark, h1 := strings.Index(page, `data-testid="login-mark"`), strings.Index(page, "<h1")
	if mark < 0 || h1 < 0 || mark > h1 {
		t.Errorf("the not-found page has no brand above its card (mark at %d, heading at %d)", mark, h1)
	}
	putLogo(t, h, who{cookie: cookie}, "Team Example", testLogoPNG(t, 24, 12))
	page = nf()
	if !strings.Contains(page, `data-testid="login-brand"`) || !strings.Contains(page, `data-brand-logo`) {
		t.Error("the not-found page does not draw the server's logo")
	}
	// The logo is 64px tall (h-16), and that rule reaches the stylesheet: a
	// class written only in an unscanned api file is never emitted, and the
	// logo drew at its natural size.
	if !strings.Contains(page, `class="h-16 w-auto max-w-[12rem] object-contain"`) {
		t.Error("the logo is not drawn h-16")
	}
	css, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(css), ".h-16{") {
		t.Error("app.css has no .h-16 rule")
	}
}

// TestTheBrandingFilePickersAreStyledButtons (C23): the logo and app icon
// pickers keep the native file input, its button drawn as a 44px secondary
// button — and the stylesheet carries those rules (a class written only in an
// unscanned file is never emitted: the guard reads app.css).
//
// 🔴 RED on the base branch: the inputs were the browser's own grey button.
func TestTheBrandingFilePickersAreStyledButtons(t *testing.T) {
	_, h, _, cookie := brandingServer(t)
	doc := layoutParse(t, get(h, "/account/appearance", cookie, true).Body.String())
	css, err := os.ReadFile("../../web/static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"branding-logo", "branding-app-icon"} {
		in := layoutElems(doc, func(n *html.Node) bool { v, _ := layoutAttr(n, "id"); return v == id })
		if len(in) != 1 {
			t.Fatalf("no #%s", id)
		}
		if ty, _ := layoutAttr(in[0], "type"); ty != "file" {
			t.Errorf("#%s is type %q, want the native file input", id, ty)
		}
		class, _ := layoutAttr(in[0], "class")
		for _, c := range []string{"file:min-h-[44px]", "file:rounded-md", "file:bg-bg", "file:font-semibold", "file:border-edge"} {
			if !strings.Contains(" "+class+" ", " "+c+" ") {
				t.Errorf("#%s lacks %s", id, c)
			}
		}
	}
	for _, rule := range []string{`.file\:min-h-\[44px\]::file-selector-button`, `.file\:border-edge::file-selector-button`, `.file\:bg-bg::file-selector-button`} {
		if !strings.Contains(string(css), rule) {
			t.Errorf("app.css has no %s", rule)
		}
	}
}

