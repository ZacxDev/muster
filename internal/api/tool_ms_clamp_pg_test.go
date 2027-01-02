package api

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/prroute"
)

// TestAToolTimePastADayIsStoredAsADay: a clock that stepped (a host's, a
// transcript's) must never make the row's insert fail on the 32-bit column:
// 5,000,000,000 ms is stored as a day, 86,400,000, and the row is there.
//
// RED by mutation: the clamp dropped (the INSERT fails, integer out of range,
// and the turn's result row is lost).
func TestAToolTimePastADayIsStoredAsADay(t *testing.T) {
	f, _ := newProposalFixture(t)
	sess, err := f.srv.ext.Agents.LatestOrCreateSession(f.asOwner, f.chief.ID, f.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	f.srv.persistTurn(f.asOwner, f.chief, sess, []agents.TurnPart{
		{Kind: "tool_call", ToolID: "call_far", ToolName: "mcp__hq__call_agent_wait", Content: "{}"},
		{Kind: "tool_result", ToolID: "call_far", ToolName: "mcp__hq__call_agent_wait", ToolOK: true, Content: "pending", ToolMS: 5_000_000_000},
	})
	msgs, err := f.srv.ext.Agents.ListRecentChatMessages(f.asOwner, sess.ID, chatHistoryCap)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for _, m := range msgs {
		if m.Kind == "tool_result" && m.ToolID == "call_far" {
			got = append(got, m.ToolMS)
		}
	}
	if len(got) != 1 || got[0] != 86_400_000 {
		t.Fatalf("the stored result rows' tool_ms: %v, want [86400000]", got)
	}
}

// failingPRSessions is the pull-request store whose ref read fails.
type failingPRSessions struct{ plugins.PRSessionStore }

func (failingPRSessions) SessionRefs(context.Context, []string, []prroute.Mention, []string) ([]plugins.PRSession, error) {
	return nil, errors.New("the store is down")
}

// TestAFailedPRLookupIsAnErrorNotNoMatch: when the pull-request store cannot
// be read, fleet_find by pr or by branch answers an error, never the empty
// "no match" that would tell the chief nobody is on it.
//
// RED at a67ec20b6: both answered no sessions and the hint.
func TestAFailedPRLookupIsAnErrorNotNoMatch(t *testing.T) {
	f := newExactRouteFixture(t)
	f.withFleetFindWindows(t)
	f.srv.ext.PRSessions = failingPRSessions{f.plugins}
	for _, args := range []map[string]any{{"pr": ffPR}, {"branch": ffBranch}} {
		text, isErr := f.chiefMCP(t, fleetFindToolName, args)
		if !isErr || !strings.Contains(text, "could not read") {
			t.Errorf("%v: isError %v: %s", args, isErr, text)
		}
	}
}
