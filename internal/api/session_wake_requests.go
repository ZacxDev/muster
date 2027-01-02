package api

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// ---------------------------------------------------------------------------
// A DECISION ON WORK A MIRRORED SESSION ASKED FOR WAKES THAT SESSION
// (migration 0178; docs/attention.md#delivery). session_wake.go wakes a
// session about what it RAISED or WROTE itself — an ask, a reply draft, a
// page. This file adds two things a session ASKS muster for, whose decision
// the owner makes later, elsewhere:
//
//   - AN OFFICER'S DRAFT. A session enqueues an item for one of the owner's
//     officers (officer_item_enqueue, from its own MCP door), the officer files
//     an outbound draft for that item, and the owner approves or rejects it —
//     and later it is sent, fails, or may have been sent, on whichever attempt
//     of its retry chain (0175) it ends. The session that enqueued the item
//     (officer_items.requested_host / requested_session) is told each.
//   - A STEP-UP CARD. A session's owner-authority MCP call on a guarded
//     machine files a confirmation card instead of running
//     (hostStepUpGate); the owner confirms or refuses it on their phone,
//     dismisses it, or decides the card's draft on another door. The session
//     whose call raised it (StepUpCard.RaisedByHost / RaisedBySession) is told
//     which, once.
//
// 🔴 THE SESSION IS THE ONE MUSTER BOUND, NEVER ONE A CALLER NAMED. Both
// records are written from the bound caller only: officer_item_enqueue's
// toolCaller (the mirror token's host plus the window that host lists running
// the session now) and hostStepUpGate's. No payload field, argument or header
// reaches either, and an item enqueued any other way (the admin API, the
// owner's pages, a plugin, a schedule) names no session and wakes none.
//
// 🔴 EVERYTHING ELSE IS session_wake.go's, UNCHANGED: one renderer (renderWake,
// whose cases for these kinds carry ids, a decision word, an attempt count and
// a tool name from muster's own ledger — and only a rejection's reason the
// OWNER gave, fenced, or a check refusal's reason the PLUGIN gave, fenced as
// the plugin's: migration 0183, wakeOfficerDraftRefused — or a confirmed
// step-up call's refusal the TOOL gave, one line, fenced as the tool's:
// migration 0202, stepUpToolRefusal), the send queue and its gate, the session pin, a fresh
// sign-in for the owner's words, "Not delivered" after a day, Retry delivery.
// ---------------------------------------------------------------------------

// wakeOfficerItemRequester is the mirrored session that enqueued the item
// officer draft d was filed for, ok false when no session did (or d is not an
// officer's outbound draft).
func (s *Server) wakeOfficerItemRequester(ctx context.Context, d plugins.Draft) (host, sess string, item int64, ok bool) {
	if s.officerStore == nil || !d.IsOutbound() || d.OfficerItemID == nil || *d.OfficerItemID <= 0 || d.OwnerID <= 0 {
		return "", "", 0, false
	}
	h, sid, err := s.officerStore.ItemRequester(ctx, d.OwnerID, *d.OfficerItemID)
	if err != nil {
		return "", "", 0, false
	}
	host, sess, ok = wakeTarget(h, sid)
	return host, sess, *d.OfficerItemID, ok
}

// wakeForOfficerDraftDecision is the wake the owner's decision on officer
// draft d owes the session that enqueued its item (host, sess): approved or
// rejected, and — with a rejection — the reason the OWNER gave (0123), fenced.
func wakeForOfficerDraftDecision(d plugins.Draft, item int64, host, sess string) (sessionwake.New, bool) {
	n := sessionwake.New{Kind: sessionwake.KindOfficerDraftDecided, DraftID: d.ID, OfficerItemID: item, Host: host, Session: sess}
	switch d.Status {
	case plugins.DraftApproved:
		n.Decision = sessionwake.DecisionApproved
	case plugins.DraftRejected:
		n.Decision = sessionwake.DecisionRejected
		if d.DecisionReason != nil {
			n.OperatorText = *d.DecisionReason
		}
	default:
		return sessionwake.New{}, false
	}
	return n, true
}

