package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// shareDoor is how one call into the share store reaches a link's WINDOW.
type shareDoor struct {
	// checks: the function hands what it read to the one liveness rule —
	// sessionShareEnded, directly or through liveGrants — before anything
	// reaches the window. TestTheShareDoorsAreExactlyThese verifies it calls
	// one of them.
	checks bool
	// why, for a call that does not check, is why it needs no window check.
	why string
}

// byID is why a read keyed by a share's ID needs no window check of its own:
// a row's window never changes — re-pointing writes a new row (migration
// 0224's session_shares_binding_fixed refuses an UPDATE of it) — so a share id
// that is live names the one window it was made for, and nothing minted for
// it can reach another.
const byID = "by share id: a row's window never changes (0224), so liveness by id is liveness of its one window"

// shareDoors is EVERY call into the share store (s.ext.SessionShares) in
// internal/api's non-test sources, as <file>:<func>:<method>, and how it
// reaches the link's window. 🔴 IT FAILS WHEN THE SET GROWS OR SHRINKS: a new
// door that reads a link for its holder must say how it follows the link's
// CURRENT binding (a re-pointed link is a new row on a new window), or why it
// need not. The behavioural half is TestEveryShareDoorFollowsARepoint.
var shareDoors = map[string]shareDoor{
	// The link door: the token, then the window check, per request.
	"session_share.go:requireSessionLink:ByToken": {checks: true},
	// Every live link of an owner, checked when one of their hosts changes.
	"session_share.go:sessionSharesHostsChanged:Live": {checks: true},
	// A grant holder's request: their grants on the owner, then liveGrants.
	"session_guest.go:mirrorGrantGate:MyGrantsOn": {checks: true},
	"session_guest.go:grantOfRequest:MyGrants":    {checks: true},

	// Writes and records, each on a row a door above (or the owner's page)
	// already read.
	"session_share.go:sessionShareEnded:End":                     {why: "records the end the check itself found"},
	"session_share.go:renderSessionLinkWatch:MarkWatched":        {why: "behind requireSessionLink"},
	"session_share.go:renderSessionLinkWatch:MarkOpened":         {why: "behind requireSessionLink"},
	"session_guest.go:mirrorGrantGate:AuditGuest":                {why: "after liveGrants, in the same gate"},
	"session_guest.go:handleSharedAskAnswer:AuditGuest":          {why: "after grantOfRequest"},
	"session_preview.go:mintSharePreview:AuditGuest":             {why: "behind requireSessionLink or grantOfRequest"},
	"session_guest_cleanup.go:guestCleanupPass:GuestsDue":        {why: "guest removal: reaches no window"},
	"session_guest_cleanup.go:removeGuest:RemoveGuest":           {why: "guest removal: reaches no window"},
	"session_share.go:handleSessionShareCreate:Create":           {why: "the owner's own window (sessionShareTarget)"},
	"session_share.go:handleSessionShareRevoke:Revoke":           {why: "ends a link; reaches no window"},
	"session_share_repoint.go:handleSessionShareRepoint:Repoint": {why: "the owner's own window (sessionShareTarget); writes the new row"},

	// Lists and lookups that reach no window by themselves.
	"session_share.go:renderSessionSharesStatus:ListForWindow":   {why: "the owner's Share page of their own window"},
	"session_share.go:renderSessionSharesStatus:ListRepointable": {why: "the owner's Share page of their own window"},
	"session_share.go:sessionSharesGone:ListRepointableAll":      {why: "the owner's stopped links, offered to Revoke only"},
	"session_guest.go:handleSharedList:MyGrants":                 {why: "lists links; each one's page is grantOfRequest"},
	"session_guest.go:handleSharedRedeem:Redeem":                 {why: "binds; lands on grantOfRequest's page"},
	"session_guest.go:handleSharedJoin:BindTx":                   {why: "binds; lands on grantOfRequest's page"},
	"mirror_view.go:guestSendPage:MyGrantsOn":                    {why: "picks the way back after a send mirrorGrantGate already let through"},
	"session_preview.go:handleSharesCheck:LiveOwnedAmong":        {why: byID},
}

// shareStoreCalls is every s.ext.SessionShares.<Method>(…) call in
// internal/api's non-test sources, as <file>:<func>:<method>, and for each
// function whether it calls sessionShareEnded or liveGrants.
func shareStoreCalls(t *testing.T) (map[string]bool, map[string]bool) {
	t.Helper()
	return extStoreCalls(t, "SessionShares")
}

// storeCalls is every s.ext.<field>.<Method>(…) call, as shareStoreCalls names
// them.
func storeCalls(t *testing.T, field string) map[string]bool {
	t.Helper()
	calls, _ := extStoreCalls(t, field)
	return calls
}

func extStoreCalls(t *testing.T, field string) (map[string]bool, map[string]bool) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	calls, checked := map[string]bool{}, map[string]bool{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range file.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := c.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				if sel.Sel.Name == "sessionShareEnded" || sel.Sel.Name == "liveGrants" {
					checked[f+":"+fn.Name.Name] = true
				}
				if store, ok := sel.X.(*ast.SelectorExpr); ok && store.Sel.Name == field {
					if ext, ok := store.X.(*ast.SelectorExpr); ok && ext.Sel.Name == "ext" {
						calls[f+":"+fn.Name.Name+":"+sel.Sel.Name] = true
					}
				}
				return true
			})
		}
	}
	return calls, checked
}

// TestTheShareDoorsAreExactlyThese pins shareDoors to the code, both ways,
// and checks that each door marked checks calls the liveness rule.
// CONTROL: the parser finds the link door's own lookup.
func TestTheShareDoorsAreExactlyThese(t *testing.T) {
	calls, checked := shareStoreCalls(t)
	if !calls["session_share.go:requireSessionLink:ByToken"] {
		t.Fatalf("CONTROL: the parser does not see the link door's lookup; it found %d calls", len(calls))
	}
	var extra, missing []string
	for k := range calls {
		if _, ok := shareDoors[k]; !ok {
			extra = append(extra, k)
		}
	}
	for k, d := range shareDoors {
		if !calls[k] {
			missing = append(missing, k)
		}
		if d.checks == (d.why != "") {
			t.Errorf("%s: say either that it checks or why it need not, not both or neither", k)
		}
		fn := k[:strings.LastIndex(k, ":")]
		if d.checks && !checked[fn] {
			t.Errorf("%s is listed as checking its link's window, and %s calls neither sessionShareEnded nor liveGrants", k, fn)
		}
	}
	sort.Strings(extra)
	sort.Strings(missing)
	if len(extra) > 0 {
		t.Errorf("share store calls not in shareDoors (say how each follows a link's current window):\n  %s", strings.Join(extra, "\n  "))
	}
	if len(missing) > 0 {
		t.Errorf("shareDoors entries the code no longer has:\n  %s", strings.Join(missing, "\n  "))
	}
}
