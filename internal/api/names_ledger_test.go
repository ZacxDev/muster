package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// sessionNameAdapters are names.go's doors to the one name rule
// (internal/sessionname): the only functions that may call sessionname.Agent
// or sessionname.Mirror.
var sessionNameAdapters = []string{
	"names.go focusIndex.agentName",
	"names.go focusIndex.mirrorName",
	"names.go focusIndex.storedMirrorName",
	"names.go Server.agentName",
	"names.go Server.mirrorName",
}

// sessionNameCallers is EVERY function in this package that names a session
// through an adapter — each a surface that shows or speaks a session's name.
//
// 🔴 A LEDGER, NOT A SPOT CHECK: it fails when the set GROWS (a new surface
// is a decision: add it here, with what it is) or SHRINKS (a surface that
// stopped asking the rule now names sessions some other way, or not at all).
var sessionNameCallers = []string{
	"agents.go Server.activeNotificationRows",   // the notifications panel's active rows
	"agents.go Server.cardViewIndexed",          // the sidebar rows, switcher pills and palette (agents)
	"agent_outcome.go Server.agentLabel",        // an agent outcome's push title and its note to the chief
	"agents.go Server.handleAgentDetail",        // the agent page's header and <title>
	"agents.go Server.handleNotifications",      // the notifications panel's unread rows
	"attention.go Server.withNamesFrom",         // every attention item's name: the Asks list, pushes, attention_list, the summary
	"asks_drafts.go Server.withDraftAgentNames", // a reply draft's card: the drafting agent's name (the Asks Drafts tab)
	"chat_log_live.go Server.dispatchCardFor",
	"managed_sessions_ui.go Server.renderManagedList",            // the list of managed sessions
	"chief_nudge.go Server.stallFacts",                           // the chief's stall prompt (and a notice's stored "agent <name>")                    // a dispatch card in the chief's chat
	"connector_decide_tools.go Server.toolConnectorRequestsList", // connector requests the chief decides
	"fleet_report.go Server.collectFleet",                        // the fleet report
	"fleet_find.go Server.fleetFind",                             // the chief's fleet_find rows (and call_invite's candidates)
	"phone_summary.go Server.phoneEpisodeDecision",               // a team's agent that asks, in a phone's summary
	"phone_summary.go phoneNames.of",                             // the one name of a session there, by its subject
	"phone_summary.go Server.phoneNamesOf",                       // the owner's sessions, in a phone's summary
	"fleet_read.go Server.readFleetWith",                         // the fleet reader: the chief's fleet_list and the digest card
	"focus_tools.go Server.toolFocusSearch",                      // the chief's focus_search hits
	"mirror.go Server.mirrorNameUnlessTeamCtx",                   // a mirrored terminal page's, and the Rendered view's, header and <title>, and its question cards' Cancel dialog (mirrorWindowName) (none on a team host's session, G4)
	"mirror.go Server.mirrorCards",                               // the sidebar rows, switcher pills and palette (mirrored)
	"mirror_mcp.go Server.handleMirrorMCP",                       // a mirrored session's ask label
	"name_drift.go Server.answerAgentRenamed",                    // an htmx rename answered in place: the agent page's or its Terminal page's header and <title>
	"name_drift.go Server.answerMirrorRenamed",                   // an htmx rename answered in place: the Rendered view's or Terminal page's header and <title>
	"pages.go Server.pageSessionLink",                            // the session that made a page: its owner's session button, "Made by" in the version popover and on /pages/{id}
	"pages.go Server.pagesScopeRef",                              // the Pages list's session filter chip ("From <name>", its HUMAN name only): /pages and a session's Pages tab
	"plugin_message_route_tools.go Server.routeSubjectFor",       // the route candidates the chief is offered
	"pr_routes.go Server.prAuthorHint",                           // a plugin message's PR author hint
	"route_answer_cards.go Server.routeAnswerCardsFor",           // "From <session>" on a route's answer in the chief's chat
	"session_rename.go Server.renameAgent",                       // the one agent rename writer (the route and session_rename): a Save of the unchanged name is not a rename, and the names before and after
	"session_rename.go Server.renameMirror",                      // the one mirrored rename writer (the route and session_rename): the same
	"session_push.go Server.episodeWho",                          // a stalled / waiting session's push title
	"session_routes.go Server.resolveRouteTarget",                // route_to_session's text
	"session_routes.go Server.forwardIfChiefDispatched",          // route_to_session's text forwarded to an agent the chief dispatched: the answer's session (mirrorLabel, as resolveRouteTarget's)
	"sessions_overview.go Server.repoHints",                      // a hint naming a session by its repo (#500)
	"sessions_overview.go Server.liveSessions",                   // the chief's sessions_overview and the session hints
	"session_cards.go Server.sessionCards",                       // a session card's title in the chief's chat
	"task_actions.go Server.chiefTaskActions",                    // task_forward's label
	"task_claims.go Server.knownMirrorSession",                   // the name a session claims a task under (the board's claim chip)
	"task_candidate_rank.go Server.rankFor",                      // words a task's or a message's sessions are ordered by, never shown
	"task_judged_route.go Server.stepUpRouteCard",                // the session on the card confirming a Codex chief's route
	"task_judged_route.go Server.candidates",                     // the sessions a chief's task or message turn lists
	"task_routing.go Server.handTaskToChief",                     // a task event's agents (plugins)
	"token_request.go Server.tokenRequestSessionName",            // the session a machine's key request card (a push) names
	"terminal.go Server.handleAgentTerminalPage",                 // an agent's terminal page's header and <title>
	"view_chief.go Server.sessionSubject",                        // the subject's title: the chief's turn header and session_context
	"succession.go Server.successionLive",                        // the successor's title on its predecessor's view
}

