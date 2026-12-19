package api

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// THE OFFICER ASK CONTRACT AT THE TOOLS (internal/officers ask_contract.go;
// docs/officers-builtin.md "The ask contract")
//
// 🔴 ONE GATE, THREE PATHS. checkOfficerAsk is the only caller of
// officers.CheckAskContract in this package, and it is called by exactly
// three functions — askPersonContract (officer_ask_person),
// completeEscalationAsk (officer_complete{outcome: escalated}) and
// attentionAskContract (attention_ask from a builtin officer's instance) —
// which TestOfficerAskContractSeamLedger pins.
//
// The gate checks the ask, then asks the store which mode the officer is in
// (builtin.Store.AskContractGate: warn or refuse, counting the ask towards
// the early flip):
//
//   - no problem: the ask is stored as a contract ask (attention.Contract);
//   - refuse: the call is refused with every problem and a filled example
//     (officers.AskRefusal), and a structured {code, codes, fields, problems};
//   - warn: the ask is filed as it was before the contract, and its problems
//     are added to the tool's answer under ask_contract, with the date asks
//     like it are refused from (what the officer reads to fix them; the
//     early flip counts the problem itself, AskContractGate).
//
// HQ officers are not gated: HQ stores and delivers their asks, and the
// contract's fields are refused on them, never dropped.
// ---------------------------------------------------------------------------

// officerAskVerdict is the gate's answer: the contract (it met it), the
// violations (warn: accepted with problems), or the refusal (a tool result).
type officerAskVerdict struct {
	Contract   *officers.AskContract
	Violations []officers.AskProblem
	Refusal    string
	// Warning is what a warn-mode ask adds to its tool's answer, nil for none.
	Warning map[string]any
}

// askContractRefusedCode is the structured code of every refusal by the
// contract; codes lists the problems' own codes.
const askContractRefusedCode = "ask_contract_refused"

// checkOfficerAsk is THE gate of a builtin officer's ask made with tool:
// extra are problems only the path knows (a decision on attention_ask), and
// warnOnly judges it under warn whatever the officer's mode — a path whose
// schema does not offer the contract (a host officer's mirrored session),
// where a refusal could never be fixed.
func (s *Server) checkOfficerAsk(ctx context.Context, o officers.Officer, tool string, in officers.AskContractInput, extra []officers.AskProblem, warnOnly bool) officerAskVerdict {
	c, probs := officers.CheckAskContract(in)
	probs = append(probs, extra...)
	mode, until := officers.AskContractWarn, time.Time{}
	if s.officerStore != nil {
		m, u, err := s.officerStore.AskContractGate(s.officerPrincipal(ctx, o.Owner), o.Owner, o.ID, s.officerNow(), len(probs) > 0)
		if err != nil {
			// The store is the asks' own database: an ask it cannot gate is
			// judged under warn (filed, its problems recorded) rather than
			// lost.
			s.logger.Printf("officers: %s: the ask contract's mode could not be read (judged under warn): %v", o.ID, err)
		} else {
			mode, until = m, u
		}
	}
	return judgeAsk(tool, c, probs, mode, until, warnOnly)
}

// judgeAsk is askVerdict, except that a warnOnly path (a host officer's
// mirrored session) is judged under warn whatever mode says: filed with its
// problems, never refused.
func judgeAsk(tool string, c officers.AskContract, probs []officers.AskProblem, mode string, until time.Time, warnOnly bool) officerAskVerdict {
	if !warnOnly {
		return askVerdict(tool, c, probs, mode, until)
	}
	v := askVerdict(tool, c, probs, officers.AskContractWarn, time.Time{})
	if v.Warning != nil {
		v.Warning["note"] = "This ask was filed: asks from this session are never refused, but they carry no contract — put a decision for your owner through " +
			officers.ToolAskPerson + " or an escalation with " + officers.ToolComplete + "."
	}
	return v
}

