package pages

import (
	"errors"
	"strconv"
	"testing"
)

// AN OWNER'S PUBLISH (Store.AddVersionAsOwner): a script holding the owner's
// personal token — no creator — adds the next version of the owner's OWN
// page, under the page row's lock, always rolling and guarded by an
// expected current version.

func publishOpt(by string, ifVersion *int) OwnerPublish {
	return OwnerPublish{By: by, IfVersion: ifVersion}
}

func intp(n int) *int { return &n }

// TestAnOwnerPublishesTheirOwnPageWhoeverMadeIt: the owner adds version 2 of
// a page a mirrored host made — no creator named — and it is current, with
// the label it was given; a title of "" keeps the page's; another member's
// principal finds no such page and writes nothing.
func TestAnOwnerPublishesTheirOwnPageWhoeverMadeIt(t *testing.T) {
	s, pool := pgStore(t)
	two, three := asUser(2), asUser(3)
	b, n := markdownBlocks(t, "v1")
	p, _, err := s.Create(two, hostW, "Dashboard", b, n)
	if err != nil {
		t.Fatal(err)
	}
	b2, n2 := markdownBlocks(t, "v2")
	got, v, err := s.AddVersionAsOwner(two, p.ID, "", b2, n2, publishOpt("API (token nightly)", nil))
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != p.ID || v.Version != 2 || got.CurrentVersion != 2 || got.Title != "Dashboard" || v.CreatedBy != "API (token nightly)" {
		t.Fatalf("the publish: page %+v version %+v", got, v)
	}
	if cur, _ := s.Version(two, p.ID, 0); cur.Version != 2 || cur.Blocks[0].Text != "v2" || cur.CreatedBy != "API (token nightly)" {
		t.Fatalf("the current version: %d %q by %q", cur.Version, cur.Blocks[0].Text, cur.CreatedBy)
	}
	var rolling bool
	if err := pool.QueryRow(two, `SELECT rolling_versions FROM pages WHERE id = $1`, p.ID).Scan(&rolling); err != nil || !rolling {
		t.Fatalf("an owner's publish did not make the page rolling: %v %v", rolling, err)
	}
	if _, _, err := s.AddVersionAsOwner(three, p.ID, "Taken", b2, n2, publishOpt("API", nil)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another member's publish: %v; want ErrNotFound", err)
	}
	if got := versionNumbers(t, s, p.ID); got != "2,1" {
		t.Fatalf("held %s after another member's publish; want 2,1", got)
	}
}

// TestAnOwnerPublishIsRefusedATeamsPage: a TEAM's page, which the creator's
// own session principal reads (the control: row-level security shows it), is
// no such page to that principal's owner publish, and gains no version. The
// owner_id filter, not row-level security, refuses it.
func TestAnOwnerPublishIsRefusedATeamsPage(t *testing.T) {
	f := newTeamFixture(t)
	p := f.teamPage(t, f.teamA, "Team board")
	ctx := f.person(t, f.creator)
	if _, err := f.s.Page(ctx, p.ID); err != nil {
		t.Fatalf("CONTROL: the creator's session does not read the team's page (%v): the refusal below is untested", err)
	}
	b, n := markdownBlocks(t, "from a script")
	if _, _, err := f.s.AddVersionAsOwner(ctx, p.ID, "", b, n, publishOpt("API", nil)); !errors.Is(err, ErrNotFound) {
		t.Fatalf("an owner publish of a team's page by its creator's principal: %v; want ErrNotFound", err)
	}
	if cur, err := f.s.Version(asTeam(f.teamA), p.ID, 0); err != nil || cur.Version != 2 {
		t.Fatalf("the team's page is at %d (%v); want 2, nothing written", cur.Version, err)
	}
}

// TestAnOwnerPublishChecksTheExpectedVersion: IfVersion equal to the current
// version publishes; any other is a *StaleVersionError carrying the current
// one, and no version is written — after a rollback too, where the current
// version is not the newest.
func TestAnOwnerPublishChecksTheExpectedVersion(t *testing.T) {
	s, _ := pgStore(t)
	two := asUser(2)
	b, n := markdownBlocks(t, "v1")
	p, _, err := s.Create(two, hostW, "Board", b, n)
	if err != nil {
		t.Fatal(err)
	}
	if _, v, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", intp(1))); err != nil || v.Version != 2 {
		t.Fatalf("if_version 1 on a page at 1: %+v %v", v, err)
	}
	for _, stale := range []int{1, 3, 0} {
		_, _, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", intp(stale)))
		var e *StaleVersionError
		if !errors.As(err, &e) || !errors.Is(err, ErrStaleVersion) || e.Current != 2 {
			t.Fatalf("if_version %d on a page at 2: %v; want a StaleVersionError at 2", stale, err)
		}
	}
	if got := versionNumbers(t, s, p.ID); got != "2,1" {
		t.Fatalf("held %s after stale publishes; want 2,1", got)
	}
	if _, err := s.SetCurrent(two, p.ID, 1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", intp(2))); !errors.Is(err, ErrStaleVersion) {
		t.Fatalf("if_version 2 (the newest) after a rollback to 1: %v; want ErrStaleVersion", err)
	}
	if _, v, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", intp(1))); err != nil || v.Version != 3 {
		t.Fatalf("if_version 1 (current after the rollback): %+v %v", v, err)
	}
}

