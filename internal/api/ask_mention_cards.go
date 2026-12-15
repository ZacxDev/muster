package api

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE ASK CARDS A CHIEF'S REPLY CAN DRAW (ui/ask_mention_card.go): the
// viewer's OWN asks, by id, read under ctx's principal when a marker names
// one — [[ask:<id>]], or [[attention:ask-<id>]] by its Attention key.
//
// 🔴 OWN, NEVER VISIBLE. The ask is read under row-level security AND checked
// by askHasPage (the ask page's own rule): the viewer's own ask, never a
// team's they can see and never one a session put to the chief. Any other id
// — and a read that fails — is no card, drawn as the same plain words as an
// id that does not exist.
//
// 🔴 THE CARD IS EVERY CHAT'S (askCardOf, ask_cards.go): answered in place
// only where askAnswersInline says so; every other card opens the ask.

// askCardToolNote ends attention_list's description: how to name an ask to
// the owner. The system prompt says the same (agentspec chiefLiveReads).
const askCardToolNote = " To name one of these asks to your owner, write [[ask:<its ask_id>]] (or [[attention:<its key>]] for an ask's key): " +
	"muster draws it as a card with its question, who asked, how long ago and whether it is open, answered or expired, which they can answer there or tap to open."

// withChiefCards turns on every card a CHIEF's reply draws — session cards and
// ask cards — read under ctx's principal. THE ONE PLACE both chief surfaces
// (the stored chat, chatMentionIndex; the streamed reply, agents.go) take
// them from, so a reply draws the same cards while it streams and once stored.
func (s *Server) withChiefCards(ctx context.Context, mx *ui.MentionIndex) *ui.MentionIndex {
	return mx.WithSessionCards(func() map[string]ui.SessionCard { return s.sessionCards(ctx) }).
		WithAskCards(func(id int64) (ui.AskCard, bool) { return s.askMentionCard(ctx, id) })
}

// askMentionCard is ask id's card for ctx's principal, false when it is not
// one of theirs (see above): THE inline card (askCardOf).
func (s *Server) askMentionCard(ctx context.Context, id int64) (ui.AskCard, bool) {
	a, ok := s.readAskForCard(ctx, id)
	if !ok {
		return ui.AskCard{}, false
	}
	return s.askCardOf(ctx, a, askCardOwn)
}

// askMentionHead is THE title and source an ask card says — the one place
// they are derived, so a headline of the ask's own (and a sender line) can
// replace them here alone. The title is the question's first line (a step-up
// card's title, never its internal asker), capped; the source is who asked
// as the Attention view's head names them (attentionTitle, over the ask's item
// with its session's human name), with the computer they are on.
func (s *Server) askMentionHead(ctx context.Context, a attention.Ask) (title, source string) {
	// The cards of one draw share their askers (the chief, mostly): each
	// asker's words are read once for all of them (ask_card_facts.go).
	f := askCardFactsFor(ctx, a.ID)
	key := askerWordsKey(a)
	if f != nil && f.sources != nil {
		if src, ok := f.sources[key]; ok {
			return askHeadTitle(a), src
		}
	}
	defer func() {
		if f != nil && f.sources != nil {
			f.sources[key] = source
		}
	}()
	items := []attentionItem{s.askItemNow(ctx, a)}
	s.withNames(ctx, items)
	// The head's own two lines as one (attentionHeadLines): the name, then
	// its place ("on <computer>", mirror.PlaceWords) or its other label —
	// once, when the two are the same words.
	who, where, isTitle := attentionTitle(items[0])
	source = who
	switch {
	case isTitle || where == "" || where == who:
	case where == mirror.PlaceWords(attentionPlaceHost(items[0])):
		source += " " + where
	default:
		source += " · " + where
	}
	return askHeadTitle(a), source
}

// askerWordsKey is what an ask's "who asked" words depend on: its asker and
// its kind.
func askerWordsKey(a attention.Ask) string {
	return fmt.Sprintf("%d|%s|%s|%t|%s|%s", a.Asker.AgentID, a.Asker.MirrorHost, a.Asker.MirrorSession, a.Asker.System, a.Asker.Label, a.Kind)
}

// askHeadTitle is an ask card's title: the question's (a step-up card's
// title's) first line, capped.
func askHeadTitle(a attention.Ask) string {
	title := a.Question
	if a.StepUp != nil && strings.TrimSpace(a.StepUp.Title) != "" {
		title = a.StepUp.Title
	}
	title = strings.TrimSpace(title)
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = strings.TrimSpace(title[:i])
	}
	if utf8.RuneCountInString(title) > askCardTitleRunes {
		title = string([]rune(title)[:askCardTitleRunes-1]) + "…"
	}
	return title
}

// askMentionStatus is an ask's state as its card says it.
func askMentionStatus(st attention.Status) string {
	switch st {
	case attention.Open:
		return ui.AskCardOpen
	case attention.Answered, attention.AnsweredInSession:
		return ui.AskCardAnswered
	case attention.Expired:
		return ui.AskCardExpired
	}
	return ui.AskCardCancelled
}