// askVerdict is the gate's decision for an ask checked as c with probs, its
// officer in mode (warn_until until): pure, so each branch is tested without
// a store.
func askVerdict(tool string, c officers.AskContract, probs []officers.AskProblem, mode string, until time.Time) officerAskVerdict {
	if len(probs) == 0 {
		return officerAskVerdict{Contract: &c}
	}
	if mode == officers.AskContractRefuse {
		return officerAskVerdict{Refusal: toolJSON(map[string]any{
			"error": officers.AskRefusal(tool, c.Kind, probs), "code": askContractRefusedCode,
			"codes": officers.AskCodes(probs), "fields": askProblemFields(probs), "problems": probs,
		})}
	}
	w := map[string]any{
		"status":   "accepted with problems",
		"codes":    officers.AskCodes(probs),
		"problems": probs,
		"fix":      officers.AskRefusal(tool, c.Kind, probs),
	}
	if !until.IsZero() {
		w["refused_from"] = until.UTC().Format(time.RFC3339)
		w["note"] = "This ask was filed, but from " + until.UTC().Format(time.RFC3339) + " (or after 3 clean days, whichever is first) an ask like it is refused: fix these next time."
	} else {
		w["note"] = "This ask was filed, but an ask like it will be refused: fix these next time."
	}
	return officerAskVerdict{Violations: probs, Warning: w}
}

// askProblemFields are probs' fields, distinct and sorted.
func askProblemFields(probs []officers.AskProblem) []string {
	set := map[string]bool{}
	for _, p := range probs {
		for _, f := range strings.Split(p.Field, ",") {
			set[f] = true
		}
	}
	out := make([]string, 0, len(set))
	for f := range set {
		out = append(out, f)
	}
	sort.Strings(out)
	return out
}

// askContractArgs are the contract's arguments as each of the three tools
// takes them (decoded beside the tool's own).
type askContractArgs struct {
	Kind         string          `json:"kind"`
	Decision     string          `json:"decision"`
	WhyNow       string          `json:"why_now"`
	Recommend    string          `json:"recommend"`
	RecommendWhy string          `json:"recommend_why"`
	UsedFor      string          `json:"used_for"`
	IfNoAnswer   string          `json:"if_no_answer"`
	OnExpiry     string          `json:"on_expiry"`
	Detail       string          `json:"detail"`
	Options      json.RawMessage `json:"options"`
	// Effects are attention_ask's option effects, aligned to its options
	// (its options stay plain labels for every other caller).
	Effects []string `json:"effects"`
}

// options are a's options with its effects merged in (each effect onto the
// option at its position, where that option has none).
func (a askContractArgs) options() ([]officers.AskOption, error) {
	opts, err := officers.ParseAskOptions(a.Options)
	if err != nil {
		return nil, err
	}
	for i := range opts {
		if i < len(a.Effects) && strings.TrimSpace(opts[i].Effect) == "" {
			opts[i].Effect = a.Effects[i]
		}
	}
	return opts, nil
}

