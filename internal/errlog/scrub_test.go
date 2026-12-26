package errlog

import (
	"strings"
	"testing"
)

// scrubFixtures are realistic error texts — the audit's measured leaks and
// one from each errlog caller — each with the identifying substrings that
// must NOT survive Scrub, and words that MUST (the positive control: a scrub
// that blanked everything would pass the first half).
var scrubFixtures = []struct {
	in    string
	never []string
	keep  []string
}{
	// The audit's measured leaks.
	{"lookup muster.acme-corp.example on 192.0.2.53:53: no such host", []string{"acme", "corp", ".example", "192.0.2"}, []string{"lookup", "no such host"}},
	{"tls: failed to verify certificate: x509: certificate is valid for ingress.example, not muster.acme.example", []string{"ingress", "acme", ".example"}, []string{"certificate is valid for"}},
	{"pq: password authentication failed for user zachary", []string{"zachary"}, []string{"password authentication failed for user"}},
	{`failed to connect to host=pg.acme.example user=alice database=muster`, []string{"pg.acme", "acme", "alice", "example", "database=muster"}, []string{"failed to connect to"}},
	{"user: unknown user jsmith", []string{"jsmith"}, []string{"user"}},
	{`open C:\Users\jsmith\AppData\Local\muster\state.json: Access is denied.`, []string{"jsmith", "AppData", "Users", "state.json"}, []string{"open", "denied"}},
	{"can't find session: zach-secret-project", []string{"zach", "secret", "project"}, []string{"can't find session"}},
	{"host mail.acme.io:25 unreachable", []string{"mail", "acme"}, []string{"host", "unreachable"}},
	{"dial tcp [2001:db8::1]:5432: connect: connection refused", []string{"2001", "db8"}, []string{"connection refused"}},
	{"dial tcp [fe80::1%eth0]:443: i/o timeout", []string{"fe80", "eth0"}, []string{"timeout"}},
	// Each caller's own.
	{"dial https://muster.example.test/mirror/connect: failed to WebSocket dial: dial tcp: lookup muster.example.test: no such host",
		[]string{"muster.example", "example.test", "mirror/connect"}, []string{"no such host"}},
	{"muster refused the registration: this token was minted for host \"laptop-of-alice\" and cannot register host \"desk\"", []string{"alice", "laptop", "desk"}, []string{"refused"}},
	{"tmux: paste-buffer: can't find pane: %42 in session work-alice", []string{"alice", "work-alice"}, []string{"can't find pane"}},
	{"open /var/lib/alice/.claude/sessions/1234.json: permission denied", []string{"alice", ".claude", "sessions/"}, []string{"permission denied"}},
	{"open notes.txt: no such file or directory", []string{"notes"}, []string{"no such file or directory"}},
	{"SyntaxError: Unexpected token 'h', \"hunter2 my secret\" is not valid JSON", []string{"hunter2", "secret"}, []string{"SyntaxError", "valid JSON"}},
	{"TypeError: Cannot read properties of null (reading 'acmeWidget')", []string{"acmeWidget"}, []string{"TypeError", "Cannot read properties of null"}},
	{`ERROR: relation "customer_invoices" does not exist (SQLSTATE 42P01)`, []string{"customer", "invoices"}, []string{"does not exist"}},
	{`pq: database "acme_prod" does not exist`, []string{"acme"}, []string{"does not exist"}},
	{"GET /agents/{name} answered 502 Bad Gateway", nil, []string{"answered", "Bad Gateway"}},
	{"runtime error: invalid memory address or nil pointer dereference", nil, []string{"invalid memory address or nil pointer dereference"}},
	{"Authorization: Bearer ghp_" + "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789 refused", []string{"AbCdEf", "ghp_"}, []string{"refused"}},
	{"mail to someone@example.test bounced from mx1.example.test", []string{"someone", "example"}, nil},
	// Round 2's: every word of a name, not only its first.
	{"user Will Page not found", []string{"Will", "Page"}, []string{"user", "not found"}},
	{"x509: certificate is valid for Workbench Server, not Gateway", []string{"Workbench", "Server", "Gateway"}, []string{"certificate is valid for", "not"}},
	{"can't find window: agent", []string{"agent"}, []string{"can't find window:"}},
	{"can't find pane: build output", []string{"build", "output"}, []string{"can't find pane:"}},
	{"dial tcp: lookup zachs-laptop on [::1]:53: no such host", []string{"zachs", "laptop"}, []string{"no such host"}},
	{"can't find session: acme-payroll", []string{"acme", "payroll"}, []string{"can't find session"}},
	// Round 3's: a certificate's whole list, and "not found: <name>".
	{"x509: certificate is valid for Workbench Server, Build Box, agent, not Gateway", []string{"Workbench", "Server", "Build", "Box", "agent", "Gateway"}, []string{"certificate is valid for", "not"}},
	{"session not found: agent", []string{"agent"}, []string{"session not found:"}},
}