// wakeOfficerDraftDecided files the wake the owner's decision on officer draft
// d owes the session that enqueued its item (decideDraftAs, through
// wakeDraftDecided: every door), reporting whether it filed a NEW one.
//
// 🔴 THAT REPORT, NOT A PREDICTION, IS WHAT DECIDES WHERE A REJECTION GOES
// (operator decision: a rejection of work a session asked for is that
// session's). decideDraftAs files this wake FIRST, and only a rejection whose
// wake was actually created here is kept from the officer (outboundSettledTo,
// endForRequester): no session recorded, a host that does not mirror here, a
// store or host-list error, or a decision that already had its wake — and the
// rejection goes back to the officer as it always has. A rejection is never
// dropped on the floor; one the session then never receives is handed back too
// (wakeNotDelivered).
func (s *Server) wakeOfficerDraftDecided(ctx context.Context, d plugins.Draft, via plugins.DraftDecisionSource) bool {
	octx := s.queuedPrincipal(context.WithoutCancel(ctx), d.OwnerID)
	host, sess, item, ok := s.wakeOfficerItemRequester(octx, d)
	if !ok {
		return false
	}
	n, ok := wakeForOfficerDraftDecision(d, item, host, sess)
	if !ok {
		return false
	}
	if via.Via == plugins.DraftViaMCP {
		n.ViaHost, n.ViaSession = via.Host, via.Session
	}
	return s.fileWake(ctx, d.OwnerID, n)
}

// wakeOfficerDraftRefused files the wake a plugin's pre-approval refusal of
// officer draft d owes the session that enqueued its item (outboundSettledTo,
// on the check's fresh refusal), reporting whether it filed a NEW one.
//
// 🔴 THAT REPORT, AS FOR AN OWNER'S REJECTION, DECIDES WHERE THE REFUSAL GOES
// (operator decision 2026-11-23: a plugin's refusal of work a session asked for
// is that session's). Only a refusal whose wake was created here is kept from
// the officer (endForPluginRefusal); in every other case the officer gets its
// draft.refused item as before, and a wake that then settles "Not delivered"
// hands the refusal back to the officer once (wakeNotDelivered).
//
// retryAt is the refusal's retry_at (parseRetryAt), nil for none: kept on the
// wake (0183's retry_at), so the line says it and a hand-back carries it.
func (s *Server) wakeOfficerDraftRefused(ctx context.Context, d plugins.Draft, retryAt *time.Time) bool {
	if !d.RefusedByCheck() {
		return false
	}
	octx := s.queuedPrincipal(context.WithoutCancel(ctx), d.OwnerID)
	host, sess, item, ok := s.wakeOfficerItemRequester(octx, d)
	if !ok {
		return false
	}
	// The PLUGIN's reason (an outside party's words): fenced on the line, and
	// never the owner's (wakeCarriesOwnerText).
	n := sessionwake.New{Kind: sessionwake.KindOfficerDraftDecided, DraftID: d.ID, OfficerItemID: item,
		Decision: sessionwake.DecisionPluginRefused, OperatorText: plugins.RefusalText(d.Detail), Host: host, Session: sess}
	if retryAt != nil {
		n.RetryAt = retryAt.UTC()
	}
	return s.fileWake(ctx, d.OwnerID, n)
}

