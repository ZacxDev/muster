package builtin

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestDraftEndEscalationWhyIsFixed: the unconfirmed draft's escalation asks
// whether the post went out, with the draft as its reference, and a FIXED
// plain why — never the item's summary (Ended), which names the draft's id
// and, for the one escalating end, runs past the 200-character bound. A
// short Ended is the case that tells the two apart.
func TestDraftEndEscalationWhyIsFixed(t *testing.T) {
	const why = "Its plugin picked the post up but never said whether it went out, so muster cannot tell if it is live."
	long := "Draft 5 may have been posted: its plugin collected it and reported no result before its lease lapsed, " +
		"so it is unconfirmed. muster will not offer it again and the officer is not asked to redraft it, which could post it twice. Check X for it."
	for name, ended := range map[string]string{"short": "draft 5 expired, not posted.", "unconfirmed": long, "none": ""} {
		got := draftEndEscalation(DraftEnd{Draft: 5, Ended: ended})
		want := officers.EscalationAsk{Question: "Did this post go out? Check the venue and tell your officer.", Why: why,
			Options: []string{"It went out", "It did not go out"}, Refs: []askref.Ref{{Kind: askref.KindDraft, ID: 5}}}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v\nwant %+v", name, got, want)
		}
		if strings.Contains(got.Why, "5") {
			t.Errorf("%s: the why names the draft's id: %q", name, got.Why)
		}
	}
}