// given reports whether any contract-only argument was sent (an option with
// an effect included).
func (a askContractArgs) given(opts []officers.AskOption) bool {
	for _, v := range []string{a.Kind, a.Decision, a.WhyNow, a.Recommend, a.RecommendWhy, a.UsedFor, a.IfNoAnswer, a.OnExpiry, a.Detail} {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	for _, o := range opts {
		if strings.TrimSpace(o.Effect) != "" {
			return true
		}
	}
	return len(a.Effects) > 0
}

// input is the contract input from a and the tool's own legacy arguments:
// headline (or question, for an escalation) stands in for decision, why (or
// context) for why_now — each only when the contract's own field is not sent
// — and question is the detail, appended to the detail sent (never dropped).
func (a askContractArgs) input(opts []officers.AskOption, decisionAlias, whyAlias, detailAlias string) officers.AskContractInput {
	or := func(v, alias string) string {
		if strings.TrimSpace(v) != "" {
			return v
		}
		return alias
	}
	return officers.AskContractInput{Kind: a.Kind, Decision: or(a.Decision, decisionAlias), WhyNow: or(a.WhyNow, whyAlias), Options: opts,
		Recommend: a.Recommend, RecommendWhy: a.RecommendWhy, UsedFor: a.UsedFor, IfNoAnswer: a.IfNoAnswer, OnExpiry: a.OnExpiry,
		Detail: joinDetail(a.Detail, detailAlias)}
}

// joinDetail is the detail sent and the older question both, when both are
// (and differ); else whichever is.
func joinDetail(detail, question string) string {
	d, q := strings.TrimSpace(detail), strings.TrimSpace(question)
	switch {
	case d == "":
		return question
	case q == "" || q == d:
		return detail
	}
	return d + "\n\n" + q
}

// contractNotServed is the refusal of contract arguments on an officer whose
// asks the contract does not gate (an HQ officer's).
func contractNotServed(o officers.Officer, tool string) string {
	return toolErr("kind, decision, why_now, recommend, used_for, if_no_answer, on_expiry, detail and option effects are not served by officer %s's HQ backend on %s: send it without them", o.ID, tool)
}

// askPersonContract gates officer_ask_person on a builtin officer: ask as
// muster raises it (the contract's parts when it met it; as sent, with its
// problems, in warn mode), or the tool result refusing it.
func (s *Server) askPersonContract(ctx context.Context, o officers.Officer, ask officers.Ask, a askContractArgs, opts []officers.AskOption) (officers.Ask, map[string]any, string) {
	v := s.checkOfficerAsk(ctx, o, officers.ToolAskPerson, a.input(opts, ask.Headline, "", ask.Question), nil, false)
	switch {
	case v.Refusal != "":
		return ask, nil, v.Refusal
	case v.Contract != nil:
		c := v.Contract
		// its no-answer snapshot, taken now: what the card shows and what
		// expiry applies (the clock starts only once it is filed:
		// officerAskPerson)
		s.snapshotDefault(ctx, o.Owner, o.ID, c, askTimeout(ask.DeadlineSeconds))
		ask.Question, ask.Headline, ask.Options, ask.Contract = orStr(c.Detail, c.Decision), c.Decision, c.Labels(), c
		return ask, nil, ""
	}
	// warn: filed as before the contract — which needs a question
	ask.Question = orStr(strings.TrimSpace(ask.Question), strings.TrimSpace(orStr(a.Detail, a.Decision)))
	ask.Headline = orStr(ask.Headline, a.Decision)
	if strings.TrimSpace(ask.Question) == "" {
		// nothing to file: refused with the problems found, warn or not
		return ask, nil, toolErr("%s", officers.AskRefusal(officers.ToolAskPerson, a.Kind, v.Violations))
	}
	return ask, v.Warning, ""
}

// completeEscalationAsk gates officer_complete's escalation ask: on a
// builtin officer's escalation, the contract (question standing in for
// decision, why for why_now); on any other outcome or officer, the contract's
// arguments are refused and the escalation's own rules apply
// (completeEscalation). It answers the escalation, the warning to add to the
// answer (warn mode) and the refusal ("" for none).
func (s *Server) completeEscalationAsk(ctx context.Context, o officers.Officer, outcome, question, why string, a askContractArgs, refs json.RawMessage) (*officers.EscalationAsk, map[string]any, string) {
	opts, err := a.options()
	if err != nil {
		return nil, nil, toolErr("%v", err)
	}
	labels := officers.AskOptionLabels(opts)
	if !o.IsBuiltin() || outcome != officers.StatusEscalated {
		if a.given(opts) {
			if !o.IsBuiltin() {
				return nil, nil, contractNotServed(o, officers.ToolComplete)
			}
			return nil, nil, toolErr("%s", officers.EscalationFieldsOnlyEscalated)
		}
		esc, bad := completeEscalation(o, outcome, question, why, labels, refs)
		if bad != "" {
			return nil, nil, toolErr("%s", bad)
		}
		return esc, nil, ""
	}
	// the older question is kept as the detail when a decision line is sent
	// beside it (never dropped)
	detail := ""
	if strings.TrimSpace(a.Decision) != "" {
		detail = question
	}
	v := s.checkOfficerAsk(ctx, o, officers.ToolComplete, a.input(opts, question, why, detail), nil, false)
	switch {
	case v.Refusal != "":
		return nil, nil, v.Refusal
	case v.Contract != nil:
		rs, bad := askref.Parse(refs)
		if bad != "" {
			return nil, nil, toolErr("%s", bad)
		}
		c := v.Contract
		return &officers.EscalationAsk{Question: c.Decision, Why: c.WhyNow, Options: c.Labels(), Refs: rs, Contract: c}, nil, ""
	}
	// warn: the escalation's own rules, as before the contract
	esc, bad := completeEscalation(o, outcome, orStr(question, a.Decision), orStr(why, a.WhyNow), labels, refs)
	if bad == officers.EscalationNeedsQuestion {
		// no question or why to file: refused with the problems found
		return nil, nil, toolErr("%s", officers.AskRefusal(officers.ToolComplete, a.Kind, v.Violations))
	}
	if bad != "" {
		return nil, nil, toolErr("%s", bad)
	}
	return esc, v.Warning, ""
}

// attentionAskContract gates attention_ask from a builtin officer's
// instance (headline standing in for decision, context for why_now,
// question for detail): n as filed (the contract's parts when it met it), the
// warning (warn mode), or the refusal. A decision is a problem here
// (officers.AskCodeDecisionNotOnAttention: attention_ask has no expiry
// settlement to apply its default) — filed with it in warn mode, refused in
// refuse mode. host: the call is a host officer's mirrored session, whose
// attention_ask schema offers no contract, so it is judged warn-only, ever.
func (s *Server) attentionAskContract(ctx context.Context, o officers.Officer, host bool, n attention.New, context_ string, a askContractArgs, opts []officers.AskOption) (attention.New, map[string]any, string) {
	var extra []officers.AskProblem
	if strings.TrimSpace(a.Kind) == officers.AskKindDecision {
		extra = append(extra, officers.AskProblem{Code: officers.AskCodeDecisionNotOnAttention, Field: "kind",
			Message: "a decision goes through " + officers.ToolAskPerson + " (or an escalation with " + officers.ToolComplete +
				"), where its no-answer default is applied at the deadline; attention_ask takes kind opinion or info"})
	}
	in := a.input(opts, n.Headline, context_, n.Question)
	v := s.checkOfficerAsk(ctx, o, attentionAskTool, in, extra, host)
	switch {
	case v.Refusal != "":
		return n, nil, v.Refusal
	case v.Contract != nil:
		c := v.Contract
		n.Question, n.Headline, n.Options = orStr(c.Detail, c.Decision), c.Decision, c.Labels()
		n.Why = &attention.AskWhy{Text: c.WhyNow}
		s.snapshotDefault(ctx, o.Owner, o.ID, c, n.Timeout) // no default applies to an opinion or info ask
		n.Contract = attentionContract(c)
		return n, nil, ""
	}
	n.Question = orStr(strings.TrimSpace(n.Question), strings.TrimSpace(orStr(a.Detail, a.Decision)))
	n.Headline = orStr(n.Headline, a.Decision)
	return n, v.Warning, ""
}

// attentionContract is c as an ask stores it beside its headline, why,
// options and question (attention.Contract); nil for nil.
func attentionContract(c *officers.AskContract) *attention.Contract {
	if c == nil {
		return nil
	}
	out := &attention.Contract{Kind: c.Kind, Recommend: c.Recommend, RecommendWhy: c.RecommendWhy, UsedFor: c.UsedFor,
		IfNoAnswer: c.IfNoAnswer, OnExpiry: c.OnExpiry, DefaultApplies: c.DefaultApplies, DefaultNever: c.DefaultFrom == nil}
	if c.DefaultFrom != nil {
		out.DefaultFrom = *c.DefaultFrom
	}
	for _, e := range c.Effects() {
		if e != "" {
			out.OptionEffects = c.Effects()
			break
		}
	}
	return out
}

// 🔴 askContractRendered: this server DRAWS contract asks (their decision
// line, recommendation and "If no answer: <option>" on the card, the ask
// page and the push). Only then may filing a contract ask start its
// officer's 14-day show-only clock or take a snapshot that APPLIES a
// default (snapshotDefault): a default must never be applied that the owner
// was not shown. The rendering ships in the SAME release as the contract
// (the pull request that draws them sets this true); until then every
// contract ask's snapshot is "not applied", and no clock starts.
const askContractRendered = true

// snapshotDefault takes contract ask c's no-answer snapshot as owner's
// officer is about to file it now with timeout (its deadline: attention.
// EffectiveTimeout, the store's own rule) — officers.DefaultSnapshot over
// the override as it is now and the officer's first contract ask (none yet:
// this one, now). It RECORDS NOTHING: the clock starts only once the ask is
// filed (markContractShown). Not drawn by this server (askContractRendered),
// no store, or a store that cannot be read: not applied.
func (s *Server) snapshotDefault(ctx context.Context, owner int64, officer string, c *officers.AskContract, timeout time.Duration) {
	if c == nil {
		return
	}
	c.DefaultApplies, c.DefaultFrom = false, nil
	if !askContractRendered || s.officerStore == nil {
		return
	}
	now := s.officerNow()
	override, first, err := s.officerStore.ContractState(s.officerPrincipal(ctx, owner), owner, officer)
	if err != nil {
		s.logger.Printf("officers: %s: read its no-answer defaults: %v", officer, err)
		return
	}
	if first.IsZero() {
		first = now // its first contract ask: this one, once filed
	}
	c.DefaultApplies, c.DefaultFrom = officers.DefaultSnapshot(c, override, first, now.Add(attention.EffectiveTimeout(timeout)))
}

// markContractShown records that owner's officer FILED a contract ask: the
// first one starts its 14-day show-only clock (builtin.Store.ContractShown,
// never moved again). Called only AFTER the ask is filed — by
// officerAskPerson, raiseOfficerNotice and toolAttentionAsk — so a refused
// ask never starts it (TestTheClockStartsOnlyOnceAnAskIsFiled).
func (s *Server) markContractShown(ctx context.Context, owner int64, officer string) {
	if !askContractRendered || s.officerStore == nil {
		return
	}
	if _, _, err := s.officerStore.ContractShown(s.officerPrincipal(ctx, owner), owner, officer, s.officerNow()); err != nil {
		s.logger.Printf("officers: %s: record its contract ask shown: %v", officer, err)
	}
}

// askTimeout is officer_ask_person's deadline_seconds as a duration (absent
// or unreadable: 0, the store's default; the backend refuses an unreadable
// one).
func askTimeout(raw json.RawMessage) time.Duration {
	var n int64
	if json.Unmarshal(raw, &n) != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}

// askOfficerKey carries, on a HOST officer instance's call, the officer its
// mirrored session is (toolHostOfficerInstance): attention_ask's caller is
// that session, not an agent row, so it is found here (askingOfficer).
type askOfficerKey struct{}

// withAskOfficer marks ctx as officer o's instance's call.
func withAskOfficer(ctx context.Context, o officers.Officer) context.Context {
	return context.WithValue(ctx, askOfficerKey{}, o)
}

// askingOfficer is the officer whose instance makes attention_ask call c:
// a pod instance's agent row (officerOf), else — host true — a host
// instance's mirrored session (withAskOfficer). ok false for every other
// caller.
func (s *Server) askingOfficer(ctx context.Context, c toolCaller) (o officers.Officer, host, ok bool) {
	if c.agent != nil {
		if o, _, ok := s.officerOf(*c.agent); ok {
			return o, false, true
		}
	}
	o, ok = ctx.Value(askOfficerKey{}).(officers.Officer)
	return o, ok, ok
}

// recipientSnapshot is escalation ask c's snapshot as raised for recipient
// of owner's item: only the OWNER's own ask applies a default
// (escalationDefault), so another recipient's card says it is not applied to
// their ask — what its expiry does.
func recipientSnapshot(c *officers.AskContract, recipient, owner int64) {
	if c != nil && recipient != owner {
		c.DefaultApplies = false
	}
}

// escalationDefault is the no-answer default an expired escalation ask a
// (raised for recipient of owner's item) applies: its own snapshot's
// on_expiry option — ONLY on the OWNER's own ask (another recipient's
// lapsing first never decides for the owner) and only a decision's whose
// snapshot applied; "" for none. SettleEscalation still checks the override.
func escalationDefault(a attention.Ask, recipient, owner int64) string {
	c := a.Contract
	if recipient != owner || a.Status != attention.Expired || c == nil || c.Kind != attention.ContractDecision || !c.DefaultApplies {
		return ""
	}
	return c.OnExpiry
}

// withAskContractWarning is a tool's JSON answer body with w added under
// ask_contract (body unchanged when w is nil or body is not a JSON object).
func withAskContractWarning(body []byte, w map[string]any) []byte {
	if w == nil {
		return body
	}
	var out map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(body), &out) != nil || out == nil {
		return body
	}
	raw, err := json.Marshal(w)
	if err != nil {
		return body
	}
	out["ask_contract"] = raw
	b, err := json.Marshal(out)
	if err != nil {
		return body
	}
	return b
}

