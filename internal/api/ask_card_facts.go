package api

import (
	"context"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/pages"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ---------------------------------------------------------------------------
// WHAT A CHAT'S ASK CARDS NEED, READ ONCE FOR ALL OF THEM. Composing one card
// (askCardOf) asks, per ask: the ask itself, its proposal (isProposalCard,
// proposalKickoffBody, teamCardStepUpWhy), its routing rule (isRuleCard), its
// page link (pageAskOpen, twice) and its dispatch hold (startsSomething,
// approvalCardHold, teamCardHold) — ten reads a card, and the chief's chat
// redraws on every reply. withAskCardFacts reads each of those as ONE
// set-based read over the asks a draw shows, and every reader above answers
// from it for an ask it covers (askCardFactsFor) — a read it does not cover,
// or a store with no set read, is the reader's own single read, as before.
//
// The proposal, rule and hold reads are their owner's: each is read as the
// card's owner (attentionPrincipal, as teamCardHold always read a team's), so
// a team's card reads as the team's on every surface.
// ---------------------------------------------------------------------------

// Set reads the stores may offer (each optional: a store without it is read
// card by card).
type (
	askBatchReader interface {
		AsksByIDs(ctx context.Context, ids []int64) ([]attention.Ask, error)
	}
	proposalBatchReader interface {
		ProposalsByAsks(ctx context.Context, askIDs []int64) (map[int64]plugins.Proposal, error)
	}
	ruleBatchReader interface {
		RulesByAsks(ctx context.Context, askIDs []int64) (map[int64]plugins.Rule, error)
	}
	linkBatchReader interface {
		LinksByAsks(ctx context.Context, askIDs []int64) (map[int64]pages.Link, error)
	}
	holdBatchReader interface {
		CardHoldsByAsks(ctx context.Context, askIDs []int64) (map[int64]plugins.DispatchHold, error)
	}
)

type askCardFactsKey struct{}

// askCardFacts is what withAskCardFacts read; a nil map is a fact it did not
// read (its readers read it themselves).
type askCardFacts struct {
	ids       map[int64]bool
	asks      map[int64]attention.Ask
	proposals map[int64]plugins.Proposal
	rules     map[int64]plugins.Rule
	links     map[int64]pages.Link
	holds     map[int64]plugins.DispatchHold
	// sources is each asker's "who asked" words (askMentionHead), filled as
	// the cards are drawn: the cards of a chat share their askers.
	sources map[string]string
}

// askCardFactsFor is ctx's facts when they cover ask id, nil otherwise.
func askCardFactsFor(ctx context.Context, id int64) *askCardFacts {
	f, _ := ctx.Value(askCardFactsKey{}).(*askCardFacts)
	if f == nil || !f.ids[id] {
		return nil
	}
	return f
}

// readAsksForCards is the asks of ids ctx's principal can read, by id: one
// set read where the store offers it, else one read each.
func (s *Server) readAsksForCards(ctx context.Context, ids []int64) map[int64]attention.Ask {
	out := map[int64]attention.Ask{}
	if s.ext.Attention == nil || len(ids) == 0 {
		return out
	}
	if b, ok := s.ext.Attention.(askBatchReader); ok {
		list, err := b.AsksByIDs(ctx, ids)
		if err != nil {
			s.logger.Printf("ask cards: read asks %v: %v", ids, err)
			return out
		}
		for _, a := range list {
			out[a.ID] = a
		}
		return out
	}
	for _, id := range ids {
		if a, ok := s.readAskForCard(ctx, id); ok {
			out[id] = a
		}
	}
	return out
}

// withAskCardFacts is ctx with the facts of asks (the cards a draw shows),
// each read once for all of them. A set read that fails leaves that fact
// unread (logged): its readers read it themselves, card by card.
func (s *Server) withAskCardFacts(ctx context.Context, asks []attention.Ask) context.Context {
	if len(asks) == 0 {
		return ctx
	}
	f := &askCardFacts{ids: map[int64]bool{}, asks: map[int64]attention.Ask{}, sources: map[string]string{}}
	byOwner := map[int64][]int64{}
	var ids []int64
	for _, a := range asks {
		if a.ID <= 0 || f.ids[a.ID] {
			continue
		}
		f.ids[a.ID], f.asks[a.ID] = true, a
		ids = append(ids, a.ID)
		byOwner[a.Owner] = append(byOwner[a.Owner], a.ID)
	}
	if b, ok := s.ext.Pages.(linkBatchReader); ok && s.pagesOn() {
		if m, err := b.LinksByAsks(ctx, ids); err == nil {
			f.links = m
		} else {
			s.logger.Printf("ask cards: read the page links of %v: %v", ids, err)
		}
	}
	var props proposalBatchReader
	if st := s.proposals(); st != nil {
		props, _ = st.(proposalBatchReader)
	}
	rules, _ := s.rules().(ruleBatchReader)
	holds, _ := s.hostDispatches().(holdBatchReader)
	if props != nil {
		f.proposals = map[int64]plugins.Proposal{}
	}
	if rules != nil {
		f.rules = map[int64]plugins.Rule{}
	}
	if holds != nil {
		f.holds = map[int64]plugins.DispatchHold{}
	}
	for owner, list := range byOwner {
		octx := ctx
		if owner != requestOwner(ctx) {
			octx = s.attentionPrincipal(ctx, owner)
		}
		if props != nil && f.proposals != nil {
			m, err := props.ProposalsByAsks(octx, list)
			if err != nil {
				s.logger.Printf("ask cards: read the proposals of %v: %v", list, err)
				f.proposals = nil
			}
			for k, v := range m {
				if f.proposals != nil {
					f.proposals[k] = v
				}
			}
		}
		if rules != nil && f.rules != nil {
			m, err := rules.RulesByAsks(octx, list)
			if err != nil {
				s.logger.Printf("ask cards: read the rules of %v: %v", list, err)
				f.rules = nil
			}
			for k, v := range m {
				if f.rules != nil {
					f.rules[k] = v
				}
			}
		}
		if holds != nil && f.holds != nil {
			m, err := holds.CardHoldsByAsks(octx, list)
			if err != nil {
				s.logger.Printf("ask cards: read the holds of %v: %v", list, err)
				f.holds = nil
			}
			for k, v := range m {
				if f.holds != nil {
					f.holds[k] = v
				}
			}
		}
	}
	return context.WithValue(ctx, askCardFactsKey{}, f)
}

// cachedProposal is ask id's proposal from ctx's facts: found, and cached
// (false: read it yourself).
func cachedProposal(ctx context.Context, id int64) (x plugins.Proposal, found, cached bool) {
	f := askCardFactsFor(ctx, id)
	if f == nil || f.proposals == nil {
		return plugins.Proposal{}, false, false
	}
	x, found = f.proposals[id]
	return x, found, true
}

// cachedRule is cachedProposal for a routing rule's card.
func cachedRule(ctx context.Context, id int64) (found, cached bool) {
	f := askCardFactsFor(ctx, id)
	if f == nil || f.rules == nil {
		return false, false
	}
	_, found = f.rules[id]
	return found, true
}

// cachedLink is cachedProposal for a page link's card.
func cachedLink(ctx context.Context, id int64) (l pages.Link, found, cached bool) {
	f := askCardFactsFor(ctx, id)
	if f == nil || f.links == nil {
		return pages.Link{}, false, false
	}
	l, found = f.links[id]
	return l, found, true
}

// cachedHold is cachedProposal for a dispatch hold's card.
func cachedHold(ctx context.Context, id int64) (h plugins.DispatchHold, found, cached bool) {
	f := askCardFactsFor(ctx, id)
	if f == nil || f.holds == nil {
		return plugins.DispatchHold{}, false, false
	}
	h, found = f.holds[id]
	return h, found, true
}

// cachedAsk is ask id from ctx's facts.
func cachedAsk(ctx context.Context, id int64) (attention.Ask, bool) {
	f := askCardFactsFor(ctx, id)
	if f == nil {
		return attention.Ask{}, false
	}
	a, ok := f.asks[id]
	return a, ok
}
