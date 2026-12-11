package ui

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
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

// networkSinks are every way a page's script can reach a server or leave
// the page: each match is one call site.
var networkSinks = regexp.MustCompile(`\bfetch\(|new\s+WebSocket\b|new\s+EventSource\b|XMLHttpRequest|sendBeacon|\.submit\b|requestSubmit|\bimport\(|htmx\.ajax|window\.open\(|location\s*=|location\.(?:href\s*=|assign|replace)|\.action\s*=|credentials:\s*'(?:include|same-origin)'`)

// sinksOf is a page's script's network sinks, comments stripped, each with
// the text that follows it on its line (enough to name the call).
func sinksOf(src string) []string {
	var out []string
	for _, loc := range networkSinks.FindAllStringIndex(src, -1) {
		end := loc[1] + 80
		if nl := strings.IndexByte(src[loc[0]:], '\n'); nl >= 0 && loc[0]+nl < end {
			end = loc[0] + nl
		}
		out = append(out, strings.TrimSpace(src[loc[0]:min(end, len(src))]))
	}
	return out
}

// TestThePreviewChatFrameReachesOnlyItsDoor is the frame's half of "a preview
// chat reaches no other muster API". The frame is muster's origin, so a
// request its script made to any other route would carry the muster session
// cookie of a viewer who has one; and it runs muster's own chat client, whose
// agent copy makes such requests (a card, a read mark, the presence pings,
// the "working…" redraw, its socket, the form post that stands in for it).
//
// So the WHOLE frame page — the client in its preview mode, the transport,
// every other script on it — holds exactly ONE network call, the transport's
// fetch, sent with credentials 'omit'; and the routes it is called with are
// exactly the preview door's four (a ledger: one more, or one fewer, fails).
// CONTROL: the same scan of the agent chat's copy of the client finds its
// requests, so the scan can see the kinds it counts.
func TestThePreviewChatFrameReachesOnlyItsDoor(t *testing.T) {
	page := documentSource(t, PreviewChatPage(PreviewChatView{Origin: "https://p-abcdefghijklmnopqrstuvwxyz.preview.example.net", SetUp: true}))
	if !strings.Contains(page, ChatTransportVar+".open()") || !strings.Contains(page, `id="chat-log"`) {
		t.Fatal("CONTROL: the frame page does not carry muster's chat client in preview mode")
	}
	got := sinksOf(page)
	want := []string{"fetch(path, {method: 'POST', credentials: 'omit', cache: 'no-store',"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("the preview chat frame's network sinks:\n got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
	var routes []string
	for _, m := range regexp.MustCompile(`\bapi\('([^']*)'`).FindAllStringSubmatch(page, -1) {
		if !slices.Contains(routes, m[1]) {
			routes = append(routes, m[1])
		}
	}
	slices.Sort(routes)
	door := []string{PreviewChatImagePath, PreviewChatModelPath, PreviewChatOpenPath, PreviewChatTurnPath}
	slices.Sort(door)
	if strings.Join(routes, " ") != strings.Join(door, " ") {
		t.Errorf("the transport is called with %v; want exactly the preview door's %v", routes, door)
	}
	for _, p := range door {
		if !strings.HasPrefix(p, "/embed/preview-chat/api/") {
			t.Errorf("%s is not a preview door route", p)
		}
	}

	// CONTROL: the agent page's copy, scanned the same way.
	agent := sinksOf(documentSource(t, agentChatScript("a")))
	joined := strings.Join(agent, "\n")
	for _, kind := range []string{"new WebSocket", "fetch(src, { credentials: 'include' })", "fetch(url, { method: 'POST'", ".submit.call(form)", "credentials: 'include'"} {
		if !strings.Contains(joined, kind) {
			t.Errorf("CONTROL: the scan did not find %q in the agent chat's client:\n  %s", kind, strings.Join(agent, "\n  "))
		}
	}
	t.Logf("network sinks: %d in the agent chat's client (control), %d in the preview frame", len(agent), len(got))
}
