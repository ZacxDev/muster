package textscreen

import (
	"regexp"
	"strings"
)

// agentTextDeny is the defence-in-depth screen on text an AGENT composes for a
// third party (a browser flow's text, a plugin's reply draft): an IP address, a host name with a
// dot, a token-shaped string, or one of this deployment's infrastructure
// words. 🔴 IT IS A HEURISTIC, NOT A PROOF AND NOT THE GATE — a prompt-injected
// agent can paraphrase anything past a regex, and a look-alike letter from
// another script walks past an ASCII pattern. THE CONTROL IS THE OWNER'S
// APPROVAL OF THE EXACT VISIBLE TEXT (screen.go): values are NFKC-normalised,
// may carry no character the owner cannot see, and the card spells out every
// non-ASCII code point. This list only refuses the obvious shapes before
// they reach that screen.
//
// secretShapedDeny is the part of it that is about SECRETS rather than
// infrastructure: the one part StripSecretShaped also applies to text muster
// itself sends (a fleet report's titles), where the rest is not wanted.
var agentTextDeny = append([]textDeny{ipAddressDeny, internalHostDeny, publicHostDeny}, infraDeny...)

// outboundTextDeny is agentTextDeny without publicHostDeny: the screen of an
// officer's OUTBOUND draft (OutboundTextRefusal), which may link to the
// project's public pages. Everything else stays.
var outboundTextDeny = append([]textDeny{ipAddressDeny, internalHostDeny}, infraDeny...)

var (
	ipAddressDeny = textDeny{regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`), "an IP address"}
	// internalHostDeny: a name only a private network resolves. Refused in
	// every agent text, outbound drafts included.
	internalHostDeny = textDeny{regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:lan|local|internal|svc|cluster)\b`), "an internal host name"}
	// publicHostDeny: a public name (and so a URL). Refused in a reply draft
	// and a flow's text; allowed in an outbound draft.
	publicHostDeny = textDeny{regexp.MustCompile(`(?i)\b[a-z0-9-]+(?:\.[a-z0-9-]+)*\.(?:dev|com|net|org|io|ai|app)\b`), "a host name"}
	infraDeny      = append(append([]textDeny(nil), secretShapedDeny...),
		textDeny{regexp.MustCompile(`(?i)\b(?:kubeconfig|kubectl|namespace|password|secret)\b`), "an infrastructure word"})
)

type textDeny struct {
	re   *regexp.Regexp
	what string
}

var secretShapedDeny = []textDeny{
	{regexp.MustCompile(`(?i)\b(?:mst|mfr|ghp|gho|ghs|sk|xox[abprs])[-_][A-Za-z0-9_-]{8,}`), "a credential-shaped string"},
	{regexp.MustCompile(`[A-Za-z0-9+/_=-]{32,}`), "a long token-shaped string"},
}

// SecretRemoved is what StripSecretShaped puts where it removed something.
const SecretRemoved = "[removed]"

// StripSecretShaped is text with every credential-shaped or long token-shaped
// run (secretShapedDeny: the screen's secret patterns, and only those)
// replaced by SecretRemoved, and how many runs it replaced.
func StripSecretShaped(text string) (string, int) {
	n := 0
	for _, d := range secretShapedDeny {
		text = d.re.ReplaceAllStringFunc(text, func(string) string { n++; return SecretRemoved })
	}
	return text, n
}

// AgentTextRefusal reports why agent-composed free text is refused, or "".
// words are the deployment's OWN infrastructure names (cluster, host and
// project names — MUSTER_FLOW_AGENT_DENY_WORDS): they are configuration, not
// source, because this repository is public and may not name them.
func AgentTextRefusal(text string, words []string) string {
	return textRefusal(agentTextDeny, text, words)
}

// OutboundTextRefusal is AgentTextRefusal for an officer's OUTBOUND draft
// (internal/plugins outbound.go): public host names and URLs pass, so a post
// can link to the project; internal host names, IP addresses, secrets,
// infrastructure words and the deployment's own names are refused as ever,
// with two exemptions, both from publicLinks (public_links.go):
//   - INSIDE a link on publicLinks, whose allowlisted prefix is taken out
//     before the screen runs (StripPublicLinks), so `github.com/<owner>/<repo>`
//     may spell a deployment name when the deployment declared that
//     repository public;
//   - a STANDALONE occurrence of the <repo> of an entry `host/<owner>/<repo>`
//     (without case; publicRepoNames) is masked for the scan of that name
//     only (MaskBareNames), so the post may name the public project bare even
//     when that name is a deny word. Standalone is an allowlist of prose
//     neighbours (proseBeside): the name inside any other run (`<repo>-prod`,
//     `<repo>:5432`, `x.<repo>`, `…/<repo>`) is screened as ever. <owner>
//     and every other deny word are scanned against the UNMASKED text, and
//     so are the pattern screens (hosts, IPs, secrets, infrastructure words).
//
// 🔴 Only an outbound draft of a plugin bound to an officer is screened by
// this; every other agent text keeps AgentTextRefusal, with no allowlist and
// no exempt name.
func OutboundTextRefusal(text string, words, publicLinks []string) string {
	text = StripPublicLinks(text, publicLinks)
	if why := patternRefusal(outboundTextDeny, text); why != "" {
		return why
	}
	exempt := publicRepoNames(publicLinks)
	var names, others []string
	for _, w := range words {
		if exempt[strings.ToLower(strings.TrimSpace(w))] {
			names = append(names, w)
		} else {
			others = append(others, w)
		}
	}
	if why := wordRefusal(text, others); why != "" {
		return why
	}
	return wordRefusal(MaskBareNames(text, exempt), names)
}

func textRefusal(deny []textDeny, text string, words []string) string {
	if why := patternRefusal(deny, text); why != "" {
		return why
	}
	return wordRefusal(text, words)
}

// patternRefusal is why text matches one of deny's patterns, or "".
func patternRefusal(deny []textDeny, text string) string {
	for _, d := range deny {
		if d.re.MatchString(text) {
			return "the text carries " + d.what + "; an agent may not send that to a third party"
		}
	}
	return ""
}

// wordRefusal is why text carries one of the deployment's own names, or "".
func wordRefusal(text string, words []string) string {
	low := strings.ToLower(text)
	for _, w := range words {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" && containsWord(low, w) {
			return "the text carries an infrastructure name; an agent may not send that to a third party"
		}
	}
	return ""
}

// containsWord reports whether w occurs in s on word boundaries.
func containsWord(s, w string) bool {
	return regexp.MustCompile(`\b` + regexp.QuoteMeta(w) + `\b`).MatchString(s)
}
