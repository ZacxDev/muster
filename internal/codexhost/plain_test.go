package codexhost

import (
	"strings"
	"testing"
)

// TestOnlyAPlainCallVouchesForItsCommand: a running script says that a command asks for
// no permission only when every use of a tool in it is written out.
func TestOnlyAPlainCallVouchesForItsCommand(t *testing.T) {
	const plain = `tools.exec_command({cmd:"make x"});`
	for name, c := range map[string]struct {
		script string
		want   bool
	}{
		"a call":                   {`const r = await tools.exec_command({cmd: "make x", workdir: '/w', yield_time_ms: 1000, tty: false, prefix_rule: ["make","x"]}); text(r.output)`, true},
		"asking for the default":   {`tools.exec_command({cmd:"make x", "sandbox_permissions":"use_default"})`, true},
		"beside another":           {`await Promise.all([tools.exec_command({cmd:"make y"}), tools.exec_command({cmd:"make x"})]); // both`, true},
		"beside another tool":      {plain + ` await tools.view_image({path:"a.png"})`, true},
		"extra permissions":        {`tools.exec_command({cmd:"make x", sandbox_permissions:"with_additional_permissions"})`, false},
		"their list alone":         {`tools.exec_command({cmd:"make x", additional_permissions:{network:{enabled:true}}})`, false},
		"however it is written":    {`tools.exec_command({cmd:"make x", additional_permissions: true})`, false},
		"in another call":          {plain + `tools.exec_command({cmd:"make y", sandbox_permissions:"with_additional_permissions"})`, false},
		"out of the sandbox":       {`tools.exec_command({cmd:"make x", sandbox_permissions:"require_escalated"})`, false},
		"a value from elsewhere":   {`tools.exec_command({cmd:"make x", sandbox_permissions: p})`, false},
		"a spread":                 {`tools.exec_command({cmd:"make x", ...p})`, false},
		"a computed name":          {`tools.exec_command({cmd:"make x", ["sandbox_"+"permissions"]: "a"})`, false},
		"a name alone":             {`tools.exec_command({cmd:"make x", sandbox_permissions})`, false},
		"a variable":               {`tools.exec_command(p)`, false},
		"the command twice":        {`tools.exec_command({cmd:"make x", cmd:"make y"})`, false},
		"a tool by a value":        {plain + `tools["exec"+"_command"](p)`, false},
		"a tool by another name":   {plain + `const run = tools.exec_command; run(p)`, false},
		"the tools by another":     {plain + `const t = tools; t.exec_command(p)`, false},
		"taken apart":              {plain + `const {exec_command: run} = tools; run(p)`, false},
		"called another way":       {plain + `tools.exec_command.call(null, p)`, false},
		"a method by a value":      {plain + `x["constructor"]("code")()`, false},
		"code in a template":       {plain + "text(`${tools.exec_command(p)}`)", false},
		"an escaped name":          {plain + `t\u006fols.exec_command(p)`, false},
		"eval":                     {plain + `eval("tools.exec_command(p)")`, false},
		"a pattern that hides one": {plain + `if (a) /"/.test(b); tools.exec_command(p); c = "`, false},
		"a string that never ends": {plain + `"`, false},
		"another command":          {`tools.exec_command({cmd:"make y"})`, false},
		"none":                     {`text("make x")`, false},
	} {
		f := new(file).meta().start("t1").exec("call_1", c.script)
		w, _ := backfill(t, f)
		if got := w.AsksPlainly("make x"); got != c.want {
			t.Errorf("%s: %v, want %v\n%s", name, got, c.want, c.script)
		}
	}
	// A call that is no script, and one that has ended.
	args := func(more string) string { return `{"cmd":"make x"` + strings.ReplaceAll(more, `'`, `"`) + `}` }
	for name, c := range map[string]struct {
		f    *file
		want bool
	}{
		"plain":             {new(file).meta().start("t1").call("c1", "exec_command", args("")), true},
		"extra permissions": {new(file).meta().start("t1").call("c1", "exec_command", args(`,'sandbox_permissions':'with_additional_permissions'`)), false},
		"their list":        {new(file).meta().start("t1").call("c1", "exec_command", args(`,'additional_permissions':{}`)), false},
		"another tool's":    {new(file).meta().start("t1").call("c1", "notes", args("")), false},
		"ended":             {new(file).meta().start("t1").exec("c1", plain).output("custom_tool_call", "c1", "done"), false},
	} {
		w, _ := backfill(t, c.f)
		if got := w.AsksPlainly("make x"); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
