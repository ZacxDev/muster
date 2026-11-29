package api

import (
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plugins"
)

// THE `threads` CAPABILITY AND ITS `trusted_senders` PROPERTY, owner side,
// through the real server against a real Postgres
// (plugin_threads_capability.go): the /plugins form mints them when ticked;
// the card draws Threads for a messages plugin and Trusted senders once it has
// threads; each toggle turns its capability on and off; the mint's rule
// refuses trusted_senders without threads, and threads off while
// trusted_senders is on, with a 400 saying why.
func TestTheOwnerTurnsThreadsAndTrustedSendersOnAndOff(t *testing.T) {
	f := newPTFixture(t)
	page := f.do("GET", "/plugins", "", f.session()).Body.String()
	for _, box := range []string{`data-testid="plugin-threads"`, `data-testid="plugin-trusted-senders"`} {
		if !strings.Contains(page, box) {
			t.Fatalf("the create form draws no %s", box)
		}
	}
	// The mint: both ticked beside messages (the form's default).
	f.ptMint("example-hub", url.Values{"threads": {"1"}, "trusted_senders": {"1"}})
	if p := f.ptOwnPlugin("example-hub"); !slices.Equal(p.Capabilities, []plugins.Capability{plugins.CapMessages, plugins.CapThreads, plugins.CapTrustedSenders}) {
		t.Fatalf("the mint with both ticked: %v; want [messages threads trusted_senders]", p.Capabilities)
	}
	// trusted_senders alone is refused at the mint (it needs threads).
	rec := f.do("POST", "/plugins", url.Values{"name": {"example-loner"}, "label": {"Example"}, "trusted_senders": {"1"}}.Encode(), f.session())
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "trusted_senders needs threads") {
		t.Fatalf("a mint of trusted_senders without threads: %d; want 400 saying it needs threads", rec.Code)
	}

	// The fixture's messages plugin: Threads on its card, Trusted senders not
	// until it has threads.
	inbox := f.ptOwnPlugin("example-inbox")
	pid := strconv.FormatInt(inbox.ID, 10)
	threadsForm := `action="/plugins/` + pid + `/threads" data-plugin-threads>`
	trustedForm := `action="/plugins/` + pid + `/trusted-senders" data-plugin-trusted-senders>`
	page = f.do("GET", "/plugins", "", f.session()).Body.String()
	if !strings.Contains(page, threadsForm) || strings.Contains(page, trustedForm) {
		t.Fatalf("a messages plugin's card: threads form %v, trusted form %v; want only Threads",
			strings.Contains(page, threadsForm), strings.Contains(page, trustedForm))
	}
	toggle := func(path, on string) *http.Response {
		return f.do("POST", "/plugins/"+pid+"/"+path, url.Values{"on": {on}}.Encode(), f.session()).Result()
	}
	caps := func() []plugins.Capability { return f.ptOwnPlugin("example-inbox").Capabilities }
	if r := toggle("trusted-senders", "1"); r.StatusCode != http.StatusBadRequest || slices.Contains(caps(), plugins.CapTrustedSenders) {
		t.Fatalf("Trusted senders before Threads: %d, caps %v; want 400, unchanged", r.StatusCode, caps())
	}
	if r := toggle("threads", "1"); r.StatusCode != http.StatusSeeOther || !slices.Contains(caps(), plugins.CapThreads) {
		t.Fatalf("Turn on Threads: %d, caps %v; want 303 and threads", r.StatusCode, caps())
	}
	if page = f.do("GET", "/plugins", "", f.session()).Body.String(); !strings.Contains(page, trustedForm) || !strings.Contains(page, "Turn off Threads") {
		t.Fatal("with threads the card draws no Trusted senders toggle, or no Turn off Threads")
	}
	if r := toggle("trusted-senders", "1"); r.StatusCode != http.StatusSeeOther || !slices.Contains(caps(), plugins.CapTrustedSenders) {
		t.Fatalf("Turn on Trusted senders: %d, caps %v; want 303 and trusted_senders", r.StatusCode, caps())
	}
	if r := toggle("threads", "0"); r.StatusCode != http.StatusBadRequest || !slices.Contains(caps(), plugins.CapThreads) {
		t.Fatalf("Turn off Threads under Trusted senders: %d, caps %v; want 400, unchanged", r.StatusCode, caps())
	}
	if r := toggle("trusted-senders", "0"); r.StatusCode != http.StatusSeeOther || slices.Contains(caps(), plugins.CapTrustedSenders) {
		t.Fatalf("Turn off Trusted senders: %d, caps %v", r.StatusCode, caps())
	}
	if r := toggle("threads", "0"); r.StatusCode != http.StatusSeeOther || !slices.Equal(caps(), []plugins.Capability{plugins.CapMessages}) {
		t.Fatalf("Turn off Threads: %d, caps %v; want 303 and [messages]", r.StatusCode, caps())
	}
}
