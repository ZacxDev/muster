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
// go upstream — keeps a site-relative path as text, because /owner/repo/pull/3
// names a page of THAT site and muster would open its own page of that path.
// The same markdown on muster's own surfaces (a page, chat, a task's own body)
// is a link. An http(s) link in upstream text is still a link.
func TestAnUpstreamsPathIsNotLinkedButMustersIs(t *testing.T) {
	const md = "see [x](/owner/repo/pull/3)"
	const literal = "[x](/owner/repo/pull/3)"
	anchor := relAnchor("/owner/repo/pull/3", "x")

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

	// A referenced task's card: upstream body, an upstream comment and a
	// queued write, each a distinct path so each surface is checked alone.
	now := time.Now()
	n := notes.Note{ID: 42, Title: "t", Body: "body [b](/owner/repo/issues/1)", Status: notes.StatusInProgress, UpdatedAt: now,
		Ref: &notes.Reference{Key: "tracker:1", PluginID: 3, SyncedAt: now,
			Snapshot: notes.RefSnapshot{Title: "t", Status: notes.StatusInProgress, UpdatedAt: now,
				Comments: []notes.RefComment{{ID: "c1", Author: "someone", Body: md + " and [h](https://example.com/h)", CreatedAt: now}}}}}
	writes := []notes.RefWrite{{ID: 7, NoteID: 42, Kind: notes.RefWriteComment, Body: "reply [w](/owner/repo/pull/9)", Author: "user", State: notes.RefWritePending}}
	var b bytes.Buffer
	if err := RenderNoteCard(&b, TaskCardView{Note: n, Detail: true, RefWrites: writes}); err != nil {
		t.Fatal(err)
	}
	card := b.String()
	for _, c := range []struct{ where, literal, href string }{
		{"an upstream comment", literal, "/owner/repo/pull/3"},
		{"a referenced task's upstream body", "[b](/owner/repo/issues/1)", "/owner/repo/issues/1"},
		{"a write queued to go upstream", "[w](/owner/repo/pull/9)", "/owner/repo/pull/9"},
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
	if strings.Contains(m.String(), `href="/owner/repo/issues/1"`) || !strings.Contains(m.String(), "[b](/owner/repo/issues/1)") {
		t.Errorf("the task modal linked a referenced task's upstream path\n%s", m.String())
	}
}
