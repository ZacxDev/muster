package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agentoutcome"
	"github.com/ZacxDev/muster/internal/ui"
)

// dismissOutcome posts the × (POST /agents/{id}/outcome/dismiss, at) through
// its real handler as ctx's principal.
func dismissOutcome(o *outcomeFixture, ctx context.Context, id, at int64) *httptest.ResponseRecorder {
	form := url.Values{"at": {strconv.FormatInt(at, 10)}}
	r := httptest.NewRequest(http.MethodPost, ui.AgentOutcomeDismissPath(id), strings.NewReader(form.Encode())).WithContext(ctx)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", strconv.FormatInt(id, 10))
	rec := httptest.NewRecorder()
	o.srv.handleAgentOutcomeDismiss(rec, r)
	return rec
}

// failedNoticeDrawn: the chief page's header draws the failed notice, its
// badge or both — any trace of the outcome.
func failedNoticeDrawn(h string) bool { return strings.Contains(h, `data-agent-outcome`) }

// TestTheOwnerDismissesTheChiefsFailedNoticeUntilANewFailure: the chief's
// failed-turn notice carries a × posting the failure's key; the owner's post
// is answered with a 303 back to the chief's page, and the notice (and its
// badge) is gone on every later render — it is stored, not a page state. A
// post naming another failure's key dismisses nothing. A NEW failure shows
// again: a repeat inside the same run of failures, and one after a recovery.
func TestTheOwnerDismissesTheChiefsFailedNoticeUntilANewFailure(t *testing.T) {
	o := newOutcomeFixture(t, stubModelCatalog{})
	o.srv.outcomeFailed(o.asOwner, o.chief, chiefRateLimitFailure)
	h := chiefHeader(t, o, o.asOwner, o.chief.ID)
	at := outcomeAtKey(o.agent(t, o.chief.ID))
	if at <= 0 {
		t.Fatal("instrument check: the failure has no outcome_at")
	}
	for _, want := range []string{`data-agent-outcome-notice="failed"`, `data-agent-outcome-dismiss`,
		`action="` + ui.AgentOutcomeDismissPath(o.chief.ID) + `"`, `name="at" value="` + strconv.FormatInt(at, 10) + `"`,
		`aria-label="` + ui.OutcomeDismissLabel + `"`} {
		if !strings.Contains(h, want) {
			t.Fatalf("the chief's failed notice lacks %s:\n%s", want, h)
		}
	}

	// Another failure's key (a stale page) dismisses nothing.
	if rec := dismissOutcome(o, o.asOwner, o.chief.ID, at-1); rec.Code != http.StatusSeeOther {
		t.Fatalf("a stale dismiss = %d %s", rec.Code, rec.Body)
	}
	if !failedNoticeDrawn(chiefHeader(t, o, o.asOwner, o.chief.ID)) {
		t.Fatal("a dismiss naming another failure's key hid the notice")
	}

	rec := dismissOutcome(o, o.asOwner, o.chief.ID, at)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != ui.AgentPath(o.chief.Name) {
		t.Fatalf("dismiss = %d to %q; want 303 to %q", rec.Code, rec.Header().Get("Location"), ui.AgentPath(o.chief.Name))
	}
	if got := o.agent(t, o.chief.ID); got.OutcomeDismissedAt == nil || got.Outcome != agentoutcome.Failed {
		t.Fatalf("after the dismiss: outcome %q dismissed %v; want failed, dismissed (stored)", got.Outcome, got.OutcomeDismissedAt)
	}
	for i := 0; i < 2; i++ { // every later render: it persists
		if h := chiefHeader(t, o, o.asOwner, o.chief.ID); failedNoticeDrawn(h) {
			t.Fatalf("render %d after the dismiss still draws the outcome:\n%s", i, h)
		}
	}

	// A repeat failure in the same run shows again.
	o.clock.Add(time.Minute)
	o.srv.outcomeFailed(o.asOwner, o.agent(t, o.chief.ID), chiefRateLimitFailure+" again")
	if h := chiefHeader(t, o, o.asOwner, o.chief.ID); !strings.Contains(h, `data-agent-outcome-notice="failed"`) {
		t.Fatalf("a new failure after a dismiss is not shown:\n%s", h)
	}

	// Dismissed again, then a recovery and a NEW failure (a new key): shown.
	if rec := dismissOutcome(o, o.asOwner, o.chief.ID, at); rec.Code != http.StatusSeeOther || failedNoticeDrawn(chiefHeader(t, o, o.asOwner, o.chief.ID)) {
		t.Fatalf("second dismiss = %d, or the notice is still drawn", rec.Code)
	}
	o.srv.ext.Provisioner = nil
	o.clock.Add(time.Minute)
	o.srv.ext.Gateway = scriptedChatGateway{chat: func() (string, error) { return "back", nil }}
	if err := stallCheck(o, o.agent(t, o.chief.ID)); err != nil {
		t.Fatalf("instrument check: the recovering stall check: %v", err)
	}
	if got := o.agent(t, o.chief.ID); got.Outcome != "" {
		t.Fatalf("instrument check: the recovery left outcome %q", got.Outcome)
	}
	o.clock.Add(time.Minute)
	o.srv.outcomeFailed(o.asOwner, o.agent(t, o.chief.ID), chiefRateLimitFailure)
	got := o.agent(t, o.chief.ID)
	if outcomeAtKey(got) == at || got.OutcomeDismissedAt != nil {
		t.Fatalf("the new failure: key %d (old %d) dismissed %v; want a new key, not dismissed", outcomeAtKey(got), at, got.OutcomeDismissedAt)
	}
	if h := chiefHeader(t, o, o.asOwner, o.chief.ID); !strings.Contains(h, `data-agent-outcome-notice="failed"`) {
		t.Fatalf("a failure after a recovery is not shown:\n%s", h)
	}
}

