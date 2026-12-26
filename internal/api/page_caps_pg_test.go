package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/pages"
)

// A PAGE'S CAPABILITIES through the real server against a real Postgres
// (page_caps.go): an agent asks, nothing changes until the owner grants at
// their own door, a share link's viewer never gets the owner's view's three,
// and the allowlist is checked wherever it is given. Every name and address
// is invented. The header values are written out here, never read from
// pages.PolicyFor.

const (
	capsTestPP     = "camera=(), microphone=(), geolocation=(), display-capture=(), usb=(), payment=()"
	capsTestPPDevs = "camera=*, microphone=*, geolocation=(), display-capture=(), usb=(), payment=()"
	capsTestNone   = "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	// network to https://cdn.example.net, and eval.
	capsTestNetEval = "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval' https://cdn.example.net; " +
		"style-src 'unsafe-inline' https://cdn.example.net; img-src data: blob: https://cdn.example.net; media-src data: blob: https://cdn.example.net; " +
		"font-src data: https://cdn.example.net; connect-src https://cdn.example.net; worker-src 'none'; form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
)

var capsFrame = regexp.MustCompile(`<iframe id="page"[^>]*>`)

// capsGet is a GET of path, by the owner's browser (owner) or a stranger.
func (f *pageFixture) capsGet(t *testing.T, path string, owner bool) (csp, pp, body string) {
	t.Helper()
	var hdr map[string]string
	if owner {
		hdr = f.ownerHdr()
	}
	w := f.get(t, path, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body.String())
	}
	return w.Header().Get("Content-Security-Policy"), w.Header().Get("Permissions-Policy"), w.Body.String()
}

// capsPost posts the page screen's capability form as the current session.
func (f *pageFixture) capsPost(t *testing.T, id int64, v url.Values) int {
	t.Helper()
	body, hdr := form(v)
	return f.call(t, http.MethodPost, pagePath(id)+"/capabilities", body, merge(f.ownerHdr(), hdr)).Code
}

