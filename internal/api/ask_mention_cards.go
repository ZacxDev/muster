package api

import (
	"context"
	"errors"
	"strconv"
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
// 🔴 ANSWERED IN PLACE ONLY WHEN PLAIN (askAnswersInline). Everything else is
// a card that OPENS the ask on the Attention view, where its own controls are.

// askCardToolNote ends attention_list's description: how to name an ask to
// the owner. The system prompt says the same (agentspec chiefLiveReads).
const askCardToolNote = " To name one of these asks to your owner, write [[ask:<its ask_id>]] (or [[attention:<its key>]] for an ask's key): " +
	"muster draws it as a card with its question, who asked, how long ago and whether it is open, answered or expired, which they tap to open it."

// askMentionTitleRunes bounds an ask card's title: the question's first line.
const askMentionTitleRunes = 160

// withChiefCards turns on every card a CHIEF's reply draws — session cards and
// ask cards — read under ctx's principal. THE ONE PLACE both chief surfaces
// (the stored chat, chatMentionIndex; the streamed reply, agents.go) take
// them from, so a reply draws the same cards while it streams and once stored.
func (s *Server) withChiefCards(ctx context.Context, mx *ui.MentionIndex) *ui.MentionIndex {
	return mx.WithSessionCards(func() map[string]ui.SessionCard { return s.sessionCards(ctx) }).
		WithAskCards(func(id int64) (ui.AskMentionCard, bool) { return s.askMentionCard(ctx, id) })
}

// askMentionCard is ask id's card for ctx's principal, false when it is not
// one of theirs (see above).
func (s *Server) askMentionCard(ctx context.Context, id int64) (ui.AskMentionCard, bool) {
	owner := requestOwner(ctx)
	if owner <= 0 || id <= 0 || s.ext.Attention == nil {
		return ui.AskMentionCard{}, false
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		if !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("ask cards: ask %d: %v", id, err)
		}
		return ui.AskMentionCard{}, false
	}
	if !askHasPage(a, owner) || a.ID != id {
		return ui.AskMentionCard{}, false
	}
	title, source := s.askMentionHead(ctx, a)
	c := ui.AskMentionCard{ID: a.ID, Title: title, Source: source, Asked: a.CreatedAt, Now: s.now(),
		Status: askMentionStatus(a.Status), Href: attentionOpenURL(attentionAskKey(a.ID))}
	if askAnswersInline(a, owner) {
		c.Options = append([]string(nil), a.Options...)
		c.AnswerPath = askAnswerPath(strconv.FormatInt(a.ID, 10))
	}
	return c, true
}

// askMentionHead is THE title and source an ask card says — the one place
// they are derived, so a headline of the ask's own (and a sender line) can
// replace them here alone. The title is the question's first line (a step-up
// card's title, never its internal asker), capped; the source is who asked
// as the Attention view's head names them (attentionTitle, over the ask's item
// with its session's human name), with the computer they are on.
func (s *Server) askMentionHead(ctx context.Context, a attention.Ask) (title, source string) {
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
	title = a.Question
	if a.StepUp != nil && strings.TrimSpace(a.StepUp.Title) != "" {
		title = a.StepUp.Title
	}
	title = strings.TrimSpace(title)
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = strings.TrimSpace(title[:i])
	}
	if utf8.RuneCountInString(title) > askMentionTitleRunes {
		title = string([]rune(title)[:askMentionTitleRunes-1]) + "…"
	}
	return title, source
}

// askMentionStatus is an ask's state as its card says it.
func askMentionStatus(st attention.Status) string {
	switch st {
	case attention.Open:
		return ui.AskMentionOpen
	case attention.Answered, attention.AnsweredInSession:
		return ui.AskMentionAnswered
	case attention.Expired:
		return ui.AskMentionExpired
	}
	return ui.AskMentionCancelled
}

// askAnswersInline is THE rule for whether an ask card draws its options as
// buttons that answer it in place: a PLAIN open ask of the viewer's own — an
// agent's or a session's question with one-pick options. Never a notice, a
// multi-select ask, a step-up card (a content-set approval is one), anything
// muster raised itself (a task's ask, an officer's card, a nudge), an owner
// card (a chief's proposal, a dispatch approval, a rule card — the ones whose
// answer starts something or needs a fresh sign-in), a task's ask (its Release
// option), a team's ask or one put to the chief. Those open the ask only.
//
// The buttons post to the Attention view's own answer route, whose handler
// checks every one of these again; this rule only decides what is DRAWN.
func askAnswersInline(a attention.Ask, viewer int64) bool {
	return viewer > 0 && a.Owner == viewer && a.Status == attention.Open && a.Kind == attention.KindAsk &&
		len(a.Options) > 0 && !a.Multi && a.StepUp == nil && !a.Asker.System && !a.OwnerCard && !a.ToChief && a.TaskID == 0
}

// askAnswerPath is THE answer route of ask id (POST): the Asks page's card,
// the ask page, a session page's asks block and an ask card all post here.
func askAnswerPath(id string) string { return attentionPath + "/asks/" + id + "/answer" }
