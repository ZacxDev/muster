// Package fleetstate names the fleet report's session states in the order
// and words every reader groups them by: the `muster fleet-report` verb's
// lines (cmd/muster) and the Work report page (internal/api, internal/ui).
// One table, so the two cannot drift into different headings or orders.
//
// It is a leaf: the CLI binary links it, and it imports nothing of this
// module.
package fleetstate

// Group is one state and its heading.
type Group struct {
	// State is the report's own word (a session's "state" field).
	State string
	// Heading is the group's heading, in plain words.
	Heading string
}

// Groups is every state the report carries, in the order a reader draws
// them: what waits on the owner first, then what is working, then what ended.
var Groups = []Group{
	{State: "waiting", Heading: "Waiting on you"},
	{State: "active", Heading: "Working now"},
	{State: "ended", Heading: "Finished"},
}