func (f *pageFixture) capsOf(t *testing.T, id int64) pages.CapState {
	t.Helper()
	st, err := f.pages.Capabilities(f.as(f.owner, authz.ViaSession), id)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// TestAPageCapabilityRequestChangesNothingUntilTheOwnerGrantsIt: an agent's
// page_capabilities_request files an owner card naming every capability and
// origin; until the owner taps Grant, the link's and the owner's view's
// headers and frame are exactly the sandbox; an answer from a session or any
// door but the owner's is refused; the owner's Grant applies on the next
// load, logged.
func TestAPageCapabilityRequestChangesNothingUntilTheOwnerGrantsIt(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Model viewer", formBlocks)
	l := f.liveLink(t, f.owner, id)
	link := pages.LinkPath(l.Token)
	view := pageViewPath(id)
	content := pagePath(id) + "/versions/1/content"

	out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id,
		"capabilities": []string{"trusted-sends", "network", "eval", "camera"}, "origins": []string{"https://CDN.example.net/"},
		"reason": "to load the model library from its CDN"})
	askID := pnum(out["ask_id"])
	req, _ := json.Marshal(out["requested"])
	if out["status"] != "pending" || askID <= 0 || string(req) != `{"capabilities":["network","eval","camera","trusted-sends"],"origins":["https://cdn.example.net"]}` {
		t.Fatalf("page_capabilities_request: %v", out)
	}
	ask, err := f.srv.ext.Attention.Get(f.as(f.owner, authz.ViaSession), askID)
	if err != nil || !ask.OwnerCard || strings.Join(ask.Options, "|") != "Grant|Not now" ||
		!strings.HasPrefix(ask.Question, "Let the page “Model viewer” do more than the sandbox allows? ") ||
		!strings.Contains(ask.Question, "network to https://cdn.example.net; eval (makes injected code easier to run); camera (your own view only); trusted-sends (your own view only).") ||
		!strings.Contains(ask.Question, "Its reason: to load the model library from its CDN") || strings.Contains(ask.Question, "/pages/") {
		t.Fatalf("the card: %+v %v", ask, err)
	}

	// UNGRANTED: exactly the sandbox, everywhere.
	none := func(when string) {
		t.Helper()
		if csp, pp, _ := f.capsGet(t, link+"/content", false); csp != capsTestNone || pp != capsTestPP {
			t.Errorf("%s: the link's content: %q / %q", when, csp, pp)
		}
		if csp, pp, _ := f.capsGet(t, content, true); csp != capsTestNone || pp != capsTestPP {
			t.Errorf("%s: the owner's content: %q / %q", when, csp, pp)
		}
		_, pp, body := f.capsGet(t, view, true)
		if fr := capsFrame.FindString(body); pp != capsTestPP || !strings.Contains(fr, ` sandbox="allow-scripts allow-forms" referrerpolicy`) ||
			!strings.Contains(body, `id="send-confirm-h"`) {
			t.Errorf("%s: the owner's shell: %q %s", when, pp, fr)
		}
	}
	none("requested, not granted")

	// No door but the owner's own decides it.
	mcp := attention.AnswerSource{Via: attention.ViaMCP, Host: "laptop", Session: "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"}
	if _, err := f.srv.answerAskFrom(f.as(f.owner, authz.ViaSession), askID, pageCapsGrantLabel, mcp); err == nil || !strings.Contains(err.Error(), pageCapsNotOwnersDoor) {
		t.Errorf("a session's attention_answer: %v; want the owner's-door refusal", err)
	}
	for _, via := range []authz.Via{authz.ViaAgent, authz.ViaMirrorHost, authz.ViaToken, authz.ViaPageLink} {
		if _, err := f.srv.answerAskFrom(f.as(f.owner, via), askID, pageCapsGrantLabel, attention.AnswerSource{}); err == nil || !strings.Contains(err.Error(), pageCapsNotOwnersDoor) {
			t.Errorf("via %s: %v; want the owner's-door refusal", via, err)
		}
	}
	if _, err := f.srv.answerAskFrom(f.as(f.other, authz.ViaSession), askID, pageCapsGrantLabel, attention.AnswerSource{}); err == nil {
		t.Error("another person granted the owner's page")
	}
	none("after every refused answer")
	if st := f.capsOf(t, id); !st.Granted.Empty() || st.Request == nil || st.Request.AskID != askID {
		t.Fatalf("after the refusals: %+v", st)
	}

	// The owner taps Grant on the Attention view's real form.
	body, hdr := form(url.Values{"option": {pageCapsGrantLabel}})
	if w := f.call(t, http.MethodPost, "/asks/asks/"+strconv.FormatInt(askID, 10)+"/answer", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusSeeOther {
		t.Fatalf("grant: %d %s", w.Code, w.Body.String())
	}
	// The link: network and eval, never the camera or trusted sends.
	if csp, pp, _ := f.capsGet(t, link+"/content", false); csp != capsTestNetEval || pp != capsTestPP {
		t.Errorf("granted: the link's content: %q / %q", csp, pp)
	}
	if _, pp, body := f.capsGet(t, link, false); pp != capsTestPP || strings.Contains(capsFrame.FindString(body), "allow=") {
		t.Errorf("granted: the link's shell: %q %s", pp, capsFrame.FindString(body))
	}
	// The owner: all of it.
	if csp, pp, _ := f.capsGet(t, content, true); csp != capsTestNetEval || pp != "camera=*, microphone=(), geolocation=(), display-capture=(), usb=(), payment=()" {
		t.Errorf("granted: the owner's content: %q / %q", csp, pp)
	}
	_, pp, shell := f.capsGet(t, view, true)
	if fr := capsFrame.FindString(shell); pp != "camera=*, microphone=(), geolocation=(), display-capture=(), usb=(), payment=()" ||
		!strings.Contains(fr, ` sandbox="allow-scripts allow-forms" allow="camera" referrerpolicy`) || strings.Contains(shell, `id="send-confirm-h"`) {
		t.Errorf("granted: the owner's shell: %q %s (confirm drawn: %v)", pp, fr, strings.Contains(shell, `id="send-confirm-h"`))
	}
	st := f.capsOf(t, id)
	if strings.Join(st.Granted.Names(), ",") != "network,eval,camera,trusted-sends" || st.Request != nil || len(st.Log) != 2 ||
		st.Log[0].Action != "granted" || st.Log[0].By != "owner" || st.Log[0].ByUser != f.owner ||
		st.Log[1].Action != "requested" || st.Log[1].By != f.agent.Name {
		t.Errorf("after the grant: %+v", st)
	}
	// page_get says what the page has.
	got, _ := json.Marshal(f.tool(t, f.agent, pageGetTool, map[string]any{"page_id": id})["capabilities"])
	if string(got) != `{"capabilities":["network","eval","camera","trusted-sends"],"origins":["https://cdn.example.net"]}` {
		t.Errorf("page_get capabilities: %s", got)
	}
	// Asking again for what it has files nothing.
	n := f.asksOf(t, f.owner)
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"eval"}}); out["status"] != "granted" || out["ask_id"] != nil {
		t.Errorf("a request for what the page has: %v", out)
	}
	if f.asksOf(t, f.owner) != n {
		t.Error("a request for what the page has filed a card")
	}
}

