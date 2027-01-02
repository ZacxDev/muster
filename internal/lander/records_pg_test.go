package lander_test

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// THE RULE OF records.go, clause by clause, and that no one change stalls the
// queue.

func (w *world) hold(n int) {
	w.t.Helper()
	if err := w.pg.Hold(w.ctx, w.change(n).ID, lander.ByOwner, w.now); err != nil {
		w.t.Fatal(err)
	}
}

// about is the open record whose origin is n.
func (w *world) about(n int) lander.Record {
	w.t.Helper()
	rs, err := w.pg.Records(w.ctx)
	if err != nil {
		w.t.Fatal(err)
	}
	for _, r := range rs {
		if r.PR == n {
			return r
		}
	}
	w.t.Fatalf("no record about #%d in %+v", n, rs)
	return lander.Record{}
}

// copyOf opens pull request n holding #of's commit.
func (w *world) copyOf(n, of int) {
	w.gh.open(n)
	w.gh.prs[n].HeadSHA = w.gh.commit("more", w.gh.prs[of].HeadSHA)
	w.gh.prRun(n, "success")
	w.ask(n)
}

// TestReleasingAnInheritedHoldLeavesTheOneItCameFrom.
func TestReleasingAnInheritedHoldLeavesTheOneItCameFrom(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.copyOf(2, 1)
	w.hold(1)
	if !w.change(2).Held {
		t.Fatal("control: #2 is not held with #1")
	}
	w.release(2)
	w.passes(4)
	w.want(2, lander.Landed)
	// (#2 held #1's commit, so main has it; #1 itself stays the owner's.)
	if c := w.change(1); !c.Held {
		t.Fatalf("letting #2 go let #1 go: %+v", c)
	}
}

// TestAnAmendedPushDoesNotShedAnInheritedHold: after it, nothing of what
// matched is left.
func TestAnAmendedPushDoesNotShedAnInheritedHold(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		t.Run(fmt.Sprint("refused ", refuse), func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.gh.files[1][0].Path = "gate/x"
			w.eng.Cfg.GatePaths = []string{"gate/"}
			w.ask(1)
			w.gh.open(2)
			w.gh.files[2][0].Path = "gate/y"
			w.gh.prs[2].HeadSHA = w.gh.commit("more", w.gh.prs[1].HeadSHA)
			w.gh.prRun(2, "success")
			w.ask(2)
			if refuse {
				w.passes(3)
				if err := w.pg.Decide(w.ctx, w.want(1, lander.NeedsOwner).ID, lander.DecisionTurnDown, "", w.now); err != nil {
					t.Fatal(err)
				}
			} else {
				w.hold(1)
			}
			w.gh.prs[2].HeadSHA = w.gh.commit("squashed", w.gh.branches["main"])
			w.gh.prs[2].HeadRef = "another-branch"
			w.gh.prRun(2, "success")
			w.ask(2)
			w.passes(4)
			if c := w.want(2, lander.Waiting); !c.Held || w.gh.moves != 0 {
				t.Fatalf("%+v", c)
			}
		})
	}
}

// TestALookAlikeStaysHeldWhateverIsPushedNext: nothing in its next request, and
// nothing in its earlier ones, would find it again; that it was found is kept.
func TestALookAlikeStaysHeldWhateverIsPushedNext(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.hold(1)
	w.gh.open(2)
	w.gh.files[2] = slices.Clone(w.gh.files[1])
	w.gh.files[2][0].Patch = "+a line changed"
	w.ask(2)
	if !w.change(2).Held {
		t.Fatal("control")
	}
	w.gh.files[2] = []officership.File{{Path: "elsewhere.go", Status: "added"}}
	w.gh.push(2)
	w.ask(2)
	w.passes(4)
	if c := w.want(2, lander.Waiting); !c.Held {
		t.Fatalf("%+v", c)
	}
}

