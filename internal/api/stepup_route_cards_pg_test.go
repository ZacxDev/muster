package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/sessionwake"
)

// A route_reply card whose route stopped waiting for an answer is closed
// (stepup_route_cards.go, migration 0279): by the route sweep once the route
// times out, and by the Confirm itself as a backstop — never run — and the
// session whose call raised it is told why. A card whose route is still
// waiting is left alone and runs on Confirm as before.

// routeCardWorld is a step-up world (its host tower gated by a host officer)
// with a message routed to the window's session, and that session's
// route_reply on it filed as a card.
type routeCardWorld struct {
	*stepUpWorld
	route string
	card  int64
}

func newRouteCardWorld(t *testing.T, external string) *routeCardWorld {
	t.Helper()
	s := newStepUpWorld(t)
	m := s.f.deliveredMessage(t, s.f.owner, s.f.chief.ID, external)
	id := s.f.route(t, m)
	// The session had the message (it answers it): a route whose paste still
	// waits for the session does not time out (plugins waitForPaste).
	if _, err := s.f.pool.Exec(authz.System(context.Background()), `UPDATE send_queue q SET state = 'sent', claimed_at = now(), finished_at = now()
		FROM session_routes r WHERE r.route_id = $1 AND q.id = r.send_queue_id`, id); err != nil {
		t.Fatal(err)
	}
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: s.f.owner, Role: authz.RoleMember, Via: authz.ViaMirrorHost})
	out, gated := s.f.srv.hostStepUpGate(ctx, "tower", windowCaller(), routeReplyToolName, `{"route_id":"`+id+`","body":"Noon works."}`)
	if !gated {
		t.Fatal("fixture: the step-up gate does not cover tower's route_reply")
	}
	return &routeCardWorld{stepUpWorld: s, route: id, card: stepUpCardOf(t, out)}
}

// expire moves the route's deadline into the past.
func (w *routeCardWorld) expire(t *testing.T) {
	t.Helper()
	if _, err := w.f.pool.Exec(authz.System(context.Background()),
		`UPDATE session_routes SET timeout_at = now() - interval '1 second' WHERE route_id = $1`, w.route); err != nil {
		t.Fatal(err)
	}
}

// stepUpLines is every step-up line the session's window took.
func (w *routeCardWorld) stepUpLines() []string {
	var out []string
	for _, p := range w.m.taken() {
		if strings.HasPrefix(p.text, "muster: ") && strings.Contains(p.text, "step-up card #") {
			out = append(out, p.text)
		}
	}
	return out
}

func (w *routeCardWorld) closedAnswer() string {
	return "Closed: route " + w.route + " is no longer waiting for an answer (it is timed_out): its deadline passed and the message went back to the chief"
}

func (w *routeCardWorld) closedLine() string {
	return "muster: step-up card #" + itoa(w.card) + ", which this session's route_reply call raised, was closed before it could run: route " + w.route +
		" is no longer waiting for an answer (its deadline passed and it went back to the chief, or it failed, or it was answered or settled another way). " +
		"The call did not run, and nothing was sent. Do not call route_reply for that route again."
}

// TestARouteThatTimesOutClosesItsRouteReplyCard: the route sweep times the
// route out and closes the open route_reply card it was waiting on — answered
// with why, its decision dropped — so a later Confirm on the phone runs
// nothing; the session whose call raised the card is told once, naming the
// route.
func TestARouteThatTimesOutClosesItsRouteReplyCard(t *testing.T) {
	w := newRouteCardWorld(t, "route-card-timeout")
	w.expire(t)
	if _, err := w.f.srv.RouteTimeoutPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r := w.f.routeState(t, w.route); r.State != plugins.RouteTimedOut {
		t.Fatalf("fixture: the route is %s, want timed_out", r.State)
	}
	got, err := w.att.Get(probeOwner(w.f), w.card)
	if err != nil || got.Status != attention.Answered || got.Answer != w.closedAnswer() {
		t.Fatalf("the card after its route timed out: %s %q %v; want answered %q", got.Status, got.Answer, err, w.closedAnswer())
	}
	if _, pending := w.f.srv.hostDecisions.peek(w.card); pending {
		t.Fatal("the card's decision is still pending: a Confirm could still run it")
	}
	// The owner's Confirm afterwards (the observed bug: confirmed later, and
	// the call ran only to be refused) is refused as closed and runs nothing.
	if _, err := w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{}); !errors.Is(err, attention.ErrNotOpen) {
		t.Fatalf("a Confirm after the close: %v; want not open", err)
	}
	if r := w.f.routeState(t, w.route); r.State != plugins.RouteTimedOut || r.ReplyBody != "" {
		t.Fatalf("the route after the Confirm: %s %q; want timed_out with no answer", r.State, r.ReplyBody)
	}
	// A second pass closes nothing more and tells the session nothing more.
	if _, err := w.f.srv.RouteTimeoutPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	probeTick(t, w.f)
	if got := w.stepUpLines(); len(got) != 1 || got[0] != w.closedLine() {
		t.Fatalf("the session took %q; want exactly %q", got, w.closedLine())
	}
	ws, err := sessionwake.NewPG(w.f.pool).ForAsks(probeOwner(w.f), []int64{w.card})
	if err != nil || ws[w.card].Decision != sessionwake.DecisionRouteClosed || ws[w.card].RouteID != w.route {
		t.Fatalf("the card's wake: %+v %v; want route_closed naming %s", ws[w.card], err, w.route)
	}
}