// orStr is v, or alt when v is blank.
func orStr(v, alt string) string {
	if strings.TrimSpace(v) != "" {
		return v
	}
	return alt
}

// handleOfficerAskContractPut is PUT /api/officers/defs/{officer}/ask-contract
// {mode?, no_answer_default?}: the caller's officer's ask contract mode (warn
// or refuse) and the OVERRIDE of its no-answer defaults — "auto" (the
// default: applied 14 days after its first contract ask), "on" or "off" (a
// rollback). Nothing depends on calling it. A field not sent is kept. It
// answers the officer's settings.
func (s *Server) handleOfficerAskContractPut(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode            *string `json:"mode"`
		NoAnswerDefault *string `json:"no_answer_default"`
	}
	if !s.decodeAdmin(w, r, &in) {
		return
	}
	officer := r.PathValue("officer")
	p, err := s.officerStore.SetAskContractPolicy(r.Context(), adminOwner(r), officer, in.Mode, in.NoAnswerDefault)
	if err != nil {
		s.adminStoreErr(w, "officer", err)
		return
	}
	s.logger.Printf("officers: user %d set officer %s's ask contract: mode %s, no_answer_default %s", adminOwner(r), officer, p.Mode, p.NoAnswerDefault)
	s.writeJSON(w, http.StatusOK, p)
}

