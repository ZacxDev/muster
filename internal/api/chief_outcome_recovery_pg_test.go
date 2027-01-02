package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/jobs"
)

// chiefRateLimitFailure is a failed chief turn's reason in the shape a
// provider's rate limit leaves it (the runtime's own sentence; synthetic).
const chiefRateLimitFailure = "a turn failed: runtime turn failed (rate_limit): API Error: 429 rate limited"

// scriptedChatGateway answers Chat with chat() — a turn that can fail, answer,
// or do something (move the clock, record a failure) while it runs.
type scriptedChatGateway struct {
	stubGateway
	chat func() (string, error)
}

func (g scriptedChatGateway) Chat(context.Context, agents.Agent, string, string, func(string)) (string, error) {
	return g.chat()
}

// chiefHeader is the chief page's strip and notices (GET /ui/agents/{id}/header),
// rendered by its real handler as ctx's principal.
func chiefHeader(t *testing.T, o *outcomeFixture, ctx context.Context, id int64) string {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, "/ui/agents/"+strconv.FormatInt(id, 10)+"/header", nil).WithContext(ctx)
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	rec := httptest.NewRecorder()
	o.srv.handleAgentHeader(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("instrument check: the header answered %d: %s", rec.Code, rec.Body)
	}
	return rec.Body.String()
}

// stallCheck runs one stall check (askChiefForNudge) of the chief: a chief
// turn that does NOT pass chatTurn's outcome bracket.
func stallCheck(o *outcomeFixture, chief agents.Agent) error {
	_, err := o.srv.askChiefForNudge(o.asOwner, chief, "nudge-recovery-"+strconv.FormatInt(chief.ID, 10), "is anything stalled?")
	return err
}

// TestAChiefTurnFromAnyDoorThatAnswersClearsItsFailedNotice: the chief's
// failed turn (a provider's 429) draws a "failed" notice on its page; a later
// chief turn that answers — here the stall check, which calls the gateway
// directly and never passes chatTurn's outcome bracket — clears it, from the
// database, so the page draws no notice. A turn that FAILS clears nothing, and
// a failure recorded while a turn ran is newer than that turn's answer and
// stays.
//
// 🔴 RED BEFORE THE FIX: only chatTurn's bracket (outcomeAnswered) cleared a
// chief's failure, so a chief that recovered through any other door kept the
// notice until its owner chatted with it.
func TestAChiefTurnFromAnyDoorThatAnswersClearsItsFailedNotice(t *testing.T) {
	o := newOutcomeFixture(t, stubModelCatalog{})
	// The chief's status is its stored one (no instance index), so the stall
	// check is not refused as "not running".
	o.srv.ext.Provisioner = nil
	failed := func() bool {
		t.Helper()
		return o.agent(t, o.chief.ID).Outcome == agentoutcome.Failed
	}

	o.srv.outcomeFailed(o.asOwner, o.chief, chiefRateLimitFailure)
	if !failed() {
		t.Fatal("instrument check: the chief's failure was not recorded")
	}
	if h := chiefHeader(t, o, o.asOwner, o.chief.ID); !strings.Contains(h, `data-agent-outcome-notice="failed"`) ||
		!strings.Contains(h, "API Error: 429") {
		t.Fatalf("the failed chief's page draws no failed notice with its reason:\n%s", h)
	}

	// A turn that fails is no recovery.
	o.clock.Add(time.Minute)
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "", errors.New("provider unavailable") }}
	// The runtime's own error, so the turn RAN and failed (not refused as busy
	// before it was sent, which would prove nothing here).
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err == nil || !strings.Contains(err.Error(), "provider unavailable") {
		t.Fatalf("instrument check: the failing stall check returned %v; want the runtime's failure", err)
	}
	if !failed() {
		t.Fatal("a failed turn cleared the chief's failure")
	}

	// A failure recorded WHILE a turn runs is newer than the turn's answer.
	o.clock.Add(time.Minute)
	if _, err := o.srv.ext.Outcomes.Clear(o.asOwner, o.chief.ID, []string{agentoutcome.Failed}); err != nil {
		t.Fatal(err)
	}
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) {
		o.clock.Add(time.Second)
		o.srv.outcomeFailed(o.asOwner, o.agent(t, o.chief.ID), chiefRateLimitFailure)
		return "nothing is stalled", nil
	}}
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err != nil {
		t.Fatalf("instrument check: the stall check: %v", err)
	}
	if !failed() {
		t.Fatal("a turn that began BEFORE the failure cleared it")
	}

	// A turn that begins after the failure and answers is the recovery.
	o.clock.Add(time.Minute)
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "nothing is stalled", nil }}
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err != nil {
		t.Fatalf("instrument check: the stall check: %v", err)
	}
	if got := o.agent(t, o.chief.ID); got.Outcome != "" {
		t.Fatalf("after a chief turn that answered: outcome %q (%q); want cleared", got.Outcome, got.OutcomeReason)
	}
	if h := chiefHeader(t, o, o.asOwner, o.chief.ID); strings.Contains(h, "data-agent-outcome") {
		t.Fatalf("the recovered chief's page still draws an outcome:\n%s", h)
	}
}

