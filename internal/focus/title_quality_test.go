package focus

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// FOCUS TITLE QUALITY: the title follows the current work (hysteresis in code,
// no keep-it prompt), the tail always carries the person's newest prompts, the
// title rules are enforced in Accept, and the repo label is decided in code.
// Every fixture is invented. Expected values are literals.

// --- 1. the title follows the work: hysteresis --------------------------------

// TestHoldTitle pins HoldTitle's table: one differing pass keeps the stored
// title (and remembers the candidate), a second consecutive differing pass
// replaces it, and a pass that agrees resets the count.
func TestHoldTitle(t *testing.T) {
	const stored = "Nightly export repair"
	for _, c := range []struct {
		name                       string
		stored, pending, candidate string
		wantTitle, wantPending     string
	}{
		{"no stored title: the candidate at once", "", "", "Stripe webhook retry handling", "Stripe webhook retry handling", ""},
		{"one differing pass keeps the stored title", stored, "", "Stripe webhook retry handling", stored, "Stripe webhook retry handling"},
		{"two consecutive differing passes replace it", stored, "Stripe webhook retry handling", "Stripe webhook signature checks",
			"Stripe webhook signature checks", ""},
		{"a pass that agrees resets the pending one", stored, "Stripe webhook retry handling", "Nightly export backfill", stored, ""},
		{"a reworded title on the same job keeps the stored one", stored, "", "Repairing the nightly export", stored, ""},
		{"a stored opener title is replaced at once", "Awaiting user instructions", "", "Stripe webhook retry handling",
			"Stripe webhook retry handling", ""},
		{"a legacy stored title the rules refuse is replaced at once", "Resume the importer work", "", "Stripe webhook retry handling",
			"Stripe webhook retry handling", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			title, pending := HoldTitle(c.stored, c.pending, c.candidate)
			if title != c.wantTitle || pending != c.wantPending {
				t.Errorf("HoldTitle(%q, %q, %q) = (%q, %q), want (%q, %q)", c.stored, c.pending, c.candidate, title, pending,
					c.wantTitle, c.wantPending)
			}
		})
	}
}

// holdFixture is a Refresher whose subject has the focus "Nightly export
// repair", and a step that moves its tail and sets the next answer.
func holdFixture() (*Refresher, *memStore, *fakeSummarizer, Subject, func(t *testing.T, i int, title, desc string)) {
	sm := &fakeSummarizer{}
	r, st, sub := titledFixture("Nightly export repair", shortTail, sm)
	src := r.Sessions.(*fakeSource)
	step := func(t *testing.T, i int, title, desc string) {
		t.Helper()
		src.tails[sub] = append(append([]Entry(nil), shortTail...), Entry{Role: "assistant", Text: "step " + strconv.Itoa(i)})
		sm.sum = Summary{Title: title, Description: desc}
		if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
			t.Fatalf("pass %d: %s %v, want updated", i, o, err)
		}
	}
	return r, st, sm, sub, step
}

// TestATitleChangesAfterTwoDifferingPasses: through the one writer. Pass 1
// differs: the title stays, the description moves. Pass 2 differs again: the
// title is replaced. Red on a refresh that stores each answer's title as is.
func TestATitleChangesAfterTwoDifferingPasses(t *testing.T) {
	_, st, _, sub, step := holdFixture()
	step(t, 1, "Stripe webhook retry handling", "Reading the retry loop.")
	if got := st.rows[sub]; got.Title != "Nightly export repair" || got.Description != "Reading the retry loop." {
		t.Fatalf("after one differing pass: (%q, %q), want (\"Nightly export repair\", \"Reading the retry loop.\")", got.Title, got.Description)
	}
	step(t, 2, "Stripe webhook retry backoff", "Adding jitter to the backoff.")
	if got := st.rows[sub]; got.Title != "Stripe webhook retry backoff" || got.Description != "Adding jitter to the backoff." {
		t.Errorf("after two differing passes: (%q, %q), want (\"Stripe webhook retry backoff\", \"Adding jitter to the backoff.\")",
			got.Title, got.Description)
	}
}

