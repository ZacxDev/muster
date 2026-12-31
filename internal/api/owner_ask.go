package api

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/ui"
)

// ---------------------------------------------------------------------------
// ask_owner: THE CHIEF ASKS ITS OWNER A QUESTION IN ITS OWN CHAT.
//
// An operator report: the chief asked "do you want gateway or Claude Code?" in
// free text, and the owner had to type an answer back. Now any choice the chief
// puts to its owner is this tool: {question, options[{label, description?}],
// multi?}. The chat draws it as a card (ui/owner_ask.go) — a button per option,
// and a box for an answer of the owner's own — and the owner's tap is sent as
// their NEXT MESSAGE, so the chief reads the answer the way it reads anything
// they type.
//
// 🔴 IT ENDS THE TURN. Nothing more of the turn is useful once the question is
// asked: the answer is the next message. In a gateway chief's turn (tools run in
// this process) that is STRUCTURAL — agents.EndTurn, which agents.RunToolLoop
// honours by running no further tool. A claude-code chief calls it over MCP from
// its own CLI, which muster does not drive call by call: there the result asks
// it to stop (prose — the only lever muster has on that runtime).
//
// It is a different thing from attention_ask, and both stay: attention_ask
// raises an item on the owner's Attention queue and phone, for a question that
// must reach them wherever they are; ask_owner is a question IN the
// conversation the owner is having with the chief right now.
// ---------------------------------------------------------------------------

const askOwnerTool = ui.OwnerAskTool

// askOwnerDescription is ask_owner's description.
const askOwnerDescription = "Ask your owner a question with choices, in your chat with them: muster draws it as a card with a " +
	"button per option (and a box for their own answer), also on their Attention view and phone. A tap in your chat arrives " +
	"as their NEXT message; an answer from their Attention view or phone arrives as muster's note of it. Use it for EVERY " +
	"choice you put to your owner — which runtime or model to use, which of several tasks, whether to go ahead — never a " +
	"list of options written in your reply. Calling it ENDS YOUR TURN: write your question into `question`, put nothing " +
	"after the call, and wait for their answer. multi: true lets them pick several (their answer then lists the labels, " +
	"separated by \"; \"). Keep labels short; put detail in an option's description. When the question asks your " +
	"owner whether to send ONE text to ONE of their mirrored sessions, pass proposes ({tool: \"route_to_session\", " +
	"subject, text}) and no options: muster shows them the session and the text whole, with its own two buttons, and if " +
	"they approve it there, muster sends exactly that text to that session itself, as their request, and tells you."

// askMessageIDDesc is a question's message_id (askAbout).
const askMessageIDDesc = "The chief's, for a question about a plugin message it was given: that message's message_id. Without it muster does not count the message as dealt with."

// askOwnerToolDef is ask_owner's listing.
func askOwnerToolDef() agents.ToolDef {
	return agents.ToolDef{Type: "function", Name: askOwnerTool, Description: askOwnerDescription,
		Parameters: objSchema(map[string]any{
			"question": map[string]any{"type": "string", "maxLength": ui.OwnerAskQuestionMax,
				"description": "The question, in full: your owner reads it on a phone, with only the options below it."},
			"options": map[string]any{
				"type": "array", "minItems": 1, "maxItems": ui.OwnerAskOptionsMax,
				"description": "The choices, each a button. Your owner can always type an answer of their own as well.",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"label":       map[string]any{"type": "string", "maxLength": ui.OwnerAskLabelMax, "description": "What the button says, and what is sent when it is tapped."},
						"description": map[string]any{"type": "string", "maxLength": ui.OwnerAskDescriptionMax, "description": "One line under the label."},
					},
					"required":             []string{"label"},
					"additionalProperties": false,
				},
			},
			"multi":      map[string]any{"type": "boolean", "description": "true to let your owner pick more than one option."},
			"message_id": map[string]any{"type": "integer", "description": askMessageIDDesc},
			"proposes": map[string]any{
				"type": "object",
				"description": "The one route this question asks your owner to approve: the session and the exact text. " +
					"muster shows both whole on the card with its own two buttons, and makes the route itself when they " +
					"approve. Not with options or multi.",
				"properties": map[string]any{
					"tool":    map[string]any{"type": "string", "enum": []string{routeToSessionToolName}},
					"subject": map[string]any{"type": "string", "description": "The session, \"mirror:<claude session id>\"."},
					"text": map[string]any{"type": "string", "maxLength": attention.MaxProposalTextRunes,
						"description": "The exact text to send: what your owner reads and approves."},
				},
				"required":             []string{"tool", "subject", "text"},
				"additionalProperties": false,
			},
		}, "question")}
}

