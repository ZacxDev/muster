package ui

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/plainscan"
)

// TestTheChatSearchScriptIsOneLiteralWithTheGoGap: e2e/chat-search.test.mjs
// reads chatSearchScriptSrc out of chat_search.go by its literal and runs its
// matcher in node — so the script must stay ONE backquoted literal (a Go
// constant spliced in would leave node a fragment), and its GAP must be
// chatSearchGap, the number the Go side documents.
func TestTheChatSearchScriptIsOneLiteralWithTheGoGap(t *testing.T) {
	src, err := os.ReadFile("chat_search.go")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("var chatSearchScriptSrc = staticJS\\(\"chat-search\", `([^`]*)`\\)").FindSubmatch(src)
	if m == nil {
		t.Fatal("chatSearchScriptSrc is not one backquoted literal: the node test cannot read it")
	}
	js := string(m[1])
	if want := "var GAP = " + strconv.Itoa(chatSearchGap) + ","; !strings.Contains(js, want) {
		t.Errorf("the script's GAP is not chatSearchGap (%d): no %q", chatSearchGap, want)
	}
	// The core the node test loads, and the browser half it stops before.
	for _, want := range []string{"root.musterChatSearchCore = core;", "if (typeof document === 'undefined' || root.muSearch) return;"} {
		if !strings.Contains(js, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
}

// TestTheSearchBarsWordsArePlain: everything the bar, its Search entry and
// the header menus draw for a person to read (plainscan.TopLayerTexts: text,
// tooltips, names, placeholders) is free of what the plain scans flag. The
// control: the scan reads the bar's own words (a scan reading nothing would
// pass anything).
func TestTheSearchBarsWordsArePlain(t *testing.T) {
	markup := renderString(t, chatSearchBar("mv-log")) + renderString(t, mirrorHeaderMenu("mv-log", "/mirror/terminal?host=h")) +
		renderString(t, foldedMenuItems(chiefPageView(false)))
	texts, err := plainscan.TopLayerTexts(markup)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, s := range texts {
		seen[s] = true
		if m := plainscan.Jargon(s); m != "" {
			t.Errorf("the top layer says %q (%q)", s, m)
		}
	}
	for _, want := range []string{"Search this chat", "Older match", "Newer match", "Close search", "Only the messages on this page are searched.", "Terminal", "New chat", "Chat history"} {
		if !seen[want] {
			t.Errorf("CONTROL: the scan did not read %q", want)
		}
	}
}