// TestAnAgreeingPassResetsTheCount: differ, agree, differ — never two in a
// row — keeps the stored title throughout.
func TestAnAgreeingPassResetsTheCount(t *testing.T) {
	_, st, _, sub, step := holdFixture()
	step(t, 1, "Stripe webhook retry handling", "Detour into the webhook.")
	step(t, 2, "Nightly export backfill", "Back on the export.")
	step(t, 3, "Stripe webhook retry handling", "Another look at the webhook.")
	if got := st.rows[sub].Title; got != "Nightly export repair" {
		t.Errorf("stored title %q, want \"Nightly export repair\"", got)
	}
}

// TestThePromptNoLongerSaysKeepTheTitle pins the previous-title addition
// whole: labelled as possibly outdated, not to be repeated in the
// description, and no keep-it-word-for-word instruction.
func TestThePromptNoLongerSaysKeepTheTitle(t *testing.T) {
	const want = "\nThe session's previous title, which may be outdated, was \"Nightly export repair\". Reuse its words only " +
		"if it still names the job the transcript shows now. Never mention the previous title in the description."
	if got := PrevTitleInstructions("Nightly export repair"); got != want {
		t.Errorf("PrevTitleInstructions = %q\nwant %q", got, want)
	}
	if strings.Contains(SummaryInstructions+PrevTitleInstructions("x"), "word for word") {
		t.Error("the prompt still asks to keep the title word for word")
	}
}

// echoRefresh is one refresh of a session whose focus is (prev, "Earlier
// step.") answering (title, desc), and the focus stored after it.
func echoRefresh(t *testing.T, prev, title, desc string) Focus {
	t.Helper()
	r, st, sub := titledFixture(prev, shortTail, &fakeSummarizer{sum: Summary{Title: title, Description: desc}})
	if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
		t.Fatalf("refresh: %s %v, want updated", o, err)
	}
	return st.rows[sub]
}

// TestAQuotedPreviousTitleInTheDescriptionKeepsTheStoredOne: a description
// that QUOTES the previous title — straight, curly or backtick quotes — is the
// old title leaking into it: the new description is not stored, and the
// stored one ("Earlier step.") is kept rather than emptied.
func TestAQuotedPreviousTitleInTheDescriptionKeepsTheStoredOne(t *testing.T) {
	for _, desc := range []string{
		"Resolved the 'Nightly export repair' issue, now on webhooks.",
		"Resolved the \"nightly export repair\" issue, now on webhooks.",
		"Resolved the \u201cNightly Export Repair\u201d issue, now on webhooks.",
		"Resolved the \u2018Nightly export repair\u2019 issue, now on webhooks.",
		"Resolved the `Nightly export repair` issue, now on webhooks.",
		"It's done: the 'Nightly export repair' issue is closed.",
	} {
		if got := echoRefresh(t, "Nightly export repair", "Stripe webhook retry handling", desc); got.Description != "Earlier step." {
			t.Errorf("%q: stored description %q, want the stored \"Earlier step.\"", desc, got.Description)
		}
	}
}

// TestAnUnquotedMentionOfTheJobIsKept: a description that names the job a
// short title names, without quoting the title, is a correct description —
// stored. Red when any word-for-word repeat of the title dropped it.
func TestAnUnquotedMentionOfTheJobIsKept(t *testing.T) {
	for _, c := range []struct{ prev, title, desc string }{
		{"Billing export", "Billing export", "Fixed the billing export retry and moved on to the docs."},
		{"Billing export", "Stripe webhook retry handling", "The billing export is done; now on the webhook retries."},
		{"Nightly export repair", "Nightly export repair", "Quoting 'the scheduler' config: nightly export repair continues."},
	} {
		if got := echoRefresh(t, c.prev, c.title, c.desc); got.Description != c.desc {
			t.Errorf("prev %q, desc %q: stored %q, want it kept", c.prev, c.desc, got.Description)
		}
	}
}

// --- 2. the tail: pinned prompts, collapsed tools, no injected prompts --------

