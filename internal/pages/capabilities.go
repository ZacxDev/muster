package pages

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"
)

// ---------------------------------------------------------------------------
// PER-PAGE CAPABILITIES (docs/pages.md#capabilities; migration 0261).
//
// Every page starts with NONE: the content document is the sandbox the
// package header describes (no network, no eval, no WebAssembly, no workers,
// no fullscreen, no pointer lock, no downloads, no camera or microphone, and
// every send from the owner's view of a scripted page confirmed). An agent
// may ASK for more (page_capabilities_request); only the page's OWNER grants
// it — their tap on the card the request files, or the toggles on the page's
// own screen. The granted set is stored on the page, and the change is logged
// there (CapEvent).
//
// 🔴 ONE FUNCTION BUILDS EVERY POLICY: PolicyFor turns a granted set into the
// content document's headers (CSP with its sandbox directive,
// Permissions-Policy), the frame's sandbox and allow attributes, and the
// shell's own Permissions-Policy. A browser applies the INTERSECTION of the
// frame's sandbox attribute and the content's CSP sandbox, and delegates a
// permission only when the shell's policy, the frame's allow attribute and
// the content's policy all agree, so a flag in one place only is a flag the
// page does not have: the shell route and the content route both call
// PolicyFor with the same set and the same view.
//
// 🔴 WHAT NEVER CHANGES, WHATEVER IS GRANTED: no allow-same-origin (the page's
// script is never muster's origin), no allow-top-navigation of any kind, no
// allow-popups (links still open through the shell), no allow-modals,
// frame-ancestors 'self', form-action 'none', base-uri 'none', and no network
// to muster itself (its own origin is refused as an allowlisted origin).
//
// 🔴 THREE CAPABILITIES ARE THE OWNER'S VIEW'S ALONE — camera, microphone and
// trusted-sends. A share link's viewer is a stranger on their own device:
// granting a page the camera is the owner's decision about the OWNER's camera,
// never a stranger's, and a send without the confirm is only ever the owner's
// own (it is recorded as theirs). PolicyFor drops them for any view but the
// owner's, however the set was granted.
// ---------------------------------------------------------------------------

// Capability is one thing a page may be granted beyond the sandbox.
type Capability string

// The capabilities, in their canonical order (AllCapabilities).
const (
	CapNetwork      Capability = "network"
	CapWasm         Capability = "wasm"
	CapEval         Capability = "eval"
	CapWorkers      Capability = "workers"
	CapFullscreen   Capability = "fullscreen"
	CapPointerLock  Capability = "pointer-lock"
	CapDownloads    Capability = "downloads"
	CapCamera       Capability = "camera"
	CapMicrophone   Capability = "microphone"
	CapTrustedSends Capability = "trusted-sends"
)

// AllCapabilities is every capability, in the canonical order every set is
// kept, shown and logged in.
var AllCapabilities = []Capability{CapNetwork, CapWasm, CapEval, CapWorkers, CapFullscreen, CapPointerLock, CapDownloads,
	CapCamera, CapMicrophone, CapTrustedSends}

// OwnerOnly reports whether c applies in the owner's own view only — never
// through a share link (the header says why).
func (c Capability) OwnerOnly() bool {
	return c == CapCamera || c == CapMicrophone || c == CapTrustedSends
}

// Describe is what c lets a page do, as the owner reads it before granting.
func (c Capability) Describe() string {
	switch c {
	case CapNetwork:
		return "Load scripts, styles, fonts, images and media from, and send requests to, the web addresses listed. What the page shows or is sent can leave muster for those addresses."
	case CapWasm:
		return "Run WebAssembly."
	case CapEval:
		return "Run code it builds from text (eval). Warning: this makes injected code much easier to run; grant it only to a page you trust."
	case CapWorkers:
		return "Run background workers (made by the page itself, or loaded from an address listed under network)."
	case CapFullscreen:
		return "Go fullscreen."
	case CapPointerLock:
		return "Lock the mouse pointer (games, 3D views)."
	case CapDownloads:
		return "Download files it makes."
	case CapCamera:
		return "Ask for your camera, in your own view only (never a share link's viewer)."
	case CapMicrophone:
		return "Ask for your microphone, in your own view only (never a share link's viewer)."
	case CapTrustedSends:
		return "Send as you from your own view without the \"Send as you?\" confirm (never through a share link)."
	}
	return ""
}

