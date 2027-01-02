package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestDoctorAskHookThatWrapsMusterMirrorAsk: the ask-hook check when the
// AskUserQuestion hook is a WRAPPER (a gate script that runs `muster-mirror
// ask` itself). The settings cannot show that it does; the stamp `muster-mirror
// ask` writes on every run can. A fresh stamp passes, a stale or missing one is
// "unconfirmed" — never "ask cards are off", which is kept for a machine with
// no AskUserQuestion hook at all.
//
// The stamp is written at the LITERAL paths the hook writes
// ($XDG_STATE_HOME/muster-mirror/ask-last-run, else
// ~/.local/state/muster-mirror/ask-last-run; internal/cmd/host's
// TestAskStampsEachRun pins the hook's side to the same literals).
func TestDoctorAskHookThatWrapsMusterMirrorAsk(t *testing.T) {
	const (
		direct  = `{"hooks":{"PreToolUse":[{"matcher":"AskUserQuestion","hooks":[{"type":"command","command":"muster-mirror ask","timeout":10}]}]}}`
		wrapper = `{"hooks":{"PreToolUse":[{"matcher":"AskUserQuestion","hooks":[{"type":"command","command":"python3 -P /opt/gate/ask-gate.py","timeout":10}]}]}}`
		// A wrapper on ANOTHER tool's matcher is no AskUserQuestion hook.
		otherTool = `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"python3 -P /opt/gate/bash-gate.py","timeout":10}]}]}}`
	)
	const (
		inXDG  = "xdg"  // the stamp under $XDG_STATE_HOME
		inHome = "home" // the stamp under ~/.local/state (no XDG_STATE_HOME)
		none   = ""     // no stamp
	)
	day := 24 * time.Hour
	for _, c := range []struct {
		name     string
		settings string
		stampIn  string
		age      time.Duration
		status   doctorStatus
		want     []string
		notWant  []string
	}{
		{"direct entry", direct, none, 0, statusPass,
			[]string{"Claude Code runs `muster-mirror ask` before AskUserQuestion"}, []string{"wraps"}},
		{"wrapper, stamp 3 hours old under XDG_STATE_HOME", wrapper, inXDG, 3*time.Hour + 7*time.Minute, statusPass,
			[]string{"wraps `muster-mirror ask`", "last ran 3 hours ago", "/state-xdg/muster-mirror/ask-last-run"}, []string{"ask cards are off", "unconfirmed"}},
		{"wrapper, stamp 13 days old under ~/.local/state", wrapper, inHome, 13*day + 5*time.Hour, statusPass,
			[]string{"wraps `muster-mirror ask`", "last ran 13 days ago", "/.local/state/muster-mirror/ask-last-run"}, []string{"ask cards are off", "unconfirmed"}},
		{"wrapper, stamp 15 days old (stale)", wrapper, inXDG, 15*day + 2*time.Hour, statusSkip,
			[]string{"does not run `muster-mirror ask` directly", "no run of `muster-mirror ask` in the last 14 days", "unconfirmed until it runs once"},
			[]string{"ask cards are off", "wraps"}},
		{"wrapper, stamp 40 days old (stale)", wrapper, inHome, 40 * day, statusSkip,
			[]string{"does not run `muster-mirror ask` directly", "unconfirmed until it runs once"}, []string{"ask cards are off", "wraps"}},
		{"wrapper, no stamp", wrapper, none, 0, statusSkip,
			[]string{"does not run `muster-mirror ask` directly", "unconfirmed until it runs once"}, []string{"ask cards are off", "wraps"}},
		// A fresh stamp alone does not make a hook: no AskUserQuestion hook is
		// still "off", whatever ran before.
		{"no AskUserQuestion hook, fresh stamp", otherTool, inXDG, 2 * time.Hour, statusSkip,
			[]string{"ask cards are off on this machine: no PreToolUse hook runs `muster-mirror ask`"}, []string{"unconfirmed", "wraps"}},
		{"no settings file", "", none, 0, statusSkip,
			[]string{"ask cards are off on this machine: no PreToolUse hook runs `muster-mirror ask`"}, []string{"unconfirmed", "wraps"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			xdg := filepath.Join(t.TempDir(), "state-xdg")
			if c.settings != "" {
				_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o700)
				if err := os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(c.settings), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			getenv := func(string) string { return "" }
			var stamp string
			switch c.stampIn {
			case inXDG:
				getenv = func(k string) string {
					if k == "XDG_STATE_HOME" {
						return xdg
					}
					return ""
				}
				stamp = filepath.Join(xdg, "muster-mirror", "ask-last-run")
			case inHome:
				stamp = filepath.Join(home, ".local", "state", "muster-mirror", "ask-last-run")
			}
			if stamp != "" {
				_ = os.MkdirAll(filepath.Dir(stamp), 0o700)
				at := time.Now().Add(-c.age).UTC().Format(time.RFC3339)
				if err := os.WriteFile(stamp, []byte(at+"\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			env := filepath.Join(home, "mirror.env")
			_ = os.WriteFile(env, []byte("MUSTER_MIRROR_URL=http://localhost:8105\n"), 0o600)
			d := &doctorRun{a: &app{homeDir: home, getenv: getenv}, mirrorEnv: env}
			d.checkAskHook()
			got := d.checks[len(d.checks)-1]
			if got.Name != "ask-hook" || got.Status != c.status {
				t.Fatalf("ask-hook = %+v, want %s", got, c.status)
			}
			for _, w := range c.want {
				if !strings.Contains(got.Detail, w) {
					t.Errorf("detail %q lacks %q", got.Detail, w)
				}
			}
			for _, w := range c.notWant {
				if strings.Contains(got.Detail, w) {
					t.Errorf("detail %q has %q", got.Detail, w)
				}
			}
			// The wrapper's command line is never shown (it can hold a credential).
			if strings.Contains(got.Detail+got.Fix, "ask-gate.py") {
				t.Errorf("the hook's command reached the output: %+v", got)
			}
			if c.status == statusSkip && strings.Contains(c.name, "wrapper") &&
				!strings.Contains(got.Fix, "have that hook run `muster-mirror ask`, passing it the hook's stdin") {
				t.Errorf("fix %q does not say to run `muster-mirror ask` from the hook", got.Fix)
			}
		})
	}
}