// wakeNotDelivered is what follows wake w settling "Not delivered" (handWake's
// give-up, settleWakeRow's cancelled or day-old row): for the REJECTION or the
// PLUGIN REFUSAL of an officer's draft that was kept from the officer because
// this wake would tell the session (endForRequester, endForPluginRefusal), it
// goes back to the officer after all — the draft.refused follow-up its item
// would have had, the owner's or the plugin's reason, body and plan in it
// (draftEndFor). Its
// item was finished already, so only the follow-up is filed, bounded and held
// like any other, and once: a draft's follow-up that exists in any state is
// the answer. It names no session (the one that was not reached), so the
// officer owns the redraft. Every other wake: nothing (its Retry delivery is
// the owner's).
func (s *Server) wakeNotDelivered(ctx context.Context, w sessionwake.Wake) {
	if !wakeKeptFromOfficer(w) || s.officerStore == nil || s.ext.Plugins == nil || w.Owner <= 0 {
		return
	}
	octx := s.queuedPrincipal(context.WithoutCancel(ctx), w.Owner)
	d, err := s.ext.Plugins.Draft(octx, w.DraftID)
	// The draft must still be what the wake says: refused by its plugin's
	// check for a plugin_refused wake, rejected by its owner otherwise.
	if err != nil || d.Officer == nil || !d.IsOutbound() || d.Status != plugins.DraftRejected ||
		d.RefusedByCheck() != (w.Decision == sessionwake.DecisionPluginRefused) {
		return
	}
	// The follow-up the end would have had: the owner's reason, or the
	// plugin's (draftEndFor, as outboundSettledTo builds it).
	e := draftEndFor(d, *d.Officer, "", settledByOwner, ownerRejectionDetail(d), nil)
	if d.RefusedByCheck() {
		// The refusal's retry_at, kept on the wake: the item carries it as a
		// direct refusal's does (the officer page's Re-file default).
		var retryAt *time.Time
		if !w.RetryAt.IsZero() {
			at := w.RetryAt.UTC()
			retryAt = &at
		}
		e = draftEndFor(d, *d.Officer, "", settledByPlugin, plugins.RefusalText(d.Detail), retryAt)
	}
	if e.FollowUp == nil {
		return
	}
	// 🔴 THE SESSION WAS NOT REACHED, SO THE REDRAFT IS THE OFFICER'S ALONE: its
	// follow-up names no session (builtin.DraftEnd.NoRequester), or every later
	// decision on it would wait another day (wakeGiveUp) for the same session
	// before coming back here.
	e.NoRequester = true
	if had, err := s.officerStore.SubjectItems(octx, w.Owner, e.FollowUp.Kind, e.FollowUp.SubjectKey); err != nil || len(had) > 0 {
		return
	}
	res, err := s.officerStore.DraftEnded(octx, w.Owner, e, time.Now())
	if err != nil {
		s.logger.Printf("session wake %d: draft %d's %s was not delivered to its session, and could not go back to %s: %v",
			w.ID, d.ID, wakeEndWord(w), *d.Officer, err)
		return
	}
	s.logger.Printf("session wake %d: draft %d's %s was not delivered to its session; it went back to %s as %s item %d (held: %v)",
		w.ID, d.ID, wakeEndWord(w), *d.Officer, draftRefusedKind, res.FollowUp, res.Held)
}

// wakeKeptFromOfficer reports whether wake w is one whose filing kept an
// officer draft's unsent end from the officer: the owner's rejection
// (endForRequester) or the plugin's refusal (endForPluginRefusal). THE ONE
// RULE for both, read by wakeNotDelivered and wakeWentToOfficer.
func wakeKeptFromOfficer(w sessionwake.Wake) bool {
	return w.Kind == sessionwake.KindOfficerDraftDecided &&
		(w.Decision == sessionwake.DecisionRejected || w.Decision == sessionwake.DecisionPluginRefused)
}

// wakeEndWord is what a wakeKeptFromOfficer wake's line calls its end.
func wakeEndWord(w sessionwake.Wake) string {
	if w.Decision == sessionwake.DecisionPluginRefused {
		return "refusal"
	}
	return "rejection"
}

// wakeWentToOfficer reports whether wake w is an officer draft's rejection or
// plugin refusal that settled "Not delivered" — the wake wakeNotDelivered
// handed back to the officer (every "Not delivered" settle calls it). Its line
// says so and offers no Retry, and retryWake refuses one: a retried line would
// tell the session the officer will not redraft what the officer now has.
func wakeWentToOfficer(w sessionwake.Wake) bool {
	return wakeKeptFromOfficer(w) && w.State == sessionwake.Unconfirmed && strings.HasPrefix(w.Detail, "Not delivered")
}

// officerOutcomeDecision is the outcome word of an attempt that ENDED its
// chain in status st, "" for one that did not end it.
func officerOutcomeDecision(st string) string {
	switch plugins.DraftStatus(st) {
	case plugins.DraftSent:
		return sessionwake.DecisionSent
	case plugins.DraftFailed:
		return sessionwake.DecisionFailed
	case plugins.DraftUnconfirmed:
		return sessionwake.DecisionUnconfirmed
	}
	return ""
}

// wakeOfficerOutcomesDue files the outcome wake every approved officer draft
// whose retry chain has since ended owes the session that enqueued its item:
// the ONE writer of an officer outcome line, whichever attempt the chain ended
// on and however it settled (the plugin's result, a lease that lapsed, its
// retries spent). The session and the item are the decision wake's, and so is
// where the approval was made.
func (s *Server) wakeOfficerOutcomesDue(ctx context.Context) {
	if !s.wakesOn() {
		return
	}
	owed, err := s.ext.SessionWakes.OfficerOutcomesOwed(ctx, wakeBatch)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			s.logger.Printf("session wakes: officer draft outcomes owed: %v", err)
		}
		return
	}
	for _, o := range owed {
		dec := officerOutcomeDecision(o.Status)
		if dec == "" {
			continue
		}
		octx := s.queuedPrincipal(ctx, o.Owner)
		decided, err := s.ext.SessionWakes.Get(octx, o.Decision)
		if err != nil || decided.Kind != sessionwake.KindOfficerDraftDecided || decided.Decision != sessionwake.DecisionApproved {
			continue
		}
		s.fileWake(octx, o.Owner, sessionwake.New{Kind: sessionwake.KindOfficerDraftOutcome, DraftID: o.DraftID,
			OfficerItemID: decided.OfficerItemID, Decision: dec, Count: max(o.Attempt, 1), Host: decided.Host, Session: decided.Session,
			ViaHost: decided.ViaHost, ViaSession: decided.ViaSession})
	}
}