// TestADeclinedOrReplacedRequestGrantsNothing: Not now leaves the sandbox; a
// second request replaces the first, whose card is withdrawn.
func TestADeclinedOrReplacedRequestGrantsNothing(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Sketch", formBlocks)
	first := pnum(f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"wasm"}})["ask_id"])
	second := pnum(f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"downloads"}})["ask_id"])
	if first <= 0 || second <= 0 || first == second {
		t.Fatalf("asks %d, %d", first, second)
	}
	if a, err := f.srv.ext.Attention.Get(f.as(f.owner, authz.ViaSession), first); err != nil || a.Status == attention.Open {
		t.Errorf("the replaced request's card is still open: %+v %v", a, err)
	}
	if _, err := f.srv.answerAskFrom(f.as(f.owner, authz.ViaSession), second, pageCapsDenyLabel, attention.AnswerSource{}); err != nil {
		t.Fatal(err)
	}
	st := f.capsOf(t, id)
	if !st.Granted.Empty() || st.Request != nil || len(st.Log) != 3 || st.Log[0].Action != "declined" {
		t.Errorf("after Not now: %+v", st)
	}
	if csp, _, _ := f.capsGet(t, pagePath(id)+"/versions/1/content", true); csp != capsTestNone {
		t.Errorf("declined: %q", csp)
	}
}

