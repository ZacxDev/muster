package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// AN ASK IN THE CHAT THAT RAISED IT (ui/ask_card.go; docs/attention.md "Asks
// in the chat"). Every ask a session raises is in the Asks queue; it is ALSO
// drawn in that session's own chat, where it was asked, answerable there:
//
//   - a dispatched agent's and the chief's chat: under the attention_ask call
//     that raised it (askCardsForChat, through withChatLogLive — the one
//     composer of #chat-log, so the page, the chief panel and the refetch
//     agree);
//   - a mirrored session's Rendered view: under its attention_ask call
//     (mirrorAskCards, set on the view's socket);
//   - an officer's Chat tab (officer_chat_asks.go) and the chief's reply
//     naming an ask (ask_mention_cards.go): the same card.
//
// 🔴 ONE CARD, ONE RULE, ONE ANSWER PATH. askCardOf composes every card;
// askAnswersInline (and, for the chief's own question card,
// ownerCardAnswersInline) decides which of them carry answer controls; and
// those controls post to askAnswerPath — the ask page's and the Asks queue's
// own handler (handleAttentionAnswerForm → answerAsk), whose session,
// same-origin, ownership, step-up and once-only checks stand for an inline
// answer exactly as for theirs. The one exception: the chief's question card
// in the chat it was asked in (ui.AskCard.InChat) is answered as the owner's
// next message naming it, the door its own question card answers by
// (askerAddressedCard → chiefCardAnswered). Nothing here records an answer.
//
// 🔴 THE CALL'S RESULT NAMES THE ASK; THE ASK DECIDES THE CARD. The id is read
// from the result muster wrote for the call ({"id": N}), and it is a KEY only:
// the card is drawn only for an ask THAT ASKER raised (the chat's agent, the
// window's session), read under the viewer's principal and owned by the
// viewer (askHasPage). A result naming another session's ask, another owner's
// or none draws the call's plain row alone.
// ---------------------------------------------------------------------------

// askCardTitleRunes bounds an ask card's title (the question's first line),
// and askCardBodyRunes the rest of the question it draws under it.
const (
	askCardTitleRunes = 160
	askCardBodyRunes  = 1200
)

// askCardWho is whose rule decides whether a viewer sees a card.
type askCardWho int

const (
	// askCardOwn: the viewer's OWN ask only (askHasPage) — a session's chat,
	// the chief's reply naming one.
	askCardOwn askCardWho = iota
	// askCardOfficer: an officer's ask its caller already scoped to the
	// officer chat's owner (officerChatTrail); a team viewer reads it without
	// answer controls (teamWatcherOf).
	askCardOfficer
)

// askCardOf is ask a's card for ctx's principal; ok false when the viewer
// does not see it (see who). THE ONE COMPOSER of an inline card.
func (s *Server) askCardOf(ctx context.Context, a attention.Ask, who askCardWho) (ui.AskCard, bool) {
	viewer := requestOwner(ctx)
	if a.ID <= 0 || viewer <= 0 || a.ToChief {
		return ui.AskCard{}, false
	}
	if who == askCardOwn && !askHasPage(a, viewer) {
		return ui.AskCard{}, false
	}
	title, source := s.askMentionHead(ctx, a)
	c := ui.AskCard{ID: a.ID, Title: title, Body: askCardBody(a), Source: source, Asked: a.CreatedAt, Now: s.now(),
		Status: askMentionStatus(a.Status), Href: attentionOpenURL(attentionAskKey(a.ID))}
	if c.Status == ui.AskCardAnswered {
		c.Answer, c.AnsweredBy, c.AnsweredAt = a.Answer, s.askAnswererWords(ctx, a), a.ResolvedAt
	}
	// 🔴 A SESSION LINK'S HOLDER WATCHES: no control, no link (they have no
	// Attention view), no names of the owner's computers, never re-read.
	if p, _ := authz.From(ctx); p.Via == authz.ViaSessionLink {
		c.Href, c.Source, c.Static, c.AnsweredBy = "", "", true, ""
		return c, true
	}
	if a.Status != attention.Open || a.Kind != attention.KindAsk {
		return c, true
	}
	switch {
	case a.StepUp != nil || (a.OwnerCard && s.cardStepUpWhy(ctx, a) != ""):
		// Answered only after a fresh sign-in: its own page, where that runs.
		if askHasPage(a, viewer) {
			c.StepUpHref = askPagePath(a.ID)
		}
	case len(a.Attachments) > 0:
		// Files attached: the card cannot show them, so it is not answered
		// without them — Open (the ask's page shows them).
	case who == askCardOwn && askAnswersInline(a, viewer),
		who == askCardOfficer && askKindAnswersInline(a, true) && !teamWatcherOf(ctx, a.Owner):
		c.AnswerPath = askAnswerPath(strconv.FormatInt(a.ID, 10))
		c.Options, c.Multi = append([]string(nil), a.Options...), a.Multi
	case who == askCardOwn && s.ownerCardAnswersInline(ctx, a, viewer):
		// The chief's own question (ask_owner): answered on its card like any
		// plain ask — in the chat it was asked in, as the owner's next message
		// naming it (InChat), what the ask_owner card's own buttons send.
		c.AnswerPath = askAnswerPath(strconv.FormatInt(a.ID, 10))
		c.Options, c.Multi = append([]string(nil), a.Options...), a.Multi
		c.InChat = askedInThisChat(ctx, a)
	}
	return c, true
}

