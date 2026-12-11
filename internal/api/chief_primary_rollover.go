package api

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/chiefusage"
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
// prompt. Over the threshold is either:
//
//   - its latest recorded context fill is above it (chatContext: the one
//     reading the chat's context chip shows), or
//   - its NEWEST turn failed on the model's context window
//     (chiefusage.Turn.ContextOverflow): an overflowed chat reports no usage
//     on its failing turns, so the fill alone could not say it is full.
//
// 🔴 ONLY WHEN IDLE (rolloverGate): never while a turn runs on the chief, a
// delivery is queued for its owner or in flight, or another fresh primary is
// being made; the sweep skips it and tries again next tick. The chief's
// delivery claim is HELD ACROSS THE SWITCH, so a delivery that arrives during
// it loses its claim and stays queued, and is delivered to the NEW primary
// when it is retried (every delivery picks the primary under the claim).
// ---------------------------------------------------------------------------

// ChiefPrimaryRolloverInterval is how often the rollover sweep runs.
const ChiefPrimaryRolloverInterval = 10 * time.Minute

// DefaultChiefPrimaryRolloverTokens is the server's default threshold
// (MUSTER_CHIEF_PRIMARY_ROLLOVER_TOKENS unset).
const DefaultChiefPrimaryRolloverTokens int64 = 150_000

// chiefRolloverClaimPrefix names the rollover on a chief's delivery claim.
const chiefRolloverClaimPrefix = "chief-rollover/"

// chiefRolloverClaimTTL bounds the claim the rollover holds across the switch
// (a crash backstop: it is released as soon as the switch has committed).
const chiefRolloverClaimTTL = time.Minute

// Why a primary over its threshold was not rolled this tick (rolloverGate).
const (
	rolloverTurnRunning      = "turn_running"
	rolloverDeliveryQueued   = "delivery_queued"
	rolloverDeliveryInFlight = "delivery_in_flight"
	rolloverChiefNotRunning  = "chief_not_running"
)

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

// rolloverDue is THE threshold rule: whether a primary whose latest context
// fill is tokens (found false: none recorded) and whose newest turn did
// (overflowed) or did not fail on the context window is over threshold, and
// the size that says so (the fill; -1 for an overflow with no fill above the
// threshold). threshold <= 0: never.
func rolloverDue(threshold, tokens int64, found, overflowed bool) (due bool, size int64) {
	if threshold <= 0 {
		return false, 0
	}
	if found && tokens > threshold {
		return true, tokens
	}
	if overflowed {
		return true, -1
	}
	return false, 0
}

// primaryOverflowed is whether session sess's newest recorded turn failed on
// the model's context window; false with no reader or on a read error (logged).
func (s *Server) primaryOverflowed(ctx context.Context, sess agents.ChatSession) bool {
	rd, ok := s.ext.ChiefUsage.(chiefusage.OverflowReader)
	if !ok {
		return false
	}
	over, err := rd.LatestOverflowed(ctx, sess.ID)
	if err != nil {
		s.logger.Printf("chief rollover: overflow of session %d: %v", sess.ID, err)
		return false
	}
	return over
}

// rollChiefPrimary rolls octx's owner's chief's primary when it is over the
// threshold and the chief is idle, reporting whether it did. Every decision on
// a primary over its threshold is logged and counted
// (metrics.ChiefPrimaryRollovers); one under it is neither.
func (s *Server) rollChiefPrimary(octx context.Context, chief agents.Agent) bool {
	primary, err := s.primarySession(octx, chief)
	if err != nil {
		s.logger.Printf("chief rollover: %s: read the primary: %v", chief.Name, err)
		return false
	}
	fill, found := s.chatContext(octx, primary)
	overflowed := s.primaryOverflowed(octx, primary)
	due, size := rolloverDue(s.ext.ChiefPrimaryRolloverTokens, fill.tokens, found, overflowed)
	if !due {
		return false
	}
	trigger := "context " + strconv.FormatInt(size, 10) + " tokens"
	if size < 0 {
		trigger = "its newest turn failed on the model's context window"
		if found {
			trigger += ", last recorded context " + strconv.FormatInt(fill.tokens, 10) + " tokens"
		}
	}
	old, fresh, err := s.startFreshPrimary(octx, chief, FreshPrimaryRolloverHandoverPrompt,
		func() (func(), string) { return s.rolloverGate(octx, chief, primary) },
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
	case errors.Is(err, agents.ErrFreshPrimaryBusy):
		s.logger.Printf("chief rollover: %s: primary %d is over the threshold (%s) but a fresh primary is already being made",
			chief.Name, primary.ID, trigger)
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
// chief's fresh-primary hold is taken: why non-empty when chief is not idle,
// else the release of the delivery claim it took, which startFreshPrimary
// calls right after the switch.
//
// 🔴 THE DELIVERY CLAIM IS TAKEN FIRST AND HELD ACROSS THE SWITCH
// (ClaimKickoffForDelivery: the claim every delivery into the chief's chat
// takes — a plugin message, an answer, a session's question, a route's
// hand-back — and which also loses while the owner's own typed turn is in
// flight). Each of those picks the primary UNDER its claim, so one arriving
// during the switch loses the claim, stays queued, and is retried into the new
// primary: none lands in the chat being archived. The other checks run under
// the claim, so nothing they saw idle can start before the switch.
func (s *Server) rolloverGate(ctx context.Context, chief agents.Agent, primary agents.ChatSession) (func(), string) {
	if !agentCanBeSent(s.liveStatus(ctx, chief)) || agents.KickoffOwed(chief) {
		// The handover could not run, and the new primary could not start.
		return nil, rolloverChiefNotRunning
	}
	if s.ownerDeliveriesQueued(ctx, chief.OwnerID) {
		return nil, rolloverDeliveryQueued
	}
	by := chiefRolloverClaimPrefix + strconv.FormatInt(chief.ID, 10)
	won, err := s.ext.Agents.ClaimKickoffForDelivery(ctx, chief.ID, by, chiefRolloverClaimTTL)
	if err != nil || !won {
		return nil, rolloverDeliveryInFlight
	}
	release := func() {
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if err := s.ext.Agents.ReleaseKickoffClaim(rctx, chief.ID, by); err != nil {
			s.logger.Printf("chief rollover: %s: release the delivery claim: %v", chief.Name, err)
		}
	}
	// A turn of the chief's (any chat: the owner's typed turn takes no claim)
	// or one running in the primary itself.
	if s.turns.busy(chief.ID) || s.sessionTurns.inFlight(primary.SessionKey) {
		release()
		return nil, rolloverTurnRunning
	}
	return release, ""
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
