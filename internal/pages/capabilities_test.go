package pages

import (
	"errors"

	"golang.org/x/net/publicsuffix"
	"regexp"
	"strings"
	"testing"
)

// The values below are written out by hand, never derived from PolicyFor:
// each is the contract a browser reads.
const (
	capsPP   = "camera=(), microphone=(), geolocation=(), display-capture=(), usb=(), payment=()"
	capsTail = "form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	// capsNone is the CSP of a page granted nothing.
	capsNone = "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
		"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " + capsTail
	// The two allowlisted origins every network case uses: distinct from each
	// other and from any value the policy spells itself.
	capsO = "https://api.example.net https://cdn.example.org:8443"
)

var capsOrigins = []string{"https://api.example.net", "https://cdn.example.org:8443"}

// TestEachCapabilityIsExactlyItsPolicy pins, for EACH capability alone and in
// BOTH views, every value PolicyFor builds: the content's CSP and
// Permissions-Policy, the frame's sandbox and allow attributes, the shell's
// Permissions-Policy and the confirm. A capability that widened anything
// else, or an owner-only one that reached a share link's viewer, is red here.
func TestEachCapabilityIsExactlyItsPolicy(t *testing.T) {
	type want struct {
		csp, pp, sandbox, allow string
		trusted                 bool
	}
	none := want{csp: capsNone, pp: capsPP, sandbox: "allow-scripts allow-forms"}
	camPP := "camera=*, microphone=(), geolocation=(), display-capture=(), usb=(), payment=()"
	micPP := "camera=(), microphone=*, geolocation=(), display-capture=(), usb=(), payment=()"
	for _, tc := range []struct {
		cap         Capability
		owner, link want
	}{
		{CapNetwork,
			want{csp: "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' " + capsO + "; style-src 'unsafe-inline' " + capsO + "; " +
				"img-src data: blob: " + capsO + "; media-src data: blob: " + capsO + "; font-src data: " + capsO + "; connect-src " + capsO + "; worker-src 'none'; " + capsTail,
				pp: capsPP, sandbox: "allow-scripts allow-forms"}, want{}},
		{CapWasm, want{csp: "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' 'wasm-unsafe-eval'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " + capsTail, pp: capsPP, sandbox: "allow-scripts allow-forms"}, want{}},
		{CapEval, want{csp: "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' 'unsafe-eval'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " + capsTail, pp: capsPP, sandbox: "allow-scripts allow-forms"}, want{}},
		{CapWorkers, want{csp: "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; worker-src blob:; " + capsTail, pp: capsPP, sandbox: "allow-scripts allow-forms"}, want{}},
		{CapFullscreen, want{csp: capsNone, pp: capsPP, sandbox: "allow-scripts allow-forms", allow: "fullscreen"}, want{}},
		{CapPointerLock, want{csp: "sandbox allow-scripts allow-forms allow-pointer-lock; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " + capsTail, pp: capsPP, sandbox: "allow-scripts allow-forms allow-pointer-lock"}, want{}},
		{CapDownloads, want{csp: "sandbox allow-scripts allow-forms allow-downloads; default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
			"img-src data: blob:; media-src data: blob:; font-src data:; connect-src 'none'; " + capsTail, pp: capsPP, sandbox: "allow-scripts allow-forms allow-downloads"}, want{}},
		// The owner's view's alone: a link's viewer gets exactly none of it.
		{CapCamera, want{csp: capsNone, pp: camPP, sandbox: "allow-scripts allow-forms", allow: "camera"}, none},
		{CapMicrophone, want{csp: capsNone, pp: micPP, sandbox: "allow-scripts allow-forms", allow: "microphone"}, none},
		{CapTrustedSends, want{csp: capsNone, pp: capsPP, sandbox: "allow-scripts allow-forms", trusted: true}, none},
	} {
		x := Caps{Set: []Capability{tc.cap}}
		if tc.cap == CapNetwork {
			x.Origins = capsOrigins
		}
		link := tc.link
		if link == (want{}) {
			link = tc.owner // every capability but the three applies to both views alike
		}
		for _, v := range []struct {
			owner bool
			w     want
		}{{true, tc.owner}, {false, link}} {
			pol := PolicyFor(x, v.owner)
			got := want{csp: pol.CSP, pp: pol.Permissions, sandbox: pol.Sandbox, allow: pol.FrameAllow, trusted: pol.TrustedSends}
			if got != v.w {
				t.Errorf("%s, owner %v:\n got %+v\nwant %+v", tc.cap, v.owner, got, v.w)
			}
			if pol.ShellPermissions != v.w.pp {
				t.Errorf("%s, owner %v: the shell's Permissions-Policy = %q, want %q", tc.cap, v.owner, pol.ShellPermissions, v.w.pp)
			}
			if h := ContentHeadersFor(pol); h["Content-Security-Policy"] != v.w.csp || h["Permissions-Policy"] != v.w.pp {
				t.Errorf("%s, owner %v: the content headers are not the policy's: %v", tc.cap, v.owner, h)
			}
		}
	}
}