// Caps is a granted (or requested) set: the capabilities, and network's
// allowlist of https origins. The zero value is NONE. Always canonical
// (ParseCaps): capabilities in AllCapabilities order, origins sorted, no
// duplicates, Origins empty unless CapNetwork is in it.
type Caps struct {
	Set     []Capability `json:"capabilities"`
	Origins []string     `json:"origins"`
}

// Has reports whether c is in the set.
func (x Caps) Has(c Capability) bool { return slices.Contains(x.Set, c) }

// Empty reports whether the set grants nothing.
func (x Caps) Empty() bool { return len(x.Set) == 0 }

// Names is the set's names, as strings.
func (x Caps) Names() []string {
	out := make([]string, len(x.Set))
	for i, c := range x.Set {
		out[i] = string(c)
	}
	return out
}

// Union is x with every capability and origin of y, canonical.
func (x Caps) Union(y Caps) Caps {
	return canonicalCaps(append(append([]Capability(nil), x.Set...), y.Set...), append(append([]string(nil), x.Origins...), y.Origins...))
}

// Missing is what y asks for that x does not grant: y's capabilities not in
// x, and y's origins not in x's allowlist (with network). Empty when x
// already covers y.
func (x Caps) Missing(y Caps) Caps {
	var set []Capability
	for _, c := range y.Set {
		if !x.Has(c) {
			set = append(set, c)
		}
	}
	var origins []string
	for _, o := range y.Origins {
		if !slices.Contains(x.Origins, o) {
			origins = append(origins, o)
		}
	}
	if len(origins) > 0 && !slices.Contains(set, CapNetwork) {
		set = append(set, CapNetwork)
	}
	return canonicalCaps(set, origins)
}

// Equal reports whether x and y are the same set.
func (x Caps) Equal(y Caps) bool {
	return slices.Equal(x.Set, y.Set) && slices.Equal(x.Origins, y.Origins)
}

// The allowlist's bounds.
const (
	// MaxCapOrigins bounds network's allowlist.
	MaxCapOrigins = 20
	// maxOriginLen bounds one origin.
	maxOriginLen = 200
	// MaxCapReasonRunes bounds a request's reason.
	MaxCapReasonRunes = 500
	// MaxCapRequestLog and MaxCapDecisionLog bound the change log kept on a
	// page, apart: its newest requests, and its newest grants, revokes and
	// declines — so neither kind ever pushes the other out.
	MaxCapRequestLog  = 20
	MaxCapDecisionLog = 50
	// MaxCapLog is the two together, the log's whole bound.
	MaxCapLog = MaxCapRequestLog + MaxCapDecisionLog
)

// ErrCaps is a capability set that cannot be granted, as a sentence.
var ErrCaps = errors.New("capabilities")

// originRE is an allowlisted origin, written canonically: https, a DNS name
// of at least two labels (lower case), optionally a leading "*." wildcard
// label, optionally a port — and NOTHING else. 🔴 It is what reaches the CSP
// header, so it can hold no space, quote, comma or semicolon: a directive
// cannot be smuggled in through an origin.
var originRE = regexp.MustCompile(`^https://(\*\.)?([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?(:[0-9]{1,5})?$`)

