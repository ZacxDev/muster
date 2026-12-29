package main

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hooksAnswer is Codex's answer to hooks/list (its 0.180.0 shape) with muster's two
// hooks, each with the fields given over the good ones.
func hooksAnswer(start, approve string) string {
	h := func(event, over string) string {
		if over == "-" {
			return ""
		}
		if over == "" {
			over = `"command":"muster-mirror codex-hook","timeoutSec":600,"enabled":true,"trustStatus":"trusted"`
		}
		return `{"eventName":"` + event + `",` + over + `},`
	}
	return `{"id":2,"result":{"data":[{"cwd":"/x","hooks":[` + h("sessionStart", start) + h("permissionRequest", approve) +
		`{"eventName":"stop","command":"notify-send done","timeoutSec":5,"enabled":true,"trustStatus":"trusted"}]}]}}`
}

// TestDoctorCodexsHook: both hooks there, trusted and answered pass; no hook of muster's
// is a SKIP with the entry; everything that would leave an approval in the terminal
// while the owner thinks it reaches muster is a FAIL that says which.
func TestDoctorCodexsHook(t *testing.T) {
	const on = "MUSTER_MIRROR_INTERACTIVE=1\n"
	// another program's hook for approvals, beside muster's
	beside := func(rest string) string {
		return strings.Replace(hooksAnswer("", ""), `{"eventName":"stop"`, `{"eventName":"permissionRequest",`+rest+`},{"eventName":"stop"`, 1)
	}
	hook := func(rest string) string { return `"command":"muster-mirror codex-hook",` + rest }
	for name, c := range map[string]struct {
		answer  string
		policy  string
		env     string
		noSock  bool
		noBin   bool
		status  doctorStatus
		says    string
		fixSays string
		not     string
	}{
		"all set up":              {answer: hooksAnswer("", ""), env: on, status: statusPass, says: "Codex asks muster before its terminal"},
		"a Codex that never asks": {answer: hooksAnswer("", ""), policy: "never", env: on, status: statusPass, says: `approval_policy is "never" (`},
		"one that asks":           {answer: hooksAnswer("", ""), policy: "on-request", env: on, status: statusPass, says: "and you trust them", not: "never asks"},
		"by its full path":        {answer: hooksAnswer(`"command":"env A=b '/opt/x/muster-mirror' codex-hook","enabled":true,"trustStatus":"managed"`, ""), env: on, status: statusPass, says: "Codex asks muster"},
		"beside another that decides": {answer: beside(`"command":"env TOKEN=hunter2 /opt/x/auto-ok --key hunter2","enabled":true,"trustStatus":"trusted"`), env: on, status: statusPass,
			says: `You also trust another hook that can allow a command without you: "auto-ok"`},
		"beside one you do not trust": {answer: beside(`"command":"auto-ok","enabled":true,"trustStatus":"untrusted"`), env: on, status: statusPass, says: "and you trust them", not: "another hook"},
		"none of muster's":            {answer: hooksAnswer("-", "-"), env: on, status: statusSkip, says: "asked in its terminal only", fixSays: codexHookEntry},
		"another program's":           {answer: hooksAnswer("-", `"command":"other-mirror codex-hook","enabled":true,"trustStatus":"trusted"`), env: on, status: statusSkip, says: "asked in its terminal only"},
		"no approval hook":            {answer: hooksAnswer("", "-"), env: on, status: statusFail, says: "not at PermissionRequest"},
		"no start hook":               {answer: hooksAnswer("-", ""), env: on, status: statusFail, says: "not at SessionStart"},
		"not trusted":                 {answer: hooksAnswer("", hook(`"timeoutSec":600,"enabled":true,"trustStatus":"untrusted"`)), env: on, status: statusFail, says: "you have not trusted Codex's permissionRequest hook", fixSays: `it says "Hooks need review"`},
		"changed since":               {answer: hooksAnswer(hook(`"enabled":true,"trustStatus":"modified"`), ""), env: on, status: statusFail, says: "sessionStart hook for muster changed since you trusted it"},
		"turned off":                  {answer: hooksAnswer("", hook(`"timeoutSec":600,"enabled":false,"trustStatus":"trusted"`)), env: on, status: statusFail, says: "is turned off"},
		"a short limit":               {answer: hooksAnswer("", hook(`"timeoutSec":60,"enabled":true,"trustStatus":"trusted"`)), env: on, status: statusFail, says: "stops the hook after 60 seconds", fixSays: "timeout = 600"},
		"a read-only mirror":          {answer: hooksAnswer("", ""), status: statusFail, says: "this one is read-only"},
		"nobody listens":              {answer: hooksAnswer("", ""), env: on, noSock: true, status: statusFail, says: "is not listening"},
		"no such program":             {answer: hooksAnswer("", ""), env: on, noBin: true, status: statusFail, says: `runs "muster-mirror", which is not on this shell's PATH`},
		"a Codex without the ask":     {answer: `{"id":2,"error":{"code":-32601,"message":"x"}}`, env: on, status: statusSkip, says: "did not say which hooks it runs"},
	} {
		t.Run(name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "cxdoc") // a socket's path must be short
			if err != nil {
				t.Fatal(err)
			}
			defer os.RemoveAll(dir)
			if !c.noSock {
				if err := os.Mkdir(filepath.Join(dir, "hook-codex"), 0o700); err != nil {
					t.Fatal(err)
				}
				ln, err := net.Listen("unix", filepath.Join(dir, "hook-codex", "hook.sock"))
				if err != nil {
					t.Fatal(err)
				}
				defer ln.Close()
			}
			fs := healthySystem()
			fs.codex, fs.codexMCP, fs.codexSees = "codex-cli 0.180.0", codexServers(codexURL, "true", codexGoodHeaders), 28
			fs.codexHooks, fs.codexPolicy, fs.noMirrorBin = c.answer, c.policy, c.noBin
			r := runDoctorAgainst(t, healthyMuster(), fs, doctorOpts{mirrorEnvExtra: c.env + "MUSTER_MIRROR_HOOK_CONFIG=" + dir + "/hook.json\n"})
			if got := r.status("codex-hook"); got != c.status || !strings.Contains(r.stderr, c.says) || !strings.Contains(strings.Join(strings.Fields(r.stderr), " "), strings.Join(strings.Fields(c.fixSays), " ")) ||
				strings.Contains(r.stderr, "hunter2") || c.not != "" && strings.Contains(r.stderr, c.not) {
				t.Errorf("%s, want %s with %q and %q:\n%s", got, c.status, c.says, c.fixSays, r.stderr)
			}
		})
	}
}

