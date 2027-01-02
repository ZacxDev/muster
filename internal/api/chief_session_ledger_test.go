package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The pickers a chat writer can choose a session with, by name — the store's
// own (agents.Store / SessionRuntimeStore / ChatStore) and this package's
// helpers over them. A call to any of them in production code is a site.
var chiefSessionPickers = map[string]bool{
	"DefaultSession": true, "LatestOrCreateSession": true, "CreateSession": true, "CreateSessionOn": true,
	"FreshPrimary": true, "primarySession": true, "deliverySession": true, "chiefPrimaryID": true,
	"chiefOpenSession": true, "chiefLastViewed": true, "LastViewedSession": true,
}

// TestEveryChiefSessionPickerIsLedgered is THE LEDGER behind primarySession's
// header (chief_chats.go): every place in the module's production code that
// picks a chat session to write into or run a turn in — and what it is for —
// is listed here, so a new writer must say which rule it follows, and one that
// stops following it shows up in review. Compared BOTH WAYS: an unlisted site
// fails, and so does a listed site that is gone.
//
// The classes:
//
//	PRIMARY     a delivery to the chief: goes through primarySession (or its two
//	            wrappers, deliverySession and chiefPrimaryID), the one place.
//	ONE-PLACE   the one place itself (primarySession, deliverySession, the
//	            Deliverer's fallback when it has no Primary hook) and the store's
//	            own election.
//	OWNER       the owner chose the chat: a ?session the page names, a side chat
//	            or fresh primary they asked for, the chat they opened.
//	NOT-A-DELIVERY  a session for something that is not a delivery into a
//	            chief's chat: a new agent's first turn, a job's own session, an
//	            officer's, a read.
//
// ⚠ IT IS STRUCTURAL: it pins WHICH picker each site calls, not that the site
// is reachable for the chief. The behaviour is TestDeliveriesGoOnlyToThePrimaryChat.
func TestEveryChiefSessionPickerIsLedgered(t *testing.T) {
	want := map[string]string{
		// --- the one place, and the store's election under it
		"internal/api/session_runtime.go (*Server).primarySession → DefaultSession":         "ONE-PLACE",
		"internal/api/session_runtime.go (*Server).primarySession → LatestOrCreateSession":  "ONE-PLACE (a store without 0030)",
		"internal/api/session_runtime.go (*Server).deliverySession → primarySession":        "ONE-PLACE (the chief)",
		"internal/api/session_runtime.go (*Server).deliverySession → LatestOrCreateSession": "NOT-A-DELIVERY (a non-chief agent's latest)",
		"internal/agents/pgstore.go (*PGStore).DefaultSession → LatestOrCreateSession":      "ONE-PLACE (the election)",
		"internal/plugins/deliver.go (*Deliverer).session → DefaultSession":                 "ONE-PLACE (no Primary hook: the store's default)",
		"internal/plugins/deliver.go (*Deliverer).session → CreateSession":                  "ONE-PLACE (a store without 0030: a session per plugin)",
		"internal/api/session_routes.go (*Server).chiefPrimaryID → primarySession":          "ONE-PLACE (by agent id)",

		// --- deliveries to the chief: the primary
		"internal/api/agent_outcome.go (*Server).writeChiefNote → primarySession":              "PRIMARY (outcome, host dispatch and proposal notes)",
		"internal/api/chief_ask_tool.go (*Server).putQuestionToChief → primarySession":         "PRIMARY (a session's question)",
		"internal/api/officer_task_handoff.go (*Server).putHandoffToChief → primarySession":    "PRIMARY (an officer's task hand-off)",
		"internal/api/updates.go (*Server).updateByChief → primarySession":                     "PRIMARY (an admin's update request)",
		"internal/api/chief_proposal.go (*Server).ownerViewLine → primarySession":              "PRIMARY (a read of the primary)",
		"internal/api/machine_agents.go (*Server).handleAPIAgentSendMessage → deliverySession": "PRIMARY (`muster chief ask`)",
		"internal/api/task_routing.go (*Server).forwardToTaskAgent → deliverySession":          "PRIMARY (a task mention of the chief)",
		"internal/api/attention_delivery.go (*Server).answerSession → primarySession":          "PRIMARY (an answer with no asking chat)",
		"internal/api/session_routes.go (*Server).routeChiefSession → chiefPrimaryID":          "PRIMARY (a route's note, answer and hand-back)",
		"internal/api/plugin_drafts.go (*Server).noteDraftRefusedToChief → chiefPrimaryID":     "PRIMARY (a refused draft)",
		"internal/api/pr_closed.go (*Server).settleClosedPRMessage → chiefPrimaryID":           "PRIMARY (a closed PR)",
		"internal/api/view_chief.go (*Server).handleViewChief → primarySession":                "PRIMARY (a line typed on a session's view goes to the primary)",
		"internal/api/view_chief.go (*Server).handleViewChiefLog → primarySession":             "PRIMARY (a read of it)",
		"internal/api/device_chief_message.go (*Server).sendChiefMessage → primarySession":     "PRIMARY (a paired phone's signed message)",
		"internal/api/chief_panel_ui.go (*Server).writeChiefPanelBodyWith → primarySession":    "PRIMARY (the panel elects it)",
		// The fleet digest's Fleet side chat (fleet_digest.go): the owner's tap opens it,
		// a side chat of its own, never the primary (operator decision, the plan's A5).
		"internal/api/fleet_digest.go (*Server).fleetChat → primarySession":  "OWNER (the primary elected first, so the Fleet chat cannot be taken for it)",
		"internal/api/fleet_digest.go (*Server).fleetChat → CreateSessionOn": "OWNER (the Fleet side chat, on its own lane)",
		"internal/api/fleet_digest.go (*Server).fleetChat → CreateSession":   "OWNER (the Fleet side chat, a legacy chief)",

		// --- the owner chose the chat
		"internal/api/agents.go (*Server).pickViewedSession → primarySession":              "OWNER (a ?session= naming no chat of the chief's: its primary)",
		"internal/api/agents.go (*Server).pickViewedSession → chiefOpenSession":            "OWNER (no ?session=: the chat the owner was on last)",
		"internal/api/agents.go (*Server).pickViewedSession → chiefLastViewed":             "OWNER (a READ-ONLY view, the Terminal, no ?session=: the chat the owner was on last, electing nothing)",
		"internal/api/agents.go (*Server).handleAgentDetail → chiefOpenSession":            "OWNER (a list link to the chief: the chat the owner was on last)",
		"internal/api/nav_agents.go (*Server).homeResolve → chiefLastViewed":               "OWNER (home: the chat the owner was on last, a read)",
		"internal/api/chief_open_session.go (*Server).chiefOpenSession → chiefLastViewed":  "OWNER (the chat the owner was on last)",
		"internal/api/chief_open_session.go (*Server).chiefLastViewed → LastViewedSession": "OWNER (a read: the chat the owner was on last)",
		"internal/api/chief_open_session.go (*Server).chiefOpenSession → primarySession":   "OWNER (none viewed yet, or it is archived: the primary)",
		// pickViewedSession (any other agent's page) and resolveSession (no
		// ?session on the socket or the composer) pick through latestSessionFor:
		// the agent's latest, never a person's chat with an officer.
		"internal/api/agents.go (*Server).latestSessionFor → LatestOrCreateSession":         "OWNER (any other agent's page; no ?session on the socket or the composer — never a person's officer chat)",
		"internal/api/team_agents.go (*Server).resolveTurnSession → deliverySession":        "PRIMARY (a member's message to a team agent: its one shared room)",
		"internal/api/agents.go (*Server).handleAgentSessionCreate → LatestOrCreateSession": "OWNER (New chat on a page)",
		"internal/api/agents.go (*Server).handleAgentSessionCreate → CreateSession":         "OWNER (New chat on a page)",
		"internal/api/agents.go (*Server).activeNotificationRows → LatestOrCreateSession":   "NOT-A-DELIVERY (a deep link)",
		"internal/api/session_runtime.go (*Server).createRuntimeSession → CreateSessionOn":  "OWNER (the runtime picker)",
		"internal/api/chief_chats.go (*Server).openSideChatOn → CreateSession":              "OWNER (a side chat)",
		"internal/api/chief_chats.go (*Server).openSideChatOn → CreateSessionOn":            "OWNER (a side chat, its own lane or opencode server)",
		"internal/api/chief_chats.go (*Server).handleChiefSideChat → primarySession":        "OWNER (elects the primary first)",
		"internal/api/chief_chats.go (*Server).setChatArchived → primarySession":            "OWNER (archive leaves you on the primary)",
		// The fresh primary's one switch (switchPrimary): the owner's
		// Fresh primary, and the automatic rollover, which reads the primary
		// it judges first.
		"internal/api/chief_chats.go (*Server).switchPrimary → primarySession": "OWNER (elects the primary first)",
		"internal/api/chief_chats.go (*Server).switchPrimary → FreshPrimary":   "OWNER (a fresh primary: the owner's, the automatic rollover's, or an OpenRouter primary moved to Claude)",
		// The owner's Primary model pick (chief_primary_model.go): reads the
		// primary to tell whether it is already on the pick.
		"internal/api/chief_primary_model.go (*Server).handleChiefPrimaryModel → primarySession": "OWNER (a read: is the primary already on the model picked)",
		"internal/api/chief_primary_rollover.go (*Server).rollChiefPrimary → primarySession":     "PRIMARY (a read of the primary whose context is judged)",
		// The plugin Deliverer's BeforeTurn: under the delivery's claim, the
		// primary whose fill is judged against the hard limit; the delivery
		// itself then picks its session through the Deliverer's Primary.
		"internal/api/chief_primary_rollover.go (*Server).rollPrimaryBeforeDelivery → primarySession": "PRIMARY (a read of the primary whose context is judged against the hard limit, before a delivery picks its session)",
		"internal/api/chief_continue.go (*Server).handleChiefContinue → primarySession":               "OWNER (elects the primary first, so it is refused as a source)",
		"internal/api/chief_limit.go (*Server).handleChiefFallback → primarySession":                  "OWNER (elects the primary first, so the OpenRouter chat cannot be taken for it)",

		// --- not a delivery into a chief's chat
		"internal/agentkickoff/agentkickoff.go (*Deliverer).deliver → LatestOrCreateSession": "NOT-A-DELIVERY (a new agent's first turn: its first session)",
		"internal/api/jobs.go (*Server).jobSession → CreateSessionOn":                        "NOT-A-DELIVERY (a job's own session)",
		"internal/api/jobs.go (*Server).jobSession → CreateSession":                          "NOT-A-DELIVERY (a job's own session)",
		"internal/api/officers.go Reprompt → LatestOrCreateSession":                          "NOT-A-DELIVERY (an officer instance)",
		"internal/api/ask_media.go (*Server).lastAssistantWords → deliverySession":           "NOT-A-DELIVERY (a read: the asking agent's last words, an ask's fallback why)",
		// The public demo's seed: the invented transcript of a seeded agent
		// that never runs (named docs-sweeper-<id> and the like, never a
		// chief), written into its first session.
		"internal/demoseed/demoseed.go (*Seeder).seedUser → LatestOrCreateSession": "NOT-A-DELIVERY (a demo agent's seeded transcript: its first session)",
		// opencode's own sessions (an opencode server's API), not chat_sessions rows.
		"internal/cmd/host/opencode_launch.go runOpenCodeLaunch → CreateSession":                    "NOT-A-DELIVERY (an opencode session)",
		"internal/mirrorhost/agentspawn_opencode.go (*openCodeSpawn).createSession → CreateSession": "NOT-A-DELIVERY (an opencode session)",
		"cmd/ccd/opencode_tui.go (*lanes).ensureOCSession → CreateSession":                          "NOT-A-DELIVERY (an opencode lane's own session, in its server: its first turn or its Terminal's open)",
		"cmd/ccd/opencode_tui_check.go runOpencodeTUICheck → CreateSession":                         "NOT-A-DELIVERY (ccd opencode-check's second session, in its throwaway server)",
		"internal/agents/chief_chats.go (*PGStore).SetArchived → DefaultSession":                    "ONE-PLACE (elects a primary before archiving, F4)",
		"internal/agents/pgstore.go (*PGStore).DefaultSession → CreateSession":                      "ONE-PLACE (every session archived: a new primary)",
	}
	got := chiefSessionPickerSites(t)
	have := map[string]bool{}
	for _, s := range got {
		have[s] = true
	}
	var extra, gone []string
	for _, s := range got {
		if _, ok := want[s]; !ok {
			extra = append(extra, s)
		}
	}
	for s := range want {
		if !have[s] {
			gone = append(gone, s)
		}
	}
	sort.Strings(extra)
	sort.Strings(gone)
	if len(extra) > 0 {
		t.Errorf("a session picker this ledger does not classify — say which rule it follows (a delivery to the chief goes "+
			"through primarySession):\n  %s", strings.Join(extra, "\n  "))
	}
	if len(gone) > 0 {
		t.Errorf("ledgered session pickers that are gone — remove them:\n  %s", strings.Join(gone, "\n  "))
	}
	// Positive control: the scanner reads the module, and sees both a store
	// picker and a helper.
	if !have["internal/api/agent_outcome.go (*Server).writeChiefNote → primarySession"] ||
		!have["internal/agents/pgstore.go (*PGStore).DefaultSession → LatestOrCreateSession"] {
		t.Fatalf("the scanner missed known sites (%d found); it is not reading the module", len(got))
	}
}

