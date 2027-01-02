package api

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/metrics"
)

// ---------------------------------------------------------------------------
// THE AUTOMATIC PRIMARY ROLLOVER (docs/chief.md#automatic-primary-rollover)
//
// The chief's primary chat mostly processes inbound deliveries and needs no
// long-running context, but it grows with every one of them. Its runtime is
// meant to compact it, and may not: a Claude Code CLI on a provider that counts
// tokens differently (and reserves output room) only compacts near the window
// it BELIEVES the model has, so the chat can reach the provider's real limit
// first, and from then on every turn of it fails with the provider's
// context-window error. Restarting the chief resumes the same conversation, so
// it does not help; a fresh primary does.
//
// So every ChiefPrimaryRolloverInterval this sweep looks at each chief's
// primary, and one that is OVER THE THRESHOLD (Extensions.
// ChiefPrimaryRolloverTokens, MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS) is rolled
// to a fresh primary — through startFreshPrimary, the owner's own Fresh
// primary, with FreshPrimaryRolloverHandoverPrompt as the old chat's last
// prompt. Over the threshold is ONE rule: its latest RECORDED context fill
// is above it (chatContext: the one reading the chat's context chip shows).
//
// ⚠ A PRIMARY ALREADY BROKEN BY AN OVERFLOW IS STILL ROLLED BY THAT RULE: its
// failing turns report no usage, and the fill read is the newest turn that
// DID (usage_known), so the large fill recorded before the failures is what
// it reads. Its handover turn fails too; handOverPrimary stores that failure
// and the new primary starts anyway.
//
// 🔴 ONLY WHEN IDLE (rolloverGate): never while a turn runs on the chief or in
// the primary, a plugin message is queued for its owner (or a retry of them
// runs), the chief is not running, another fresh primary is being made, the
// owner TYPED into the primary in the last ChiefRolloverOwnerQuiet, or a page
// of the owner's is showing the primary now (the chat-presence report); the
// sweep skips it and tries again next tick. The switch itself is the owner's
// Fresh primary's, unchanged: the store's one transaction, so every delivery
// lands in exactly one of the two chats — and it names the primary it judged,
// so a primary another replica replaced meanwhile is never replaced again
// (agents.ErrPrimaryMoved).
//
// 🔴 PAST THE HARD LIMIT (rolloverHardLimit: 1.5 × the threshold, derived)
// THE IDLE RULE GIVES WAY, BUT NEVER TO A RUNNING TURN. A chief that is busy,
// or has a delivery queued, at every tick is never idle, so the rule above
// alone let a primary grow until the provider refused every turn of it. Past
// the hard limit the primary is rolled at the next GAP BETWEEN TURNS, whatever
// is queued, whatever the owner typed lately and whatever page shows it
// (rolloverGate with pastHardLimit). What still refuses: a turn running on the
// chief or in the primary, the chief not running, ChiefRolloverMinAge, and
// another fresh primary under way. A turn is never cancelled; the roll waits.
//
// The gap is reached at TWO deterministic points, both under the chief's
// session claim (agents.Store.ClaimKickoffForDelivery: the claim a plugin
// delivery holds from picking its session to the end of its turn — muster's
// other delivered turns take it too — and which loses while the owner's typed
// turn runs), so no plugin delivery can pick the old primary and then run in
// it after the switch:
//
//  1. BEFORE EACH PLUGIN DELIVERY'S TURN (rollPrimaryBeforeDelivery, the
//     Deliverer's BeforeTurn): the delivery has won the claim, the turn before
//     it has ended, and its session is not picked yet; so a chief working
//     through a queue is rolled between two of its messages and the next one
//     runs in the new primary — the same attempt, once.
//  2. THE SWEEP (rollChiefPrimary): it takes the claim itself for the gate and
//     the switch (a claim it cannot take is a turn under way: tried at the
//     next delivery or tick), releases it, and starts a retry of the owner's
//     queued messages, which are delivered to the new primary.
//
// A queued plugin message is bound to its OWNER, not to a chat: its session is
// picked when it is delivered (plugins.Deliverer's Primary, under the claim),
// so none is moved, lost or sent twice by a switch. A delivery the HANDOVER's
// turns keep out (the runtime is busy, nothing sent) stays queued, and the
// queue is handed on again once the handover has ended.
//
// Every other turn muster puts to the chief (an owner's answer, a session's
// question, an officer's hand-off, a route's answer) picks its chat before it
// takes the claim, so each asks again once it holds it (afterFreshPrimary); a
// line a person typed is refused with its text given back, or goes to the new
// primary when its door is the chief and not one chat.
//
// 🔴 NEVER IN A LOOP: a primary younger than ChiefRolloverMinAge is not
// rolled, whatever its fill and whatever the threshold (whose bounds the
// server's configuration enforces too), so at most one rollover per chief per
// ChiefRolloverMinAge can happen.
//
// A chief on a host has no gateway turn and no primary to roll: chiefAgent
// skips its row (ErrChiefOnHost), and rollChiefPrimary refuses any row that is
// not provisioned besides.
// ---------------------------------------------------------------------------

