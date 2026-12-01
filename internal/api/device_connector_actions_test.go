package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/push"
)

// TestAConnectorRequestsPushOffersApproveAndDenyToAPersonsPhoneOnly: a
// person's connector request's push carries Approve and Deny (exact wire ids,
// labels and target) in payload v2, or Deny alone where no decision could
// approve it (connectorApprovalRefusal); a TEAM's carries none (a manager decides
// it as the team, and a phone acts only as its own owner); and the browser's
// payload never carries either, whatever the request.
func TestAConnectorRequestsPushOffersApproveAndDenyToAPersonsPhoneOnly(t *testing.T) {
	g := connectors.Grant{ID: 4021, AgentName: "worker-7", Connector: "svc"}
	const want = `[{"id":"connector_approve","label":"Approve","target":"4021"},{"id":"connector_deny","label":"Deny","target":"4021"}]`
	for _, c := range []struct {
		name       string
		team       bool
		approvable bool
		actions    string
	}{
		{"a person's request", false, true, want},
		{"a person's request no decision could approve", false, false, `[{"id":"connector_deny","label":"Deny","target":"4021"}]`},
		{"a team's request", true, true, "null"},
		{"a team's request no decision could approve", true, false, "null"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := connectorRequestNotification(g, "svc — work", "/connectors#connector-request-4021", c.team, c.approvable)
			if n.ID != "4021" || n.Tag != "connector-4021" || n.managersOnly != c.team {
				t.Fatalf("the notification: id %q tag %q managersOnly %v", n.ID, n.Tag, n.managersOnly)
			}
			p := push.Payload{Type: n.Type, ID: n.ID, Title: n.Title, Body: n.Body, Tag: n.Tag, Data: n.Data, Actions: n.Actions}
			got, _ := json.Marshal(p.V2().Actions)
			if string(got) != c.actions {
				t.Fatalf("payload v2's actions: %s; want %s", got, c.actions)
			}
			browser, _ := json.Marshal(p)
			if strings.Contains(string(browser), "connector_approve") || strings.Contains(string(browser), `"actions"`) {
				t.Fatalf("the browser's payload carries the phone's actions: %s", browser)
			}
		})
	}
}