// TestAConfirmOfARouteReplyWhoseRouteStoppedWaitingRunsNothing: the backstop.
// The route times out (its store's own transition, before any sweep has seen
// it) and the owner confirms the card: the call does not run, the phone is
// told why, the card is closed with why, and the session is told once.
func TestAConfirmOfARouteReplyWhoseRouteStoppedWaitingRunsNothing(t *testing.T) {
	w := newRouteCardWorld(t, "route-card-backstop")
	w.expire(t)
	if _, timedOut, err := w.f.plugins.TimeOutRoute(w.f.asOwner, w.route); err != nil || !timedOut {
		t.Fatalf("fixture: time the route out: %v %v", timedOut, err)
	}
	_, err := w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{})
	if !errors.Is(err, attention.ErrNotOpen) || !strings.Contains(err.Error(), "route "+w.route+" is no longer waiting for an answer (it is timed_out)") {
		t.Fatalf("the Confirm: %v; want refused, naming the route and its state", err)
	}
	if r := w.f.routeState(t, w.route); r.State != plugins.RouteTimedOut || r.ReplyBody != "" {
		t.Fatalf("the route after the Confirm: %s %q; want timed_out with no answer (the call ran)", r.State, r.ReplyBody)
	}
	got, gerr := w.att.Get(probeOwner(w.f), w.card)
	if gerr != nil || got.Status != attention.Answered || got.Answer != w.closedAnswer() {
		t.Fatalf("the card: %s %q %v; want answered %q", got.Status, got.Answer, gerr, w.closedAnswer())
	}
	probeTick(t, w.f)
	if got := w.stepUpLines(); len(got) != 1 || got[0] != w.closedLine() {
		t.Fatalf("the session took %q; want exactly %q", got, w.closedLine())
	}
}

// TestABackstopCloseTheStoreFailedLeavesTheConfirmRetryable: 🔴 the
// Confirm's backstop finds the route stopped waiting, and the store fails to
// record the card's close (a transient error). The phone is told THAT error —
// never that the card was closed — the card stays open, its decision pending,
// and the session is told nothing; the owner's next Confirm closes it then,
// and the session is told once.
func TestABackstopCloseTheStoreFailedLeavesTheConfirmRetryable(t *testing.T) {
	w := newRouteCardWorld(t, "route-card-close-blip")
	flaky := &flakyAttention{Store: w.f.srv.ext.Attention, answerErr: errors.New("close-blip-58")}
	w.f.srv.ext.Attention = flaky
	w.expire(t)
	if _, timedOut, err := w.f.plugins.TimeOutRoute(w.f.asOwner, w.route); err != nil || !timedOut {
		t.Fatalf("fixture: time the route out: %v %v", timedOut, err)
	}
	_, err := w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{})
	if err == nil || errors.Is(err, attention.ErrNotOpen) || !strings.Contains(err.Error(), "close-blip-58") {
		t.Fatalf("the Confirm whose close failed: %v; want the store's error, not a closed card", err)
	}
	if got, gerr := w.att.Get(probeOwner(w.f), w.card); gerr != nil || got.Status != attention.Open {
		t.Fatalf("the card after a failed close: %s %v; want still open", got.Status, gerr)
	}
	if _, pending := w.f.srv.hostDecisions.peek(w.card); !pending {
		t.Fatal("a failed close dropped the card's decision: the owner's retry would find it lost")
	}
	probeTick(t, w.f)
	if got := w.stepUpLines(); len(got) != 0 {
		t.Fatalf("the session took %q after a close that was not recorded; want none", got)
	}
	// The retry closes it.
	_, err = w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{})
	if !errors.Is(err, attention.ErrNotOpen) || !strings.Contains(err.Error(), "route "+w.route+" is no longer waiting for an answer (it is timed_out)") {
		t.Fatalf("the retried Confirm: %v; want refused, naming the route", err)
	}
	if got, gerr := w.att.Get(probeOwner(w.f), w.card); gerr != nil || got.Status != attention.Answered || got.Answer != w.closedAnswer() {
		t.Fatalf("the card after the retry: %s %q %v; want answered %q", got.Status, got.Answer, gerr, w.closedAnswer())
	}
	probeTick(t, w.f)
	if got := w.stepUpLines(); len(got) != 1 || got[0] != w.closedLine() {
		t.Fatalf("the session took %q; want exactly %q", got, w.closedLine())
	}
}