// ---------------------------------------------------------------------------
// Step-up cards.
// ---------------------------------------------------------------------------

// isStepUpCard reports whether a is a step-up card hostStepUpGate filed.
func isStepUpCard(a attention.Ask) bool {
	return a.StepUp != nil && a.Asker.System && a.Asker.Label == hostDecisionLabel
}

// wakeForStepUp is the wake step-up card a owes the session whose call raised
// it, settled as decision: the card and the tool's name — the tool from
// muster's own ledger (hostStepUpTools), never the call's arguments or its
// output — and, for a confirmed call the tool refused (confirmed_failed) only,
// toolRefusal: the refusal's one line stepUpToolRefusal kept ("" for none).
// ok false for any other ask, or a card no session raised.
func wakeForStepUp(a attention.Ask, decision, toolRefusal string) (sessionwake.New, bool) {
	if !isStepUpCard(a) {
		return sessionwake.New{}, false
	}
	if !stepUpCardTool(a.StepUp.Tool) {
		return sessionwake.New{}, false
	}
	host, sess, ok := wakeTarget(a.StepUp.RaisedByHost, a.StepUp.RaisedBySession)
	if !ok {
		return sessionwake.New{}, false
	}
	n := sessionwake.New{Kind: sessionwake.KindStepUpDecided, AskID: a.ID, Component: a.StepUp.Tool, Decision: decision,
		Host: host, Session: sess}
	if decision == sessionwake.DecisionConfirmedFailed {
		n.OperatorText = toolRefusal
	}
	return n, true
}

// wakeStepUpDecided files the wake step-up card a, just settled as decision,
// owes the session whose call raised it (hostDecisionForAnswer: the phone's
// Refuse; wakeDismissed: the owner's Dismiss; wakeStepUpsSettledBy). It
// carries no text.
func (s *Server) wakeStepUpDecided(ctx context.Context, a attention.Ask, decision string) {
	s.wakeStepUpRan(ctx, a, decision, "")
}

// wakeStepUpRan is wakeStepUpDecided for a card whose call was confirmed and
// run (hostDecisionForAnswer): confirmed, or confirmed_failed with the tool's
// refusal (stepUpToolRefusal; "" for none).
func (s *Server) wakeStepUpRan(ctx context.Context, a attention.Ask, decision, toolRefusal string) {
	if n, ok := wakeForStepUp(a, decision, toolRefusal); ok {
		s.fileWake(ctx, a.Owner, n)
	}
}

// stepUpToolRefusal is why the tool refused a confirmed step-up call, as the
// session's wake carries it: the "error" of the tool's JSON error result
// (isToolErr), as one line (control characters as spaces, whitespace
// collapsed) of at most sessionwake.MaxStepUpReasonRunes. "" for a result that
// is not a refusal — 🔴 a call that ran never puts its output on the line —
// for a tool whose refusals muster does not relay (stepUpRefusalRelay), and
// for a refusal the tool MARKED as quoting an outside party's free text
// (toolErrOutsideText: plugin_draft_decide's draft the plugin refused at its
// check), whatever the tool's entry says.
//
// A stepUpRelayOwnMarked tool (dispatch_approve) relays only a refusal it
// MARKED as muster's and the owner's host's own words (toolErrOwnTextKey:
// spawnRefusal's, the host refusing the start, e.g. no_repo); every other
// refusal of it is withheld, as before.
func stepUpToolRefusal(tool, out string) string {
	c, ok := stepUpRefusalRelay[tool]
	if !ok || c.mode == stepUpRelayNone || !isToolErr(out) {
		return ""
	}
	var r struct {
		Error       string `json:"error"`
		OutsideText bool   `json:"outside_text"`
		OwnText     bool   `json:"own_text"`
	}
	if json.Unmarshal([]byte(out), &r) != nil || r.OutsideText || (c.mode == stepUpRelayOwnMarked && !r.OwnText) {
		return ""
	}
	return strings.TrimSpace(mirror.OneLine(r.Error, sessionwake.MaxStepUpReasonRunes))
}