// askOwnerNext is ask_owner's result: what the model reads once it has asked.
const askOwnerNext = "Asked: the question is on your owner's screen as a card with your options. END YOUR TURN NOW — " +
	"write nothing more and call no other tool. Their answer arrives as their next message."

// askOwnerNextProposing is ask_owner's result for a stored question that
// proposes a route (ask_answer_authority.go).
const askOwnerNextProposing = "Asked: your question is on your owner's screen with muster's own block showing the session " +
	"and the text you proposed whole, and muster's two buttons. END YOUR TURN NOW — write nothing more and call no other " +
	"tool. If they approve it, muster sends that text itself and its note of their answer says so: do not route it again."

// toolAskOwner runs ask_owner for chief a (the chief-only gate is
// dispatchAgentTool's): it checks the question, files it as the owner's STORED
// card (raiseOwnerCard), and ends the turn.
//
// 🔴 ONE CARD SYSTEM: THE ATTENTION ASK. The card is an attention ask raised by
// the chief (asker = the chief's agent row), so it is on the owner's Attention
// view and phone like any ask, its answer is stored with the door it came
// through (attention.Answer stamps it), and an answer given there is delivered
// to the chief as a turn, in the session it asked in (attention_delivery.go).
// The chat draws the same row (chiefToolCard, by the result's ask_id). A tap in
// the chat is sent as the owner's next message, as in #496, and that message
// names its card (ui.OwnerCardField) and settles THAT card in session,
// whichever of the chief's open cards it is (askerAddressedCard →
// chiefCardAnswered; never a line the owner merely typed — "Chief: never
// close"), so every surface reads one state.
//
// 🔴 A REFUSED RAISE STILL ASKS (the attention store's cap, MaxOpenPerOwner, or
// a database error): the result then names no ask_id and the chat draws the
// card from the call alone, its answer the owner's next typed message — the
// card #496 drew, so the chief's question is never lost to the queue.
func (s *Server) toolAskOwner(ctx context.Context, a agents.Agent, arguments string) string {
	ask, err := ui.DecodeOwnerAsk(arguments)
	if err != nil {
		return toolErr("%s", err.Error())
	}
	// What the question proposes (ask_answer_authority.go): refused here,
	// before anything is asked. A proposing card's question is the chief's
	// own, stored as written; the proposal is stored beside it, and its two
	// buttons are muster's (proposalOptions).
	proposes, why := s.proposalFor(ctx, ask.Proposes)
	if why != "" {
		return toolErr("%s", why)
	}
	askedAbout, refused := s.askAbout(ctx, callerOfAgent(a), ask.MessageID)
	if refused != "" {
		return refused
	}
	labels := make([]string, 0, len(ask.Options))
	for _, o := range ask.Options {
		labels = append(labels, o.Label)
	}
	if proposes != nil {
		labels = proposalOptions(proposes)
	}
	question := ask.Question
	out := map[string]any{"asked": true, "options": len(labels), "next": askOwnerNext}
	// The question remembers the session of the owner's view line it was
	// raised in the turn of (chiefAskSubject), so the proposal that answers it
	// withdraws it (withdrawAnsweredAsks).
	// 🔴 A PROPOSING CARD'S PUSH CARRIES NO ANSWER CHIPS (proposalCardFiled):
	// its route is approved only on the card, where the text is whole.
	if stored, err := s.raiseCard(ctx, a, question, labels, proposes != nil, s.chiefAskSubject(ctx, a), 0, nil, proposes); err != nil {
		if proposes != nil {
			return toolErr("the question could not be put in front of your owner (%s); nothing was asked", ownerCardRefusal(err))
		}
		s.logger.Printf("ask_owner: chief %s: not stored (%s), asked in the chat only: %v", a.Name, ownerCardRefusal(err), err)
		askedAbout(0)
	} else {
		out[ui.OwnerCardAskIDKey] = stored.ID
		askedAbout(stored.ID)
		if proposes != nil {
			s.proposalCardFiled(stored)
			out["next"] = askOwnerNextProposing
		} else {
			// The say-so of the turn that asked it, when that turn counted
			// (chief_say_so.go).
			s.recordAskSaySo(ctx, a, stored)
		}
	}
	agents.EndTurn(ctx)
	return toolJSON(out)
}

