package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/officers/builtin"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN OFFICER IMPROVES ITS OWN INSTRUCTIONS (operator: "chat with them and
// say, You did this task a little bit wrong, here's how you can do it better,
// and then it would be able to just fix itself"; builtin
// charter_proposals.go, migration 0253).
//
//	officer_propose_instructions{summary, reason, new_charter | patch}
//	POST /officers/{officer}/instructions/apply    {proposal}  its owner's Apply
//	POST /officers/{officer}/instructions/decline  {proposal}  Don't apply
//	POST /officers/{officer}/instructions/revert   {version}   back to the version before
//
// 🔴 THE OFFICER PROPOSES, ITS OWNER APPROVES. The tool stores a proposal and
// NOTHING else; the officer's page draws its owner a card — the decision,
// why, the recommendation and what happens with no answer (the ask contract,
// officers.CheckAskContract) and a before/after of the text computed HERE
// from the stored texts (charterDiff), never anything the officer drew. Only
// a signed-in Apply by a person who may change the officer (controlTarget)
// writes it, through putOfficerType: the type PUT's own path.
//
// 🔴 ITS OWN TYPE'S TEXT, NOTHING ELSE. The type is the one its def names
// (builtin.Charter.TypeKey) — an argument naming another is refused — and an
// argument naming its name, policy, capabilities or kpis is refused: Apply
// writes the type's CURRENT name and policy back unchanged, compare-and-set
// on them and on the version proposed against (builtin.Type.IfVersion).
//
// 🔴 NO ANSWER APPLIES NOTHING. The no-answer default is "Don't apply"; a
// proposal unanswered for builtin.ProposalLifetime expires, and Apply then
// refuses it. Nothing but Apply ever writes a proposal's text.
//
// 🔴 A MANAGED TYPE'S DRIFT IS SHOWN, NEVER SILENT. A type its source pushes
// (PUT /api/officers/types/{key}: `muster officer type put` from wherever its
// charters are kept) records what it pushed (charter_pushed_sha256). An
// approved change makes the type differ from it; the card's notice and the
// Instructions section say so, with the text to copy, until the source
// pushes it (or the next push overwrites it).
// ---------------------------------------------------------------------------

// The proposal tool's bounds and options.
const (
	// maxCharterPatches bounds a proposal's patch: a bigger change sends
	// new_charter.
	maxCharterPatches = 20
	// instructionsApplyLabel and instructionsDeclineLabel are the card's two answers.
	instructionsApplyLabel   = "Apply"
	instructionsDeclineLabel = "Don't apply"
)

// proposeInstructionsToolDef is officer_propose_instructions' definition.
func proposeInstructionsToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: officers.ToolProposeInstructions,
		Description: "PROPOSE a change to your OWN instructions (your charter) — for example after your owner corrected how you did something and the correction should hold " +
			"for your future work. It changes NOTHING by itself: muster shows your owner a card with your summary, your reason and the before and after of the text, " +
			"and only their Apply writes it, as a new version (the old one is kept; they can revert it). If nobody answers, nothing changes. " +
			"Send the whole new text as new_charter, or a small edit as patch: [{find, replace}], each find appearing exactly once. " +
			"Only your own instructions' text: never your name, policy, capabilities or kpis. One proposal may wait at a time. " +
			"If they decline, muster queues you an " + officers.InstructionsDeclinedKind + " item: do not propose the same change again unless they ask.",
		Parameters: objSchema(map[string]any{
			"summary": map[string]any{"type": "string", "maxLength": officers.MaxAskDecisionRunes,
				"description": "What changes, in a few plain words, on one line (\"Check the post's length before drafting it\"). No ids or markup."},
			"reason": map[string]any{"type": "string", "maxLength": officers.MaxAskWhyNowRunes,
				"description": "Why, in your owner's terms, on one line: the correction they made (\"You said my last drafts ran too long\")."},
			"new_charter": strProp("The whole new text of your instructions (markdown). Send this OR patch."),
			"patch": map[string]any{"type": "array", "maxItems": maxCharterPatches,
				"description": "A small edit instead of new_charter: each find is replaced by its replace, in order; each find must appear exactly once.",
				"items":       objSchema(map[string]any{"find": strProp("Text in your current instructions, exactly."), "replace": strProp("What it becomes (\"\" removes it).")}, "find", "replace")},
		}, "summary", "reason")}
}

