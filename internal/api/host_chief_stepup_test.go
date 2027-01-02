package api

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/agents"
)

// chiefToolDefFuncs are the definition functions agentTools declares its
// chief-only MCP tools with, by name, as THIS test calls them (widest
// arguments): the source of every chief-only name the mirror door can serve
// to a host chief (hostChiefToolDefs lists toolsFor's chief-only MCP subset).
// TestEveryHostChiefToolIsClassifiedForTheStepUp parses agentTools and fails
// when it declares one with a function this map does not name.
var chiefToolDefFuncs = map[string]func() []agents.ToolDef{
	"askOwnerToolDef":              oneDef(askOwnerToolDef),
	"gatedTaskToolDef":             oneDef(gatedTaskToolDef),
	"replyDraftToolDef":            oneDef(replyDraftToolDef),
	"pluginMessageSettleToolDef":   oneDef(pluginMessageSettleToolDef),
	"routingRuleProposeToolDef":    oneDef(routingRuleProposeToolDef),
	"officerSpawnShareToolDef":     oneDef(officerSpawnShareToolDef),
	"focusToolDefs":                func() []agents.ToolDef { return focusToolDefs(true) },
	"fleetFindToolDef":             oneDef(fleetFindToolDef),
	"sessionsOverviewToolDef":      oneDef(sessionsOverviewToolDef),
	"sessionContextToolDef":        oneDef(sessionContextToolDef),
	"sessionArcToolDef":            oneDef(sessionArcToolDef),
	"sessionCairnSearchToolDef":    oneDef(sessionCairnSearchToolDef),
	"sessionRenameToolDef":         oneDef(sessionRenameToolDef),
	"userMessagesToolDef":          oneDef(userMessagesToolDef),
	"fleetReportToolDef":           oneDef(fleetReportToolDef),
	"routeToolDef":                 oneDef(routeToolDef),
	"routeManyToolDef":             oneDef(routeManyToolDef),
	"callInviteToolDef":            oneDef(callInviteToolDef),
	"taskRoutingToolDefs":          func() []agents.ToolDef { return taskRoutingToolDefs(true) },
	"reposListToolDef":             oneDef(reposListToolDef),
	"chiefSlotsToolDef":            oneDef(chiefSlotsToolDef),
	"successionProposeToolDef":     oneDef(successionProposeToolDef),
	"endSessionToolDef":            oneDef(endSessionToolDef),
	"chiefAttentionToolDefs":       chiefAttentionToolDefs,
	"answerSessionQuestionToolDef": oneDef(answerSessionQuestionToolDef),
	"chiefOfficerToolDefs":         chiefOfficerToolDefs,
}

func oneDef(f func() agents.ToolDef) func() []agents.ToolDef {
	return func() []agents.ToolDef { return []agents.ToolDef{f()} }
}

// chiefOnlyMCPDefFuncs parses agent.go's agentTools and returns the name of
// every definition function whose tool it declares chiefOnly AND mcp — the
// def's own call, or, for `def: d` inside a `for _, d := range f(...)`, f.
func chiefOnlyMCPDefFuncs(t *testing.T) []string {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), "agent.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var body *ast.BlockStmt
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == "agentTools" {
			body = fd.Body
		}
	}
	if body == nil {
		t.Fatal("instrument check FAILED: agent.go declares no agentTools")
	}
	callName := func(e ast.Expr) string {
		if c, ok := e.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok {
				return id.Name
			}
		}
		return ""
	}
	var ranges []*ast.RangeStmt
	ast.Inspect(body, func(n ast.Node) bool {
		if rs, ok := n.(*ast.RangeStmt); ok {
			ranges = append(ranges, rs)
		}
		return true
	})
	var out []string
	ast.Inspect(body, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if id, ok := cl.Type.(*ast.Ident); !ok || id.Name != "agentTool" {
			return true
		}
		var def ast.Expr
		chiefOnly, mcp := false, false
		for _, el := range cl.Elts {
			kv, ok := el.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			k := kv.Key.(*ast.Ident).Name
			v, _ := kv.Value.(*ast.Ident)
			switch {
			case k == "def":
				def = kv.Value
			case k == "chiefOnly" && v != nil && v.Name == "true":
				chiefOnly = true
			case k == "mcp" && v != nil && v.Name == "true":
				mcp = true
			}
		}
		if !chiefOnly || !mcp {
			return true
		}
		name := callName(def)
		if id, ok := def.(*ast.Ident); ok && name == "" {
			for _, rs := range ranges {
				if v, ok := rs.Value.(*ast.Ident); ok && v.Name == id.Name && rs.Pos() <= cl.Pos() && cl.End() <= rs.End() {
					name = callName(rs.X)
				}
			}
		}
		if name == "" {
			t.Errorf("instrument check FAILED: a chief-only MCP tool at %v whose definition this parser cannot name", cl.Pos())
		}
		out = append(out, name)
		return true
	})
	sort.Strings(out)
	return slices.Compact(out)
}

// TestEveryHostChiefToolIsClassifiedForTheStepUp is the step-up ledger's
// sibling for the chief on a host (round 0's Q1, an operator decision): every
// chief-only tool the mirror door can serve to a host chief's window is
// classified in hostChiefStepUpExempt, with why — never silently ungated. It
// fails when agentTools declares a chief-only MCP tool the classification
// does not name, when the classification names one that is no longer one
// (both directions), and when a chief tool is also in the mirror door's own
// step-up ledgers (they are disjoint sets).
func TestEveryHostChiefToolIsClassifiedForTheStepUp(t *testing.T) {
	funcs := chiefOnlyMCPDefFuncs(t)
	if len(funcs) < 15 {
		t.Fatalf("instrument check FAILED: %d chief-only MCP definition functions parsed (%v)", len(funcs), funcs)
	}
	names := map[string]bool{}
	for _, fn := range funcs {
		defs, ok := chiefToolDefFuncs[fn]
		if !ok {
			t.Errorf("agentTools declares chief-only MCP tools with %s, which this ledger does not know: add it, and classify its tools in hostChiefStepUpExempt", fn)
			continue
		}
		for _, d := range defs() {
			names[d.Name] = true
		}
	}
	for fn := range chiefToolDefFuncs {
		if !slices.Contains(funcs, fn) {
			t.Errorf("chiefToolDefFuncs names %s, which agentTools no longer declares a chief-only MCP tool with: remove it", fn)
		}
	}
	if len(names) < 25 {
		t.Fatalf("instrument check FAILED: %d chief tool names", len(names))
	}
	for n := range names {
		why, ok := hostChiefStepUpExempt[n]
		if !ok || strings.TrimSpace(why) == "" {
			t.Errorf("chief tool %s can be served on a host chief's mirror door and is not classified in hostChiefStepUpExempt: say why it needs no step-up there, or gate it", n)
		}
		if _, gated := hostStepUpTools[n]; gated {
			t.Errorf("chief tool %s is also in hostStepUpTools", n)
		}
		if _, exempt := hostStepUpExempt[n]; exempt {
			t.Errorf("chief tool %s is also in hostStepUpExempt (the mirror door's own tools)", n)
		}
	}
	for n := range hostChiefStepUpExempt {
		if !names[n] {
			t.Errorf("hostChiefStepUpExempt names %s, which is no chief-only MCP tool: remove it", n)
		}
	}
}
