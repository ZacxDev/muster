package pages

import (
	"errors"
	"testing"
)

// TestSameCreatorIsThePageToolsOwnScope: over every pair of creators of one
// owner, and another owner's of the same names, SameCreator says a page's
// maker may read another exactly when PageFor, the scope every page tool
// reads by, lets them.
func TestSameCreatorIsThePageToolsOwnScope(t *testing.T) {
	s, _ := pgStore(t)
	b, n := markdownBlocks(t, "v")
	type made struct {
		uid int64
		c   Creator
		p   Page
	}
	var all []made
	for uid, cs := range map[int64][]Creator{
		2: {agentA, agentB, hostW, {MirrorHost: "laptop"}},
		3: {hostW},
	} {
		for _, c := range cs {
			p, _, err := s.Create(asUser(uid), c, "x", b, n)
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, made{uid, c, p})
		}
	}
	same := 0
	for _, x := range all {
		for _, y := range all {
			_, err := s.PageFor(asUser(x.uid), x.c, y.p.ID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				t.Fatal(err)
			}
			got := SameCreator(x.p, y.p)
			if got != (err == nil) {
				t.Errorf("%d/%+v and %d/%+v: SameCreator %v, PageFor %v", x.uid, x.c, y.uid, y.c, got, err)
			}
			if got {
				same++
			}
		}
	}
	if same != len(all) {
		t.Errorf("CONTROL: %d pairs are one creator's, want each page with itself (%d)", same, len(all))
	}
	// A key's pages: another key's, and a machine's with no name, are not its.
	key := Page{OwnerID: 2, Creator: Creator{APITokenID: 7}}
	for _, y := range []Page{{OwnerID: 2, Creator: Creator{APITokenID: 8}}, {OwnerID: 2}, {OwnerID: 3, Creator: Creator{APITokenID: 7}}} {
		if SameCreator(key, y) || SameCreator(y, key) {
			t.Errorf("a key's page and %+v", y)
		}
	}
	if !SameCreator(key, key) || SameCreator(Page{OwnerID: 2}, Page{OwnerID: 2}) {
		t.Error("a key's own page, or two pages nobody made")
	}
}

// TestACoverIsShapedLikeAnAssetsID: the database's own check.
func TestACoverIsShapedLikeAnAssetsID(t *testing.T) {
	s, pool := pgStore(t)
	b, n := markdownBlocks(t, "v")
	p, _, err := s.Create(asUser(2), hostW, "x", b, n)
	if err != nil {
		t.Fatal(err)
	}
	for v, c := range map[int]struct {
		cover string
		ok    bool
	}{90: {"", true}, 91: {"AAAAAAAAAAAAAAAAAAAAAA", true}, 92: {"https://example.com/x.png", false}} {
		_, err := pool.Exec(asUser(2), `INSERT INTO page_versions (page_id, version, title, blocks, size_bytes, cover) VALUES ($1, $2, 't', '[]', 2, $3)`, p.ID, v, c.cover)
		if (err == nil) != c.ok {
			t.Errorf("cover %q: %v", c.cover, err)
		}
	}
}
