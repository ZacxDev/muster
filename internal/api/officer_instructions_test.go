package api

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// officer_instructions.go without a database: the patch, the before/after,
// the card's contract and drawing, and the "differs from its source" line.

func patchText(s string) *string { return &s }

// TestAPatchReplacesEachFindOnceInOrder: each find replaced by its replace,
// the second patch seeing the first's result.
func TestAPatchReplacesEachFindOnceInOrder(t *testing.T) {
	got, err := applyCharterPatch("Draft a post.\nKeep it short.\nSign it.", []charterPatch{
		{Find: patchText("Keep it short."), Replace: patchText("Keep it under 200 characters.")},
		{Find: patchText("under 200"), Replace: patchText("under 180")},
		{Find: patchText("\nSign it."), Replace: patchText("")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if want := "Draft a post.\nKeep it under 180 characters."; got != want {
		t.Fatalf("patched to %q, want %q", got, want)
	}
}

// TestAPatchRefusesAMissingARepeatedOrAnEmptyFind: nothing is guessed.
func TestAPatchRefusesAMissingARepeatedOrAnEmptyFind(t *testing.T) {
	for _, c := range []struct {
		name  string
		patch []charterPatch
		want  string
	}{
		{"missing", []charterPatch{{Find: patchText("absent"), Replace: patchText("x")}}, "patch[0].find does not appear in your instructions"},
		{"repeated", []charterPatch{{Find: patchText("it"), Replace: patchText("x")}}, "patch[0].find appears 2 times"},
		{"empty", []charterPatch{{Find: patchText(""), Replace: patchText("x")}}, "patch[0].find is empty"},
		{"no replace", []charterPatch{{Find: patchText("Sign")}}, "patch[0] needs both find and replace"},
		{"none", nil, "patch is empty"},
	} {
		_, err := applyCharterPatch("Draft it. Sign it.", c.patch)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want it to say %q", c.name, err, c.want)
		}
	}
}

// TestTheBeforeAfterMarksTheChangeAndFoldsTheRest: a one-line change in a
// ten-line text shows that line removed and its replacement added, two kept
// lines either side, and each run of unchanged lines beyond as a gap.
func TestTheBeforeAfterMarksTheChangeAndFoldsTheRest(t *testing.T) {
	before := "l1\nl2\nl3\nl4\nl5\nl6\nl7\nl8\nl9\nl10"
	after := "l1\nl2\nl3\nl4\nl5 changed\nl6\nl7\nl8\nl9\nl10"
	var got []string
	for _, l := range charterDiff(before, after) {
		if l.Op == 'g' {
			got = append(got, "gap:"+strconv.Itoa(l.Skipped))
			continue
		}
		got = append(got, string(l.Op)+l.Text)
	}
	want := []string{"gap:2", " l3", " l4", "-l5", "+l5 changed", " l6", " l7", "gap:3"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("diff\n%q\nwant\n%q", got, want)
	}
}

// TestTheBeforeAfterIsEscaped: the texts are the officer's, untrusted; the
// drawn before/after carries no live markup.
func TestTheBeforeAfterIsEscaped(t *testing.T) {
	out := charterDiffHTML(charterDiff("Be kind.", "Be kind.\n<img src=x onerror=alert(1)>"))
	if strings.Contains(out, "<img") {
		t.Fatalf("the before/after carries live markup: %s", out)
	}
	if !strings.Contains(out, `data-diff="added"><span class="sr-only">Added: </span>&lt;img src=x onerror=alert(1)&gt;</div>`) {
		t.Fatalf("the added line is not drawn escaped: %s", out)
	}
}

// TestTheProposalsNoAnswerDefaultIsDontApply: the card's contract is a
// decision whose no-answer default — the option taken when nobody answers —
// is Don't apply, and its no-answer line says nothing changes. Its formal
// recommendation (the validator requires one) is that same safe default,
// never Apply: muster cannot know the change is good.
func TestTheProposalsNoAnswerDefaultIsDontApply(t *testing.T) {
	c, probs := proposalContract("Check a post's length before drafting it", "You said my last drafts ran too long", 4)
	if len(probs) > 0 {
		t.Fatalf("the proposal's own contract breaks the contract: %v", probs)
	}
	if c.Kind != officers.AskKindDecision || c.Recommend != "Don't apply" || c.OnExpiry != "Don't apply" || c.DefaultOption() != "Don't apply" {
		t.Fatalf("contract %+v: want a decision whose recommendation and no-answer default are Don't apply", c)
	}
	if c.IfNoAnswer != "Nothing changes: its instructions stay as they are." {
		t.Fatalf("if_no_answer %q", c.IfNoAnswer)
	}
	if got := c.Options[0].Effect; got != "Saves this as its instructions, version 5. Version 4 is kept and can be restored." {
		t.Fatalf("Apply's effect %q", got)
	}
}

// TestAProposalsLinesMeetTheAskContract: an id or markup in the officer's
// summary or reason is refused, and the refusal names ITS field.
func TestAProposalsLinesMeetTheAskContract(t *testing.T) {
	_, probs := proposalContract("Fix draft #31's tone", "", 1)
	got := proposalProblems(probs)
	for _, want := range []string{"summary carries \"draft #31\"", "missing"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems %q lack %q", got, want)
		}
	}
	if strings.Contains(got, "decision") || strings.Contains(got, "why_now") {
		t.Errorf("problems %q name the contract's fields, not the tool's", got)
	}
}

// proposalState is a type at version 3 with an open proposal against it,
// made at made.
func proposalState(made time.Time) builtin.TypeCharterState {
	return builtin.TypeCharterState{Key: "scout", Charter: "Be kind.", Version: 3,
		Proposal: &builtin.CharterProposal{ID: "abc123", Officer: "scout:main", Summary: "Say thank you <b>first</b>", Reason: "You asked me to",
			Charter: "Say thank you.\nBe kind.", BaseVersion: 3, BaseCharter: "Be kind.", At: made}}
}

// TestAnOpenProposalsCardOffersApplyAndDontApply: the card draws the
// contract's lines (escaped), the before/after, and both answers.
func TestAnOpenProposalsCardOffersApplyAndDontApply(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	out := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, proposalState(now.Add(-time.Hour)), 1, true, now)
	for _, want := range []string{`data-proposal-state="open"`, `Say thank you &lt;b&gt;first&lt;/b&gt;`, `Why: </span>You asked me to`,
		`If you don't answer: </span>Nothing changes: its instructions stay as they are.`, `data-proposal-apply>Apply</button>`,
		`data-proposal-decline>Don&#39;t apply</button>`, `action="/officers/scout:main/instructions/apply"`, `name="proposal" value="abc123"`,
		`data-diff="added"><span class="sr-only">Added: </span>Say thank you.</div>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the card lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<b>") {
		t.Errorf("the card draws the officer's markup live")
	}
	if strings.Contains(out, "data-proposal-differs-from-source") {
		t.Errorf("a type no source pushes is warned it differs from one")
	}
	// read-only: no answers
	if ro := proposalCardHTML(officerScope{Owner: 1}, declaredOfficerView{ID: "scout:main"}, proposalState(now.Add(-time.Hour)), 1, false, now); strings.Contains(ro, "<form") {
		t.Errorf("a person who may not change it is offered an answer")
	}
}

// TestAnExpiredProposalOffersNoApply: past its lifetime nothing changed and
// Apply is not drawn — only Dismiss.
func TestAnExpiredProposalOffersNoApply(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	out := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, proposalState(now.Add(-builtin.ProposalLifetime)), 1, true, now)
	for _, want := range []string{`data-proposal-state="expired"`, `Nobody answered in time, so nothing changed.`, `data-proposal-decline>Dismiss</button>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the expired card lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "data-proposal-apply") {
		t.Errorf("an expired proposal is offered Apply")
	}
	// control: a moment younger it is open
	if open := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, proposalState(now.Add(-builtin.ProposalLifetime+time.Minute)), 1, true, now); !strings.Contains(open, "data-proposal-apply") {
		t.Errorf("control: a proposal inside its lifetime is not offered Apply")
	}
}