// proposalForbiddenArgs are the arguments a proposal may not carry: what it
// cannot change (lower-case; matched case-insensitively).
var proposalForbiddenArgs = []string{"name", "policy", "capabilities", "kpis", "starter_prompts", "charter_version", "version"}

// proposalTypeArgs are the arguments that may NAME a type: refused unless
// they name the officer's own.
var proposalTypeArgs = []string{"type", "type_key", "key"}

// charterPatch is one {find, replace} of a proposal's patch.
type charterPatch struct {
	Find    *string `json:"find"`
	Replace *string `json:"replace"`
}

// applyCharterPatch is text with each patch applied in order, or why not.
func applyCharterPatch(text string, patch []charterPatch) (string, error) {
	if len(patch) == 0 {
		return "", errors.New("patch is empty: send at least one {find, replace}, or new_charter")
	}
	if len(patch) > maxCharterPatches {
		return "", fmt.Errorf("patch has %d edits, at most %d: send new_charter instead", len(patch), maxCharterPatches)
	}
	for i, p := range patch {
		if p.Find == nil || p.Replace == nil {
			return "", fmt.Errorf("patch[%d] needs both find and replace", i)
		}
		find := strings.ReplaceAll(*p.Find, "\r\n", "\n")
		if find == "" {
			return "", fmt.Errorf("patch[%d].find is empty", i)
		}
		switch n := strings.Count(text, find); n {
		case 1:
			text = strings.Replace(text, find, strings.ReplaceAll(*p.Replace, "\r\n", "\n"), 1)
		case 0:
			return "", fmt.Errorf("patch[%d].find does not appear in your instructions: call %s and copy it exactly", i, officers.ToolBrief)
		default:
			return "", fmt.Errorf("patch[%d].find appears %d times: make it longer so it appears once", i, n)
		}
	}
	return text, nil
}

// proposalContract is the card's ask contract for a proposal with summary
// and reason against version: a DECISION whose no-answer default is Don't
// apply — checked by the contract's one validator, so its lines carry no ids
// or markup and fit the card.
//
// 🔴 MUSTER RECOMMENDS NOTHING HERE. It cannot know whether the officer's
// change is good, nor even that a correction happened (the officer says so;
// that is untrusted). The validator needs a decision's recommend to be one of
// its options, so it is the safe default — the no-answer one, which changes
// nothing — and the card never draws it as advice (proposalCardHTML).
func proposalContract(summary, reason string, version int) (officers.AskContract, []officers.AskProblem) {
	return officers.CheckAskContract(officers.AskContractInput{
		Kind: officers.AskKindDecision, Decision: summary, WhyNow: reason,
		Options: []officers.AskOption{
			{Label: instructionsApplyLabel, Effect: "Saves this as its instructions, version " + strconv.Itoa(version+1) + ". Version " + strconv.Itoa(version) + " is kept and can be restored."},
			{Label: instructionsDeclineLabel, Effect: "Nothing changes, and it is told you declined."},
		},
		Recommend: instructionsDeclineLabel, RecommendWhy: "Nothing changes unless you choose Apply.",
		IfNoAnswer: "Nothing changes: its instructions stay as they are.", OnExpiry: instructionsDeclineLabel,
	})
}

// proposalProblems words the contract's problems for the tool's caller in
// ITS field names (summary, reason).
func proposalProblems(probs []officers.AskProblem) string {
	rename := strings.NewReplacer("decision", "summary", "why_now", "reason")
	out := make([]string, 0, len(probs))
	for _, p := range probs {
		out = append(out, rename.Replace(p.Message))
	}
	return strings.Join(out, "; ")
}