// TestABackstopCloseThatLosesToAnotherDoorSaysSo: 🔴 between the backstop's
// read of the route and its close, another door decides the card (here: its
// Confirm recorded straight in the store). The phone is told the card was
// already decided — not that muster closed it — and the session is told no
// route_closed line.
func TestABackstopCloseThatLosesToAnotherDoorSaysSo(t *testing.T) {
	w := newRouteCardWorld(t, "route-card-close-race")
	inner := w.f.srv.ext.Attention
	flaky := &flakyAttention{Store: inner}
	flaky.beforeAnswer = func() {
		if _, err := inner.Answer(probeOwner(w.f), w.card, hostDecisionConfirm); err != nil {
			t.Errorf("fixture: the other door's answer: %v", err)
		}
	}
	w.f.srv.ext.Attention = flaky
	w.expire(t)
	if _, timedOut, err := w.f.plugins.TimeOutRoute(w.f.asOwner, w.route); err != nil || !timedOut {
		t.Fatalf("fixture: time the route out: %v %v", timedOut, err)
	}
	_, err := w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{})
	if !errors.Is(err, errHostDecisionDecided) {
		t.Fatalf("the Confirm that lost the close to another door: %v; want %v", err, errHostDecisionDecided)
	}
	probeTick(t, w.f)
	for _, l := range w.stepUpLines() {
		if l == w.closedLine() {
			t.Fatalf("the session was told the card was closed, though another door decided it: %q", l)
		}
	}
}

// TestARouteReplyCardWhoseRouteStillWaitsIsUntouched: the sweep leaves a card
// whose route is still routed open, its decision pending, and the owner's
// Confirm then runs the call as before.
func TestARouteReplyCardWhoseRouteStillWaitsIsUntouched(t *testing.T) {
	w := newRouteCardWorld(t, "route-card-waiting")
	if _, err := w.f.srv.RouteTimeoutPass(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := w.att.Get(probeOwner(w.f), w.card)
	if err != nil || got.Status != attention.Open {
		t.Fatalf("the card of a route still waiting: %s %v; want open", got.Status, err)
	}
	if _, pending := w.f.srv.hostDecisions.peek(w.card); !pending {
		t.Fatal("the card's decision was dropped while its route still waits")
	}
	if _, err := w.f.srv.answerAskFrom(asDevice(w.f.owner), w.card, hostDecisionConfirm, attention.AnswerSource{}); err != nil {
		t.Fatalf("the Confirm: %v", err)
	}
	if r := w.f.routeState(t, w.route); r.State == plugins.RouteRouted || r.ReplyBody != "Noon works." {
		t.Fatalf("the route after the Confirm: %s %q; want answered with the call's body", r.State, r.ReplyBody)
	}
	probeTick(t, w.f)
	want := "muster: you confirmed step-up card #" + itoa(w.card) + ", which this session's route_reply call raised: muster ran that call once, exactly as asked. " +
		"Do not call it again; read what it did with the list tools."
	if got := w.stepUpLines(); len(got) != 1 || got[0] != want {
		t.Fatalf("the session took %q; want exactly %q", got, want)
	}
}