// TestScrubLeavesNoIdentifyingDetail: none of each fixture's identifying
// substrings survives; each fixture's safe words do.
func TestScrubLeavesNoIdentifyingDetail(t *testing.T) {
	for _, f := range scrubFixtures {
		got := Scrub(f.in)
		for _, n := range f.never {
			if strings.Contains(strings.ToLower(got), strings.ToLower(n)) {
				t.Errorf("Scrub(%q) = %q: %q survived", f.in, got, n)
			}
		}
		for _, k := range f.keep {
			if !strings.Contains(got, k) {
				t.Errorf("Scrub(%q) = %q: lost the safe words %q", f.in, got, k)
			}
		}
	}
	if len(scrubFixtures) < 20 {
		t.Fatalf("CONTROL: %d fixtures", len(scrubFixtures))
	}
}

// TestScrubIsAnAllowList: a word nobody listed is replaced, whatever it looks
// like; a vocabulary word that follows a naming word is replaced too.
func TestScrubIsAnAllowList(t *testing.T) {
	for in, want := range map[string]string{
		"frobnicator exploded": "<x> <x>",
		"connection refused":   "connection refused",
		"for user admin":       "for user <x>",
		// A name that is also a vocabulary word: the naming word still names it.
		"for user owner":                  "for user <x>",
		"can't find session: agent":       "can't find session: <x>",
		"lookup server on <addr>":         "lookup <x> on <addr>",
		"can't find session: main":        "can't find session: <x>",
		"timeout after 3.5s":              "timeout after <n>s",
		"key=value":                       "<x>",
		"open /etc: permission denied":    "open <x>: permission denied",
		"Error: connection reset by peer": "Error: connection reset by peer",
	} {
		if got := Scrub(in); got != want {
			t.Errorf("Scrub(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestTheSharedFingerprintRevealsNothingTheMessageDoesNot: two errors that
// differ only in a name have DIFFERENT local fingerprints but the SAME shared
// one, and it is exactly Fingerprint over the scrubbed text — so it carries
// nothing the scrubbed message does not. Red with SharedFingerprint hashing
// the unscrubbed message (mutation-checked).
func TestTheSharedFingerprintRevealsNothingTheMessageDoesNot(t *testing.T) {
	a, b := "dial tcp: lookup zachs-laptop on [::1]:53: no such host", "dial tcp: lookup build-box on [::1]:53: no such host"
	if Fingerprint("mirror.tunnel.connect", a, "x") == Fingerprint("mirror.tunnel.connect", b, "x") {
		t.Fatal("CONTROL: the two names have one local fingerprint")
	}
	fa, fb := SharedFingerprint("mirror.tunnel.connect", a, "mirrorhost.(*Client).Run"), SharedFingerprint("mirror.tunnel.connect", b, "mirrorhost.(*Client).Run")
	if fa != fb {
		t.Errorf("two names, two shared fingerprints: %s %s", fa, fb)
	}
	if want := Fingerprint("mirror.tunnel.connect", Scrub(a), "mirrorhost.(*Client).Run"); fa != want {
		t.Errorf("shared %s is not the fingerprint of the scrubbed text %s", fa, want)
	}
	gs := SharedGroups([]Group{{Fingerprint: "local1", Kind: "k", Message: a, Count: 2}, {Fingerprint: "local2", Kind: "k", Message: b, Count: 3}})
	if len(gs) != 1 || gs[0].Count != 5 || strings.Contains(gs[0].Message, "zachs") || gs[0].Fingerprint == "local1" {
		t.Errorf("shared groups %+v", gs)
	}
}

// TestALocationLeavesOnlyInAKnownShape: function names of muster's own
// packages and known words pass; a path passes only when knownPath knows it
// (internal/api installs the real one: its own test covers routes and
// files); anything else is ScrubMark — the round-3 five among them.
func TestALocationLeavesOnlyInAKnownShape(t *testing.T) {
	SetKnownPath(func(p string) bool { return p == "GET /agents/{name}" || p == "/static/js/mirror-view.js" })
	t.Cleanup(func() { knownPath.Store(nil) })
	for in, want := range map[string]string{
		"GET /agents/{name}":                  "GET /agents/{name}",
		"/static/js/mirror-view.js":           "/static/js/mirror-view.js",
		"internal/api.(*Server).handleX":      "internal/api.(*Server).handleX",
		"internal/api.TestX.func1":            "internal/api.TestX.func1",
		"mirrorhost.(*hostSide).paste":        "mirrorhost.(*hostSide).paste",
		"telemetry.Setup":                     "telemetry.Setup",
		"claude-code typed":                   "claude-code typed",
		"page":                                "page",
		"zach.laptop":                         ScrubMark,
		"laptop.example":                      ScrubMark,
		"acme.example":                        ScrubMark,
		"/srv/zach/x":                         ScrubMark,
		"/static/zach.js":                     ScrubMark,
		"GET /agents/zach":                    ScrubMark,
		"zachs-laptop":                        ScrubMark,
		"host muster.acme.example":            ScrubMark,
		`C:\\Users\\jsmith`:                   ScrubMark,
		"github.com/someone/else.(*T).M":      ScrubMark,
		"internal/api.(*Server).handleX zach": ScrubMark,
	} {
		if got := ScrubLocation(in); got != want {
			t.Errorf("ScrubLocation(%q) = %q, want %q", in, got, want)
		}
	}
}
