package attention

import (
	"reflect"
	"testing"

	"github.com/ZacxDev/muster/internal/askref"
)

// officerAsk files, as uid, an officer's ask raised from item own that
// references items refs.
func officerAsk(t *testing.T, s *PGStore, uid, own int64, refs ...int64) Ask {
	t.Helper()
	var rs []askref.Ref
	for _, id := range refs {
		rs = append(rs, askref.Ref{Kind: askref.KindItem, ID: id})
	}
	return mustAsk(t, s, uid, New{Asker: Asker{System: true, Label: "officer marketing:example"}, Question: "Post it?",
		Context: &ItemContext{Officer: "marketing:example", ItemID: own, Kind: "plugin.plan", Subject: "plugin:8:plan"}, Refs: rs})
}

// TestAnOfficersAskFollowsTheEarlierAskAboutItsItems: the rule
// (follows.go), on the chain an officer leaves — an ask about 748 that
// references 711, then one about 796 that references 748, then one about 800
// that references 796 — each follows the one before it and the first follows
// none. Distractors that must never be named: another owner's ask about 796
// filed between them (row-level security, and the owner check), a plain
// session's ask, and a LATER ask about the same item (only an older ask is
// followed). Red at origin/main: FollowedAsks does not exist there.
func TestAnOfficersAskFollowsTheEarlierAskAboutItsItems(t *testing.T) {
	s, _, _ := pgStore(t)
	first := officerAsk(t, s, 2, 748, 748, 711)
	second := officerAsk(t, s, 2, 796, 796, 748)
	officerAsk(t, s, 3, 796, 796) // another owner's, about the same item
	mustAsk(t, s, 2, New{Asker: session, Question: "Which branch?"})
	third := officerAsk(t, s, 2, 800, 796)
	later := officerAsk(t, s, 2, 711) // newer than first: never what first follows

	got, err := s.FollowedAsks(as(2), []int64{first.ID, second.ID, third.ID})
	if err != nil {
		t.Fatal(err)
	}
	want := map[int64]int64{second.ID: first.ID, third.ID: second.ID}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("FollowedAsks = %v, want %v (first %d, second %d, third %d, later %d)", got, want, first.ID, second.ID, third.ID, later.ID)
	}
	// The same item asked about again follows the newest earlier ask RAISED
	// from it (second) — not third, which only references 796: the rule
	// matches an earlier ask's own item, never its references.
	again := officerAsk(t, s, 2, 796)
	if got, err := s.FollowedAsks(as(2), []int64{again.ID}); err != nil || got[again.ID] != second.ID {
		t.Fatalf("an ask about 796 again: %v %v; want it to follow %d (the newest earlier ask raised from 796)", got, err, second.ID)
	}
	// Another reader names nothing of owner 2's.
	if got, err := s.FollowedAsks(as(3), []int64{second.ID, third.ID}); err != nil || len(got) != 0 {
		t.Fatalf("user 3 reads %v %v of user 2's chain; want nothing", got, err)
	}
}
