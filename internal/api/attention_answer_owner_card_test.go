package api

import (
	"context"
	"io"
	"log"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/attention"
	"github.com/ZacxDev/muster/internal/authz"
)

// ownerCardAttention is an attention store holding one ask, answering an MCP
// answer to it as the PG store does for an open owner card (answerSQL leaves
// it open; ownerDoorRefused names why: attention.ErrNotOwnerDoor — pinned on
// the real store by owner_card_rules_pg_test.go), and counting the cards filed.
type ownerCardAttention struct {
	attention.Store
	ask     attention.Ask
	created *int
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

// The owner card both tests use: a chief's card asking to start an agent.
const ownerCardTestID = 4242

// ownerCardTestRefusal is the refusal attention_answer gives for it, written
// out as a literal (never built from the function under test).
const ownerCardTestRefusal = `{"error":"ask 4242 is a card only your owner answers themselves, on muster's Attention view or on their phone: ` +
	`attention_answer cannot answer it, so nothing was recorded and it stays open. Tell your owner it is waiting for them there; do not call this again for it"}`

func ownerCardTestAsk(ownerCard bool) attention.Ask {
	return attention.Ask{ID: ownerCardTestID, Owner: hostOffOwner, Asker: attention.Asker{AgentID: 7, Label: "chief"},
		Question: "Start this agent?", Options: []string{"Approve and start", "Change repo", "Don't start"},
		Status: attention.Open, OwnerCard: ownerCard}
}

// TestAttentionAnswerToAnOwnerCardSaysWhy: attention_answer to an open owner
// card — refused by the store (ErrNotOwnerDoor), the card left open — answers
// with that reason, never the default "the answer could not be recorded",
// which reads as a fault to retry. A regression test: at the base it fell
// through to the default branch.
func TestAttentionAnswerToAnOwnerCardSaysWhy(t *testing.T) {
	s := New(nil, AuthConfig{UIPassword: testUIPassword, HookToken: testHookToken}, log.New(io.Discard, "", 0))
	created := 0
	s.UseExtensions(Extensions{Attention: ownerCardAttention{ask: ownerCardTestAsk(true), created: &created}})
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: hostOffOwner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"}}
	out := s.toolAttentionAnswer(ctx, c, `{"id": 4242, "answer": "Approve and start"}`)
	if out != ownerCardTestRefusal {
		t.Fatalf("attention_answer to an owner card = %s\nwant %s", out, ownerCardTestRefusal)
	}
}

// TestTheStepUpGateFilesNoCardForAnOwnerCardAnswer: on a machine the gate
// covers, an attention_answer to an open owner card is refused at once and
// files NO confirmation card — the owner is never asked to confirm a call the
// store could only refuse. The control: the same call to an ordinary open ask
// files one. A regression test: at the base the gate filed a card for it.
func TestTheStepUpGateFilesNoCardForAnOwnerCardAnswer(t *testing.T) {
	ctx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: hostOffOwner, Role: authz.RoleAdmin, Via: authz.ViaMirrorHost})
	c := toolCaller{asker: attention.Asker{MirrorHost: hostOffHost, MirrorSession: "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d"}}
	for _, tc := range []struct {
		name      string
		ownerCard bool
		args      string
		wantCards int
		wantOut   string
	}{
		{"an owner card, by id", true, `{"id": 4242, "answer": "Approve and start"}`, 0, ownerCardTestRefusal},
		{"control: an ordinary ask", false, `{"id": 4242, "answer": "Approve and start"}`, 1, "awaiting_owner_confirmation"},
	} {
		r := newHostOfficerRig(t, false)
		created := 0
		ext := r.s.ext
		ext.Attention = ownerCardAttention{ask: ownerCardTestAsk(tc.ownerCard), created: &created}
		r.s.UseExtensions(ext)
		out, ok := r.s.hostStepUpGate(ctx, hostOffHost, c, attentionAnswerTool, tc.args)
		if !ok {
			t.Fatalf("%s: not the gate's", tc.name)
		}
		if created != tc.wantCards {
			t.Errorf("%s: %d confirmation card(s) filed, want %d (%s)", tc.name, created, tc.wantCards, out)
		}
		if !strings.Contains(out, tc.wantOut) {
			t.Errorf("%s: the gate answered %s\nwant it to contain %s", tc.name, out, tc.wantOut)
		}
	}
}