// ownerCardAnswersInline is THE rule for which of the chief's OWNER CARDS an
// inline card answers in place: the viewer's own (askHasPage) open question
// the chief put to them with ask_owner — no step-up, no files (askCardOf's
// earlier cases), proposing nothing. A card whose answer STARTS something
// muster must show whole first is opened on its own page, as before: a route
// ask_owner proposes (Proposes: its session and text), a chief proposal or a
// routing rule's card (isProposalCard) and a page share's card (pageAskOpen,
// "Open the page"). The answer route checks every one of these again.
//
// 🔴 AN OPERATOR REPORT: the chief's ask_owner card, named in its reply with
// [[ask:<id>]], was drawn with Open only (askKindAnswersInline leaves every
// owner card out), so the owner answered it on the ask page instead of in the
// chat where it was asked.
func (s *Server) ownerCardAnswersInline(ctx context.Context, a attention.Ask, viewer int64) bool {
	if !a.OwnerCard || a.Status != attention.Open || a.Kind != attention.KindAsk || a.StepUp != nil || a.Proposes != nil ||
		a.ToChief || a.TaskID != 0 || a.Asker.AgentID <= 0 || len(a.Attachments) > 0 || !askHasPage(a, viewer) {
		return false
	}
	return !s.isProposalCard(ctx, a) && s.pageAskOpen(ctx, a.ID) == ""
}

// askCardChatKey carries the chat a card is drawn in (withAskCardChat).
type askCardChatKey struct{}

// askCardChat is a chat a card is drawn in: its agent and session key.
type askCardChat struct {
	agentID    int64
	sessionKey string
}

// withAskCardChat is ctx drawing session's chat: an owner card asked IN it is
// answered there as the owner's next message (askedInThisChat). Set by the two
// renderers of a chief's chat (withChatLogLive, the streamed reply).
func withAskCardChat(ctx context.Context, session agents.ChatSession) context.Context {
	if session.AgentID <= 0 || session.SessionKey == "" {
		return ctx
	}
	return context.WithValue(ctx, askCardChatKey{}, askCardChat{agentID: session.AgentID, sessionKey: session.SessionKey})
}

// askedInThisChat reports whether owner card a was asked in the chat ctx
// draws (withAskCardChat): its chief's, in that very session. Anywhere else —
// another of the chief's chats, a page drawing no chat — its card answers
// through the answer route, and muster's note of the answer reaches the chief
// in the session it asked in (attention_delivery.go).
func askedInThisChat(ctx context.Context, a attention.Ask) bool {
	ch, ok := ctx.Value(askCardChatKey{}).(askCardChat)
	return ok && a.OwnerCard && a.AskedSession != "" && a.AskedSession == ch.sessionKey && a.Asker.AgentID == ch.agentID
}

// askCardBody is the question past its first line (the card's title), capped.
func askCardBody(a attention.Ask) string {
	if a.StepUp != nil && strings.TrimSpace(a.StepUp.Title) != "" {
		return "" // the title is the step-up card's own; its page has the rest
	}
	q := strings.TrimSpace(a.Question)
	i := strings.IndexByte(q, '\n')
	if i < 0 {
		return ""
	}
	body := strings.TrimSpace(q[i+1:])
	if utf8.RuneCountInString(body) > askCardBodyRunes {
		body = string([]rune(body)[:askCardBodyRunes-1]) + "…"
	}
	return body
}

// askAnswererWords is who answered a, as the viewer reads it: You (an answer
// of their own, or one recorded before the answerer was), another member by
// their display name (never an email: chatTyperName); "from a phone" when it
// came from the paired phone.
func (s *Server) askAnswererWords(ctx context.Context, a attention.Ask) string {
	who := "You"
	if a.AnsweredByUser > 0 && a.AnsweredByUser != requestOwner(ctx) {
		who = s.chatTyperName(ctx, a.AnsweredByUser)
	}
	if a.AnsweredVia.Via == attention.ViaDevice {
		who += ", from a phone,"
	}
	return who
}