// TestNetworkWithWorkersAllowsTheOriginsForWorkers pins the one combination
// whose value is not a single capability's: workers beside network allows
// workers from the allowlisted origins too.
func TestNetworkWithWorkersAllowsTheOriginsForWorkers(t *testing.T) {
	got := PolicyFor(Caps{Set: []Capability{CapNetwork, CapWorkers}, Origins: capsOrigins}, false).CSP
	want := "sandbox allow-scripts allow-forms; default-src 'none'; script-src 'unsafe-inline' " + capsO + "; style-src 'unsafe-inline' " + capsO + "; " +
		"img-src data: blob: " + capsO + "; media-src data: blob: " + capsO + "; font-src data: " + capsO + "; connect-src " + capsO + "; worker-src blob: " + capsO + "; " + capsTail
	if got != want {
		t.Errorf("network+workers CSP:\n got %q\nwant %q", got, want)
	}
}

// TestAShareLinksViewerNeverGetsTheOwnersCapabilities: a page granted
// EVERYTHING, viewed through a share link, gets no camera, no microphone and
// no trusted sends — in the content's policy, the frame's allow and the
// shell's own policy — while the owner's view of the same set gets all three.
func TestAShareLinksViewerNeverGetsTheOwnersCapabilities(t *testing.T) {
	all := Caps{Set: AllCapabilities, Origins: capsOrigins}
	link, owner := PolicyFor(all, false), PolicyFor(all, true)
	if link.Permissions != capsPP || link.ShellPermissions != capsPP {
		t.Errorf("a link's viewer is granted a device: content %q, shell %q", link.Permissions, link.ShellPermissions)
	}
	if link.FrameAllow != "fullscreen" {
		t.Errorf("a link's frame allow = %q, want exactly fullscreen", link.FrameAllow)
	}
	if link.TrustedSends {
		t.Error("a link's viewer sends without the confirm")
	}
	// The positive control: the same set does reach the owner.
	if owner.FrameAllow != "fullscreen; camera; microphone" || !owner.TrustedSends ||
		owner.Permissions != "camera=*, microphone=*, geolocation=(), display-capture=(), usb=(), payment=()" {
		t.Errorf("CONTROL: the owner's view of everything: %+v", owner)
	}
	shell := Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1", Policy: link})
	if m := regexp.MustCompile(`<iframe id="page"[^>]*>`).FindString(shell); !strings.Contains(m, ` allow="fullscreen" `) ||
		strings.Contains(m, "camera") || strings.Contains(m, "microphone") {
		t.Errorf("a link's frame: %s", m)
	}
}

