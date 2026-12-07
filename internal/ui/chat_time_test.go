package ui

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/cctranscript"
	"github.com/ZacxDev/muster/web"
)

// chatTimeLadder is e2e/testdata/chat-time-ladder.json: the ladder both the
// server's ChatTimeLabel and the page's chat-time.js are held to.
type chatTimeLadder struct {
	Now    time.Time `json:"now"`
	Labels []struct {
		At   time.Time `json:"at"`
		Want string    `json:"want"`
		Age  string    `json:"age"`
	} `json:"labels"`
	Titles []struct {
		At   time.Time `json:"at"`
		Want string    `json:"want"`
	} `json:"titles"`
}

func readChatTimeLadder(t *testing.T) chatTimeLadder {
	t.Helper()
	b, err := os.ReadFile("../../e2e/testdata/chat-time-ladder.json")
	if err != nil {
		t.Fatal(err)
	}
	var l chatTimeLadder
	if err := json.Unmarshal(b, &l); err != nil {
		t.Fatal(err)
	}
	// Control: the table is read (a field renamed would leave it empty).
	if l.Now.IsZero() || len(l.Labels) < 15 || len(l.Titles) < 4 {
		t.Fatalf("the ladder read as %d labels and %d titles at %v", len(l.Labels), len(l.Titles), l.Now)
	}
	return l
}

// TestChatTimeLabelLadder: the server's label for each case of the shared
// table, its boundaries (59s/60s, 59m59s/60m, 23h59m/24h, 6d23h59m59s/7d), a
// middle of each step, the year rule, and a future time. e2e/chat-time.test.mjs
// holds the page's script to the same table.
func TestChatTimeLabelLadder(t *testing.T) {
	l := readChatTimeLadder(t)
	for _, c := range l.Labels {
		if got := ChatTimeLabel(c.At, l.Now); got != c.Want {
			t.Errorf("sent %s before (%v): %q, want %q", c.Age, c.At, got, c.Want)
		}
	}
	for _, c := range l.Titles {
		if got, want := chatTimeTitle(c.At), c.Want+" UTC"; got != want {
			t.Errorf("title of %v: %q, want %q", c.At, got, want)
		}
	}
	// The server reads the date in UTC whatever zone its times carry.
	east := time.FixedZone("UTC+10", 10*3600)
	if got := ChatTimeLabel(time.Date(2000, 6, 7, 22, 0, 0, 0, east), l.Now); got != "7 Jun" {
		t.Errorf("a time in another zone: %q, want 7 Jun (UTC's date)", got)
	}
}