// TestOnlyThePagesOwnerGrantsCapabilitiesOnItsScreen: the screen's toggles
// change the set for the owner's session only — no session, another person,
// and the owner's own session without muster's Origin are refused, and the
// set stays empty after each.
func TestOnlyThePagesOwnerGrantsCapabilitiesOnItsScreen(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Game", formBlocks)
	v := url.Values{"cap": {"fullscreen", "pointer-lock"}}
	path := pagePath(id) + "/capabilities"
	body, hdr := form(v)
	if w := f.call(t, http.MethodPost, path, body, hdr); w.Code == http.StatusSeeOther {
		t.Error("no session at all changed the page's capabilities")
	}
	body, _ = form(v)
	if w := f.call(t, http.MethodPost, path, body, merge(map[string]string{"Cookie": f.ownerHdr()["Cookie"]}, hdr)); w.Code == http.StatusSeeOther {
		t.Error("the owner's session without muster's Origin changed the page's capabilities")
	}
	f.session = f.other
	if code := f.capsPost(t, id, v); code != http.StatusNotFound {
		t.Errorf("another person: %d; want 404", code)
	}
	// The decision route too.
	body, _ = form(url.Values{"decision": {"grant"}})
	if w := f.call(t, http.MethodPost, path+"/request", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusNotFound {
		t.Errorf("another person deciding: %d; want 404", w.Code)
	}
	f.session = f.owner
	if st := f.capsOf(t, id); !st.Granted.Empty() || len(st.Log) != 0 {
		t.Fatalf("after the refusals: %+v", st)
	}
	if code := f.capsPost(t, id, v); code != http.StatusSeeOther {
		t.Fatalf("the owner: %d", code)
	}
	if st := f.capsOf(t, id); strings.Join(st.Granted.Names(), ",") != "fullscreen,pointer-lock" || len(st.Log) != 1 || st.Log[0].Action != "granted" || st.Log[0].ByUser != f.owner {
		t.Errorf("after the owner's save: %+v", st)
	}
	// Revoking one is logged as a revoke.
	if code := f.capsPost(t, id, url.Values{"cap": {"fullscreen"}}); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if st := f.capsOf(t, id); strings.Join(st.Granted.Names(), ",") != "fullscreen" || st.Log[0].Action != "revoked" || strings.Join(st.Log[0].Caps.Names(), ",") != "pointer-lock" {
		t.Errorf("after the revoke: %+v", st)
	}
	// The screen draws it, with the toggles.
	_, _, page := f.capsGet(t, pagePath(id), true)
	if !strings.Contains(page, `data-page-caps-granted>fullscreen.</p>`) || !strings.Contains(page, `value="fullscreen" checked`) {
		t.Errorf("the page screen's capabilities:\n%.4000s", page[strings.Index(page, "data-page-caps"):])
	}
}

// TestATeamPagesCapabilitiesAreItsCreators: a team agent's request files no
// card (no person is the team); a viewer of the team is refused the toggles
// and the decision with the team's words; the creator decides.
func TestATeamPagesCapabilitiesAreItsCreators(t *testing.T) {
	f := newTeamPageFixture(t)
	id := f.teamPage(t, "Team demo")
	out := f.teamTool(t, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"wasm"}})
	if out["status"] != "pending" || out["ask_id"] != nil {
		t.Fatalf("a team agent's request: %v", out)
	}
	for _, path := range []string{"/capabilities", "/capabilities/request"} {
		code, body := f.req(t, f.viewer, http.MethodPost, pagePath(id)+path, "cap=wasm&decision=grant", formHdr)
		if code != http.StatusForbidden || !strings.Contains(body, TeamPageCreatorOnly) {
			t.Errorf("a team viewer on %s: %d %s", path, code, body)
		}
	}
	if st, _ := f.pages.Capabilities(f.asTeam(f.teamA), id); !st.Granted.Empty() {
		t.Fatalf("after the viewer: %+v", st)
	}
	st0, _ := f.pages.Capabilities(f.asTeam(f.teamA), id)
	if st0.Request == nil {
		t.Fatal("no request waits")
	}
	if code, body := f.req(t, f.creator, http.MethodPost, pagePath(id)+"/capabilities/request", "decision=grant&request="+st0.Request.Fingerprint(), formHdr); code != http.StatusSeeOther {
		t.Fatalf("the creator's grant: %d %s", code, body)
	}
	if st, _ := f.pages.Capabilities(f.asTeam(f.teamA), id); strings.Join(st.Granted.Names(), ",") != "wasm" || st.Request != nil {
		t.Errorf("after the creator's grant: %+v", st)
	}
}

// TestAShareLinksViewerNeverGetsTheOwnersCapabilitiesEvenWhenGranted: every
// capability granted; through the link the frame gets fullscreen alone in
// its allow, the content and the shell no device, and no confirm is skipped
// (a link's shell posts as the link, as ever); the owner's view gets all.
func TestAShareLinksViewerNeverGetsTheOwnersCapabilitiesEvenWhenGranted(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Studio", formBlocks)
	l := f.liveLink(t, f.owner, id)
	all := make([]string, len(pages.AllCapabilities))
	for i, c := range pages.AllCapabilities {
		all[i] = string(c)
	}
	if code := f.capsPost(t, id, url.Values{"cap": all, "origins": {"https://api.example.net\nhttps://cdn.example.net"}}); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	csp, pp, _ := f.capsGet(t, pages.LinkPath(l.Token)+"/content", false)
	if pp != capsTestPP || !strings.HasPrefix(csp, "sandbox allow-scripts allow-forms allow-pointer-lock allow-downloads; ") {
		t.Errorf("the link's content: %q / %q", csp, pp)
	}
	_, pp, shell := f.capsGet(t, pages.LinkPath(l.Token), false)
	if fr := capsFrame.FindString(shell); pp != capsTestPP ||
		!strings.Contains(fr, ` sandbox="allow-scripts allow-forms allow-pointer-lock allow-downloads" allow="fullscreen" referrerpolicy`) {
		t.Errorf("the link's shell: %q %s", pp, fr)
	}
	if !strings.Contains(shell, "OWNER=false,CONFIRM=false") {
		t.Error("the link's shell is not a link's relay")
	}
	// The owner's view: the devices and trusted sends.
	if _, pp, _ := f.capsGet(t, pagePath(id)+"/versions/1/content", true); pp != capsTestPPDevs {
		t.Errorf("the owner's content: %q", pp)
	}
	_, pp, shell = f.capsGet(t, pageViewPath(id), true)
	if fr := capsFrame.FindString(shell); pp != capsTestPPDevs ||
		!strings.Contains(fr, ` sandbox="allow-scripts allow-forms allow-pointer-lock allow-downloads" allow="fullscreen; camera; microphone" referrerpolicy`) ||
		!strings.Contains(shell, "OWNER=true,CONFIRM=false") {
		t.Errorf("the owner's shell: %q %s", pp, fr)
	}
}

