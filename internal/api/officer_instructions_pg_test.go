package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// officer_propose_instructions end to end (officer_instructions.go, builtin
// charter_proposals.go, migration 0253): the officer's own tool through the
// agent door, its owner's Apply, Don't apply and Revert through the officer
// page's real routes on a signed-in session, and the type's row read back.
// The world's officer is marketing:example, type "marketing", whose charter
// is "neutral fixture charter" at version 1 (newOutboundWorldWith).

// instructionsFixtureCharter is the world's type's charter.
const instructionsFixtureCharter = "neutral fixture charter"

// newInstructionsWorld is an outbound world (no grant).
func newInstructionsWorld(t *testing.T) *outboundWorld {
	t.Helper()
	return newOutboundWorldWith(t, false, outboundFixture{})
}

// propose runs officer_propose_instructions as the world's instance with args.
func (w *outboundWorld) propose(args map[string]any) string {
	w.t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	return w.call(officers.ToolProposeInstructions, string(b))
}

// typeState is the world's type as the store reads it.
func (w *outboundWorld) typeState() builtin.TypeCharterState {
	w.t.Helper()
	st, err := w.store.TypeCharter(w.ctx, 1, "marketing")
	if err != nil {
		w.t.Fatal(err)
	}
	return st
}

// instructionsPost submits the officer page's form verb (apply, decline,
// revert) as user 1's browser session.
func (w *outboundWorld) instructionsPost(verb string, form url.Values) *httptest.ResponseRecorder {
	return w.do("POST", "/officers/"+builtinOfficerID+"/instructions/"+verb, form.Encode(), w.operatorForm)
}

// officerPage (officer_needs_you_pg_test.go) is the page as user 1 reads it.

// proposeOK files a proposal of text and fails the test on a refusal.
func (w *outboundWorld) proposeOK(text string) builtin.CharterProposal {
	w.t.Helper()
	out := w.propose(map[string]any{"summary": "Thank the reader first", "reason": "You said my replies sounded abrupt", "new_charter": text})
	if isToolErr(out) {
		w.t.Fatalf("propose: %s", out)
	}
	st := w.typeState()
	if st.Proposal == nil {
		w.t.Fatalf("propose answered %s but stored no proposal", out)
	}
	return *st.Proposal
}

// assertUnchanged fails unless the type is still the fixture's: version 1,
// its charter, name and policy, written by nobody named.
func (w *outboundWorld) assertUnchanged(what string) {
	w.t.Helper()
	st := w.typeState()
	if st.Version != 1 || st.Charter != instructionsFixtureCharter || st.Name != "Example" || string(st.Policy) != "{}" || len(st.History) != 0 {
		w.t.Fatalf("%s changed the type: version %d, charter %q, name %q, policy %s, history %d", what, st.Version, st.Charter, st.Name, st.Policy, len(st.History))
	}
}

// TestAProposalFilesACardAndChangesNothing: the tool stores ONE proposal on
// the officer's own type and writes nothing else; the officer's page draws
// it as a card with the before/after.
func TestAProposalFilesACardAndChangesNothing(t *testing.T) {
	w := newInstructionsWorld(t)
	out := w.propose(map[string]any{"summary": "Thank the reader first", "reason": "You said my replies sounded abrupt",
		"patch": []map[string]string{{"find": "neutral", "replace": "warm"}}})
	if isToolErr(out) || !strings.Contains(out, `"applied":false`) {
		t.Fatalf("propose: %s", out)
	}
	w.assertUnchanged("a proposal")
	st := w.typeState()
	p := st.Proposal
	if p == nil || p.Charter != "warm fixture charter" || p.BaseVersion != 1 || p.BaseCharter != instructionsFixtureCharter || p.Officer != builtinOfficerID ||
		p.Summary != "Thank the reader first" || p.Reason != "You said my replies sounded abrupt" {
		t.Fatalf("stored proposal %+v", p)
	}
	page := w.officerPage()
	for _, want := range []string{`data-proposal="` + p.ID + `" data-proposal-state="open"`, `data-proposal-summary>Thank the reader first</p>`,
		`data-diff="removed"><span class="sr-only">Removed: </span>neutral fixture charter</div>`,
		`data-diff="added"><span class="sr-only">Added: </span>warm fixture charter</div>`, `data-proposal-apply>Apply</button>`} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	// One open proposal per type: a second is refused, the first kept.
	if out := w.propose(map[string]any{"summary": "Another change", "reason": "A second idea", "new_charter": "other text"}); !strings.Contains(toolError(out), "already have a proposed change waiting") {
		t.Fatalf("a second open proposal: %s", out)
	}
	if again := w.typeState(); again.Proposal == nil || again.Proposal.ID != p.ID {
		t.Fatalf("the second proposal replaced the first: %+v", again.Proposal)
	}
}

