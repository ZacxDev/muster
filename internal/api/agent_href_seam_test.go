package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// THE SEAM BETWEEN "A LINK TO AN AGENT'S PAGE" AND ui.AgentSessionHref.
//
// The bare /agents/{name} answers 303 → /agents/{name}?session=<id>, and that
// one hop was most of the cost of opening an agent on a phone (828/1203 ms
// first bubble through the bare link, 476/488 ms through the session URL, an
// emulated 350 ms RTT). Every in-app link therefore goes through ONE helper,
// ui.AgentSessionHref, and this test is what keeps it one: it walks every
// non-test Go file under internal/ and cmd/ and ledgers
//
//  1. every string concatenation that STARTS with the literal "/agents/", by
//     the path that follows the name. A concatenation with nothing after the
//     name, or only a query, is a PAGE link, and the only function allowed to
//     build one is ui.AgentPath, which ui.AgentSessionHref calls. Concatenations
//     to a sub-path (/send, /terminal, /stop, …) are not links to the page and
//     are deliberately NOT counted;
//  2. every "'/agents/' +" built in inline JavaScript (Go string literals), by
//     what follows it, for the same reason;
//  3. every call of ui.AgentSessionHref, ui.AgentListHref, ui.AgentPath and
//     ui.AgentCardView.PageHref, by file and function.
//
// (1) also sees the same page link spelled fmt.Sprintf("/agents/%s"…),
// path.Join("/agents", name) and "/agents" + "/" + name.
//
// 🔴 A PAGE-SHAPED CONCATENATION OUTSIDE ui.AgentPath FAILS OUTRIGHT, naming the
// helper. Ledgers (2) and (3) fail when their set grows OR shrinks: a new link
// through the helper is a new entry in (3) and must be added here, which is the
// review point — does it name the session it knows? A removed site fails too,
// so the ledger never claims a caller that is gone.
//
// ⚠ IT SEES GO SOURCE ONLY. web/static/*.js holds no link to an agent page
// today (sw.js opens whatever URL a push carries, and the pushes are ledgered
// here at the Go side).

// agentHrefScan is what the walk found: ledger key → occurrences.
type agentHrefScan struct {
	concat, js, calls map[string]int
}