// TestARecordFollowsTheWork: a copy of what the held pull request, or one held
// with it, became later.
func TestARecordFollowsTheWork(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.hold(1)
	w.copyOf(2, 1)
	w.gh.prs[2].HeadSHA = w.gh.commit("squashed", w.gh.branches["main"])
	w.gh.prRun(2, "success")
	w.ask(2)
	w.copyOf(3, 2)
	if !w.change(3).Held {
		t.Fatal("a copy of the held copy is free")
	}
}

// TestAReleaseFreesOneExactRequest: whatever is pushed next is held as if there
// had been none, one character included; and what comes back to it is free.
func TestAReleaseFreesOneExactRequest(t *testing.T) {
	alike := func(w *world, patch string) {
		w.gh.files[2] = slices.Clone(w.gh.files[1])
		w.gh.files[2][0].Patch = patch
	}
	for name, push := range map[string]func(w *world){
		"a look-alike becomes the held work": func(w *world) { alike(w, "+package y"); w.gh.push(2) },
		"nothing of it any more":             func(w *world) { w.gh.files[2][0].Path = "other.go"; w.gh.push(2) },
		"the origin itself":                  nil,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.gh.files[1][0].Patch = "+package x"
			w.ask(1)
			w.hold(1)
			n := 1
			if push != nil {
				n = 2
				w.gh.open(2)
				alike(w, "+something harmless")
				w.ask(2)
			} else {
				push = func(w *world) { w.gh.push(1) }
			}
			if !w.change(n).Held {
				t.Fatal("control")
			}
			w.release(n)
			if w.change(n).Held {
				t.Fatal("control: it is not let go")
			}
			push(w)
			w.ask(n)
			w.passes(4)
			if c := w.want(n, lander.Waiting); !c.Held || w.gh.moves != 0 {
				t.Fatalf("%+v", c)
			}
			w.release(n)
			w.passes(4)
			w.want(n, lander.Landed)
		})
	}
	t.Run("the same commit with another diff", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.openWithDiff()
		w.ask(1)
		w.hold(1)
		w.release(1)
		if err := w.pg.Withdraw(w.ctx, w.change(1).ID, w.now); err != nil {
			t.Fatal(err)
		}
		w.gh.files[1][0].Patch += "\n+more"
		w.ask(1)
		if !w.change(1).Held {
			t.Fatal("free")
		}
	})
}

// TestHoldingAgainTakesReleasesBack: its own, and those of its look-alikes.
func TestHoldingAgainTakesReleasesBack(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.hold(1)
	w.gh.open(2)
	w.gh.files[2] = slices.Clone(w.gh.files[1])
	w.ask(2)
	w.tick()
	was := w.toldOf(lander.EventHold)
	w.release(1)
	w.release(2)
	w.hold(1)
	w.passes(4)
	for n := 1; n <= 2; n++ {
		if c := w.want(n, lander.Waiting); !c.Held {
			t.Fatalf("%+v", c)
		}
	}
	if got := w.toldOf(lander.EventHold); got != was+1 {
		t.Fatalf("that #2 waits again was told %d times", got-was)
	}
}

// TestAReleaseIsOfWhatWasShown: something newer was asked for since.
func TestAReleaseIsOfWhatWasShown(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	shown := w.ask(1)
	w.hold(1)
	r := w.about(1)
	w.gh.push(1)
	w.ask(1)
	if err := w.pg.Release(w.ctx, shown.ID, []int64{r.ID}, w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("let go: %v", err)
	}
	if !w.change(1).Held {
		t.Fatal("what was pushed meanwhile is free")
	}
}

// TestTheSameTextInOtherFilesIsFound.
func TestTheSameTextInOtherFilesIsFound(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 3))
	held, other := prose(rnd, 20), prose(rnd, 20)
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.gh.files[1][0].Patch = held
	w.ask(1)
	w.hold(1)
	for n, x := range map[int]struct {
		patch string
		held  bool
	}{2: {tweak(rnd, held), true}, 3: {other, false}, 4: {held + strings.TrimPrefix(prose(rnd, 60), "@@ -0,0 +1 @@"), true}} {
		w.gh.open(n)
		w.gh.files[n] = []officership.File{{Path: fmt.Sprint("elsewhere/", n), Status: "added", Patch: x.patch}}
		w.ask(n)
		if got := w.change(n).Held; got != x.held {
			t.Errorf("#%d: held %v, want %v", n, got, x.held)
		}
	}
	if r := w.about(1); !strings.Contains(r.Why(2), "much of the same text") {
		t.Errorf("%q", r.Why(2))
	}
}