// TestApplyWritesANewVersionThroughTheTypePutPath: Apply writes the proposed
// text as version 2 with the type PUT's version bump, keeps version 1 in the
// history, records it as the owner's approval and clears the proposal — and
// writes the name and policy back unchanged.
func TestApplyWritesANewVersionThroughTheTypePutPath(t *testing.T) {
	w := newInstructionsWorld(t)
	p := w.proposeOK("warm fixture charter")
	rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=instructions-applied") {
		t.Fatalf("apply: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	st := w.typeState()
	if st.Version != 2 || st.Charter != "warm fixture charter" || st.Source != builtin.CharterSourceProposal || st.By != 1 || st.Proposal != nil ||
		st.Name != "Example" || string(st.Policy) != "{}" {
		t.Fatalf("after apply: version %d %q source %q by %d proposal %v name %q policy %s", st.Version, st.Charter, st.Source, st.By, st.Proposal, st.Name, st.Policy)
	}
	if len(st.History) != 1 || st.History[0].Version != 1 || st.History[0].Charter != instructionsFixtureCharter {
		t.Fatalf("history %+v, want version 1's text kept", st.History)
	}
	// The same card's Apply again applies nothing more.
	if rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}}); rec.Code != http.StatusConflict {
		t.Fatalf("a second apply: %d", rec.Code)
	}
	if st := w.typeState(); st.Version != 2 {
		t.Fatalf("a second apply wrote version %d", st.Version)
	}
}

// TestApplyNeverWritesThePolicy: Apply writes the charter only — the
// type's name and policy as they are at Apply, never as they were when the
// officer proposed — so a policy its owner changed in between is kept.
func TestApplyNeverWritesThePolicy(t *testing.T) {
	w := newInstructionsWorld(t)
	p := w.proposeOK("warm fixture charter")
	if err := w.store.PutType(w.ctx, 1, builtin.Type{Key: "marketing", Name: "Example", Charter: instructionsFixtureCharter, Policy: json.RawMessage(`{"capabilities":["contacts"]}`)}); err != nil {
		t.Fatal(err)
	}
	if rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("apply after the policy changed: %d", rec.Code)
	}
	st := w.typeState()
	if st.Version != 2 || st.Charter != "warm fixture charter" || string(st.Policy) != `{"capabilities": ["contacts"]}` || st.Name != "Example" {
		t.Fatalf("apply: version %d %q name %q policy %s", st.Version, st.Charter, st.Name, st.Policy)
	}
}

