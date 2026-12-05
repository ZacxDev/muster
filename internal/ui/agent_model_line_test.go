package ui

import (
	"strings"
	"testing"

	"golang.org/x/net/html"

	"github.com/ZacxDev/muster/internal/agents"
)

// TestAnAgentHeaderShowsTheModelsNameAndHidesItsIdAndRepo (A8): a gateway
// agent's header draws its model's friendly name (the id's last part) as text,
// and NOT the model's full id, the picker or the repository: those are the
// model line's ⓘ (the exact id, copied whole, and the GitHub project) and the
// ⋯ menu's "Change model", which opens the picker in a popover outside the
// header. The fixture's vendor, model and repo are pairwise distinct, so a
// header that drew any one of them is caught by its own name.
func TestAnAgentHeaderShowsTheModelsNameAndHidesItsIdAndRepo(t *testing.T) {
	const (
		slug   = "openrouter/vendorqx/modelzk-9"
		friend = "modelzk-9"
		repo   = "acmeorg/sitepj"
	)
	v := AgentDetailView{ID: 7, Name: "keen-wren", Model: slug, Repo: repo, Card: AgentCardView{ID: 7, Name: "keen-wren"}}
	if headerFolded(v) {
		t.Fatal("fixture: a folded (claude-code) header has no model line")
	}
	doc := voDoc(t, renderString(t, agentDetailHeader(v)))
	headers := pinFind(doc, func(n *html.Node) bool { return n.Type == html.ElementNode && n.Data == "header" })
	if len(headers) != 1 {
		t.Fatalf("%d headers", len(headers))
	}
	// The header's own text, without the ⓘ sheet (whose text is the detail).
	var shown strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if v, _ := pinAttr(n, "id"); v == AgentModelSheetID || v == AgentMenuID {
			return
		}
		if n.Type == html.TextNode {
			shown.WriteString(n.Data + " ")
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(headers[0])
	for _, bad := range []string{"vendorqx", "acmeorg", "sitepj", "openrouter"} {
		if strings.Contains(shown.String(), bad) {
			t.Errorf("the header's top layer spells %q: %s", bad, shown.String())
		}
	}
	names := pinFind(headers[0], pinHas("data-agent-model-name"))
	if len(names) != 1 || nodeText(names[0]) != friend {
		t.Fatalf("the model line: %d names, %q", len(names), func() string {
			if len(names) == 0 {
				return ""
			}
			return nodeText(names[0])
		}())
	}
	for _, attr := range []string{"data-combobox", "data-combobox-input"} {
		if n := len(pinFind(headers[0], pinHas(attr))); n != 0 {
			t.Errorf("the header still holds the picker ([%s] ×%d)", attr, n)
		}
	}
	// The ⓘ: the exact id as its code, the repo in its detail.
	sheets := pinFind(headers[0], func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == AgentModelSheetID })
	if len(sheets) != 1 {
		t.Fatalf("%d model ⓘ sheets in the header", len(sheets))
	}
	// Its trigger is a 44×44 box of its own (e2e layout.spec measures the box).
	opens := pinFind(headers[0], func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == AgentModelSheetID+"-open" })
	if len(opens) != 1 {
		t.Fatal("no model ⓘ trigger")
	}
	if cls, _ := pinAttr(opens[0], "class"); !strings.Contains(" "+cls+" ", " h-11 ") || !strings.Contains(" "+cls+" ", " w-11 ") {
		t.Errorf("the model ⓘ is not a 44×44 box: %q", cls)
	}
	code := pinFind(sheets[0], pinHas("data-info-code"))
	if len(code) != 1 || nodeText(code[0]) != slug {
		t.Errorf("the ⓘ's code is not the exact model id")
	}
	if r := pinFind(sheets[0], pinHas("data-agent-model-repo")); len(r) != 1 || !strings.Contains(nodeText(r[0]), repo) {
		t.Errorf("the ⓘ does not name the GitHub project")
	}
	// The ⋯ menu's Change model opens the picker's popover.
	items := pinFind(headers[0], func(n *html.Node) bool { v, _ := pinAttr(n, "data-agent-action"); return v == "model" })
	if len(items) != 1 {
		t.Fatalf("%d Change model items in the ⋯ menu", len(items))
	}
	if v, _ := pinAttr(items[0], "popovertarget"); v != AgentModelID {
		t.Errorf("Change model opens %q", v)
	}
	if !insidePopover(items[0]) {
		t.Error("Change model is not inside the ⋯ menu")
	}
	// The picker: in its popover, posting the FULL id.
	pop := voDoc(t, renderString(t, agentModelPopover(v)))
	p := pinFind(pop, func(n *html.Node) bool { v, _ := pinAttr(n, "id"); return v == AgentModelID })
	if len(p) != 1 {
		t.Fatal("no model popover")
	}
	if v, _ := pinAttr(p[0], "popover"); v != "auto" {
		t.Errorf("the picker is popover=%q", v)
	}
	forms := pinFind(p[0], func(n *html.Node) bool { v, _ := pinAttr(n, "hx-post"); return v == "/agents/7/model" })
	if len(forms) != 1 {
		t.Fatal("the picker does not post to the model route")
	}
	hidden := pinFind(forms[0], pinHas("data-combobox-hidden"))
	if len(hidden) != 1 {
		t.Fatal("no hidden model field")
	}
	if v, _ := pinAttr(hidden[0], "value"); v != slug {
		t.Errorf("the picker submits %q, want the full id", v)
	}
}

