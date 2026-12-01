package pages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTheChatSDKFixtureIsCurrent keeps e2e/testdata/pages-chat-sdk.js — the
// content document's SDK script for a page of one chat (the decisions'
// keyboard and the hold after a send) — the one Content renders, so the node
// test that runs it (e2e/pages-chat-sdk.test.mjs, against a stub DOM on a
// fake clock) runs the real script. After a change to the SDK:
//
//	MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheChatSDKFixtureIsCurrent
func TestTheChatSDKFixtureIsCurrent(t *testing.T) {
	blocks, _, err := Parse([]byte(`[{"type":"chat","id":"maria","messages":[{"from":"them","text":"hi"}],"draft":{"text":"hello"}}]`))
	if err != nil {
		t.Fatal(err)
	}
	doc := Content(Version{Title: "Replies", Version: 1, Blocks: blocks}, RenderOptions{})
	i, j := strings.Index(doc, "<script>"), strings.LastIndex(doc, "</script></head>")
	if i < 0 || j < i {
		t.Fatal("no SDK script in the content document")
	}
	got := doc[i+len("<script>"):j] + "\n"
	path := filepath.Join("..", "..", "e2e", "testdata", "pages-chat-sdk.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != got {
		t.Errorf("%s is not the current chat SDK script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/pages -run TestTheChatSDKFixtureIsCurrent", path, err)
	}
	if !strings.Contains(got, "function chatSent(sec,sub){") {
		t.Error("CONTROL: the fixture's script has no chatSent")
	}
}