// TestEveryTurnDoorCountsTheSession: the doors that count a turn for
// "working…" (countSessionTurn) are exactly these — every one that runs a
// turn in a stored session. A door that stops counting leaves open chats
// without the row; a new counter must be one of them.
func TestEveryTurnDoorCountsTheSession(t *testing.T) {
	want := []string{
		"internal/api/agent.go (*Server).gatewayTurn → countSessionTurn",
		"internal/api/agent_send.go (*Server).startAgentTurn → countSessionTurn",
		// A message that waited for its agent to wake.
		"internal/api/agent_wake.go (*Server).deliverOne → countSessionTurn",
		"internal/api/agents.go (*Server).chatTurn → countSessionTurn",
		"internal/api/agents.go (*Server).handleAgentWS → countSessionTurn",
		"internal/api/chat_busy.go (*Server).chatTurnWhenFree → countSessionTurn",
		// Not a turn door: a continued chat is counted as working while the OLD
		// chat writes its handover, so a page on it shows "working…" from the
		// first moment (chief_continue.go).
		"internal/api/chief_continue.go (*Server).continueSession → countSessionTurn",
		// Not a turn door either: the chat a conversation is carried into
		// (Continue on OpenRouter, Switch back) is working from the tap
		// (chief_limit.go carryConversation).
		"internal/api/chief_limit.go (*Server).carryConversation → countSessionTurn",
	}
	got := callSites(t, map[string]bool{"countSessionTurn": true, "beginEdge": true, "begin": false})
	var calls []string
	for _, s := range got {
		if strings.HasSuffix(s, "→ countSessionTurn") {
			calls = append(calls, s)
		}
	}
	sort.Strings(calls)
	if strings.Join(calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("the turn doors that count the session:\n  %s\nwant:\n  %s", strings.Join(calls, "\n  "), strings.Join(want, "\n  "))
	}
	// And nothing else touches the count's edges directly.
	for _, s := range got {
		if strings.HasSuffix(s, "→ beginEdge") && s != "internal/api/session_turns.go (*Server).countSessionTurn → beginEdge" &&
			s != "internal/api/session_turns.go (*sessionTurnCount).begin → beginEdge" &&
			// A person's chat with an officer (their own, or their follow-up
			// on one of its runs): counted under its session key with NO
			// broadcast (startOperatorChatIn: the officer's instance is a
			// team's, and its chat is one person's).
			s != "internal/api/officer_operator_chat.go (*Server).startOperatorChatIn → beginEdge" {
			t.Errorf("a direct count outside countSessionTurn: %s", s)
		}
	}
}

func chiefSessionPickerSites(t *testing.T) []string {
	t.Helper()
	return callSites(t, chiefSessionPickers)
}

// callSites is every "<rel path> <func> → <callee>" in the module's non-test
// source where callee is a true key of names (a method call or a plain call),
// deduplicated.
func callSites(t *testing.T, names map[string]bool) []string {
	t.Helper()
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("not the module root %s: %v", root, err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}
	err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "node_modules" || n == "e2e" || (strings.HasPrefix(n, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			name := fn.Name.Name
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				if star, ok := fn.Recv.List[0].Type.(*ast.StarExpr); ok {
					if id, ok := star.X.(*ast.Ident); ok {
						name = "(*" + id.Name + ")." + name
					}
				}
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				var callee string
				switch f := c.Fun.(type) {
				case *ast.SelectorExpr:
					callee = f.Sel.Name
				case *ast.Ident:
					callee = f.Name
				}
				if names[callee] {
					seen[filepath.ToSlash(rel)+" "+name+" → "+callee] = true
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(seen))
	for s := range seen {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