// tmuxAddressSurfaces are the ledgered surfaces that name a mirrored session
// in a NOTIFICATION — a push, the Asks list, the attention summary — and so
// call notifyName, the one place "Show tmux sessions" adds the
// window's codename and host (notify_prefs.go).
var tmuxAddressSurfaces = []string{
	"attention.go Server.withNamesFrom",               // every attention item's Name — a mirrored session's ask included: its push title, the Asks list, the summary (and attention_list)
	"session_push.go Server.episodeWho",               // a stalled / waiting session's push title and its "Stalled / waiting" row
	"token_request.go Server.tokenRequestSessionName", // the session a machine's key request card (a push) names
}

// tmuxListSurfaces are the ledgered surfaces that put "Show tmux sessions"'
// codename on a SESSION LIST's entries — the bar's pills, the dock's rows, the
// sidebar's rows and the command palette's (which draws it from a pill or a
// sidebar row) — through tmuxPlace (the rule notifyName applies too), not
// through notifyName: a list draws the codename on a line of its own, not
// after the name. Which ui functions draw it is internal/ui's
// TestOnlyTheEntryHelpersDrawTheCodename.
var tmuxListSurfaces = []string{
	"mirror.go Server.mirrorCards", // ui.MirrorCardView.TmuxAt / TmuxCode: the switcher bar's pills, the dock's rows, the sidebar's rows, the palette's rows
}