// TestTheFrameIsDrawnFromThePolicy: the shell's frame carries exactly the
// policy's sandbox and allow — the same strings the content's headers carry
// (a browser intersects them) — and no allow attribute when none is granted.
func TestTheFrameIsDrawnFromThePolicy(t *testing.T) {
	frame := regexp.MustCompile(`<iframe id="page" title="x" src="/s/T/content" sandbox="([^"]*)"( allow="([^"]*)")? referrerpolicy="no-referrer"></iframe>`)
	for _, x := range []Caps{{}, {Set: []Capability{CapFullscreen, CapPointerLock}}, {Set: AllCapabilities, Origins: capsOrigins}} {
		for _, owner := range []bool{false, true} {
			pol := PolicyFor(x, owner)
			m := frame.FindStringSubmatch(Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1", Policy: pol}))
			if m == nil {
				t.Fatalf("%v owner %v: no frame of the expected shape", x.Set, owner)
			}
			if m[1] != pol.Sandbox || !strings.HasPrefix(pol.CSP, "sandbox "+m[1]+";") || m[3] != pol.FrameAllow || (m[2] != "") != (pol.FrameAllow != "") {
				t.Errorf("%v owner %v: frame sandbox %q allow %q; policy %+v", x.Set, owner, m[1], m[3], pol)
			}
		}
	}
	// A shell drawn with no policy at all is the policy of nothing granted.
	if m := frame.FindStringSubmatch(Shell(ShellView{Title: "x", FrameSrc: "/s/T/content", Base: "/s/T", Nonce: "N1"})); m == nil || m[1] != "allow-scripts allow-forms" || m[2] != "" {
		t.Errorf("a shell with no policy: %v", m)
	}
}

// TestTrustedSendsDropsTheConfirmInTheOwnersViewOnly: the owner's shell of a
// scripted version keeps "Send as you?" unless the policy says trusted sends,
// which PolicyFor says only for the owner's view.
func TestTrustedSendsDropsTheConfirmInTheOwnersViewOnly(t *testing.T) {
	owner := func(pol Policy) string {
		return Shell(ShellView{Title: "x", FrameSrc: "/pages/1/versions/1/content", Base: "/pages/1/versions/1", Nonce: "N1", Policy: pol,
			Owner: &OwnerChrome{PageID: 1, Version: 1}})
	}
	trusted := Caps{Set: []Capability{CapTrustedSends}}
	if s := owner(PolicyFor(trusted, true)); strings.Contains(s, `id="send-confirm-h"`) || !strings.Contains(s, "CONFIRM=false") {
		t.Error("trusted-sends in the owner's view still asks")
	}
	for name, pol := range map[string]Policy{"granted nothing": NoCaps(), "trusted-sends but not the owner's view": PolicyFor(trusted, false)} {
		if s := owner(pol); !strings.Contains(s, `id="send-confirm-h"`) || !strings.Contains(s, "CONFIRM=true") {
			t.Errorf("%s: the owner's view of a scripted version lost its confirm", name)
		}
	}
}

// TestAnAllowlistedOriginIsAnOriginAndNothingElse pins CanonicalOrigin: https
// and a host name only, canonical; never muster's own host (on any port, or
// under a wildcard); never anything that could carry a second directive into
// the CSP.
func TestAnAllowlistedOriginIsAnOriginAndNothingElse(t *testing.T) {
	self := SelfHosts("https://muster.example.test", "https://pages.example.test/")
	for in, want := range map[string]string{
		"https://cdn.example.com":       "https://cdn.example.com",
		" HTTPS://CDN.Example.com/ ":    "https://cdn.example.com",
		"https://cdn.example.com:8443":  "https://cdn.example.com:8443",
		"https://*.example.com":         "https://*.example.com",
		"https://a-b.c.example.co.uk":   "https://a-b.c.example.co.uk",
		"https://example.test.evil.net": "https://example.test.evil.net",
		"https://*.example.co.uk":       "https://*.example.co.uk",
		"https://cdn.example.com:65535": "https://cdn.example.com:65535",
		// No public suffix beneath them in the list muster links.
		"https://*.cloudflare.com": "https://*.cloudflare.com",
		"https://*.jsdelivr.net":   "https://*.jsdelivr.net",
	} {
		got, err := CanonicalOrigin(in, self)
		if err != nil || got != want {
			t.Errorf("CanonicalOrigin(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "*", "https://*", "https:", "https://", "http://cdn.example.com", "ws://cdn.example.com", "javascript:alert(1)", "data:text/html,x",
		"https://cdn.example.com/lib.js", "https://cdn.example.com?x=1", "https://cdn.example.com#x", "https://user@cdn.example.com",
		"https://1.2.3.4", "https://[::1]", "https://localhost", "https://*.com", "https://*.*.example.com", "https://cdn.*.example.com",
		"https://cdn.example.com; script-src *", "https://cdn.example.com 'unsafe-eval'", "https://cdn.example.com,https://x.example.com",
		"https://cdn.example.com:", "https://cdn_x.example.com",
		// No space, so the URL parser takes each as a host: only the origin
		// pattern stands between them and the header.
		"https://cdn.example.com;script-src", "https://cdn.example.com'unsafe-eval'", "https://a.example.com,b.example.net",
		"https://cdn.example.com%3Bscript-src",
		// This machine, a wildcard over a public suffix (the public suffix
		// list's ICANN and private sections), and ports that are none.
		"https://localhost:8080", "https://dev.localhost", "https://*.localhost", "https://*.co.uk", "https://*.github.io",
		"https://cdn.example.com:0", "https://cdn.example.com:65536", "https://cdn.example.com:99999",
		// A wildcard over a domain with public suffixes BENEATH it, and names
		// that resolve to the viewer's own machine or network.
		"https://*.amazonaws.com", "https://*.nip.io", "https://127.0.0.1.nip.io", "https://lvh.me", "https://app.localtest.me",
		"https://*.local", "https://*.lan", "https://*.home.arpa", "https://*.internal", "https://*.localdomain", "https://*.sslip.io",
		// muster's own hosts, any port, or a wildcard over one.
		"https://muster.example.test", "https://MUSTER.example.test:444", "https://pages.example.test", "https://*.example.test",
		strings.Repeat("a", 190) + ".example.com",
	} {
		if got, err := CanonicalOrigin(in, self); err == nil || !errors.Is(err, ErrCaps) {
			t.Errorf("CanonicalOrigin(%q) = %q, %v: want refused", in, got, err)
		}
	}
	// The self check is what refuses muster's own: with no self it is an
	// ordinary origin (the control that the refusal above is the self check's).
	if _, err := CanonicalOrigin("https://muster.example.test", nil); err != nil {
		t.Errorf("CONTROL: with no self hosts, muster.example.test is refused anyway: %v", err)
	}
	if _, err := CanonicalOrigin("https://muster.example.test", self); err == nil || !strings.Contains(err.Error(), "muster's own address") {
		t.Errorf("muster's own address is refused for the wrong reason: %v", err)
	}
}

// TestParseCapsIsCanonicalAndRefusesWhatCannotBeGranted.
func TestParseCapsIsCanonicalAndRefusesWhatCannotBeGranted(t *testing.T) {
	x, err := ParseCaps([]string{"eval", " Network ", "wasm", "eval"}, []string{"https://b.example.org", "", "https://a.example.net", "https://b.example.org/"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(x.Names(), ",") != "network,wasm,eval" || strings.Join(x.Origins, ",") != "https://a.example.net,https://b.example.org" {
		t.Errorf("not canonical: %+v", x)
	}
	many := make([]string, MaxCapOrigins+1)
	for i := range many {
		many[i] = "https://h" + string(rune('a'+i)) + ".example.com"
	}
	for name, in := range map[string][2][]string{
		"an unknown capability":    {{"camera", "storage"}, nil},
		"origins without network":  {{"wasm"}, {"https://a.example.net"}},
		"network without origins":  {{"network"}, nil},
		"more than the max":        {{"network"}, many},
		"a refused origin":         {{"network"}, {"http://a.example.net"}},
		"same-origin as a name":    {{"allow-same-origin"}, nil},
		"a sandbox flag as a name": {{"allow-popups"}, nil},
	} {
		if _, err := ParseCaps(in[0], in[1], nil); !errors.Is(err, ErrCaps) {
			t.Errorf("%s: %v, want refused", name, err)
		}
	}
	if _, err := ParseCaps([]string{"network"}, many[:MaxCapOrigins], nil); err != nil {
		t.Errorf("CONTROL: exactly the max origins is refused: %v", err)
	}
}

// TestMissingIsWhatARequestAddsAndNothingElse.
func TestMissingIsWhatARequestAddsAndNothingElse(t *testing.T) {
	have := Caps{Set: []Capability{CapNetwork, CapWasm}, Origins: []string{"https://a.example.net"}}
	if m := have.Missing(Caps{Set: []Capability{CapWasm}}); !m.Empty() || len(m.Origins) != 0 {
		t.Errorf("a request the page already has adds %+v", m)
	}
	m := have.Missing(Caps{Set: []Capability{CapNetwork, CapEval}, Origins: []string{"https://a.example.net", "https://b.example.net"}})
	if strings.Join(m.Names(), ",") != "network,eval" || strings.Join(m.Origins, ",") != "https://b.example.net" {
		t.Errorf("missing = %+v", m)
	}
	u := have.Union(m)
	if strings.Join(u.Names(), ",") != "network,wasm,eval" || strings.Join(u.Origins, ",") != "https://a.example.net,https://b.example.net" {
		t.Errorf("union = %+v", u)
	}
}

// TestTheShellsOwnPolicyCombinesTheRecorderAndTheGrant: the shell's
// Permissions-Policy keeps its own microphone where it records the page's
// text boxes, adds the owner's granted camera and microphone, and gives a
// link's shell neither, whatever its policy says.
func TestTheShellsOwnPolicyCombinesTheRecorderAndTheGrant(t *testing.T) {
	dictating := func(pol Policy) ShellView {
		return ShellView{Policy: pol, Owner: &OwnerChrome{ScriptFree: true}, Dictation: &DictationChrome{FieldMic: "<button>mic</button>", Script: "x"}}
	}
	cam, mic := PolicyFor(Caps{Set: []Capability{CapCamera}}, true), PolicyFor(Caps{Set: []Capability{CapMicrophone}}, true)
	for name, c := range map[string]struct {
		v    ShellView
		want string
	}{
		"a link's shell":                    {ShellView{Policy: cam}, capsPP},
		"the owner's, nothing granted":      {ShellView{Owner: &OwnerChrome{}, Policy: NoCaps()}, capsPP},
		"the owner's, recording":            {dictating(NoCaps()), "camera=(), microphone=(self), geolocation=(), display-capture=(), usb=(), payment=()"},
		"the owner's, recording + camera":   {dictating(cam), "camera=*, microphone=(self), geolocation=(), display-capture=(), usb=(), payment=()"},
		"the owner's, recording + mic":      {dictating(mic), "camera=(), microphone=*, geolocation=(), display-capture=(), usb=(), payment=()"},
		"the owner's, camera, no recording": {ShellView{Owner: &OwnerChrome{}, Policy: cam}, "camera=*, microphone=(), geolocation=(), display-capture=(), usb=(), payment=()"},
	} {
		if got := ShellPermissions(c.v); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

// TestThePSLWitnessesAreTheLibrarys: every witness in pslWitnesses (the
// generated file) is a public suffix by the golang.org/x/net/publicsuffix
// muster links, lies beneath its key, and the list is not empty — so a stale
// file is red the day the library drops a rule (rules it adds need
// scripts/gen-psl-parents.py re-run).
func TestThePSLWitnessesAreTheLibrarys(t *testing.T) {
	if len(pslWitnesses) < 100 || pslWitnesses["amazonaws.com"] == "" {
		t.Fatalf("CONTROL: %d witnesses, amazonaws.com's %q", len(pslWitnesses), pslWitnesses["amazonaws.com"])
	}
	unspelled := 0
	for parent, rule := range pslWitnesses {
		if rule == "-" {
			unspelled++
			continue
		}
		name := rule
		if strings.HasPrefix(rule, "*.") {
			name = "x" + rule[1:]
		}
		if got, _ := publicsuffix.PublicSuffix(name); got != name {
			t.Errorf("%s's witness %s is not a public suffix here (%s)", parent, rule, got)
		}
		if !strings.HasSuffix(name, "."+parent) {
			t.Errorf("%s's witness %s is not beneath it", parent, rule)
		}
	}
	if unspelled > 3 {
		t.Errorf("%d witnesses unspelled (the leak gate's lab names): check scripts/gen-psl-parents.py", unspelled)
	}
}
