package plugins

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/dbtest"
)

// THE ONE OWNER FILTER (team sharing 2b.3b, #696 round 0, D2): since a team
// viewer plugin exists and 0127 shares `plugins` at operator, a member's
// session READS (and a manager's WRITES) their teams' plugin rows. Every path
// a person's page or a manager's team page reaches filters through
// ownedByPrincipal, in the store — so a new one is filtered by default.

// TestEveryPersonalPluginPathKeepsThePrincipalsOwn: user 2 MANAGES team 9131
// (synthetic ids), which owns a viewer plugin; user 2 owns one too. Under
// user 2's browser session (memberships carried, so row-level security alone
// would show and let them change the team's row) List, Revoke, SetDraftChecks,
// SetDeliverTo and MintHandoff each see user 2's OWN plugin only. CONTROL:
// under the team acting principal the team's plugin is listed and revoked.
//
// 🔴 RED at b26416f4: the store's reads carried no owner filter (the API
// filtered at five open-coded sites), so user 2's session listed, locked and
// revoked the team's plugin here.
func TestEveryPersonalPluginPathKeepsThePrincipalsOwn(t *testing.T) {
	s, _, dsn := pgStore(t)
	const team = int64(9131)
	dbtest.OwnerExec(t, dsn, `INSERT INTO users (id, role, kind, display_name) OVERRIDING SYSTEM VALUE VALUES (9131, 'member', 'team', 'filter-team')
		ON CONFLICT (id) DO NOTHING`)
	dbtest.OwnerExec(t, dsn, `INSERT INTO team_members (team_id, user_id, role, added_by) VALUES (9131, 2, 'manager', 1) ON CONFLICT DO NOTHING`)
	t.Cleanup(func() {
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugin_handoffs WHERE owner_id = 9131`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM plugins WHERE owner_id = 9131`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM team_members WHERE team_id = 9131`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM audit_log WHERE user_id = 9131 OR team_id = 9131`)
		dbtest.OwnerExec(t, dsn, `DELETE FROM users WHERE id = 9131`)
	})
	pats, err := ParseOrigins("https://*.viewer.example.net")
	if err != nil {
		t.Fatal(err)
	}
	viewer := func(ctx context.Context, name, entry string) Plugin {
		t.Helper()
		_, p, err := s.CreatePlugin(ctx, NewPlugin{Name: name, Label: name, Capabilities: []Capability{CapViewer},
			Origin: "https://*.viewer.example.net", EntryURL: entry})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	teamCtx := authz.WithPrincipal(context.Background(), authz.Principal{UserID: team, Team: true, Role: authz.RoleMember, Via: authz.ViaPlugin})
	teamPlugin := viewer(teamCtx, "filter-team-plugin", "https://t.viewer.example.net/e")
	ms, err := authz.NewMemberships([]authz.Membership{{Team: team, Role: authz.TeamManager}})
	if err != nil {
		t.Fatal(err)
	}
	mgr := authz.WithPrincipal(context.Background(), authz.Principal{UserID: 2, Role: authz.RoleMember, Via: authz.ViaSession, Teams: ms})
	own := viewer(mgr, "filter-own-plugin", "https://o.viewer.example.net/e")

	list, err := s.List(mgr)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, p := range list {
		names = append(names, p.Name)
	}
	if len(list) != 1 || list[0].ID != own.ID {
		t.Errorf("List as the manager's session: %v; want their own plugin alone", names)
	}
	if _, _, _, err := s.SetDraftChecks(mgr, teamPlugin.ID, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetDraftChecks on the team's plugin from the manager's session: %v; want ErrNotFound", err)
	}
	if _, _, err := s.SetDeliverTo(mgr, teamPlugin.ID, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetDeliverTo on the team's plugin from the manager's session: %v; want ErrNotFound", err)
	}
	if _, _, err := s.MintHandoff(mgr, teamPlugin.ID, HandoffIn{Target: HandoffTarget{Mirror: &MirrorTarget{Host: "ws", Session: "main", Window: "@1"}},
		Origins: pats}, time.Now()); !errors.Is(err, ErrNotFound) {
		t.Errorf("MintHandoff of the team's plugin from the manager's session: %v; want ErrNotFound", err)
	}
	if found, err := s.Revoke(mgr, teamPlugin.ID); err != nil || found {
		t.Errorf("Revoke of the team's plugin from the manager's session: found %v, %v; want not found", found, err)
	}
	// CONTROL: the team acting principal reaches the team's own row.
	tl, err := s.List(teamCtx)
	if err != nil || len(tl) != 1 || tl[0].ID != teamPlugin.ID {
		t.Fatalf("CONTROL: List as the team: %+v, %v; want the team's plugin alone", tl, err)
	}
	if found, err := s.Revoke(teamCtx, teamPlugin.ID); err != nil || !found {
		t.Fatalf("CONTROL: Revoke as the team: %v, %v", found, err)
	}
}