// TestAManagedTypeShowsItDiffersFromItsSource: a type whose source pushed a
// different text says so, with the current text to copy; the same text, or a
// type no source pushes, says nothing.
func TestAManagedTypeShowsItDiffersFromItsSource(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	pushed := now.Add(-3 * time.Hour)
	st := builtin.TypeCharterState{Charter: "Say thank you.\n<i>Be kind.</i>", PushedSHA256: builtin.CharterSHA256("Be kind."), PushedAt: &pushed}
	out := sourceDriftHTML(&st, now)
	for _, want := range []string{`data-charter-differs-from-source`, `differ from its source, the copy last sent to muster from outside (3 h ago)`,
		`data-charter-copy aria-label="The current instructions, to copy">Say thank you.` + "\n" + `&lt;i&gt;Be kind.&lt;/i&gt;</textarea>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q:\n%s", want, out)
		}
	}
	same := st
	same.PushedSHA256 = builtin.CharterSHA256(st.Charter)
	if got := sourceDriftHTML(&same, now); got != "" {
		t.Errorf("the pushed text itself says it differs: %s", got)
	}
	unmanaged := st
	unmanaged.PushedSHA256 = ""
	if got := sourceDriftHTML(&unmanaged, now); got != "" {
		t.Errorf("a type no source pushes says it differs: %s", got)
	}
	// the card warns before Apply, too
	p := proposalState(now.Add(-time.Hour))
	p.PushedSHA256 = builtin.CharterSHA256("Be kind.")
	if card := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, p, 1, true, now); !strings.Contains(card, "data-proposal-differs-from-source") {
		t.Errorf("a managed type's card does not warn that Apply makes it differ from its source")
	}
}

// TestTheVersionLineOffersRevertOnlyWhenTheVersionBeforeIsKept.
func TestTheVersionLineOffersRevertOnlyWhenTheVersionBeforeIsKept(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	changed := now.Add(-2 * time.Hour)
	st := builtin.TypeCharterState{Version: 4, ChangedAt: &changed, History: []builtin.HistoryEntry{{Version: 3, Charter: "old"}}}
	out := instructionsVersionHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, 4, &st, true, now)
	for _, want := range []string{`data-charter-version-chip>Version 4</span>`, `>changed 2 h ago</time>`, `action="/officers/scout:main/instructions/revert"`,
		`name="version" value="4"`, `title="Restore version 3 as a new version">Revert</button>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the version line lacks %q:\n%s", want, out)
		}
	}
	gone := st
	gone.History = []builtin.HistoryEntry{{Version: 2, Charter: "older"}}
	if strings.Contains(instructionsVersionHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, 4, &gone, true, now), "Revert") {
		t.Errorf("Revert is offered with version 3 not kept")
	}
	if strings.Contains(instructionsVersionHTML(officerScope{Owner: 1}, declaredOfficerView{ID: "scout:main"}, 4, &st, false, now), "Revert") {
		t.Errorf("Revert is offered to a person who may not change it")
	}
}