// TestThePersonsPromptsSurviveBeyondTheWindow: the prompt that switched the
// session to its job, followed by 60 replies, is still in the tail — on top of
// the 40-line window. Red on a tail that is only the newest 40 entries.
func TestThePersonsPromptsSurviveBeyondTheWindow(t *testing.T) {
	entries := []Entry{{Role: "user", Text: "switch to the invoice rounding bug"}}
	for i := 0; i < 60; i++ {
		entries = append(entries, Entry{Role: "assistant", Text: "reply " + strconv.Itoa(i)})
	}
	tail, _ := RenderTail(entries)
	lines := strings.Split(tail, "\n")
	if len(lines) != 41 || lines[0] != "user: switch to the invoice rounding bug" || lines[1] != "assistant: reply 20" ||
		lines[40] != "assistant: reply 59" {
		t.Errorf("tail has %d lines, first %q, second %q, last %q; want 41, the prompt, \"assistant: reply 20\", \"assistant: reply 59\"",
			len(lines), lines[0], lines[1], lines[len(lines)-1])
	}
}

// TestOnlyTheNewestThreeRealPromptsArePinned: of five old prompts (and an
// opener, which is not a real prompt), the newest three real ones are pinned.
func TestOnlyTheNewestThreeRealPromptsArePinned(t *testing.T) {
	var entries []Entry
	for _, p := range []string{"first ask about exports", "second ask about exports", "third ask about invoices",
		"fourth ask about invoices", "fifth ask about refunds", "ok continue"} {
		entries = append(entries, Entry{Role: "user", Text: p})
	}
	for i := 0; i < 45; i++ {
		entries = append(entries, Entry{Role: "assistant", Text: "reply " + strconv.Itoa(i)})
	}
	tail, _ := RenderTail(entries)
	lines := strings.Split(tail, "\n")
	want := []string{"user: third ask about invoices", "user: fourth ask about invoices", "user: fifth ask about refunds", "assistant: reply 5"}
	if len(lines) != 43 || strings.Join(lines[:4], "|") != strings.Join(want, "|") {
		t.Errorf("tail has %d lines, starting %q; want 43 starting %q", len(lines), lines[:4], want)
	}
}

// TestToolRunsAreCollapsedWithCounts: consecutive tool lines become one count
// line; a single tool line stays itself. Red on a tail with one line per call.
func TestToolRunsAreCollapsedWithCounts(t *testing.T) {
	entries := []Entry{{Role: "user", Text: "tidy the importer"}}
	for i := 0; i < 9; i++ {
		entries = append(entries, Entry{Role: "tool", Text: "Bash"})
		if i < 5 {
			entries = append(entries, Entry{Role: "tool", Text: "Edit src/importer.go"})
		}
	}
	entries = append(entries, Entry{Role: "assistant", Text: "tidied"}, Entry{Role: "tool", Text: "Read src/README.md"},
		Entry{Role: "assistant", Text: "done"})
	tail, _ := RenderTail(entries)
	const want = "user: tidy the importer\ntool: 14 calls (Bash×9, Edit×5)\nassistant: tidied\ntool: Read src/README.md\nassistant: done"
	if tail != want {
		t.Errorf("tail = %q\nwant %q", tail, want)
	}
}

// TestInjectedPromptsAreNotInTheTail: every marker in injectedPromptMarkers,
// as a user entry, is left out — so the tail is the reply alone. The control:
// a person's prompt that MENTIONS a marker after its own words is kept.
func TestInjectedPromptsAreNotInTheTail(t *testing.T) {
	for _, text := range []string{
		"This session is being continued from a previous conversation that ran out of context. Summary: ...",
		"Base directory for this skill: /opt/skills/example\n\n# Example skill",
		"Stop hook feedback: a check reported a problem",
		"<system-reminder>\nA reminder.\n</system-reminder>",
		"<task-notification>\n<task-id>abc</task-id>\n</task-notification>",
		"<local-command-caveat>Caveat: generated by a local command.</local-command-caveat>",
		"<local-command-stdout>done</local-command-stdout>",
		"<agent-message from=\"another-session\">hello</agent-message>",
		"\n\n<pasted_content id=\"1c0d\">\n<system-reminder>A wrapped reminder.</system-reminder>\n</pasted_content id=\"1c0d\">\n",
	} {
		tail, _ := RenderTail([]Entry{{Role: "user", Text: text}, {Role: "assistant", Text: "ok"}})
		if tail != "assistant: ok" {
			t.Errorf("%.40q: tail = %q, want \"assistant: ok\"", text, tail)
		}
	}
	if len(injectedPromptMarkers) != 8 {
		t.Errorf("injectedPromptMarkers has %d markers; this test covers 8 — add a case for the new one", len(injectedPromptMarkers))
	}
	tail, _ := RenderTail([]Entry{{Role: "user", Text: "why did the <system-reminder> show up twice?"}, {Role: "assistant", Text: "ok"}})
	if tail != "user: why did the <system-reminder> show up twice?\nassistant: ok" {
		t.Errorf("control: tail = %q, want the prompt kept", tail)
	}
}