// chiefJob runs one scheduled job's turn of the chief (runJobTurn): a chief
// turn that never passes the chief turn recorder.
func chiefJob(t *testing.T, o *outcomeFixture) jobs.Outcome {
	t.Helper()
	sess, err := agents.NewPG(o.pool).LatestOrCreateSession(o.asOwner, o.chief.ID, o.chief.Name)
	if err != nil {
		t.Fatal(err)
	}
	return o.srv.runJobTurn(o.asOwner, o.agent(t, o.chief.ID), sess,
		jobs.Job{ID: 77, AgentID: o.chief.ID, Agent: o.chief.Name, Prompt: "run the nightly check"})
}

// TestAChiefJobThatAnswersClearsItsFailedNotice: a scheduled job's turn of the
// chief calls the gateway directly, never through the chief turn recorder; its
// answer is the chief's recovery all the same, and a job that fails is not.
//
// Before this guard's change only the recorder called the recovery point, so a
// chief that recovered through a job kept the notice (red there by reading; not
// run against that code).
func TestAChiefJobThatAnswersClearsItsFailedNotice(t *testing.T) {
	o := newOutcomeFixture(t, stubModelCatalog{})
	o.srv.outcomeFailed(o.asOwner, o.chief, chiefRateLimitFailure)
	o.clock.Add(time.Minute)
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "", errors.New("provider unavailable") }}
	if out := chiefJob(t, o); out.Status == jobs.StatusSucceeded {
		t.Fatal("instrument check: the failing job succeeded")
	}
	if got := o.agent(t, o.chief.ID); got.Outcome != agentoutcome.Failed {
		t.Fatalf("a failed job cleared the chief's failure (outcome %q)", got.Outcome)
	}
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "Nightly check: all green.", nil }}
	if out := chiefJob(t, o); out.Status != jobs.StatusSucceeded {
		t.Fatalf("instrument check: the job ended %q (%s)", out.Status, out.Reason+" "+out.Error)
	}
	if got := o.agent(t, o.chief.ID); got.Outcome != "" {
		t.Fatalf("after a chief job that answered: outcome %q; want cleared", got.Outcome)
	}
}

// TestTheStallCheckAndAJobWithdrawTheUsageLimitNotice: the owner's "every
// Claude account at its limit" notice (chief_limit.go) is withdrawn by the
// same one recovery point as the failed-turn notice: a stall check that
// answers, and a scheduled job that answers — neither of which passes
// chatTurn. A stall check that fails withdraws nothing.
//
// Before this guard's change only chatTurn withdrew the notice (red there by
// reading; not run against that code).
func TestTheStallCheckAndAJobWithdrawTheUsageLimitNotice(t *testing.T) {
	o := newOutcomeFixture(t, stubModelCatalog{})
	o.srv.ext.Provisioner = nil
	if o.srv.ext.Attention == nil {
		t.Fatal("instrument check: the fixture has no attention store")
	}
	raise := func() int64 {
		t.Helper()
		o.srv.raiseChiefLimitNotice(o.asOwner, o.owner, "every Claude account the chief can use is at its usage limit (a test notice)")
		o.srv.chiefLimit.mu.Lock()
		id := o.srv.chiefLimit.notices[o.owner]
		o.srv.chiefLimit.mu.Unlock()
		if id <= 0 {
			t.Fatal("instrument check: the notice was not filed")
		}
		return id
	}
	status := func(id int64) attention.Status {
		t.Helper()
		a, err := o.srv.ext.Attention.Get(o.srv.attentionPrincipal(context.Background(), o.owner), id)
		if err != nil {
			t.Fatal(err)
		}
		return a.Status
	}

	id := raise()
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "", errors.New("provider unavailable") }}
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err == nil {
		t.Fatal("instrument check: the failing stall check answered")
	}
	if status(id) != attention.Open {
		t.Fatal("a FAILED stall check withdrew the notice")
	}
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "nothing is stalled", nil }}
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err != nil {
		t.Fatalf("instrument check: the stall check: %v", err)
	}
	if status(id) == attention.Open {
		t.Fatal("the stall check answered and the limit notice is still open")
	}

	id = raise()
	if out := chiefJob(t, o); out.Status != jobs.StatusSucceeded {
		t.Fatalf("instrument check: the job ended %q (%s)", out.Status, out.Reason+" "+out.Error)
	}
	if status(id) == attention.Open {
		t.Fatal("a chief job answered and the limit notice is still open")
	}
}
