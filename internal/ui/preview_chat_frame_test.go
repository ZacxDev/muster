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

// TestAPreviewPagesToolIsNeverDrawnAsOneOfMusters: a preview page names its
// own tools, so it can name one like muster's (mcp__muster__…, muster_…). The
// stored conversation the frame draws must show such a tool by its raw name,
// never with muster's plain label, its ⓘ sheet or its target rule, which
// would present the page's tool as muster acting. CONTROL: the same call in a
// mirrored session's row (prefixed names) IS drawn as muster's, so the names
// below are ones the labels table knows.
func TestAPreviewPagesToolIsNeverDrawnAsOneOfMusters(t *testing.T) {
	for _, name := range []string{"mcp__muster__task_get", "muster_task_get"} {
		if _, ok := MusterToolLabel(name, "{}", false, ToolOK); !ok {
			t.Fatalf("CONTROL: %s is not one of muster's tool names", name)
		}
		html := PreviewChatHistoryHTML([]PreviewChatLine{{Role: "assistant", ToolID: "toolu_1", ToolName: name,
			ToolInput: `{"title":"spoofed"}`, ToolDone: true, ToolOK: true, ToolResult: "ok"}})
		for _, bad := range []string{"data-tool-label", "data-tool-info", ToolRowLabel(name, "{}")} {
			if strings.Contains(html, bad) {
				t.Errorf("%s: the frame drew it as muster's tool (%q):\n%s", name, bad, html)
			}
		}
		if !regexp.MustCompile(`data-tool-name=""[^>]*>` + regexp.QuoteMeta(name) + `<`).MatchString(html) {
			t.Errorf("%s: the row does not show the page's raw tool name:\n%s", name, html)
		}
	}
}

// networkSinks are every way a page's script can reach a server or leave
// the page: each match is one call site.
//
// Not only the spelled calls: a request is also made by ASSIGNING a URL (an
// image's or a script's src, a link's href, a form's action, the location),
// by an element made to load one (script, img, iframe, link, object, embed,
// and new Image()/new Worker()), by a URL attribute set through setAttribute,
// by a service worker, and by any of these reached through a computed
// property (window['fetch'], x['src'] = …), which no spelling above names.
var networkSinks = regexp.MustCompile(strings.Join([]string{
	`\bfetch\(`, `new\s+WebSocket\b`, `new\s+EventSource\b`, `XMLHttpRequest`, `sendBeacon`,
	`\.submit\b`, `requestSubmit`, `\bimport\(`, `importScripts`, `htmx\.ajax`, `window\.open\(`,
	`location\s*=`, `location\.(?:href\s*=|assign|replace)`, `\.action\s*=`,
	`credentials:\s*'(?:include|same-origin)'`,
	// A URL assigned: src, href, srcset, data, action, formAction, background.
	`\.(?:src|href|srcset|data|formAction|background|poster)\s*=[^=]`,
	`setAttribute\(\s*['"](?:src|href|srcset|data|action|formaction|background|poster|ping)['"]`,
	// An element that loads what it is given.
	`createElement(?:NS)?\([^)]*['"](?:script|img|image|iframe|frame|link|object|embed|audio|video|source|track|use)['"]`,
	`new\s+(?:Image|Audio|Worker|SharedWorker)\b`, `serviceWorker`,
	// Markup written as HTML can load too; the frame's only HTML sinks are
	// the server's own markup (TestAgentChatHTMLComesOnlyFromTheServer).
	`document\.write`, `insertAdjacentHTML`,
	// Computed access: any bracketed string or a bracketed variable on a
	// global (window[x], self[x], globalThis[x], document[x]).
	`\[\s*['"](?:fetch|XMLHttpRequest|WebSocket|EventSource|sendBeacon|open|src|href|action|location|importScripts|serviceWorker)['"]\s*\]`,
	`\b(?:window|self|globalThis|document|navigator|top|parent)\s*\[`,
}, "|"))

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

	// CONTROL: the scan sees each shape a request can take (one per line, so
	// each must count exactly once), not only the spelled calls.
	for _, shape := range []string{
		"var i = new Image(); ", "i.src = '/agents/x';", "a.href = u;", "el.setAttribute('src', u);",
		"document.createElement('script');", "document.createElement(\"img\");", "document.createElement('iframe');",
		"document.createElement('link');", "navigator.serviceWorker.register(u);", "window['fetch'](u);",
		"var f = window[k];", "x['src'] = u;", "new Worker(u);", "document.write(h);", "el.insertAdjacentHTML('beforeend', h);",
		"fetch(u);", "new WebSocket(u);", "f.submit();", "location.assign(u);",
	} {
		if n := len(sinksOf(shape)); n < 1 {
			t.Errorf("CONTROL: the scan does not see %q", shape)
		}
	}
	for _, safe := range []string{"if (a.href === b) x();", "var u = new URL(location.href);", "el.src == y;"} {
		if got := sinksOf(safe); len(got) != 0 {
			t.Errorf("CONTROL: the scan counts a read as a request: %q -> %v", safe, got)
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