// CanonicalOrigin is origin o as it is allowlisted and drawn, or an error
// saying why it cannot be: not https, not an origin (a path, a query, a
// user), an IP address, a bare wildcard, or one of self — muster's own
// hosts (the server's public addresses), which a page must never reach but
// through the shell.
func CanonicalOrigin(o string, self []string) (string, error) {
	o = strings.TrimSpace(o)
	if o == "" {
		return "", fmt.Errorf("%w: an empty origin", ErrCaps)
	}
	if len(o) > maxOriginLen {
		return "", fmt.Errorf("%w: an origin is at most %d characters", ErrCaps, maxOriginLen)
	}
	if o == "*" || strings.HasPrefix(o, "*") || strings.HasSuffix(o, ":") {
		return "", fmt.Errorf("%w: %q is not an origin: name each one as https://host (a wildcard is allowed only as https://*.example.com)", ErrCaps, o)
	}
	u, err := url.Parse(o)
	if err != nil || u.Scheme == "" {
		return "", fmt.Errorf("%w: %q is not an origin: write it as https://host", ErrCaps, o)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("%w: %q is not https: only https origins can be allowed", ErrCaps, o)
	}
	if u.User != nil || u.Opaque != "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", fmt.Errorf("%w: %q is not an origin: give only https://host, with no path, query or user", ErrCaps, o)
	}
	c := "https://" + strings.ToLower(u.Host)
	if !originRE.MatchString(c) {
		return "", fmt.Errorf("%w: %q is not an origin muster can allow: https and a host name (no IP address, no bare wildcard)", ErrCaps, o)
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "*.")
	wild := strings.HasPrefix(u.Host, "*.")
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%w: %q has no valid port (1 to 65535)", ErrCaps, o)
		}
	}
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", fmt.Errorf("%w: %q is this machine (localhost), not a site on the web", ErrCaps, o)
	}
	// Names that resolve to a machine on the viewer's own network: the
	// local-network names (.local, .lan, .home.arpa, .internal, .localdomain)
	// and the public DNS services that answer with a loopback or LAN
	// address (localLoopbackDomains).
	for _, d := range localLoopbackDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return "", fmt.Errorf("%w: %q names a machine on your own network, not a site on the web", ErrCaps, o)
		}
	}
	// A wildcard over a PUBLIC SUFFIX (*.co.uk, *.github.io) is every site
	// registered under it: refused by the public suffix list
	// (golang.org/x/net/publicsuffix, ICANN and private sections alike).
	// ... or over a domain with a public suffix BENEATH it (*.amazonaws.com
	// covers s3.amazonaws.com's whole tree): pslWitnesses, generated from the
	// same list (scripts/gen-psl-parents.py).
	if wild {
		if _, err := publicsuffix.EffectiveTLDPlusOne(host); err != nil {
			return "", fmt.Errorf("%w: %q covers every site under a public suffix: name the site's own domain", ErrCaps, o)
		}
		if w, ok := pslWitnesses[host]; ok {
			return "", fmt.Errorf("%w: %q covers every site under the public suffix %s: name the site's own domain", ErrCaps, o, w)
		}
	}
	for _, s := range self {
		s = strings.ToLower(strings.TrimSuffix(s, "."))
		if s == "" {
			continue
		}
		// muster's own host, on any port, or a wildcard that covers it.
		if host == s || (wild && strings.HasSuffix(s, "."+host)) {
			return "", fmt.Errorf("%w: %q is muster's own address: a page reaches muster only through its own SDK, never over the network", ErrCaps, o)
		}
	}
	return c, nil
}

// localLoopbackDomains are names a browser resolves to the viewer's own
// machine or network: the local-network suffixes, and the well-known public
// DNS services that answer with a loopback or LAN address.
var localLoopbackDomains = []string{"local", "lan", "home.arpa", "internal", "localdomain",
	"nip.io", "sslip.io", "xip.io", "lvh.me", "localtest.me", "vcap.me", "lacolhost.com", "traefik.me"}

// SelfHosts is the host of each of muster's own public addresses (its
// MUSTER_PUBLIC_URL, its pages listener's), for CanonicalOrigin.
func SelfHosts(urls ...string) []string {
	var out []string
	for _, s := range urls {
		if u, err := url.Parse(strings.TrimSpace(s)); err == nil && u.Hostname() != "" {
			out = append(out, strings.ToLower(u.Hostname()))
		}
	}
	return out
}

// ParseCaps is names and origins as a canonical set, or the first reason it
// cannot be one: an unknown name, origins without network, network without
// an origin, more than MaxCapOrigins, or an origin CanonicalOrigin refuses.
func ParseCaps(names, origins []string, self []string) (Caps, error) {
	var set []Capability
	for _, n := range names {
		c := Capability(strings.ToLower(strings.TrimSpace(n)))
		if !slices.Contains(AllCapabilities, c) {
			return Caps{}, fmt.Errorf("%w: %q is not a capability (the capabilities are %s)", ErrCaps, n, strings.Join(capNames(AllCapabilities), ", "))
		}
		set = append(set, c)
	}
	var clean []string
	for _, o := range origins {
		if strings.TrimSpace(o) == "" {
			continue
		}
		c, err := CanonicalOrigin(o, self)
		if err != nil {
			return Caps{}, err
		}
		clean = append(clean, c)
	}
	x := canonicalCaps(set, clean)
	if len(clean) > 0 && !x.Has(CapNetwork) {
		return Caps{}, fmt.Errorf("%w: origins are for the network capability: ask for network too", ErrCaps)
	}
	if x.Has(CapNetwork) && len(x.Origins) == 0 {
		return Caps{}, fmt.Errorf("%w: network needs the https origins the page will reach (e.g. https://cdn.example.com)", ErrCaps)
	}
	if len(x.Origins) > MaxCapOrigins {
		return Caps{}, fmt.Errorf("%w: at most %d origins", ErrCaps, MaxCapOrigins)
	}
	return x, nil
}

