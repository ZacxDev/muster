package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// TestALapseReadSendsBackAtMostFivePerOwner: one read of the items due to
// lapse lapses at most FIVE of one owner's items — the rest stay due for the
// next read — while another owner's are lapsed in the same read. A candidate
// that did not lapse (stale, or an error) does not count toward the five.
// Counts pinned literally.
// RED at 84197d5a3: lapsesCapped does not exist (every due item lapsed in
// one read).
func TestALapseReadSendsBackAtMostFivePerOwner(t *testing.T) {
	var tried []int64
	step := lapsesCapped(func(c builtin.LapseCandidate) builtin.Lapsed {
		tried = append(tried, c.Item)
		if c.Item == 102 {
			return builtin.LapseStale // answered meanwhile: not counted
		}
		return builtin.LapseReopened
	})
	for i := int64(101); i <= 109; i++ {
		step(builtin.LapseCandidate{Owner: 1, Item: i})
		if i == 103 {
			step(builtin.LapseCandidate{Owner: 2, Item: 201})
		}
	}
	for i := int64(202); i <= 207; i++ {
		step(builtin.LapseCandidate{Owner: 2, Item: i})
	}
	want := []int64{101, 102, 103, 201, 104, 105, 106, 202, 203, 204, 205}
	if len(tried) != len(want) {
		t.Fatalf("lapsed %v, want %v", tried, want)
	}
	for i := range want {
		if tried[i] != want[i] {
			t.Fatalf("lapsed %v, want %v", tried, want)
		}
	}
	if officerLapsesPerOwner != 5 {
		t.Fatalf("officerLapsesPerOwner = %d, want 5", officerLapsesPerOwner)
	}
}