// askContractProps are the ask contract's tool properties, each description
// led by scope ("" for none: "Outcome escalated only: " on officer_complete).
// options (the {label, effect} objects) are the caller's to add.
func askContractProps(scope string) map[string]any {
	str := func(max int, desc string) map[string]any {
		p := map[string]any{"type": "string", "description": scope + desc}
		if max > 0 {
			p["maxLength"] = max
		}
		return p
	}
	return map[string]any{
		"kind": map[string]any{"type": "string", "enum": officers.AskKinds,
			"description": scope + "decision (your owner picks one of 2-4 options), opinion (you want their view: say used_for) or info (you need a fact: a free answer)."},
		"decision": str(officers.MaxAskDecisionRunes, "ONE plain line, at most 80 characters, saying what is decided or asked, for a person who has not read the item — e.g. \"Shorten today's post so it can go out?\". "+
			"It heads the card and the phone notification. No ids, item keys, # numbers or markup."),
		"why_now":       str(officers.MaxAskWhyNowRunes, "One line, at most 200 characters: why this needs your owner now (what is due, what is blocked)."),
		"if_no_answer":  str(officers.MaxAskLineRunes, "One line, at most 160 characters: what happens if nobody answers by the deadline (required for opinion and info). On a decision only why its on_expiry option is taken; never another outcome."),
		"recommend":     str(officers.MaxAskOptionLabelRunes, "kind decision: the label of the option you would pick, exactly as in options. Not sent for opinion or info."),
		"recommend_why": str(officers.MaxAskLineRunes, "kind decision: one line, at most 160 characters, on why you would pick it."),
		"used_for":      str(officers.MaxAskLineRunes, "kind opinion (required) or info: one line, at most 160 characters, on what you will use the answer for."),
		"on_expiry": str(officers.MaxAskOptionLabelRunes, "kind decision (required): the label of the option TAKEN if nobody answers, exactly as in options. "+
			"It is shown on the card and applied at the deadline once your officer's no-answer defaults apply. Not sent for opinion or info."),
		"detail": str(officers.MaxAskDetailRunes, "Optional: the longer explanation, shown when your owner taps for more (at most 4,000 characters)."),
	}
}

