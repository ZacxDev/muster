package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers"
	"github.com/ZacxDev/muster/internal/plugins"
)

// followWithProject files a follow of handle naming project p ("" for none)
// — engaged first, its item claimed and the follow filed for it — and checks
// it sendable: the draft id.
func (w *outboundWorld) followWithProject(handle, p string) int64 {
	w.t.Helper()
	_, out := w.engagement(handle, "reply", "r-"+handle, "nice work")
	item := int64(out["item_id"].(float64))
	if got := w.srv.dispatchAgentTool(w.ctx, w.agent, officers.ToolClaim, `{"item_id":"`+strconv.FormatInt(item, 10)+`"}`); isToolErr(got) {
		w.t.Fatalf("claim %d: %s", item, got)
	}
	args := map[string]any{"target": map[string]any{"kind": "follow", "handle": handle}, "because_ref": "r-" + handle,
		"reason": "builder, engaged twice", "item_id": strconv.FormatInt(item, 10)}
	if p != "" {
		args["project"] = p
	}
	id, res := w.outreach(args)
	if id == 0 {
		w.t.Fatalf("follow %s: %s", handle, res)
	}
	if rec := w.check(w.tok, id, true, ""); rec.Code != http.StatusOK {
		w.t.Fatalf("check: %d %s", rec.Code, rec.Body)
	}
	return id
}

// TestTheBatchStepUpCardReadsItsProjectsFromTheStore: the step-up card's
// projects line read through the real store, row-level security on, as the
// batch's owner: the projects of the entries the call sends, in the batch's
// order, "no project" last — and only those sent (an unsent entry's project
// is not on it). Read as ANOTHER user, row-level security hides the batch
// and the card says it could not be read, never a blank. The lines are
// written out, never derived.
func TestTheBatchStepUpCardReadsItsProjectsFromTheStore(t *testing.T) {
	w := newOutboundWorld(t, true)
	a := w.followWithProject("gil", draftProject)
	b := w.followWithProject("hal", "")
	c := w.followWithProject("ivo", tOtherProject)
	d := w.followWithProject("jun", "example-unsent-9")
	batch := plugins.BatchID(1, builtinOfficerID, w.draft(a).CreatedAt.UTC().Format("2006-01-02"))
	args := func(send ...int64) string {
		raw, _ := json.Marshal(map[string]any{"batch_id": batch, "approve_ids": send})
		return string(raw)
	}
	if got, want := w.srv.stepUpBatchProjects(w.ctx, args(a, b, c)), "example-launch-7, example-store-2, no project"; got != want {
		t.Errorf("the owner's card: projects line %q; want %q", got, want)
	}
	if got, want := w.srv.stepUpBatchProjects(w.ctx, args(c, d)), "example-store-2, example-unsent-9"; got != want {
		t.Errorf("the owner's card sending two: projects line %q; want %q", got, want)
	}
	other := authz.WithPrincipal(context.Background(), authz.Principal{UserID: w.other, Role: authz.RoleMember, Via: authz.ViaSession})
	if got, want := w.srv.stepUpBatchProjects(other, args(a, b, c)), "could not be read — check the Drafts tab"; got != want {
		t.Errorf("another user's card: projects line %q; want %q", got, want)
	}
}