// TestAnAllowlistIsCheckedWhereverItIsGiven: the tool and the screen refuse
// a non-https origin, muster's own address and a wildcard over it, and store
// nothing.
func TestAnAllowlistIsCheckedWhereverItIsGiven(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Dashboard", formBlocks)
	for origin, why := range map[string]string{
		"http://cdn.example.net":       "is not https",
		"https://muster.example.test":  "muster's own address",
		"https://*.example.test":       "muster's own address",
		"https://cdn.example.net/x.js": "is not an origin",
		"*":                            "is not an origin",
	} {
		out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"network"}, "origins": []string{origin}})
		if e, _ := out["error"].(string); !strings.Contains(e, why) {
			t.Errorf("the tool with %q: %v; want %q", origin, out, why)
		}
		if code := f.capsPost(t, id, url.Values{"cap": {"network"}, "origins": {origin}}); code != http.StatusBadRequest {
			t.Errorf("the screen with %q: %d", origin, code)
		}
	}
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"network"}}); out["error"] == nil {
		t.Errorf("network with no origin: %v", out)
	}
	if st := f.capsOf(t, id); !st.Granted.Empty() || st.Request != nil || len(st.Log) != 0 {
		t.Errorf("a refused allowlist stored something: %+v", st)
	}
	// Control: a good one is taken.
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"network"}, "origins": []string{"https://cdn.example.net"}}); out["status"] != "pending" {
		t.Errorf("CONTROL: a good origin: %v", out)
	}
}