// askKindAnswersInline is THE rule for which KINDS of ask are answered in
// place, away from the ask's own page: an open question (KindAsk) that is NOT
// a step-up card, an owner card (a chief's proposal, a dispatch approval, a
// rule card: their answer starts something; the chief's own question card has
// a rule of its own, ownerCardAnswersInline), a task's ask (its Release
// option) or one put to the chief. system: muster's own asks may be answered
// too (an officer's question, verified by its caller); otherwise only a
// session's or an agent's.
//
// What a SURFACE can draw narrows it further, each in one place: an inline
// card draws every option, several to tick and a text box, but not an ask's
// files (askCardOf); a notification's buttons are one tapped option alone
// (askAnswersByTap). The answer route checks every one of these again; these
// rules only decide what is DRAWN.
func askKindAnswersInline(a attention.Ask, system bool) bool {
	return a.Status == attention.Open && a.Kind == attention.KindAsk && a.StepUp == nil && !a.OwnerCard &&
		!a.ToChief && a.TaskID == 0 && (system || !a.Asker.System)
}

// askAnswersInline is whether the viewer may answer ask a away from its own
// page: their own ask (askHasPage) of a kind answered in place
// (askKindAnswersInline, no system asks).
func askAnswersInline(a attention.Ask, viewer int64) bool {
	return askHasPage(a, viewer) && askKindAnswersInline(a, false)
}

// askAnswersByTap is askAnswersInline for a surface that answers with ONE
// tapped option and nothing else (a notification's buttons, push_kinds.go):
// an ask with options, one to pick.
func askAnswersByTap(a attention.Ask, viewer int64) bool {
	return askAnswersInline(a, viewer) && len(a.Options) > 0 && !a.Multi
}

// askAnswerPath is THE answer route of ask id (POST): the Asks page's card,
// the ask page and every inline ask card post here.
func askAnswerPath(id string) string { return attentionPath + "/asks/" + id + "/answer" }

// askCardsForChat is each attention_ask call's card in lines — agent agentID's
// chat — by the call's tool id; nil when there is none. The ask is the one the
// call's result names; a result that names none is matched to the agent's own
// ask filed between the call and its result (askAtCall). Only an ask agentID
// raised is drawn.
//
// ⚠ THE EMPTY RESULT IS A REAL WRITER'S, NOT A GUESS: an opencode-runtime
// agent's turn is settled by ccd's ocTurnOutcome, which records every tool call
// with NO output (cmd/ccd/opencode.go, podagent.NewNativeToolItem(…, "") — the
// opencode message's tool state carries none: opencodehost.ToolState), so its
// stored attention_ask result is "" (an opencode chief session's rows, as
// ui/chief_opencode_ask_test.go records them). Writing the result there instead
// would let this fallback go — for rows written after that change only.
func (s *Server) askCardsForChat(ctx context.Context, agentID int64, lines []ui.ChatLine) map[string]ui.AskCard {
	if s.ext.Attention == nil || agentID <= 0 {
		return nil
	}
	calls := map[string]time.Time{}
	var results []ui.ChatLine
	for _, l := range lines {
		if !ui.MusterToolIs(l.ToolName, ui.AttentionAskTool) || l.ToolID == "" {
			continue
		}
		switch l.Kind {
		case "tool_call":
			calls[l.ToolID] = l.At
		case "tool_result":
			results = append(results, l)
		}
	}
	// The newest askCardsPerChat calls draw cards (each costs reads); an
	// older one is its plain row.
	if len(results) > askCardsPerChat {
		results = results[len(results)-askCardsPerChat:]
	}
	var out map[string]ui.AskCard
	var unnamed []ui.ChatLine
	for _, l := range results {
		id, ok := ui.ReadAskToolResult(l.Content)
		if !ok {
			if l.ToolOK && strings.TrimSpace(l.Content) == "" {
				unnamed = append(unnamed, l)
			}
			continue
		}
		if c, ok := s.chatAskCard(ctx, agentID, id); ok {
			if out == nil {
				out = map[string]ui.AskCard{}
			}
			out[l.ToolID] = c
		}
	}
	if len(unnamed) == 0 {
		return out
	}
	asks := s.sessionAsks(ctx, attention.SessionAsksQuery{AgentID: agentID})
	used := map[int64]bool{}
	for _, c := range out {
		used[c.ID] = true
	}
	for _, l := range unnamed {
		at, ok := calls[l.ToolID]
		if !ok {
			at = l.At
		}
		a, ok := askAtCall(asks, used, at, l.At)
		if !ok {
			continue
		}
		used[a.ID] = true
		if c, ok := s.askCardOf(ctx, a, askCardOwn); ok && a.Asker.AgentID == agentID {
			if out == nil {
				out = map[string]ui.AskCard{}
			}
			out[l.ToolID] = c
		}
	}
	return out
}

