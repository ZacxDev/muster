package api

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// layoutWall is a 260-word markdown block with no heading, list, table or
// quote: a wall to the layout check (ui.PageLayoutNotes).
func layoutWall() string { return strings.TrimSpace(strings.Repeat("word ", 260)) }

// TestThePageNotesCarryTheLayoutNotes: withPageNotes, the one answer page_create,
// page_update, officer_page_publish and the publish API build their result
// with, carries layout_notes for a wall of text beside the other checks, and
// none for a version with nothing to say.
func TestThePageNotesCarryTheLayoutNotes(t *testing.T) {
	out := withPageNotes(map[string]any{"page_id": 1}, []pages.Block{
		{Type: pages.BlockQuestion, ID: "q", Label: "Q"},
		{Type: pages.BlockMarkdown, Text: layoutWall()},
	})
	want := []string{"blocks[1] (markdown): a 260-word wall: break it up with headings or lists, lead with a callout or stats, or move detail into sections."}
	if got, _ := out["layout_notes"].([]string); !reflect.DeepEqual(got, want) {
		t.Errorf("layout_notes:\n got  %q\n want %q", out["layout_notes"], want)
	}
	clean := withPageNotes(map[string]any{}, []pages.Block{{Type: pages.BlockCallout, Tone: pages.CalloutInfo, Text: "Short."}})
	if _, ok := clean["layout_notes"]; ok {
		t.Errorf("a version with nothing to say has layout_notes: %v", clean["layout_notes"])
	}
}

// TestThePageToolsOfferTheDisplayBlocks: the blocks schema every page writer
// (page_create, page_update, officer_page_publish) takes names the three
// display blocks and their fields, and its description says how to make a
// page scannable (the guide is said there once, for every writer).
func TestThePageToolsOfferTheDisplayBlocks(t *testing.T) {
	s := pageBlocksSchema()
	props := s["items"].(map[string]any)["properties"].(map[string]any)
	types := props["type"].(map[string]any)["enum"].([]string)
	for _, want := range []string{pages.BlockCallout, pages.BlockStats, pages.BlockSections} {
		if !contains(types, want) {
			t.Errorf("the type enum %q lacks %q", types, want)
		}
	}
	if got := props["tone"].(map[string]any)["enum"].([]string); !reflect.DeepEqual(got, []string{"info", "success", "warning", "danger"}) {
		t.Errorf("a callout's tones: %q", got)
	}
	if _, ok := props["title"]; !ok {
		t.Error("no block-level title (a callout's)")
	}
	item := props["items"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	for _, f := range []string{"value", "label", "change", "tone", "title", "text", "open"} {
		if _, ok := item[f]; !ok {
			t.Errorf("an item has no %q (the items refuse any other field)", f)
		}
	}
	if got := props["layout"].(map[string]any)["enum"].([]string); !contains(got, pages.StatsList) {
		t.Errorf("layout %q lacks list", got)
	}
	desc := s["description"].(string)
	for _, want := range []string{`{type:"callout", tone, title?, text}`, `{type:"stats", label?, items:[{value, label, change?, tone?}], layout?}`,
		`{type:"sections", items:[{title, text, open?}]}`, "Make it scannable: lead with the takeaway", "layout_notes"} {
		if !strings.Contains(desc, want) {
			t.Errorf("the blocks' description lacks %q", want)
		}
	}
	for _, d := range pageToolDefs() {
		if (d.Name == pageCreateTool || d.Name == pageUpdateTool) && strings.Contains(d.Description, "scannable") {
			t.Errorf("%s's description repeats the blocks' scannable guide", d.Name)
		}
	}
	if !strings.Contains(officerPageToolDef().Description, "callout, stats, sections") {
		t.Error("officer_page_publish does not name the display blocks")
	}
}