// TestDeclineChangesNothingAndTellsTheOfficer: Don't apply clears the
// proposal, writes nothing else, and queues the officer one
// instructions.declined item saying so.
func TestDeclineChangesNothingAndTellsTheOfficer(t *testing.T) {
	w := newInstructionsWorld(t)
	p := w.proposeOK("warm fixture charter")
	rec := w.instructionsPost("decline", url.Values{"proposal": {p.ID}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=instructions-declined") {
		t.Fatalf("decline: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	w.assertUnchanged("a decline")
	if st := w.typeState(); st.Proposal != nil {
		t.Fatalf("the proposal is still open: %+v", st.Proposal)
	}
	var kind, subject, outcome string
	var origin *string
	if err := w.f.pool.QueryRow(authz.System(w.ctx), `SELECT kind, subject_key, payload->>'outcome', origin FROM officer_items
		WHERE owner_id = 1 AND officer = $1 AND kind = 'instructions.declined'`, builtinOfficerID).Scan(&kind, &subject, &outcome, &origin); err != nil {
		t.Fatalf("the officer was not told: %v", err)
	}
	if subject != "proposal:"+p.ID || outcome != "declined" || origin == nil || *origin != officers.OriginOwner {
		t.Fatalf("the item: %s %s %s %v", kind, subject, outcome, origin)
	}
}

// TestRevertWritesVersionNPlusOneEqualToNMinusOne: after an applied change
// (version 2), Revert writes version 3 whose text is version 1's — never
// rewinding the number — and keeps version 2 in the history.
func TestRevertWritesVersionNPlusOneEqualToNMinusOne(t *testing.T) {
	w := newInstructionsWorld(t)
	p := w.proposeOK("warm fixture charter")
	if rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}}); rec.Code != http.StatusSeeOther {
		t.Fatalf("apply: %d", rec.Code)
	}
	// A revert against a version the page did not show is refused.
	if rec := w.instructionsPost("revert", url.Values{"version": {"1"}}); rec.Code != http.StatusConflict {
		t.Fatalf("a revert of a stale page: %d", rec.Code)
	}
	if !strings.Contains(w.officerPage(), `title="Restore version 1 as a new version">Revert</button>`) {
		t.Fatalf("the page offers no Revert to version 1")
	}
	rec := w.instructionsPost("revert", url.Values{"version": {"2"}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=instructions-reverted") {
		t.Fatalf("revert: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	st := w.typeState()
	if st.Version != 3 || st.Charter != instructionsFixtureCharter || st.Source != builtin.CharterSourceRevert || st.By != 1 {
		t.Fatalf("after revert: version %d %q source %q by %d", st.Version, st.Charter, st.Source, st.By)
	}
	if len(st.History) != 2 || st.History[0].Version != 2 || st.History[0].Charter != "warm fixture charter" || st.History[1].Version != 1 {
		t.Fatalf("history %+v", st.History)
	}
}

// TestAProposalForAnotherTypeIsRefused: an officer proposes for its OWN type
// only; an argument naming another is refused and nothing is stored on
// either type.
func TestAProposalForAnotherTypeIsRefused(t *testing.T) {
	w := newInstructionsWorld(t)
	if err := w.store.PutType(w.ctx, 1, builtin.Type{Key: "support", Name: "Support", Charter: "support fixture charter"}); err != nil {
		t.Fatal(err)
	}
	for _, arg := range []string{"type_key", "type", "key"} {
		out := w.propose(map[string]any{"summary": "Thank the reader first", "reason": "You said my replies sounded abrupt", "new_charter": "taken over", arg: "support"})
		if !strings.Contains(toolError(out), "your OWN instructions only (type marketing)") {
			t.Errorf("%s naming another type: %s", arg, out)
		}
	}
	w.assertUnchanged("a proposal for another type")
	if st := w.typeState(); st.Proposal != nil {
		t.Fatalf("a refused proposal was stored: %+v", st.Proposal)
	}
	other, err := w.store.TypeCharter(w.ctx, 1, "support")
	if err != nil {
		t.Fatal(err)
	}
	if other.Charter != "support fixture charter" || other.Version != 1 || other.Proposal != nil {
		t.Fatalf("the other type was touched: %+v", other)
	}
	// control: naming its own type is accepted
	if out := w.propose(map[string]any{"summary": "Thank the reader first", "reason": "You said my replies sounded abrupt", "new_charter": "warm", "type_key": "marketing"}); isToolErr(out) {
		t.Fatalf("control: naming its own type: %s", out)
	}
}

// TestAProposalCannotTouchPolicy: an argument for the type's name, policy,
// capabilities or kpis is refused, and nothing is stored.
func TestAProposalCannotTouchPolicy(t *testing.T) {
	w := newInstructionsWorld(t)
	for arg, v := range map[string]any{"policy": map[string]any{"capabilities": []string{"outbound_drafts"}}, "capabilities": []string{"outbound_drafts"},
		"kpis": []string{"post.reach@1"}, "name": "Renamed", "Policy": map[string]any{}} {
		out := w.propose(map[string]any{"summary": "Thank the reader first", "reason": "You said my replies sounded abrupt", "new_charter": "warm", arg: v})
		if !strings.Contains(toolError(out), "a proposal changes only the text of your instructions: "+arg+" cannot be proposed") {
			t.Errorf("%s: %s", arg, out)
		}
	}
	w.assertUnchanged("a policy proposal")
	if st := w.typeState(); st.Proposal != nil {
		t.Fatalf("a refused proposal was stored: %+v", st.Proposal)
	}
}

// TestTheNoAnswerDefaultNeverApplies: a proposal nobody answers is never
// applied — past its lifetime the page draws it expired with no Apply, Apply
// is refused, the charter is unchanged, and the officer may propose again.
func TestTheNoAnswerDefaultNeverApplies(t *testing.T) {
	w := newInstructionsWorld(t)
	p := w.proposeOK("warm fixture charter")
	aged := time.Now().Add(-builtin.ProposalLifetime - time.Minute).UTC().Format(time.RFC3339Nano)
	if _, err := w.f.pool.Exec(authz.System(w.ctx), `UPDATE officer_types SET charter_proposal = jsonb_set(charter_proposal, '{at}', to_jsonb($1::text))
		WHERE owner_id = 1 AND key = 'marketing'`, aged); err != nil {
		t.Fatal(err)
	}
	page := w.officerPage()
	if !strings.Contains(page, `data-proposal-state="expired"`) || strings.Contains(page, "data-proposal-apply") {
		t.Fatalf("the expired proposal is not drawn expired without Apply")
	}
	if rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}}); rec.Code != http.StatusConflict {
		t.Fatalf("apply of an expired proposal: %d", rec.Code)
	}
	w.assertUnchanged("an expired proposal")
	next := w.proposeOK("another fixture charter")
	if next.ID == p.ID {
		t.Fatal("the expired proposal was not replaced")
	}
	w.assertUnchanged("a proposal replacing an expired one")
}