// officerProposeInstructions is officer_propose_instructions for instance a
// of builtin officer o (dispatchOfficerTool has bound a to o).
func (s *Server) officerProposeInstructions(ctx context.Context, a agents.Agent, o officers.Officer, arguments string) string {
	if !o.IsBuiltin() || s.officerStore == nil {
		return toolErr("%s is not one of officer %s's tools: its instructions are not kept in muster", officers.ToolProposeInstructions, o.ID)
	}
	// 🔴 ONLY IN ITS OWNER'S CHAT (officers.OperatorChatOnlyTool; dispatch
	// refuses every other caller first), and only while that person may still
	// decide its work — as the acting own-state tools (officer_own_state.go).
	uid, ok := operatorChatUserOf(ctx, o)
	if !ok {
		return toolErr(operatorChatOnly, officers.ToolProposeInstructions)
	}
	if _, ok := s.chatPersonPrincipal(ctx, o, uid); !ok {
		return toolErr("the person in this chat can no longer decide officer %s's work: %s is refused", o.ID, officers.ToolProposeInstructions)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &raw); err != nil {
		return toolErr("arguments are {summary, reason, new_charter} or {summary, reason, patch}")
	}
	octx := s.officerPrincipal(ctx, o.Owner)
	c, err := s.officerStore.CharterOf(octx, o.Owner, o.ID)
	if err != nil {
		if errors.Is(err, builtin.ErrNotFound) {
			return toolErr("your instructions are not kept in muster's store: there is nothing to propose a change to")
		}
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolProposeInstructions, err)
		return toolErr("your instructions could not be read just now: try again in a moment")
	}
	for k, v := range raw {
		lk := strings.ToLower(k)
		for _, f := range proposalForbiddenArgs {
			if lk == f {
				return toolErr("a proposal changes only the text of your instructions: %s cannot be proposed (your owner changes it on your page)", k)
			}
		}
		for _, f := range proposalTypeArgs {
			var named string
			if lk == f && (json.Unmarshal(v, &named) != nil || named != c.TypeKey) {
				return toolErr("you may propose a change to your OWN instructions only (type %s): %s names another", c.TypeKey, k)
			}
		}
	}
	var in struct {
		Summary    string         `json:"summary"`
		Reason     string         `json:"reason"`
		NewCharter *string        `json:"new_charter"`
		Patch      []charterPatch `json:"patch"`
	}
	if err := json.Unmarshal([]byte(orEmptyJSON(arguments)), &in); err != nil {
		return toolErr("arguments are {summary, reason, new_charter} or {summary, reason, patch: [{find, replace}]}")
	}
	_, hasPatch := raw["patch"]
	if (in.NewCharter != nil) == hasPatch {
		return toolErr("send exactly one of new_charter (the whole new text) or patch (a small edit)")
	}
	if _, probs := proposalContract(in.Summary, in.Reason, c.Version); len(probs) > 0 {
		return toolErr("the proposal was not filed: %s", proposalProblems(probs))
	}
	// The card's own lines: nothing its owner could not see (the text itself
	// is checked by the store, builtin.ProposeCharter).
	for _, f := range []struct{ what, text string }{{"your summary", in.Summary}, {"your reason", in.Reason}} {
		if err := builtin.CheckProposedText(f.what, f.text); err != nil {
			return toolErr("the proposal was not filed: %s", strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": "))
		}
	}
	text := ""
	if in.NewCharter != nil {
		text = strings.ReplaceAll(*in.NewCharter, "\r\n", "\n")
	} else if text, err = applyCharterPatch(c.Text, in.Patch); err != nil {
		return toolErr("the proposal was not filed: %v", err)
	}
	p, err := s.officerStore.ProposeCharter(octx, o.Owner, c.TypeKey, c.Version, builtin.CharterProposal{Officer: o.ID, Instance: a.Name,
		Summary: strings.TrimSpace(in.Summary), Reason: strings.TrimSpace(in.Reason), Charter: text}, time.Now())
	switch {
	case err == nil:
	case errors.Is(err, builtin.ErrProposalOpen):
		return toolErr("you already have a proposed change waiting for your owner: wait for their answer (one at a time)")
	case errors.Is(err, builtin.ErrDeclinedRecently):
		return toolErr("the proposal was not filed: your owner declined your last proposed change to your instructions less than an hour ago. " +
			"Do not propose again yet; if you are unsure what they want, ask them in this chat")
	case errors.Is(err, builtin.ErrStale):
		return toolErr("your instructions changed while you drafted this: call %s, then propose again against them", officers.ToolBrief)
	case errors.Is(err, builtin.ErrInvalid):
		return toolErr("the proposal was not filed: %s", strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": "))
	default:
		s.logger.Printf("officers: %s %s: %v", a.Name, officers.ToolProposeInstructions, err)
		return toolErr("the proposal could not be filed just now: try again in a moment")
	}
	s.logger.Printf("officers: %s proposed %s, a change to type %s's instructions (against version %d)", a.Name, p.ID, c.TypeKey, c.Version)
	return toolJSON(map[string]any{"status": "proposed", "applied": false,
		"note": "Nothing has changed yet. Your owner sees a card on your page with your summary, your reason and the before and after; only their Apply " +
			"changes your instructions. If you are chatting with them now, tell them it is there. If nobody answers, nothing changes."})
}

