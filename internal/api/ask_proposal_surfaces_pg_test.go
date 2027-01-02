package api

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/focus"
)

// ---------------------------------------------------------------------------
// EVERY SURFACE THAT CAN ANSWER A PROPOSING CARD (round 2 of the pre-merge
// audit): the answer form draws itself for a proposing card only when its
// caller drew the proposal block on the same card (askAnswerFormHTML,
// proposalFormRefused). The ledger pins every caller of that form; the
// morning report — a caller that draws no block — offers a link instead.
// ---------------------------------------------------------------------------

// TestEveryAnswerFormCallerIsLedgered lists every non-test call of
// askAnswerFormHTML in internal/api, with whether the caller draws the
// proposal block (and so may answer a proposing card) or not (and so shows
// the ask page's link). It fails when the set GROWS or SHRINKS: a new surface
// that answers owner cards is looked at before it ships.
func TestEveryAnswerFormCallerIsLedgered(t *testing.T) {
	want := map[string]string{
		"asks_feed.go:askFeedCardHTML":            "draws askProposalHTML above the question and passes it (drawnProposal)",
		"attention_ask_page.go:askPageAnswerHTML": "the page draws askProposalHTML above the question (askPageQuestionHTML) and passes it",
		"attention.go:attentionItemHTML":          "the morning report's card: draws no block, so a proposing card gets the ask page's link",
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	got := map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "askAnswerFormHTML" {
						got[f+":"+fn.Name.Name] = true
					}
				}
				return true
			})
		}
	}
	var g, w []string
	for k := range got {
		g = append(g, k)
	}
	for k := range want {
		w = append(w, k)
	}
	sort.Strings(g)
	sort.Strings(w)
	if strings.Join(g, "\n") != strings.Join(w, "\n") {
		t.Errorf("the answer form's callers changed:\n got %q\nwant %q\nA new caller must draw askProposalHTML on the same card "+
			"and pass it as drawnProposal, or accept the ask page's link for a proposing card; add it here with which.", g, w)
	}
	if len(g) < 3 {
		t.Fatalf("instrument check: the scan found %d callers", len(g))
	}
}

// R2-1: the morning report's card of a proposing ask offers no approve
// button and no answer form: a link to the ask page, which draws the text.
//
// 🔴 RED at the round-2 head: the card drew the chief's question and muster's
// approve button, without the text.
func TestTheMorningReportNeverApprovesAProposalItDoesNotDraw(t *testing.T) {
	f, _ := newProposalFixture(t)
	card := f.askOwnerProposing(t, "Send this to the changelog session?", routeProposal("mirror:"+routeSID, longProposalText))
	it := f.srv.askItemNow(f.asOwner, card)
	page := attentionItemHTML(it, time.Now(), "/morning/2000-01-01")
	for _, banned := range []string{`value="Send this text"`, `action="` + askAnswerPath(itoa(card.ID)) + `"`} {
		if strings.Contains(page, banned) {
			t.Errorf("the morning report's card offers %s for a proposal it does not draw", banned)
		}
	}
	link := `<div class="flex min-w-0 items-center gap-2" data-ask-proposal-elsewhere><p class="min-w-0 flex-1 break-words text-sm text-fg2">` +
		`This question proposes sending a text to one of your sessions. <a class="font-semibold text-accent" href="` +
		askPagePath(card.ID) + `">Open it to see the text and decide</a></p>`
	if !strings.Contains(page, link) {
		t.Errorf("the morning report's card does not link to the ask page:\n%s", page)
	}
	if strings.Contains(page, "data-ask-proposal>") || strings.Contains(page, proposalSentinel) {
		t.Errorf("the morning report drew part of the proposal without its form rule")
	}
}

// R2-2: the card names the session by what the HOST reports beside its name,
// so a chief that renames the session (session_rename applies at once) can
// change the name on the card, never the place. The approve button names
// nothing the chief can set.
//
// 🔴 RED at the round-2 head: the card drew the (renameable) name alone, and
// the approve button was "Send this to <that name>".
func TestTheCardNamesTheSessionByWhatTheChiefCannotSet(t *testing.T) {
	f, _ := newProposalFixture(t)
	f.srv.ext.Focus = focus.NewPG(f.pool)
	raw, _ := json.Marshal(map[string]any{"session": "mirror:" + routeSID, "name": "Payroll export"})
	if out := f.srv.dispatchAgentTool(f.asOwner, f.chief, sessionRenameToolName, string(raw)); !strings.Contains(out, "Payroll export") ||
		strings.Contains(out, `"error"`) {
		t.Fatalf("control: the chief's session_rename: %s", out)
	}
	card := f.askOwnerProposing(t, "Send this to the changelog session?", routeProposal("mirror:"+routeSID, longProposalText))
	if card.Proposes == nil || card.Proposes.SubjectName != "Payroll export" {
		t.Fatalf("control: the rename did not reach the card's name: %+v", card.Proposes)
	}
	it := f.srv.askItemNow(f.asOwner, card)
	feed := askFeedCardHTML(it, time.Now())
	for _, want := range []string{
		`data-ask-proposal-name>Payroll export</span> <span class="font-mono text-xs text-fg2" data-ask-proposal-where>tmux work:1 @ tower</span>`,
		`value="Send this text"`,
	} {
		if !strings.Contains(feed, want) {
			t.Errorf("the card lacks %q", want)
		}
	}
	if strings.Contains(feed, `value="Send this to`) {
		t.Errorf("the approve button names the session by its (chief-settable) name")
	}
	mustShowTheProposalOpenNamed(t, "the asks card after a rename", feed, "Payroll export", longProposalText)
}