func scanAgentHrefs(t *testing.T) agentHrefScan {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	out := agentHrefScan{concat: map[string]int{}, js: map[string]int{}, calls: map[string]int{}}
	jsRe := regexp.MustCompile(`['"]/agents/['"]\s*\+([^;\n]*)`)
	jsSuffix := regexp.MustCompile(`\+\s*'(/[^']*)'`)
	for _, dir := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			rel, _ := filepath.Rel(root, p)
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, p, nil, 0)
			if err != nil {
				return err
			}
			pkgUI := f.Name.Name == "ui"
			for _, decl := range f.Decls {
				fn := "(package)"
				if fd, ok := decl.(*ast.FuncDecl); ok {
					fn = fd.Name.Name
					if fd.Recv != nil && len(fd.Recv.List) == 1 {
						fn = recvName(fd.Recv.List[0].Type) + "." + fn
					}
				}
				inner := map[ast.Node]bool{}
				ast.Inspect(decl, func(n ast.Node) bool {
					switch x := n.(type) {
					case *ast.BinaryExpr:
						if x.Op != token.ADD || inner[x] {
							return true
						}
						ops := flattenAdd(x, inner)
						// Leading literals are one prefix: "/agents" + "/" + name is
						// "/agents/" + name.
						prefix, rest := "", ops
						for len(rest) > 0 {
							s, ok := stringLit(rest[0])
							if !ok {
								break
							}
							prefix, rest = prefix+s, rest[1:]
						}
						if strings.HasPrefix(prefix, "/agents/") && len(rest) > 0 {
							if shape := concatShape(prefix, rest); shape == "(page)" {
								out.concat[rel+":"+fn+":"+shape]++
							}
						}
					case *ast.BasicLit:
						s, ok := stringLit(x)
						if !ok {
							return true
						}
						for _, m := range jsRe.FindAllStringSubmatch(s, -1) {
							suffix := "(page)"
							if sm := jsSuffix.FindStringSubmatch(m[1]); sm != nil {
								suffix = sm[1]
							}
							out.js[rel+":"+fn+":"+suffix]++
						}
					case *ast.CallExpr:
						// fmt.Sprintf("/agents/%s"…) and path.Join("/agents", name):
						// the same page link, spelled as a call.
						if sel, ok := x.Fun.(*ast.SelectorExpr); ok && len(x.Args) > 0 {
							pkg, _ := sel.X.(*ast.Ident)
							first, isLit := stringLit(x.Args[0])
							switch {
							case pkg != nil && pkg.Name == "fmt" && isLit && agentPageFormat.MatchString(first):
								out.concat[rel+":"+fn+":(page)"]++
							case pkg != nil && (pkg.Name == "path" || pkg.Name == "filepath") && sel.Sel.Name == "Join" &&
								isLit && strings.TrimRight(first, "/") == "/agents" && len(x.Args) == 2:
								out.concat[rel+":"+fn+":(page)"]++
							}
						}
						var name string
						switch fx := x.Fun.(type) {
						case *ast.SelectorExpr:
							if id, ok := fx.X.(*ast.Ident); ok && id.Name == "ui" {
								name = fx.Sel.Name
							} else if fx.Sel.Name == "PageHref" {
								name = "PageHref"
							}
						case *ast.Ident:
							if pkgUI {
								name = fx.Name
							}
						}
						switch name {
						case "AgentSessionHref", "AgentListHref", "AgentPath", "PageHref":
							out.calls[name+" ← "+rel+":"+fn]++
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
	}
	return out
}

// agentPageFormat is a format string that builds an agent's PAGE: "/agents/"
// then one verb and nothing after it but a query.
var agentPageFormat = regexp.MustCompile(`^/agents/%[a-z](\?.*)?$`)

func recvName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.StarExpr:
		return recvName(x.X)
	case *ast.Ident:
		return x.Name
	case *ast.IndexExpr:
		return recvName(x.X)
	}
	return "?"
}

// flattenAdd is the operands of a chain of `+`, left to right; every inner
// BinaryExpr is marked so it is not counted as a site of its own.
func flattenAdd(e ast.Expr, inner map[ast.Node]bool) []ast.Expr {
	if b, ok := e.(*ast.BinaryExpr); ok && b.Op == token.ADD {
		inner[b] = true
		return append(flattenAdd(b.X, inner), flattenAdd(b.Y, inner)...)
	}
	if p, ok := e.(*ast.ParenExpr); ok {
		return flattenAdd(p.X, inner)
	}
	return []ast.Expr{e}
}

func stringLit(e ast.Expr) (string, bool) {
	l, ok := e.(*ast.BasicLit)
	if !ok || l.Kind != token.STRING {
		return "", false
	}
	s, err := strconv.Unquote(l.Value)
	return s, err == nil
}

// concatShape is what a "/agents/"+… concatenation builds after the name: its
// first later literal that starts a PATH ("/terminal", "/send", …), or
// "(page)" when none does — the name alone, or the name plus a query, i.e. a
// link to the page itself.
func concatShape(first string, rest []ast.Expr) string {
	if tail := strings.TrimPrefix(first, "/agents/"); tail != "" {
		return "/agents/" + tail // a fixed path ("/agents/pins", "/agents/sessions/")
	}
	for _, e := range rest {
		if s, ok := stringLit(e); ok && strings.HasPrefix(s, "/") {
			return s
		}
	}
	return "(page)"
}

// TestEveryAgentPageLinkGoesThroughAgentSessionHref pins the three ledgers
// described above. Red before the helper: the card, pinned chip, Recent strip,
// task card, ask return, drawer, terminal back link, push targets and
// redirects each built "/agents/"+name themselves — (page)-shaped entries
// outside ui.AgentPath.
func TestEveryAgentPageLinkGoesThroughAgentSessionHref(t *testing.T) {
	got := scanAgentHrefs(t)

	// (1) Only ui.AgentPath may build the page (and the card menu's DELETE, which
	// names the agent by id for a verb, not a link). Positive control: the scan
	// must at least find AgentPath itself, or it is matching nothing.
	if got.concat["internal/ui/terminal.go:AgentPath:(page)"] != 1 {
		t.Errorf("instrument check FAILED: the scan did not find ui.AgentPath's own concatenation: %v", got.concat)
	}
	for k, n := range got.concat {
		if !agentPageBuilders[k] {
			t.Errorf("%s builds a link to an agent's PAGE itself (%d×): use ui.AgentSessionHref, which names the session and skips the bare URL's 303", k, n)
		}
	}
	assertHrefLedger(t, "inline-JS \"'/agents/' +\"", got.js, agentJSLedger)
	assertHrefLedger(t, "calls of the agent-page helpers", got.calls, agentHrefCallLedger)
}

func assertHrefLedger(t *testing.T, what string, got, want map[string]int) {
	t.Helper()
	keys := map[string]bool{}
	for k := range got {
		keys[k] = true
	}
	for k := range want {
		keys[k] = true
	}
	var sorted []string
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)
	for _, k := range sorted {
		if got[k] != want[k] {
			t.Errorf("%s: %s occurs %d×, the ledger says %d×", what, k, got[k], want[k])
		}
	}
	if t.Failed() {
		var lines []string
		for _, k := range sorted {
			if got[k] > 0 {
				lines = append(lines, strconv.Quote(k)+": "+strconv.Itoa(got[k])+",")
			}
		}
		t.Logf("%s as scanned now:\n%s", what, strings.Join(lines, "\n"))
	}
}

