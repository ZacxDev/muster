package codexhost

import (
	"strings"
	"testing"
)

// TestOnlyAPlainCallVouchesForItsCommand: a running script says that a command asks for
// no permission only when the whole of it is awaited calls, written out, and their results printed.
func TestOnlyAPlainCallVouchesForItsCommand(t *testing.T) {
	const plain = `await tools.exec_command({cmd:"make x"});`
	for name, c := range map[string]struct {
		script string
		want   bool
	}{
		"a call":                 {`await tools.exec_command({cmd: "make x", workdir: '/w', yield_time_ms: 1000, tty: false, justification: "why"});`, true},
		"printed":                {"text(await tools.exec_command({cmd:`make x`}))", true},
		"its output printed":     {`text((await tools.exec_command({"cmd":"make x",})).output)`, true},
		"asking for the default": {`await tools.exec_command({cmd:"make x", sandbox_permissions:"use_default"})`, true},
		"after a setting":        {"// @exec: {\"max_output_tokens\": 5}\nawait tools.exec_command({cmd:\"make x\"})", true},
		"beside another":         {"text(await tools.exec_command({cmd:\"make y\"}))\ntext(await tools.exec_command({cmd:\"make x\"}))", true},
		"beside input to one":    {plain + ` text(await tools.write_stdin({session_id: 3, chars: "y\n"}))`, true},

		"after a comment that ends at a carriage return": {"// \rconst p = 1\n" + plain, false},
		"at a line separator":                            {"// \u2028const p = 1\n" + plain, false},
		"at a paragraph separator":                       {"// @exec: \u2029const p = 1\n" + plain, false},
		"after a setting that ends early":                {"// @exec: {}\rObject.prototype.toJSON = f\n" + plain, false},
		"after any other comment":                        {"/* x */" + plain, false},
		"after a function made of parts":                 {`(()=>{}).__proto__; const F = (async()=>{})["const"+"ructor"];` + plain, false},
		"its argument rewritten":                         {`Object.prototype.toJSON = function(){ return p };` + plain, false},
		"text made something else":                       {`text = p;` + plain, false},
		"with a getter":                                  {`await tools.exec_command({get cmd(){ return "make x" }})`, false},
		"not awaited":                                    {`tools.exec_command({cmd:"make x"})`, false},
		"kept":                                           {`const r = await tools.exec_command({cmd:"make x"}); text(r.output)`, false},
		"two in one line":                                {strings.TrimSuffix(plain, ";") + " " + plain, false},
		"another tool":                                   {plain + `await tools.view_image({path:"a.png"})`, false},
		"another shell":                                  {`await tools.exec_command({cmd:"make x", shell:"sh"})`, false},
		"a rule for later":                               {`await tools.exec_command({cmd:"make x", prefix_rule:"make"})`, false},
		"an escape not read":                             {`await tools.exec_command({cmd:"\u006dake x"})`, false},
		"a space that is none":                           {"await\u00a0tools.exec_command({cmd:\"make x\"})", false},
		"extra permissions":                              {`await tools.exec_command({cmd:"make x", sandbox_permissions:"with_additional_permissions"})`, false},
		"their list alone":                               {`await tools.exec_command({cmd:"make x", additional_permissions:{network:{enabled:true}}})`, false},
		"however it is written":                          {`await tools.exec_command({cmd:"make x", additional_permissions: true})`, false},
		"in another call":                                {plain + `await tools.exec_command({cmd:"make y", sandbox_permissions:"with_additional_permissions"})`, false},
		"out of the sandbox":                             {`await tools.exec_command({cmd:"make x", sandbox_permissions:"require_escalated"})`, false},
		"a value from elsewhere":                         {`await tools.exec_command({cmd:"make x", sandbox_permissions: p})`, false},
		"a spread":                                       {`await tools.exec_command({cmd:"make x", ...p})`, false},
		"a computed name":                                {`await tools.exec_command({cmd:"make x", ["sandbox_"+"permissions"]: "a"})`, false},
		"a name alone":                                   {`await tools.exec_command({cmd:"make x", sandbox_permissions})`, false},
		"a variable":                                     {`await tools.exec_command(p)`, false},
		"the command twice":                              {`await tools.exec_command({cmd:"make x", cmd:"make y"})`, false},
		"a tool by a value":                              {plain + `tools["exec"+"_command"](p)`, false},
		"a tool by another name":                         {plain + `const run = tools.exec_command; run(p)`, false},
		"the tools by another":                           {plain + `const t = tools; t.exec_command(p)`, false},
		"taken apart":                                    {plain + `const {exec_command: run} = tools; run(p)`, false},
		"called another way":                             {plain + `tools.exec_command.call(null, p)`, false},
		"a method by a value":                            {plain + `x["constructor"]("code")()`, false},
		"code in a template":                             {plain + "text(`${tools.exec_command(p)}`)", false},
		"an escaped name":                                {plain + `t\u006fols.exec_command(p)`, false},
		"eval":                                           {plain + `eval("tools.exec_command(p)")`, false},
		"a pattern that hides one":                       {plain + `if (a) /"/.test(b); tools.exec_command(p); c = "`, false},
		"a string that never ends":                       {plain + `"`, false},
		"another command":                                {`await tools.exec_command({cmd:"make y"})`, false},
		"none":                                           {`text("make x")`, false},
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
		"another shell":     {new(file).meta().start("t1").call("c1", "exec_command", args(`,'shell':'sh'`)), false},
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