// TestCodexsHooksAreReadFromItsAnswerAlone: the lines before it (the answer to
// initialize, notices) are none.
func TestCodexsHooksAreReadFromItsAnswerAlone(t *testing.T) {
	for _, l := range []string{`{"id":1,"result":{"userAgent":"x"}}`, `{"method":"account/updated","params":{}}`, "", "not json"} {
		if h, done, err := codexHooksIn([]byte(l)); done || err != nil || h != nil {
			t.Errorf("%q is taken for the answer: %v %v %v", l, h, done, err)
		}
	}
	h, done, err := codexHooksIn([]byte(hooksAnswer("", "")))
	if !done || err != nil || len(h) != 3 || h[1] != (codexHook{Event: "permissionRequest", Command: "muster-mirror codex-hook", Timeout: 600, Enabled: true, Trust: "trusted"}) {
		t.Fatalf("%+v %v %v", h, done, err)
	}
}

// TestCodexsPolicyIsReadFromItsAnswerAlone: one with parts is none of the named ones,
// and a Codex that will not say answers all the same.
func TestCodexsPolicyIsReadFromItsAnswerAlone(t *testing.T) {
	for line, want := range map[string]struct {
		policy string
		done   bool
	}{
		`{"id":3,"result":{"config":{"approval_policy":"never","model":"x"},"origins":{}}}`: {"never", true},
		`{"id":3,"result":{"config":{"approval_policy":{"granular":{"rules":true}}}}}`:      {"", true},
		`{"id":3,"result":{"config":{"approval_policy":null}}}`:                             {"", true},
		`{"id":3,"error":{"code":-32601,"message":"x"}}`:                                    {"", true},
		`{"id":2,"result":{"config":{"approval_policy":"never"}}}`:                          {"", false},
		`{"method":"x","params":{}}`:                                                        {"", false},
	} {
		if p, done := codexPolicyIn([]byte(line)); p != want.policy || done != want.done {
			t.Errorf("%s: %q %v", line, p, done)
		}
	}
}

// TestDoctorAsksCodexForItsHooksAndItsPolicy: both answers count, whichever comes first.
func TestDoctorAsksCodexForItsHooksAndItsPolicy(t *testing.T) {
	const policy = `{"id":3,"result":{"config":{"approval_policy":"never"}}}`
	for name, lines := range map[string]string{
		"the policy first":    policy + "\n" + hooksAnswer("", ""),
		"the hooks first":     hooksAnswer("", "") + "\n" + policy,
		"no word of a policy": hooksAnswer("", ""),
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "answers"), []byte(lines+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		bin := filepath.Join(dir, "codex")
		// It reads what it is asked, as Codex does, before it answers and ends.
		if err := os.WriteFile(bin, []byte("#!/bin/sh\nread a; read b; read c; read d\necho \"$c$d\" > '"+dir+"/asked'\ncat '"+dir+"/answers'\n"), 0o700); err != nil {
			t.Fatal(err)
		}
		says, err := probeCodexHooks(context.Background(), bin, "/w")
		want := "never"
		if name == "no word of a policy" {
			want = ""
		}
		if err != nil || len(says.hooks) != 3 || says.policy != want {
			t.Errorf("%s: %+v, %v", name, says, err)
		}
		asked, _ := os.ReadFile(filepath.Join(dir, "asked"))
		if string(asked) != `{"id":3,"method":"config/read","params":{"cwd":"/w"}}{"id":2,"method":"hooks/list","params":{"cwds":["/w"]}}`+"\n" {
			t.Errorf("%s: asked %s", name, asked)
		}
	}
}

var errNoHooks = errors.New("exit status 2")
