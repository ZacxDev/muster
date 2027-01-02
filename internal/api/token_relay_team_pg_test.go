package api

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/apitokens"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
	"github.com/ZacxDev/muster/internal/users"
)

// TestARelayKeyNeverReadsATeamsTemplates: a team the key's owner manages
// has an APPROVED set for an officer of the SAME id as the key's read
// officer. Row-level security's team_read admits a team's sets to its
// members, so only an explicit owner predicate keeps them out: the key
// reads its owner's own templates and none of the team's — and the store
// read the route makes, under a principal that DOES carry the team, lists
// none of them either. CONTROL: the store's unscoped read, under that
// principal, does see the team's template (the fixture can leak).
func TestARelayKeyNeverReadsATeamsTemplates(t *testing.T) {
	w := newContentWorld(t)
	sys := authz.System(context.Background())
	team, err := users.NewPG(w.f.pool).CreateTeam(sys, users.Actor{UserID: 1, Via: authz.ViaSession}, "relay-team-"+strconv.FormatInt(time.Now().UnixNano(), 36), 1)
	if err != nil {
		t.Fatal(err)
	}
	dsn := dbtest.DSN(t)
	var plugin, set int64
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugins (owner_id, name, label, token_hash, data_scope, capabilities)
		VALUES ($1, 'team-relay-tpl', 'Relay', 'h-team-relay-tpl', 'example', '{messages,draft_checks}') RETURNING id`, team.ID).Scan(&plugin); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { dbtest.OwnerExec(t, dsn, `DELETE FROM plugins WHERE id = `+strconv.FormatInt(plugin, 10)) })
	if err := w.f.pool.QueryRow(sys, `INSERT INTO plugin_content_sets (owner_id, plugin_id, officer, title, set_sha256, expires_at, status, decided_at)
		VALUES ($1, $2, $3, 'Team openers', repeat('a', 64), now() + interval '30 days', 'approved', now()) RETURNING id`, team.ID, plugin, builtinOfficerID).Scan(&set); err != nil {
		t.Fatal(err)
	}
	const teamBody = "TEAM CANARY {{name}}"
	if _, err := w.f.pool.Exec(sys, `INSERT INTO plugin_content_templates (owner_id, set_id, key, venue, target_kind, body, body_sha256, slots, step)
		VALUES ($1, $2, 'team-opener', 'example.forum', 'dm', $3, encode(sha256(convert_to($3, 'UTF8')), 'hex'), '{"name":{"max_len":20}}'::jsonb, 1)`,
		team.ID, set, teamBody); err != nil {
		t.Fatal(err)
	}
	// The owner's own approved set, for the same officer: the control the key must still read.
	own := w.approveSet(t, w.createTemplateSet(t, 5, openerTemplate()).ID)

	// CONTROL: under a principal that carries the team, the unscoped read sees the team's template.
	p := w.srv.principalFor(sys, 1, authz.ViaSession)
	teamCtx := authz.WithPrincipal(context.Background(), p)
	all, err := w.ps.ApprovedTemplates(teamCtx, builtinOfficerID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	sawTeam := false
	for _, tm := range all {
		sawTeam = sawTeam || tm.Body == teamBody
	}
	if !sawTeam {
		t.Fatalf("control: the unscoped read under a team-carrying principal does not see the team's template (%d templates): the fixture cannot leak", len(all))
	}
	// The relay read, under the same principal: the owner's own only.
	rel, err := w.ps.ApprovedTemplatesWithUse(teamCtx, 1, builtinOfficerID, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if len(rel) != 1 || rel[0].TemplateID != own.Templates[0].ID {
		t.Fatalf("the relay read under a team-carrying principal: %+v; want the owner's one template", rel)
	}
	// And over the route.
	tok, err := apitokens.New()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.f.pool.Exec(sys, `INSERT INTO api_tokens (user_id, name, token_hash, scope, relay_read_officer, relay_queue_officer)
		VALUES (1, 'relay', $1, 'officer-relay', $2, 'marketing:relayjudge2')`, apitokens.Hash(tok), builtinOfficerID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = w.f.pool.Exec(sys, `DELETE FROM api_tokens WHERE token_hash = $1`, apitokens.Hash(tok)) })
	rec := w.do(http.MethodGet, "/api/token-relay/templates", "", bearerTok(tok))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "TEAM CANARY") || !strings.Contains(rec.Body.String(), `"template":`+strconv.FormatInt(own.Templates[0].ID, 10)) {
		t.Fatalf("the route: %d %s; want the owner's template and not the team's", rec.Code, rec.Body)
	}
}
