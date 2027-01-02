package api

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sendqueue"
)

// ---------------------------------------------------------------------------
// A MESSAGE ROUTED BY ITS CONVERSATION
// (docs/plugins.md#which-conversation-a-message-belongs-to). What is certain is
// plugins' one rule (ConversationThread.Place). Here:
//
//   - certain ──▶ straight to the session, by the route a chief's route_to_session makes
//     (routeByMuster, routeItem): the same target checks, fenced paste, send queue, idle
//     wait, deadline and hand-back. 🔴 Its answer always waits for the owner (relayRoute),
//     an allowlisted sender's too: a mark typed into a message must not decide that
//     something goes out unread;
//   - not certain, or the session cannot take it ──▶ the chief, whose turn lists the
//     channel's conversations (addConversations);
//   - the chief is told of what went straight in its next turn, one line each
//     (plugins.StraightRoute), and can take it back or name another session
//     (route_to_session's take_back and subject);
//   - a straight route that ends without an answer ──▶ the whole message is queued for the
//     chief (plugins.PGStore.ReturnStraight), which never read it. From there the net for a
//     dropped message watches it as any other (dropped_messages.go).
// ---------------------------------------------------------------------------

// conversationStore is the store's half (plugins.PGStore); a store without it, a test's,
// places nothing by conversation.
type conversationStore interface {
	ConversationThread(ctx context.Context, m plugins.Message, now time.Time) (plugins.ConversationThread, error)
	ReturnStraight(ctx context.Context, routeID string, taken bool) (bool, error)
	TakeBackRoute(ctx context.Context, routeID string) (r plugins.Route, took bool, err error)
	StraightUntold(ctx context.Context) ([]plugins.StraightRoute, error)
	AgentMarks(ctx context.Context) (map[string]int64, error)
}

func (s *Server) conversationStore() (conversationStore, bool) {
	if !messageRoutingOn(s.ext) {
		return nil, false
	}
	st, ok := s.ext.Plugins.(conversationStore)
	return st, ok
}

// liveParties is the marks of ctx's principal's open sessions and
// agents, each with its party. Only the principal's own are ever in it, so no mark names
// anybody else's session.
func (s *Server) liveParties(ctx context.Context, st conversationStore) map[string]string {
	out := map[string]string{}
	for _, e := range s.mirrorFocusEntries(ctx) {
		key := e.SessionKey()
		out[plugins.SessionCode(key)] = key
	}
	marks, err := st.AgentMarks(ctx)
	if err != nil {
		s.logger.Printf("conversations: the owner's agents: %v", err)
	}
	chief, _ := s.turnChief(ctx)
	for mark, id := range marks {
		out[mark] = plugins.PartyAgent(id)
		if id == chief.ID {
			out[mark] = plugins.PartyChief
		}
	}
	return out
}

// placeMessage is where message m belongs by its conversation; false when its plugin says
// nothing of that, or it could not be read. ctx acts as its owner.
func (s *Server) placeMessage(ctx context.Context, m plugins.Message) (plugins.Placement, bool) {
	st, ok := s.conversationStore()
	if !ok || m.ID == 0 || m.Thread == nil || plugins.IsTaskEvent(m) {
		return plugins.Placement{}, false
	}
	now := time.Now()
	t, err := st.ConversationThread(ctx, m, now)
	if err != nil {
		s.logger.Printf("conversations: message %d: read its channel: %v", m.ID, err)
		return plugins.Placement{}, false
	}
	if !t.Known() {
		return plugins.Placement{}, false
	}
	return t.Place(s.liveParties(ctx, st), now), true
}

// routeByConversation routes a NEW message to the session it certainly belongs to. false
// leaves it to the ordinary delivery to the chief.
func (s *Server) routeByConversation(ctx context.Context, p plugins.Plugin, m plugins.Message) bool {
	if s.pluginDeliverer == nil {
		return false
	}
	place, ok := s.placeMessage(ctx, m)
	if !ok || place.Session == "" {
		return false
	}
	what := "a reply to a message that session wrote"
	if place.How == plugins.PlacedByConversation {
		what = "the next message of a conversation that session has"
	}
	return s.routeByMuster(ctx, p, m, plugins.RouteOrigin{Via: plugins.RouteViaConversation, Session: place.Session, How: place.How},
		"the session it belongs to ("+what+")", what)
}

// addConversations puts what is open in m's channel on its hint h: nothing when none of the
// owner's side is in any of it, which leaves nothing to choose from. It returns the sessions in those conversations, by key.
func (s *Server) addConversations(ctx context.Context, m plugins.Message, h *plugins.Hints) []string {
	place, ok := s.placeMessage(ctx, m)
	ourside := func(c plugins.Conversation) bool { return c.Party != "" }
	if !ok || (!slices.ContainsFunc(place.Conversations, ourside) && place.Returned == nil && place.Session == "") {
		return nil
	}
	c := &plugins.ConversationHint{Placement: place, Now: time.Now()}
	if place.Session != "" {
		if _, refused := s.resolveRouteTarget(ctx, focus.MirrorSubject(place.Session)); refused != "" {
			c.CannotTake = refusalText(refused)
		}
	}
	h.Conversations = c
	var in []string
	for _, v := range place.Conversations {
		in = append(in, v.Party)
	}
	return in
}

// refusalText is a routeRefusal's sentence.
func refusalText(refused string) string {
	var v struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(refused), &v) != nil || v.Error == "" {
		return "the route could not be made"
	}
	return v.Error
}

