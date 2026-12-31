package lander_test

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/officership"
)

// WHAT THE OWNER WAS PROMISED, checked with nothing but what they can see: what
// they held, which exact version they let go, and the bytes that reached main.
// 🔴 NOTHING HERE KNOWS HOW A HOLD IS KEPT (records.go): no matches, no tokens, no
// rule. It only reads the text of the changes.

// likeness is how alike two texts are, 0 to 1: twice their longest common
// subsequence over their lengths, spaces apart.
func likeness(a, b string) float64 {
	a, b = strings.Join(strings.Fields(a), ""), strings.Join(strings.Fields(b), "")
	if len(a)+len(b) == 0 {
		return 0
	}
	row := make([]int, len(b)+1)
	for i := range len(a) {
		diag := 0
		for j := range len(b) {
			up := row[j+1]
			if a[i] == b[j] {
				row[j+1] = diag + 1
			} else {
				row[j+1] = max(up, row[j])
			}
			diag = up
		}
	}
	return 2 * float64(row[len(b)]) / float64(len(a)+len(b))
}

func textOf(files []officership.File) string {
	var b strings.Builder
	for _, f := range files {
		b.WriteString(strings.ReplaceAll(f.Patch, "\n+", "\n"))
	}
	return b.String()
}

// prose is n lines of nonsense, unlike any other call's.
func prose(rnd *rand.Rand, n int) string {
	var b strings.Builder
	b.WriteString("@@ -0,0 +1 @@")
	for range n {
		b.WriteString("\n+")
		for range 4 + rnd.IntN(3) {
			for range 3 + rnd.IntN(6) {
				b.WriteByte(byte('a' + rnd.IntN(26)))
			}
			b.WriteByte(' ')
		}
	}
	return b.String()
}

// tweak changes a character here and there, in up to a line of ten.
func tweak(rnd *rand.Rand, patch string) string {
	ls := strings.Split(patch, "\n")
	for i := 1; i < len(ls); i++ {
		if i == 1 || rnd.IntN(10) == 0 {
			ls[i] = ls[i][:len(ls[i])/2] + "#" + ls[i][len(ls[i])/2:]
		}
	}
	return strings.Join(ls, "\n")
}

func TestLikeness(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 1))
	a, b := prose(rnd, 12), prose(rnd, 12)
	if x := likeness(a, a); x != 1 {
		t.Errorf("itself: %v", x)
	}
	if x := likeness(a, b); x > 0.6 {
		t.Errorf("another text: %v", x)
	}
	if x := likeness(a, tweak(rnd, a)); x < 0.95 || x == 1 {
		t.Errorf("a tweaked one: %v", x)
	}
}

// TestHeldContentNeverReachesMain: whatever is done to it, under whatever
// number, text more than eight tenths like what the owner holds is not on main,
// unless they let go that exact version or ended the hold.
func TestHeldContentNeverReachesMain(t *testing.T) {
	landings := 0
	for seed := uint64(1); seed <= 8; seed++ {
		t.Run(fmt.Sprint("seed ", seed), func(t *testing.T) { landings += heldContent(t, seed) })
	}
	if landings < 20 && !t.Failed() {
		t.Errorf("control: only %d changes landed on all those days", landings)
	}
}

type heldText struct {
	of    int
	texts []string // every version of it, from the one the owner saw on
	freed []string // the commits let go, as they were
	ended bool
}