// TestAHoldFindsTheLookAlikesThatWaitAlready: made after them, it is compared
// with them there and then, and not only at the next request.
func TestAHoldFindsTheLookAlikesThatWaitAlready(t *testing.T) {
	rnd := rand.New(rand.NewPCG(4, 4))
	held := prose(rnd, 20)
	w := newWorld(t, lander.ModeOn)
	for n, f := range []officership.File{{Path: "a", Patch: held}, {Path: "a", Patch: prose(rnd, 20)}, {Path: "c", Patch: tweak(rnd, held)}, {Path: "d", Patch: prose(rnd, 20)}} {
		f.Status = "added"
		w.gh.open(n + 1)
		w.gh.files[n+1] = []officership.File{f}
		w.ask(n + 1)
	}
	w.hold(1)
	for n, want := range map[int]bool{1: true, 2: true, 3: true, 4: false} {
		if got := w.change(n).Held; got != want {
			t.Errorf("#%d: held %v, want %v", n, got, want)
		}
	}
}

// TestMostlyTheSameFilesIsTheOwnersToLookAt: a squashed copy with a line
// changed shares nothing else.
func TestMostlyTheSameFilesIsTheOwnersToLookAt(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	files := func(names ...string) (out []officership.File) {
		for _, n := range names {
			out = append(out, officership.File{Path: n, Status: "added", Patch: "+" + n})
		}
		return out
	}
	w.gh.open(1)
	w.gh.files[1] = files("a/1.go", "a/2.go", "a/3.go")
	w.ask(1)
	w.hold(1)
	for n, x := range map[int]struct {
		files []officership.File
		held  bool
	}{
		2: {files("a/1.go", "a/2.go", "b/2.go"), true},
		3: {files("a/1.go", "b/3.go", "b/4.go"), false},
		4: {files("a/1.go"), true}, // all of its own
		5: {files("a/1.go", "a/2.go", "c/1", "c/2", "c/3", "c/4", "c/5"), true},
	} {
		w.gh.open(n)
		w.gh.files[n] = x.files
		w.ask(n)
		if got := w.change(n).Held; got != x.held {
			t.Errorf("#%d: held %v, want %v", n, got, x.held)
		}
	}
	w.tick()
	r := w.about(1)
	if x, _ := r.Reach(2); x.How != lander.HowFiles || !strings.Contains(r.Why(2), "mostly the same files") || w.toldOf(lander.EventHold) != 3 {
		t.Fatalf("%+v: %q; told %+v", x, r.Why(2), w.told.owner)
	}
	// It carries the hold no further: #6 is on #2's branch, about other files.
	w.gh.open(6)
	w.gh.prs[6].HeadRef = w.gh.prs[2].HeadRef
	w.gh.prRun(6, "success")
	w.ask(6)
	if w.change(6).Held {
		t.Error("a look-alike passed the hold on")
	}
}

// TestOneFileWithoutADiffDoesNotHideTheRest.
func TestOneFileWithoutADiffDoesNotHideTheRest(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	same := []officership.File{{Path: "x.go", Status: "modified", Patch: "@@ -1 +1 @@\n-a\n+b", SHA: "1"}, {Path: "x.png", Status: "added", SHA: "2"}}
	tokens := func(n int, fs []officership.File) string {
		w.gh.open(n)
		w.gh.files[n] = fs
		c, err := lander.Prepare(w.ctx, w.eng.Cfg, w.gh, lander.Request{PR: n}, w.now)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range c.Tokens {
			if strings.HasPrefix(x, "d:") {
				return x
			}
		}
		t.Fatalf("no diff among %v", c.Tokens)
		return ""
	}
	other := slices.Clone(same)
	other[1].SHA = "3"
	if a, b, c := tokens(1, same), tokens(2, same), tokens(3, other); a != b || a == c {
		t.Fatalf("%s %s %s", a, b, c)
	}
}