// TestTheTailCapHoldsWithPinnedPrompts: a CAP guard — 200 large prompts and
// replies stay within MaxTailBytes with the pinned prompts' bytes reserved.
// It is not pinning coverage: the newest three prompts are in the window here
// anyway (TestThePersonsPromptsSurviveBeyondTheWindow and
// TestOnlyTheNewestThreeRealPromptsArePinned cover pinning).
func TestTheTailCapHoldsWithPinnedPrompts(t *testing.T) {
	var entries []Entry
	for i := 0; i < 100; i++ {
		entries = append(entries, Entry{Role: "user", Text: "ask " + strconv.Itoa(i) + " " + strings.Repeat("p", 3000)},
			Entry{Role: "assistant", Text: strings.Repeat("r", 3000)})
	}
	tail, _ := RenderTail(entries)
	if len(tail) > MaxTailBytes {
		t.Fatalf("tail is %d bytes, cap %d", len(tail), MaxTailBytes)
	}
	for _, n := range []string{"97", "98", "99"} {
		if !strings.Contains(tail, "user: ask "+n+" ") {
			t.Errorf("prompt %s is not in the tail", n)
		}
	}
}

// --- 3. the title rules -------------------------------------------------------

// TestEachTitleRuleRefusesWithItsOwnError: each fixture breaks exactly ONE
// rule (its control, beside it, differs only in that and is accepted), so the
// error is that rule's.
func TestEachTitleRuleRefusesWithItsOwnError(t *testing.T) {
	long := "Internationalization groundwork for administrator notification pipelines"
	if utf8.RuneCountInString(long) <= TitleCapRunes || len(strings.Fields(long)) > MaxTitleWords {
		t.Fatalf("instrument check: %d runes, %d words", utf8.RuneCountInString(long), len(strings.Fields(long)))
	}
	for _, c := range []struct {
		name, bad, control string
		want               error
	}{
		{"too long", long, "Internationalization groundwork for admin notifications", ErrTitleTooLong},
		{"too many words", "Fix the cron typo in the nightly export job", "Fix the cron typo in nightly export job", ErrTitleTooManyWords},
		{"opener first word", "Resume work on billing export", "Resume billing export repair", ErrTitleOpener},
		{"status update", "Billing Export Status Update", "Billing Export Status Page", ErrTitleStatusUpdate},
		{"bare PR number", "PR #4821", "Fix PR #4821 retry loop", ErrTitleBareNumber},
		{"bare issue number", "Issue 77", "Issue 77 export rounding", ErrTitleBareNumber},
		{"bare number", "#4821", "#4821 export rounding", ErrTitleBareNumber},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := Accept(Summary{Title: c.bad, Description: "Working on it."}, "", "", "")
			if !errors.Is(err, c.want) || !errors.Is(err, ErrTitleRule) {
				t.Errorf("Accept(%q) = %v, want %v", c.bad, err, c.want)
			}
			if got.Description != "Working on it." {
				t.Errorf("a title refusal lost the description: %q", got.Description)
			}
			if _, err := Accept(Summary{Title: c.control, Description: "Working on it."}, "", "", ""); err != nil {
				t.Errorf("control %q refused: %v", c.control, err)
			}
		})
	}
}

// TestSoftOpenersAreOrdinaryFirstWords: opener words that also start real job
// names are not refused as a title's first word.
func TestSoftOpenersAreOrdinaryFirstWords(t *testing.T) {
	for _, title := range []string{"Go module upgrade", "Welcome email template", "New billing page", "User signup form"} {
		if err := CheckTitle(title); err != nil {
			t.Errorf("CheckTitle(%q) = %v, want nil", title, err)
		}
	}
}