func capNames(cs []Capability) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = string(c)
	}
	return out
}

// canonicalCaps is set and origins in canonical order, deduplicated; the
// origins kept only with network.
func canonicalCaps(set []Capability, origins []string) Caps {
	var x Caps
	for _, c := range AllCapabilities {
		if slices.Contains(set, c) {
			x.Set = append(x.Set, c)
		}
	}
	if x.Has(CapNetwork) {
		o := slices.Clone(origins)
		slices.Sort(o)
		x.Origins = slices.Compact(o)
	}
	return x
}

// CapRequest is an agent's pending request for more: what it asked for that
// the page does not have (Caps), why, who asked, and the owner card that
// decides it (AskID; 0 when no card could be filed — a team's page, whose
// managers decide on its screen).
type CapRequest struct {
	Caps        Caps      `json:"caps"`
	Reason      string    `json:"reason"`
	RequestedBy string    `json:"requested_by"`
	AskID       int64     `json:"ask_id"`
	At          time.Time `json:"at"`
}

// Fingerprint names this exact request: when it was made, who asked, what
// for and why. The owner's decision on the page's screen carries the one it
// showed, and a card is bound to the one it describes, so a request REPLACED
// after the owner read it is never what their tap decides.
func (r CapRequest) Fingerprint() string {
	h := sha256.Sum256([]byte(r.At.UTC().Format(time.RFC3339Nano) + "\x00" + r.RequestedBy + "\x00" + strings.Join(r.Caps.Names(), ",") +
		"\x00" + strings.Join(r.Caps.Origins, ",") + "\x00" + r.Reason))
	return hex.EncodeToString(h[:12])
}

// CapEvent is one line of a page's capability log: who did what, when.
// Action is "requested", "granted", "revoked" or "declined"; Caps what it
// was about (for "granted"/"revoked", what changed); By the actor's words
// (an agent's label, or "owner"); ByUser the person, when one acted.
type CapEvent struct {
	At     time.Time `json:"at"`
	Action string    `json:"action"`
	Caps   Caps      `json:"caps"`
	By     string    `json:"by"`
	ByUser int64     `json:"by_user,omitempty"`
	Reason string    `json:"reason,omitempty"`
}

// CapState is a page's capabilities: the granted set, the pending request
// (nil for none) and the log, newest first.
type CapState struct {
	Granted Caps
	Request *CapRequest
	Log     []CapEvent
}

// ---------------------------------------------------------------------------
// THE POLICY.
// ---------------------------------------------------------------------------

// baseSandbox is the content's sandbox with nothing granted.
const baseSandbox = "allow-scripts allow-forms"

// ContentPermissionsPolicy denies the content document every powerful
// feature (the app's own policy grants the microphone to muster's pages): the
// Permissions-Policy of a page granted no camera or microphone, and of the
// shell.
const ContentPermissionsPolicy = "camera=(), microphone=(), geolocation=(), display-capture=(), usb=(), payment=()"

// Policy is everything a granted set decides about one view of a page.
type Policy struct {
	// Sandbox is the content's sandbox flags: the frame's sandbox attribute
	// AND the CSP's sandbox directive (the same string in both).
	Sandbox string
	// CSP is the content document's Content-Security-Policy.
	CSP string
	// Permissions is the content document's Permissions-Policy.
	Permissions string
	// FrameAllow is the frame's allow attribute ("" draws none).
	FrameAllow string
	// ShellPermissions is the shell's own Permissions-Policy: a frame is
	// delegated a feature only when its parent has it.
	ShellPermissions string
	// TrustedSends: the owner's view posts muster.submit without the
	// "Send as you?" confirm. Never true but in the owner's view.
	TrustedSends bool
}

