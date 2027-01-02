package host

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// `muster-mirror codex-hook` as Codex runs it. With nobody to answer, whatever is
// wrong, it exits 0 and prints NOTHING: Codex reads status 2 as a refusal and any
// decision printed as yours.

func TestCodexHookSaysNothingWithoutAnAnswer(t *testing.T) {
	const approval = `{"hook_event_name":"PermissionRequest","session_id":"01900000-0000-7000-8000-00000000000a","tool_name":"Bash","tool_input":{"command":"ls"}}`
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	token := filepath.Join(dir, "token")
	if err := os.WriteFile(token, []byte("mmt_x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	record := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	never := strings.Replace(approval, `"tool_name"`, `"permission_mode":"bypassPermissions","tool_name"`, 1)
	good := record("good.json", `{"url":"https://muster.example","tokenFile":"`+token+`","tmuxSocket":"/tmp/s"}`)
	noToken := record("no-token.json", `{"url":"https://muster.example","tmuxSocket":"/tmp/s"}`)
	for name, c := range map[string]struct {
		in, tmux, record string
		args             []string
		says             string
	}{
		"no muster-mirror listens": {in: approval, tmux: "/tmp/s,1,0", record: good, says: "the terminal asks: muster-mirror is not listening"},
		// Codex refuses by itself under this policy: muster-mirror is not even asked.
		"approval policy never":  {in: never, tmux: "/tmp/s,1,0", record: good, says: "nothing to ask: this session's approval policy is never"},
		"another tmux server":    {in: approval, tmux: "/tmp/other,1,0", record: good, says: "this pane is in no muster"},
		"outside tmux":           {in: approval, record: good, says: "this pane is in no muster"},
		"a record with no token": {in: approval, tmux: "/tmp/s,1,0", record: noToken, says: "names no token file"},
		"not JSON":               {in: "hello", tmux: "/tmp/s,1,0", record: good, says: "not JSON"},
		"another event":          {in: `{"hook_event_name":"Stop"}`, tmux: "/tmp/s,1,0", record: good, says: `nothing to do for "Stop"`},
		"a start with no Codex":  {in: `{"hook_event_name":"SessionStart","session_id":"01900000-0000-7000-8000-00000000000a"}`, tmux: "/tmp/s,1,0", record: good, says: "not recorded"},
		"an argument":            {args: []string{"--help"}, says: "usage: muster-mirror codex-hook"},
	} {
		t.Run(name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := runCodexHook(c.args, env(map[string]string{"TMUX": c.tmux, "TMUX_PANE": "%1", envHookConfig: c.record}), strings.NewReader(c.in), &out, &errb)
			if code != 0 || out.Len() != 0 || !strings.Contains(errb.String(), c.says) {
				t.Fatalf("exit %d, printed %q, said %q", code, out.String(), errb.String())
			}
			if _, err := os.Stat(filepath.Join(dir, "good-codex", "sessions")); err == nil {
				t.Fatal("a record was left")
			}
		})
	}
}

// panicky is an input that fails the way a bug does.
type panicky struct{}

func (panicky) Read([]byte) (int, error) { panic("a bug") }

// TestACodexHookThatPanicsAllowsAndRefusesNothing: Go's own exit status for a panic is
// 2, which Codex reads as "refused".
func TestACodexHookThatPanicsAllowsAndRefusesNothing(t *testing.T) {
	var out, errb bytes.Buffer
	if code := runCodexHook(nil, env(nil), panicky{}, &out, &errb); code != 0 || out.Len() != 0 || !strings.Contains(errb.String(), "the terminal asks: a bug") {
		t.Fatalf("exit %d, printed %q, said %q", code, out.String(), errb.String())
	}
}
