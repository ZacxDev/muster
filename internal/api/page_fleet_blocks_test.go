package api

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/pages"
)

// TestThePageToolsOfferTheFleetBlocks: the blocks schema every page writer
// (page_create, page_update, officer_page_publish) takes names the session,
// fleet and officers blocks, their JSON shape in its description (what the
// chief model reads), and each field with its enum and required set — the
// same shape pages.Parse takes.
func TestThePageToolsOfferTheFleetBlocks(t *testing.T) {
	s := pageBlocksSchema()
	props := s["items"].(map[string]any)["properties"].(map[string]any)
	types := props["type"].(map[string]any)["enum"].([]string)
	for _, want := range []string{pages.BlockSession, pages.BlockFleet, pages.BlockOfficers} {
		if !contains(types, want) {
			t.Errorf("the type enum %q lacks %q", types, want)
		}
	}
	desc := s["description"].(string)
	for _, want := range []string{
		`{type:"session", session:{name, state, host?, status?, last_active?, url?, messages?:[{text, at, nudge?}]}}`,
		`{type:"fleet", label?, sessions:[ …the session object above… ]}`,
		`{type:"officers", label?, officers:[{name, mode, running, spend_today?, budget_daily?, cost_24h?, cost_7d?, tokens_24h?, model?, url?}]}`,
		"A fleet report is a fleet block and an officers block",
		"a fleet 200 sessions (each 200 messages), an officers block 50 officers",
	} {
		if !strings.Contains(desc, want) {
			t.Errorf("the blocks' description lacks %q", want)
		}
	}

	session := props["session"].(map[string]any)
	if got := session["required"].([]string); !reflect.DeepEqual(got, []string{"name", "state"}) {
		t.Errorf("a session's required fields: %q", got)
	}
	sp := session["properties"].(map[string]any)
	if got := sp["state"].(map[string]any)["enum"].([]string); !reflect.DeepEqual(got, []string{"waiting", "busy", "idle"}) {
		t.Errorf("a session's states: %q", got)
	}
	for _, f := range []string{"name", "state", "host", "status", "last_active", "url", "messages"} {
		if _, ok := sp[f]; !ok {
			t.Errorf("a session has no %q", f)
		}
	}
	msg := sp["messages"].(map[string]any)["items"].(map[string]any)
	if got := msg["required"].([]string); !reflect.DeepEqual(got, []string{"text", "at"}) {
		t.Errorf("a message's required fields: %q", got)
	}
	if _, ok := msg["properties"].(map[string]any)["nudge"]; !ok {
		t.Error("a message has no nudge")
	}
	// A fleet's item IS a session block's session.
	if got := props["sessions"].(map[string]any)["items"]; !reflect.DeepEqual(got.(map[string]any)["properties"], sp) {
		t.Error("a fleet's session is not a session block's session")
	}
	off := props["officers"].(map[string]any)["items"].(map[string]any)
	if got := off["required"].([]string); !reflect.DeepEqual(got, []string{"name", "mode", "running"}) {
		t.Errorf("an officer's required fields: %q", got)
	}
	op := off["properties"].(map[string]any)
	if got := op["mode"].(map[string]any)["enum"].([]string); !reflect.DeepEqual(got, []string{"live", "shadow"}) {
		t.Errorf("an officer's modes: %q", got)
	}
	for _, f := range []string{"spend_today", "budget_daily", "cost_24h", "cost_7d"} {
		if typ := op[f].(map[string]any)["type"]; typ != "number" {
			t.Errorf("an officer's %s is %v, want a number", f, typ)
		}
	}
	if typ := op["tokens_24h"].(map[string]any)["type"]; typ != "integer" {
		t.Errorf("an officer's tokens_24h is %v, want an integer", typ)
	}
	if !strings.Contains(officerPageToolDef().Description, "session, fleet, officers") {
		t.Error("officer_page_publish does not name the fleet blocks")
	}
}

// TestTheFleetSchemasExampleParses: the worked example the docs give for each
// fleet block (docs/pages.md "Sessions and officers") is a page Parse takes.
func TestTheFleetSchemasExampleParses(t *testing.T) {
	raw := `[{"type":"session","session":{"name":"api refactor","state":"waiting","host":"laptop","status":"Asked which migration to run first",` +
		`"last_active":"2026-12-06T14:05:00Z","url":"/agents/12","messages":[{"text":"Split the PR in two","at":"2026-12-06T13:40:00Z"},` +
		`{"text":"Continue","at":"2026-12-06T13:55:00Z","nudge":true}]}},` +
		`{"type":"fleet","label":"Sessions","sessions":[{"name":"api refactor","state":"waiting","url":"/agents/12"},{"name":"docs pass","state":"busy","host":"workbench-box"},{"name":"old spike","state":"idle"}]},` +
		`{"type":"officers","label":"Officers","officers":[{"name":"Ops","mode":"live","running":true,"spend_today":2.1,"budget_daily":5,"cost_24h":3.1,"cost_7d":18.4,"tokens_24h":1200000,"model":"a-model","url":"/agents/3"},` +
		`{"name":"Scout","mode":"shadow","running":false}]}]`
	if _, _, err := pages.Parse([]byte(raw)); err != nil {
		t.Fatalf("the docs' example: %v", err)
	}
}
