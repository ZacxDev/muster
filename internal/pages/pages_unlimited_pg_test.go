package pages

import (
	"testing"

	"github.com/ZacxDev/muster/internal/dbtest"
)

// AN OWNER MAY HAVE ANY NUMBER OF PAGES: neither way of making one refuses
// for how many there are. 1203 is past the 200 an owner was once held to and
// past ListLimit, so neither number stops a create.
func TestAnOwnerMayHaveAnyNumberOfPages(t *testing.T) {
	f := newTeamFixture(t)
	dbtest.OwnerExec(t, f.dsn, `INSERT INTO pages (owner_id, title, mirror_host)
		SELECT o, 'seed ' || g, 'seed-host' FROM unnest($1::bigint[]) o, generate_series(1, 1203) g`, []int64{f.creator, f.teamA})
	b, n := blocksOf(t, qBlocks)
	if _, _, err := f.s.Create(f.person(t, f.creator), hostW, "one more", b, n); err != nil {
		t.Errorf("a person's page past 1203: %v", err)
	}
	if _, _, created, err := f.s.PublishOfficerPage(asTeam(f.teamA), Creator{AgentID: 901, Label: "officer"}, "officer-1", "one more", b, n); err != nil || !created {
		t.Errorf("an officer's first page past 1203: created %v, %v", created, err)
	}
}
