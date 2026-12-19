package api

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// TestADeclineOnlyCallRecordsNothingButAStartCardsDecline: attention_answer run
// as the step-up gate's carve-out (withDeclineOnly) refuses — recording
// nothing — any call that is not a start card's decline when the tool runs it:
// an ordinary open ask answered with one of its own options, a call naming a
// task, and an approval of the start card. The CONTROL: the start card's
// decline is recorded. (New with the fix: it names withDeclineOnly, so it does
// not build before it.)
func TestADeclineOnlyCallRecordsNothingButAStartCardsDecline(t *testing.T) {
	f := newApprovalFixture(t)
	card := f.startCard(t, "only-1")
	other, err := f.srv.ext.Attention.Create(f.asOwner, attention.New{Asker: callerOfAgent(f.chief).asker,
		Question: "Ship the ledger export tonight?", Options: []string{"tonight", declineLabel}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := withDeclineOnly(authz.WithPrincipal(context.Background(), authz.Principal{UserID: f.owner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost}))
	c := toolCaller{asker: attention.Asker{MirrorHost: "host-bravo", MirrorSession: apSession, Label: "work:1"}, mirrorWindow: "@3"}
	call := func(args string) string { return f.srv.toolAttentionAnswer(ctx, c, args) }
	id := func(n int64) string { return strconv.FormatInt(n, 10) }
	for name, args := range map[string]string{
		"an ordinary ask, with its own option named like the refusal": `{"id":` + id(other.ID) + `,"answer":"` + declineLabel + `"}`,
		"a call naming a task":          `{"task_id":` + id(1<<40) + `,"answer":"` + declineLabel + `"}`,
		"an approval of the start card": `{"id":` + id(card.ID) + `,"answer":"` + approveLabel + `"}`,
	} {
		if got := errorText(t, call(args)); got != attentionDeclineOnlyRefusal {
			t.Errorf("%s: %q; want the decline-only refusal", name, got)
		}
	}
	for _, a := range []int64{card.ID, other.ID} {
		if st, _, _, _, _ := f.askRow(t, a); st != "open" {
			t.Fatalf("ask %d is %s after refused calls; want open", a, st)
		}
	}
	if out := call(`{"id":` + id(card.ID) + `,"answer":"` + declineLabel + `"}`); !strings.Contains(out, `"status":"answered"`) {
		t.Fatalf("CONTROL: the start card's decline: %s", out)
	}
}