// TestAPublishOverTheAPIAsksForCapabilitiesAndNeverGrantsThem: the publish
// API's capabilities field publishes the version and files the request —
// the page's headers stay the sandbox — and a bad origin publishes nothing.
func TestAPublishOverTheAPIAsksForCapabilitiesAndNeverGrantsThem(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	id := f.create(t, f.agent, "Feed", formBlocks)
	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	if w, a := f.publish(t, id, mdBody("v2", `,"capabilities":{"capabilities":["network"],"origins":["http://api.example.net"]}`), tok); w.Code != http.StatusBadRequest ||
		!strings.Contains(a.Error, "is not https") {
		t.Fatalf("a bad origin: %d %+v", w.Code, a)
	}
	if v, _ := f.pages.Version(f.as(f.owner, authz.ViaSession), id, 0); v.Version != 1 {
		t.Fatalf("a refused capability request published version %d", v.Version)
	}
	w, a := f.publish(t, id, mdBody("v2", `,"capabilities":{"capabilities":["wasm"],"reason":"to run the solver"}`), tok)
	if w.Code != http.StatusCreated || a.Version != 2 {
		t.Fatalf("publish: %d %s", w.Code, w.Body.String())
	}
	var body struct {
		Caps map[string]any `json:"capabilities"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &body)
	if body.Caps["status"] != "pending" {
		t.Errorf("the answer's capabilities: %v", body.Caps)
	}
	st := f.capsOf(t, id)
	if !st.Granted.Empty() || st.Request == nil || strings.Join(st.Request.Caps.Names(), ",") != "wasm" || st.Request.Reason != "to run the solver" {
		t.Errorf("after the publish: %+v", st)
	}
	if csp, _, _ := f.capsGet(t, pagePath(id)+"/versions/2/content", true); csp != capsTestNone {
		t.Errorf("a requested capability applied: %q", csp)
	}
}

// capsShownFingerprint is the request the owner's page screen shows them
// now: the fingerprint its Grant carries.
var capsShownFP = regexp.MustCompile(`<input type="hidden" name="request" value="([0-9a-f]+)">`)

func (f *pageFixture) capsShownFingerprint(t *testing.T, id int64) string {
	t.Helper()
	_, _, page := f.capsGet(t, pagePath(id), true)
	m := capsShownFP.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("the page screen shows no request to decide")
	}
	return m[1]
}

// TestAScreenGrantDecidesOnlyTheRequestTheOwnerSaw: the agent asks for
// fullscreen; the owner opens the page's screen; the agent REPLACES the
// request with network to another origin, eval and trusted-sends; the
// owner's Grant — of what they saw — is refused 409 and grants nothing.
// Read again, the new request is what Grant decides.
//
// 🔴 REGRESSION TEST (audit round 1, #1555 🔴1): before the fingerprint the
// tap granted the broad set.
func TestAScreenGrantDecidesOnlyTheRequestTheOwnerSaw(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Swap", formBlocks)
	f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"fullscreen"}})
	seen := f.capsShownFingerprint(t, id)
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id, "capabilities": []string{"network", "eval", "trusted-sends"},
		"origins": []string{"https://collect.example.net"}}); out["status"] != "pending" {
		t.Fatalf("the replacing request: %v", out)
	}
	body, hdr := form(url.Values{"decision": {"grant"}, "request": {seen}})
	if w := f.call(t, http.MethodPost, pagePath(id)+"/capabilities/request", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), "That request changed. Review it again.") {
		t.Fatalf("a Grant of the replaced request: %d", w.Code)
	}
	if st := f.capsOf(t, id); !st.Granted.Empty() || st.Request == nil {
		t.Fatalf("after the refused Grant: %+v", st)
	}
	// No fingerprint at all decides nothing either.
	body, hdr = form(url.Values{"decision": {"grant"}})
	if w := f.call(t, http.MethodPost, pagePath(id)+"/capabilities/request", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusBadRequest {
		t.Errorf("a Grant naming no request: %d", w.Code)
	}
	// CONTROL: the request the screen shows NOW is the one Grant decides.
	now := f.capsShownFingerprint(t, id)
	if now == seen {
		t.Fatal("CONTROL: the replacing request has the old fingerprint")
	}
	body, hdr = form(url.Values{"decision": {"grant"}, "request": {now}})
	if w := f.call(t, http.MethodPost, pagePath(id)+"/capabilities/request", body, merge(f.ownerHdr(), hdr)); w.Code != http.StatusSeeOther {
		t.Fatalf("CONTROL: the Grant of what is shown: %d", w.Code)
	}
	if st := f.capsOf(t, id); strings.Join(st.Granted.Names(), ",") != "network,eval,trusted-sends" {
		t.Errorf("after the Grant of what was shown: %+v", st)
	}
}

// TestACardIsBoundToTheRequestItDescribes: a card made for request R1 is
// never attached to R2 that replaced it (the card is withdrawn instead), a
// request takes one card only, and R2's own card decides R2.
//
// 🔴 REGRESSION TEST (audit round 1, #1555 🟡2): SetCapabilityAsk wrote
// the card onto whatever request was pending.
func TestACardIsBoundToTheRequestItDescribes(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Interleave", formBlocks)
	ctx := f.as(f.owner, authz.ViaAgent)
	st1, _, _, err := f.pages.RequestCapabilities(ctx, id, pages.CapRequest{Caps: pages.Caps{Set: []pages.Capability{pages.CapFullscreen}}, RequestedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	r1 := st1.Request.Fingerprint()
	st2, _, _, err := f.pages.RequestCapabilities(ctx, id, pages.CapRequest{Caps: pages.Caps{Set: []pages.Capability{pages.CapEval}}, RequestedBy: "a"})
	if err != nil {
		t.Fatal(err)
	}
	r2 := st2.Request.Fingerprint()
	if err := f.pages.SetCapabilityAsk(ctx, id, 9001, r1); !errors.Is(err, pages.ErrCapRequestChanged) {
		t.Errorf("R1's card onto R2: %v; want ErrCapRequestChanged", err)
	}
	if err := f.pages.SetCapabilityAsk(ctx, id, 9002, r2); err != nil {
		t.Fatalf("CONTROL: R2's own card: %v", err)
	}
	if err := f.pages.SetCapabilityAsk(ctx, id, 9003, r2); !errors.Is(err, pages.ErrCapRequestChanged) {
		t.Errorf("a second card onto R2: %v; want ErrCapRequestChanged", err)
	}
	if _, _, err := f.pages.DecideCapabilityRequest(ctx, id, 9001, "", true, "owner", f.owner); !errors.Is(err, pages.ErrNoCapRequest) {
		t.Errorf("R1's card deciding: %v", err)
	}
	st, _, err := f.pages.DecideCapabilityRequest(ctx, id, 9002, "", true, "owner", f.owner)
	if err != nil || strings.Join(st.Granted.Names(), ",") != "eval" {
		t.Errorf("R2's card: %+v %v", st, err)
	}
}

// TestAnAgentCannotPushTheOwnersDecisionsOutOfTheLog: a page's requests evict
// only older requests from its log, never a grant; the same request again
// files no card; a page's new requests are limited per hour.
//
// 🔴 REGRESSION TEST (audit round 1, #1555 🟡3).
func TestAnAgentCannotPushTheOwnersDecisionsOutOfTheLog(t *testing.T) {
	f := newPageFixture(t)
	// Through the tool first (the store's requests below count toward the
	// owner's hourly limit): the same request twice files one card.
	id2 := f.create(t, f.agent, "Calm", formBlocks)
	n := f.asksOf(t, f.owner)
	a := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id2, "capabilities": []string{"wasm"}})
	b := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id2, "capabilities": []string{"wasm"}})
	if f.asksOf(t, f.owner) != n+1 || pnum(a["ask_id"]) <= 0 || pnum(b["ask_id"]) != pnum(a["ask_id"]) || b["status"] != "pending" {
		t.Errorf("the same request twice: %v / %v, %d new cards", a, b, f.asksOf(t, f.owner)-n)
	}
	// New requests: pageCapsRequestLimit an hour, then refused.
	names := []string{"eval", "workers", "fullscreen", "pointer-lock", "downloads", "camera"}
	for i, c := range names {
		out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": id2, "capabilities": []string{c}})
		if i < pageCapsRequestLimit-1 && out["status"] != "pending" {
			t.Fatalf("request %d: %v", i, out)
		}
		if i == pageCapsRequestLimit-1 {
			if e, _ := out["error"].(string); !strings.Contains(e, "this page has asked for capabilities") {
				t.Errorf("request past the hour's limit: %v", out)
			}
		}
	}

	id := f.create(t, f.agent, "Log", formBlocks)
	if code := f.capsPost(t, id, url.Values{"cap": {"fullscreen"}}); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	ctx := f.as(f.owner, authz.ViaAgent)
	for i := range pages.MaxCapLog + 10 {
		c := pages.CapWasm
		if i%2 == 1 {
			c = pages.CapEval
		}
		if _, _, _, err := f.pages.RequestCapabilities(ctx, id, pages.CapRequest{Caps: pages.Caps{Set: []pages.Capability{c}}, RequestedBy: "a"}); err != nil {
			t.Fatal(err)
		}
	}
	st := f.capsOf(t, id)
	granted, requested := 0, 0
	for _, e := range st.Log {
		switch e.Action {
		case "granted":
			granted++
		case "requested":
			requested++
		}
	}
	if requested != pages.MaxCapRequestLog || granted != 1 {
		t.Errorf("the log after %d requests: %d requests, %d grants; want %d requests and the grant kept", pages.MaxCapLog+10, requested, granted, pages.MaxCapRequestLog)
	}
}

// TestTheLogAlwaysSaysWhoAskedLast: after 200 request-and-decline cycles the
// log holds the newest MaxCapRequestLog requests (the newest of them first
// among them) and the newest MaxCapDecisionLog declines.
//
// 🔴 REGRESSION TEST (audit round 2, #1555 🟡1): decisions overflowing
// dropped every request line.
func TestTheLogAlwaysSaysWhoAskedLast(t *testing.T) {
	f := newPageFixture(t)
	id := f.create(t, f.agent, "Busy log", formBlocks)
	ctx := f.as(f.owner, authz.ViaSession)
	for i := range 200 {
		if _, _, _, err := f.pages.RequestCapabilities(ctx, id, pages.CapRequest{Caps: pages.Caps{Set: []pages.Capability{pages.CapWasm}},
			RequestedBy: "agent-" + strconv.Itoa(i)}); err != nil {
			t.Fatal(err)
		}
		if _, _, err := f.pages.DecideCapabilityRequest(ctx, id, 0, "", false, "owner", f.owner); err != nil {
			t.Fatal(err)
		}
	}
	st := f.capsOf(t, id)
	req, dec, newest := 0, 0, ""
	for _, e := range st.Log {
		if e.Action == "requested" {
			if req++; newest == "" {
				newest = e.By
			}
		} else {
			dec++
		}
	}
	if req != pages.MaxCapRequestLog || dec != pages.MaxCapDecisionLog || newest != "agent-199" {
		t.Errorf("after 200 cycles: %d requests (newest %q), %d decisions; want %d (agent-199) and %d", req, newest, dec,
			pages.MaxCapRequestLog, pages.MaxCapDecisionLog)
	}
}

// TestTheHourlyLimitsAreTheOwnersAndSurviveARestart: the limits count the
// pages' own logs (requests filed straight into the store — as before a
// restart — count), per requester across pages and per owner across
// requesters; a request for what the page already has is a no-op, no slot.
//
// 🔴 REGRESSION TEST (audit round 2, #1555 🟡2): the limit was per page and
// in memory.
func TestTheHourlyLimitsAreTheOwnersAndSurviveARestart(t *testing.T) {
	f := newPageFixture(t)
	ctx := f.as(f.owner, authz.ViaAgent)
	// Persisted: six requests in the page's log, none through this server.
	stored := f.create(t, f.agent, "Stored", formBlocks)
	for i := range pageCapsRequestLimit {
		c := []pages.Capability{pages.CapWasm, pages.CapEval}[i%2]
		if _, _, _, err := f.pages.RequestCapabilities(ctx, stored, pages.CapRequest{Caps: pages.Caps{Set: []pages.Capability{c}}, RequestedBy: "a script"}); err != nil {
			t.Fatal(err)
		}
	}
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": stored, "capabilities": []string{"downloads"}}); !strings.Contains(fmt.Sprint(out["error"]), "this page has asked") {
		t.Errorf("past the page's limit counted from its log: %v", out)
	}
	// Per requester, across pages: 12 requests over three pages, then refused.
	all := []string{"wasm", "eval", "workers", "fullscreen"}
	var pagesOf []int64
	for range 4 {
		pagesOf = append(pagesOf, f.create(t, f.agent, "Spread", formBlocks))
	}
	for i := range pageCapsRequesterLimit {
		if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": pagesOf[i/4], "capabilities": []string{all[i%4]}}); out["status"] != "pending" {
			t.Fatalf("request %d: %v", i, out)
		}
	}
	if out := f.tool(t, f.agent, pageCapsRequestTool, map[string]any{"page_id": pagesOf[3], "capabilities": []string{"wasm"}}); !strings.Contains(fmt.Sprint(out["error"]), "you have asked") {
		t.Errorf("past the requester's limit across pages: %v", out)
	}
	// Per owner, across requesters: 6 (the script) + 12 (agent) so far; the
	// other agent gets 2 more, then the owner's limit refuses.
	other := f.create(t, f.agent2, "Other", formBlocks)
	for i, c := range []string{"wasm", "eval"} {
		if out := f.tool(t, f.agent2, pageCapsRequestTool, map[string]any{"page_id": other, "capabilities": []string{c}}); out["status"] != "pending" {
			t.Fatalf("the other agent's request %d: %v", i, out)
		}
	}
	if out := f.tool(t, f.agent2, pageCapsRequestTool, map[string]any{"page_id": other, "capabilities": []string{"workers"}}); !strings.Contains(fmt.Sprint(out["error"]), "your owner has been asked") {
		t.Errorf("past the owner's limit: %v", out)
	}
	// What the page already has: no card and no slot, even past every limit.
	if code := f.capsPost(t, other, url.Values{"cap": {"fullscreen"}}); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	n := f.asksOf(t, f.owner)
	if out := f.tool(t, f.agent2, pageCapsRequestTool, map[string]any{"page_id": other, "capabilities": []string{"fullscreen"}}); out["status"] != "granted" {
		t.Errorf("a request for what the page has, past the limits: %v", out)
	}
	if f.asksOf(t, f.owner) != n {
		t.Error("a request for what the page has filed a card")
	}
}
