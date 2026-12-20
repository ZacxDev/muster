package attention

import (
	"context"
)

// WHERE AN ANSWER CAME FROM, AND WHO WITHDREW AN ASK (migration 0255;
// docs/push.md "What is recorded").
//
// answered_channel is finer than answered_via (0034, 0092), which is left
// as it was: it tells a signed button on the phone's notification from the
// phone's app, and a browser notification's own button from the ask's page.
// cancelled_by says who withdrew a cancelled ask. Neither is ever text an asker or the owner wrote.

// The answer channels (attention_asks.answered_channel, 0255's CHECK).
const (
	// ChannelShadeButton: a signed button on the paired phone's notification
	// (POST /api/device/actions/attention/asks/{id}/answer).
	ChannelShadeButton = "shade_button"
	// ChannelApp: the paired phone's app itself — a draft card it drew in
	// full before its signed Approve, or any device answer not marked as a
	// notification's button.
	ChannelApp = "app"
	// ChannelWeb: a signed-in browser session (the Android app's web view is
	// one) answering on the ask itself.
	ChannelWeb = "web"
	// ChannelWebShade: a browser notification's own answer button (the
	// service worker's post, X-Muster-Push-Answer).
	ChannelWebShade = "web_shade"
	// ChannelMCP: attention_answer from a mirrored session.
	ChannelMCP = "mcp"
	// ChannelInSession: the owner wrote to the asker directly.
	ChannelInSession = "in_session"
)

// answerChannelKey carries an answer's channel when its door knows better
// than the principal (WithAnswerChannel).
type answerChannelKey struct{}

// WithAnswerChannel marks ctx's answer as given through ch: the doors that
// know it set it (the phone's signed notification action, the browser
// notification's button). Any other answer's channel is read from its
// principal (answerChannel).
func WithAnswerChannel(ctx context.Context, ch string) context.Context {
	return context.WithValue(ctx, answerChannelKey{}, ch)
}

// answerChannel is the channel Answer records: the one its door marked, else
// the principal's door — ChannelWeb for a browser session, ChannelApp for the
// paired phone — and "" (NULL) for anything else. THE one mapping.
func answerChannel(ctx context.Context) string {
	if ch, ok := ctx.Value(answerChannelKey{}).(string); ok && ch != "" {
		return ch
	}
	switch answerVia(ctx) {
	case ViaBrowser:
		return ChannelWeb
	case ViaDevice:
		return ChannelApp
	}
	return ""
}

// Who withdrew a cancelled ask (attention_asks.cancelled_by, 0255's CHECK).
const (
	// CancelledByOwner: the owner, through one of their own doors (the Asks
	// page's Dismiss, the phone's), or muster acting on the owner's own
	// request.
	CancelledByOwner = "owner"
	// CancelledByAsker: the asker withdrew it (attention_cancel, or its key).
	CancelledByAsker = "asker"
	// CancelledBySuperseded: the asker asked again about the same subject
	// (WithdrawAbout).
	CancelledBySuperseded = "superseded"
	// CancelledBySystem: muster's own sweeps and settlements.
	CancelledBySystem = "system"
)

// cancelActorKey carries who a cancel is by (WithCancelActor).
type cancelActorKey struct{}

// WithCancelActor marks ctx's cancel as by (one of the CancelledBy
// constants): the doors that know it set it (the Asks page's and the
// phone's Dismiss, attention_cancel). Any other cancel's actor is read from
// its principal (cancelledBy).
func WithCancelActor(ctx context.Context, by string) context.Context {
	return context.WithValue(ctx, cancelActorKey{}, by)
}

// cancelledBy is who a cancel under ctx is recorded as: stmt when the
// store's statement itself knows it (WithdrawAbout's superseded,
// CancelByToken's asker), else the actor ctx is marked with
// (WithCancelActor), else the owner when ctx is one of the owner's own doors
// (answerVia), else the system.
func cancelledBy(ctx context.Context, stmt string) string {
	if stmt != "" {
		return stmt
	}
	if by, _ := ctx.Value(cancelActorKey{}).(string); by != "" {
		return by
	}
	if answerVia(ctx) != "" {
		return CancelledByOwner
	}
	return CancelledBySystem
}
