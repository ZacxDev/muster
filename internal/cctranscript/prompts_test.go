package cctranscript

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func jsonLine(t *testing.T, m map[string]any) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// Prompts names every prompt in the WHOLE file by its place — the offset just
// past its line, the Line a reader gives its event — with its first line, and
// nothing that is not a prompt: not a reply, a tool result, a harness notice,
// a subagent's prompt or injected context. A slash command is the human's
// "/name args", and a trailing line the CLI is still writing is not read.
func TestPromptsIndexesEveryPromptInTheFile(t *testing.T) {
	user := func(content any, extra map[string]any) string {
		m := map[string]any{"type": "user", "promptId": "p", "message": map[string]any{"role": "user", "content": content}}
		for k, v := range extra {
			m[k] = v
		}
		return jsonLine(t, m)
	}
	recs := []struct {
		line string
		want string // "" = not a prompt
	}{
		{user("first question", nil), "first question"},
		{jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "a reply"}}}}), ""},
		{user([]any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "out"}}, nil), ""},
		{user("<task-notification><status>completed</status><summary>done</summary></task-notification>", map[string]any{"origin": map[string]any{"kind": "task-notification"}}), ""},
		{user("<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args>sonnet</command-args>", nil), "/model sonnet"},
		{user("a subagent's prompt", map[string]any{"isSidechain": true}), ""},
		{user("injected context", map[string]any{"isMeta": true}), ""},
		{user("\n   \n  the second, multi-line\nand its body", nil), "the second, multi-line"},
		{user([]any{map[string]any{"type": "text", "text": "a prompt with an image"}, map[string]any{"type": "image"}}, nil), "a prompt with an image"},
		{user("mentions \"tool_result\" and \"user\" in its text", nil), `mentions "tool_result" and "user" in its text`},
		{user(strings.Repeat("w", 600), nil), strings.Repeat("w", MaxPromptRefText-len("…")) + "…"},
	}
	var file string
	var want []PromptRef
	for _, r := range recs {
		start := int64(len(file))
		file += r.line
		if r.want != "" {
			want = append(want, PromptRef{Line: int64(len(file)), Text: r.want, Start: start})
		}
	}
	whole := file
	file += strings.TrimSuffix(user("still being written", nil), "\n")

	got, err := Prompts(strings.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts:\n got %+v\nwant %+v", got, want)
	}
	// The seam: a reader's prompt events are named by the very same places.
	evs, _, err := ReadEvents(strings.NewReader(whole), 0, int64(len(whole)), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var places []int64
	for _, ev := range evs {
		if ev.Kind == KindPrompt {
			places = append(places, ev.Line)
		}
	}
	var wantPlaces []int64
	for _, w := range want {
		wantPlaces = append(wantPlaces, w.Line)
	}
	if !reflect.DeepEqual(places, wantPlaces) {
		t.Fatalf("reader places %v, index places %v", places, wantPlaces)
	}
}

// A line longer than the scanner's own buffer is read whole (a prompt with a
// large pasted body is still a prompt), and one past maxPromptLine is scanned
// past without being decoded — the prompts after it are still found, at the
// right places.
func TestPromptsReadsLongLinesAndSkipsHugeOnes(t *testing.T) {
	big := jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"content": "big one\n" + strings.Repeat("b", 200<<10)}})
	huge := jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"content": strings.Repeat("h", maxPromptLine)}})
	after := jsonLine(t, map[string]any{"type": "user", "message": map[string]any{"content": "after"}})
	file := big + huge + after
	got, err := Prompts(bytes.NewReader([]byte(file)), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	want := []PromptRef{{Line: int64(len(big)), Text: "big one"}, {Line: int64(len(file)), Text: "after", Start: int64(len(big) + len(huge))}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts %+v, want %+v", got, want)
	}
}

// TestAPromptRefNamesWhereItsRecordStartsAndWhenItWasWritten: each ref's Start
// is the offset its record begins at — a read resumed there opens on that very
// prompt, its WHOLE text included, which Line (already past the record) cannot
// give — and At is the record's own timestamp. Measured at the file's first
// line (Start 0), after a reply, and after a line longer than the reader's
// 64 KiB buffer (the ErrBufferFull path), whose length must not leak into the
// next ref's Start (the reply line here).
func TestAPromptRefNamesWhereItsRecordStartsAndWhenItWasWritten(t *testing.T) {
	user := func(text, ts string) string {
		return jsonLine(t, map[string]any{"type": "user", "timestamp": ts, "message": map[string]any{"role": "user", "content": text}})
	}
	reply := jsonLine(t, map[string]any{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": strings.Repeat("r", 100<<10)}}}})
	longPrompt := "a long one\n" + strings.Repeat("x", 20<<10)
	lines := []string{
		user("first\nsecond line of the first", "2000-01-01T00:00:01Z"),
		reply,
		user(longPrompt, "2000-01-01T00:00:02.5Z"),
		user("after the long one", "2000-01-01T00:00:03Z"),
	}
	var file string
	var starts []int64
	for _, l := range lines {
		starts = append(starts, int64(len(file)))
		file += l
	}
	got, err := Prompts(strings.NewReader(file), int64(len(file)))
	if err != nil {
		t.Fatal(err)
	}
	want := []PromptRef{
		{Line: starts[1], Text: "first", Start: 0, At: 946684801000},
		{Line: starts[3], Text: "a long one", Start: starts[2], At: 946684802500},
		{Line: int64(len(file)), Text: "after the long one", Start: starts[3], At: 946684803000},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("prompts:\n got %+v\nwant %+v", got, want)
	}
	// The seam: a read from each Start opens on its prompt, whole.
	for i, r := range got {
		evs, _, err := ReadEvents(strings.NewReader(file), r.Start, int64(len(file)), 1<<20)
		if err != nil || len(evs) == 0 {
			t.Fatalf("read from %d: %v %v", r.Start, evs, err)
		}
		if evs[0].Kind != KindPrompt || evs[0].Line != r.Line {
			t.Fatalf("ref %d: a read from its Start opens on %+v, want its prompt at line %d", i, evs[0], r.Line)
		}
	}
	if evs, _, _ := ReadEvents(strings.NewReader(file), got[1].Start, int64(len(file)), 1<<20); evs[0].Text != longPrompt {
		t.Fatalf("the long prompt read from its Start is %d bytes, want its whole %d", len(evs[0].Text), len(longPrompt))
	}
}
