package api

import (
	"slices"

	"github.com/ZacxDev/muster/internal/askref"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE OFFICER TOOLS AS A BUILTIN OFFICER IS OFFERED THEM (officers redesign
// O-B, F4)
//
// The registry's officer tool descriptions (queueToolDefs) are an HQ
// officer's: "your brief from HQ", "HQ picks the next item", "ask a named HQ
// member". A builtin officer has no HQ, and its kickoff used to carry a patch
// for it ("wherever a tool's description says HQ, read muster"). Now a
// builtin officer's instances are offered these descriptions instead — every
// tool a builtin officer gets, worded for muster's own queue — so no text a
// builtin instance reads says HQ (TestNoBuiltinOfficerTextSaysHQ walks all of
// it). An HQ officer's definitions are untouched.
// ---------------------------------------------------------------------------

// builtinToolDef is tool definition d as a builtin officer's instances are
// offered it.
func builtinToolDef(o officers.Officer, d agents.ToolDef) agents.ToolDef {
	item := strProp("The item's id, as officer_items or officer_brief returned it.")
	switch d.Name {
	case officers.ToolBrief:
		d.Description = "Load your officer's brief from muster: your charter (your standing instructions, versioned), your open items, recent outcomes and your memory scopes. Call it first when you wake, instead of looking for an earlier conversation."
	case officers.ToolItems:
		d.Description = "List your officer's items in muster's queue. status: open (default: what you can claim), claimed, waiting (an ask on it is open: see officer_ask_person), done or escalated."
		d.Parameters = objSchema(map[string]any{
			"status": map[string]any{"type": "string", "enum": officers.ItemStatuses},
			"limit":  intProp("At most this many (default muster's).", 1, 100),
			"cursor": strProp("The `next` value of the previous page (each page carries it; null on the last)."),
		})
	case officers.ToolClaim:
		d.Description = "Claim one item so no other instance works it. With NO item_id, muster picks the next item for you (highest priority first, then the earliest due, then the oldest; never a blocked one) and the answer is that item — or item null when nothing is claimable: stop and wait. " +
			"Give an item_id only when your charter says to claim a particular item. If YOU already hold it (e.g. you were restarted mid-item), this succeeds, renews your lease and says \"already yours\" — carry on with it. A conflict answer (refused, status 409) means ANOTHER instance holds it: pick another item. Heartbeat before the lease runs out."
	case officers.ToolAskPerson:
		d.Description = "Ask your officer's owner a question about an item you hold, when you need their decision to finish it. " +
			"muster shows it on their Attention view and their phone. 🔴 Asking ENDS your lease on the item: muster sets it to waiting with no holder, so stop working it — " +
			"do not heartbeat, complete or release it. muster re-opens it (claimable) with the answers on it once every open ask on it is answered or withdrawn, " +
			"and wakes an instance for it; if the deadline passes unanswered, muster escalates the item to its owner. " +
			"A second ask on a waiting item is allowed (the same item_id). Images are not served: describe what the owner must look at."
		d.Parameters = objSchema(map[string]any{
			"item_id":  item,
			"to":       strProp("\"owner\": the question always goes to your officer's owner, whatever this says."),
			"question": strProp("The question. Say what you need decided and why."),
			"headline": askHeadlineProp,
			"options": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
				"description": "Optional answers to pick from: short, unique labels."},
			"multi": map[string]any{"type": "boolean",
				"description": "true with options: let your owner pick MORE THAN ONE (checkboxes on the ask's page); their picks are recorded joined by \"; \", with an optional note of theirs appended."},
			"context_url":      strProp("Optional http(s) URL with the context (a pull request, a preview, a dashboard)."),
			"deadline_seconds": map[string]any{"type": "integer", "description": "Optional: how long they have to answer, in seconds (muster's default is a day)."},
		}, "item_id", "question", "headline")
	case officers.ToolComplete:
		return builtinCompleteToolDef(o)
	}
	return d
}

// builtinEscalateHowTo is how a builtin officer's officer_complete
// description tells it to escalate (officers.CheckEscalationAsk; the kickoff
// says the same: officers.EscalationAskInstruction).
const builtinEscalateHowTo = "An escalated item becomes a question on your officer's owner's Attention view and phone (and whoever it names to escalate to): " +
	"escalate with question (one plain question they answer, at most 200 characters — the headline and the notification), why (one line), " +
	"options (2-4 short answer labels when the answer is a choice) and refs (every draft, item, post or content entry you mention). " +
	"Without question and why it is refused. Before escalating about a draft, check its current state: do not escalate about one already sent. " +
	"Their answer comes back to you on the item."

// builtinReportHowTo is how a builtin officer's officer_complete description
// tells it to write its item report (officers.CheckItemReport).
const builtinReportHowTo = "When you finish an item (done, no_action or escalated) send headline: ONE plain line of at most 80 characters saying what it came to, written for your owner, " +
	"who reads it first on their activity list — without it the complete is refused. Add the short sections that apply (each at most 600 characters of plain words): " +
	"checked (what you looked at), did (what you changed or did), proposes (what you suggest your owner decide) and needs_you (what you need from your owner). " +
	"No ids, links, code or item kinds in any of them: the detail goes in the summary. "

// reportSectionProp is an item report section's property: optional plain
// text of at most officers.MaxItemSectionRunes, saying what.
func reportSectionProp(what string) map[string]any {
	return map[string]any{"type": "string", "maxLength": officers.MaxItemSectionRunes,
		"description": "Optional, with outcome done, no_action or escalated: " + what + ". A few short plain sentences, at most 600 characters; no ids, links or code."}
}

// builtinCompleteToolDef is officer_complete for builtin officer o's pool: its
// outcomes (needs_judgement for a routine pool only), the optional
// investigation block (every pool but a routine one, as the built-in backend
// takes it), and no hand-off — that is an HQ review loop's.
func builtinCompleteToolDef(o officers.Officer) agents.ToolDef {
	desc := "Finish an item you hold: outcome done, escalated (your owner must decide or act) or no_action"
	if slices.Contains(officers.CompleteOutcomes(o), officers.OutcomeNeedsJudgement) {
		desc += ", or " + officers.OutcomeNeedsJudgement + " (hand a routine item to the judgement pool: muster makes it a judgement item, open again with your summary kept " +
			"for the judgement instance that takes it, and your hold ends; its links are not kept — put them in the summary)"
	}
	desc += ", with a summary (at most 24,576 characters) and optional links. " + builtinReportHowTo + builtinEscalateHowTo
	props := map[string]any{
		"item_id": strProp("The item's id, as officer_items or officer_brief returned it."),
		"outcome": map[string]any{"type": "string", "enum": officers.CompleteOutcomes(o)},
		"summary": strProp("Your full report: what you found and did, at most 24,576 characters. Your owner opens it behind \"Full report\"; the headline and the sections are what they read first."),
		"links":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "maxItems": officers.MaxLinks, "description": "Optional http(s) URLs (a PR, a dashboard, a report), at most 10."},
		"headline": map[string]any{"type": "string", "maxLength": officers.MaxItemHeadlineRunes,
			"description": "REQUIRED with outcome done, no_action or escalated (not sent with needs_judgement): ONE plain line, at most 80 characters, saying what this item came to, " +
				"for a person who has not read it — e.g. \"Replied to two comments on the spring post\" or \"Checked the queue: nothing new\". It titles the item on your owner's activity list. " +
				"No ids, links, code or item kinds."},
		"checked":   reportSectionProp("what you looked at (e.g. \"The last day's comments and mentions\")"),
		"did":       reportSectionProp("what you changed or did (e.g. \"Replied to two people and liked three posts\")"),
		"proposes":  reportSectionProp("what you suggest your owner decide (e.g. \"Post the event photos on Friday\")"),
		"needs_you": reportSectionProp("what you need from your owner (e.g. \"A photo of the new menu\")"),
		"question": map[string]any{"type": "string", "maxLength": officers.MaxEscalationQuestionRunes,
			"description": "Outcome escalated only, and REQUIRED for it: ONE plain-language question your owner answers, at most 200 characters. It is the card's headline and the phone notification: write it for a person who has not read the item (no ids, no item kinds)."},
		"why": map[string]any{"type": "string", "maxLength": officers.MaxEscalationWhyRunes,
			"description": "Outcome escalated only, and REQUIRED for it: one line, at most 200 characters, on why you cannot decide it yourself."},
		"options": map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": officers.MaxEscalationOptionRunes},
			"minItems": officers.MinEscalationOptions, "maxItems": officers.MaxEscalationOptions,
			"description": "Outcome escalated only, optional: 2-4 short answer labels when the answer is a choice (each a button; your owner can still answer in their own words). The answer comes back to you on the item's asks[]."},
		"refs": map[string]any{"type": "array", "maxItems": askref.MaxRefs,
			"items": map[string]any{"type": "object", "properties": map[string]any{
				"kind": map[string]any{"type": "string", "enum": askref.Kinds},
				"id":   map[string]any{"type": "integer", "minimum": 1, "description": "The draft's, item's or content entry's id."},
				"url":  map[string]any{"type": "string", "description": "A post's https:// address (kind post only)."},
			}, "required": []string{"kind"}, "additionalProperties": false},
			"description": "Outcome escalated only, optional: EVERY draft, item, post or content entry your question or summary mentions, at most 5 — e.g. [{\"kind\":\"draft\",\"id\":576},{\"kind\":\"post\",\"url\":\"https://…\"}]. Your owner sees each as a live card with its CURRENT state."},
	}
	if officers.CompleteTakesInvestigation(o) {
		props["investigation"] = map[string]any{"type": "object", "additionalProperties": true,
			"description": "Optional: your investigation, kept on outcome escalated: {hypotheses: [text], eliminated: [{hypothesis, evidence}], root_cause, " +
				"confidence: low|medium|high, fix: {pr_urls: [...]} OR {operator_steps: [text]}, not_checked: [text]}. muster checks it and refuses what does not fit, naming the field."}
	}
	return agents.ToolDef{Type: "function", Name: officers.ToolComplete, Description: desc,
		Parameters: objSchema(props, "item_id", "outcome", "summary")}
}
