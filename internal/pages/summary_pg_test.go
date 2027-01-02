package pages

import (
	"testing"
)

// TestAVersionKeepsItsSummary: a version's summary is set, kept by a publish
// that gives none (whoever publishes), replaced, removed with "", and comes
// back with its version on a rollback, which is then what the next publish
// keeps. The database refuses one past 200 characters itself.
func TestAVersionKeepsItsSummary(t *testing.T) {
	s, pool := pgStore(t)
	two := asUser(2)
	b, n := markdownBlocks(t, "v")
	str := func(x string) *string { return &x }

	bare, v, err := s.Create(two, hostW, "Bare", b, n)
	if err != nil || v.Summary != "" {
		t.Fatalf("a page with no summary: %q %v", v.Summary, err)
	}
	if _, v, err = s.AddVersion(two, hostW, bare.ID, "Bare", b, n); err != nil || v.Summary != "" {
		t.Fatalf("its next version: %q %v", v.Summary, err)
	}

	p, v, err := s.Create(two, hostW, "Board", b, n, WithSummary(str("one")))
	if err != nil || v.Summary != "one" {
		t.Fatalf("create: %q %v", v.Summary, err)
	}
	add := func(step, want string, opts ...VersionOption) {
		t.Helper()
		_, v, err := s.AddVersion(two, hostW, p.ID, "Board", b, n, opts...)
		if err != nil {
			t.Fatalf("%s: %v", step, err)
		}
		cur, err := s.Version(two, p.ID, 0)
		if err != nil || v.Summary != want || cur.Summary != want || cur.Version != v.Version {
			t.Fatalf("%s: returned %q, current %q (%v); want %q", step, v.Summary, cur.Summary, err, want)
		}
	}
	add("given none", "one")
	add("given nil", "one", WithSummary(nil))
	add("replaced", "two", WithSummary(str("two")))
	if _, v, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", nil)); err != nil || v.Summary != "two" {
		t.Fatalf("the owner's publish, given none: %q %v", v.Summary, err)
	}
	o := publishOpt("API", nil)
	o.Summary = str("three")
	if _, v, err := s.AddVersionAsOwner(two, p.ID, "", b, n, o); err != nil || v.Summary != "three" {
		t.Fatalf("the owner's publish: %q %v", v.Summary, err)
	}
	add("removed", "", WithSummary(str("")))
	add("given none after a removal", "")
	if _, err := s.SetCurrent(two, p.ID, 1); err != nil {
		t.Fatal(err)
	}
	if cur, _ := s.Version(two, p.ID, 0); cur.Summary != "one" {
		t.Fatalf("after a rollback to 1: %q", cur.Summary)
	}
	add("given none after a rollback", "one")

	vs, err := s.Versions(two, p.ID)
	if err != nil || len(vs) != 9 || vs[8].Summary != "one" || vs[3].Summary != "three" {
		t.Fatalf("the list: %+v %v", vs, err)
	}
	long := make([]byte, 201)
	for i := range long {
		long[i] = 'a'
	}
	insert := `INSERT INTO page_versions (page_id, version, title, blocks, size_bytes, summary) VALUES ($1, $2, 't', '[]', 2, $3)`
	if _, err := pool.Exec(two, insert, p.ID, 90, string(long[:200])); err != nil {
		t.Fatalf("control: 200 characters: %v", err)
	}
	if _, err := pool.Exec(two, insert, p.ID, 91, string(long)); err == nil {
		t.Error("the database took a 201 character summary")
	}
}