// PolicyFor is THE builder: the policy of a view of a page granted x —
// owner true for the page's owner's own view (/pages/{id}/view and its
// content), false for a share link's viewer (and any other view).
//
// Each capability changes exactly this (TestEachCapabilityIsExactlyItsPolicy
// pins every value whole):
//   - network: its origins join script-src, style-src, img-src, media-src
//     and font-src, and become connect-src (else 'none'); without workers,
//     worker-src 'none' (a worker is workers' to allow, not network's).
//   - wasm: 'wasm-unsafe-eval' in script-src.
//   - eval: 'unsafe-eval' in script-src.
//   - workers: worker-src blob: and network's origins.
//   - fullscreen: allow="fullscreen" on the frame.
//   - pointer-lock: allow-pointer-lock in the sandbox.
//   - downloads: allow-downloads in the sandbox.
//   - camera, microphone (owner only): camera=* / microphone=* in the
//     content's and the shell's Permissions-Policy, and in the frame's allow.
//     The allowlist is * because the content's origin is OPAQUE (the sandbox): no named origin
//     matches it, and the content can frame nothing (default-src 'none'), so
//     the grant reaches the page's own document and nowhere else.
//   - trusted-sends (owner only): TrustedSends.
func PolicyFor(x Caps, owner bool) Policy {
	has := func(c Capability) bool { return x.Has(c) && (owner || !c.OwnerOnly()) }
	origins := ""
	if has(CapNetwork) && len(x.Origins) > 0 {
		origins = " " + strings.Join(x.Origins, " ")
	}
	sandbox := baseSandbox
	if has(CapPointerLock) {
		sandbox += " allow-pointer-lock"
	}
	if has(CapDownloads) {
		sandbox += " allow-downloads"
	}
	script := "'unsafe-inline'"
	if has(CapWasm) {
		script += " 'wasm-unsafe-eval'"
	}
	if has(CapEval) {
		script += " 'unsafe-eval'"
	}
	connect := "'none'"
	if origins != "" {
		connect = strings.TrimSpace(origins)
	}
	csp := "sandbox " + sandbox + "; default-src 'none'; script-src " + script + origins + "; style-src 'unsafe-inline'" + origins + "; " +
		"img-src data: blob:" + origins + "; media-src data: blob:" + origins + "; font-src data:" + origins + "; connect-src " + connect + "; "
	switch {
	case has(CapWorkers):
		csp += "worker-src blob:" + origins + "; "
	case origins != "":
		csp += "worker-src 'none'; "
	}
	csp += "form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	perm := ContentPermissionsPolicy
	var allow []string
	if has(CapFullscreen) {
		allow = append(allow, "fullscreen")
	}
	if has(CapCamera) {
		perm = strings.Replace(perm, "camera=()", "camera=*", 1)
		allow = append(allow, "camera")
	}
	if has(CapMicrophone) {
		perm = strings.Replace(perm, "microphone=()", "microphone=*", 1)
		allow = append(allow, "microphone")
	}
	return Policy{Sandbox: sandbox, CSP: csp, Permissions: perm, FrameAllow: strings.Join(allow, "; "),
		ShellPermissions: perm, TrustedSends: has(CapTrustedSends)}
}

// ShellPermissions is the shell's own Permissions-Policy for v: the base
// (ContentPermissionsPolicy); the microphone for the shell itself where it
// records the page's text boxes (ShellDictates: microphone=(self)); and, in
// the OWNER's view only, what the page's granted camera and microphone need
// the shell to delegate (Policy.ShellPermissions: camera=*, microphone=*).
func ShellPermissions(v ShellView) string {
	pp := ContentPermissionsPolicy
	if ShellDictates(v) {
		pp = ShellMicPermissionsPolicy
	}
	if v.Owner == nil {
		return pp
	}
	if strings.Contains(v.Policy.ShellPermissions, "camera=*") {
		pp = strings.Replace(pp, "camera=()", "camera=*", 1)
	}
	if strings.Contains(v.Policy.ShellPermissions, "microphone=*") {
		pp = strings.Replace(strings.Replace(pp, "microphone=(self)", "microphone=*", 1), "microphone=()", "microphone=*", 1)
	}
	return pp
}

// NoCaps is the policy of a page granted nothing (any view).
func NoCaps() Policy { return PolicyFor(Caps{}, false) }

// ContentHeadersFor is every header a content document under pol is served
// with, exactly.
func ContentHeadersFor(pol Policy) map[string]string {
	return map[string]string{
		"Content-Security-Policy":      pol.CSP,
		"X-Content-Type-Options":       "nosniff",
		"X-Frame-Options":              "SAMEORIGIN",
		"Referrer-Policy":              "no-referrer",
		"Cross-Origin-Resource-Policy": "same-origin",
		"Permissions-Policy":           pol.Permissions,
		"Cache-Control":                "no-store",
		"Content-Type":                 "text/html; charset=utf-8",
	}
}

// SetContentHeadersFor sets ContentHeadersFor(pol) on h, REPLACING whatever
// the app's middleware set.
func SetContentHeadersFor(h http.Header, pol Policy) {
	for k, v := range ContentHeadersFor(pol) {
		h.Set(k, v)
	}
}