// ChiefPrimaryRolloverInterval is how often the rollover sweep runs.
const ChiefPrimaryRolloverInterval = 10 * time.Minute

// DefaultChiefPrimaryRolloverTokens is the server's default threshold
// (MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS unset).
const DefaultChiefPrimaryRolloverTokens int64 = 150_000

// Why a primary over its threshold was not rolled this tick (rolloverGate).
const (
	// rolloverClaimHeld: past the hard limit, the chief's session claim is
	// held — a delivered turn is under way (or about to pick its session).
	rolloverClaimHeld       = "claim_held"
	rolloverTurnRunning     = "turn_running"
	rolloverDeliveryQueued  = "delivery_queued"
	rolloverChiefNotRunning = "chief_not_running"
	rolloverTooNew          = "primary_too_new"
	rolloverOwnerRecent     = "owner_typed_recently"
	rolloverChatOpen        = "chat_open"
)

// ChiefRolloverMinAge is how old a primary must be before the sweep may roll
// it: the loop guard (the fresh primary it makes is never rolled within it).
const ChiefRolloverMinAge = time.Hour

// ChiefRolloverOwnerQuiet is how long since the owner last typed into a
// primary before the sweep may roll it: a conversation under way is not cut.
const ChiefRolloverOwnerQuiet = 15 * time.Minute

// chiefPrimaryRolloverOn reports whether the sweep runs: a threshold, a
// gateway to run the handover with, and the stores it reads and writes.
func (s *Server) chiefPrimaryRolloverOn() bool {
	if s.ext.ChiefPrimaryRolloverTokens <= 0 || s.ext.Gateway == nil || s.ext.Agents == nil || s.ext.ChiefUsage == nil {
		return false
	}
	_, ok := s.chiefChatStore()
	return ok
}

// RunChiefPrimaryRollover runs ChiefPrimaryRolloverPass every interval (<= 0:
// ChiefPrimaryRolloverInterval) until ctx ends. It does nothing with the
// rollover off (chiefPrimaryRolloverOn).
func (s *Server) RunChiefPrimaryRollover(ctx context.Context, interval time.Duration) {
	if !s.chiefPrimaryRolloverOn() {
		return
	}
	if interval <= 0 {
		interval = ChiefPrimaryRolloverInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if _, err := s.ChiefPrimaryRolloverPass(ctx); err != nil && !errors.Is(err, context.Canceled) {
			s.logger.Printf("chief rollover: %v", err)
		}
	}
}

