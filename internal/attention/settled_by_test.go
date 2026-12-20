package attention

import (
	"context"
	"testing"

	"github.com/ZacxDev/muster/internal/authz"
)

func via(v authz.Via) context.Context {
	return authz.WithPrincipal(context.Background(), authz.Principal{UserID: 2, Role: authz.RoleMember, Via: v})
}

// TestAnswerChannelReadsTheDoor: an answer's channel is the one its door
// marked, else the principal's door — web for a browser session, app for
// the paired phone — and none for any other principal.
func TestAnswerChannelReadsTheDoor(t *testing.T) {
	for _, c := range []struct {
		name string
		ctx  context.Context
		want string
	}{
		{"a browser session", via(authz.ViaSession), ChannelWeb},
		{"the paired phone", via(authz.ViaDevice), ChannelApp},
		{"the phone's notification button", WithAnswerChannel(via(authz.ViaDevice), ChannelShadeButton), ChannelShadeButton},
		{"a browser notification's button", WithAnswerChannel(via(authz.ViaSession), ChannelWebShade), ChannelWebShade},
		{"an agent's token", via(authz.ViaAgent), ""},
		{"the system", authz.System(context.Background()), ""},
		{"no principal", context.Background(), ""},
	} {
		if got := answerChannel(c.ctx); got != c.want {
			t.Errorf("%s: channel %q, want %q", c.name, got, c.want)
		}
	}
}

// TestCancelledByReadsTheStatementThenTheMarkThenTheDoor: a cancel is the
// statement's own actor when it knows one (superseded, the asker's key),
// else the actor its context is marked with, else the owner for the owner's
// own door, else the system; the reason is the marked one, and a reason that
// is not an identifier is dropped rather than refused.
func TestCancelledByReadsTheStatementThenTheMarkThenTheDoor(t *testing.T) {
	sys := authz.System(context.Background())
	for _, c := range []struct {
		name       string
		ctx        context.Context
		stmt       string
		by, reason string
	}{
		{"the owner's Dismiss in a browser", via(authz.ViaSession), "", CancelledByOwner, ""},
		{"the owner's Dismiss on the phone", via(authz.ViaDevice), "", CancelledByOwner, ""},
		{"a sweep", WithCancelActor(sys, "", "sweepHostJobs.func1"), "", CancelledBySystem, "sweepHostJobs.func1"},
		{"an attention principal", WithCancelActor(via(authz.ViaAttention), "", "settleNudge"), "", CancelledBySystem, "settleNudge"},
		{"the asker's tool", WithCancelActor(via(authz.ViaMirrorHost), CancelledByAsker, "attention_cancel"), "", CancelledByAsker, "attention_cancel"},
		{"a mark over the owner's door", WithCancelActor(via(authz.ViaSession), CancelledBySystem, "x"), "", CancelledBySystem, "x"},
		{"the statement over a mark", WithCancelActor(via(authz.ViaSession), CancelledByOwner, "x"), CancelledBySuperseded, CancelledBySuperseded, "x"},
		{"a reason that is not an identifier", WithCancelActor(sys, "", "two words"), "", CancelledBySystem, ""},
		{"a later mark keeps the earlier reason", WithCancelActor(WithCancelActor(sys, "", "first"), CancelledByOwner, ""), "", CancelledByOwner, "first"},
	} {
		by, reason := cancelledBy(c.ctx, c.stmt)
		if by != c.by || reason != c.reason {
			t.Errorf("%s: (%q, %q), want (%q, %q)", c.name, by, reason, c.by, c.reason)
		}
	}
	if HasCancelReason(sys) || !HasCancelReason(WithCancelActor(sys, "", "r")) {
		t.Error("HasCancelReason does not read the mark")
	}
}