// TestNoTimeDrawsNoLabel: a message with no time, or one at or before 1970's
// first second, has no label at all — never "56 years ago".
func TestNoTimeDrawsNoLabel(t *testing.T) {
	now := time.Date(2000, 6, 15, 12, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{{}, time.Unix(0, 0), time.UnixMilli(999), time.Date(1969, 12, 31, 0, 0, 0, 0, time.UTC)} {
		if got := ChatTimeLabel(at, now); got != "" {
			t.Errorf("%v: label %q, want none", at, got)
		}
		if n := chatTime("user", at, now); n != nil {
			t.Errorf("%v: drew a label: %s", at, render(n))
		}
	}
	// Control: one second past 1970 is a time.
	if got := ChatTimeLabel(time.Unix(1, 0), now); got != "1 Jan 1970" {
		t.Errorf("control: the first second after 1970 reads %q", got)
	}
}

// The labels as the server draws them, by side, for a message at
// 2000-06-15 11:57 read at 12:00 (3m) and one at 10:00 (2h).
const (
	wantUserTime3m      = `<time data-chat-time="" datetime="2000-06-15T11:57:00Z" title="15 Jun 2000, 11:57 am UTC" class="-mt-2 w-[12ch] shrink-0 overflow-visible whitespace-nowrap px-1 text-[11px] leading-4 tabular-nums text-muted [&amp;[data-chat-time-abs]]:w-auto self-end text-right">3m ago</time>`
	wantAssistantTime2h = `<time data-chat-time="" datetime="2000-06-15T10:00:00Z" title="15 Jun 2000, 10:00 am UTC" class="-mt-2 w-[12ch] shrink-0 overflow-visible whitespace-nowrap px-1 text-[11px] leading-4 tabular-nums text-muted [&amp;[data-chat-time-abs]]:w-auto self-start text-left">2h ago</time>`
)

// TestTheChatLogDrawsEachMessagesTime: the server-rendered history (the agent
// page, the chief panel, the chat-log refetch: ChatLogBody) draws a label
// right after each user message and each assistant reply, by a fixed clock —
// and none for a tool call or its result, nor for a message with no time.
// REGRESSION TEST: no message had a time.
func TestTheChatLogDrawsEachMessagesTime(t *testing.T) {
	now := time.Date(2000, 6, 15, 12, 0, 0, 0, time.UTC)
	v := AgentDetailView{Surface: ChatSurfaceChiefPanel, Now: now, Messages: []ChatLine{
		{ID: 1, Role: "user", Content: "first ask", At: now.Add(-3 * time.Minute)},
		{ID: 2, Role: "assistant", Kind: "tool_call", ToolID: "t1", ToolName: "Bash", Content: `{"command":"ls"}`, At: now.Add(-150 * time.Minute)},
		{ID: 3, Role: "assistant", Kind: "tool_result", ToolID: "t1", ToolName: "Bash", ToolOK: true, Content: "a", At: now.Add(-140 * time.Minute)},
		{ID: 4, Role: "assistant", Content: "the reply", At: now.Add(-2 * time.Hour)},
		{ID: 5, Role: "assistant", Content: "a reply with no time"},
	}}
	body, _, err := ChatLogBody(v)
	if err != nil {
		t.Fatal(err)
	}
	page := string(body)
	if n := strings.Count(page, "<time data-chat-time"); n != 2 {
		t.Fatalf("%d time labels, want 2 (the two timed messages):\n%s", n, page)
	}
	for _, c := range []struct{ bubble, label, next string }{
		{`data-msg-id="1"`, wantUserTime3m, `data-tool-name`},
		{`data-msg-id="4"`, wantAssistantTime2h, `data-msg-id="5"`},
	} {
		b, l, n := strings.Index(page, c.bubble), strings.Index(page, c.label), strings.Index(page, c.next)
		if b < 0 || l < 0 || n < 0 || !(b < l && l < n) {
			t.Errorf("the label %s is not between %s (%d) and %s (%d): at %d\n%s", c.label, c.bubble, b, c.next, n, l, page)
		}
	}
}

// TestTheChatLogVersionIgnoresTheClock: a label's "3m ago" moves with the
// clock, and a refetch must still answer "unchanged" (204) when no message
// did; a message's own time still counts.
func TestTheChatLogVersionIgnoresTheClock(t *testing.T) {
	now := time.Date(2000, 6, 15, 12, 0, 0, 0, time.UTC)
	msgs := []ChatLine{{ID: 1, Role: "user", Content: "hi", At: now.Add(-time.Minute)}}
	body1, v1, _ := ChatLogBody(AgentDetailView{Now: now, Messages: msgs})
	body2, v2, _ := ChatLogBody(AgentDetailView{Now: now.Add(5 * time.Minute), Messages: msgs})
	if string(body1) == string(body2) {
		t.Fatalf("control: the label did not move with the clock:\n%s", body1)
	}
	if v1 != v2 {
		t.Errorf("the version moved with the clock alone: %s then %s", v1, v2)
	}
	moved := []ChatLine{{ID: 1, Role: "user", Content: "hi", At: now.Add(-2 * time.Minute)}}
	if _, v3, _ := ChatLogBody(AgentDetailView{Now: now, Messages: moved}); v3 == v1 {
		t.Errorf("a message's time changed and the version did not")
	}
}

// TestTheMirroredViewDrawsEachMessagesTime: the Rendered view's batches (a
// mirrored window and its shared page) append each prompt's and each reply's
// label with its bubble, by the host's record times (PromptAt, TextAt); a
// tool row gets none, nor does a text from a host that sends no time.
// REGRESSION TEST: no message had a time.
func TestTheMirroredViewDrawsEachMessagesTime(t *testing.T) {
	now := time.Date(2000, 6, 15, 12, 0, 0, 0, time.UTC)
	tr := &MirrorTranscript{Now: func() time.Time { return now }}
	ops := tr.Ops([]cctranscript.Event{
		{Kind: cctranscript.KindPrompt, Text: "first ask", PromptAt: now.Add(-3 * time.Minute).UnixMilli()},
		{Kind: cctranscript.KindToolCall, ToolID: "t1", Tool: "Bash", Input: `{"command":"ls"}`},
		{Kind: cctranscript.KindToolResult, ToolID: "t1", OK: true, Output: "a"},
		{Kind: cctranscript.KindText, Text: "the reply", TextAt: now.Add(-2 * time.Hour).UnixMilli()},
		{Kind: cctranscript.KindText, Text: "from an older host"},
	})
	var all strings.Builder
	for _, op := range ops {
		all.WriteString(op.HTML)
	}
	if n := strings.Count(all.String(), "<time data-chat-time"); n != 2 {
		t.Fatalf("%d time labels, want 2:\n%s", n, all.String())
	}
	prompt, reply := ops[0].HTML, ""
	for _, op := range ops {
		if strings.Contains(op.HTML, "the reply") {
			reply = op.HTML
		}
	}
	// Each in the SAME append as its bubble, right after it.
	if !strings.HasSuffix(prompt, "</div>"+wantUserTime3m) || !strings.Contains(prompt, `data-bubble="user"`) {
		t.Errorf("the prompt's append does not end in its label:\n%s", prompt)
	}
	if !strings.HasSuffix(reply, "</div>"+wantAssistantTime2h) {
		t.Errorf("the reply's append does not end in its label:\n%s", reply)
	}
}

// TestTheChatTimeScriptFixtureIsCurrent: e2e/testdata/chat-time.js is the
// page's chat-time.js byte for byte, so e2e/chat-time.test.mjs tests the
// script the page loads.
func TestTheChatTimeScriptFixtureIsCurrent(t *testing.T) {
	got, err := fs.ReadFile(web.Files, strings.TrimPrefix(chatTimeScriptSrc, "/"))
	if err != nil || !strings.Contains(string(got), "musterChatTimeCore") {
		t.Fatalf("CONTROL: %s is not the chat time script (%v)", chatTimeScriptSrc, err)
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "chat-time.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != string(got) {
		t.Errorf("%s is not the current chat time script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run TestTheChatTimeScriptFixtureIsCurrent", path, err)
	}
}