// pluginRowReads classes every function declaration of THIS package
// (internal/plugins) whose body spells `FROM plugins`, `UPDATE plugins` or
// `INTO plugins`: "own" functions must carry ownedByPrincipal (the one
// filter); the others say why they read rows a principal does not own, or
// need no filter. It fails when that set grows or shrinks.
//
// 🔴 ITS REACH (#696 round 1): it sees no other package, no `JOIN plugins`,
// and no SQL held in a package-level constant. The reads it does not see
// (internal/api's drafts, routes, retry and unrouted joins; internal/notes'
// ref lookups; internal/users' rotate marks) are not personal plugin pages:
// TestEveryPersonalPluginPathKeepsThePrincipalsOwn pins those by behaviour.
var pluginRowReads = map[string]string{
	"PGStore.List":    "own",
	"PGStore.Revoke":  "own",
	"setCapabilityTx": "own", // SetDraftChecks' and SetChiefExtension's one capability writer
	// 0141: a plugin's chief instructions, stored by its own token and
	// approved by its owner's session: both lock the principal's own plugin.
	"PGStore.PutChiefInstructions":     "own",
	"PGStore.ApproveChiefInstructions": "own",
	"PGStore.SetDeliverTo":             "own",
	"PGStore.MintHandoff":              "own",
	"PGStore.appMintChecks":            "own", // 0168: the five-live-app cap counts the principal's own
	"PGStore.Plugin":                   "by id: a message's own plugin, read where the message is (delivery under System, a session's route)",
	"PGStore.Authenticate":             "the token lookup, under System: how the owner is learned",
	// 0172: SERVER apps have no owner, so ownedByPrincipal can never match one:
	// each read is an explicit System read keyed on scope = 'server' and the
	// app's own id (or, fork 9, its entry URL).
	"PGStore.authenticateServerApp": "a server app's token lookup, under System: scope = 'server', no owner",
	"PGStore.mintServerHandoff":     "the mint's server arm, under System: scope = 'server', the app's id",
	"PGStore.MintShareHandoff":      "a session share holder's code, under System: owner_id = the share's owner, read live by the caller first (0213)",
	"PGStore.ViewerPluginsOf":       "a session share holder's Preview control, under System: owner_id = the share's owner (0213)",
	"PGStore.RedeemServerHandoff":   "the redeem's re-check of its own app, under System, held FOR SHARE: scope = 'server', the app's id",
	"PGStore.serverAppAtEntry":      "fork 9, under System on its own connection: a live server app's entry URL",
	"PGStore.InstallServerApp":      "an admin's install, under System: counts live server apps (scope = 'server')",
	"PGStore.RotateServerApp":       "an admin's rotate, under System: scope = 'server', the app's id",
	"PGStore.UninstallServerApp":    "an admin's uninstall, under System: scope = 'server', the app's id",
	"PGStore.SetServerAppHidden":    "a person's Hide/Show, under System: scope = 'server', the app's id",
	"linkAtInstall":                 "install --link-to, in the install's System transaction: the named source's scope and revoked_at FOR SHARE",
	// 0172, core PR 1h.2: the server apps' lists. Each reads every live
	// server app (scope = 'server') under System; the person's own state is
	// keyed on the principal's id, and the grant counts and states are THE
	// gate's (LiveServerGrants).
	"PGStore.ServerApps":        "an admin's list, under System: every live server app (scope = 'server')",
	"PGStore.VisibleServerApps": "a person's tabs, under System: live server apps the principal has not hidden",
	"PGStore.AccountServerApps": "a person's Account → Apps, under System: every live server app with the principal's own row",
	"PGStore.createPluginTx":    "an insert: owner_id is the principal's (the column's default)",
	"PGStore.submit":            "the plugin door: the token's own plugin id, locked",
	"PGStore.SetChiefSession":   "the plugin door's chief binding of the token's own plugin",
	"PGStore.pairMintable":      "a name's uniqueness among the pairing owner's own (owner_id = $1)",
	"PGStore.FileOutbound":      "an officer's draft names its owner's plugin (owner_id = $1)",
	"PGStore.FileReadback":      "an officer's read-back names its owner's plugin (owner_id = $1)",
	// 0248: the post-metric timer's owner list, under System, ids only; each
	// owner is then swept as that owner (internal/api sweepPostMetrics).
	"PGStore.PostMetricOwners": "the post-metric timer's owner list, under System: ids only, each swept as its owner",
	// 0248: the post-metric scheduler files reads of the principal's OWN
	// plugins only — a team's, which a member's principal also reads (0127),
	// would be filed as the team's rows and refused by its RLS.
	"schedulePostMetricsTx":    "own",
	"PGStore.AnswerPostMetric": "the presenting plugin's own read (m.plugin_id = its id): its name, read with it",
	"PGStore.ListPostMetrics":  "a named owner's reads (m.owner_id = $1), an officer's own (officer_post_metrics) or every officer's (GET /api/post-metrics): each read's plugin name",
	// JOIN plugins readers (the ledger matches JOIN since 0248; each existing
	// one classed by what bounds its rows):
	"PGStore.ApprovedChiefSections":    "a named owner's approved sections: c.owner_id = p.owner_id = $1",
	"PGStore.ContentTemplateForFiling": "the plugin of a named owner's own set (s.owner_id = $2), by name",
	"PGStore.LiveServerGrants":         "a server app's grants, under System: g.plugin_id = the app's id",
	"PGStore.QueuedForOwner":           "a named owner's queued messages (m.owner_id = $1) and their plugins' liveness",
	"PGStore.RoutableMessages":         "the plugin label of messages read under the message table's row-level security",
	"PGStore.outboundDraftCards":       "the plugin name and label of drafts read under row-level security and draftCards' filter",
	"PGStore.replyDraftCards":          "the plugin name and label of drafts read under row-level security and draftCards' filter",
	"PGStore.sweepReadbacks":           "the plugin name of read-backs read under the owner's row-level security (personal)",
	"checkStateFor":                    "a message's own plugin, by the message id: its draft_checks capability",
	// approved content sets (content_sets.go)
	"PGStore.CreateContentSet": "own",
	// auto-approval policies (content_policies.go)
	"PGStore.PutContentPolicy":  "own",
	"PGStore.ContentDue":        "the name of the plugin of one of the principal's own approved sets, read under row-level security",
	"PGStore.approvedTemplates": "the name of the plugin of an approved set the principal reads (its owner's own only when an owner is named: the relay key's read), read under row-level security",

	// 0154: a plugin's auto-start, written only by its owner's session
	// (autostartWriter) and read by the owner and the plugin's own door.
	"PGStore.SetAutostart":   "own",
	"PGStore.ClearAutostart": "own",
	"PGStore.AutostartOf":    "own",
	"PGStore.SetChiefJudges": "own",
	// O-B round 0: the feature registry's boolean, at boot under System
	// (internal/cmd/server pluginsBoundAtBoot), deployment-wide by design: it
	// answers EXISTS and hands on no row.
	"PGStore.AnyBoundToOfficer": "deployment-wide EXISTS for the feature registry, under System at boot: no row is handed on",
}