// --- the before/after -------------------------------------------------------------

// diffLine is one line of a before/after: ' ' kept, '-' removed, '+' added;
// a gap ('g') stands for Skipped kept lines not shown.
type diffLine struct {
	Op      byte
	Text    string
	Skipped int
}

// maxDiffCells bounds the line diff's table (before lines × after lines):
// past it the whole before and whole after are shown, every line changed.
const maxDiffCells = 4_000_000

// diffContext is how many kept lines are shown around a change.
const diffContext = 2

// charterDiff is the line-by-line before/after of before and after (a
// longest-common-subsequence diff), long runs of kept lines folded to a gap.
func charterDiff(before, after string) []diffLine {
	a, b := strings.Split(before, "\n"), strings.Split(after, "\n")
	var full []diffLine
	if len(a)*len(b) > maxDiffCells {
		for _, l := range a {
			full = append(full, diffLine{Op: '-', Text: l})
		}
		for _, l := range b {
			full = append(full, diffLine{Op: '+', Text: l})
		}
		return full
	}
	// lcs[i][j]: the longest common subsequence of a[i:] and b[j:].
	lcs := make([][]int32, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int32, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			full = append(full, diffLine{Op: ' ', Text: a[i]})
			i, j = i+1, j+1
		case i < len(a) && (j == len(b) || lcs[i+1][j] >= lcs[i][j+1]):
			// a removal before the addition that replaces it
			full = append(full, diffLine{Op: '-', Text: a[i]})
			i++
		default:
			full = append(full, diffLine{Op: '+', Text: b[j]})
			j++
		}
	}
	// Fold kept lines further than diffContext from any change.
	near := make([]bool, len(full))
	for k, l := range full {
		if l.Op == ' ' {
			continue
		}
		for d := max(0, k-diffContext); d <= min(len(full)-1, k+diffContext); d++ {
			near[d] = true
		}
	}
	var out []diffLine
	for k := 0; k < len(full); k++ {
		if full[k].Op != ' ' || near[k] {
			out = append(out, full[k])
			continue
		}
		n := 0
		for k < len(full) && full[k].Op == ' ' && !near[k] {
			n, k = n+1, k+1
		}
		k--
		out = append(out, diffLine{Op: 'g', Skipped: n})
	}
	return out
}

// charterDiffHTML is d drawn: every line ESCAPED (the texts are the
// officer's, untrusted), removed and added lines marked in words for a
// screen reader as well as by colour.
func charterDiffHTML(d []diffLine) string {
	var b strings.Builder
	b.WriteString(`<div class="` + ui.OfficerCharterDiffClass + `" data-proposal-diff>`)
	for _, l := range d {
		switch l.Op {
		case '-':
			b.WriteString(`<div class="` + ui.OfficerDiffRemovedClass + `" data-diff="removed"><span class="sr-only">Removed: </span>` + diffText(l.Text) + `</div>`)
		case '+':
			b.WriteString(`<div class="` + ui.OfficerDiffAddedClass + `" data-diff="added"><span class="sr-only">Added: </span>` + diffText(l.Text) + `</div>`)
		case 'g':
			unit := "lines"
			if l.Skipped == 1 {
				unit = "line"
			}
			b.WriteString(`<div class="` + ui.OfficerDiffGapClass + `" data-diff="gap">` + strconv.Itoa(l.Skipped) + ` unchanged ` + unit + `</div>`)
		default:
			b.WriteString(`<div class="` + ui.OfficerDiffKeptClass + `" data-diff="kept">` + diffText(l.Text) + `</div>`)
		}
	}
	b.WriteString(`</div>`)
	return b.String()
}

// diffText is one line of a before/after, escaped; an empty line keeps its
// height.
func diffText(s string) string {
	if s == "" {
		return "&nbsp;"
	}
	return html.EscapeString(s)
}

// --- the page ----------------------------------------------------------------------