// askCardsPerChat bounds the attention_ask calls one drawn chat reads asks for.
const askCardsPerChat = ui.AskCardsMax

// askCallSlack is how far outside its call and result an ask's filing may be
// read as that call's: the two rows' clocks are the store's, the ask's too,
// but a row is written after the call returns.
const askCallSlack = 2 * time.Second

// askAtCall is the ask of asks (one agent's) filed while a call ran — from
// called to answered, askCallSlack either side — that no other call took; the
// one nearest the call when several were. ok false for none.
func askAtCall(asks []attention.Ask, used map[int64]bool, called, answered time.Time) (attention.Ask, bool) {
	if called.IsZero() || answered.IsZero() {
		return attention.Ask{}, false
	}
	if answered.Before(called) {
		called, answered = answered, called
	}
	var best attention.Ask
	var bestGap time.Duration = -1
	for _, a := range asks {
		if used[a.ID] || a.CreatedAt.Before(called.Add(-askCallSlack)) || a.CreatedAt.After(answered.Add(askCallSlack)) {
			continue
		}
		gap := a.CreatedAt.Sub(called)
		if gap < 0 {
			gap = -gap
		}
		if bestGap < 0 || gap < bestGap {
			best, bestGap = a, gap
		}
	}
	return best, bestGap >= 0
}

// chatAskCard is ask id's card in agent agentID's chat: drawn only when that
// agent raised it.
func (s *Server) chatAskCard(ctx context.Context, agentID, id int64) (ui.AskCard, bool) {
	a, ok := s.readAskForCard(ctx, id)
	if !ok || a.Asker.AgentID != agentID || a.Asker.AgentID <= 0 {
		return ui.AskCard{}, false
	}
	return s.askCardOf(ctx, a, askCardOwn)
}

// readAskForCard reads ask id as ctx's principal; false for one that does not
// exist, is not readable, or failed to read (logged).
func (s *Server) readAskForCard(ctx context.Context, id int64) (attention.Ask, bool) {
	if s.ext.Attention == nil || id <= 0 {
		return attention.Ask{}, false
	}
	a, err := s.ext.Attention.Get(ctx, id)
	if err != nil {
		if !errors.Is(err, attention.ErrNotFound) {
			s.logger.Printf("ask cards: ask %d: %v", id, err)
		}
		return attention.Ask{}, false
	}
	return a, a.ID == id
}

// mirrorAskCards is a mirrored window's ask cards (ui.MirrorTranscript.AskCard):
// ask id's card when the window's session — on host() (the window's host as
// the hub names it), by any of the caller keys keys() names it by now —
// raised it. None on a team host's window (windowAsksQuery names no keys).
func (s *Server) mirrorAskCards(ctx context.Context, host func() string, keys func() []string) func(id int64) (ui.AskCard, bool) {
	return func(id int64) (ui.AskCard, bool) {
		a, ok := s.readAskForCard(ctx, id)
		if !ok || a.Asker.MirrorSession == "" || a.Asker.MirrorHost == "" || a.Asker.MirrorHost != host() {
			return ui.AskCard{}, false
		}
		mine := false
		for _, k := range keys() {
			if k == a.Asker.MirrorSession {
				mine = true
				break
			}
		}
		if !mine {
			return ui.AskCard{}, false
		}
		return s.askCardOf(ctx, a, askCardOwn)
	}
}

// handleAskCards serves GET /ui/ask-cards?id=<id>&id=…: each named ask's card
// row as ctx's principal may see it now (askCardOwn), the live read of the
// inline cards on a page (ui askCardJS). An ask the viewer does not see is
// left out, so an id says nothing about another owner's ask.
func (s *Server) handleAskCards(w http.ResponseWriter, r *http.Request) {
	var b strings.Builder
	seen := map[int64]bool{}
	for _, v := range r.URL.Query()["id"] {
		if len(seen) >= ui.AskCardsMax {
			break
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		a, ok := s.readAskForCard(r.Context(), id)
		if !ok {
			continue
		}
		if c, ok := s.askCardOf(r.Context(), a, askCardOwn); ok {
			b.WriteString(ui.AskCardRow(c, ""))
		}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(b.String()))
}