// noTmuxAddress is every OTHER ledgered surface, with why the preference does
// not apply to it.
//
// 🔴 TOGETHER WITH tmuxAddressSurfaces IT IS THE WHOLE LEDGER: a surface added
// to sessionNameCallers must be put in one or the other, so a new notification
// surface is a decision, never a quiet bypass of the preference.
var noTmuxAddress = map[string]string{
	"agents.go Server.activeNotificationRows":                    "notifications panel: agents only (no tmux window)",
	"agents.go Server.handleNotifications":                       "notifications panel: agents only (no tmux window)",
	"agent_outcome.go Server.agentLabel":                         "an agent outcome's push: an agent (no tmux window)",
	"agents.go Server.cardViewIndexed":                           "navigation, not a notification",
	"asks_drafts.go Server.withDraftAgentNames":                  "a draft card on the Asks page: an agent (no tmux window), not a notification",
	"agents.go Server.handleAgentDetail":                         "a page header, not a notification",
	"chat_log_live.go Server.dispatchCardFor":                    "a chat card, not a notification",
	"managed_sessions_ui.go Server.renderManagedList":            "a session with no human name is listed by its place (DisplayTitle), or as a closed session",
	"chief_nudge.go Server.stallFacts":                           "the chief's prompt (it is given the place itself)",
	"connector_decide_tools.go Server.toolConnectorRequestsList": "a chief tool",
	"fleet_report.go Server.collectFleet":                        "a report, not a notification",
	"fleet_find.go Server.fleetFind":                             "a chief tool",
	"phone_summary.go Server.phoneEpisodeDecision":               "a paired phone's summary: a decision's who",
	"phone_summary.go phoneNames.of":                             "a paired phone's summary: a session's human name alone",
	"phone_summary.go Server.phoneNamesOf":                       "a paired phone's summary: its agents and who asks",
	"fleet_read.go Server.readFleetWith":                         "a chief tool and the digest card's rows",
	"focus_tools.go Server.toolFocusSearch":                      "a chief tool",
	"mirror.go Server.mirrorNameUnlessTeamCtx":                   "a page header and its question cards, not a notification",
	"mirror_mcp.go Server.handleMirrorMCP":                       "an ask's STORED label: shown only when no window holds the session, so there is no address to vouch for",
	"name_drift.go Server.answerAgentRenamed":                    "a page header redrawn in place, not a notification",
	"name_drift.go Server.answerMirrorRenamed":                   "a page header redrawn in place, not a notification",
	"pages.go Server.pageSessionLink":                            "a page's owner chrome (a link to the session), not a notification",
	"pages.go Server.pagesScopeRef":                              "a list filter's chip (its HUMAN name only, else \"this session\"), not a notification",
	"plugin_message_route_tools.go Server.routeSubjectFor":       "a chief tool",
	"pr_routes.go Server.prAuthorHint":                           "a plugin message hint",
	"route_answer_cards.go Server.routeAnswerCardsFor":           "a chat card's heading (its HUMAN name only, else \"a session\"), not a notification",
	"session_rename.go Server.renameAgent":                       "the rename form and a chief tool",
	"session_rename.go Server.renameMirror":                      "the rename form and a chief tool",
	"session_routes.go Server.resolveRouteTarget":                "a chief tool",
	"session_routes.go Server.forwardIfChiefDispatched":          "a chief tool",
	"sessions_overview.go Server.repoHints":                      "a chief hint",
	"sessions_overview.go Server.liveSessions":                   "a chief tool",
	"session_cards.go Server.sessionCards":                       "a card in the chief's chat, not a notification: its tmux address is behind the card's ⓘ",
	"task_actions.go Server.chiefTaskActions":                    "a chief tool",
	"task_claims.go Server.knownMirrorSession":                   "a board chip, not a notification",
	"task_candidate_rank.go Server.rankFor":                      "an ordering, not a notification",
	"task_judged_route.go Server.stepUpRouteCard":                "a confirmation card's where line: the task or message and the session's name, no address",
	"task_judged_route.go Server.candidates":                     "the chief's turn, which gives each session's id",
	"task_routing.go Server.handTaskToChief":                     "a task event for plugins",
	"terminal.go Server.handleAgentTerminalPage":                 "a page header, not a notification",
	"view_chief.go Server.sessionSubject":                        "the chief's turn header and a chief tool (it is given the place itself)",
	"succession.go Server.successionLive":                        "a page's line (the predecessor's view), not a notification: the successor push names no session",
}

// nameAdapterSelectors are names.go's functions a surface calls to name a
// session: the adapters and the helpers built on them.
var nameAdapterSelectors = map[string]bool{"agentName": true, "mirrorName": true, "storedMirrorName": true,
	"subjectName": true, "subjectNameOf": true, "humanName": true, "mirrorLabel": true,
	"humanMirrorName": true}