// TestNobodyButTheOwnerDismissesTheirChiefsFailure: another user's post for the
// owner's chief is a 404 and dismisses nothing; nor can the owner dismiss a
// failure of an agent that is not their chief (its notice is a dispatched
// agent's end, with its own remedy).
func TestNobodyButTheOwnerDismissesTheirChiefsFailure(t *testing.T) {
	o := newOutcomeFixture(t, stubModelCatalog{})
	o.srv.outcomeFailed(o.asOwner, o.chief, chiefRateLimitFailure)
	at := outcomeAtKey(o.agent(t, o.chief.ID))

	other := o.newMember(t)
	if rec := dismissOutcome(o, o.as(other), o.chief.ID, at); rec.Code != http.StatusNotFound {
		t.Fatalf("another user's dismiss = %d; want 404", rec.Code)
	}
	if got := o.agent(t, o.chief.ID); got.OutcomeDismissedAt != nil {
		t.Fatal("another user dismissed the owner's chief's failure")
	}
	if !failedNoticeDrawn(chiefHeader(t, o, o.asOwner, o.chief.ID)) {
		t.Fatal("the owner's notice is gone after another user's dismiss")
	}

	// Positive control: the owner's own post with the same key dismisses it.
	if rec := dismissOutcome(o, o.asOwner, o.chief.ID, at); rec.Code != http.StatusSeeOther {
		t.Fatalf("control: the owner's dismiss = %d", rec.Code)
	}
	if got := o.agent(t, o.chief.ID); got.OutcomeDismissedAt == nil {
		t.Fatal("control: the owner's dismiss stored nothing")
	}

	// Not the chief: a 404, nothing stored.
	applied, err := o.srv.ext.Outcomes.Fail(o.asOwner, o.worker.ID, "a turn failed: boom", agentoutcome.FailureKind{}, false, o.clock.Now())
	if err != nil || !applied {
		t.Fatalf("instrument check: worker failure applied %v: %v", applied, err)
	}
	wat := outcomeAtKey(o.agent(t, o.worker.ID))
	if rec := dismissOutcome(o, o.asOwner, o.worker.ID, wat); rec.Code != http.StatusNotFound {
		t.Fatalf("dismissing a non-chief's failure = %d; want 404", rec.Code)
	}
	if got := o.agent(t, o.worker.ID); got.OutcomeDismissedAt != nil {
		t.Fatal("a non-chief's failure was dismissed")
	}
}
