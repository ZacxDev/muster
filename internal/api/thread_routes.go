package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/ZacxDev/muster/internal/focus"
	"github.com/ZacxDev/muster/internal/plugins"
)

// A reply on a thread a session started: docs/plugins.md#a-reply-on-a-thread-a-session-started.

const pluginThreadsPath = "/api/plugin-threads"

// handlePluginThreadBind is POST /api/plugin-threads {thread, claude_session}.
func (s *Server) handlePluginThreadBind(w http.ResponseWriter, r *http.Request) {
	if !messageRoutingOn(s.ext) {
		http.NotFound(w, r)
		return
	}
	var in struct {
		Thread        string `json:"thread"`
		ClaudeSession string `json:"claude_session"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in); err != nil || !plugins.ValidThread(in.Thread) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": `the body is {"thread": "<thread id>", "claude_session": "<claude session id>, codex:<id> or opencode:<id>"}`})
		return
	}
	sub, err := focus.ParseSubject(string(focus.KindMirror) + ":" + in.ClaudeSession)
	if err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "claude_session is not a session id"})
		return
	}
	if _, ok := s.mirrorFocusEntryFor(r.Context(), sub.Key); !ok {
		s.writeJSON(w, http.StatusConflict, map[string]any{"error": "no online mirrored window shows session " + sub.Key + " now, so the thread is not bound"})
		return
	}
	created, err := s.ext.Routes.BindThread(r.Context(), in.Thread, sub.Key)
	if err != nil {
		s.logger.Printf("threads: bind %q: %v", in.Thread, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "the thread could not be bound"})
		return
	}
	if !created {
		w.WriteHeader(http.StatusOK)
		return
	}
	s.logger.Printf("threads: thread %q bound to %s", in.Thread, sub.Key)
	w.WriteHeader(http.StatusCreated)
}

// routeByThread routes a NEW message m of plugin p — a plugin with the
// threads capability (plugins.CapThreads), on a thread one of the owner's
// sessions started — to that session: the chief's
// route (routeItem), made by muster, so the chief decides nothing. It reports
// whether m is taken care of; false leaves m to the ordinary delivery to the
// chief, as for any message — which is what happens when the route cannot be
// made (no online mirrored window shows the session, say), when there is no
// chief to own the route, or when another delivery took m first (that delivery
// then finds m no longer queued and leaves it as it is).
func (s *Server) routeByThread(ctx context.Context, p plugins.Plugin, m plugins.Message) bool {
	mr, ok := s.threadRoute(ctx, p, m)
	if !ok {
		return false
	}
	return s.routeByMuster(ctx, p, m, mr.origin, mr.target, mr.what)
}

// musterRoute is a route muster would make itself (routeByMuster's
// arguments), and the host its session was last seen on when that is
// recorded ("" otherwise): what routeByThread and routeByPR make, and what the
// mail resume (mail_resume.go) resumes when no window shows the session.
type musterRoute struct {
	origin       plugins.RouteOrigin
	host         string
	target, what string
}

// threadRoute is the route routeByThread makes for m: to the session bound to
// its thread. false when there is none (routing off, a plugin without
// plugins.CapThreads — whatever it is named — no thread, or an unbound one).
func (s *Server) threadRoute(ctx context.Context, p plugins.Plugin, m plugins.Message) (musterRoute, bool) {
	if !messageRoutingOn(s.ext) || s.pluginDeliverer == nil || !p.Has(plugins.CapThreads) || m.Thread == nil {
		return musterRoute{}, false
	}
	thread := *m.Thread
	session, err := s.ext.Routes.BoundThread(ctx, thread)
	if err != nil {
		if !errors.Is(err, plugins.ErrNotFound) {
			s.logger.Printf("threads: message %d: read thread %q: %v", m.ID, thread, err)
		}
		return musterRoute{}, false
	}
	return musterRoute{origin: plugins.RouteOrigin{Via: plugins.RouteViaThread, Session: session, Thread: thread},
		target: "the session that started thread " + thread, what: "a reply on thread " + thread}, true
}

// routeByMuster is THE ROUTE MUSTER MAKES ITSELF, for both of its reasons — a
// reply on a thread a session started (routeByThread) and a review of a pull
// request a session authored (routeByPR): the chief's route (routeItem, with
// its target check, session_routes row, fenced paste through the send queue,
// deadline and hand-back) made to origin.Session, the queued message handed
// to the chief in the route's own transaction (CreateRouteFrom), and recorded
// in the chief's conversation with muster's note (Handed), so the chief holds
// the message a hand-back or a relay will name. target words the session for
// that note ("the session that …"), what the message ("a reply on …").
//
// It reports whether m is taken care of: true once the route was made, even
// if its injection then failed (the message is the chief's, and the route
// owes it the hand-back). false, with nothing written, when the route cannot
// be made — no online mirrored window shows the session, the window
// cannot take it, the message is no_reply, there is no chief to own it, or
// another delivery took m first (that delivery then finds m no longer queued
// and leaves it as it is) — and the caller hands m to the chief as any other.
func (s *Server) routeByMuster(ctx context.Context, p plugins.Plugin, m plugins.Message, origin plugins.RouteOrigin, target, what string) bool {
	taken, refused := s.routeByMusterWhy(ctx, p, m, origin, target, what)
	if !taken {
		s.logger.Printf("routes: message %d: not routed via %s (%s); delivering it to the chief", m.ID, origin.String(), refused)
	}
	return taken
}

// routeByMusterWhy is routeByMuster saying, when it did not take m, why: the
// route's refusal (a routeRefusal JSON, or a toolErr one), or a routeRefusal
// with no code when there is no chief to own the route.
func (s *Server) routeByMusterWhy(ctx context.Context, p plugins.Plugin, m plugins.Message, origin plugins.RouteOrigin, target, what string) (bool, string) {
	straight := origin.Via == plugins.RouteViaConversation
	resolve := s.chiefAgent
	if straight {
		resolve = s.turnChief // its hand-back is an ordinary delivery, which a chief on a machine takes too
	}
	chief, err := resolve(ctx)
	if err != nil {
		return false, routeRefusal("", "there is no chief to own the route: "+err.Error())
	}
	sub := focus.Subject{Kind: focus.KindMirror, Key: origin.Session}
	r, _, refused := s.routeItem(ctx, chief.ID, agentOwnerID(chief), routedItem{msg: m}, sub, origin)
	item := "plugin message_id " + strconv.FormatInt(m.ID, 10)
	var note string
	switch {
	case refused == "":
		note = routeNote(r, "routed by muster to "+target+"; its answer is relayed as usual. Nothing to do unless it comes back to you.")
	case refusalCode(refused) == RefusedInjectFailed:
		// The route was made (the message is the chief's) and failed, owing the
		// chief its hand-back.
		note = "[muster] " + item + ", " + what + ", could not be put into " + target + "; it comes back to you."
	default:
		// Not routed — including when another delivery took m meanwhile, which
		// the chief's delivery then finds settled (Deliver re-reads it under the
		// chief's claim, and BeginDelivery takes only a queued message).
		return false, refused
	}
	cur, err := s.ext.Plugins.Message(ctx, m.ID)
	if err != nil {
		cur = m
	}
	hand := func() error { return s.pluginDeliverer.Handed(ctx, p, chief, cur, note) }
	if straight {
		// One line: the chief gets the message whole if it comes back.
		hand = func() error { return s.pluginDeliverer.Note(ctx, p, chief, note) }
	}
	if err := hand(); err != nil {
		s.logger.Printf("routes: message %d: record it in the chief's conversation: %v", m.ID, err)
	}
	if refused != "" {
		s.kickRouteSweep()
	}
	return true, ""
}

// refusalCode is the `refused` code of a routeRefusal JSON ("" for none).
func refusalCode(text string) string {
	var v struct {
		Refused string `json:"refused"`
	}
	_ = json.Unmarshal([]byte(text), &v)
	return v.Refused
}