// stepUpRelayMode is whether a tool's refusals reach its session
// (stepUpRefusalRelay).
type stepUpRelayMode int

const (
	// stepUpRelayNone: no refusal of the tool is relayed.
	stepUpRelayNone stepUpRelayMode = iota
	// stepUpRelayAll: every refusal is muster's own words, and is relayed.
	stepUpRelayAll
	// stepUpRelayUnmarked: every refusal is relayed except the ones the tool
	// marks as quoting an outside party's free text (toolErrOutsideText).
	stepUpRelayUnmarked
	// stepUpRelayOwnMarked: only the refusals the tool marks as muster's and
	// the owner's host's own words (toolErrOwnTextKey) are relayed; every
	// other is withheld. Fail-closed: an unmarked refusal is never relayed.
	stepUpRelayOwnMarked
)

// stepUpRelayClass is one owner-authority tool's entry in stepUpRefusalRelay.
type stepUpRelayClass struct {
	mode stepUpRelayMode
	why  string
}

// relays reports whether an UNMARKED refusal of the tool reaches its session
// (a stepUpRelayOwnMarked tool relays only its marked ones).
func (c stepUpRelayClass) relays() bool {
	return c.mode == stepUpRelayAll || c.mode == stepUpRelayUnmarked
}

// stepUpRefusalRelay is THE LEDGER of whether a confirmed step-up call's
// refusal reaches its session (stepUpToolRefusal), for every tool in
// hostStepUpTools and tapTools (TestStepUpRefusalRelayIsALedger fails when that set
// changes and this one does not).
//
// 🔴 THE RULE: a tool is relayed only when every "error" it can return is
// muster's own words — fixed text, ids, status words, the calling session's
// own arguments — plus at most a NAME an outside party chose that a pattern
// holds to a slug of bounded length (an identifier, never prose), and that the session already
// read from the list tools it decides through. A tool any of whose refusals
// can carry an outside party's FREE TEXT is withheld: its session is told the
// tool refused, and that muster does not relay why — unless the tool marks
// exactly those refusals (toolErrOutsideText), when it is relayed and only the
// marked refusals are withheld, per refusal (plugin_draft_decide) — or, the
// other way round, marks the refusals that ARE its own words
// (toolErrOwnTextKey), when only those are relayed (dispatch_approve: a host's
// refusal of the start, stepUpRelayOwnMarked). The relayed
// text is fenced as untrusted on the line whatever this says (renderWake).
//
// 🔴 THE LEDGER TEST CHECKS WHICH TOOLS ARE LISTED, NOT WHAT THEIR ERRORS SAY
// (TestStepUpRefusalRelayIsALedger). A relayed tool that later wraps outside
// text in an error without toolErrOutsideText is caught by nothing here: it
// then relies on the fence and the MaxStepUpReasonRunes cut alone. Re-read a
// relayed tool's refusals when you change them.
var stepUpRefusalRelay = map[string]stepUpRelayClass{
	attentionAnswerTool: {stepUpRelayAll, "fixed text, the ask's id and status, the caller's own host"},
	connectorRequestDecideTool: {stepUpRelayAll, "muster's text plus the requested connector's name, which another agent typed but " +
		"ValidateName holds to [a-z0-9-]{1,63}, and the agent, pool and officer names muster or the owner set"},
	pluginDraftDecideTool: {stepUpRelayUnmarked, "muster's text (hash mismatch, expired, not checked, ...), except a draft the plugin refused " +
		"at its check, refused saying the PLUGIN's own reason (plugins.RefusalText(d.Detail)): that one is marked " +
		"(draftDecisionRefusalQuoting → toolErrOutsideText) and withheld"},
	agentDestroyTool: {stepUpRelayAll, "fixed text, the session's own agent label or dispatch id, and muster's own end reasons"},
	dispatchApproveTool: {stepUpRelayOwnMarked, "a refusal can carry a plugin task's upstream claimant names and model ids from a " +
		"remote model catalogue, so only the host's refusal of a host start is relayed: marked by spawnRefusal for the codes " +
		"whose detail is the owner's own host's fixed text plus the repository's name and the caller's own base (no_repo, " +
		"unavailable, bad_clone, bad_base); and a task that changed since it was held, in fixed words and the new hold's id (holdAgain)"},
	routeReplyToolName: {stepUpRelayAll, "muster's text (the outbound screen names what it found, never the body's words); a review whose " +
		"reviewer takes no mail names its pull request as owner/repo#n parsed from the routed message, held to " +
		"prroute.RepoPattern, GitHub's 39/100-character owner/name bounds (noMailReviewPR) and an integer, which the routed " +
		"paste already showed the session"},
	pluginMessageRouteTool:        {stepUpRelayAll, "fixed text, ids and status words; session labels go under candidates, never error"},
	pluginRequestDecideTool:       {stepUpRelayAll, "muster's text plus a pairing requester's plugin name, held to [a-z0-9-]{1,40} (plugins.ValidName), which plugin_requests_list already showed the session"},
	pluginOutboundBatchDecideTool: {stepUpRelayAll, "fixed text, the session's own batch id and muster's own block reasons"},
	officerItemEnqueueTool:        {stepUpRelayAll, "fixed text and the session's own arguments (a store refusal echoes the values it sent)"},
	pluginContentSetDecideTool:    {stepUpRelayAll, "fixed text, ids, and the session's own arguments' decode error"},
	// The tools only a session that asks on every machine files a card for
	// (tapTools).
	taskCommentTool:                  {stepUpRelayAll, "fixed text and the task's id"},
	taskSetStatusTool:                {stepUpRelayAll, "fixed text, the task's id and status words"},
	sessionRouteTool:                 {stepUpRelayAll, "fixed text; the per-session refusals are not errors, so they are not relayed"},
	chiefRestartTool:                 {stepUpRelayNone, "a refusal can carry the provisioner's own words"},
	pluginDraftRetryTool:             {stepUpRelayNone, "a refusal can carry the plugin's own words"},
	pluginContentEntryVetoTool:       {stepUpRelayAll, "fixed text and ids"},
	pluginContentSetSuspendTool:      {stepUpRelayAll, "fixed text and ids"},
	pluginContentTemplateSuspendTool: {stepUpRelayAll, "fixed text and ids"},
}

