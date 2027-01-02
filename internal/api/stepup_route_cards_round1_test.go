package api

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"
	"sync"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// TestStepUpOutcomeWhereNeverPromisesALineItCannotKeep: the "next" line of a
// card's tool answer. Where the session can be told (a bound session, wakes
// on), it says so — and 🔴 also that a card can lapse unannounced (an expiry
// files no wake; a restart loses the pending decision and withdraws the card
// without one; an attention_answer's card is withdrawn with its ask), so it never promises the line for every ending. Every other
// tool is pointed at the list tools for that case; route_reply, which has
// none that shows a route's outcome, is told so. Each branch pinned whole.
func TestStepUpOutcomeWhereNeverPromisesALineItCannotKeep(t *testing.T) {
	on := &Server{ext: Extensions{SessionWakes: struct{ sessionwake.Store }{}, SendQueue: struct{ SendQueue }{}, Mirror: struct{ Mirror }{}}}
	off := &Server{}
	bound := &attention.StepUpCard{RaisedByHost: "tower", RaisedBySession: routeSID}
	unbound := &attention.StepUpCard{}
	const (
		pastedOther = "muster pastes the outcome into this session when your owner decides it. A card can also lapse unannounced, " +
			"if it expires undecided, muster restarts before it is decided, or the ask it would answer is settled first; if no line comes, read the outcome with the list tools."
		pastedRoute = "muster pastes the outcome into this session when your owner decides it, or when muster closes it " +
			"because its route stopped waiting for an answer. A card can also lapse unannounced, if it expires undecided " +
			"or muster restarts before it is decided; no list tool shows a route's outcome."
		listOther = "read the outcome with the list tools later."
		listRoute = "no list tool shows a route's outcome, so this session is not told how it was settled."
	)
	for _, c := range []struct {
		name string
		s    *Server
		tool string
		card *attention.StepUpCard
		want string
	}{
		{"bound, wakes on, other tool", on, attentionAnswerTool, bound, pastedOther},
		{"bound, wakes on, route_reply", on, routeReplyToolName, bound, pastedRoute},
		{"bound, wakes off, other tool", off, attentionAnswerTool, bound, listOther},
		{"bound, wakes off, route_reply", off, routeReplyToolName, bound, listRoute},
		{"unbound, wakes on, other tool", on, attentionAnswerTool, unbound, listOther},
		{"unbound, wakes on, route_reply", on, routeReplyToolName, unbound, listRoute},
		{"no card, wakes on, route_reply", on, routeReplyToolName, nil, listRoute},
	} {
		if got := c.s.stepUpOutcomeWhere(c.tool, c.card); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

// routeSweepRoutes is a route store whose expired-route list fails and whose
// one route has timed out.
type routeSweepRoutes struct {
	plugins.RouteStore
	route plugins.Route
}

func (r routeSweepRoutes) ExpiredRoutes(context.Context) ([]plugins.DueRoute, error) {
	return nil, errors.New("expired-routes-blip-41")
}

func (r routeSweepRoutes) Route(_ context.Context, id string) (plugins.Route, error) {
	if id != r.route.RouteID {
		return plugins.Route{}, plugins.ErrNotFound
	}
	return r.route, nil
}

// answerFailsAttention fails every Answer with a transient error, recording
// the ids it reached.
type answerFailsAttention struct {
	attention.Store
	mu       sync.Mutex
	answered []int64
}

func (a *answerFailsAttention) Answer(_ context.Context, id int64, _ string) (attention.Ask, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.answered = append(a.answered, id)
	return attention.Ask{}, errors.New("answer-blip-73")
}

// TestARouteSweepWhoseRouteListFailsStillClosesCardsAndAFailedCloseStaysPending:
// 🔴 a failed ExpiredRoutes does not hold back the card sweep (it reads each
// card's route itself), and a close the store failed to record leaves the
// card's decision PENDING (not dropped with the card left open), so the next
// pass — or the owner's Confirm — closes it then.
func TestARouteSweepWhoseRouteListFailsStillClosesCardsAndAFailedCloseStaysPending(t *testing.T) {
	const route = "rt_0123456789abcdef01234567"
	att := &answerFailsAttention{}
	s := &Server{logger: log.New(io.Discard, "", 0), ext: Extensions{
		Routing:   &Routing{},
		Routes:    routeSweepRoutes{route: plugins.Route{RouteID: route, State: plugins.RouteTimedOut}},
		Attention: att,
	}}
	const card = 4417
	s.hostDecisions.put(card, hostDecision{owner: 7, host: "tower", tool: routeReplyToolName, args: `{"route_id":"` + route + `","body":"x"}`})

	_, err := s.RouteTimeoutPass(context.Background())
	if err == nil || !strings.Contains(err.Error(), "expired-routes-blip-41") {
		t.Fatalf("the pass: %v; want the route list's error", err)
	}
	att.mu.Lock()
	reached := append([]int64(nil), att.answered...)
	att.mu.Unlock()
	if len(reached) != 1 || reached[0] != card {
		t.Fatalf("the card sweep reached %v; want card %d (it must run though the route list failed)", reached, card)
	}
	if _, pending := s.hostDecisions.peek(card); !pending {
		t.Fatal("a close the store failed to record dropped the card's decision; it must stay pending for a retry")
	}
	if s.hostDecisions.isDeciding(card) {
		t.Fatal("the card is left marked as being decided")
	}
}