// TestAgentModelFriendlyIsTheIdsLastPart pins the friendly name literally.
func TestAgentModelFriendlyIsTheIdsLastPart(t *testing.T) {
	for in, want := range map[string]string{
		"openrouter/vendorqx/modelzk-9": "modelzk-9",
		"vendorqx/modelzk-9":            "modelzk-9",
		"modelzk-9":                     "modelzk-9",
	} {
		if got := agentModelFriendly(in); got != want {
			t.Errorf("agentModelFriendly(%q) = %q, want %q", in, got, want)
		}
	}
	if got := agentModelFriendly(""); got == "" {
		t.Error("an unset model has no name")
	}
}

// TestPickingTheDefaultModelRewritesTheHeaderAndTheInfo (audit follow-up to
// A8): the picker's after-request writes the header's name AND the ⓘ's id
// from the HIDDEN value (the full id), and for an empty value — the server
// default picked — from the form's own data-model-default-name/-code, which
// the server fills with agentModelFriendly("") and the default model's id. A
// script that only acted on a non-empty value left the ⓘ on the old model.
func TestPickingTheDefaultModelRewritesTheHeaderAndTheInfo(t *testing.T) {
	v := AgentDetailView{ID: 7, Name: "keen-wren", Model: "vendorqx/modelzk-9", Card: AgentCardView{ID: 7}}
	doc := voDoc(t, renderString(t, agentModelPopover(v)))
	forms := pinFind(doc, func(n *html.Node) bool { v, _ := pinAttr(n, "hx-post"); return v == "/agents/7/model" })
	if len(forms) != 1 {
		t.Fatal("no model form")
	}
	f := forms[0]
	name, okN := pinAttr(f, "data-model-default-name")
	code, okC := pinAttr(f, "data-model-default-code")
	if !okN || name != agentModelFriendly("") || name == "" {
		t.Errorf("data-model-default-name = %q (present %v), want %q", name, okN, agentModelFriendly(""))
	}
	if !okC || code != agents.DefaultModelOption() {
		t.Errorf("data-model-default-code = %q (present %v), want the default model's id %q", code, okC, agents.DefaultModelOption())
	}
	js, _ := pinAttr(f, "hx-on::after-request")
	for _, want := range []string{
		"data-model-default-name", "data-model-default-code", // the empty value's words
		"[data-combobox-hidden]", // read the full id, not the visible label
		"n.textContent=v?v.split('/').pop():",
		"c.textContent=v||",
	} {
		if !strings.Contains(js, want) {
			t.Errorf("the after-request lacks %q:\n%s", want, js)
		}
	}
	for _, bad := range []string{"if(c&&h&&h.value)", "if(n&&i&&i.value)"} {
		if strings.Contains(js, bad) {
			t.Errorf("the after-request still skips an empty value (%s)", bad)
		}
	}
}
