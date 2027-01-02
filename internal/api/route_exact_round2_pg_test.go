package api

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
)

// TestASessionThatCompletedItsClaimStaysTheOwner (REGRESSION, R2-1): routeSID
// claimed the task and completed it, through the real claim release on a
// status write (releaseClaimsOnStatus, StatusComplete); the task is then
// reopened by its owner. A completion is not a drop: the task still routes to
// routeSID by its link. Round 1 read every released claim as dropped.
func TestASessionThatCompletedItsClaimStaysTheOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Migrate the billing cron", "Move it to the new scheduler.")
	if _, err := f.notes.ClaimByLink(f.asOwner, n.ID, notes.SessionLink{SessionID: routeSID, ClaimHost: "tower"}, "the billing session", false); err != nil {
		t.Fatal(err)
	}
	if !f.srv.releaseClaimsOnStatus(f.asOwner, writerTaskTool, n.ID, notes.StatusComplete, false) {
		t.Fatal("control: completing the task released no claim")
	}
	// Reopened by the owner: an unclaim write, which finds no claim left.
	f.srv.releaseClaimsOnStatus(f.asOwner, writerHumanUI, n.ID, notes.StatusOpen, false)
	if text := f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`); refusedAs(text) != "" {
		t.Fatalf("the reopened task of the session that completed it: %s; want it routed there", text)
	}
	if got := f.routeTargets(t); len(got) != 1 || got[0] != routeSID {
		t.Fatalf("routed to %v, want [%s]", got, routeSID)
	}
}

// TestASessionThatUnclaimedThroughAStatusWriteIsNotItsOwner (R2-1, the drop
// through the real write): routeSID claimed the task and set it back to open
// (releaseClaimsOnStatus, StatusOpen). That is a drop: no exact target.
func TestASessionThatUnclaimedThroughAStatusWriteIsNotItsOwner(t *testing.T) {
	f := newExactRouteFixture(t)
	n := f.taskWith(t, "Migrate the billing cron", "Move it to the new scheduler.")
	if _, err := f.notes.ClaimByLink(f.asOwner, n.ID, notes.SessionLink{SessionID: routeSID, ClaimHost: "tower"}, "the billing session", false); err != nil {
		t.Fatal(err)
	}
	if !f.srv.releaseClaimsOnStatus(f.asOwner, writerTaskTool, n.ID, notes.StatusOpen, false) {
		t.Fatal("control: the unclaim released no claim")
	}
	if r := parseRefusal(t, f.chiefRoute(t, `{"task_id":`+strconv.FormatInt(n.ID, 10)+`}`)); r.Refused != RefusedNoExactTarget {
		t.Fatalf("after the unclaim: %+v; want no_exact_target", r)
	}
}

// TestASettledMessageRaisesNoNewAsk (REGRESSION, R2-2): the message's earlier
// ask is closed and the message is settled. A no_exact_target route of it
// raises no ask (the sweep would cancel it at once) and says the message is
// settled, truthfully.
func TestASettledMessageRaisesNoNewAsk(t *testing.T) {
	f := newExactRouteFixture(t)
	m := f.gatedFixture.deliveredMessage(t, f.owner, f.chief.ID, "exact-settled")
	if err := f.srv.raiseMessageAsk(f.asOwner, m, "an earlier ask", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(authz.System(context.Background()), `UPDATE attention_asks SET status = 'expired', resolved_at = now()
		WHERE plugin_message_id = $1`, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.plugins.SettleMessage(f.asOwner, f.chief.ID, f.owner, m.ID, "nothing to do"); err != nil {
		t.Fatal(err)
	}
	r := parseRefusal(t, f.chiefRoute(t, routeArgs(m, "")))
	if n := f.openAsksFor(t, m.ID); n != 0 {
		t.Fatalf("a settled message raised %d open ask(s)", n)
	}
	const want = " nothing was raised: the message is already settled, so it needs nothing more; nothing more to do."
	if r.Refused != RefusedNoExactTarget || !strings.HasSuffix(r.Error, want) {
		t.Fatalf("refusal: %q; want it to end %q", r.Error, want)
	}
}