// TestOnlyTheOfficersOwnersChatIsAnOwnerChatCall (audit D1): the predicate
// that lists and runs officer_propose_instructions (operatorChatUserOf,
// asked by toolsFor and dispatchOfficerTool) is true for a call from THIS
// officer's chat with a person, and false for the primary, an HQ chat, a
// forged key and the same person's chat with ANOTHER officer. The session
// keys are spelled from the contract (chatKey,
// officer_operator_chat_pg_test.go), never derived from the code under test.
func TestOnlyTheOfficersOwnersChatIsAnOwnerChatCall(t *testing.T) {
	o := officers.Officer{ID: "scout:main", Owner: 7, Backend: officers.BackendBuiltin}
	ctx := context.Background()
	if uid, ok := operatorChatUserOf(withChatLaneCall(ctx, chatKey(12, 7, "scout:main")), o); !ok || uid != 12 {
		t.Fatalf("person 12's chat with the officer: %d %v; want 12 true", uid, ok)
	}
	for where, c := range map[string]context.Context{
		"the primary":            ctx,
		"an HQ chat":             withChatLaneCall(ctx, officers.ChatSessionKey("4242")),
		"a forged key":           withChatLaneCall(ctx, officers.ChatSessionKey("operator-01")),
		"another officer's chat": withChatLaneCall(ctx, chatKey(12, 7, "scout:other")),
		"another owner's chat":   withChatLaneCall(ctx, chatKey(12, 8, "scout:main")),
	} {
		if uid, ok := operatorChatUserOf(c, o); ok {
			t.Errorf("%s counts as the owner's chat (person %d)", where, uid)
		}
	}
}

// TestTheCardRecommendsNothing (audit D2): the server cannot know a
// correction happened or that the change is good, so the card draws no
// recommendation — neither Apply nor the old "It drafted this itself after a
// correction" — only that the call is the owner's.
//
// 🔴 RED at 4cdcd8832: the card drew "Recommended: Apply — It drafted this
// itself after a correction; read the before and after first."
func TestTheCardRecommendsNothing(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	out := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, proposalState(now.Add(-time.Hour)), 1, true, now)
	for _, gone := range []string{"Recommended", "data-proposal-recommend", "drafted this itself", "after a correction"} {
		if strings.Contains(out, gone) {
			t.Errorf("the card still carries %q:\n%s", gone, out)
		}
	}
	if !strings.Contains(out, `data-proposal-your-call>Your call: read the before and after first. Nothing changes unless you choose Apply.</p>`) {
		t.Errorf("the card lacks the neutral line:\n%s", out)
	}
}

