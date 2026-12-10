package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestThePreviewChatFrameScriptFixtureIsCurrent keeps
// e2e/testdata/preview-chat-frame.js — the frame's script that
// e2e/preview-chat-frame.test.mjs runs against a stub window — the script
// this package serves.
func TestThePreviewChatFrameScriptFixtureIsCurrent(t *testing.T) {
	if !strings.Contains(previewChatJS, "e.source !== parentWin") {
		t.Fatal("CONTROL: previewChatJS is not the preview chat frame's script")
	}
	path := filepath.Join("..", "..", "e2e", "testdata", "preview-chat-frame.js")
	if os.Getenv("MUSTER_UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(path, []byte(previewChatJS), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil || string(want) != previewChatJS {
		t.Errorf("%s is not the current preview chat frame script (%v): MUSTER_UPDATE_GOLDEN=1 go test ./internal/ui -run TestThePreviewChatFrameScriptFixtureIsCurrent", path, err)
	}
}
