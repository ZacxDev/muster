package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/mirrorpath"
)

// DOCTOR'S CODEX HOOK CHECK (docs/mirroring.md#approving-codexs-commands-from-muster):
// Codex runs `muster-mirror codex-hook` at SessionStart and at PermissionRequest, its
// owner trusts both, and this machine's muster-mirror answers them.
//
// Which hooks there are, from every place Codex reads them, and whether each is
// trusted is asked of Codex itself, by its app server's hooks/list over standard input
// and output: a hook's trust is a hash only Codex can work out. No session starts and
// nothing is sent to a model.

// codexHookEntry is what to add to Codex's config.toml, as INSTALL.md and
// docs/mirroring.md have it (tests/install_guide_test.py holds the three equal).
const codexHookEntry = `[[hooks.SessionStart]]
hooks = [{ type = "command", command = "muster-mirror codex-hook", timeout = 10 }]

[[hooks.PermissionRequest]]
hooks = [{ type = "command", command = "muster-mirror codex-hook", timeout = 600, statusMessage = "Answer in muster, or press a key to answer here" }]`

// codexHookSeconds is the shortest limit that does not cut the owner's time short:
// muster-mirror gives up by itself just before it.
const codexHookSeconds = 600

// codexTrustFix is how a hook is trusted, in Codex's own words.
const codexTrustFix = "start Codex; it says \"Hooks need review\": choose \"Review hooks\", check that the command is `muster-mirror codex-hook`, and trust it. Codex asks again whenever the entry changes"

// codexHook is one hook as Codex lists it.
type codexHook struct {
	Event   string `json:"eventName"`
	Command string `json:"command"`
	Timeout int    `json:"timeoutSec"`
	Enabled bool   `json:"enabled"`
	Trust   string `json:"trustStatus"`
}

// runsMusterHook reports whether h runs `muster-mirror codex-hook`, and the program it
// names.
func (h codexHook) runsMusterHook() (program string, ok bool) {
	f := strings.Fields(h.Command)
	for i := 0; i+1 < len(f); i++ {
		p := strings.Trim(f[i], `'"`)
		if filepath.Base(p) == "muster-mirror" && strings.Trim(f[i+1], `'"`) == "codex-hook" {
			return p, true
		}
	}
	return "", false
}

// decidesToo reports whether h is another program's hook that Codex lets allow or
// refuse a command.
func (h codexHook) decidesToo() bool {
	_, ours := h.runsMusterHook()
	return !ours && h.Event == "permissionRequest" && h.Enabled && (h.Trust == "trusted" || h.Trust == "managed")
}

// name is h's program: never its whole command, which can carry a credential.
func (h codexHook) name() string {
	for _, f := range strings.Fields(h.Command) {
		if f = strings.Trim(f, `'"`); f != "env" && !strings.Contains(f, "=") {
			return strconv.Quote(filepath.Base(f))
		}
	}
	return "one with no command"
}

// codexSays is what Codex's app server says of its hooks, and of its approval policy:
// "" when it did not say, or when the policy has parts.
type codexSays struct {
	hooks  []codexHook
	policy string
}

