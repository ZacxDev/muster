package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/gotrue"
	"github.com/ZacxDev/muster/internal/sessionshare"
)

// THE JOIN PAGE IS ONE CARD (session_guest.go sharedJoinForm): signed out, it
// offers Sign up, Log in and Continue as guest; Sign up opens the sign-up form
// in the same card (?signup=1 without JavaScript), with Back; a failed sign-up
// comes back with the form open; a signed-in browser sees Continue as <them>
// instead of Sign up and Log in; Log in goes to the sign-in page with a next
// that brings the visitor back to the same join page.

// gotrueTwin points the world's gotrue-mode twin at the fixture's link store
// and mirror, so a link's page can be opened through it, and returns its
// handler.
func (f *shareFix) gotrueTwin() http.Handler {
	ext := &f.w.gtSrv.ext
	ext.SessionShares, ext.Mirror, ext.MirrorTokens = f.store, f.w.srv.ext.Mirror, f.w.srv.ext.MirrorTokens
	ext.PublicURL = f.w.srv.ext.PublicURL
	return f.w.gtH
}

// anonOn is a GET (or a same-origin form POST, when form is not nil) to h with
// no credential.
func anonOn(h http.Handler, method, path string, form url.Values) *httptest.ResponseRecorder {
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", "http://muster.test")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.Host = "muster.test"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

// joinDoc parses a join page's answer.
func joinDoc(t *testing.T, rec *httptest.ResponseRecorder) *html.Node {
	t.Helper()
	doc, err := html.Parse(strings.NewReader(rec.Body.String()))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func jcAttr(n *html.Node, key string) (string, bool) {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

func jcByID(n *html.Node, id string) *html.Node {
	if n.Type == html.ElementNode {
		if v, _ := jcAttr(n, "id"); v == id {
			return n
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if m := jcByID(c, id); m != nil {
			return m
		}
	}
	return nil
}

func jcAll(n *html.Node, keep func(*html.Node) bool) []*html.Node {
	var out []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && keep(n) {
			out = append(out, n)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return out
}

func jcText(n *html.Node) string {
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

// jcShown reports whether no element from n up carries `hidden`.
func jcShown(n *html.Node) bool {
	for ; n != nil; n = n.Parent {
		if n.Type == html.ElementNode {
			if _, h := jcAttr(n, "hidden"); h {
				return false
			}
		}
	}
	return true
}

// jcIDs is each of ns as "<id>|<its words>".
func jcIDs(ns []*html.Node) []string {
	var out []string
	for _, n := range ns {
		id, _ := jcAttr(n, "id")
		out = append(out, id+"|"+jcText(n))
	}
	return out
}

// jcInner is the markup inside n, rendered by the parser (so two spellings of
// one drawing compare equal).
func jcInner(n *html.Node) string {
	var b strings.Builder
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		_ = html.Render(&b, c)
	}
	return b.String()
}

// jcHasIcon reports whether n draws the ui kit icon name: an svg whose
// drawing is the kit's.
func jcHasIcon(t *testing.T, n *html.Node, name string) bool {
	t.Helper()
	kit, err := html.Parse(strings.NewReader(sharedJoinIcon(name)))
	if err != nil {
		t.Fatal(err)
	}
	want := jcAll(kit, func(e *html.Node) bool { return e.Data == "svg" })
	if len(want) != 1 || jcInner(want[0]) == "" {
		t.Fatalf("the kit draws no %s", name)
	}
	for _, svg := range jcAll(n, func(e *html.Node) bool { return e.Data == "svg" }) {
		if jcInner(svg) == jcInner(want[0]) {
			return true
		}
	}
	return false
}

func jcSame(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestTheJoinPageIsOneCardOfThreeChoices: signed out, the page is ONE card —
// its heading, one line, and exactly three choices, in order: Sign up, Log in,
// Continue as guest, each with its kit icon, and the small line under the
// guest one. The sign-up form is in the card but hidden: no field shows, nor
// its line on what the account reaches. In password mode, where no guest
// account can be made, there is no Sign up: Log in and Continue as guest.
//
// RED at the base (three stacked cards, the sign-up form open on the page).
func TestTheJoinPageIsOneCardOfThreeChoices(t *testing.T) {
	f := newShareFix(t)
	gt := f.gotrueTwin()
	l := f.fullLink(t)
	if pw := f.anon("GET", sessionshare.Path(l.Token)); pw.Code != http.StatusOK {
		t.Errorf("password mode: the join page: %d", pw.Code)
	} else {
		doc := joinDoc(t, pw)
		shown := jcAll(doc, func(n *html.Node) bool { return (n.Data == "a" || n.Data == "button") && jcShown(n) })
		if got, want := jcIDs(shown), []string{"shared-login|Log in", "shared-watch|Continue as guest"}; !jcSame(got, want) {
			t.Errorf("password mode: the controls shown: %q; want exactly %q", got, want)
		}
		for _, gone := range []string{"shared-signup", "shared-join-form"} {
			if jcByID(doc, gone) != nil {
				t.Errorf("password mode: the page carries #%s", gone)
			}
		}
	}
	rec := anonOn(gt, "GET", sessionshare.Path(l.Token), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("the join page: %d", rec.Code)
	}
	doc := joinDoc(t, rec)
	main := jcAll(doc, func(n *html.Node) bool { return n.Data == "main" })
	if len(main) != 1 {
		t.Fatalf("%d <main>", len(main))
	}
	var kids []string
	for c := main[0].FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && c.Data != "script" {
			id, _ := jcAttr(c, "id")
			kids = append(kids, c.Data+"#"+id)
		}
	}
	if !jcSame(kids, []string{"div#shared-join"}) {
		t.Errorf("the page holds %q; want one card, div#shared-join", kids)
	}
	card := jcByID(doc, "shared-join")
	if cards := jcAll(card, func(n *html.Node) bool {
		c, _ := jcAttr(n, "class")
		return n != card && strings.Contains(" "+c+" ", " rounded-2xl ")
	}); len(cards) != 0 {
		t.Errorf("a card inside the card: %d", len(cards))
	}
	if h := jcAll(card, func(n *html.Node) bool { return n.Data == "h1" }); len(h) != 1 || jcText(h[0]) != SharedJoinHeading {
		t.Errorf("the card's heading: %d h1; want one, %q", len(h), SharedJoinHeading)
	}
	choices := jcByID(doc, "shared-join-choices")
	if choices == nil || !jcShown(choices) {
		t.Fatal("the choices are not shown")
	}
	shown := jcAll(card, func(n *html.Node) bool { return (n.Data == "a" || n.Data == "button") && jcShown(n) })
	want := []string{"shared-signup|Sign up", "shared-login|Log in", "shared-watch|Continue as guest"}
	if got := jcIDs(shown); !jcSame(got, want) {
		t.Errorf("the controls shown: %q; want exactly %q", got, want)
	}
	for id, icon := range map[string]string{"shared-signup": "person-plus", "shared-login": "log-in", "shared-watch": "eye"} {
		if n := jcByID(doc, id); n == nil || !jcHasIcon(t, n, icon) {
			t.Errorf("#%s draws no %s icon", id, icon)
		}
	}
	if line := jcByID(doc, "shared-watch-words"); line == nil || jcText(line) != "Watch only: you can't type or answer." || !jcShown(line) {
		t.Errorf("the line under Continue as guest is not %q", "Watch only: you can't type or answer.")
	}
	if strings.Contains(rec.Body.String(), "Just want to watch?") {
		t.Error("the page still carries the long watching paragraph")
	}
	fields := jcAll(doc, func(n *html.Node) bool {
		typ, _ := jcAttr(n, "type")
		return n.Data == "input" && typ != "hidden"
	})
	if len(fields) != 4 {
		t.Errorf("%d sign-up fields in the page; want the form's 4, hidden", len(fields))
	}
	for _, in := range fields {
		if jcShown(in) {
			id, _ := jcAttr(in, "id")
			t.Errorf("#%s shows before Sign up is chosen", id)
		}
	}
	if form := jcByID(doc, "shared-join-form"); form == nil || jcShown(form) {
		t.Error("the sign-up form is not in the card, hidden")
	}
	if words := jcByID(doc, "shared-join-account-words"); words == nil || jcShown(words) {
		t.Error("the line on what the account reaches is not in the hidden form")
	}
	if href, _ := jcAttr(jcByID(doc, "shared-signup"), "href"); href != sessionshare.Path(l.Token)+"?signup=1" {
		t.Errorf("Sign up's link: %q; want the page's no-JavaScript sign-up route", href)
	}
}

// TestTheJoinPagesSignUpRouteOpensTheForm: GET /w/<token>?signup=1 — Sign up
// without JavaScript — draws the same card with the choices hidden and the
// sign-up form shown, and a Back link to the choices.
//
// RED at the base (no sign-up state, no Back).
func TestTheJoinPagesSignUpRouteOpensTheForm(t *testing.T) {
	f := newShareFix(t)
	gt := f.gotrueTwin()
	l := f.fullLink(t)
	rec := anonOn(gt, "GET", sessionshare.Path(l.Token)+"?signup=1", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("the sign-up route: %d", rec.Code)
	}
	doc := joinDoc(t, rec)
	if c := jcByID(doc, "shared-join-choices"); c == nil || jcShown(c) {
		t.Error("the choices show beside the open form")
	}
	form := jcByID(doc, "shared-join-form")
	if form == nil || !jcShown(form) {
		t.Fatal("the sign-up form is not shown")
	}
	if a, _ := jcAttr(form, "action"); a != sharedPath+"/join" {
		t.Errorf("the form posts to %q; want %s/join", a, sharedPath)
	}
	if words := jcByID(form, "shared-join-account-words"); words == nil || !jcShown(words) || jcText(words) != SharedJoinAccountWords {
		t.Errorf("the open form does not say what the account reaches (%q)", SharedJoinAccountWords)
	}
	for _, id := range []string{"join-name", "join-email", "join-password", "join-password2"} {
		if n := jcByID(form, id); n == nil || !jcShown(n) {
			t.Errorf("#%s is not shown in the open form", id)
		}
	}
	back := jcByID(form, "shared-join-back")
	if back == nil || jcText(back) != "Back" || !jcShown(back) {
		t.Fatal("the open form has no Back")
	}
	if href, _ := jcAttr(back, "href"); href != sessionshare.Path(l.Token) {
		t.Errorf("Back goes to %q; want the join page %q", href, sessionshare.Path(l.Token))
	}
	shown := jcAll(doc, func(n *html.Node) bool { return (n.Data == "a" || n.Data == "button") && jcShown(n) })
	if got, want := jcIDs(shown), []string{"|Sign up", "shared-join-back|Back"}; !jcSame(got, want) {
		t.Errorf("the controls shown with the form open: %q; want %q", got, want)
	}
}

// TestAFailedSignUpComesBackWithTheFormOpen: a sign-up refused for its
// input (two different passwords, gotrue mode) is answered with the join card
// with the form already open, the refusal shown in it, and the name and email
// typed kept.
//
// RED at the base (no form state: the page had no #shared-join-form).
func TestAFailedSignUpComesBackWithTheFormOpen(t *testing.T) {
	f := newShareFix(t)
	h := f.gotrueTwin()
	l := f.fullLink(t)
	rec := anonOn(h, "POST", sharedPath+"/join", url.Values{
		"token": {l.Token}, "display_name": {"Example Joiner"}, "email": {"joiner@example.com"},
		"password": {"a-long-enough-password-1"}, "password2": {"a-different-password-22"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("a sign-up with two different passwords: %d; want 400\n%s", rec.Code, truncate(rec.Body.String(), 400))
	}
	doc := joinDoc(t, rec)
	form := jcByID(doc, "shared-join-form")
	if form == nil || !jcShown(form) {
		t.Fatal("the form is not open after a failed sign-up")
	}
	if c := jcByID(doc, "shared-join-choices"); c == nil || jcShown(c) {
		t.Error("the choices show beside the reopened form")
	}
	alerts := jcAll(form, func(n *html.Node) bool { r, _ := jcAttr(n, "role"); return r == "alert" })
	if len(alerts) != 1 || jcText(alerts[0]) != "The two passwords are different." {
		t.Errorf("the refusal in the form: %d alerts; want one saying %q", len(alerts), "The two passwords are different.")
	}
	for id, want := range map[string]string{"join-name": "Example Joiner", "join-email": "joiner@example.com", "join-password": "", "join-password2": ""} {
		n := jcByID(form, id)
		if n == nil {
			t.Errorf("no #%s", id)
			continue
		}
		if v, _ := jcAttr(n, "value"); v != want {
			t.Errorf("#%s's value: %q; want %q", id, v, want)
		}
	}
	if back := jcByID(form, "shared-join-back"); back == nil {
		t.Error("the reopened form has no Back")
	}
}

// TestASignedInVisitorContinuesAsThemselves: a browser signed in (GoTrue
// mode: full-access links are GoTrue-only) sees Continue as <their name> (a
// POST to /shared/redeem with the link) and Continue as guest, and no Log in,
// no Sign up and no sign-up form. The Continue posts redeem the link to them.
// The name is text: one with markup in it (<b>&") is its literal words in
// the button, and draws no element.
//
// RED at the base ("Continue with my account" beside a sign-up form). RED
// with the name not escaped.
func TestASignedInVisitorContinuesAsThemselves(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	gt := f.gotrueTwin()
	const marked = `Example <b>&" Name`
	if _, err := w.pool.Exec(w.sys, `UPDATE users SET display_name = $2 WHERE id = $1`, w.b.uid, marked); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = w.pool.Exec(w.sys, `UPDATE users SET display_name = $2 WHERE id = $1`, w.b.uid, "b"+w.suffix)
	})
	w.gtSrv.gt.forgetUser(w.b.uid)
	for _, c := range []struct {
		mode string
		h    http.Handler
		cred cred
	}{
		{"gotrue", gt, cred{gotrueUser: w.b.uid}},
	} {
		l := f.fullLink(t)
		rec := w.do(c.h, "GET", sessionshare.Path(l.Token), "", c.cred)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: the join page signed in: %d", c.mode, rec.Code)
		}
		doc := joinDoc(t, rec)
		shown := jcAll(doc, func(n *html.Node) bool { return (n.Data == "a" || n.Data == "button") && jcShown(n) })
		want := []string{"shared-continue|Continue as " + marked, "shared-watch|Continue as guest"}
		if got := jcIDs(shown); !jcSame(got, want) {
			t.Errorf("%s: the controls shown signed in: %q; want exactly %q", c.mode, got, want)
		}
		if btn := jcByID(doc, "shared-continue"); btn != nil {
			var texts []string
			for _, span := range jcAll(btn, func(n *html.Node) bool { return n.Data == "span" }) {
				for ch := span.FirstChild; ch != nil; ch = ch.NextSibling {
					if ch.Type == html.TextNode {
						texts = append(texts, ch.Data)
					}
				}
			}
			if !jcSame(texts, []string{"Continue as " + marked}) {
				t.Errorf("%s: the button's text nodes: %q; want the one literal %q", c.mode, texts, "Continue as "+marked)
			}
			if b := jcAll(btn, func(n *html.Node) bool { return n.Data == "b" }); len(b) != 0 {
				t.Errorf("%s: the name drew %d <b> elements", c.mode, len(b))
			}
		}
		for _, gone := range []string{"shared-signup", "shared-login", "shared-join-form"} {
			if jcByID(doc, gone) != nil {
				t.Errorf("%s: a signed-in visitor's page carries #%s", c.mode, gone)
			}
		}
		btn := jcByID(doc, "shared-continue")
		if btn == nil {
			continue
		}
		form := btn.Parent
		if a, _ := jcAttr(form, "action"); form.Data != "form" || a != sharedPath+"/redeem" {
			t.Errorf("%s: Continue is in <%s action=%q>; want a form posting to %s/redeem", c.mode, form.Data, a, sharedPath)
		}
		if tok := jcAll(form, func(n *html.Node) bool { v, _ := jcAttr(n, "name"); return v == "token" }); len(tok) != 1 {
			t.Errorf("%s: Continue's form carries %d token fields", c.mode, len(tok))
		} else if v, _ := jcAttr(tok[0], "value"); v != l.Token {
			t.Errorf("%s: Continue's form carries another token", c.mode)
		}
		// Pressing it redeems the link to them, as before.
		red := w.do(c.h, "POST", sharedPath+"/redeem", url.Values{"token": {l.Token}}.Encode(), c.cred)
		if red.Code != http.StatusSeeOther || !strings.HasPrefix(red.Header().Get("Location"), sharedPath+"/") {
			t.Errorf("%s: Continue: %d → %q; want 303 to the shared session", c.mode, red.Code, red.Header().Get("Location"))
		}
		if g, err := f.store.ByToken(t.Context(), l.Token); err != nil || g.RedeemedBy != w.b.uid {
			t.Errorf("%s: after Continue the link is bound to %d (%v); want %d", c.mode, g.RedeemedBy, err, w.b.uid)
		}
	}
}

// TestTheJoinPagesLogInComesBackToTheLink: Log in links to the sign-in page
// with a next of exactly this join page, which safeReturnTo keeps; the
// sign-in page carries it in its form, and a browser signed in there is sent
// back to the join page — in gotrue mode and in password mode.
//
// RED at the base (no Log in: "sign in first, then come back by hand").
//
// INVARIANT GUARD, not regression coverage: the join page and the sign-in
// page send a Referer to muster alone (Referrer-Policy: same-origin), so the
// token in either URL never leaves for another site. True at the base too.
func TestTheJoinPagesLogInComesBackToTheLink(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	gt := f.gotrueTwin()
	l := f.fullLink(t)
	page := sessionshare.Path(l.Token)
	rec := f.anon("GET", page)
	login := jcByID(joinDoc(t, rec), "shared-login")
	if login == nil {
		t.Fatal("the join page has no Log in")
	}
	if rp := rec.Header().Get("Referrer-Policy"); rp != "same-origin" {
		t.Errorf("the join page's Referrer-Policy: %q; want same-origin", rp)
	}
	href, _ := jcAttr(login, "href")
	u, err := url.Parse(href)
	if err != nil || u.Path != loginPath || u.Host != "" || u.Scheme != "" {
		t.Fatalf("Log in's href %q is not this server's sign-in page", href)
	}
	next := u.Query().Get("next")
	if next != page {
		t.Errorf("Log in's next: %q; want the join page %q", next, page)
	}
	if safeReturnTo(next) != next {
		t.Errorf("safeReturnTo(%q) = %q; it must keep the join page", next, safeReturnTo(next))
	}
	// Signed out: the sign-in page keeps next in its form, both modes.
	for _, c := range []struct {
		mode string
		h    http.Handler
	}{{"gotrue", gt}, {"password", w.h}} {
		lp := anonOn(c.h, "GET", href, nil)
		if lp.Code != http.StatusOK {
			t.Errorf("%s: the sign-in page: %d", c.mode, lp.Code)
			continue
		}
		if rp := lp.Header().Get("Referrer-Policy"); rp != "same-origin" {
			t.Errorf("%s: the sign-in page's Referrer-Policy: %q; want same-origin", c.mode, rp)
		}
		nexts := jcAll(joinDoc(t, lp), func(n *html.Node) bool { v, _ := jcAttr(n, "name"); return n.Data == "input" && v == "next" })
		if len(nexts) != 1 {
			t.Errorf("%s: the sign-in form carries %d next fields", c.mode, len(nexts))
		} else if v, _ := jcAttr(nexts[0], "value"); v != page {
			t.Errorf("%s: the sign-in form's next: %q; want %q", c.mode, v, page)
		}
	}
	// Signed in: the sign-in page sends the browser back to the join page.
	for _, c := range []struct {
		mode string
		h    http.Handler
		cred cred
	}{{"gotrue", gt, cred{gotrueUser: w.b.uid}}, {"password", w.h, cred{sessionUser: w.b.uid}}} {
		back := w.do(c.h, "GET", href, "", c.cred)
		if back.Code != http.StatusSeeOther || back.Header().Get("Location") != page {
			t.Errorf("%s: signed in at %s: %d → %q; want 303 to %q", c.mode, href, back.Code, back.Header().Get("Location"), page)
		}
	}
}

// TestTheJoinPageReadsOnlyAWorkingGoTrueSession: the join page's Continue as
// <name> is drawn for a GoTrue session that works, and for nothing else. No
// cookie, a disabled account and a revoked session each get Sign up and Log
// in, and no Continue. An expired access token with a good refresh token is
// refreshed: the new pair is set on the answer, and the page continues as
// them.
//
// RED with sharedJoinVisitorOf's error branch answering SignedIn.
func TestTheJoinPageReadsOnlyAWorkingGoTrueSession(t *testing.T) {
	f := newShareFix(t)
	w := f.w
	gt := f.gotrueTwin()
	page := func(cookie string) *httptest.ResponseRecorder {
		l := f.fullLink(t)
		r := httptest.NewRequest("GET", sessionshare.Path(l.Token), nil)
		r.Host = "muster.test"
		if cookie != "" {
			r.Header.Set("Cookie", cookie)
		}
		rec := httptest.NewRecorder()
		gt.ServeHTTP(rec, r)
		return rec
	}
	pair := func(at, rt string) string { return accessCookieName + "=" + at + "; " + refreshCookieName + "=" + rt }
	signedOut := []string{"shared-signup|Sign up", "shared-login|Log in", "shared-watch|Continue as guest"}
	shown := func(rec *httptest.ResponseRecorder) []string {
		return jcIDs(jcAll(joinDoc(t, rec), func(n *html.Node) bool { return (n.Data == "a" || n.Data == "button") && jcShown(n) }))
	}

	for _, c := range []struct {
		name   string
		cookie func(t *testing.T) string
	}{
		{"no cookie", func(*testing.T) string { return "" }},
		{"a disabled account", func(t *testing.T) string {
			at, rt, _ := w.gtFake.Mint(w.bSub)
			if _, err := w.pool.Exec(w.sys, `UPDATE users SET disabled_at = now() WHERE id = $1`, w.b.uid); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_, _ = w.pool.Exec(w.sys, `UPDATE users SET disabled_at = NULL WHERE id = $1`, w.b.uid)
				w.gtSrv.gt.forgetUser(w.b.uid)
			})
			w.gtSrv.gt.forgetUser(w.b.uid)
			return pair(at, rt)
		}},
		{"a revoked session", func(t *testing.T) string {
			at, rt, _ := w.gtFake.Mint(w.bSub)
			c, err := w.gtFake.Verifier().Verify(at)
			if err != nil {
				t.Fatal(err)
			}
			w.gtSrv.gt.revoke(w.b.uid, c, gotrue.ScopeLocal)
			return pair(at, rt)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := page(c.cookie(t))
			if rec.Code != http.StatusOK {
				t.Fatalf("the join page: %d", rec.Code)
			}
			if got := shown(rec); !jcSame(got, signedOut) {
				t.Errorf("the controls shown: %q; want the signed-out %q", got, signedOut)
			}
			if strings.Contains(rec.Body.String(), `id="shared-continue"`) {
				t.Error("the page offers to continue as someone")
			}
		})
	}

	// CONTROL, and the refresh: a working session's access token, expired.
	t.Run("an expired access token with a good refresh token", func(t *testing.T) {
		at, rt, _ := w.gtFake.Mint(w.bSub)
		w.gtFake.Advance(20 * time.Minute)
		if _, err := w.gtFake.Verifier().Verify(at); !errors.Is(err, gotrue.ErrExpired) {
			t.Fatalf("the access token is not expired: %v", err)
		}
		rec := page(pair(at, rt))
		if rec.Code != http.StatusOK {
			t.Fatalf("the join page: %d", rec.Code)
		}
		want := []string{"shared-continue|Continue as b" + w.suffix, "shared-watch|Continue as guest"}
		if got := shown(rec); !jcSame(got, want) {
			t.Errorf("the controls shown: %q; want %q", got, want)
		}
		set := map[string]string{}
		for _, ck := range rec.Result().Cookies() {
			set[ck.Name] = ck.Value
		}
		for name, old := range map[string]string{accessCookieName: at, refreshCookieName: rt} {
			if v, ok := set[name]; !ok || v == "" || v == old {
				t.Errorf("the refreshed %s: set %v, %q; want a new value", name, ok, v)
			}
		}
		if _, err := w.gtFake.Verifier().Verify(set[accessCookieName]); err != nil {
			t.Errorf("the refreshed access token does not verify: %v", err)
		}
	})
}
