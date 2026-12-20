package push

import (
	"testing"
)

// TestOpAndLedgerKind pins the two enumerations the push log reads: Op from the payload's own fields, LedgerKind always in Kinds or "".
func TestOpAndLedgerKind(t *testing.T) {
	for _, c := range []struct {
		p    Payload
		op   string
		kind Kind
	}{
		{Payload{Type: "attention", Kind: KindAsk}, OpSend, KindAsk},
		{Payload{Type: "attention", Kind: KindAsk, Update: true}, OpUpdate, KindAsk},
		{Payload{Type: "attention", Kind: KindSession, Silent: true}, OpSend, KindSession},
		{Payload{Type: TypeResolved, Update: true, Kind: KindTask}, OpWithdraw, KindWithdraw},
		{Payload{Type: "notify"}, OpSend, ""},
		{Payload{Type: "notify", Kind: Kind("bogus")}, OpSend, ""},
	} {
		if got := c.p.Op(); got != c.op {
			t.Errorf("%+v: Op %q, want %q", c.p, got, c.op)
		}
		if got := LedgerKind(c.p); got != c.kind {
			t.Errorf("%+v: LedgerKind %q, want %q", c.p, got, c.kind)
		}
	}
}

// TestOpenKeys: a fresh key has the shape the URL check and the column's
// CHECK accept, two are different, and the check refuses near-misses.
func TestOpenKeys(t *testing.T) {
	a, err := NewOpenKey()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := NewOpenKey()
	if !ValidOpenKey(a) || !ValidOpenKey(b) || a == b {
		t.Fatalf("keys %q %q", a, b)
	}
	for _, bad := range []string{"", a[:OpenKeyLen-1], a + "x", "abcdefghijklmno=", "abcdefghijklmn/p", "abcdefghijklmn p"} {
		if ValidOpenKey(bad) {
			t.Errorf("ValidOpenKey(%q) = true", bad)
		}
	}
}