// probeCodexHooks asks bin's app server which hooks Codex runs in dir, and its
// approval policy there.
func probeCodexHooks(ctx context.Context, bin, dir string) (codexSays, error) {
	var says codexSays
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "app-server")
	in, err := cmd.StdinPipe()
	if err != nil {
		return says, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return says, err
	}
	if err := cmd.Start(); err != nil {
		return says, err
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	cwd, _ := json.Marshal(dir)
	if _, err := fmt.Fprintf(in, `{"id":1,"method":"initialize","params":{"clientInfo":{"name":"muster_doctor","version":"1"}}}`+"\n"+
		`{"method":"initialized"}`+"\n"+`{"id":3,"method":"config/read","params":{"cwd":%s}}`+"\n"+
		`{"id":2,"method":"hooks/list","params":{"cwds":[%s]}}`+"\n", cwd, cwd); err != nil {
		return says, err
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(nil, 4<<20)
	// The two answers come in any order.
	for hooked, policied := false, false; !hooked || !policied; {
		if !sc.Scan() {
			if hooked {
				return says, nil // its policy is a detail
			}
			return says, errors.Join(errors.New("codex app-server ended without saying"), sc.Err())
		}
		if p, ok := codexPolicyIn(sc.Bytes()); ok {
			says.policy, policied = p, true
			continue
		}
		hooks, done, err := codexHooksIn(sc.Bytes())
		if err != nil {
			return says, err
		}
		if done {
			says.hooks, hooked = hooks, true
		}
	}
	return says, nil
}

// codexPolicyIn is the approval policy in line, when it is the answer to config/read.
func codexPolicyIn(line []byte) (policy string, done bool) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Result struct {
			Config struct {
				Policy json.RawMessage `json:"approval_policy"`
			} `json:"config"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &m) != nil || string(m.ID) != "3" {
		return "", false
	}
	_ = json.Unmarshal(m.Result.Config.Policy, &policy) // an object is one with parts
	return policy, true
}

// codexHooksIn is the hooks in line, when it is the answer to hooks/list.
func codexHooksIn(line []byte) (hooks []codexHook, done bool, err error) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Error  json.RawMessage `json:"error"`
		Result struct {
			Data []struct {
				Hooks []codexHook `json:"hooks"`
			} `json:"data"`
		} `json:"result"`
	}
	if json.Unmarshal(line, &m) != nil || string(m.ID) != "2" {
		return nil, false, nil
	}
	if len(m.Error) > 0 && string(m.Error) != "null" {
		return nil, true, errors.New("this Codex does not list its hooks")
	}
	for _, d := range m.Result.Data {
		hooks = append(hooks, d.Hooks...)
	}
	return hooks, true, nil
}

func (d *doctorRun) checkCodexHook(ctx context.Context, bin string) {
	const name = "codex-hook"
	_, env := d.mirrorEnvValues()
	if env == nil {
		d.add(name, statusSkip, "this machine has no muster-mirror settings ("+d.mirrorEnv+"): it is not connected", "")
		return
	}
	probe := d.sys.codexHooks
	if probe == nil {
		probe = probeCodexHooks
	}
	codex, err := probe(ctx, bin, d.a.homeDir)
	if err != nil {
		d.add(name, statusSkip, "Codex did not say which hooks it runs ("+err.Error()+")", "update Codex; to approve its commands from muster see docs/mirroring.md#approving-codexs-commands-from-muster")
		return
	}
	file := d.codexConfigFile()
	add := "add this to " + file + ", then " + codexTrustFix + ":\n" + codexHookEntry
	found := map[string]codexHook{}
	program := ""
	var others []string
	for _, h := range codex.hooks {
		if h.decidesToo() {
			others = append(others, h.name())
		}
		if p, ok := h.runsMusterHook(); ok {
			// One that runs counts before one that does not.
			if old, had := found[h.Event]; !had || old.Trust != "trusted" {
				found[h.Event], program = h, p
			}
		}
	}
	approve, asks := found["permissionRequest"]
	_, starts := found["sessionStart"]
	switch {
	case !asks && !starts:
		d.add(name, statusSkip, "Codex's approvals are asked in its terminal only: no Codex hook runs `muster-mirror codex-hook`", add)
		return
	case !asks:
		d.add(name, statusFail, "Codex runs `muster-mirror codex-hook` at SessionStart but not at PermissionRequest, so its approvals never reach muster", add)
		return
	case !starts:
		d.add(name, statusFail, "Codex runs `muster-mirror codex-hook` at PermissionRequest but not at SessionStart, so after /new muster cannot always tell which conversation asks", add)
		return
	}
	if _, err := d.sys.lookPath(program); err != nil {
		d.add(name, statusFail, "Codex's hook runs "+strconv.Quote(program)+", which is not on this shell's PATH",
			"put the full path of muster-mirror in the hook's command in "+file+", then "+codexTrustFix)
		return
	}
	for _, event := range []string{"sessionStart", "permissionRequest"} {
		h := found[event]
		switch {
		case !h.Enabled:
			d.add(name, statusFail, "Codex's "+event+" hook for muster is turned off", "turn it on in Codex: /hooks")
			return
		case h.Trust == "modified":
			d.add(name, statusFail, "Codex's "+event+" hook for muster changed since you trusted it, so Codex does not run it", codexTrustFix)
			return
		case h.Trust != "trusted" && h.Trust != "managed":
			d.add(name, statusFail, "you have not trusted Codex's "+event+" hook for muster yet, so Codex does not run it", codexTrustFix)
			return
		}
	}
	if approve.Timeout > 0 && approve.Timeout < codexHookSeconds {
		d.add(name, statusFail, "Codex stops the hook after "+strconv.Itoa(approve.Timeout)+" seconds, which is all the time you have to answer in muster",
			"set timeout = "+strconv.Itoa(codexHookSeconds)+" for the PermissionRequest hook in "+file+", then "+codexTrustFix)
		return
	}
	if v := strings.ToLower(strings.TrimSpace(env[envMirrorInteractive])); v != "1" && v != "true" {
		d.add(name, statusFail, "Codex asks muster-mirror, but this one is read-only, so nobody can answer in muster", "set "+envMirrorInteractive+"=1 in "+d.mirrorEnv+" and restart muster-mirror")
		return
	}
	record := expandHome(strings.TrimSpace(env["MUSTER_MIRROR_HOOK_CONFIG"]), d.a.homeDir)
	if record == "" {
		record = filepath.Join(d.a.homeDir, ".muster", "mirror-hook.json")
	}
	sock := mirrorpath.CodexHookSocket(mirrorpath.CodexHookDir(record))
	if c, err := net.DialTimeout("unix", sock, time.Second); err != nil {
		why := "does not answer"
		if errors.Is(err, os.ErrNotExist) {
			why = "is not listening"
		}
		d.add(name, statusFail, "Codex runs the hook, but this machine's muster-mirror "+why+" ("+sock+"), so Codex asks in its terminal",
			"update muster-mirror and restart it")
		return
	} else {
		_ = c.Close()
	}
	says := "Codex asks muster before its terminal: its hooks run `muster-mirror codex-hook`, and you trust them"
	if len(others) > 0 {
		// Codex runs them all: any refusal refuses, and else any of them allows.
		says += ". You also trust another hook that can allow a command without you: " + strings.Join(others, ", ")
	}
	if codex.policy == "never" {
		says += ". Codex's approval_policy is \"never\" (" + file + "), so it never asks and there is nothing to approve from muster: what would need approval fails at once"
	}
	d.add(name, statusPass, says, "")
}
