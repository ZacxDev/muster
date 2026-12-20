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
// own door, else the system.
func TestCancelledByReadsTheStatementThenTheMarkThenTheDoor(t *testing.T) {
	sys := authz.System(context.Background())
	for _, c := range []struct {
		name string
		ctx  context.Context
		stmt string
		by   string
	}{
		{"the owner's Dismiss in a browser", via(authz.ViaSession), "", CancelledByOwner},
		{"the owner's Dismiss on the phone", via(authz.ViaDevice), "", CancelledByOwner},
		{"a sweep", sys, "", CancelledBySystem},
		{"an attention principal", via(authz.ViaAttention), "", CancelledBySystem},
		{"the asker's tool", WithCancelActor(via(authz.ViaMirrorHost), CancelledByAsker), "", CancelledByAsker},
		{"a mark over the owner's door", WithCancelActor(via(authz.ViaSession), CancelledBySystem), "", CancelledBySystem},
		{"the statement over a mark", WithCancelActor(via(authz.ViaSession), CancelledByOwner), CancelledBySuperseded, CancelledBySuperseded},
	} {
		if by := cancelledBy(c.ctx, c.stmt); by != c.by {
			t.Errorf("%s: %q, want %q", c.name, by, c.by)
		}
	}
}
