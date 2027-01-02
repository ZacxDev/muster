package builtin_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/officers/backendtest"
	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// officer_engagement_by_post's store half (contacts.go EngagementByPost),
// against the package's real Postgres: counts per post by kind, the order,
// the since/venue/limit filters, the row not tied to a post, and the scoping
// to one owner's one officer.

// engageAt records one engagement of handle with owner's officer on venue,
// on our post (our "" for none), at w's clock minus ago.
func (w *pgWorld) engageAt(owner int64, officer, venue, handle, kind, ref, our string, ago time.Duration) {
	w.t.Helper()
	ctx := ctxOp()
	if owner != 1 {
		ctx = authz.System(context.Background())
	}
	tx, err := w.store.Pool().Begin(ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	at := w.clock().Add(-ago)
	if _, err := w.store.RecordEngagementTx(ctx, tx, owner, officer, venue, builtin.Person{Handle: handle},
		builtin.Engagement{Kind: kind, Ref: ref, OurPostRef: our, At: &at}, builtin.EngagementSource{PluginID: 1, PluginName: "example"}, w.clock()); err != nil {
		w.t.Fatalf("record %s %s %s: %v", handle, kind, ref, err)
	}
	if err := tx.Commit(ctx); err != nil {
		w.t.Fatal(err)
	}
}

// byPostWorld is a pgWorld with OfficerA's engagement on two posts of
// cVenue and some not tied to a post (each count pairwise distinct).
func byPostWorld(t *testing.T) *pgWorld {
	w := newPGWorld(t, false)
	a := backendtest.OfficerA
	// p1: zia 3 events, bo 2, cy 1 — reply 1, nested_reply 1, quote 1, like 2, repost 1.
	w.engageAt(1, a, cVenue, "zia", builtin.EventReply, "r1", "p1", 3*time.Hour)
	w.engageAt(1, a, cVenue, "zia", builtin.EventLike, "l-ada", "p1", 3*time.Hour)
	w.engageAt(1, a, cVenue, "bo", builtin.EventQuote, "q1", "p1", 2*time.Hour)
	w.engageAt(1, a, cVenue, "bo", builtin.EventLike, "l-bo", "p1", 2*time.Hour)
	w.engageAt(1, a, cVenue, "cy", builtin.EventRepost, "rp1", "p1", 50*time.Minute)
	w.engageAt(1, a, cVenue, "zia", builtin.EventNestedReply, "n1", "p1", 40*time.Minute)
	// p2, the newest: dee replies and mentions it.
	w.engageAt(1, a, cVenue, "dee", builtin.EventReply, "r2", "p2", 10*time.Minute)
	w.engageAt(1, a, cVenue, "dee", builtin.EventMention, "m2", "p2", 15*time.Minute)
	// Not tied to a post: a follow, a DM, a mention — and a block, never counted.
	w.engageAt(1, a, cVenue, "uma", builtin.EventFollow, "f1", "", 5*time.Minute)
	w.engageAt(1, a, cVenue, "fay", builtin.EventDMIn, "d1", "", time.Hour)
	w.engageAt(1, a, cVenue, "uma", builtin.EventMention, "m-free", "", 6*time.Minute)
	w.engageAt(1, a, cVenue, "gus", builtin.EventBlock, "b1", "", 4*time.Minute)
	return w
}

func counts(reply, nested, quote, mention, like, repost, follow, dm int) map[string]int {
	return map[string]int{builtin.EventReply: reply, builtin.EventNestedReply: nested, builtin.EventQuote: quote, builtin.EventMention: mention,
		builtin.EventLike: like, builtin.EventRepost: repost, builtin.EventFollow: follow, builtin.EventDMIn: dm}
}

func samePost(t *testing.T, what string, got builtin.PostEngagement, venue, ref string, c map[string]int, total int, first, last time.Time, handles ...string) {
	t.Helper()
	if got.Venue != venue || got.OurPostRef != ref || got.Total != total || !got.FirstAt.Equal(first) || !got.LastAt.Equal(last) ||
		!slices.Equal(got.Handles, handles) || len(got.Counts) != len(c) {
		t.Errorf("%s: got %+v; want venue %q ref %q total %d first %v last %v handles %v", what, got, venue, ref, total, first, last, handles)
	}
	for k, n := range c {
		if got.Counts[k] != n {
			t.Errorf("%s: counts[%s] = %d, want %d", what, k, got.Counts[k], n)
		}
	}
}

// TestEngagementByPostCountsEachPostByKind: one row per post with its counts
// by kind, total, first and last event and its most active handles, the
// newest last event first; the events not tied to a post in one row apart; a
// block never counted.
func TestEngagementByPostCountsEachPostByKind(t *testing.T) {
	w := byPostWorld(t)
	now := w.clock()
	posts, untied, err := w.store.EngagementByPost(ctxOp(), 1, backendtest.OfficerA, builtin.PostEngagementFilter{}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(posts) != 2 {
		t.Fatalf("want 2 posts, got %+v", posts)
	}
	samePost(t, "p2 (newest first)", posts[0], cVenue, "p2", counts(1, 0, 0, 1, 0, 0, 0, 0), 2, now.Add(-15*time.Minute), now.Add(-10*time.Minute), "dee")
	samePost(t, "p1", posts[1], cVenue, "p1", counts(1, 1, 1, 0, 2, 1, 0, 0), 6, now.Add(-3*time.Hour), now.Add(-40*time.Minute), "zia", "bo", "cy")
	if untied == nil {
		t.Fatal("no row for the events not tied to a post")
	}
	samePost(t, "not tied to a post", *untied, cVenue, "", counts(0, 0, 0, 1, 0, 0, 1, 1), 3, now.Add(-time.Hour), now.Add(-5*time.Minute), "uma", "fay")
}

// TestEngagementByPostNamesTheFiveMostActive: a post's handles are the five
// with the most events on it (then the most recent), not the first five by
// name.
func TestEngagementByPostNamesTheFiveMostActive(t *testing.T) {
	w := newPGWorld(t, false)
	a := backendtest.OfficerA
	for i, h := range []string{"h1", "h2", "h3", "h4", "h5"} {
		w.engageAt(1, a, cVenue, h, builtin.EventLike, "l-"+h, "p5", time.Duration(30+i)*time.Minute)
	}
	w.engageAt(1, a, cVenue, "zoe", builtin.EventLike, "l-zoe", "p5", 35*time.Minute)
	w.engageAt(1, a, cVenue, "zoe", builtin.EventRepost, "rp-zoe", "p5", 36*time.Minute)
	posts, _, err := w.store.EngagementByPost(ctxOp(), 1, a, builtin.PostEngagementFilter{}, w.clock())
	if err != nil || len(posts) != 1 {
		t.Fatalf("%+v %v", posts, err)
	}
	if want := []string{"zoe", "h1", "h2", "h3", "h4"}; !slices.Equal(posts[0].Handles, want) || posts[0].Total != 7 {
		t.Errorf("handles %v total %d; want %v total 7", posts[0].Handles, posts[0].Total, want)
	}
}

// TestEngagementByPostFilters: since (default 14 days back), venue and limit
// (which leaves the untied row alone).
func TestEngagementByPostFilters(t *testing.T) {
	w := byPostWorld(t)
	now := w.clock()
	a := backendtest.OfficerA
	w.engageAt(1, a, cVenue, "old", builtin.EventReply, "r-old", "p-old", 15*24*time.Hour)
	w.engageAt(1, a, "other.venue", "hal", builtin.EventQuote, "q3", "p3", 20*time.Minute)

	refs := func(f builtin.PostEngagementFilter) ([]string, *builtin.PostEngagement) {
		t.Helper()
		posts, untied, err := w.store.EngagementByPost(ctxOp(), 1, a, f, now)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, p := range posts {
			out = append(out, p.Venue+"/"+p.OurPostRef)
		}
		return out, untied
	}
	if got, _ := refs(builtin.PostEngagementFilter{}); !slices.Equal(got, []string{cVenue + "/p2", "other.venue/p3", cVenue + "/p1"}) {
		t.Errorf("default (14 days): %v", got)
	}
	if got, _ := refs(builtin.PostEngagementFilter{Since: now.Add(-20 * 24 * time.Hour)}); !slices.Equal(got, []string{cVenue + "/p2", "other.venue/p3", cVenue + "/p1", cVenue + "/p-old"}) {
		t.Errorf("since 20 days: %v", got)
	}
	// since 45 minutes: p1 keeps only zia's nested reply; cy's repost (50 min) is out.
	posts, _, err := w.store.EngagementByPost(ctxOp(), 1, a, builtin.PostEngagementFilter{Since: now.Add(-45 * time.Minute), Venue: cVenue}, now)
	if err != nil || len(posts) != 2 {
		t.Fatalf("since 45m on %s: %+v %v", cVenue, posts, err)
	}
	samePost(t, "p1 since 45m", posts[1], cVenue, "p1", counts(0, 1, 0, 0, 0, 0, 0, 0), 1, now.Add(-40*time.Minute), now.Add(-40*time.Minute), "zia")
	if got, untied := refs(builtin.PostEngagementFilter{Venue: "other.venue"}); !slices.Equal(got, []string{"other.venue/p3"}) || untied != nil {
		t.Errorf("venue other.venue: %v, untied %+v", got, untied)
	}
	if got, untied := refs(builtin.PostEngagementFilter{Limit: 1}); !slices.Equal(got, []string{cVenue + "/p2"}) || untied == nil || untied.Total != 3 {
		t.Errorf("limit 1: %v, untied %+v", got, untied)
	}
	if got, _ := refs(builtin.PostEngagementFilter{Limit: 10_000}); len(got) != 3 {
		t.Errorf("a limit over the maximum: %v", got)
	}
}

// TestEngagementByPostIsTheOfficersOwnOnly: another officer of the same
// owner, and another owner's officer of the SAME id, on the same venue and
// post, are never counted — and each sees its own (the positive control).
// Read as the operator (row-level security hides owner 2's rows too) AND as
// the system principal, which sees every owner's rows, so the query's own
// owner filter is what is tested.
func TestEngagementByPostIsTheOfficersOwnOnly(t *testing.T) {
	w := byPostWorld(t)
	now := w.clock()
	sys := authz.System(context.Background())
	addUser2(t)
	if err := w.store.PutType(sys, 2, builtin.Type{Key: "triage", Name: "Triage"}); err != nil {
		t.Fatal(err)
	}
	if err := w.store.PutDef(sys, 2, builtin.Def{Officer: backendtest.OfficerA, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// Officer B (owner 1) and owner 2's OfficerA, on p1 and untied, newer than everything of A's.
	w.engageAt(1, backendtest.OfficerB, cVenue, "zed", builtin.EventReply, "rz", "p1", time.Minute)
	w.engageAt(1, backendtest.OfficerB, cVenue, "zed", builtin.EventFollow, "fz", "", time.Minute)
	w.engageAt(2, backendtest.OfficerA, cVenue, "yan", builtin.EventReply, "ry", "p1", time.Minute)
	w.engageAt(2, backendtest.OfficerA, cVenue, "yan", builtin.EventRepost, "rpy", "p9", time.Minute)
	w.engageAt(2, backendtest.OfficerA, cVenue, "yan", builtin.EventFollow, "fy", "", time.Minute)

	for _, as := range []struct {
		name string
		ctx  context.Context
	}{{"as the operator", ctxOp()}, {"as the system", sys}} {
		posts, untied, err := w.store.EngagementByPost(as.ctx, 1, backendtest.OfficerA, builtin.PostEngagementFilter{}, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(posts) != 2 || untied == nil {
			t.Errorf("officer A of owner 1, %s: %+v untied %+v", as.name, posts, untied)
			continue
		}
		samePost(t, "p2 "+as.name, posts[0], cVenue, "p2", counts(1, 0, 0, 1, 0, 0, 0, 0), 2, now.Add(-15*time.Minute), now.Add(-10*time.Minute), "dee")
		samePost(t, "p1 "+as.name, posts[1], cVenue, "p1", counts(1, 1, 1, 0, 2, 1, 0, 0), 6, now.Add(-3*time.Hour), now.Add(-40*time.Minute), "zia", "bo", "cy")
		samePost(t, "not tied to a post "+as.name, *untied, cVenue, "", counts(0, 0, 0, 1, 0, 0, 1, 1), 3, now.Add(-time.Hour), now.Add(-5*time.Minute), "uma", "fay")
	}

	// Positive controls: each of the others sees exactly its own.
	posts, untied, err := w.store.EngagementByPost(ctxOp(), 1, backendtest.OfficerB, builtin.PostEngagementFilter{}, now)
	if err != nil || len(posts) != 1 || posts[0].Total != 1 || !slices.Equal(posts[0].Handles, []string{"zed"}) || untied == nil || untied.Total != 1 {
		t.Errorf("officer B: %+v untied %+v %v", posts, untied, err)
	}
	posts, untied, err = w.store.EngagementByPost(sys, 2, backendtest.OfficerA, builtin.PostEngagementFilter{}, now)
	if err != nil || len(posts) != 2 || untied == nil || !slices.Equal(untied.Handles, []string{"yan"}) {
		t.Errorf("owner 2's officer A: %+v untied %+v %v", posts, untied, err)
	}
}
