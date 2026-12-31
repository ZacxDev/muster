package askattach

import "testing"

// TestCapSizeSaysTheCap: a cap set below one MiB is not "0 MiB", and one
// between two whole numbers of MiB is not rounded down to the lower.
func TestCapSizeSaysTheCap(t *testing.T) {
	for n, want := range map[int64]string{
		500 << 10:  "500 KiB",
		1 << 20:    "1 MiB",
		1536 << 10: "1.5 MiB",
		250 << 20:  "250 MiB",
		2 << 30:    "2 GiB",
	} {
		if got := CapSize(n); got != want {
			t.Errorf("CapSize(%d) = %q, want %q", n, got, want)
		}
	}
}