// agentPageBuilders are the (page)-shaped concatenations that are allowed.
var agentPageBuilders = map[string]bool{
	// THE one page builder; ui.AgentSessionHref adds the session to it.
	"internal/ui/terminal.go:AgentPath:(page)": true,
	// hx-delete "/agents/"+id: the destroy VERB on the agent's id, not a link
	// (the agent page's ⋯ menu, ui/agent_actions.go).
	"internal/ui/agent_actions.go:agentDeleteConfirm:(page)": true,
}

// agentJSLedger: every "'/agents/' +" in inline JavaScript — sockets, not links.
var agentJSLedger = map[string]int{
	// The agent chat's socket, in the chat client (agentChatScript's body;
	// its preview mode, previewChatClientScript, opens no socket).
	"internal/ui/agents_detail.go:chatClientJS:/ws":             1,
	"internal/ui/terminal.go:agentTerminalScript:/terminal/ws?": 1,
}

// agentHrefCallLedger: every caller of the helpers — THE set of in-app links to
// an agent's page (and the redirects that must agree with them).
var agentHrefCallLedger = map[string]int{
	"AgentPath ← internal/ui/agent_href.go:AgentSessionHref": 2,
	// Not a link: the sidebar's in-place router (nav_inplace.go) reads
	// AgentPath("") as the prefix of the pages it opens in place, so the two
	// cannot disagree on where an agent's page is.
	"AgentPath ← internal/ui/nav_inplace.go:navInPlaceHref": 1,
	// Not a link either: the same prefix in the router's own copy of that
	// rule (inPlaceHref, in navInPlaceJS), which decides whether a Back or
	// Forward that misses htmx's cache may be fetched in place. Both copies
	// are held to one table (e2e/testdata/nav-inplace-hrefs.json).
	"AgentPath ← internal/ui/nav_inplace.go:navInPlaceJS": 1,
	// The fleet digest's Open session for an agent (fleet_read.go): its stop's
	// conversation, or the bare page when it has none.
	"AgentSessionHref ← internal/api/fleet_read.go:fleetSessionHref": 1,
	// An agent the chief started, in a phone's summary, on its conversation (the
	// stop's, else its latest, read once for them all).
	"AgentSessionHref ← internal/api/phone_summary_more.go:Server.phoneWorkOf": 1,
	// A chief chat's ask's tap target (attention_push_target.go): the chat that
	// asked it, at its card (ui.AskInChatHref adds the fragment).
	"AgentSessionHref ← internal/api/attention_push_target.go:Server.chiefChatAskPath": 1,
	// The chief's slots card's rows (chief_slots_card.go): the agent's bare
	// page, as a list draws it (its latest session when tapped).
	"AgentSessionHref ← internal/api/chief_slots_card.go:Server.chiefSlotRowOf": 1,
	// The chief's chat's own page (chat_log_live.go): where a Stop on the slots
	// card pinned in it lands (chief_chat_asks.go).
	"AgentSessionHref ← internal/api/chat_log_live.go:Server.withChatLogLive": 1,
	// The same page for the chief's running-turn slot's own read
	// (chat_turn_asks.go): the back its cards (chiefAskCard) carry, as the
	// log's.
	"AgentSessionHref ← internal/api/chat_turn_asks.go:Server.serveChatTurnAsks": 1,
	// The morning report's Stuck lines (morning_report.go): a failed agent's
	// bare page, and a stalled conversation's own.
	"AgentSessionHref ← internal/api/morning_report.go:Server.morningStuck": 1,
	"AgentSessionHref ← internal/api/morning_report.go:stuckHref":           1,
	// Push-tap targets stay BARE on purpose (#237): a notification is resolved
	// when TAPPED, and the bare URL picks the latest session at that moment.
	// askingAgentHref passes session 0 for an agent's own ask (bare, as
	// before) and the conversation a chief nudge's ask is about for that one.
	"AgentSessionHref ← internal/api/attention_push_target.go:Server.askingAgentHref": 1,
	// Not a link: where Cancel on a waiting start lands, the chief's own page.
	"AgentPath ← internal/ui/agent_actions.go:agentNoticesBody":                      1,
	"AgentPath ← internal/api/push_task.go:Server.notifyAgentRunning":                 1,
	"AgentPath ← internal/api/agent_outcome.go:Server.pushOutcome":                    1,
	// notify_owner's default tap target for a dispatched agent: its BARE page,
	// as the pushes above (#237).
	"AgentPath ← internal/api/notify_owner.go:Server.toolNotifyOwner": 1,
	// dispatch_approve's push: the BARE page, as notifyAgentRunning's (#237) —
	// the agent was just created, so it has no session to name yet.
	"AgentPath ← internal/api/dispatch_hold_tools.go:Server.pushSessionDispatch": 1,
	// A team dispatch's push (team sharing 4.7): the BARE page, as the two
	// above — the agent was just created.
	"AgentPath ← internal/api/team_dispatch.go:Server.pushTeamDispatch": 1,
	// A rename posted without script (POST /agents/{id}/name) is sent back to
	// the agent's BARE page, which opens its latest session — as the push
	// targets above.
	"AgentPath ← internal/api/agents.go:Server.handleAgentName": 1,
	// The chief's failed-turn × (agent_outcome_dismiss.go), a plain form post,
	// is sent back to the chief's BARE page, as the rename above.
	"AgentPath ← internal/api/agent_outcome_dismiss.go:Server.handleAgentOutcomeDismiss": 1,
	// A mention of an agent in a chat reply (ui/mentions.go) links the BARE
	// page, which opens the session that is right at CLICK time (the chief's
	// primary chat, else the latest): the index is built on every #chat-log
	// render, and naming a session would cost it a sessions read per render
	// for a link that is rarely followed.
	"AgentPath ← internal/ui/mentions.go:MentionIndex.name": 1,
	// A session card for an agent in the chief's reply (session_cards.go):
	// the BARE page, as a mention's, for the same reason.
	"AgentPath ← internal/api/session_cards.go:Server.sessionCards": 1,
	// The server's own targets: the terminal's Rendered switch (agentPageHref
	// reads the latest session);
	// the 303 itself; HX-Redirects after opening or defaulting a session; the
	// no-JS send's way back; an answered ask's return.
	"AgentSessionHref ← internal/api/agent_href.go:Server.agentPageHref":                  1,
	"AgentSessionHref ← internal/api/agent_send.go:agentSendBack":                         1,
	"AgentSessionHref ← internal/api/agents.go:Server.answerSessionOpened":                1,
	"AgentSessionHref ← internal/api/agents.go:Server.handleAgentDetail":                  2,
	"AgentSessionHref ← internal/api/session_runtime.go:Server.handleAgentSessionDefault": 1,
	"AgentSessionHref ← internal/api/terminal.go:Server.handleAgentTerminalPage":          1,
	"AgentSessionHref ← internal/api/chief_chats.go:Server.answerSideChatOpened":          1,
	"AgentSessionHref ← internal/api/chief_reply_push.go:Server.chiefReplied":             1,
	// Home on the chief: the chat the owner viewed last (chiefLastViewed).
	"AgentSessionHref ← internal/api/nav_agents.go:Server.homeResolve": 1,
	// The views: the session drawer, the chief page's chip strip (its chips name
	// their session, like the drawer's), a task card's Open chat, the
	// notification panel's two row kinds, the terminal page's back link.
	// A list's links (the sidebar's rows and the switcher's pills via
	// PageHref; a task card's Open chat) carry the from=list marker that moves a stale one to the latest.
	"AgentSessionHref ← internal/ui/agent_href.go:AgentListHref":    1,
	"AgentListHref ← internal/ui/agents.go:AgentCardView.PageHref":  1,
	"AgentListHref ← internal/ui/notes.go:taskActionTrailing":       1,
	"AgentSessionHref ← internal/ui/agents_detail.go:sessionDrawer": 1,
	// An officer's Needs-you "Show session" (officer_origin.go): the session
	// at the moment (AgentMomentHref, which is AgentSessionHref plus ?at=), or
	// an older item's instance's latest session.
	"AgentSessionHref ← internal/ui/agent_href.go:AgentMomentHref":               1,
	"AgentSessionHref ← internal/api/officer_origin.go:Server.officerOriginHref": 1,
	"AgentSessionHref ← internal/ui/chief_chats.go:chiefChip":                    1,
	// The sessions dropdown's message search, on the chief page: a match's link.
	"AgentSessionHref ← internal/ui/chief_chats.go:chiefMessageMatches": 1,
	"AgentSessionHref ← internal/ui/notifications.go:activeRow":         1,
	"AgentSessionHref ← internal/ui/notifications.go:notifRow":          1,
	"AgentSessionHref ← internal/ui/terminal.go:AgentTerminalPage":      1,
	// The session switcher under a session page's composer: a list too.
	"PageHref ← internal/ui/switcher.go:switcherItems": 1,
	"PageHref ← internal/ui/nav_agents.go:navAgentRow": 1,
	// The sidebar's Officers group: a running officer's row opens its live
	// instance's chat — a sidebar row's link, so the same list link.
	"PageHref ← internal/ui/nav_officers.go:navOfficerRow": 1,
	// The palette's server search answers each hit as its entry's href — the
	// SAME href the row and the pill carry (AgentListHref of the latest
	// session, as PageHref composes it), which is how the palette finds the
	// entry on the page.
	"AgentListHref ← internal/api/palette.go:Server.paletteTargets": 1,
	// Home with the chief on and no chat of its viewed (or the one viewed last
	// archived): the chief's sidebar row's link, which the page resolves to
	// the primary (homeResolve).
	"AgentListHref ← internal/api/agent_href.go:Server.agentListHref": 1,
	// The switcher's pin toggle: the page a post without script returns to.
	"PageHref ← internal/ui/switcher_pin.go:newSwitcherPin": 1,
	// Home (`/`, GET /agents) with no chief on: the session opened last that
	// is still listed, else the sidebar's first row — a list's link.
	"PageHref ← internal/ui/list_order.go:HomeHref": 2,
	// The chief's card for an agent it started (chat_log_live.go): the agent's
	// LIST link, so a tap lands on its latest session, as a sidebar row's does.
	"PageHref ← internal/api/chat_log_live.go:Server.dispatchCardFor": 1,
}