// TestAClearedRecordFreesOnlyWhatWasNamed.
func TestAClearedRecordFreesOnlyWhatWasNamed(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.hold(1)
	w.copyOf(2, 1)
	w.copyOf(3, 1)
	w.hold(3) // of its own: the same work, so it reaches #1 and #2 too
	first, second := w.about(1), w.about(3)
	if len(first.FreesRequests()) != 0 || len(second.FreesRequests()) != 0 {
		t.Fatalf("either one alone is said to free %v and %v", first.Frees(), second.Frees())
	}
	if err := w.pg.End(w.ctx, second.ID, nil, w.now); err != nil {
		t.Fatal(err)
	}
	first = w.about(1)
	all := []int64{w.change(1).ID, w.change(2).ID, w.change(3).ID}
	if got := first.FreesRequests(); !slices.Equal(got, all) {
		t.Fatalf("ending it is said to free %v, want %v", got, all)
	}
	for _, said := range [][]int64{nil, all[:2], append(slices.Clone(all), 9999)} {
		if err := w.pg.End(w.ctx, first.ID, said, w.now); !errors.Is(err, lander.ErrDecision) {
			t.Fatalf("ended although the owner was shown %v: %v", said, err)
		}
	}
	w.gh.push(2) // since the page was drawn
	w.ask(2)
	if err := w.pg.End(w.ctx, first.ID, all, w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("ended although #2 is another by now: %v", err)
	}
	if !w.change(1).Held || !w.change(2).Held || !w.change(3).Held {
		t.Fatal("a refused end freed something")
	}
	if err := w.pg.End(w.ctx, first.ID, w.about(1).FreesRequests(), w.now); err != nil {
		t.Fatal(err)
	}
	if w.change(1).Held || w.change(2).Held || w.change(3).Held {
		t.Fatal("something is still held")
	}
	if err := w.pg.End(w.ctx, first.ID, nil, w.now); !errors.Is(err, lander.ErrDecision) {
		t.Fatalf("an ended record was ended again: %v", err)
	}
}

// TestAHoldWrittenBeforeTheAskCounts, and so may one deleted before it.
func TestAHoldWrittenBeforeTheAskCounts(t *testing.T) {
	hold := officership.Comment{Key: "issues/9", Author: "someone", AuthorType: "User", Body: "/hold"}
	t.Run("still there", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.comments[1] = []officership.Comment{hold}
		if c := w.ask(1); !c.Held {
			t.Fatal("queued free")
		}
	})
	t.Run("deleted before it was read", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.deleted[1] = []string{"E1"}
		if c := w.ask(1); !c.Held || !strings.Contains(w.about(1).Why(1), "deleted on GitHub before") {
			t.Fatalf("%+v", c)
		}
		w.release(1)
		w.passes(4)
		w.want(1, lander.Landed)
	})
	t.Run("edited away before it was read", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		c := hold
		c.Body = "never mind"
		w.gh.comments[1], w.gh.edited[1] = []officership.Comment{c}, []string{c.Key}
		if c := w.ask(1); !c.Held || !strings.Contains(w.about(1).Why(1), "comment is gone now") {
			t.Fatalf("%+v: %q", c, w.about(1).Why(1))
		}
		w.release(1)
		w.passes(4)
		w.want(1, lander.Landed)
	})
	t.Run("the deletion of one that was read is not a second hold", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.comments[1] = []officership.Comment{hold}
		w.ask(1)
		w.gh.comments[1], w.gh.deleted[1] = nil, []string{"E1"}
		w.tick()
		if rs, _ := w.pg.Records(w.ctx); len(rs) != 1 || !rs[0].CommentGone {
			t.Fatalf("%+v", rs)
		}
		w.gh.deleted[1] = append(w.gh.deleted[1], "E2") // and then one that was not
		w.now = w.now.Add(10 * time.Minute)             // a held change is looked at seldom
		w.tick()
		if rs, _ := w.pg.Records(w.ctx); len(rs) != 2 {
			t.Fatalf("%+v", rs)
		}
	})
}

