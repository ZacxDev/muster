package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// ---------------------------------------------------------------------------
// A ROUTE_REPLY CARD WHOSE ROUTE STOPPED WAITING IS CLOSED (migration 0203).
//
// A route_reply call on a machine the step-up gate covers files a card and
// runs nothing until the owner confirms it (hostStepUpGate). The route it
// answers keeps its own clock: its deadline can pass and the message go back
// to the chief, it can fail, or be answered or settled another way — and a
// Confirm after that runs a call route_reply can only refuse ("is no longer
// waiting for an answer"). The owner was asked to confirm something that
// could no longer succeed.
//
// So such a card is CLOSED, as a draft card is when its draft is decided on
// another door (settleDraftStepUps), by two writers:
//
//   - THE ROUTE SWEEP (RouteTimeoutPass, every pass, after its time-outs):
//     every route_reply decision still pending whose route is no longer
//     routed. One reader for every way a route stops waiting — its time-out,
//     a failure, an answer through the CLI, a supersession, the owner's own
//     send — rather than a hook in each.
//   - THE CONFIRM ITSELF (hostDecisionForAnswer), the backstop: a Confirm
//     that arrives before the sweep has seen the route re-reads it, and a
//     route no longer waiting closes the card instead of running the call.
//
// Closing answers the card with why (stepUpRouteClosedAnswer: the route and
// its state) by the store's own open-only update, drops its pending decision
// (the same claim a Confirm takes), and tells the session whose call raised
// it (a stepup_decided wake, DecisionRouteClosed, naming the route).
//
// ⚠ WHAT IT READS IS THE PENDING SET. A card whose decision a restart lost
// can run nothing already (hostDecisionForAnswer refuses and withdraws it);
// it is not this file's.
// ---------------------------------------------------------------------------

// stepUpRouteID is the route a route_reply call's args name, "" for none.
func stepUpRouteID(args string) string {
	var in struct {
		RouteID string `json:"route_id"`
	}
	if json.Unmarshal([]byte(orEmptyJSON(args)), &in) != nil || !plugins.ValidRouteID(in.RouteID) {
		return ""
	}
	return in.RouteID
}

// routeReplyRouteClosed is the route a pending route_reply decision's args
// name, read as ctx's principal, and whether it is no longer waiting for an
// answer. A route that cannot be read (gone, or a read error) is not called
// closed: the call itself refuses a missing route, and an error says nothing.
func (s *Server) routeReplyRouteClosed(ctx context.Context, args string) (plugins.Route, bool) {
	id := stepUpRouteID(args)
	if id == "" || !routesOn(s.ext) {
		return plugins.Route{}, false
	}
	r, err := s.ext.Routes.Route(ctx, id)
	if err != nil {
		return plugins.Route{}, false
	}
	return r, r.State != plugins.RouteRouted
}

// stepUpRouteClosedAnswer is what a route_reply card records when it is
// closed because route r stopped waiting: route_reply's own refusal of it
// (toolRouteReply), so the card says what a Confirm would have been told.
func stepUpRouteClosedAnswer(r plugins.Route) string {
	return "Closed: route " + r.RouteID + " is no longer waiting for an answer (it is " + string(r.State) + ")" + routeClosedHint(r.State)
}

// errStepUpRouteClosed is a Confirm's refusal of a route_reply card whose
// route stopped waiting (hostDecisionForAnswer): not open, like any closed
// card, saying why.
func errStepUpRouteClosed(r plugins.Route) error {
	return fmt.Errorf("%w: route %s is no longer waiting for an answer (it is %s)%s, so this confirmation was closed and nothing ran",
		attention.ErrNotOpen, r.RouteID, r.State, routeClosedHint(r.State))
}

// closeRouteReplyCard closes card id, owner's pending route_reply decision,
// because route r stopped waiting: the card is claimed as a Confirm claims it
// (a door deciding it right now keeps it), answered with why, and the session
// whose call raised it is told. err nil when the card was closed here;
// otherwise it was not, and err says why — the Confirm backstop
// (hostDecisionForAnswer) answers the phone by it:
//
//   - errHostDecisionBusy: another door is deciding it right now.
//   - the store's attention.ErrNotOpen / ErrNotFound: it is no longer open
//     (another door decided or closed it first).
//   - any other: the store failed to record the close. 🔴 The decision is
//     put back, pending (as a Confirm's failed write puts it back), so the
//     next pass of the sweep, or the owner's next Confirm, closes it then —
//     never dropped with the card left open and nothing said.
func (s *Server) closeRouteReplyCard(ctx context.Context, owner, id int64, r plugins.Route) (rec attention.Ask, err error) {
	if s.ext.Attention == nil {
		return rec, errHostDecisionLost
	}
	d, claimed := s.hostDecisions.claim(id)
	if !claimed && s.hostDecisions.isDeciding(id) {
		return rec, errHostDecisionBusy
	}
	actx := s.attentionPrincipal(context.WithoutCancel(ctx), owner)
	rec, err = func() (attention.Ask, error) {
		if claimed {
			defer s.hostDecisions.settled(id)
		}
		rec, err := s.ext.Attention.Answer(actx, id, stepUpRouteClosedAnswer(r))
		if err != nil && claimed && !errors.Is(err, attention.ErrNotOpen) && !errors.Is(err, attention.ErrNotFound) {
			// Put before the mark clears, so no door sees the card as lost.
			s.hostDecisions.put(id, d)
		}
		return rec, err
	}()
	switch {
	case errors.Is(err, attention.ErrNotOpen), errors.Is(err, attention.ErrNotFound):
		return rec, err
	case err != nil:
		s.logger.Printf("step-up: route %s stopped waiting: close card %d: %v", r.RouteID, id, err)
		return rec, fmt.Errorf("step-up: close card %d, whose route %s stopped waiting: %w", id, r.RouteID, err)
	}
	s.logger.Printf("step-up: card %d closed: its route %s is %s", id, r.RouteID, r.State)
	s.askSettled(rec)
	if n, ok := wakeForStepUp(rec, sessionwake.DecisionRouteClosed, ""); ok {
		n.RouteID = r.RouteID
		s.fileWake(actx, owner, n)
	}
	return rec, nil
}

// closeStaleRouteReplyCards closes every pending route_reply card whose route
// is no longer waiting for an answer (the route sweep's, RouteTimeoutPass).
// asOwner is the principal each card's route is read as: its owner's.
func (s *Server) closeStaleRouteReplyCards(ctx context.Context, asOwner func(context.Context, int64) context.Context) {
	for id, d := range s.hostDecisions.pendingOf(routeReplyToolName) {
		if d.confirm != nil {
			continue
		}
		if r, closed := s.routeReplyRouteClosed(asOwner(ctx, d.owner), d.args); closed {
			// Not closed here: another door has it, or it is closed already,
			// or the store failed (logged; the decision is pending again, so
			// the next pass retries).
			_, _ = s.closeRouteReplyCard(ctx, d.owner, id, r)
		}
	}
}