// wakeStepUpsSettledBy files, for every step-up card about draft d that its
// decision on another door just settled (settleDraftStepUps, which answers
// each with stepUpDraftAnswer), the wake it owes the session whose call raised
// it. A card the phone confirmed or refused is hostDecisionForAnswer's (its
// answer is the option), never this one's.
func (s *Server) wakeStepUpsSettledBy(ctx context.Context, d plugins.Draft, via string) {
	if !s.wakesOn() || s.ext.Attention == nil || d.ID <= 0 {
		return
	}
	dec := sessionwake.DecisionSettledRejected
	if d.Status == plugins.DraftApproved {
		dec = sessionwake.DecisionSettledApproved
	}
	answer := stepUpDraftAnswer(d, via)
	asks, err := s.ext.Attention.Search(ctx, attention.Search{DraftID: d.ID, Limit: attention.MaxSearchResults})
	if err != nil {
		return
	}
	// ONE LINE PER SESSION PER DECISION: a session that raised several cards
	// for the draft is told once (the newest: Search reads newest first).
	told := map[string]bool{}
	for _, a := range asks {
		if !isStepUpCard(a) || a.StepUp.DraftID != d.ID || a.Status != attention.Answered ||
			a.Answer == hostDecisionConfirm || a.Answer == hostDecisionRefuse || strings.TrimSpace(a.Answer) != answer {
			continue
		}
		if k := stepUpSessionKey(a); k != "" {
			if told[k] {
				continue
			}
			told[k] = true
		}
		s.wakeStepUpDecided(ctx, a, dec)
	}
}

// stepUpCardRef is a step-up wake's card as its line names it.
func stepUpCardRef(w sessionwake.Wake) string {
	return "step-up card #" + strconv.FormatInt(w.AskID, 10) + ", which this session's " + w.Component + " call raised"
}

// officerDraftRef is an officer wake's draft and item as its line names them.
func officerDraftRef(w sessionwake.Wake) string {
	d := "draft #" + strconv.FormatInt(w.DraftID, 10)
	if w.Kind == sessionwake.KindOfficerDraftOutcome && w.Count > 1 {
		d += " (attempt " + strconv.Itoa(w.Count) + " of its retry chain)"
	}
	return d + ", which an officer filed for officer item #" + strconv.FormatInt(w.OfficerItemID, 10) + " that this session enqueued"
}