// TestAnOwnerPublishAlwaysRolls: with the cap lowered to 4 and the page
// published past it, each owner publish drops the oldest version nothing
// references — never the current one, never one a response names — and a
// page whose every older version is referenced refuses (ErrTooMany),
// writing nothing. The page stays rolling for its creator's updates too.
func TestAnOwnerPublishAlwaysRolls(t *testing.T) {
	defer func(v int) { MaxVersionsPerPage = v }(MaxVersionsPerPage)
	MaxVersionsPerPage = 4
	s, pool := pgStore(t)
	two := asUser(2)
	b, n := blocksOf(t, `[{"type":"markdown","text":"x"},{"type":"question","id":"q1","label":"Ok?"}]`)
	p, _, err := s.Create(two, hostW, "R", b, n)
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 4; i++ {
		if _, _, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", nil)); err != nil {
			t.Fatalf("version %d: %v", i, err)
		}
	}
	// A response at version 1 (the oldest), and version 2 made current.
	l, err := s.CreateLink(two, p.ID, LinkLive, "you", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.AddResponse(two, l, 1, "q1", KindSubmit, []byte(`{"answer":"yes"}`), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetCurrent(two, p.ID, 2); err != nil {
		t.Fatal(err)
	}
	// 1 has a response and 2 is current, so 5 drops 3; then 5 is current,
	// so 6 drops 2 (unreferenced now), and 1 stays.
	for _, step := range []struct {
		version int
		held    string
	}{{5, "5,4,2,1"}, {6, "6,5,4,1"}} {
		_, v, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", nil))
		if err != nil || v.Version != step.version {
			t.Fatalf("publish of %d at the cap: %+v %v", step.version, v, err)
		}
		if got := versionNumbers(t, s, p.ID); got != step.held {
			t.Fatalf("held %s after version %d; want %s (the response's 1 kept, and the current version when written)", got, step.version, step.held)
		}
	}
	var rolling bool
	if err := pool.QueryRow(two, `SELECT rolling_versions FROM pages WHERE id = $1`, p.ID).Scan(&rolling); err != nil || !rolling {
		t.Fatalf("the page is not rolling after owner publishes: %v %v", rolling, err)
	}
	if _, v, err := s.AddVersion(two, hostW, p.ID, "R", b, n); err != nil || v.Version != 7 {
		t.Fatalf("the creator's update of the now-rolling page: %+v %v", v, err)
	}
	// 7 dropped 4 (6 was current, 1 has a response). Responses at every
	// held version but the current: nothing may go.
	for _, v := range []int{6, 5} {
		if _, err := s.AddResponse(two, l, v, "q1", KindSubmit, []byte(`{"answer":"yes"}`), ""); err != nil {
			t.Fatal(err)
		}
	}
	if got := versionNumbers(t, s, p.ID); got != "7,6,5,1" {
		t.Fatalf("held %s; want 7,6,5,1", got)
	}
	if _, _, err := s.AddVersionAsOwner(two, p.ID, "", b, n, publishOpt("API", nil)); !errors.Is(err, ErrTooMany) {
		t.Fatalf("every older version referenced: %v; want ErrTooMany", err)
	}
	if got := versionNumbers(t, s, p.ID); got != "7,6,5,1" {
		t.Fatalf("a refused publish changed the page: held %s", got)
	}
}

// TestVersionsListsEveryVersion: Store.Versions returns every version,
// newest first, whatever VersionListLimit (lowered to 3 here) — the cut is
// the drawing caller's, so Make current can reach any of them.
func TestVersionsListsEveryVersion(t *testing.T) {
	defer func(v int) { VersionListLimit = v }(VersionListLimit)
	VersionListLimit = 3
	s, _ := pgStore(t)
	two := asUser(2)
	b, n := markdownBlocks(t, "v")
	p, _, err := s.Create(two, hostW, "Many", b, n)
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 7; i++ {
		if _, _, err := s.AddVersion(two, hostW, p.ID, "Many v"+strconv.Itoa(i), b, n); err != nil {
			t.Fatal(err)
		}
	}
	if got := versionNumbers(t, s, p.ID); got != "7,6,5,4,3,2,1" {
		t.Fatalf("listed %s; want every version, 7,6,5,4,3,2,1", got)
	}
}
