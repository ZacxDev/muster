package attention

import "testing"

// TestOwnerDoorOnlyIsAnOpenOwnerCard: OwnerDoorOnly — the one predicate the
// store's owner-door refusal and the step-up gate's early refusal both read —
// holds for an OPEN owner card only: not once it is answered, cancelled or
// expired, and never for an ask that is not an owner card.
func TestOwnerDoorOnlyIsAnOpenOwnerCard(t *testing.T) {
	for _, c := range []struct {
		name string
		a    Ask
		want bool
	}{
		{"an open owner card", Ask{OwnerCard: true, Status: Open}, true},
		{"an answered owner card", Ask{OwnerCard: true, Status: Answered}, false},
		{"a cancelled owner card", Ask{OwnerCard: true, Status: Cancelled}, false},
		{"an expired owner card", Ask{OwnerCard: true, Status: Expired}, false},
		{"an open ask that is not an owner card", Ask{Status: Open}, false},
	} {
		if got := c.a.OwnerDoorOnly(); got != c.want {
			t.Errorf("%s: OwnerDoorOnly = %v, want %v", c.name, got, c.want)
		}
	}
}
