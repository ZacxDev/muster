package push

import "slices"

// Caps is what a paired phone's app says it can show (migration 0236,
// push_subscriptions.capabilities): the capabilities its PUT /api/device/push
// registration advertised. A browser subscription, and a phone whose app
// predates the field, has none.
//
// 🔴 A CAPABILITY ONLY EVER WIDENS WHAT MUSTER OFFERS A PHONE THAT SAID SO.
// An app that advertises nothing keeps today's behaviour, and an unknown
// capability string is dropped at the door (ParseCaps), never stored: a
// phone cannot claim something this server does not know it can do.
type Caps uint32

// The capabilities a phone may advertise, and their wire names
// (capabilityNames). docs/push.md "Paired phones (payload v2)" lists them.
const (
	// CapDraftMedia: the app draws an officer draft's phone decision card in
	// full — it fetches the draft's whole text and its one image from
	// GET /api/device/decisions/{id} (internal/api phone_draft_content.go),
	// checks both against the hashes the push names (PayloadV2.Draft), draws
	// them, and signs those hashes with an Approve (the answer's `shown`).
	CapDraftMedia Caps = 1 << iota
	// CapStatus: the app takes the silent `status` push (SendStatus) — it reads
	// GET /api/device/state again and draws nothing. Asked of EACH phone, never
	// of all an owner's together (AllNativeHave): the signal carries nothing a
	// less capable phone could show.
	CapStatus
)

// capabilityNames is the one table of wire names.
var capabilityNames = map[Caps]string{
	CapDraftMedia: "draft_media",
	CapStatus:     "status-v1",
}

// MaxCapabilities bounds how many names a registration may send: more than
// the table holds is a malformed body, not a list to scan.
const MaxCapabilities = 16

// ParseCaps is the known capabilities among names; unknown names are
// dropped. ok is false for a list longer than MaxCapabilities.
func ParseCaps(names []string) (c Caps, ok bool) {
	if len(names) > MaxCapabilities {
		return 0, false
	}
	for _, n := range names {
		for bit, name := range capabilityNames {
			if n == name {
				c |= bit
			}
		}
	}
	return c, true
}

// Has reports whether c holds every capability in want.
func (c Caps) Has(want Caps) bool { return want != 0 && c&want == want }

// Names is c's wire names, sorted: what the column stores.
func (c Caps) Names() []string {
	out := []string{}
	for bit, name := range capabilityNames {
		if c&bit != 0 {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// AllNativeHave reports whether devs holds at least one paired phone and
// every paired phone among them has want. Browser devices are not asked:
// they are sent the browser payload, which never carries a phone's buttons'
// extras. 🔴 ONE PHONE WITHOUT IT IS FALSE: every native device of an owner
// gets the same payload v2, so muster offers what the LEAST capable phone
// can show.
func AllNativeHave(devs []Device, want Caps) bool {
	n := 0
	for _, d := range devs {
		if d.Kind != KindAndroid {
			continue
		}
		if !d.Caps.Has(want) {
			return false
		}
		n++
	}
	return n > 0
}
