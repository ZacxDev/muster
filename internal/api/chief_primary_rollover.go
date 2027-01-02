package api

import (
	"context"
	"errors"
	"sort"
	"strconv"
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
	trigger := "context " + strconv.FormatInt(fill.tokens, 10) + " tokens"
	old, fresh, err := s.startFreshPrimary(octx, chief, primary.ID, FreshPrimaryRolloverHandoverPrompt,
		func() string { return s.rolloverGate(octx, chief, primary) },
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

// rolloverGate is the rollover's IDLE check, run by startFreshPrimary once the
// chief's fresh-primary hold is taken: why the chief is not idle, "" when it
// is. It takes nothing: the switch that follows is the owner's Fresh
// primary's, exactly.
func (s *Server) rolloverGate(ctx context.Context, chief agents.Agent, primary agents.ChatSession) string {
	now := s.now()
	if now.Sub(primary.CreatedAt) < ChiefRolloverMinAge {
		return rolloverTooNew
	}
	if s.ownerTypedSince(ctx, primary, now.Add(-ChiefRolloverOwnerQuiet)) {
		return rolloverOwnerRecent
	}
	if s.chiefReply.viewing(chief.ID, primary.ID, now) {
		return rolloverChatOpen
	}
	if !agentCanBeSent(s.liveStatus(ctx, chief)) || agents.KickoffOwed(chief) {
		// The handover could not run, and the new primary could not start.
		return rolloverChiefNotRunning
	}
	if s.ownerDeliveriesQueued(ctx, chief.OwnerID) {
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
		func() string { return s.rolloverGate(octx, chief, primary) }, nil)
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