// TestAManagedTypeShowsTheDiffersFromSourceMarker: a type its source pushes
// through PUT /api/officers/types/{key} shows nothing until an approved
// change makes it differ; then the Apply's notice and the page say so with
// the text to copy, until the source pushes that text.
func TestAManagedTypeShowsTheDiffersFromSourceMarker(t *testing.T) {
	w := newInstructionsWorld(t)
	put := func(charter string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"name": "Example", "charter": charter,
			"policy": map[string]any{"starter_prompts": []string{"What did you post today?", "What is next?", "Anything stuck?"}}})
		if rec := w.do("PUT", "/api/officers/types/marketing", string(body), bearerTok(w.ownerToken(t))); rec.Code != http.StatusOK {
			t.Fatalf("type put: %d %s", rec.Code, rec.Body.String())
		}
	}
	put(instructionsFixtureCharter)
	if strings.Contains(w.officerPage(), "data-charter-differs-from-source") {
		t.Fatal("control: the pushed text itself is marked as differing")
	}
	p := w.proposeOK("warm fixture charter")
	if !strings.Contains(w.officerPage(), "data-proposal-differs-from-source") {
		t.Error("the managed type's card does not warn before Apply")
	}
	rec := w.instructionsPost("apply", url.Values{"proposal": {p.ID}})
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "notice=instructions-applied-differs") {
		t.Fatalf("apply: %d %s", rec.Code, rec.Header().Get("Location"))
	}
	page := w.officerPage()
	if !strings.Contains(page, "data-charter-differs-from-source") || !strings.Contains(page, `aria-label="The current instructions, to copy">warm fixture charter</textarea>`) {
		t.Fatal("the page does not say the approved change differs from its source, with the text to copy")
	}
	// The source carries the change: the marker goes.
	put("warm fixture charter")
	if strings.Contains(w.officerPage(), "data-charter-differs-from-source") {
		t.Fatal("the marker stays after the source pushed the approved text")
	}
}