// TestTitleRuleReasonsAreFixed: each rule records its own literal reason.
func TestTitleRuleReasonsAreFixed(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{ErrTitleTooLong, "the summarizer's title was too long"},
		{ErrTitleTooManyWords, "the summarizer's title had too many words"},
		{ErrTitleOpener, "the summarizer's title opened with a filler word"},
		{ErrTitleStatusUpdate, "the summarizer's title was a status update, not the work"},
		{ErrTitleBareNumber, "the summarizer's title was only a pull request number"},
	} {
		if got := Reason(c.err); got != c.want {
			t.Errorf("Reason(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}

// TestARefusedTitleKeepsTheStoredOneAndTheNewDescription: a session with a
// title keeps it, stores the new description, and records the rule's reason
// so focus_problem shows it. With no title to keep, nothing is stored.
func TestARefusedTitleKeepsTheStoredOneAndTheNewDescription(t *testing.T) {
	sm := &fakeSummarizer{sum: Summary{Title: "Resume work on billing export", Description: "Backfill is running."}}
	r, st, sub := titledFixture("Nightly export repair", shortTail, sm)
	if o, err := r.Refresh(context.Background(), 1, sub); o != OutcomeUpdated || err != nil {
		t.Fatalf("refresh: %s %v, want updated", o, err)
	}
	if got := st.rows[sub]; got.Title != "Nightly export repair" || got.Description != "Backfill is running." {
		t.Errorf("stored (%q, %q), want (\"Nightly export repair\", \"Backfill is running.\")", got.Title, got.Description)
	}
	if got := st.errs[sub]; got != "the summarizer's title opened with a filler word" {
		t.Errorf("recorded %q", got)
	}

	sm2 := &fakeSummarizer{sum: Summary{Title: "Resume work on billing export", Description: "Backfill is running."}}
	r2, st2, sub2 := titledFixture("", shortTail, sm2)
	if o, err := r2.Refresh(context.Background(), 1, sub2); o != OutcomeFailed || !errors.Is(err, ErrTitleOpener) {
		t.Fatalf("first focus: %s %v, want failed with ErrTitleOpener", o, err)
	}
	if _, ok := st2.rows[sub2]; ok {
		t.Error("a refused first title stored a focus")
	}
	if got := st2.errs[sub2]; got != "the summarizer's title opened with a filler word" {
		t.Errorf("first focus recorded %q", got)
	}
}

// --- 4. the repo label --------------------------------------------------------

// TestRepoOf: THE ONE repository rule — a vote among the session's pull
// requests' repositories plus ONE for its checkout's (an owner/name: the
// window's GitHub repository, else an agent's), a tie to the checkout's,
// then to the newest pull request's; with no pull requests, the window's
// GitHub owner/name, then an agent's owner/name; "" when none says. An
// <owner>/<name> comes out lower-cased (one spelling). RepoKey lower-cases
// it. (No working-directory step, and no checkout-folder step: a plain
// folder — "home", "2026" — is not a repository.)
//
// Red at the commit before the plain-folder rule: every "is no repository"
// row named the folder ("home", "2026", "161", "ledger-api-fix-rounding"),
// as did "PRs that are not owner/name" and "an agent's short repository".
//
// Red on the rule before it: the checkout won over the pull requests (rows
// "hub checkout", "work elsewhere", "majority over newest"), a two-repository
// PR list named none ("newest wins a tie"), and an agent's mixed-case
// owner/name came out as written ("one spelling"). Red at the commit before
// the checkout's vote: one stray PR moved the checkout ("one stray PR …",
// "an agent's checkout votes too", "one PR each in two other …").
func TestRepoOf(t *testing.T) {
	for _, c := range []struct {
		name, github, repo string
		prs                []string
		want               string
	}{
		{"hub checkout: the PRs' majority beats the window's repository",
			"example-org/infra-hub", "infra-hub", []string{"example-org/billing", "example-org/ledger-api", "example-org/billing"},
			"example-org/billing"},
		{"work elsewhere: every PR in one other repository",
			"example-org/infra-hub", "infra-hub", []string{"example-org/ledger-api", "example-org/ledger-api"}, "example-org/ledger-api"},
		{"majority over newest: two older PRs outvote the newest one",
			"", "", []string{"example-org/report-builder", "example-org/ledger-api", "example-org/ledger-api"}, "example-org/ledger-api"},
		{"newest wins a tie",
			"", "", []string{"example-org/report-builder", "example-org/ledger-api"}, "example-org/report-builder"},
		{"newest wins a tie, whatever the names' order",
			"", "", []string{"example-org/zeta-tool", "example-org/alpha-tool"}, "example-org/zeta-tool"},
		{"the checkout wins a tie it is in, though its PR is older",
			"example-org/ledger-api", "ledger-api", []string{"example-org/report-builder", "example-org/ledger-api"}, "example-org/ledger-api"},
		{"an agent's checkout wins a tie it is in, in any case",
			"", "Example-Org/Ledger-API", []string{"example-org/report-builder", "example-org/ledger-api"}, "example-org/ledger-api"},
		{"one stray PR elsewhere only ties the checkout's vote: the checkout",
			"example-org/trunk-deploy", "trunk-deploy", []string{"example-org/report-builder"}, "example-org/trunk-deploy"},
		{"an agent's checkout votes too",
			"", "Example-Org/Trunk-Deploy", []string{"example-org/report-builder"}, "example-org/trunk-deploy"},
		{"two PRs elsewhere outvote the checkout",
			"example-org/trunk-deploy", "trunk-deploy", []string{"example-org/report-builder", "example-org/report-builder"},
			"example-org/report-builder"},
		{"one PR each in two other repositories: each ties the checkout's vote, the checkout wins",
			"example-org/infra-hub", "", []string{"example-org/report-builder", "example-org/ledger-api"}, "example-org/infra-hub"},
		{"the checkout does not win when it is outvoted, its own PR counted",
			"example-org/ledger-api", "", []string{"example-org/report-builder", "example-org/report-builder", "example-org/report-builder",
				"example-org/ledger-api"}, "example-org/report-builder"},
		{"a folder name has no vote: one PR elsewhere wins",
			"", "trunk-deploy", []string{"example-org/report-builder"}, "example-org/report-builder"},
		{"a PR repository counts case-insensitively",
			"", "", []string{"example-org/report-builder", "Example-Org/Ledger-API", "example-org/ledger-api"}, "example-org/ledger-api"},
		{"no PRs: the window's GitHub repository",
			"example-org/ledger-api", "ledger-api-fix-rounding", nil, "example-org/ledger-api"},
		{"no PRs, no GitHub repository: a checkout folder is no repository",
			"", "ledger-api-fix-rounding", nil, ""},
		{"a plain folder (a home directory) is no repository", "", "home", nil, ""},
		{"a plain folder (a year) is no repository", "", "2026", nil, ""},
		{"a plain folder (a number) is no repository", "", "161", nil, ""},
		{"a plain folder with PRs elsewhere: the PRs' repository",
			"", "2026", []string{"example-org/report-builder"}, "example-org/report-builder"},
		{"a GitHub checkout with no PRs: its repository, not its folder",
			"example-org/ledger-api", "2026", nil, "example-org/ledger-api"},
		{"PRs that are not owner/name are not PRs",
			"", "ledger-api-fix-rounding", []string{"report-builder", "a/b/c"}, ""},
		{"one spelling: an agent's owner/name lower-cased",
			"", "Example-Org/Ledger-API", nil, "example-org/ledger-api"},
		{"an agent's short repository name is no owner/name: none",
			"", "Ledger-Notes", nil, ""},
		{"a path is no folder name", "", "a/b/c", nil, ""},
		{"nothing", "", "", nil, ""},
	} {
		if got := RepoOf(c.github, c.repo, c.prs); got != c.want {
			t.Errorf("%s: RepoOf(%q, %q, %q) = %q, want %q", c.name, c.github, c.repo, c.prs, got, c.want)
		}
	}
	if got := RepoKey(" Example-Org/Ledger-API "); got != "example-org/ledger-api" {
		t.Errorf("RepoKey = %q", got)
	}
}
