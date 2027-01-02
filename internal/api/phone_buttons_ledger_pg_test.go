package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
	"github.com/ZacxDev/muster/internal/push"
)

// A DECISION PUSHES A BUTTON, AS SENT (phone_decisions.go, officerPushButtons):
// every officer path that asks the owner to decide reaches their paired phone
// with at least one button that DOES something — not only the tap that opens
// its card — and the one named exception (the cap hold) with none. Each path
// is driven through the function that pushes it in production, and the phone's
// payload v2 is read for the notification that opens that path's card.

// newPhoneWorld is the outbound world with user 1's phone paired.
func newPhoneWorld(t *testing.T, fx outboundFixture) *outboundWorld {
	t.Helper()
	fx.phone = true
	return newOutboundWorldWith(t, true, fx)
}

// phoneOf is user's paired phone's door: the device principal, and the
// signature verified now — what handleDeviceAskAnswer hands answerAskFrom.
func (w *outboundWorld) phoneOf(user int64) context.Context {
	ctx := authz.WithPrincipal(context.Background(), w.srv.principalFor(context.Background(), user, authz.ViaDevice))
	return withVerifiedDeviceAction(ctx, time.Now())
}

// ownerCtx is user 1 reading as themself.
func (w *outboundWorld) ownerCtx() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: 1, Role: authz.RoleAdmin, Via: authz.ViaSession})
}

// buttonsOf is the labels the phone draws for push p: an ask's option by its
// index (its text), any other action by its label.
func buttonsOf(t *testing.T, p push.PayloadV2) []string {
	t.Helper()
	var out []string
	for _, a := range p.Actions {
		switch {
		case a.Input:
			// The inline Answer: the app does not draw it.
		case a.Option != nil:
			if p.Ask == nil || *a.Option >= len(p.Ask.Options) || a.Target != strconv.FormatInt(p.Ask.ID, 10) {
				t.Fatalf("a button naming no option of its own card: %+v (ask %+v)", a, p.Ask)
			}
			out = append(out, p.Ask.Options[*a.Option])
		default:
			out = append(out, a.Label)
		}
	}
	return out
}

// newestOpening is the newest notification the phone got that opens url.
func newestOpening(t *testing.T, pusher *v2Pusher, url string) push.PayloadV2 {
	t.Helper()
	pusher.mu.Lock()
	defer pusher.mu.Unlock()
	for i := len(pusher.got) - 1; i >= 0; i-- {
		if p := pusher.got[i]; p.URL == url && p.Type != push.TypeResolved {
			return p
		}
	}
	var urls []string
	for _, p := range pusher.got {
		urls = append(urls, p.URL)
	}
	t.Fatalf("no notification opening %s among %v", url, urls)
	return push.PayloadV2{}
}

// readyPost files body as a post with media (ref → content type, bytes),
// uploads them and checks it sendable: the draft id.
func (w *outboundWorld) readyPost(body string, media ...struct {
	ref, ct string
	b       []byte
}) int64 {
	w.t.Helper()
	b, _ := json.Marshal(body)
	args := `{"plugin":"` + outboundPluginName + `","venue":"example.forum","target":{"kind":"post"},"body":` + string(b)
	if len(media) > 0 {
		var refs []string
		for _, m := range media {
			refs = append(refs, m.ref)
		}
		r, _ := json.Marshal(refs)
		args += `,"media":` + string(r)
	}
	id, out := w.postDraft(args + `}`)
	if id == 0 {
		w.t.Fatalf("file %q: %s", body, out)
	}
	for _, m := range media {
		if rec := w.upload(w.tok, id, m.ref, m.ct, m.b, sumHex(m.b)); rec.Code != http.StatusCreated {
			w.t.Fatalf("upload %s: %d %s", m.ref, rec.Code, rec.Body.String())
		}
	}
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		w.t.Fatalf("check sendable: %d %s", rec.Code, rec.Body.String())
	}
	w.srv.WaitForPushes()
	return id
}

// failAttempt fails draft cur (claimed) with nothing sent: the chain's
// successors after it.
func (w *outboundWorld) failAttempt(root, cur int64, n int) []plugins.Draft {
	w.t.Helper()
	w.claimed(cur)
	body := strings.Replace(transientFail, "No current window", "the venue asked for a check "+strconv.Itoa(n), 1)
	if code, out := w.postResult(cur, body); code != http.StatusOK || out["status"] != "failed" {
		w.t.Fatalf("attempt %d's result: %d %v", n, code, out)
	}
	return w.successors(root)
}