// TestTheSessionNameCallerLedger pins the SEAM between the name rule and the
// surfaces: (1) in the whole module, only names.go's adapters call
// sessionname.Agent / sessionname.Mirror; (2) in this package, exactly the
// ledgered functions call an adapter. A positive control proves the walk can
// see a call: names.go's own adapters ARE found calling the rule.
func TestTheSessionNameCallerLedger(t *testing.T) {
	ruleCallers := map[string]bool{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "e2e", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		for _, fn := range nameLedgerCallers(t, path, func(c *ast.CallExpr) bool {
			sel, ok := c.Fun.(*ast.SelectorExpr)
			if !ok {
				return false
			}
			id, ok := sel.X.(*ast.Ident)
			return ok && id.Name == "sessionname" && (sel.Sel.Name == "Agent" || sel.Sel.Name == "Mirror")
		}) {
			rel, _ := filepath.Rel(root, path)
			if filepath.Dir(rel) == filepath.Join("internal", "api") {
				fn = filepath.Base(rel) + " " + fn
			} else {
				fn = rel + " " + fn
			}
			ruleCallers[fn] = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ruleCallers["names.go Server.agentName"] {
		t.Fatalf("positive control FAILED: the walk did not find names.go's adapter calling the rule (found %v)", nameLedgerKeys(ruleCallers))
	}
	if got, want := nameLedgerKeys(ruleCallers), nameLedgerSorted(sessionNameAdapters); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("callers of sessionname.Agent / sessionname.Mirror:\n  got  %v\n  want %v\nOnly names.go's adapters may apply the rule; a surface asks an adapter.", got, want)
	}

	adapterCallers := map[string]bool{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") || path == "names.go" {
			continue
		}
		for _, fn := range nameLedgerCallers(t, path, func(c *ast.CallExpr) bool {
			sel, ok := c.Fun.(*ast.SelectorExpr)
			return ok && nameAdapterSelectors[sel.Sel.Name]
		}) {
			adapterCallers[path+" "+fn] = true
		}
	}
	if got, want := nameLedgerKeys(adapterCallers), nameLedgerSorted(sessionNameCallers); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("functions that name a session through an adapter:\n  got  %v\n  want %v\nA new surface goes on the ledger with what it is; a dropped one is removed with why.", got, want)
	}
}

// TestEveryNotificationSurfaceAsksForTheTmuxAddress pins the seam between
// "Show tmux sessions" and the surfaces: (1) every function on
// the name ledger is classified — a tmuxAddressSurfaces entry or a
// noTmuxAddress one with its reason, never both; (2) in this package, exactly
// the tmuxAddressSurfaces call notifyName. A positive control proves the walk
// can see a call: withNamesFrom IS found calling it.
func TestEveryNotificationSurfaceAsksForTheTmuxAddress(t *testing.T) {
	classified := map[string]bool{}
	for _, f := range tmuxAddressSurfaces {
		if _, both := noTmuxAddress[f]; both {
			t.Errorf("%s is both a tmux-address surface and not one", f)
		}
		classified[f] = true
	}
	for _, f := range tmuxListSurfaces {
		if _, both := noTmuxAddress[f]; both || slicesContains(tmuxAddressSurfaces, f) {
			t.Errorf("%s is classified twice", f)
		}
		classified[f] = true
	}
	for f, why := range noTmuxAddress {
		if why == "" {
			t.Errorf("%s: no reason given for leaving the address out", f)
		}
		classified[f] = true
	}
	if got, want := nameLedgerKeys(classified), nameLedgerSorted(sessionNameCallers); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("classified surfaces:\n  got  %v\n  want %v\nEvery surface on the name ledger goes in tmuxAddressSurfaces (it names a session in a notification: call notifyName) or noTmuxAddress (with why not).", got, want)
	}

	callers := map[string]bool{}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	// names.go is walked too: a name helper there that called notifyName
	// would hand the address to every surface that calls the helper, unledgered.
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, fn := range nameLedgerCallers(t, path, func(c *ast.CallExpr) bool {
			id, ok := c.Fun.(*ast.Ident)
			return ok && id.Name == "notifyName"
		}) {
			callers[path+" "+fn] = true
		}
	}
	if !callers["attention.go Server.withNamesFrom"] {
		t.Fatalf("positive control FAILED: the walk did not find withNamesFrom calling notifyName (found %v)", nameLedgerKeys(callers))
	}
	if got, want := nameLedgerKeys(callers), nameLedgerSorted(tmuxAddressSurfaces); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("functions that call notifyName:\n  got  %v\n  want %v\nA notification surface names a mirrored session through notifyName, and is a tmuxAddressSurfaces entry.", got, want)
	}
	// The rule itself: tmuxPlace is called by notifyName and by the list
	// surfaces, and by nothing else — a list cannot add the codename by a
	// rule of its own, nor a notification skip notifyName for tmuxPlace.
	rule := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		for _, fn := range nameLedgerCallers(t, path, func(c *ast.CallExpr) bool {
			id, ok := c.Fun.(*ast.Ident)
			return ok && id.Name == "tmuxPlace"
		}) {
			rule[path+" "+fn] = true
		}
	}
	if !rule["names.go notifyName"] {
		t.Fatalf("positive control FAILED: the walk did not find notifyName calling tmuxPlace (found %v)", nameLedgerKeys(rule))
	}
	if got, want := nameLedgerKeys(rule), nameLedgerSorted(append([]string{"names.go notifyName"}, tmuxListSurfaces...)); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("functions that call tmuxPlace:\n  got  %v\n  want %v\nOnly notifyName and the tmuxListSurfaces apply the rule.", got, want)
	}
}

