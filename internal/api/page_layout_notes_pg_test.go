package api

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
)

// TestThePageWritersAnswerTheLayoutCheck: page_create and the publish API
// (POST /api/pages/{id}/versions) answer a version that is a wall of text
// with layout_notes, naming the block, and still publish it; a version led by
// a callout and stats, its detail in sections, carries no layout_notes.
func TestThePageWritersAnswerTheLayoutCheck(t *testing.T) {
	f := newPageFixture(t)
	withPersonalTokens(f)
	wall := "blocks[0] (markdown): a 260-word wall: break it up with headings or lists, lead with a callout or stats, or move detail into sections."
	notes := func(v any) []string {
		var got []string
		raw, _ := json.Marshal(v)
		_ = json.Unmarshal(raw, &got)
		return got
	}

	created := f.tool(t, f.agent, pageCreateTool, map[string]any{"title": "Layout check",
		"blocks": []map[string]any{{"type": "markdown", "text": layoutWall()}}})
	id := pnum(created["page_id"])
	if id <= 0 || pnum(created["version"]) != 1 {
		t.Fatalf("page_create: %v", created)
	}
	if got := notes(created["layout_notes"]); !reflect.DeepEqual(got, []string{wall}) {
		t.Errorf("page_create layout_notes:\n got  %q\n want %q", got, []string{wall})
	}

	tok := pageBearer(mintPersonalToken(t, f.connFixture, f.owner))
	w, _ := f.publish(t, id, mdBody(layoutWall(), ""), tok)
	var a map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("the publish: %d %q", w.Code, w.Body.String())
	}
	if got := notes(a["layout_notes"]); !reflect.DeepEqual(got, []string{wall}) {
		t.Errorf("the publish API's layout_notes:\n got  %q\n want %q", got, []string{wall})
	}

	display := `[{"type":"callout","tone":"success","title":"Shipped","text":"It works."},` +
		`{"type":"stats","items":[{"value":"42","label":"Signups","change":"+3","tone":"good"}]},` +
		`{"type":"sections","items":[{"title":"Full log","text":"` + layoutWall() + `","open":true}]}]`
	clean := f.tool(t, f.agent, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(display)})
	if pnum(clean["version"]) != 3 {
		t.Fatalf("page_update: %v", clean)
	}
	if _, ok := clean["layout_notes"]; ok {
		t.Errorf("a well-made version has layout_notes: %v", clean["layout_notes"])
	}
}
