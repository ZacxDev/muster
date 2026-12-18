package plugins

import (
	"net/url"
	"slices"
	"strings"
)

// KnownCapabilities is every capability muster knows, in its fixed order:
// what validCapabilities admits, and — pinned by internal/db
// TestPluginCapabilityChecksMatchGo — exactly the plugins_capabilities_known
// CHECK's list.
var KnownCapabilities = []Capability{CapMessages, CapViewer, CapDraftChecks, CapChiefExtension, CapTasks, CapApp, CapThreads, CapTrustedSenders, CapPostMetrics}

// validCapabilities is caps, de-duplicated and in a fixed order, or ErrInvalid
// when it is empty or names a capability muster does not know (0102's CHECKs,
// said before the insert).
func validCapabilities(caps []Capability) ([]Capability, error) {
	var out []Capability
	known := KnownCapabilities
	for _, c := range known {
		if slices.Contains(caps, c) {
			out = append(out, c)
		}
	}
	for _, c := range caps {
		if !slices.Contains(known, c) {
			return nil, invalid("%q is not a plugin capability (messages, viewer, draft_checks, chief_extension, tasks, app, threads, trusted_senders, post_metrics)", string(c))
		}
	}
	if len(out) == 0 {
		return nil, invalid("a plugin needs at least one capability")
	}
	if slices.Contains(out, CapDraftChecks) && !slices.Contains(out, CapMessages) {
		// It checks reply drafts, which only a messages plugin has.
		return nil, invalid("draft_checks needs messages: only a plugin that brings messages has reply drafts to check")
	}
	if slices.Contains(out, CapThreads) && !slices.Contains(out, CapMessages) {
		// Its threads are its messages'.
		return nil, invalid("threads needs messages: only a plugin that brings messages has threads")
	}
	if slices.Contains(out, CapTrustedSenders) && !slices.Contains(out, CapThreads) {
		// A property of threads (CapTrustedSenders).
		return nil, invalid("trusted_senders needs threads: it says whose thread messages this deployment may believe")
	}
	if slices.Contains(out, CapPostMetrics) && !slices.Contains(out, CapMessages) {
		// It reads the posts its drafts became, which only a messages plugin sends.
		return nil, invalid("post_metrics needs messages: only a plugin that brings messages sends the posts it would read")
	}
	return out, nil
}

// ValidViewerLink checks a viewer token's origin and entry URL against the
// deployment's MUSTER_PLUGIN_ORIGINS (patterns) and returns the origin as
// stored (the pattern's own spelling).
//
// The origin must BE one of patterns. The entry URL must be exactly an
// `https://<host>/<path>` URL, with its host under that origin: no user info,
// no port (an empty one included), no query, no fragment, a host of lower-case
// DNS labels with none empty and no trailing dot, and it must read back byte
// for byte as it parses (so no encoding or backslash trick
// reads one way here and another in a browser). So
// `https://evil.example.net/x?.<zone>` and `https://w.<zone>@evil.example.net/`
// are refused.
func ValidViewerLink(patterns []OriginPattern, origin, entry string) (string, error) {
	origin, entry = strings.TrimSpace(origin), strings.TrimSpace(entry)
	var p OriginPattern
	found := false
	for _, c := range patterns {
		if c.String() == origin {
			p, found = c, true
			break
		}
	}
	if !found {
		return "", invalid("choose an origin from this server's MUSTER_PLUGIN_ORIGINS")
	}
	u, err := url.Parse(entry)
	if err != nil || u.Scheme != "https" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.String() != entry || len(entry) > 2048 {
		return "", invalid("the entry URL must be https://<host>/<path> with no user, port, query or fragment")
	}
	// The host as a pattern host must be: lower-case DNS labels, none empty, no
	// port (not even an empty one), no trailing dot, not an IP address.
	if validPatternHost(u.Host) != nil {
		return "", invalid("the entry URL's host must be a lower-case DNS name with no port")
	}
	if !p.MatchesHost(u.Host) {
		return "", invalid("the entry URL's host must be under %s", p.String())
	}
	return p.String(), nil
}