// TestOnlyMirrorCardsSetsTheListsCodename: in the whole module, the only code
// that writes ui.MirrorCardView's TmuxAt or TmuxCode (a composite-literal key
// or an assignment) is api's mirrorCards — so the ui, or any other builder of
// a card, cannot draw a codename the rule did not decide. A positive control
// proves the walk sees the write.
func TestOnlyMirrorCardsSetsTheListsCodename(t *testing.T) {
	writers := map[string]bool{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "e2e", "web":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				isField := func(e ast.Expr) bool {
					switch x := e.(type) {
					case *ast.Ident:
						return x.Name == "TmuxAt" || x.Name == "TmuxCode"
					case *ast.SelectorExpr:
						return x.Sel.Name == "TmuxAt" || x.Sel.Name == "TmuxCode"
					}
					return false
				}
				switch x := n.(type) {
				case *ast.KeyValueExpr:
					if isField(x.Key) {
						writers[rel+" "+nameLedgerFunc(fn)] = true
					}
				case *ast.AssignStmt:
					for _, l := range x.Lhs {
						if isField(l) {
							writers[rel+" "+nameLedgerFunc(fn)] = true
						}
					}
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join("internal", "api", "mirror.go") + " Server.mirrorCards", filepath.Join("internal", "ui", "switcher.go") + " switcherItems"}
	if !writers[want[0]] {
		t.Fatalf("positive control FAILED: the walk did not see mirrorCards write the codename (found %v)", nameLedgerKeys(writers))
	}
	if got := nameLedgerKeys(writers); strings.Join(got, "\n") != strings.Join(nameLedgerSorted(want), "\n") {
		t.Errorf("writers of TmuxAt / TmuxCode:\n  got  %v\n  want %v\nOnly mirrorCards decides them (tmuxPlace); switcherItems only copies the card's onto its item.", got, want)
	}
}

func slicesContains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// callersOf is the functions of the file at path ("Recv.Name" or "Name")
// containing a call match accepts.
func nameLedgerCallers(t *testing.T, path string, match func(*ast.CallExpr) bool) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	var out []string
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		found := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok && match(c) {
				found = true
			}
			return !found
		})
		if found {
			out = append(out, nameLedgerFunc(fn))
		}
	}
	return out
}

func nameLedgerFunc(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := fn.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fn.Name.Name
	}
	return fn.Name.Name
}

func nameLedgerKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func nameLedgerSorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}