// TestEveryDecidingPushCarriesAButton is the rule, path by path, as the
// phone receives it. The labels are literals (the owner's decisions).
func TestEveryDecidingPushCarriesAButton(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{officerExtra: `,"daily_budget_usd":10`})
	o, err := w.srv.officerRT.reg.Get(builtinOfficerID)
	if err != nil {
		t.Fatal(err)
	}
	check := func(path, url, want string) {
		t.Helper()
		w.srv.WaitForPushes()
		if got := strings.Join(buttonsOf(t, newestOpening(t, w.phone, url)), "|"); got != want {
			t.Errorf("%s: the phone's buttons are %q; want %q", path, got, want)
		}
	}
	officerPage := "/officers/" + builtinOfficerID + "?owner=1"

	// draft: an officer's post.
	post := w.readyPost("A post the officer drafted for the launch.")
	check("draft", draftLink(post), "Approve|Reject")

	// outreach_batch: the day's follows.
	ids, _ := w.followsFor("cy", "dee")
	check("outreach_batch", batchLink(plugins.BatchID(1, builtinOfficerID, w.draft(ids[0]).CreatedAt.UTC().Format("2006-01-02"))), "Approve all")

	// budget: the daily budget reached.
	w.srv.officerBudgetNotice(o, officers.BudgetAlert{Spent: 10.03, Budget: 10, Waiting: 2, ResetAt: officers.CapResetAt(time.Now())})
	check("budget", officerPage, "+50% today|Keep paused")

	// restart_held: an instance held in error.
	w.srv.officerAutoRestartNotice(o, officers.AutoRestartEvent{Instance: "1", Name: w.agent.Name, Class: "config", InError: 37 * time.Minute,
		Held: true, HeldWhy: "its error is not one a restart fixes"})
	check("restart_held", officerPage, "Continue|Keep held")

	// draft_retrying and draft_retry_ended: a post approved once whose sends
	// fail with nothing sent until the chain stops on its own.
	_, root := w.approvedForItem("phone-ledger:1")
	cur := root
	for n := 1; n <= plugins.MaxAutoAttempts; n++ {
		if n > 1 {
			w.due(cur)
		}
		succ := w.failAttempt(root, cur, n)
		if n == plugins.RetryOwnerPushAttempt {
			check("draft_retrying", draftLink(succ[len(succ)-1].ID), "Stop retrying")
		}
		if n < plugins.MaxAutoAttempts {
			cur = succ[len(succ)-1].ID
		}
	}
	check("draft_retry_ended", draftLink(cur), "Retry now")

	// cap_hold: THE exception — no action lifts it; its notification still
	// goes (the positive control: the same phone, the same run), with none.
	w.srv.officerCapHoldNotice(o, officers.CapHold{Item: "item-ledger", N: 1, Refusal: "escalation refused", Waiting: 1})
	check("cap_hold", officerPage, "")
}

// TestAPhoneTapOnEachDecisionDoesIt: each path's acting button, tapped on the
// signed phone, is answered through the device door — the retry chain's
// "Stop retrying" withdraws the live attempt's approval and "Retry now"
// files a fresh attempt claimable now, as their cards' buttons do.
func TestAPhoneTapOnEachDecisionDoesIt(t *testing.T) {
	w := newPhoneWorld(t, outboundFixture{})
	cardOpening := func(url string) int64 {
		t.Helper()
		w.srv.WaitForPushes()
		p := newestOpening(t, w.phone, url)
		if p.Ask == nil {
			t.Fatalf("the notification opening %s carries no card", url)
		}
		return p.Ask.ID
	}
	_, root := w.approvedForItem("phone-tap:1")
	cur := root
	var live int64
	for n := 1; n <= plugins.RetryOwnerPushAttempt; n++ {
		if n > 1 {
			w.due(cur)
		}
		succ := w.failAttempt(root, cur, n)
		cur = succ[len(succ)-1].ID
	}
	live = cur
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), cardOpening(draftLink(live)), "Stop retrying", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Stop retrying: %v", err)
	}
	if d := w.draft(live); d.Status != plugins.DraftRejected {
		t.Fatalf("the live attempt after Stop retrying: %s; want rejected (its approval withdrawn)", d.Status)
	}

	_, root2 := w.approvedForItem("phone-tap:2")
	cur = root2
	for n := 1; n <= plugins.MaxAutoAttempts; n++ {
		if n > 1 {
			w.due(cur)
		}
		succ := w.failAttempt(root2, cur, n)
		if n < plugins.MaxAutoAttempts {
			cur = succ[len(succ)-1].ID
		}
	}
	before := len(w.successors(root2))
	if _, err := w.srv.answerAskFrom(w.phoneOf(1), cardOpening(draftLink(cur)), "Retry now", attention.AnswerSource{}); err != nil {
		t.Fatalf("the phone's Retry now: %v", err)
	}
	succ := w.successors(root2)
	if len(succ) != before+1 || succ[len(succ)-1].Status != plugins.DraftApproved || succ[len(succ)-1].Attempt != plugins.MaxAutoAttempts+1 {
		t.Fatalf("after Retry now: %d successors (was %d), latest %+v; want one more, approved, attempt %d", len(succ), before, succ[len(succ)-1], plugins.MaxAutoAttempts+1)
	}
	w.claimed(succ[len(succ)-1].ID)
}
