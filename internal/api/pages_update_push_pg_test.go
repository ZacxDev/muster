package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/push"
)

// TestAPageVersionPushesItsOwnerNothing: page_update publishes each version
// and pushes nothing — from one agent past what was its cap, from a mirrored
// session, and after the old cap's window — while page_create's "Page ready"
// (the CONTROL) is pushed once per page and not repeated by any update. A
// version the owner's own script publishes with notify still pushes
// (TestAPersonalTokenPublishesTheCurrentVersionQuietly).
//
// 🔴 REGRESSION TEST: at the base each version pushed "Page updated", up to
// the sender's cap.
func TestAPageVersionPushesItsOwnerNothing(t *testing.T) {
	f := newPageFixture(t)
	store, pusher := &memPush{}, &payloadPusher{}
	f.srv.ext.Push = push.NewService(store, pusher, push.VAPIDConfig{PublicKey: "k"}, log.New(io.Discard, "", 0))
	now := time.Unix(5_000_000, 0)
	f.srv.now = func() time.Time { return now }
	dev := ep("page-owner")
	claim(t, store, f.owner, dev)
	tagged := func(tag string) []push.Payload {
		f.srv.WaitForPushes()
		var out []push.Payload
		for _, p := range pusher.to(dev) {
			if p.Tag == tag {
				out = append(out, p)
			}
		}
		return out
	}
	update := func(c toolCaller, ctx context.Context, id int64, text string) map[string]any {
		return f.toolAs(t, ctx, c, pageUpdateTool, map[string]any{"page_id": id, "blocks": json.RawMessage(`[{"type":"markdown","text":"` + text + `"}]`)})
	}

	id := f.create(t, f.agent, "Launch plan", `[{"type":"markdown","text":"v1"}]`)
	sid := strconv.FormatInt(id, 10)
	agentCtx := f.as(f.owner, authz.ViaAgent)
	for v := 2; v <= notifySenderBurst+2; v++ {
		if out := update(callerOfAgent(f.agent), agentCtx, id, "v"+strconv.Itoa(v)); pnum(out["version"]) != int64(v) {
			t.Fatalf("page_update v%d: %v", v, out)
		}
	}
	if got := tagged("page-" + sid + "-updated"); len(got) != 0 {
		t.Fatalf("%d update pushes from one agent; want none: %+v", len(got), got)
	}
	if ready := tagged("page-" + sid + "-ready"); len(ready) != 1 {
		t.Fatalf("CONTROL: page_create's push: %d; want 1", len(ready))
	}

	// A mirrored session's page: its create pushes, its update does not.
	mc := mirrorCaller("host-echo", "sess-1")
	mctx := f.as(f.owner, authz.ViaMirrorHost)
	mp := f.toolAs(t, mctx, mc, pageCreateTool, map[string]any{"title": "Session page", "blocks": json.RawMessage(`[{"type":"markdown","text":"a"}]`)})
	mid := strconv.FormatInt(pnum(mp["page_id"]), 10)
	update(mc, mctx, pnum(mp["page_id"]), "b")
	if len(tagged("page-"+mid+"-updated")) != 0 || len(tagged("page-"+mid+"-ready")) != 1 {
		t.Fatal("a mirrored session's page: want its one \"Page ready\" and no update push")
	}

	// Past the old cap's window: still nothing.
	now = now.Add(notifySenderWindow)
	update(callerOfAgent(f.agent), agentCtx, id, "rolled")
	if n := len(tagged("page-" + sid + "-updated")); n != 0 {
		t.Fatalf("after the window %d update pushes; want none", n)
	}
}
