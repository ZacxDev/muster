package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/notes"
)

// TestAnUpstreamsPathIsNotLinkedButMustersIs: text written for ANOTHER site
// — a referenced task's upstream comments, its synced body, a write queued to
// go upstream, a plugin's message or draft on an ask card — keeps a
// site-relative path as text, even one that spells a muster route
// (/pages/3/view): it names a page of THAT site.
// The same markdown on muster's own surfaces (a page, chat, a task's own body)
// is a link. An http(s) link in upstream text is still a link.
func TestAnUpstreamsPathIsNotLinkedButMustersIs(t *testing.T) {
	const md = "see [x](/pages/3/view)"
	const literal = "[x](/pages/3/view)"
	anchor := relAnchor("/pages/3/view", "x")

	// Muster's own surfaces: a link.
	for where, out := range map[string]string{
		"a page (MarkdownHTML)": MarkdownHTML(md),
		"chat":                  ChatMessageHTML("assistant", md),
		"an ask":                AskTextHTML(md),
		"an unreferenced task's body": func() string {
			var b bytes.Buffer
			_ = taskBodyMarkdown(md, false).Render(&b)
			return b.String()
		}(),
	} {
		if !strings.Contains(out, anchor) {
			t.Errorf("%s: a site-relative path is not linked\n%s", where, out)
		}
	}

	// A plugin's message or draft on an ask card (internal/api
	// draftAttentionItem: TestAPluginDraftsWordsKeepTheirPathsAsText).
	if out := AskTextUpstreamHTML(md); strings.Contains(out, `href="/pages/3/view"`) || !strings.Contains(out, literal) {
		t.Errorf("upstream ask text: the upstream's path became a link to muster\n%s", out)
	}

	// A referenced task's card: upstream body, an upstream comment and a
	// queued write, each a distinct path so each surface is checked alone.
	now := time.Now()
	n := notes.Note{ID: 42, Title: "t", Body: "body [b](/tasks/1)", Status: notes.StatusInProgress, UpdatedAt: now,
		Ref: &notes.Reference{Key: "tracker:1", PluginID: 3, SyncedAt: now,
			Snapshot: notes.RefSnapshot{Title: "t", Status: notes.StatusInProgress, UpdatedAt: now,
				Comments: []notes.RefComment{{ID: "c1", Author: "someone", Body: md + " and [h](https://example.com/h)", CreatedAt: now}}}}}
	writes := []notes.RefWrite{{ID: 7, NoteID: 42, Kind: notes.RefWriteComment, Body: "reply [w](/agents/9)", Author: "user", State: notes.RefWritePending}}
	var b bytes.Buffer
	if err := RenderNoteCard(&b, TaskCardView{Note: n, Detail: true, RefWrites: writes}); err != nil {
		t.Fatal(err)
	}
	card := b.String()
	for _, c := range []struct{ where, literal, href string }{
		{"an upstream comment", literal, "/pages/3/view"},
		{"a referenced task's upstream body", "[b](/tasks/1)", "/tasks/1"},
		{"a write queued to go upstream", "[w](/agents/9)", "/agents/9"},
	} {
		if strings.Contains(card, `href="`+c.href+`"`) {
			t.Errorf("%s: the upstream's path %s became a link to muster", c.where, c.href)
		}
		if !strings.Contains(card, c.literal) {
			t.Errorf("%s: %s is not left as its literal text", c.where, c.literal)
		}
	}
	if !strings.Contains(card, relAnchor("https://example.com/h", "h")) {
		t.Error("an upstream comment's https link is no longer a link")
	}

	// The task modal (opened from an agent's chat header) draws the same body.
	var m bytes.Buffer
	if err := RenderTaskModal(&m, TaskModalView{ID: 42, Body: n.Body, UpstreamBody: true}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(m.String(), `href="/tasks/1"`) || !strings.Contains(m.String(), "[b](/tasks/1)") {
		t.Errorf("the task modal linked a referenced task's upstream path\n%s", m.String())
	}
}
