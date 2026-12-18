package api

import (
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
	"github.com/ZacxDev/muster/internal/officers"
)

// TestABuiltinHostOfficersFirstMessageFitsAHostSpawn: the first message of a
// builtin host officer with everything its kickoff can list — a repository,
// a connector, outbound drafts and contacts granted — fits a host spawn
// (mirror.MaxSpawnPrompt), with room to spare for a longer id or host name.
// A kickoff that outgrows it is refused at every start ("its first message is
// N bytes, over a host spawn's 8192"): the officer never runs.
func TestABuiltinHostOfficersFirstMessageFitsAHostSpawn(t *testing.T) {
	list, err := officers.Parse(`[{"id":"marketing:example","backend":"builtin","runtime":"host","host":"host-alpha","repo":"example-org/example-repo","connectors":["pg-example"]}]`,
		func(string) string { return "" }, "muster-agent-")
	if err != nil {
		t.Fatal(err)
	}
	prompt := officerSpawnPrompt(officers.KickoffTextWith(list[0], 1, officers.KickoffGrants{OutboundDrafts: true, Contacts: true}))
	const room = 512
	if n := len(prompt); n > mirror.MaxSpawnPrompt-room {
		t.Fatalf("the first message is %d bytes; a host spawn takes %d, and this leaves less than %d to spare", n, mirror.MaxSpawnPrompt, room)
	}
}