// TestAFileMovedOnMainIsFollowed, and one moved by the change before it in the
// batch; an edit that is not the pull request's is not.
func TestAFileMovedOnMainIsFollowed(t *testing.T) {
	edit := []officership.File{{Path: "a.go", Status: "modified", Patch: "@@ -1 +1 @@\n-a\n+b"}}
	t.Run("on main", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.files[1] = edit
		w.gh.rename("a.go", "b.go")
		w.ask(1)
		w.passes(4)
		w.want(1, lander.Landed)
	})
	t.Run("in the batch", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.files[1] = []officership.File{{Path: "b.go", Previous: "a.go", Status: "renamed"}}
		w.gh.open(2)
		w.gh.files[2] = edit
		w.gh.moved["a.go"] = "b.go"
		w.ask(1)
		w.ask(2)
		w.passes(5)
		w.want(1, lander.Landed)
		w.want(2, lander.Landed)
	})
	t.Run("another edit in the moved file", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.files[1] = edit
		w.gh.rename("a.go", "b.go")
		w.gh.smuggled = []officership.File{{Path: "b.go", Status: "modified", Patch: "@@ -1 +1 @@\n-a\n+evil"}}
		w.ask(1)
		for range 3 {
			_ = w.eng.Tick(w.ctx) // it says what it found
			w.review(lander.VendorClaude, approve(), "")
			w.review(lander.VendorCodex, approve(), "")
			w.gh.finishCI()
		}
		w.want(1, lander.NeedsOwner)
	})
	t.Run("a change of 400 files", func(t *testing.T) {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.gh.files[1] = nil
		for i := range 400 {
			w.gh.files[1] = append(w.gh.files[1], officership.File{Path: fmt.Sprint("many/", i), Status: "added"})
		}
		w.ask(1)
		w.passes(4)
		w.want(1, lander.Landed)
	})
}

// TestNoOneChangeStallsTheQueue, whatever goes wrong with it, for more than a
// bounded number of passes: the others land, and it ends at its owner.
func TestNoOneChangeStallsTheQueue(t *testing.T) {
	const bound = 40
	for _, how := range []string{"pr", "merge", "files", "tree", "branch", "runs", "move", "smuggles", "hangs", "never ends"} {
		t.Run(how, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.ready(1, 2, 3, 4)
			bad := w.gh.prs[2].HeadSHA
			switch how {
			case "hangs":
				w.gh.ci = func(heads []string, _ int) string {
					if slices.Contains(heads, bad) {
						return "cancelled"
					}
					return "success"
				}
			case "smuggles":
				w.gh.moved["internal/x/f2.go"] = "internal/auth/door.go"
				w.gh.files[2] = []officership.File{{Path: "internal/x/f2.go", Status: "modified"}}
			case "never ends":
				w.gh.ci = func(heads []string, _ int) string {
					if slices.Contains(heads, bad) {
						return ""
					}
					return "success"
				}
			default:
				w.gh.broken[bad] = how
			}
			landed := func() int {
				n := 0
				for _, i := range []int{1, 3, 4} {
					if w.change(i).State == lander.Landed {
						n++
					}
				}
				return n
			}
			passes := 0
			for ; landed() < 3 && passes < bound; passes++ {
				_ = w.eng.Tick(w.ctx)
				w.gh.finishCI()
				w.now = w.now.Add(time.Minute)
				if how == "never ends" {
					w.now = w.now.Add(time.Hour) // its limit is hours, not passes
				}
			}
			if landed() < 3 {
				t.Fatalf("after %d passes: %+v", passes, []lander.Change{w.change(1), w.change(3), w.change(4)})
			}
			for range bound {
				_ = w.eng.Tick(w.ctx)
				w.gh.finishCI()
				w.now = w.now.Add(time.Hour)
			}
			if c := w.change(2); how != "pr" && c.State != lander.NeedsOwner {
				t.Fatalf("the bad one is %s: %+v", c.State, c)
			}
			if w.gh.contains(w.gh.branches["main"], bad) {
				t.Fatal("it landed")
			}
		})
	}
}
