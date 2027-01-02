package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// THE SESSION_SUCCESSIONS WRITER LEDGER (migration 0100; docs/design/
// chief-in-agent-view.md 3.2): asserted over the Go source, failing when a set
// GROWS or SHRINKS.
//
//   - in the store, the SQL that writes chief_proposals is in exactly
//     these functions, and in no other file;
//   - in internal/api, each writer has its one named caller: the proposal
//     (succession_propose), the decline (the card's Not now), supersede (the
//     successor running), the push mark (the 30 s timer) and the seen mark
//     (the successor's view);
//   - the link is reached only inside ReserveHostDispatch's transaction.
func TestTheSuccessionWritersAreALedger(t *testing.T) {
	assertCallers(t, ".", "CreateProposal", []string{"chief_proposal.go:fileProposal"})
	assertCallers(t, ".", "fileProposal", []string{"end_session.go:proposeEnd", "succession.go:toolSuccessionPropose"})
	// 0101: an end_session's tap and its settling, and the ONE host close a
	// tap reaches.
	assertCallers(t, ".", "StartEnd", []string{"end_session.go:acceptEndSession"})
	assertCallers(t, ".", "RecordEnd", []string{"end_session.go:settleEnd"})
	// 🔴 And ONE more, not on a tap: a host officer's scale-to-zero closes the
	// window muster recorded for that instance (officer_host.go hostStop,
	// reached only from the wake loop's officerFleet.Stop:
	// TestTheHostOfficerSeamsAreALedger; docs/design/officers-on-hosts.md,
	// open question 1).
	// And the chief on a host's own window, on the owner's chief_restart from
	// one of their own sessions (chief_host_turns.go toolChiefRestartOnHost;
	// three components PR 5b), or when its owner chooses on the Runs on form that it
	// runs as something else there: the window muster recorded for the chief, through
	// the one close that never cuts off a message just pasted.
	assertCallers(t, ".", "CloseAgent", []string{"end_session.go:closeEndedWindow", "officer_host.go:hostStop",
		"chief_host_turns.go:closeHostChiefWindow",
		// …and a REPLACED chief spawn's window, from its late reply (PR 5b round 1, F2).
		"chief_host_turns.go:closeReplacedChiefWindow",
		// …and the chief's window on a machine once its row is removed by the
		// owner's confirmed replacement with a pod chief (three components PR 5c).
		"chief_host_move.go:retireHostChiefRow"})
	assertCallers(t, ".", "closeHostChiefWindow", []string{"chief_host.go:closeHostChiefFor", "chief_host_turns.go:toolChiefRestartOnHost"})
	assertCallers(t, ".", "closeHostChiefFor", []string{"chief_host.go:handleAccountChiefHost"})
	assertCallers(t, ".", "retireHostChiefRow", []string{"chief_replace.go:replaceChief"})
	assertCallers(t, ".", "closeEndedWindow", []string{"end_session.go:acceptEndSession"})
	assertCallers(t, ".", "acceptEndSession", []string{"chief_proposal.go:acceptProposal"})
	assertCallers(t, ".", "DeclineProposal", []string{"chief_proposal.go:proposalForAnswer"})
	assertCallers(t, ".", "MarkSuperseded", []string{"succession.go:successionDispatchMoved"})
	assertCallers(t, ".", "SetSuccessionNotified", []string{"succession.go:armSuccessionPush"})
	assertCallers(t, ".", "SetSuccessorSeen", []string{"succession.go:predecessorForView"})
	assertCallers(t, ".", "successionDispatchMoved", []string{"host_dispatch.go:endHostDispatch", "host_dispatch_reconcile.go:reconcileListing"})
	assertCallers(t, filepath.Join("..", "plugins"), "linkSuccessionTx", []string{"host_dispatches.go:ReserveHostDispatch"})

	src, err := os.ReadFile(filepath.Join("..", "plugins", "chief_proposals.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, "chief_proposals.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var writers []string
	for _, d := range af.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		body := string(src[fset.Position(fd.Body.Pos()).Offset:fset.Position(fd.Body.End()).Offset])
		if strings.Contains(body, "INSERT INTO chief_proposals") || strings.Contains(body, "UPDATE chief_proposals") {
			writers = append(writers, fd.Name.Name)
		}
	}
	slices.Sort(writers)
	want := []string{"CreateProposal", "DeclineProposal", "MarkSuperseded", "RecordEnd", "SetSuccessionNotified", "SetSuccessorSeen", "StartEnd", "linkSuccessionTx"}
	if !slices.Equal(writers, want) {
		t.Errorf("chief_proposals is written by %v\nwant exactly %v", writers, want)
	}
	files, _ := filepath.Glob(filepath.Join("..", "plugins", "*.go"))
	files2, _ := filepath.Glob("*.go")
	for _, f := range append(files, files2...) {
		if strings.HasSuffix(f, "_test.go") || filepath.Base(f) == "chief_proposals.go" {
			continue
		}
		b, _ := os.ReadFile(f)
		if strings.Contains(string(b), "INSERT INTO chief_proposals") || strings.Contains(string(b), "UPDATE chief_proposals") {
			t.Errorf("%s writes chief_proposals", f)
		}
	}
}

// TestTheViewHeaderNamesSuccessionOnlyWhenOffered: the chief's header for a
// view line says how to continue the session — the tool, the binding, and
// that nothing starts until the owner taps — only when the tool is offered.
func TestTheViewHeaderNamesSuccessionOnlyWhenOffered(t *testing.T) {
	about := &chatSubject{SessionKey: "opencode:ses_0hdrfixture", Runtime: "opencode", Host: "ws", Tmux: "main:3"}
	off := viewChiefTurnText(about, "continue it")
	if strings.Contains(off, "succession_propose") {
		t.Errorf("the header names succession_propose while it is not offered:\n%s", off)
	}
	about.CanSucceed = true
	on := viewChiefTurnText(about, "continue it")
	want := "If your owner asks for a new session that continues this one (copy its kickoff and run it), call succession_propose with " +
		"successor_of: \"opencode:ses_0hdrfixture\", succession: replace, spinoff or ? (when they did not say which), and prompt_from: " +
		"{ref, block} naming the kickoff in session_context's tail. muster copies the kickoff and shows your owner a card; nothing " +
		"starts until they tap it.\n---\ncontinue it"
	if !strings.HasSuffix(on, want) {
		t.Errorf("the header with succession offered:\n%s\nwant it to end with:\n%s", on, want)
	}
}