// straightUntold is what went straight to a session that the chief is still to be told of.
func (s *Server) straightUntold(ctx context.Context) []plugins.StraightRoute {
	st, ok := s.conversationStore()
	if !ok {
		return nil
	}
	rs, err := st.StraightUntold(ctx)
	if err != nil {
		s.logger.Printf("conversations: what went straight to a session: %v", err)
	}
	return rs
}

// returnStraight queues the message of ended route r for the chief, whole, when it went
// straight to a session and the chief never read it, and starts its delivery. taken: r's
// hand-back was taken already. ctx acts as r's owner.
func (s *Server) returnStraight(ctx context.Context, r plugins.Route, taken bool) bool {
	st, ok := s.conversationStore()
	if !ok || r.MessageID == 0 {
		return false
	}
	back, err := st.ReturnStraight(ctx, r.RouteID, taken)
	if err != nil {
		s.logger.Printf("routes: %s: queue its message for the chief: %v", r.RouteID, err)
	}
	if !back {
		return false
	}
	s.logger.Printf("routes: %s: ended (%s); its message %d goes to the chief", r.RouteID, r.Error, r.MessageID)
	m, err := s.ext.Plugins.Message(ctx, r.MessageID)
	if err != nil {
		return true // queued: the next retry delivers it
	}
	if p, err := s.ext.Plugins.Plugin(ctx, m.PluginID); err == nil {
		s.recordHandling(ctx, p, m, chiefusage.HandlerChief, 0, 0)
		s.deliverPluginMessageCtx(context.WithoutCancel(ctx), p, m)
	}
	return true
}

// answerWaits is whether the answer to message messageID waits for the owner whoever wrote
// it: a session the chief judged, or its conversation, had it. why is for the chief.
func (s *Server) answerWaits(ctx context.Context, messageID int64) (waits bool, why string, err error) {
	routes, err := s.ext.Routes.MessageRoutes(ctx, messageID)
	switch {
	case slices.ContainsFunc(routes, func(r plugins.JudgedRoute) bool { return r.ByConversation }):
		return true, "muster chose the session by its conversation, so your owner reads its answer first", err
	case err != nil || slices.ContainsFunc(routes, plugins.JudgedRoute.Judged):
		return true, "your chief chose the session, so your owner reads its answer first", err
	}
	return false, "", nil
}

// openStraight is message messageID's open route when muster made it by conversation: the one
// route the chief may take back, while its session has not answered (takeBack).
func (s *Server) openStraight(ctx context.Context, messageID int64) (plugins.Route, bool) {
	routes, err := s.ext.Routes.MessageRoutes(ctx, messageID)
	if err != nil {
		s.logger.Printf("routes: message %d: its routes: %v", messageID, err)
	}
	for _, r := range routes {
		if routeOpen(r.State) {
			return r.Route, r.ByConversation
		}
	}
	return plugins.Route{}, false
}

// takeBack ends open route r for the chief, owing it the message, and drops a paste that has
// not gone in. It answers "", or the refusal when it took nothing back: the session answered,
// or the route ended, first (the store decides, under the route's lock), or the write failed.
func (s *Server) takeBack(ctx context.Context, r plugins.Route) string {
	ctx = context.WithoutCancel(ctx)
	st, ok := s.conversationStore()
	if !ok {
		return toolErr("the message could not be taken back")
	}
	got, took, err := st.TakeBackRoute(ctx, r.RouteID)
	if err != nil {
		s.logger.Printf("routes: %s: take it back: %v", r.RouteID, err)
		return toolErr("the message could not be taken back; try again")
	}
	if !took {
		not := "message_id " + strconv.FormatInt(r.MessageID, 10) + " was not taken back: "
		switch got.State {
		case plugins.RouteFailed, plugins.RouteTimedOut:
			return routeRefusal(RefusedAlreadyRouted, not+"its route ended first ("+string(got.State)+")")
		case plugins.RouteOwnerAnswered:
			return routeRefusal(RefusedAlreadyRouted, not+"its sender was already answered directly")
		}
		return routeRefusal(RefusedAlreadyRouted, not+"its session answered first, and that answer stands")
	}
	if r.SendQueueID != nil && s.ext.SendQueue != nil {
		if _, err := s.ext.SendQueue.Cancel(ctx, *r.SendQueueID, s.sendQueueNow()); err != nil && !errors.Is(err, sendqueue.ErrNotCancellable) &&
			!errors.Is(err, sendqueue.ErrNotFound) {
			s.logger.Printf("routes: %s: cancel queued message %d: %v (its route gate refuses it)", r.RouteID, *r.SendQueueID, err)
		}
	}
	return ""
}

// toolTakeBack is route_to_session's take_back: message m, which went straight to a
// session, comes to the chief instead.
func (s *Server) toolTakeBack(ctx context.Context, chief agents.Agent, m plugins.Message) string {
	id := strconv.FormatInt(m.ID, 10)
	r, ok := s.openStraight(ctx, m.ID)
	if !ok {
		return routeRefusal(RefusedMessageNotFound, "message_id "+id+" is not with a session that muster sent it straight to")
	}
	if refused := s.takeBack(ctx, r); refused != "" {
		return refused
	}
	s.logger.Printf("routes: %s: agent %d took message %d back", r.RouteID, chief.ID, m.ID)
	s.kickRouteSweep()
	return toolJSON(map[string]any{"message_id": m.ID, "taken_back": true,
		"next": "The message comes to you, whole, in a turn of its own: deal with it there."})
}
