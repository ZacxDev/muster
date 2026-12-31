package api

import (
	"github.com/ZacxDev/muster/internal/attention"
)

// ---------------------------------------------------------------------------
// PUSHES THAT DECIDE NOTHING ARE NOT SENT (docs/push.md "What is not pushed").
//
// A push is for a decision only the owner can make. MUSTER'S OWN ROUTING ASK
// about a plugin message nothing routed (raiseMessageAsk: a direct message or
// agent mail muster could not place in a session) is filed and listed on the
// Asks page and counted in its badge as before, and never pushed — not when
// filed (askFiled), not when its suggested replies arrive (repushAsk). Its
// answer settles the message and sends nothing to anybody, so nothing waits
// on the owner's phone. Settling it still sends the usual withdrawal
// (askSettled): a silent close, and the one that clears a notification an
// earlier release did push. One such ask is pushed all the same, by its own path and
// once: a person's direct message the chief dropped twice (pushDropped,
// dropped_messages.go).
// ---------------------------------------------------------------------------

// mustersRoutingAsk reports whether a is muster's own open question about a
// plugin message nothing routed (raiseMessageAsk, the only path that files a
// system ask with a plugin message). Its noted twin (noteMessage) is a notice
// filed closed, and pushes nothing already.
func mustersRoutingAsk(a attention.Ask) bool {
	return a.Asker.System && a.Asker.AgentID <= 0 && a.PluginMessageID > 0 && a.Kind == attention.KindAsk
}

// askPushedWhenFiled reports whether filing ask a pushes it: every ask but
// muster's own routing ask.
func askPushedWhenFiled(a attention.Ask) bool {
	return !mustersRoutingAsk(a)
}
