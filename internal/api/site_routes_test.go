package api

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/siteroutes"
)

// TestTheLinkableRoutesAreTheServersOwn: the set a site-relative link may name
// (internal/siteroutes, installed by this package's init) is exactly the first
// segments siteRouteSegments derives from the routes the server registers —
// recorded here the way routes.golden is, so the set cannot drift from the
// route list in either direction. It holds the browser screens and none of
// the machine doors or the JSON API.
func TestTheLinkableRoutesAreTheServersOwn(t *testing.T) {
	routes := recordRoutes(t)
	want := siteRouteSegments(routes)
	slices.Sort(want)
	want = slices.Compact(want)
	got := siteroutes.Segments()
	if !slices.Equal(got, want) {
		t.Fatalf("the installed set is not the one the route list gives:\n got  %v\n want %v", got, want)
	}
	t.Logf("linkable first segments (%d): %s", len(got), strings.Join(got, " "))
	for _, must := range []string{"pages", "tasks", "agents", "s", "attention"} {
		if !siteroutes.Has(must) {
			t.Errorf("/%s is a browser route and is not linkable", must)
		}
	}
	for _, never := range []string{"api", "agent", "mcp", "llm", "connect", "runner", "readyz", "plugin", "{$}", ""} {
		if siteroutes.Has(never) {
			t.Errorf("/%s is linkable: it is the JSON API or a machine door", never)
		}
	}
	// Each segment is the first segment of at least one GET route the
	// server registers.
	for _, seg := range got {
		if !slices.ContainsFunc(routes, func(r string) bool {
			return strings.HasPrefix(r, "GET /"+seg+"/") || r == "GET /"+seg
		}) {
			t.Errorf("/%s is linkable but no GET route starts with it", seg)
		}
	}
}

// TestSiteRouteSegmentsFollowsTheBrowserListener: the derivation itself, over
// patterns the server does not register, so each exclusion is reached by a
// case no earlier rule takes.
func TestSiteRouteSegmentsFollowsTheBrowserListener(t *testing.T) {
	got := siteRouteSegments([]string{
		"GET /pages/{id}/view",  // a screen
		"POST /tasks/{id}",      // not a GET
		"GET /api/instance",     // the JSON API
		"GET /agent/connectors", // a machine prefix
		"GET /readyz",           // a doorless route the browser listener refuses
		"GET /{$}",              // the root
		"/llm/",                 // no method
	})
	if !slices.Equal(got, []string{"pages"}) {
		t.Errorf("derived %v, want [pages]", got)
	}
}

// TestAPluginDraftsWordsKeepTheirPathsAsText: a plugin's inbound message and
// an outbound draft's line are the venue's words (draftAttentionItem marks
// them upstreamText), so a /path in them is not linked to muster's on the
// ask card — while the same words in an agent's own ask are.
func TestAPluginDraftsWordsKeepTheirPathsAsText(t *testing.T) {
	now := time.Now()
	const md = "see [x](/pages/3/view)"
	pid := int64(4)
	venue := "[v](/pages/4/view)"
	inbound := draftAttentionItem(plugins.DraftCard{
		Draft:       plugins.Draft{ID: 1, Body: "reply", CreatedAt: now, ExpiresAt: now.Add(time.Hour)},
		Message:     plugins.Message{Sender: "someone", SenderVerified: true, Body: md},
		PluginLabel: "Mail",
	})
	outbound := draftAttentionItem(plugins.DraftCard{
		Draft:       plugins.Draft{ID: 2, Body: "post", CreatedAt: now, ExpiresAt: now.Add(time.Hour), PluginID: &pid, Venue: &venue},
		PluginLabel: "Social",
	})
	for _, c := range []struct{ where, href, literal string }{
		{"an inbound message", "/pages/3/view", "[x](/pages/3/view)"},
		{"an outbound draft's line", "/pages/4/view", "[v](/pages/4/view)"},
	} {
		it := inbound
		if c.where == "an outbound draft's line" {
			it = outbound
		}
		if !it.upstreamText {
			t.Errorf("%s: the item is not marked upstream text", c.where)
		}
		out := askFeedCardHTML(it, now)
		if strings.Contains(out, `href="`+c.href+`"`) {
			t.Errorf("%s: the venue's path %s became a link to muster", c.where, c.href)
		}
		if !strings.Contains(out, c.literal) {
			t.Errorf("%s: %s is not left as its literal text\n%s", c.where, c.literal, out)
		}
	}
	// Control: the same words in an agent's ask are muster's, and linked.
	ask := askFeedCardHTML(attentionItem{Kind: attentionKindAsk, Key: "a-1", Text: md, Since: now}, now)
	if !strings.Contains(ask, `href="/pages/3/view"`) {
		t.Errorf("control: an agent's ask does not link /pages/3/view\n%s", ask)
	}
}