// instructionsState is what the Instructions section reads of the officer's
// type for its versions, its proposal and its source ("" ok false: none, or
// not readable just now — logged; the section is drawn without them).
func (s *Server) instructionsState(ctx context.Context, sc officerScope, c builtin.Charter) (builtin.TypeCharterState, bool) {
	if s.officerStore == nil || c.TypeKey == "" {
		return builtin.TypeCharterState{}, false
	}
	st, err := s.officerStore.TypeCharter(ctx, sc.Owner, c.TypeKey)
	if err != nil {
		if !errors.Is(err, builtin.ErrNotFound) {
			s.logger.Printf("officers: read type %s's versions for its page: %v", c.TypeKey, err)
		}
		return builtin.TypeCharterState{}, false
	}
	return st, true
}

// instructionsVersionHTML is the Instructions heading's version line:
// "Version N · changed <relative> · Revert" (Revert only for a person who may
// change it, and only when the version before is kept).
func instructionsVersionHTML(sc officerScope, v declaredOfficerView, version int, st *builtin.TypeCharterState, editable bool, now time.Time) string {
	out := `<span class="` + ui.OfficerVersionChipClass + `" data-charter-version-chip>Version ` + strconv.Itoa(version) + `</span>`
	if st == nil {
		return out
	}
	if st.ChangedAt != nil {
		out += `<span class="text-xs text-fg2" data-charter-changed>` + ui.RelativeWhenHTML("changed ", *st.ChangedAt, now) + `</span>`
	}
	if prev, ok := st.Previous(); ok && editable && st.Version == version {
		out += `<form method="POST" action="` + html.EscapeString(officersPagePath+"/"+url.PathEscape(v.ID)+"/instructions/revert") + `" class="inline" data-charter-revert-form>` +
			sc.ownerField() + `<input type="hidden" name="version" value="` + strconv.Itoa(version) + `">` +
			`<button type="submit" class="` + ui.OfficerLinkButtonClass + `" data-charter-revert title="Restore version ` + strconv.Itoa(prev.Version) +
			` as a new version">Revert</button></form>`
	}
	return out
}

// sourceDriftHTML is the line that says the type's instructions were changed
// here and differ from what its source last pushed, with the text to copy
// ("" when they do not differ).
func sourceDriftHTML(st *builtin.TypeCharterState, now time.Time) string {
	if st == nil || !st.DiffersFromSource() {
		return ""
	}
	when := ""
	if st.PushedAt != nil {
		when = " (" + ui.RelativeWhen(*st.PushedAt, now) + ")"
	}
	return `<div class="` + ui.OfficerStaleClass + ` flex flex-col gap-2" data-charter-differs-from-source>` +
		`<p>Changed here: these instructions now differ from its source, the copy last sent to muster from outside` + html.EscapeString(when) +
		`. Copy them into the source, or the next time the source is sent it replaces this change.</p>` +
		`<details class="flex flex-col gap-2"><summary class="cursor-pointer text-sm font-medium" data-charter-copy-open>Show the text to copy</summary>` +
		`<textarea readonly rows="8" class="` + ui.OfficerCharterEditorClass + `" data-charter-copy aria-label="The current instructions, to copy">` + html.EscapeString(st.Charter) + `</textarea>` +
		`</details></div>`
}

