package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// lowestCommonAncestor is the innermost element holding both a and b.
func lowestCommonAncestor(a, b *html.Node) *html.Node {
	seen := map[*html.Node]bool{}
	for p := a; p != nil; p = p.Parent {
		seen[p] = true
	}
	for p := b; p != nil; p = p.Parent {
		if seen[p] && p.Type == html.ElementNode {
			return p
		}
	}
	return nil
}

// TestTheChiefHeaderHasTheInfoAndTheContextChip: a chief's chat page's header
// holds, in the ROW its ⋯ is in, the mirrored session's two header controls —
// an ⓘ (an InfoSheet: a button that opens its dialog popover) and the context
// chip's slot, loading THIS chat's readout on load and on a turn's or reply's
// event into itself, hidden while empty, with its popover drawn beside it —
// for a claude-code chief (the one folded row) and a gateway chief (its second
// row) on each of its three kinds of chat. The ⋯ menu carries no context line,
// the sessions bar under the header no longer loads one (one readout on the
// page), and a worker's page and the chief panel's header-less surface draw
// neither.
//
// Asserted by ids and roles, never by words. RED at the base (origin/main):
// the header had no ⓘ and no chip; the readout was the bar's meter.
func TestTheChiefHeaderHasTheInfoAndTheContextChip(t *testing.T) {
	for _, kind := range []string{"claude-code", "gateway"} {
		for _, c := range chiefKinds {
			v := chiefChatView(ChatSurfacePage, c.bar, []SessionView{{ID: c.bar.SessionID, Active: true}})
			v.Kind = kind
			v.Card = AgentCardView{ID: 42, Name: "chiefy", IsChief: true}
			name := kind + " " + c.kind
			head := renderString(t, agentDetailHeader(v))
			doc := parseFragment(t, head)

			info := byID(doc, "chief-chat-info-open")
			if info == nil || info.Data != "button" || attrOf(info, "popovertarget") != "chief-chat-info" || attrOf(info, "aria-haspopup") != "dialog" {
				t.Errorf("%s: no ⓘ button opening #chief-chat-info", name)
			}
			if sheet := byID(doc, "chief-chat-info"); sheet == nil || attrOf(sheet, "popover") != "auto" || attrOf(sheet, "role") != "dialog" {
				t.Errorf("%s: the ⓘ's sheet is not a dialog popover", name)
			}
			slot := byID(doc, "chief-context")
			if slot == nil {
				t.Errorf("%s: no context chip slot in the header", name)
			} else if trig := attrOf(slot, "hx-trigger"); attrOf(slot, "hx-get") != ChiefContextPath("chiefy", c.bar.SessionID) || attrOf(slot, "hx-target") != "this" ||
				attrOf(slot, "hx-swap") != "innerHTML" || !strings.HasPrefix(trig, "load, ") ||
				!strings.Contains(trig, `sse:chat.turn[JSON.parse(detail.data).id==="chiefy"] from:body`) ||
				!strings.Contains(trig, `sse:chat.reply[JSON.parse(detail.data).id==="chiefy"] from:body`) || !nodeHasClass(slot, "empty:hidden") {
				t.Errorf("%s: the slot does not load its own chat's chip into itself: %s", name, htmlOf(t, slot))
			}
			if pop := byID(doc, "chief-context-detail"); pop == nil || attrOf(pop, "popover") != "auto" || attrOf(pop, "role") != "dialog" {
				t.Errorf("%s: no chip popover beside the slot", name)
			}
			// In the row the ⋯ is in: the folded header's one row, a gateway
			// header's second.
			menu := byID(doc, "agent-actions-open")
			if menu == nil {
				t.Fatalf("%s: no ⋯", name)
			}
			for _, n := range []*html.Node{info, slot} {
				if n == nil {
					continue // reported above
				}
				row := lowestCommonAncestor(menu, n)
				if row == nil || row.Data != "div" || !nodeHasClass(row, "flex") || !nodeHasClass(row, "items-center") {
					t.Errorf("%s: #%s is not in the ⋯'s row", name, attrOf(n, "id"))
				}
			}
			// The chip on the side that moves nothing when it loads: before the
			// ⓘ in the folded row (packed at its end), after it in a gateway
			// header's second row (packed at its start).
			if i, s := strings.Index(head, `id="chief-chat-info-open"`), strings.Index(head, `id="chief-context"`); i >= 0 && s >= 0 {
				if chipFirst := s < i; chipFirst != (kind == "claude-code") {
					t.Errorf("%s: the chip is drawn before the ⓘ: %v, want %v", name, chipFirst, kind == "claude-code")
				}
			}
			if strings.Contains(head, "data-chief-memory") {
				t.Errorf("%s: the ⋯ menu carries a context line", name)
			}
			if strip := renderString(t, chiefPageStrip(v)); strings.Contains(strip, "/chat-context") {
				t.Errorf("%s: the sessions bar still loads a context readout (two on the page)", name)
			}
		}
		w := renderString(t, AgentDetailPage(AgentDetailView{ID: 3, Name: "w", Kind: kind, Card: AgentCardView{ID: 3, Name: "w"}}, Features{}))
		if strings.Contains(w, "/chat-context") || strings.Contains(w, `id="chief-chat-info`) {
			t.Errorf("%s: a worker's page has the chief's ⓘ or chip", kind)
		}
	}
}