// askOptionsProp is the officer tools' options property: {label, effect}
// objects, scope leading its description.
func askOptionsProp(scope string) map[string]any {
	return map[string]any{"type": "array", "maxItems": officers.MaxAskOptions,
		"items": map[string]any{"type": "object", "additionalProperties": false, "required": []string{"label"},
			"properties": map[string]any{
				"label":  map[string]any{"type": "string", "maxLength": officers.MaxAskOptionLabelRunes, "description": "The button's text: a short, unique answer."},
				"effect": map[string]any{"type": "string", "maxLength": officers.MaxAskOptionEffectRunes, "description": "What happens if they pick it (required for kind decision): what you or muster then does."},
			}},
		"description": scope + "The answers to pick from: 2-4 for kind decision, each with its effect; none or 2-4 for opinion and info."}
}

// withAskContractProps is attention_ask's definition d as a builtin
// officer's instance is offered it: the ask contract's properties added, and
// effects (its options stay plain labels). d is never modified.
func withAskContractProps(d agents.ToolDef) agents.ToolDef {
	params := maps.Clone(d.Parameters)
	props, _ := params["properties"].(map[string]any)
	props = maps.Clone(props)
	const scope = "Your officer's ask contract: "
	maps.Copy(props, askContractProps(scope))
	props["effects"] = map[string]any{"type": "array", "items": map[string]any{"type": "string", "maxLength": officers.MaxAskOptionEffectRunes}, "maxItems": officers.MaxAskOptions,
		"description": scope + "what happens if they pick each option, in the same order as options (required for kind decision)."}
	params["properties"] = props
	d.Parameters = params
	d.Description += " " + officers.AskContractInstruction
	return d
}
