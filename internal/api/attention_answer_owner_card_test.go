package api

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/plugins"
)

// ownerCardAttention is an attention store holding one ask, answering an MCP
// answer to it as the PG store does for an open owner card (answerSQL leaves
// it open; ownerDoorRefused names why: attention.ErrNotOwnerDoor — pinned on
// the real store by owner_card_rules_pg_test.go), and counting the cards filed
// and the asks withdrawn.
type ownerCardAttention struct {
	attention.Store
	ask       attention.Ask
	created   *int
	cancelled *int
}

func (f ownerCardAttention) Get(_ context.Context, id int64) (attention.Ask, error) {
	if id != f.ask.ID {
		return attention.Ask{}, attention.ErrNotFound
	}
	return f.ask, nil
}

func (f ownerCardAttention) AnswerFromSession(_ context.Context, id int64, _, _, _ string) (attention.Ask, error) {
	if id != f.ask.ID {
		return attention.Ask{}, attention.ErrNotFound
	}
	if f.ask.OwnerDoorOnly() {
		return f.ask, attention.ErrNotOwnerDoor
	}
	a := f.ask
	a.Status = attention.Answered
	return a, nil
}

func (f ownerCardAttention) Create(_ context.Context, n attention.New) (attention.Ask, error) {
	*f.created++
	return attention.Ask{ID: 9001, Owner: hostOffOwner, Asker: n.Asker, Options: n.Options, Status: attention.Open}, nil
}

func (f ownerCardAttention) Cancel(_ context.Context, id int64) (attention.Ask, error) {
	if id != f.ask.ID {
		return attention.Ask{}, attention.ErrNotFound
	}
	*f.cancelled++
	a := f.ask
	a.Status = attention.Cancelled
	return a, nil
}

// lapsedHoldDispatches is a dispatch store whose only card hold — ask
// ownerCardTestID's — lapsed unused, and that records no host dispatch (so
// no caller is a session muster started for the chief).
type lapsedHoldDispatches struct {
	plugins.DispatchStore
	hostDispatchStore
}

func (lapsedHoldDispatches) CardHoldByAsk(_ context.Context, id int64) (plugins.DispatchHold, error) {
	if id != ownerCardTestID {
		return plugins.DispatchHold{}, plugins.ErrHoldNotFound
	}
	return plugins.DispatchHold{ID: "h4242", Expired: true, Detail: json.RawMessage(`{"ask_id":4242,"request_key":"rk-4242"}`)}, nil
}

func (lapsedHoldDispatches) HostDispatchForSession(context.Context, string, string) (plugins.HostDispatch, error) {
	return plugins.HostDispatch{}, plugins.ErrHostDispatchNotFound
}

func (lapsedHoldDispatches) OpenHostDispatchesOnHost(context.Context, string) ([]plugins.HostDispatch, error) {
	return nil, nil
}

// The owner card the tests use: a chief's card asking to start an agent.
const ownerCardTestID = 4242

// ownerCardTestRefusal is the refusal attention_answer gives for it, written
// out as a literal (never built from the function under test).
const ownerCardTestRefusal = `{"error":"ask 4242 is a card only your owner answers themselves, on muster's Attention view or on their phone: ` +
	`attention_answer cannot answer it, so nothing was recorded and it stays open. Tell your owner it is waiting for them there; do not call this again for it"}`

// ownerCardTestLapsed is the refusal for it once its dispatch hold lapsed
// (hold_lapse.go's holdLapsedAnswer), written out as a literal.
const ownerCardTestLapsed = `{"error":"This request expired; ask your chief again."}`

const ownerCardTestSession = "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"

func ownerCardTestAsk(ownerCard bool) attention.Ask {
	return attention.Ask{ID: ownerCardTestID, Owner: hostOffOwner, Asker: attention.Asker{AgentID: 7, Label: "chief"},
		Question: "Start this agent?", Options: []string{"Approve and start", "Change repo", "Don't start"},
		Status: attention.Open, OwnerCard: ownerCard}
}

func ownerCardTestCtx() context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: hostOffOwner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
}

// TestAttentionAnswerToAnOwnerCardSaysWhy: attention_answer to an open owner
// card — refused by the store (ErrNotOwnerDoor), the card left open — answers
// with that reason, never the default "the answer could not be recorded",
// which reads as a fault to retry. A regression test: at the base it fell
// through to the default branch.
func TestAttentionAnswerToAnOwnerCardSaysWhy(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	created, cancelled := 0, 0
	s.UseExtensions(Extensions{Attention: ownerCardAttention{ask: ownerCardTestAsk(true), created: &created, cancelled: &cancelled}})
	c := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: ownerCardTestSession}}
	out := s.toolAttentionAnswer(ownerCardTestCtx(), c, `{"id": 4242, "answer": "Approve and start"}`)
	if out != ownerCardTestRefusal {
		t.Fatalf("attention_answer to an owner card = %s\nwant %s", out, ownerCardTestRefusal)
	}
}