func TestEveryPluginRowReadSaysWhoseRowsItReads(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	found := map[string]string{}
	for _, fn := range files {
		if strings.HasSuffix(fn, "_test.go") {
			continue
		}
		src, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, fn, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			name := fd.Name.Name
			if fd.Recv != nil && len(fd.Recv.List) == 1 {
				rt := fd.Recv.List[0].Type
				if st, ok := rt.(*ast.StarExpr); ok {
					rt = st.X
				}
				if id, ok := rt.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			body := string(src[fset.Position(fd.Pos()).Offset:fset.Position(fd.End()).Offset])
			if !strings.Contains(body, "FROM plugins\n") && !strings.Contains(body, "FROM plugins ") && !strings.Contains(body, "UPDATE plugins") &&
				!strings.Contains(body, "INTO plugins") && !strings.Contains(body, "FROM plugins`") && !strings.Contains(body, "JOIN plugins ") {
				continue
			}
			class := "other"
			if strings.Contains(body, "ownedByPrincipal") {
				class = "own"
			}
			found[name] = class
		}
	}
	if len(found) < 6 {
		t.Fatalf("instrument check FAILED: %d plugin row readers found", len(found))
	}
	var names []string
	for n := range found {
		names = append(names, n)
	}
	for n := range pluginRowReads {
		if _, ok := found[n]; !ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		want, listed := pluginRowReads[n]
		got, ok := found[n]
		switch {
		case !listed:
			t.Errorf("%s reads plugins rows and is not in pluginRowReads: filter it through ownedByPrincipal, or say why not", n)
		case !ok:
			t.Errorf("pluginRowReads lists %s, which no longer reads plugins rows", n)
		case want == "own" && got != "own":
			t.Errorf("%s is classed own but does not filter through ownedByPrincipal", n)
		case want != "own" && got == "own":
			t.Errorf("%s filters through ownedByPrincipal; class it own", n)
		}
	}
}