// raiseOwnerCard files a question card from chief to its owner: an attention ask
// whose asker is the chief, with options as its stored options, marked an owner
// card (attention.New.OwnerCard) with the chat session the chief is asking in
// (turnSessionOf), notified on the owner's Attention view and phone
// (askFiled). THE one way a card is raised — by the chief's ask_owner, or by
// muster's own code for the chief (a held mirrored dispatch,
// docs/design/chief-dispatch.md 2.8) — so both are the same row, answered
// through the same doors, delivered the same way. ctx is the owner's principal
// (row-level security makes the row theirs). about is the session the question
// is about (attention.New.SubjectKey: chiefAskSubject's, for ask_owner), "" for
// none — muster's own cards.
func (s *Server) raiseOwnerCard(ctx context.Context, chief agents.Agent, question string, options []string, about string,
	wait ...time.Duration) (attention.Ask, error) {
	return s.raiseCard(ctx, chief, question, options, false, about, firstWait(wait), nil, nil)
}

// firstWait is a card's optional wait (attention.New.Timeout; 0 = the
// store's default). agent_dispatch's hold cards pass holdCardWait.
func firstWait(wait []time.Duration) time.Duration {
	if len(wait) == 0 {
		return 0
	}
	return wait[0]
}

// holdCardWait is how long the card of an agent_dispatch HOLD waits
// (host_dispatch.go's fileHeldDispatch): plugins.CardAskOutlives longer than
// its hold (plugins.CardHoldTTL), so the hold always lapses first and its card
// is then withdrawn by withdrawLapsedHoldCards — never left open past it.
const holdCardWait = plugins.CardHoldTTL + plugins.CardAskOutlives

// raiseProposalCard is raiseOwnerCard for a chief PROPOSAL's card
// (chief_proposal.go): the same row, but its notification carries no chips
// and no signed answer actions, and no suggested replies are asked for — a
// proposal is accepted only by a button on a surface that showed it whole
// (proposalSurfaceRefusal), never from a push. 🔴 IT IS NOT NOTIFIED HERE:
// fileProposal notifies it (proposalCardFiled) only once the proposal is
// recorded, so a refused one (a line already used: ErrProposalLineUsed) never
// reaches the owner's phone; its card is cancelled.
func (s *Server) raiseProposalCard(ctx context.Context, chief agents.Agent, question string, options []string,
	wait ...time.Duration) (attention.Ask, error) {
	return s.raiseCard(ctx, chief, question, options, true, "", firstWait(wait), nil, nil)
}

// raiseHeldCard is the card of an agent_dispatch HOLD (fileHeldDispatch): an
// approval card (proposal: raiseProposalCard's row, notified by the caller) or
// a host/model/repo card (raiseOwnerCard's), waiting holdCardWait, with its
// HOLD written in the card's own transaction (hold, attention.New.With).
//
// 🔴 THE CARD NEVER EXISTS WITHOUT ITS HOLD (PR #682 round 1). teamCardHold —
// the answer path's and the push's one test of "a team's dispatch card" —
// reads the hold; a card committed before its hold was, until the hold
// landed, "not a dispatch card", and an answer then skipped every team check.
func (s *Server) raiseHeldCard(ctx context.Context, chief agents.Agent, question string, options []string, proposal bool,
	hold *attention.WithAudit) (attention.Ask, error) {
	return s.raiseCard(ctx, chief, question, options, proposal, "", holdCardWait, hold, nil)
}

// raiseCard is raiseOwnerCard and raiseProposalCard; proposes is what an
// ask_owner card proposes (ask_answer_authority.go), nil for none.
func (s *Server) raiseCard(ctx context.Context, chief agents.Agent, question string, options []string, proposal bool, about string,
	timeout time.Duration, with *attention.WithAudit, proposes *attention.Proposal) (attention.Ask, error) {
	// Only a test fixture runs with no attention store (muster-server always
	// wires one); ask_owner is still offered there (round 0 D1), and the call
	// then takes the same chat-only path as any refused raise.
	if s.ext.Attention == nil {
		return attention.Ask{}, errors.New("no attention store")
	}
	a, err := s.ext.Attention.Create(ctx, attention.New{Asker: callerOfAgent(chief).asker, Question: question, Options: options,
		OwnerCard: true, AskedSession: s.turnSessionOf(ctx, chief.ID), SubjectKey: about, Timeout: timeout, With: with, Proposes: proposes})
	if err != nil {
		return attention.Ask{}, err
	}
	if !proposal {
		s.askFiled(a)
	}
	return a, nil
}

// ownerCardRefusal is a failed raise as the chief reads it.
func ownerCardRefusal(err error) string {
	switch {
	case errors.Is(err, attention.ErrInvalid), errors.Is(err, attention.ErrTooMany):
		return strings.TrimPrefix(strings.TrimPrefix(err.Error(), attention.ErrInvalid.Error()+": "), "attention: ")
	}
	return "the question could not be put in front of your owner"
}
