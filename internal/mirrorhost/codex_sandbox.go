package mirrorhost

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// THE SANDBOX OF A CODEX MUSTER STARTS FOR ITSELF (the chief, an officer, an update
// agent). 🔴 IT ALWAYS HAS ONE, whatever the owner's own Codex does, unless this host's
// opt-in (codexBypass) takes it away. An agent the chief starts follows the owner's
// configuration instead (codexLimits).
//
// The settings are parsed, and there are three answers: they keep a sandbox, and then
// nothing is passed, since what is there may be stricter than what would replace it; they
// plainly turn it off, and then codexKeepSandbox overrules them; or muster cannot tell,
// and then nothing is started.
//
// What Codex makes of them (its config crate, 0.180.0): the machine's config.toml, then
// the owner's, then the command line, then the machine's managed_config.toml, which a flag
// therefore does not overrule. The last of them to set sandbox_mode or default_permissions
// decides, and default_permissions where one file sets both.

// codexKeepSandbox overrules an owner's configuration that turns the sandbox off.
var codexKeepSandbox = []string{"--sandbox", "workspace-write"}

// codexSandboxConf is what of a Codex configuration file says what its sandbox is.
type codexSandboxConf struct {
	SandboxMode        *string                 `toml:"sandbox_mode"`
	DefaultPermissions *string                 `toml:"default_permissions"`
	Permissions        map[string]codexProfile `toml:"permissions"`
	WorkspaceWrite     struct {
		WritableRoots []string `toml:"writable_roots"`
	} `toml:"sandbox_workspace_write"`
	// Profile chose one of Profiles in older versions; 0.180.0 reads neither.
	Profile  *string `toml:"profile"`
	Profiles map[string]struct {
		SandboxMode        *string `toml:"sandbox_mode"`
		DefaultPermissions *string `toml:"default_permissions"`
	} `toml:"profiles"`
}

// codexProfile is a permission profile: what it starts from, and what it grants, by path
// or by one of Codex's own names for a place.
type codexProfile struct {
	Extends    *string        `toml:"extends"`
	Filesystem map[string]any `toml:"filesystem"`
}

// codexSandboxIs is what a setting makes of the sandbox.
type codexSandboxIs int

const (
	codexSandboxUntold codexSandboxIs = iota
	codexSandboxKept
	codexSandboxOff
)

// codexSandboxError refuses a start whose sandbox is not certain.
func codexSandboxError(format string, a ...any) error {
	return fmt.Errorf("muster could not make sure that Codex would keep its sandbox here, so it did not start it: "+format, a...)
}

// codexStandingSandbox is the words that make sure such a Codex has a sandbox, by the
// configuration in home and the machine's in system: none where that keeps one.
func codexStandingSandbox(home, system string) ([]string, error) {
	const own = "config.toml"
	ownFile, machine, managed, required := filepath.Join(home, own), filepath.Join(system, own), filepath.Join(system, "managed_config.toml"), filepath.Join(system, "requirements.toml")
	confs, profiles := map[string]codexSandboxConf{}, map[string]codexProfile{}
	var roots []string
	for _, f := range []string{machine, ownFile, managed, required} {
		var c codexSandboxConf
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, codexSandboxError("%s cannot be read", f)
		}
		if err := toml.Unmarshal(b, &c); err != nil {
			return nil, codexSandboxError("%s is not a configuration muster can read", f)
		}
		if c.Profile != nil {
			if p := c.Profiles[*c.Profile]; p.SandboxMode != nil || p.DefaultPermissions != nil {
				return nil, codexSandboxError("%s chooses the profile %q, which has a sandbox setting of its own that not every Codex reads; set it at the top of the file", f, *c.Profile)
			}
		}
		for name, p := range c.Permissions {
			if _, twice := profiles[name]; twice {
				return nil, codexSandboxError("the permission profile %q is in more than one file", name)
			}
			profiles[name] = p
		}
		confs[f], roots = c, append(roots, c.WorkspaceWrite.WritableRoots...)
	}
	// What the machine's administrator set, no flag overrules.
	for _, f := range []string{managed, required} {
		if is, what := confs[f].sandbox(profiles); what != "" && is != codexSandboxKept {
			return nil, codexSandboxError("%s has %s, which muster cannot overrule", f, what)
		}
	}
	is, file, what := codexSandboxKept, "", ""
	for _, f := range []string{machine, ownFile, managed} {
		if i, w := confs[f].sandbox(profiles); w != "" {
			is, file, what = i, f, w
		}
	}
	if is == codexSandboxUntold {
		return nil, codexSandboxError("%s has %s, and muster cannot tell that this keeps one", file, what)
	}
	// workspace-write, which is also what Codex does unasked, has these open too.
	if what != `sandbox_mode = "read-only"` {
		for _, r := range roots {
			if codexOpens(r) {
				return nil, codexSandboxError("its sandbox_workspace_write.writable_roots has %q", r)
			}
		}
	}
	if is == codexSandboxOff {
		return codexKeepSandbox, nil
	}
	return nil, nil
}

