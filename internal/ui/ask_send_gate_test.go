package ui

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/web"
)

// TestEveryShellPageCarriesTheAnswerGate (UI audit B3): the answer gate is
// one static script every shell document carries (appScripts), so the
// queue's card drawn on any page — the morning report, an officer's page,
// not only the Asks feed — turns Answer on as its box fills and keeps a blank
// one from posting; the feed's own script no longer carries a copy. Red
// before: only the Asks feed's script turned Answer on.
func TestEveryShellPageCarriesTheAnswerGate(t *testing.T) {
	tags := nodeString(appScripts(Features{}))
	if !strings.Contains(tags, `<script src="`+web.Asset(askSendGateScriptSrc)+`"></script>`) {
		t.Fatalf("the shell's scripts lack the answer gate:\n%s", tags)
	}
	for _, want := range []string{
		`document.addEventListener('input', function (e) { if (answerBox(e.target)) gate(e.target); });`,
		`if (e.defaultPrevented || !s || !s.hasAttribute('data-asks-send') || s.getAttribute('aria-disabled') !== 'true') return;`,
		`window.addEventListener('pageshow', function () {`,
	} {
		if !strings.Contains(AskSendGateJS, want) {
			t.Errorf("the answer gate lacks %s", want)
		}
	}
	if strings.Contains(asksFeedJS, `querySelector('[data-asks-send]')`) {
		t.Error("the Asks feed's script still carries its own answer gate: two rules")
	}
}