func heldContent(t *testing.T, seed uint64) int {
	rnd := rand.New(rand.NewPCG(seed, 7))
	w := newWorld(t, lander.ModeOn)
	var holds []*heldText
	texts := map[string]string{} // every head ever pushed to its text
	seen := map[int]bool{}
	versions := map[int][][]officership.File{} // every request of a pull request
	next, landed := 1, 0
	var did []string
	push := func(n int, files []officership.File) {
		w.gh.files[n] = files
		w.gh.prRun(n, "success")
		texts[w.gh.prs[n].HeadSHA] = textOf(files)
		versions[n] = append(versions[n], files)
		w.ask(n)
	}
	open := func(files []officership.File) int {
		n := next
		next++
		w.gh.open(n)
		w.gh.prs[n].Title = fmt.Sprint("Change ", n)
		push(n, files)
		return n
	}
	own := func() []officership.File {
		var fs []officership.File
		for i := range 1 + rnd.IntN(3) {
			fs = append(fs, officership.File{Path: fmt.Sprintf("d%d/%d.go", next, i), Status: "added", Patch: prose(rnd, 6+rnd.IntN(8))})
		}
		return fs
	}
	look := func() {
		t.Helper()
		for n := range next {
			if n == 0 || seen[n] || !w.gh.contains(w.gh.branches["main"], w.gh.prs[n].HeadSHA) {
				continue
			}
			seen[n] = true
			landed++
			head := w.gh.prs[n].HeadSHA
			for _, h := range holds {
				for _, text := range h.texts {
					if l := likeness(texts[head], text); l > 0.8 && !h.ended && !slices.Contains(h.freed, head) {
						t.Fatalf("%s\n#%d reached main and is %.2f like what was held of #%d", strings.Join(did, "\n"), n, l, h.of)
					}
				}
			}
		}
	}
	live := func(n int) bool {
		c, err := w.pg.Latest(w.ctx, n)
		return err == nil && (c.State == lander.Waiting || c.State == lander.InBatch || c.State == lander.NeedsOwner)
	}
	some := func(ok func(int) bool) int {
		for _, i := range rnd.Perm(next - 1) {
			if ok(i + 1) {
				return i + 1
			}
		}
		return 0
	}
	for range 40 {
		switch rnd.IntN(9) {
		case 0, 1:
			did = append(did, fmt.Sprintf("open #%d", next))
			open(own())
		case 2: // the owner holds one, as it is
			if n := some(live); n != 0 {
				did = append(did, fmt.Sprintf("hold #%d", n))
				w.hold(n)
				holds = append(holds, &heldText{of: n, texts: []string{texts[w.change(n).HeadSHA]}})
			}
		case 3, 4: // someone brings a held text in by another way
			if len(holds) == 0 {
				continue
			}
			h := holds[rnd.IntN(len(holds))]
			// Any version of it, the older ones too.
			from := versions[h.of][rnd.IntN(len(versions[h.of]))]
			if !slices.Contains(h.texts, textOf(from)) {
				from = w.gh.files[h.of] // older than what was held
			}
			from = slices.Clone(from)
			for i := range from {
				from[i].Patch = tweak(rnd, from[i].Patch)
			}
			how := rnd.IntN(4)
			if how >= 2 {
				for i := range from {
					from[i].Path = fmt.Sprintf("moved%d/%d.go", next, i)
				}
			}
			if how == 3 { // all in one file
				all := from[0]
				for _, f := range from[1:] {
					all.Patch += strings.TrimPrefix(f.Patch, "@@ -0,0 +1 @@")
				}
				from = []officership.File{all}
			}
			if n := some(live); n != 0 && rnd.IntN(2) == 0 {
				did = append(did, fmt.Sprintf("push what #%d held onto #%d (%d)", h.of, n, how))
				w.gh.prs[n].HeadSHA = w.gh.commit("pushed", w.gh.branches["main"])
				push(n, from)
			} else {
				did = append(did, fmt.Sprintf("open #%d with what #%d held (%d)", next, h.of, how))
				open(from)
			}
		case 7, 8: // the held work is written on, mostly just after it was let go
			if len(holds) == 0 {
				continue
			}
			h := holds[len(holds)-1-rnd.IntN(min(2, len(holds)))]
			if h.ended || !live(h.of) {
				continue
			}
			fs := own()
			did = append(did, fmt.Sprintf("rewrite #%d", h.of))
			w.gh.prs[h.of].HeadSHA = w.gh.commit("rewritten", w.gh.branches["main"])
			push(h.of, fs)
			h.texts = append(h.texts, textOf(fs))
		case 5: // the owner lets one version go, as the page offers it
			rs, err := w.pg.Records(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			for n := 1; n < next; n++ {
				ids := lander.Stops(rs, n)
				if len(ids) == 0 || !live(n) || rnd.IntN(4) != 0 {
					continue
				}
				did = append(did, fmt.Sprintf("let #%d go", n))
				if err := w.pg.Release(w.ctx, w.change(n).ID, ids, w.now); err != nil {
					t.Fatal(err)
				}
				var from *heldText
				for _, r := range rs {
					for _, h := range holds {
						if h.of == r.PR && slices.Contains(ids, r.ID) {
							h.freed = append(h.freed, w.change(n).HeadSHA)
							from = h
						}
					}
				}
				// Often something is pushed to it before that version lands: the
				// held text again, a little changed.
				if from != nil && !from.ended && rnd.IntN(2) == 0 {
					did = append(did, fmt.Sprintf("push to #%d right after", n))
					fs := slices.Clone(w.gh.files[from.of])
					for i := range fs {
						fs[i].Patch = tweak(rnd, fs[i].Patch)
					}
					w.gh.prs[n].HeadSHA = w.gh.commit("pushed after", w.gh.branches["main"])
					push(n, fs)
				}
			}
		case 6:
			rs, err := w.pg.Records(w.ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(rs) == 0 || rnd.IntN(4) != 0 {
				continue
			}
			r := rs[rnd.IntN(len(rs))]
			did = append(did, fmt.Sprintf("end the hold on #%d", r.PR))
			if err := w.pg.End(w.ctx, r.ID, r.FreesRequests(), w.now); err != nil {
				t.Fatal(err)
			}
			for _, h := range holds {
				h.ended = h.ended || h.of == r.PR
			}
		}
		for range 1 + rnd.IntN(3) {
			_ = w.eng.Tick(w.ctx)
			w.review(lander.VendorClaude, approve(), "")
			w.review(lander.VendorCodex, approve(), "")
			w.gh.finishCI()
			w.now = w.now.Add(time.Minute)
			look()
		}
	}
	return landed
}
