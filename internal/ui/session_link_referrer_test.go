package ui

import (
	"strings"
	"testing"
	"time"
)

// A page's referrer policy is its Referrer-Policy header AND any
// <meta name="referrer">, the meta tag winning: a header-only check passed
// while a guest's answers were still refused, because this meta tag set
// no-referrer on the guest's page too. A link holder's page (/w/{token})
// keeps no-referrer; a full-access grant's page (/shared/{id}) carries no
// token and must not set it, or its form POSTs send `Origin: null`.
func TestSessionLinkPageReferrerMeta(t *testing.T) {
	const meta = `<meta name="referrer" content="no-referrer">`
	render := func(full bool) string {
		var b strings.Builder
		v := SessionLinkView{Title: "t", Until: time.Now().Add(time.Hour), Self: "/x", ViewWS: "/x/ws", Full: full}
		if err := SessionLinkPage(v).Render(&b); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	if got := strings.Count(render(false), meta); got != 1 {
		t.Errorf("a link holder's page has %d no-referrer meta tag(s); want 1", got)
	}
	guest := render(true)
	if strings.Contains(guest, `name="referrer"`) {
		t.Errorf("a full-access guest's page sets a referrer meta tag; want none (the header's same-origin):\n%s", guest[:min(len(guest), 600)])
	}
}
