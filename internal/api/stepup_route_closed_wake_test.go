package api

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/sessionwake"
)

// TestARouteClosedStepUpWakeCarriesNoRefusal: 🔴 a route_reply card muster
// closed because its route stopped waiting (route_closed, migration 0203)
// carries NO text — its call never ran, so there is no tool refusal to relay
// (0202's text is confirmed_failed's alone). The constructor drops any text
// it is handed, the store refuses text on it whoever wrote it, the line never
// reads OperatorText, and the wake asks no sign-in. It always names its route
// and no other step-up decision does.
func TestARouteClosedStepUpWakeCarriesNoRefusal(t *testing.T) {
	const route = "rt_0123456789abcdef01234567"
	n, ok := wakeForStepUp(stepUpRelayCard(routeReplyToolName), sessionwake.DecisionRouteClosed, "refusal-words-71")
	if !ok || n.OperatorText != "" || n.Decision != sessionwake.DecisionRouteClosed || n.Component != routeReplyToolName {
		t.Fatalf("the route_closed wake: %+v %v", n, ok)
	}
	n.RouteID = route
	if err := n.Valid(); err != nil {
		t.Fatalf("the store refuses the route_closed wake: %v", err)
	}

	withText := n
	withText.OperatorText = "refusal-words-71"
	if err := withText.Valid(); err == nil {
		t.Error("the store took text on a route_closed step-up wake")
	}
	noRoute := n
	noRoute.RouteID = ""
	if err := noRoute.Valid(); err == nil {
		t.Error("the store took a route_closed step-up wake that names no route")
	}
	// A route on confirmed_failed (the decision that may carry text) is
	// refused too: the route and the refusal never share a wake.
	failed, _ := wakeForStepUp(stepUpRelayCard(routeReplyToolName), sessionwake.DecisionConfirmedFailed, stepUpScreenRefusal)
	if err := failed.Valid(); err != nil {
		t.Fatalf("control: the store refuses the confirmed_failed wake: %v", err)
	}
	failed.RouteID = route
	if err := failed.Valid(); err == nil {
		t.Error("the store took a route on a confirmed_failed step-up wake")
	}

	// The line: muster's sentence alone, even if a row somehow held text.
	w := sessionwake.Wake{Kind: n.Kind, AskID: n.AskID, Component: n.Component, Decision: n.Decision, RouteID: route,
		OperatorText: "refusal-words-71", Host: n.Host, Session: n.Session}
	want := "muster: step-up card #1250, which this session's route_reply call raised, was closed before it could run: route " + route +
		" is no longer waiting for an answer (its deadline passed and it went back to the chief, or it failed, or it was answered " +
		"or settled another way). The call did not run, and nothing was sent. Do not call route_reply for that route again."
	if got := renderWake(w); got != want {
		t.Fatalf("the route_closed line:\n%s\nwant:\n%s", got, want)
	}
	if strings.Contains(renderWake(w), "refusal-words-71") || strings.Contains(renderWake(w), wakeToolRefusalMarker) {
		t.Fatal("the route_closed line carries text")
	}
	if wakeCarriesOwnerText(w) {
		t.Error("a route_closed wake asks the owner's sign-in")
	}
}
