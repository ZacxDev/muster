package agents

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestPartCollectorOrdersPartsByArrival asserts the collector reconstructs a
// turn's ordered parts from the stream: text deltas accumulate into a segment
// that flushes at each tool boundary, so text→tool→text yields three parts in
// arrival order. 'user'/'done' are ignored (persisted separately / not a part).
func TestPartCollectorOrdersPartsByArrival(t *testing.T) {
	// A clock that never moves: the call's result is timed at the floor, 1 ms.
	still := time.Unix(1_000_000, 0)
	pc := &PartCollector{Now: func() time.Time { return still }}
	for _, ev := range []StreamEvent{
		{Kind: "user", Text: "hi"}, // ignored (persisted separately)
		{Kind: "text", Text: "let me "},
		{Kind: "text", Text: "check"},
		{Kind: "tool_call", ToolID: "c1", ToolName: "run", ToolArgs: `{"x":1}`},
		{Kind: "tool_result", ToolID: "c1", ToolName: "run", ToolOK: true, ToolOutput: "ok"},
		{Kind: "text", Text: "done"},
		{Kind: "done"},
	} {
		pc.Observe(ev)
	}
	want := []TurnPart{
		{Kind: "text", Content: "let me check"},
		{Kind: "tool_call", ToolID: "c1", ToolName: "run", Content: `{"x":1}`},
		{Kind: "tool_result", ToolID: "c1", ToolName: "run", ToolOK: true, Content: "ok", ToolMS: 1},
		{Kind: "text", Content: "done"},
	}
	if got := pc.Parts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("parts =\n  %+v\nwant\n  %+v", got, want)
	}
}

// TestPartCollectorTimesEachToolCall: each tool_result carries the time from
// its OWN call's event to its own, by the collector's clock — with two calls
// in flight at once (Claude Code issues parallel calls before any result) each
// result is timed against its own call; a result whose call the turn never
// carried is not timed (0); a result in the same instant as its call is 1 ms,
// never 0 (0 means "not measured").
//
// RED on main: no part carries a time. RED by mutation: timing against the
// turn's first call (c2 reads 5.2 s), against the previous event (c1 reads
// 106.8 s), against the most recently started open call (c4 reads 4 s), or
// dropping the 1 ms floor (c3 reads 0).
func TestPartCollectorTimesEachToolCall(t *testing.T) {
	at := time.Unix(2_000_000, 0)
	pc := &PartCollector{Now: func() time.Time { return at }}
	step := func(d time.Duration, ev StreamEvent) {
		at = at.Add(d)
		pc.Observe(ev)
	}
	step(0, StreamEvent{Kind: "tool_call", ToolID: "c1", ToolName: "mcp__muster__focus_search"})
	step(2*time.Second, StreamEvent{Kind: "tool_call", ToolID: "c2", ToolName: "mcp__muster__fleet_list"})
	step(3200*time.Millisecond, StreamEvent{Kind: "tool_result", ToolID: "c2", ToolName: "mcp__muster__fleet_list", ToolOK: true})
	step(106800*time.Millisecond, StreamEvent{Kind: "tool_result", ToolID: "c1", ToolName: "mcp__muster__focus_search", ToolOK: true})
	step(time.Second, StreamEvent{Kind: "tool_result", ToolID: "orphan", ToolName: "x", ToolOK: true})
	step(time.Second, StreamEvent{Kind: "tool_call", ToolID: "c3", ToolName: "y"})
	step(0, StreamEvent{Kind: "tool_result", ToolID: "c3", ToolName: "y", ToolOK: true})
	// The earlier call's result first, while the later call is still open.
	step(time.Second, StreamEvent{Kind: "tool_call", ToolID: "c4", ToolName: "z"})
	step(time.Second, StreamEvent{Kind: "tool_call", ToolID: "c5", ToolName: "z"})
	step(4*time.Second, StreamEvent{Kind: "tool_result", ToolID: "c4", ToolName: "z", ToolOK: true})
	step(2*time.Second, StreamEvent{Kind: "tool_result", ToolID: "c5", ToolName: "z", ToolOK: true})
	got := map[string]int64{}
	for _, p := range pc.Parts() {
		if p.Kind == "tool_result" {
			got[p.ToolID] = p.ToolMS
		}
	}
	want := map[string]int64{"c1": 112000, "c2": 3200, "orphan": 0, "c3": 1, "c4": 5000, "c5": 6000}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tool_result ToolMS = %v, want %v", got, want)
	}
}

