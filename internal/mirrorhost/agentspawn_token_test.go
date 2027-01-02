package mirrorhost

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

// fixtureContentToken is a token in the shape muster mints (mca_ + 43
// base64url characters), pairwise distinct from every other fixture value.
var fixtureContentToken = "mca_" + strings.Repeat("Q", 21) + "z" + strings.Repeat("7", 21)

// TestTheTokenFileIsHandedFirstAndNeverAsAWord: the token's FILE path
// becomes the wrapper's first parameter and the wrapper gains the reading
// prefix; the token itself is no argv word. An opencode argv is refused.
func TestTheTokenFileIsHandedFirstAndNeverAsAWord(t *testing.T) {
	for _, mcp := range []spawnMCPWords{{}, {secret: "/run/p/1.mcp", config: "/run/p/mcp-config.json"}} {
		base := spawnArgv("/bin/sh", "/run/p/1", "/usr/bin/claude", "sid-1", mcp, notOfficer, false, "", false)
		got, err := withContentTokenFile(base, "/run/p/1.tok")
		if err != nil {
			t.Fatal(err)
		}
		if got[3] != contentTokenPrefix+base[3] || got[5] != "/run/p/1.tok" || !slices.Equal(got[6:], base[5:]) || len(got) != len(base)+1 {
			t.Fatalf("argv %q from %q", got, base)
		}
		if slices.Contains(got, fixtureContentToken) {
			t.Fatal("the token is an argv word")
		}
	}
	oc := spawnArgv("/bin/sh", "/run/p/1", "/usr/bin/muster-mirror", "sid-1", spawnMCPWords{}, notOfficer, true, "/usr/bin/opencode", false)
	if _, err := withContentTokenFile(oc, "/run/p/1.tok"); err == nil {
		t.Fatal("an opencode argv took the token")
	}
	if validContentToken("mca_short") || validContentToken("mmt_"+strings.Repeat("Q", 43)) || !validContentToken(fixtureContentToken) {
		t.Fatal("the token shape check is wrong")
	}
}

// TestTheWrapperExportsTheTokenAndDeletesItsFile runs the real wrapper (sh)
// with a stand-in for claude that prints its environment and arguments: the
// token is in mirror.ContentTokenEnv, the prompt still reaches the last
// argument, and both files are gone. CONTROL: the plain wrapper exports none.
func TestTheWrapperExportsTheTokenAndDeletesItsFile(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	run := func(withToken bool) string {
		prompt := write("p", "the prompt text")
		argv := spawnArgv(sh, prompt, "/usr/bin/env", "sid-1", spawnMCPWords{}, notOfficer, false, "", false)
		var tok string
		if withToken {
			tok = write("p.tok", fixtureContentToken)
			if argv, err = withContentTokenFile(argv, tok); err != nil {
				t.Fatal(err)
			}
		}
		// /usr/bin/env --session-id … fails on the flag; run sh's own "env"
		// through a tiny script instead: replace the binary word.
		script := write("claude.sh", "#!/bin/sh\nprintf 'TOKEN=%s\\n' \"$"+mirror.ContentTokenEnv+"\"\nfor a; do printf 'ARG=%s\\n' \"$a\"; done\n")
		if err := os.Chmod(script, 0o700); err != nil {
			t.Fatal(err)
		}
		for i, w := range argv {
			if w == "/usr/bin/env" {
				argv[i] = script
			}
		}
		// drop the login flag: the test's shell profile is not the point
		argv = slices.DeleteFunc(argv, func(w string) bool { return w == "-l" })
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("wrapper: %v\n%s", err, out)
		}
		if _, err := os.Stat(prompt); !os.IsNotExist(err) {
			t.Error("the prompt file was not deleted")
		}
		if withToken {
			if _, err := os.Stat(tok); !os.IsNotExist(err) {
				t.Error("the token file was not deleted")
			}
		}
		return string(out)
	}
	got := run(true)
	if !strings.Contains(got, "TOKEN="+fixtureContentToken+"\n") || !strings.Contains(got, "ARG=the prompt text\n") {
		t.Fatalf("with the token:\n%s", got)
	}
	if ctl := run(false); !strings.Contains(ctl, "TOKEN=\n") || strings.Contains(ctl, fixtureContentToken) {
		t.Fatalf("control, no token:\n%s", ctl)
	}
}

// TestAnOfficersWrapperExportsItsMarkerWithAndWithoutAToken runs the real
// wrapper (sh) of each officer context, with and without a content token, and
// a stand-in for claude that prints its environment and last argument: a
// lean officer gets MUSTER_SPAWN_KIND=officer and CLAUDE_CODE_DISABLE_CLAUDE_MDS=1,
// a full one the marker only, an agent neither (control) — and the token and
// the prompt still arrive whichever prefix leads.
func TestAnOfficersWrapperExportsItsMarkerWithAndWithoutAToken(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, c := range []struct {
		oc       officerContext
		kind, md string
	}{{officerLean, "officer", "1"}, {officerFull, "officer", ""}, {notOfficer, "", ""}} {
		for _, withToken := range []bool{false, true} {
			dir := t.TempDir()
			write := func(name, body string, mode os.FileMode) string {
				p := filepath.Join(dir, name)
				if err := os.WriteFile(p, []byte(body), mode); err != nil {
					t.Fatal(err)
				}
				return p
			}
			prompt := write("p", "the officer prompt", 0o600)
			script := write("claude.sh", "#!/bin/sh\nprintf 'KIND=%s\\nMDS=%s\\nTOKEN=%s\\n' \"$"+mirror.SpawnKindEnv+"\" \"$CLAUDE_CODE_DISABLE_CLAUDE_MDS\" \"$"+mirror.ContentTokenEnv+"\"\nfor a; do last=$a; done\nprintf 'LAST=%s\\n' \"$last\"\n", 0o700)
			argv := spawnArgv(sh, prompt, script, "sid-1", spawnMCPWords{}, c.oc, false, "", false)
			if withToken {
				if argv, err = withContentTokenFile(argv, write("p.tok", fixtureContentToken, 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			argv = slices.DeleteFunc(argv, func(w string) bool { return w == "-l" })
			cmd := exec.Command(argv[0], argv[1:]...)
			cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("context %d, token %v: %v\n%s", c.oc, withToken, err, out)
			}
			tok := ""
			if withToken {
				tok = fixtureContentToken
			}
			want := "KIND=" + c.kind + "\nMDS=" + c.md + "\nTOKEN=" + tok + "\nLAST=the officer prompt\n"
			if string(out) != want {
				t.Errorf("context %d, token %v:\n got %q\nwant %q", c.oc, withToken, out, want)
			}
		}
	}
}