// sandbox is what c's own setting makes of the sandbox, and that setting in words; "" when
// it has none.
func (c codexSandboxConf) sandbox(profiles map[string]codexProfile) (codexSandboxIs, string) {
	switch {
	case c.DefaultPermissions != nil:
		return codexProfileSandbox(*c.DefaultPermissions, profiles), fmt.Sprintf("default_permissions = %q", *c.DefaultPermissions)
	case c.SandboxMode != nil:
		is := map[string]codexSandboxIs{"read-only": codexSandboxKept, "workspace-write": codexSandboxKept, "danger-full-access": codexSandboxOff}[*c.SandboxMode]
		return is, fmt.Sprintf("sandbox_mode = %q", *c.SandboxMode)
	}
	return codexSandboxUntold, ""
}

// codexProfileSandbox is what the permission profile called name makes of the sandbox. One
// of the owner's own keeps it when nothing it grants, or what it starts from grants, opens
// the machine (codexOpens). One that does is not simply off: it may deny other places,
// which codexKeepSandbox would allow.
func codexProfileSandbox(name string, profiles map[string]codexProfile) codexSandboxIs {
	switch name {
	case ":read-only", ":workspace":
		return codexSandboxKept
	case ":danger-full-access":
		return codexSandboxOff
	}
	for range len(profiles) { // bounds a circle
		p, ok := profiles[name]
		if !ok || !codexGrantsHold(p.Filesystem) {
			return codexSandboxUntold
		}
		if p.Extends == nil || *p.Extends == ":read-only" || *p.Extends == ":workspace" {
			return codexSandboxKept
		}
		name = *p.Extends
	}
	return codexSandboxUntold
}

// codexGrantsHold reports whether no grant of a profile opens the machine: each is a word,
// or a table of them for places under it. Anything else is not known to hold.
func codexGrantsHold(grants map[string]any) bool {
	for place, g := range grants {
		switch g := g.(type) {
		case string:
			if g != "read" && g != "deny" && g != "none" && (g != "write" || codexOpens(place)) {
				return false
			}
		case map[string]any:
			for under, w := range g {
				if w != "read" && w != "deny" && w != "none" && (w != "write" || codexOpens(place) || filepath.IsAbs(under) || strings.Contains(under, "..")) {
					return false
				}
			}
		case int64: // glob_scan_max_depth: no grant
		default:
			return false
		}
	}
	return true
}

// codexOpens reports whether writing in place is as good as no sandbox: the whole machine,
// a directory the user's home is in, or the home itself. Of Codex's own names only the
// workspace's and the temporary directories' are known not to be; a pattern is not known.
func codexOpens(place string) bool {
	switch place {
	case ":workspace_roots", ":tmpdir", ":slash_tmp":
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return true
	}
	if rest, ok := strings.CutPrefix(place, "~/"); ok {
		place = filepath.Join(home, rest)
	}
	if !filepath.IsAbs(place) || strings.ContainsAny(place, "*?[") {
		return true
	}
	return pathWithin(realOrClean(home), realOrClean(place)) || pathWithin(filepath.Clean(home), filepath.Clean(place))
}