// proposalCardHTML is the card for the type's open proposal p, against the
// current version: the ask contract's lines, the before/after, and for a
// person who may change the officer Apply and Don't apply. An expired one
// says nothing changed and offers no Apply; a stale one (the instructions
// moved since) offers only Don't apply.
//
// 🔴 THE TYPE IS SHARED. sharedBy officers work from these instructions
// (builtin.Charter.SharedBy), and any of them may have proposed this: the card
// names the one that did (in words, ui.OfficerSourceName — never its id) and,
// when more than one shares them, says so before Apply, outside the collapsed
// editor where the section's own line is.
func proposalCardHTML(sc officerScope, v declaredOfficerView, st builtin.TypeCharterState, sharedBy int, editable bool, now time.Time) string {
	p := st.Proposal
	if p == nil {
		return ""
	}
	esc := html.EscapeString
	contract, _ := proposalContract(p.Summary, p.Reason, p.BaseVersion)
	expired, stale := p.Expired(now), p.BaseVersion != st.Version
	state := "open"
	switch {
	case expired:
		state = "expired"
	case stale:
		state = "stale"
	}
	var b strings.Builder
	b.WriteString(`<div class="` + ui.OfficerProposalCardClass + `" data-proposal="` + esc(p.ID) + `" data-proposal-state="` + state + `">`)
	b.WriteString(`<p class="text-xs font-medium text-fg2" data-proposal-by>` + esc(ui.OfficerSourceName(p.Officer)) + ` suggests a change to its instructions · ` +
		esc(ui.RelativeWhen(p.At, now)) + `</p>`)
	b.WriteString(`<p class="break-words text-base font-semibold text-fg" data-proposal-summary>` + esc(contract.Decision) + `</p>`)
	b.WriteString(`<p class="break-words text-sm text-fg" data-proposal-why><span class="font-medium">Why: </span>` + esc(contract.WhyNow) + `</p>`)
	if !expired && !stale {
		// No recommendation (proposalContract): the decision is the owner's.
		b.WriteString(`<p class="text-sm text-fg2" data-proposal-your-call>Your call: read the before and after first. Nothing changes unless you choose Apply.</p>`)
		b.WriteString(`<p class="text-sm text-fg2" data-proposal-default><span class="font-medium">If you don't answer: </span>` + esc(contract.IfNoAnswer) + `</p>`)
		if sharedBy > 1 {
			b.WriteString(`<p class="` + ui.OfficerStaleClass + `" data-proposal-shared="` + strconv.Itoa(sharedBy) + `">` +
				esc(fmt.Sprintf("%d officers share these instructions: applying this changes them for all %d.", sharedBy, sharedBy)) + `</p>`)
		}
		if st.PushedSHA256 != "" {
			b.WriteString(`<p class="` + ui.OfficerStaleClass + `" data-proposal-differs-from-source>Its instructions are sent to muster from outside. ` +
				`Applying this changes them here only, so they will differ from that source: copy the change there too, or the next time the source is sent it replaces this change.</p>`)
		}
	}
	b.WriteString(charterDiffHTML(charterDiff(p.BaseCharter, p.Charter)))
	switch {
	case expired:
		b.WriteString(`<p class="text-sm text-fg2" data-proposal-expired>Nobody answered in time, so nothing changed.</p>`)
	case stale:
		b.WriteString(`<p class="text-sm text-fg2" data-proposal-stale>Its instructions changed after this was suggested (it was written for version ` +
			strconv.Itoa(p.BaseVersion) + `), so it cannot be applied as it is.</p>`)
	}
	if editable {
		action := func(verb string) string {
			return esc(officersPagePath + "/" + url.PathEscape(v.ID) + "/instructions/" + verb)
		}
		b.WriteString(`<div class="` + ui.OfficerButtonRowClass + `">`)
		if !expired && !stale {
			b.WriteString(`<form method="POST" action="` + action("apply") + `" data-proposal-apply-form>` + sc.ownerField() +
				`<input type="hidden" name="proposal" value="` + esc(p.ID) + `"><button type="submit" class="` + adminButton + ` ` + ui.OfficerRowButtonClass + `" data-proposal-apply>` +
				instructionsApplyLabel + `</button></form>`)
		}
		label := instructionsDeclineLabel
		if expired || stale {
			label = "Dismiss"
		}
		b.WriteString(`<form method="POST" action="` + action("decline") + `" data-proposal-decline-form>` + sc.ownerField() +
			`<input type="hidden" name="proposal" value="` + esc(p.ID) + `"><button type="submit" class="` + adminQuiet + ` ` + ui.OfficerRowButtonClass + `" data-proposal-decline>` +
			esc(label) + `</button></form></div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// instructionsNotices are the proposal's and revert's notice codes
// (officerNotices holds them, beside charterNotices).
var instructionsNotices = map[string]string{
	"instructions-applied": "Applied. It switches to these instructions the next time it picks up or finishes work.",
	// A type its source pushes (charter_pushed_sha256): applied here only.
	"instructions-applied-differs": "Applied here. Its instructions now differ from its source: copy them from Instructions into the source, or the next time the source is sent it replaces this change.",
	"instructions-declined":        "Not applied. Nothing changed, and it is told you declined.",
	"instructions-reverted":        "Restored the version before, as a new version. It switches to it the next time it picks up or finishes work.",
}

// handleOfficerInstructionsApply is POST /officers/{officer}/instructions/apply
// {proposal}: the officer's open proposal of that id written as its type's
// new charter version through the type PUT's own path (putOfficerType),
// attributed to the person who applied it.
func (s *Server) handleOfficerInstructionsApply(w http.ResponseWriter, r *http.Request) {
	sc, id, _, _, ok := s.controlTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	st, c, err := s.instructionsTarget(ctx, sc, id)
	if err != nil {
		s.officerActionDone(w, r, sc, id, "instructions-applied", err)
		return
	}
	p := st.Proposal
	switch {
	case p == nil || p.ID != r.FormValue("proposal"):
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "That suggested change is no longer waiting: nothing was applied.")
		return
	case p.Expired(time.Now()):
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "That suggested change expired without an answer, so it cannot be applied. Nothing changed.")
		return
	case p.BaseVersion != st.Version:
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "Its instructions changed after this was suggested, so it cannot be applied as it is. Nothing changed.")
		return
	}
	uid := authz.MustFrom(ctx).UserID
	t, field, err := s.putOfficerType(ctx, sc.Owner, proposalApplyWrite(st, c.TypeKey, *p, uid))
	if problem := typeWriteProblem(field, err); problem != "" {
		if !errors.Is(err, builtin.ErrStale) && !errors.Is(err, builtin.ErrInvalid) && field == "" {
			s.logger.Printf("officers: user %d applying %s's proposal (owner %d): %v", uid, id, sc.Owner, err)
		}
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, problem)
		return
	}
	s.logger.Printf("officers: user %d applied officer %s's proposal %s (owner %d): version %d", uid, id, p.ID, sc.Owner, t.CharterVersion)
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, "officer.charter.proposal.apply", "officer_def:"+id, map[string]any{"charter_version": t.CharterVersion})
	}
	notice := "instructions-applied"
	if st.PushedSHA256 != "" && st.PushedSHA256 != builtin.CharterSHA256(p.Charter) {
		notice = "instructions-applied-differs"
	}
	s.officerActionDone(w, r, sc, id, notice, nil)
}

// proposalApplyWrite is the type write person uid's Apply of proposal p
// makes on type key (read as st): p's text, attributed to uid, the type's
// CURRENT name and policy written back unchanged, and the proposal cleared.
//
// 🔴 ITS COMPARE-AND-SET IS ON p.BaseVersion — the version the before/after
// was computed against — never on st.Version: a proposal made against an
// older version is refused by the store (ErrStale) even if the handler's own
// stale check were gone, so it can never overwrite a newer version.
func proposalApplyWrite(st builtin.TypeCharterState, key string, p builtin.CharterProposal, uid int64) builtin.Type {
	return builtin.Type{Key: key, Name: st.Name, Policy: st.Policy, Charter: p.Charter,
		Source: builtin.CharterSourceProposal, By: uid, IfVersion: p.BaseVersion, ClearProposal: p.ID}
}

// handleOfficerInstructionsDecline is POST
// /officers/{officer}/instructions/decline {proposal}: the proposal cleared,
// nothing else written, and the officer told (an instructions.declined item).
func (s *Server) handleOfficerInstructionsDecline(w http.ResponseWriter, r *http.Request) {
	sc, id, _, _, ok := s.controlTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	st, c, err := s.instructionsTarget(ctx, sc, id)
	if err != nil {
		s.officerActionDone(w, r, sc, id, "instructions-declined", err)
		return
	}
	now := time.Now()
	// A real decline — of the open proposal, still applicable — starts the
	// type's cooldown (builtin.ProposalDeclineCooldown); a Dismiss of an
	// expired or stale one does not.
	var declinedAt *time.Time
	if op := st.Proposal; op != nil && op.ID == r.FormValue("proposal") && !op.Expired(now) && op.BaseVersion == st.Version {
		declinedAt = &now
	}
	p, err := s.officerStore.DropCharterProposal(ctx, sc.Owner, c.TypeKey, r.FormValue("proposal"), declinedAt)
	if errors.Is(err, builtin.ErrNoProposal) {
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "That suggested change is no longer waiting.")
		return
	}
	if err != nil {
		s.officerActionDone(w, r, sc, id, "instructions-declined", err)
		return
	}
	// An expired proposal was already "nothing changed"; a stale one could
	// not be applied. Either way the officer that proposed it is told.
	outcome := "declined"
	if p.BaseVersion != st.Version {
		outcome = "stale"
	}
	if !p.Expired(now) {
		if _, _, err := s.officerStore.EnqueueInstructionsDeclined(ctx, sc.Owner, p.Officer, p, outcome, now); err != nil {
			s.logger.Printf("officers: tell %s its proposal was declined (owner %d): %v", p.Officer, sc.Owner, err)
		}
	}
	s.logger.Printf("officers: user %d declined officer %s's proposal %s (owner %d)", authz.MustFrom(ctx).UserID, id, p.ID, sc.Owner)
	s.officerActionDone(w, r, sc, id, "instructions-declined", nil)
}

// handleOfficerInstructionsRevert is POST
// /officers/{officer}/instructions/revert {version}: the version before
// `version` (the current one, as the page showed it) written as a NEW
// version through the type PUT's own path — history stays linear.
func (s *Server) handleOfficerInstructionsRevert(w http.ResponseWriter, r *http.Request) {
	sc, id, _, _, ok := s.controlTarget(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	st, c, err := s.instructionsTarget(ctx, sc, id)
	if err != nil {
		s.officerActionDone(w, r, sc, id, "instructions-reverted", err)
		return
	}
	shown, _ := strconv.Atoi(r.FormValue("version"))
	prev, ok := st.Previous()
	switch {
	case shown != st.Version:
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "Its instructions changed since the page was drawn: nothing was reverted. Look again and revert from there.")
		return
	case !ok:
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, "The version before this one is not kept, so it cannot be restored.")
		return
	}
	uid := authz.MustFrom(ctx).UserID
	t, field, err := s.putOfficerType(ctx, sc.Owner, builtin.Type{Key: c.TypeKey, Name: st.Name, Policy: st.Policy, Charter: prev.Charter,
		Source: builtin.CharterSourceRevert, By: uid, IfVersion: st.Version})
	if problem := typeWriteProblem(field, err); problem != "" {
		if !errors.Is(err, builtin.ErrStale) && !errors.Is(err, builtin.ErrInvalid) && field == "" {
			s.logger.Printf("officers: user %d reverting %s (owner %d): %v", uid, id, sc.Owner, err)
		}
		s.renderOfficerDetail(w, r, sc, id, http.StatusConflict, problem)
		return
	}
	s.logger.Printf("officers: user %d reverted officer %s's instructions to version %d's text (owner %d): version %d", uid, id, prev.Version, sc.Owner, t.CharterVersion)
	if sc.Team {
		s.auditTeam(ctx, actorOf(r), sc.Owner, "officer.charter.revert", "officer_def:"+id, map[string]any{"charter_version": t.CharterVersion, "restored": prev.Version})
	}
	s.officerActionDone(w, r, sc, id, "instructions-reverted", nil)
}

// instructionsTarget is officer id's charter (its type) and that type's
// versions and proposal, read as the person.
func (s *Server) instructionsTarget(ctx context.Context, sc officerScope, id string) (builtin.TypeCharterState, builtin.Charter, error) {
	c, err := s.officerStore.CharterOf(ctx, sc.Owner, id)
	if err != nil {
		return builtin.TypeCharterState{}, builtin.Charter{}, err
	}
	st, err := s.officerStore.TypeCharter(ctx, sc.Owner, c.TypeKey)
	return st, c, err
}

// typeWriteProblem is what an Apply or Revert that putOfficerType refused
// tells the person ("" for none).
func typeWriteProblem(field string, err error) string {
	switch {
	case err == nil:
		return ""
	case field != "":
		return "Its type's settings need fixing before its instructions can change (" + field + "): " + err.Error()
	case errors.Is(err, builtin.ErrInvalid):
		return strings.TrimPrefix(err.Error(), builtin.ErrInvalid.Error()+": ")
	case errors.Is(err, builtin.ErrStale):
		return "Its instructions or settings changed since the page was drawn: nothing was written. Look again."
	}
	return "The instructions could not be written just now. Try again in a moment."
}

// operatorChatInstructionsNote is the chat header's sentence on
// officer_propose_instructions: a chat is where its owner corrects it. ""
// for an officer not offered the tool.
func operatorChatInstructionsNote(o officers.Officer) string {
	if !officers.ToolOffered(o, officers.ToolProposeInstructions) {
		return ""
	}
	return " When they correct how you did something and the correction should hold for your future work, propose the fix to your own instructions with " +
		officers.ToolProposeInstructions + ": muster shows them a card with the before and after, and only their Apply changes anything."
}