// TestTheStepUpGateFilesNoCardForAnOwnerCardAnswer: on a machine the gate
// covers, an attention_answer to an open owner card is refused at once and
// files NO confirmation card — the owner is never asked to confirm a call that
// could only be refused; a card whose dispatch hold LAPSED gets the answer
// path's own lapse rule instead (withdrawn, "this request expired"), not the
// "stays open" refusal. On a machine the gate does NOT cover, the call is not
// the gate's at all (the tool answers it). The control: the same call to an
// ordinary open ask on a covered machine files one card. A regression test: at
// the base the gate filed a card for an owner card.
func TestTheStepUpGateFilesNoCardForAnOwnerCardAnswer(t *testing.T) {
	c := func(host string) toolCaller {
		return toolCaller{asker: attention.Asker{MirrorHost: host, MirrorSession: ownerCardTestSession}}
	}
	args := `{"id": 4242, "answer": "Approve and start"}`
	for _, tc := range []struct {
		name          string
		host          string
		ownerCard     bool
		lapsed        bool
		wantGated     bool
		wantCards     int
		wantCancelled int
		wantOut       string
	}{
		{"an owner card on a covered machine", hostOffHost, true, false, true, 0, 0, ownerCardTestRefusal},
		{"an owner card whose hold lapsed, on a covered machine", hostOffHost, true, true, true, 0, 1, ownerCardTestLapsed},
		{"an owner card on an uncovered machine", hostOffOther, true, false, false, 0, 0, ""},
		{"control: an ordinary ask on a covered machine", hostOffHost, false, false, true, 1, 0, "awaiting_owner_confirmation"},
	} {
		r := newHostOfficerRig(t, false)
		// hostOffOther runs no host officer; it also starts no agents for the
		// chief (as TestTheStepUpGateSparesAMachineWithNoHostOfficer sets it),
		// so the gate does not cover it.
		r.m.mu.Lock()
		for i := range r.m.hosts {
			if r.m.hosts[i].Host == hostOffOther {
				r.m.hosts[i].AgentSpawn = nil
			}
		}
		r.m.mu.Unlock()
		created, cancelled := 0, 0
		ext := r.s.ext
		ext.Attention = ownerCardAttention{ask: ownerCardTestAsk(tc.ownerCard), created: &created, cancelled: &cancelled}
		if tc.lapsed {
			ext.ChiefDispatch = lapsedHoldDispatches{}
		}
		r.s.UseExtensions(ext)
		out, ok := r.s.hostStepUpGate(ownerCardTestCtx(), tc.host, c(tc.host), attentionAnswerTool, args)
		if ok != tc.wantGated {
			t.Errorf("%s: taken by the gate = %v, want %v (%s)", tc.name, ok, tc.wantGated, out)
		}
		if created != tc.wantCards {
			t.Errorf("%s: %d confirmation card(s) filed, want %d (%s)", tc.name, created, tc.wantCards, out)
		}
		if cancelled != tc.wantCancelled {
			t.Errorf("%s: %d ask(s) withdrawn, want %d (%s)", tc.name, cancelled, tc.wantCancelled, out)
		}
		switch {
		case tc.wantOut == "" && out != "":
			t.Errorf("%s: the gate answered %s, want nothing", tc.name, out)
		case tc.wantOut == ownerCardTestRefusal || tc.wantOut == ownerCardTestLapsed:
			if out != tc.wantOut {
				t.Errorf("%s: the gate answered %s\nwant %s", tc.name, out, tc.wantOut)
			}
		case !strings.Contains(out, tc.wantOut):
			t.Errorf("%s: the gate answered %s\nwant it to contain %s", tc.name, out, tc.wantOut)
		}
	}
}

// TestTheOwnerCardRefusalIsOnlyForACallerTheToolTakes: a caller the tool
// refuses for ANOTHER reason (here: a window muster cannot find in its host's
// listing, ownerAuthorityUnknown) is never answered with the owner-card
// sentence by the gate — the gate files its card as for any other call — and
// the tool answers it with its own refusal.
func TestTheOwnerCardRefusalIsOnlyForACallerTheToolTakes(t *testing.T) {
	r := newHostOfficerRig(t, false)
	created, cancelled := 0, 0
	ext := r.s.ext
	ext.Attention = ownerCardAttention{ask: ownerCardTestAsk(true), created: &created, cancelled: &cancelled}
	r.s.UseExtensions(ext)
	c := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: ownerCardTestSession}, mirrorWindow: "@no-such-window"}
	args := `{"id": 4242, "answer": "Approve and start"}`
	if why := r.s.ownersOwnSession(ownerCardTestCtx(), c); why != ownerAuthorityUnknown {
		t.Fatalf("precondition: the caller is refused %q, want ownerAuthorityUnknown", why)
	}
	out, ok := r.s.hostStepUpGate(ownerCardTestCtx(), hostOffHost, c, attentionAnswerTool, args)
	if !ok || out == ownerCardTestRefusal || created != 1 {
		t.Fatalf("the gate on a caller the tool refuses otherwise: %v %d card(s) %s; want its card, not the owner-card refusal", ok, created, out)
	}
	want := `{"error":"this tool acts with your owner's authority, and muster could not find your window in your host's listing to check that you are not a session it started for the chief; try again"}`
	if got := r.s.toolAttentionAnswer(ownerCardTestCtx(), c, args); got != want {
		t.Fatalf("the tool on that caller = %s\nwant %s", got, want)
	}
}