// TestTheCardNamesWhoProposedAndHowManyShare (audit F2): the instructions
// are the TYPE's, shared by every officer of it. The card names the officer
// that proposed (in words, not its id — and not the page's own officer when
// another one of the type proposed), and with more than one sharing them says
// how many before Apply; with one it says nothing of sharing.
//
// 🔴 RED at 4cdcd8832: the card said only "It suggests a change …" and never
// how many share them (that line lived inside the collapsed editor).
func TestTheCardNamesWhoProposedAndHowManyShare(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	st := proposalState(now.Add(-time.Hour))
	st.Proposal.Officer = "scout:north-east" // another officer of the type than the page's
	out := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, st, 3, true, now)
	if !strings.Contains(out, `data-proposal-by>Scout officer (North east) suggests a change to its instructions · 1 h ago</p>`) {
		t.Errorf("the card does not name the proposer in words:\n%s", out)
	}
	if strings.Contains(out, "scout:north-east") || strings.Contains(out, "Main") {
		t.Errorf("the card shows the proposer's id, or names the page's officer as the proposer:\n%s", out)
	}
	shared := `data-proposal-shared="3">3 officers share these instructions: applying this changes them for all 3.</p>`
	i, j := strings.Index(out, shared), strings.Index(out, "data-proposal-apply")
	if i < 0 || j < 0 || i > j {
		t.Errorf("the card does not say 3 officers share them before Apply (shared at %d, Apply at %d):\n%s", i, j, out)
	}
	if one := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, st, 1, true, now); strings.Contains(one, "data-proposal-shared") {
		t.Errorf("a type one officer uses says it is shared:\n%s", one)
	}
}

// TestAStaleCardOffersNoApply (audit F3): a proposal made against an older
// version (the instructions moved since) is drawn stale: no Apply, only
// Dismiss, and why. The mutant "a stale card still shows Apply" survived the
// unit suite at 4cdcd8832; this kills it.
func TestAStaleCardOffersNoApply(t *testing.T) {
	now := time.Date(2030, 1, 7, 12, 0, 0, 0, time.UTC)
	st := proposalState(now.Add(-time.Hour))
	st.Version = 4 // the proposal is against version 3
	out := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, st, 1, true, now)
	for _, want := range []string{`data-proposal-state="stale"`, `(it was written for version 3), so it cannot be applied as it is.`, `data-proposal-decline>Dismiss</button>`} {
		if !strings.Contains(out, want) {
			t.Errorf("the stale card lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "data-proposal-apply") {
		t.Errorf("a stale proposal is offered Apply:\n%s", out)
	}
	// control: at its own version it is offered Apply
	st.Version = 3
	if open := proposalCardHTML(officerScope{Owner: 1, Manage: true}, declaredOfficerView{ID: "scout:main"}, st, 1, true, now); !strings.Contains(open, "data-proposal-apply") {
		t.Errorf("control: a current proposal is not offered Apply")
	}
}

// TestApplyComparesAndSetsOnTheProposalsBaseVersion (audit F3): Apply's write
// is a compare-and-set on the version the proposal was made against, never
// on the version read at Apply — so a proposal against version 4 cannot be
// written over version 7 even were the handler's stale check removed.
//
// 🔴 RED at 4cdcd8832 (as the mutant IfVersion: st.Version): IfVersion 7.
func TestApplyComparesAndSetsOnTheProposalsBaseVersion(t *testing.T) {
	st := builtin.TypeCharterState{Key: "scout", Name: "Scout", Policy: []byte(`{"a":1}`), Charter: "now", Version: 7}
	p := builtin.CharterProposal{ID: "p-9", Charter: "proposed", BaseVersion: 4}
	got := proposalApplyWrite(st, "scout", p, 42)
	if got.IfVersion != 4 || got.Charter != "proposed" || got.ClearProposal != "p-9" || got.By != 42 || got.Source != "proposal" ||
		got.Key != "scout" || got.Name != "Scout" || string(got.Policy) != `{"a":1}` {
		t.Fatalf("the apply write is %+v; want IfVersion 4 (the proposal's base), its text, cleared p-9, by 42, the name and policy unchanged", got)
	}
}