// TestARuntimesToolCallIsTimedFromItsTranscriptNotTheStream: a ccd-style
// batch — the runtime writes the whole turn at its end, so each native tool
// item's call and result arrive back to back while the collector's clock
// moves on its own — is timed from the item's transcript times: 90 s for the
// first call, whatever the stream's gaps; a call with no times (opencode's)
// is not timed (0, stored NULL), never the stream's 1 ms.
//
// RED on bd158284c: both read 7000 (the collector's clock, which moves 7 s per
// read, timing the stream's back-to-back events). RED by mutation: the
// collector's own clock used for a native call.
func TestARuntimesToolCallIsTimedFromItsTranscriptNotTheStream(t *testing.T) {
	const batch = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"status\":\"in_progress\",\"output\":[]}}\n\n" +
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":" +
		"{\"type\":\"native_tool_call\",\"id\":\"ntc_a\",\"call_id\":\"a\",\"name\":\"mcp__hq__call_agent_wait\",\"arguments\":\"{}\"," +
		"\"status\":\"completed\",\"output\":\"pending\",\"started_at\":946684800000,\"ended_at\":946684890000}}\n\n" +
		"event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":1,\"item\":" +
		"{\"type\":\"native_tool_call\",\"id\":\"ntc_b\",\"call_id\":\"b\",\"name\":\"bash\",\"arguments\":\"{}\",\"status\":\"completed\"}}\n\n" +
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[]}}\n\n"
	at := time.Unix(3_000_000, 0)
	pc := &PartCollector{Now: func() time.Time { at = at.Add(7 * time.Second); return at }}
	if _, err := parseResponsesSSE(strings.NewReader(batch), pc.Observe); err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, p := range pc.Parts() {
		if p.Kind == "tool_result" {
			got[p.ToolID] = p.ToolMS
		}
	}
	if want := map[string]int64{"a": 90000, "b": 0}; !reflect.DeepEqual(got, want) {
		t.Fatalf("tool_result ToolMS = %v, want %v", got, want)
	}
}

// TestPartCollectorSkipsEmptyText asserts a whitespace-only / empty text segment
// is not persisted as a part (no empty bubbles), and thinking flushes pending
// text without creating a part of its own.
func TestPartCollectorSkipsEmptyText(t *testing.T) {
	pc := &PartCollector{}
	pc.Observe(StreamEvent{Kind: "text", Text: "   "})
	pc.Observe(StreamEvent{Kind: "thinking", Text: "hmm"})
	pc.Observe(StreamEvent{Kind: "text", Text: ""})
	if got := pc.Parts(); len(got) != 0 {
		t.Fatalf("whitespace/empty text should yield no parts, got %+v", got)
	}
}

// TestPartCollectorDropsSentinelReply asserts a gateway "no reply" sentinel is not
// persisted as a text part (so it never shows as a noise bubble), while a real
// reply in the same turn is kept.
func TestPartCollectorDropsSentinelReply(t *testing.T) {
	for _, s := range []string{"NO_REPLY", "NO_REPL", " no reply ", "(NO REPLY)"} {
		pc := &PartCollector{}
		pc.Observe(StreamEvent{Kind: "text", Text: s})
		if got := pc.Parts(); len(got) != 0 {
			t.Errorf("sentinel %q should yield no parts, got %+v", s, got)
		}
	}
	// A real reply is still kept.
	pc := &PartCollector{}
	pc.Observe(StreamEvent{Kind: "text", Text: "actually here is the answer"})
	if got := pc.Parts(); len(got) != 1 || got[0].Content != "actually here is the answer" {
		t.Errorf("real reply must be kept, got %+v", got)
	}
}
