package api

import (
	"context"
	"io"
	"log"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/notes"
	"github.com/ZacxDev/muster/internal/plugins"
)

// relayTaskRoute for an answer the owner's switch let through with no card
// (plugins.Route.AnsweredUnconfirmed), with no database: the task the route
// carries is (or is not) a REFERENCE by the time the relay runs. The same
// relay through Postgres and the sweep is
// TestAnUnconfirmedAnswerIsNeverQueuedUpstreamWhenItsTaskBecameAReference.

// refFlipNotes is a notes.Store for task 7301: a reference when ref, else
// local. It counts the upstream writes queued and the comments written
// locally.
type refFlipNotes struct {
	notes.Store
	ref             bool
	enqueued, added *int
}

func (n refFlipNotes) Get(_ context.Context, id int64) (notes.Note, error) {
	out := notes.Note{ID: id, Title: "the export"}
	if n.ref {
		out.Ref = &notes.Reference{Key: "tracker:KEY-73", PluginID: 51}
	}
	return out, nil
}

func (n refFlipNotes) EnqueueRefWrite(_ context.Context, w notes.RefWrite) (notes.RefWrite, bool, error) {
	if !n.ref {
		return notes.RefWrite{}, false, notes.ErrNotReference
	}
	*n.enqueued++
	w.ID, w.PluginID = 1, 51
	return w, true, nil
}

func (n refFlipNotes) AddCommentOnce(context.Context, notes.Comment) (bool, error) {
	*n.added++
	return true, nil
}

// finishingRoutes finishes any task route as relayed.
type finishingRoutes struct{ plugins.RouteStore }

func (finishingRoutes) FinishTaskRoute(_ context.Context, id string) (plugins.Route, error) {
	return plugins.Route{RouteID: id, State: plugins.RouteRelayed}, nil
}

// cardAttention records the asks filed.
type cardAttention struct {
	attention.Store
	filed *[]attention.New
}

func (a cardAttention) Create(_ context.Context, n attention.New) (attention.Ask, error) {
	*a.filed = append(*a.filed, n)
	return attention.Ask{ID: int64(800 + len(*a.filed)), Owner: 7302, Question: "q", Status: attention.Open}, nil
}

// relayCase runs relayTaskRoute once for a task route marked or not, on a
// task that is a reference or not, and returns the upstream writes queued,
// the local comments written and the cards filed.
func relayCase(t *testing.T, marked, ref bool) (enqueued, added int, cards []attention.New) {
	t.Helper()
	var filed []attention.New
	s := New(nil, AuthConfig{}, log.New(io.Discard, "", 0))
	s.UseExtensions(Extensions{Notes: refFlipNotes{ref: ref, enqueued: &enqueued, added: &added}, Routes: finishingRoutes{},
		Attention: cardAttention{filed: &filed}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 7302, Role: authz.RoleMember, Via: authz.ViaRoute})
	r := plugins.Route{RouteID: "rt_bbbbbbbbbbbbbbbbbbbbbb01", OwnerID: 7302, TaskID: 7301, State: plugins.RouteAnswered,
		TargetKind: plugins.RouteTargetMirror, TargetKey: "9d8c7b6a-5f4e-4d3c-a2b1-0f9e8d7c6b5a", TargetHost: "wren-host",
		ReplyBody: "The export runs again.", AnsweredUnconfirmed: marked}
	if _, err := s.relayTaskRoute(ctx, r); err != nil {
		t.Fatalf("relay (marked %v, reference %v): %v", marked, ref, err)
	}
	return enqueued, added, filed
}

// TestAnUnconfirmedAnswerIsKeptLocalAndCardedOnAReference: marked and the
// task now a reference — nothing is queued upstream, the answer is written
// in muster, and ONE card (route_answer_upstream) asks the owner. The
// controls through the same relay: unmarked on a reference queues it
// upstream (the count can move) and files no card; marked on a local task
// writes it locally and files no card.
func TestAnUnconfirmedAnswerIsKeptLocalAndCardedOnAReference(t *testing.T) {
	enq, added, cards := relayCase(t, true, true)
	if enq != 0 || added != 1 {
		t.Fatalf("an unconfirmed answer on a reference: %d queued upstream, %d written locally; want 0 and 1", enq, added)
	}
	if len(cards) != 1 || cards[0].StepUp == nil || cards[0].StepUp.Tool != "route_answer_upstream" ||
		cards[0].StepUp.Preview != "The export runs again." {
		t.Fatalf("an unconfirmed answer on a reference filed %+v, want one card to send it upstream", cards)
	}

	if enq, added, cards := relayCase(t, false, true); enq != 1 || added != 0 || len(cards) != 0 {
		t.Fatalf("CONTROL: a confirmed answer on a reference: %d queued, %d local, %d card(s); want 1, 0, 0", enq, added, len(cards))
	}
	if enq, added, cards := relayCase(t, true, false); enq != 0 || added != 1 || len(cards) != 0 {
		t.Fatalf("an unconfirmed answer on a local task: %d queued, %d local, %d card(s); want 0, 1, 0", enq, added, len(cards))
	}
}