// ChiefPrimaryRolloverPass is one sweep over every owner's chief: it returns
// how many primaries it rolled.
//
// The chiefs are found as the agent watchdog finds its agents (every agent,
// as System), and each is then resolved and acted on AS ITS OWNER
// (attentionPrincipal, then chiefAgent): the owner's own chief rule —
// toggled off, on a host (no gateway turn), a second row labelled chief —
// decides, never this list.
func (s *Server) ChiefPrimaryRolloverPass(ctx context.Context) (int, error) {
	if !s.chiefPrimaryRolloverOn() {
		return 0, nil
	}
	list, err := s.ext.Agents.List(authz.System(ctx))
	if err != nil {
		return 0, err
	}
	owners := map[int64]bool{}
	for _, a := range agents.ProvisionedOnly(list) {
		if labelledChief(a) && a.OwnerID > 0 {
			owners[a.OwnerID] = true
		}
	}
	ids := make([]int64, 0, len(owners))
	for o := range owners {
		ids = append(ids, o)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	rolled := 0
	for _, o := range ids {
		if ctx.Err() != nil {
			return rolled, ctx.Err()
		}
		octx := s.attentionPrincipal(ctx, o)
		chief, err := s.chiefAgent(octx)
		if err != nil {
			continue
		}
		if s.rollChiefPrimary(octx, chief) {
			rolled++
		}
	}
	return rolled, nil
}

// rolloverClaimPrefix names the sweep's hold of a chief's session claim
// (rollPrimaryPastHardLimit), so a holder read elsewhere says whose it is.
const rolloverClaimPrefix = "chief-rollover/"

// rolloverClaimTTL bounds the sweep's hold of the claim: the gate and the
// store's one switch, never a turn.
const rolloverClaimTTL = 2 * time.Minute

// rolloverHardLimit is THE HARD LIMIT: 1.5 × threshold, derived (no setting
// of its own).
func rolloverHardLimit(threshold int64) int64 {
	return threshold + threshold/2
}

// rolloverPastHardLimit is THE HARD-LIMIT RULE: whether a primary whose latest
// recorded context fill is tokens (found false: none recorded) is past
// rolloverHardLimit(threshold) — strictly above it. threshold <= 0: never.
func rolloverPastHardLimit(threshold, tokens int64, found bool) bool {
	return threshold > 0 && found && tokens > rolloverHardLimit(threshold)
}

// rolloverDue is THE threshold rule: whether a primary whose latest recorded
// context fill is tokens (found false: none recorded) is over threshold.
// threshold <= 0: never.
func rolloverDue(threshold, tokens int64, found bool) bool {
	return threshold > 0 && found && tokens > threshold
}

// rollChiefPrimary rolls octx's owner's chief's primary when it is over the
// threshold and the chief is idle, reporting whether it did. Every decision on
// a primary over its threshold is logged and counted
// (metrics.ChiefPrimaryRollovers); one under it is neither.
func (s *Server) rollChiefPrimary(octx context.Context, chief agents.Agent) bool {
	if !chief.Provisioned() {
		// A chief on a host: chiefAgent never returns one; stated here too.
		return false
	}
	primary, err := s.primarySession(octx, chief)
	if err != nil {
		s.logger.Printf("chief rollover: %s: read the primary: %v", chief.Name, err)
		return false
	}
	// Back onto the owner's primary model once it can be served again
	// (chief_primary_model.go): the same fresh primary, under the same gate.
	if s.returnChiefPrimary(octx, chief, primary) {
		return true
	}
	fill, found := s.chatContext(octx, primary)
	if !rolloverDue(s.ext.ChiefPrimaryRolloverTokens, fill.tokens, found) {
		return false
	}
	if rolloverPastHardLimit(s.ext.ChiefPrimaryRolloverTokens, fill.tokens, found) {
		return s.rollPrimaryPastHardLimit(octx, chief, primary, fill.tokens, false)
	}
	trigger := "context " + strconv.FormatInt(fill.tokens, 10) + " tokens"
	old, fresh, err := s.startFreshPrimary(octx, chief, primary.ID, FreshPrimaryRolloverHandoverPrompt,
		func() string { return s.rolloverGate(octx, chief, primary, false) },
		func(old, fresh agents.ChatSession, wrote bool) {
			s.logger.Printf("chief rollover: %s (chief %d): handover from primary %d to fresh primary %d ended (handover written: %v)",
				chief.Name, chief.ID, old.ID, fresh.ID, wrote)
		})
	var notIdle freshPrimaryNotIdle
	switch {
	case errors.As(err, &notIdle):
		s.logger.Printf("chief rollover: %s: primary %d is over the threshold (%s) but not idle (%s); trying again next sweep",
			chief.Name, primary.ID, trigger, notIdle.why)
		metrics.ChiefPrimaryRollovers.WithLabelValues("not_idle").Inc()
		return false
	case errors.Is(err, agents.ErrFreshPrimaryBusy), errors.Is(err, agents.ErrPrimaryMoved):
		s.logger.Printf("chief rollover: %s: primary %d is over the threshold (%s) but it is being or was already replaced: %v",
			chief.Name, primary.ID, trigger, err)
		metrics.ChiefPrimaryRollovers.WithLabelValues("not_idle").Inc()
		return false
	case err != nil:
		s.logger.Printf("chief rollover: %s: primary %d is over the threshold (%s); the rollover failed: %v",
			chief.Name, primary.ID, trigger, err)
		metrics.ChiefPrimaryRollovers.WithLabelValues("failed").Inc()
		return false
	}
	s.logger.Printf("chief rollover: %s (chief %d): primary %d rolled over to fresh primary %d (%s; threshold %d)",
		chief.Name, chief.ID, old.ID, fresh.ID, trigger, s.ext.ChiefPrimaryRolloverTokens)
	metrics.ChiefPrimaryRollovers.WithLabelValues("rolled").Inc()
	return true
}

// rollPrimaryPastHardLimit rolls chief's primary, whose latest recorded fill
// (tokens) is past the hard limit, at this gap between turns: rolloverGate
// with pastHardLimit, so a queued delivery, the owner's recent typing and an
// open page do not hold it back, and a running turn still does. claimHeld: the
// caller holds the chief's session claim (a delivery, in BeforeTurn); else it
// is taken here for the gate and the switch, released, and the owner's queued
// messages are then retried — into the new primary. It reports whether it
// rolled, and logs and counts every decision (result "hard_limit" when it
// rolled).
func (s *Server) rollPrimaryPastHardLimit(octx context.Context, chief agents.Agent, primary agents.ChatSession, tokens int64, claimHeld bool) bool {
	hard := rolloverHardLimit(s.ext.ChiefPrimaryRolloverTokens)
	trigger := "context " + strconv.FormatInt(tokens, 10) + " tokens; hard limit " + strconv.FormatInt(hard, 10)
	release := func() {}
	if !claimHeld {
		holder := rolloverClaimPrefix + randomHex(6)
		won, err := s.ext.Agents.ClaimKickoffForDelivery(octx, chief.ID, holder, rolloverClaimTTL)
		if err != nil || !won {
			why := rolloverClaimHeld
			if err != nil {
				why += ": " + err.Error()
			}
			s.logger.Printf("chief rollover: %s: primary %d is past the hard limit (%s) but not between turns (%s); rolled at the next gap",
				chief.Name, primary.ID, trigger, why)
			metrics.ChiefPrimaryRollovers.WithLabelValues("not_idle").Inc()
			return false
		}
		var once sync.Once
		release = func() {
			once.Do(func() {
				rctx, cancel := context.WithTimeout(context.WithoutCancel(octx), 10*time.Second)
				defer cancel()
				if err := s.ext.Agents.ReleaseKickoffClaim(rctx, chief.ID, holder); err != nil {
					s.logger.Printf("chief rollover: %s: release the session claim: %v", chief.Name, err)
				}
			})
		}
		defer release()
	}
	old, fresh, err := s.startFreshPrimary(octx, chief, primary.ID, FreshPrimaryRolloverHandoverPrompt,
		func() string { return s.rolloverGate(octx, chief, primary, true) },
		func(old, fresh agents.ChatSession, wrote bool) {
			s.logger.Printf("chief rollover: %s (chief %d): handover from primary %d to fresh primary %d ended (handover written: %v)",
				chief.Name, chief.ID, old.ID, fresh.ID, wrote)
			// The handover's own turns hold the chief's runtime: a queued
			// message they made wait (the runtime refused it as busy, so it
			// was never sent) is handed on now, not at the next message's
			// arrival. One already delivered is no longer queued.
			s.retryQueuedForOwner(octx, chief.OwnerID)
		})
	var notIdle freshPrimaryNotIdle
	switch {
	case errors.As(err, &notIdle):
		s.logger.Printf("chief rollover: %s: primary %d is past the hard limit (%s) but not between turns (%s); rolled at the next gap",
			chief.Name, primary.ID, trigger, notIdle.why)
		metrics.ChiefPrimaryRollovers.WithLabelValues("not_idle").Inc()
		return false
	case errors.Is(err, agents.ErrFreshPrimaryBusy), errors.Is(err, agents.ErrPrimaryMoved):
		s.logger.Printf("chief rollover: %s: primary %d is past the hard limit (%s) but it is being or was already replaced: %v",
			chief.Name, primary.ID, trigger, err)
		metrics.ChiefPrimaryRollovers.WithLabelValues("not_idle").Inc()
		return false
	case err != nil:
		s.logger.Printf("chief rollover: %s: primary %d is past the hard limit (%s); the rollover failed: %v",
			chief.Name, primary.ID, trigger, err)
		metrics.ChiefPrimaryRollovers.WithLabelValues("failed").Inc()
		return false
	}
	s.logger.Printf("chief rollover: %s (chief %d): primary %d is past the hard limit and was rolled over to fresh primary %d without waiting for idle (%s; threshold %d)",
		chief.Name, chief.ID, old.ID, fresh.ID, trigger, s.ext.ChiefPrimaryRolloverTokens)
	metrics.ChiefPrimaryRollovers.WithLabelValues("hard_limit").Inc()
	if !claimHeld {
		// A delivery that met the claim meanwhile stayed queued: hand the
		// owner's queue on now, to the new primary (the claim released first,
		// or every one of them would meet it again).
		release()
		s.retryQueuedForOwner(octx, chief.OwnerID)
	}
	return true
}

// rollPrimaryBeforeDelivery is the plugin Deliverer's BeforeTurn: a delivery
// to chief has won the chief's session claim and is about to pick its
// session. A primary past the hard limit is rolled here (rollPrimaryPastHardLimit
// with the claim held), so the turn runs in the new primary; under the hard
// limit nothing happens (the idle rule is the sweep's, and a delivery is by
// definition not idle).
func (s *Server) rollPrimaryBeforeDelivery(ctx context.Context, chief agents.Agent) {
	if !s.chiefPrimaryRolloverOn() || !chief.Provisioned() {
		return
	}
	primary, err := s.primarySession(ctx, chief)
	if err != nil {
		s.logger.Printf("chief rollover: %s: read the primary before a delivery: %v", chief.Name, err)
		return
	}
	fill, found := s.chatContext(ctx, primary)
	if !rolloverPastHardLimit(s.ext.ChiefPrimaryRolloverTokens, fill.tokens, found) {
		return
	}
	s.rollPrimaryPastHardLimit(ctx, chief, primary, fill.tokens, true)
}

// rolloverGate is the rollover's IDLE check, run by startFreshPrimary once the
// chief's fresh-primary hold is taken: why the chief is not idle, "" when it
// is. It takes nothing: the switch that follows is the owner's Fresh
// primary's, exactly.
//
// pastHardLimit (rollPrimaryPastHardLimit) asks only for a GAP BETWEEN TURNS:
// the owner's recent typing, an open page and a queued delivery are skipped;
// the age, the chief running and no turn running still refuse.
func (s *Server) rolloverGate(ctx context.Context, chief agents.Agent, primary agents.ChatSession, pastHardLimit bool) string {
	now := s.now()
	if now.Sub(primary.CreatedAt) < ChiefRolloverMinAge {
		return rolloverTooNew
	}
	if !pastHardLimit && s.ownerTypedSince(ctx, primary, now.Add(-ChiefRolloverOwnerQuiet)) {
		return rolloverOwnerRecent
	}
	if !pastHardLimit && s.chiefReply.viewing(chief.ID, primary.ID, now) {
		return rolloverChatOpen
	}
	if !agentCanBeSent(s.liveStatus(ctx, chief)) || agents.KickoffOwed(chief) {
		// The handover could not run, and the new primary could not start.
		return rolloverChiefNotRunning
	}
	if !pastHardLimit && s.ownerDeliveriesQueued(ctx, chief.OwnerID) {
		return rolloverDeliveryQueued
	}
	// A turn of the chief's (any chat, a delivery's included) or one running
	// in the primary itself.
	if s.turns.busy(chief.ID) || s.sessionTurns.inFlight(primary.SessionKey) {
		return rolloverTurnRunning
	}
	return ""
}

// ownerDeliveriesQueued reports whether owner has plugin messages queued for
// the chief, or a retry of them running in this process: a delivery waiting
// for the chief. A read error counts as queued (fail toward not rolling; the
// next sweep reads again).
func (s *Server) ownerDeliveriesQueued(ctx context.Context, owner int64) bool {
	if _, retrying := s.pluginRetrying.Load(owner); retrying {
		return true
	}
	if s.ext.Plugins == nil {
		return false
	}
	msgs, err := s.ext.Plugins.QueuedForOwner(ctx, owner, 1)
	if err != nil {
		s.logger.Printf("chief rollover: owner %d: list queued messages: %v", owner, err)
		return true
	}
	return len(msgs) > 0
}

// ownerTypedSince reports whether a person typed a line into primary at or
// after since (agents.TypedTurnReader: chat_messages.typed_by, the one record
// of a typed line). A store without the reader, or a read error, counts as
// typed (fail toward not rolling; the next sweep reads again).
func (s *Server) ownerTypedSince(ctx context.Context, primary agents.ChatSession, since time.Time) bool {
	rd, ok := s.ext.Agents.(agents.TypedTurnReader)
	if !ok {
		return true
	}
	at, found, err := rd.LastTypedAt(ctx, primary.ID)
	if err != nil {
		s.logger.Printf("chief rollover: the last typed line of session %d: %v", primary.ID, err)
		return true
	}
	return found && !at.Before(since)
}

// FreshPrimaryReturnHandoverPrompt is FreshPrimaryHandoverPrompt for the
// primary moving BACK onto the model its owner chose (returnChiefPrimary):
// it ran on the chief's default meanwhile (an OpenRouter budget spent, the
// door off).
const FreshPrimaryReturnHandoverPrompt = "[muster] Your primary chat is moving back to the model your owner chose for it, " +
	"now that it can run there again; muster started a fresh primary chat on it, this conversation is now archived and " +
	"nothing more will be delivered to it. Write a short handover for your next primary chat — at most 200 words: what is " +
	"in flight, what you are waiting on, and anything you promised your owner. Plain text, no preamble."

// returnChiefPrimary moves chief's primary back onto its owner's primary
// model (chief_primary_model.go) when it is not on it and the choice can be
// served now (chosenPrimaryTarget: still a model this chief may have, and on
// OpenRouter one the spend door serves): typically the primary fallBackPrimary
// moved to Claude when the day's OpenRouter budget ran out, once the budget
// has reset. The same fresh primary as the rollover's, under the same gate
// (rolloverGate: idle, never a primary under ChiefRolloverMinAge — so never in
// a loop with the fall back), and logged. Not counted in
// muster_chief_primary_rollovers_total, which counts primaries over their
// context threshold. It reports whether the primary was switched.
func (s *Server) returnChiefPrimary(octx context.Context, chief agents.Agent, primary agents.ChatSession) bool {
	t, chosen, _ := s.chosenPrimaryTarget(octx, chief)
	if !chosen || (primary.Runtime == t.runtime && primary.Model == t.model) {
		return false
	}
	old, fresh, err := s.startFreshPrimary(octx, chief, primary.ID, FreshPrimaryReturnHandoverPrompt,
		func() string { return s.rolloverGate(octx, chief, primary, false) }, nil)
	if err != nil {
		var notIdle freshPrimaryNotIdle
		if !errors.As(err, &notIdle) && !errors.Is(err, agents.ErrFreshPrimaryBusy) && !errors.Is(err, agents.ErrPrimaryMoved) {
			s.logger.Printf("chief rollover: %s: move primary %d back onto its primary model %s %q: %v",
				chief.Name, primary.ID, t.runtime, t.model, err)
		}
		return false
	}
	s.logger.Printf("chief rollover: %s (chief %d): primary %d moved back onto its primary model %s %q in %d",
		chief.Name, chief.ID, old.ID, t.runtime, t.model, fresh.ID)
	return true
}
