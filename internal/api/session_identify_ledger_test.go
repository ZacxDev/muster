package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// identifyReads is every store or service call that finding a task's or a
// message's session may make, whatever function it is made in, and what each
// answers. 🔴 ALL OF IT IS STORED ALREADY: no conversation is read (the mirror's
// Transcript, focus's Tail, ListChatMessages) and no model is called. Finding a
// session runs on every task event and every message of a switched-on plugin.
var identifyReads = map[string]string{
	"Focus.List":                   "each session's current title and description",
	"Focus.RecentTitles":           "each session's past titles",
	"Focus.MatchHistory":           "the session hint: past titles sharing the item's identifiers",
	"Mirror.Hosts":                 "the owner's open windows, with their repositories",
	"Notes.TasksForSessions":       "the titles of the tasks linked to each session",
	"Notes.SessionsForTask":        "which sessions are linked to the task",
	"Notes.Get":                    "the task itself",
	"Notes.ReleaseSessionClaim":    "a claim whose session has ended is let go before it is read",
	"Notes.ReleaseUpstreamClaim":   "the same, for a claim its tracker holds",
	"Focus.Get":                    "the hint's author's title",
	"Mirror.AgentState":            "whether a window is idle, for the hint",
	"Agents.List":                  "the owner's running agents, for the hint and a task's workers",
	"Agents.LastMessageByAgentIDs": "WHEN each last wrote (a time, never the text), for the hint",
	"Provisioner.Instances":        "whether each is running",
	"ChiefPrefs.Choice":            "whether the owner turned their chief off (one stored setting), to know the chief among their agents",
	"Plugins.Plugin":               "the plugin a reviewed pull request's mail came through",
	"Users.Account":                "whose person a session's host is",
	"PRSessions.SessionPRs":        "which session made a pull request of a repository",
	"PRSessions.SessionRefs":       "which session made a pull request or branch",
	"PRSessions.ResolvePRSession":  "the hint's author of a reviewed pull request",
	"Routes.TaskRoutes":            "where the task was sent before",
	"Routes.MessageRoutes":         "where the message was sent before",
	"Routes.ChiefTaskEvent":        "the event a task's one try is counted on",
}

// TestIdentifyingASessionReadsOnlyStoredFocus follows every function of this
// package the two entry points reach (the turn's list, pluginSessionHints; the
// chief's pick, judgedRoute) and fails on a store or service call that is not in
// identifyReads, and on an entry nothing calls.
//
// ⚠ It follows calls by name inside this package, and sees a store only as
// s.ext.<Store>.<Method>: one kept in a variable first is seen by its method's
// name alone, and only for the methods conversations are read with.
func TestIdentifyingASessionReadsOnlyStoredFocus(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	decls := map[string]*ast.FuncDecl{}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok && fn.Body != nil {
				decls[fn.Name.Name] = fn
			}
		}
	}
	got := map[string][]string{}
	seen := map[string]bool{}
	var walk func(name string)
	walk = func(name string) {
		fn := decls[name]
		if fn == nil || seen[name] {
			return
		}
		seen[name] = true
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch f := call.Fun.(type) {
			case *ast.Ident:
				walk(f.Name)
			case *ast.SelectorExpr:
				switch f.Sel.Name {
				case "Transcript", "Tail", "ListChatMessages", "ChatMessages", "Summarize", "CreateMessage":
					t.Errorf("%s calls %s: a conversation or a model", name, f.Sel.Name)
				}
				if x, ok := f.X.(*ast.Ident); ok && x.Name == "s" {
					walk(f.Sel.Name)
				}
				if x, ok := f.X.(*ast.SelectorExpr); ok {
					if y, ok := x.X.(*ast.SelectorExpr); ok && y.Sel.Name == "ext" {
						k := x.Sel.Name + "." + f.Sel.Name
						got[k] = append(got[k], name)
					}
				}
			}
			return true
		})
	}
	walk("pluginSessionHints")
	walk("judgedRoute")
	if !seen["rankFor"] || !seen["judge"] || !seen["candidates"] || len(seen) < 30 {
		t.Fatalf("instrument check: %d functions reached: %v", len(seen), slices.Sorted(maps.Keys(seen)))
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if identifyReads[k] == "" {
			t.Errorf("finding a session calls %s (in %v), which is not on the list: if it reads a conversation or calls a model, it must not", k, got[k])
		}
	}
	for k := range identifyReads {
		if got[k] == nil {
			t.Errorf("nothing that finds a session calls %s any more: take it off the list", k)
		}
	}
}
