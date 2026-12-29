package mirror_test

import (
	"testing"

	"github.com/ZacxDev/muster/internal/mirror"
)

func menuNamesOf(c mirror.Catalog) map[string]string {
	out := map[string]string{}
	for _, e := range c.Commands {
		out[e.Name] = e.Source
	}
	return out
}

// TestAMenuNeverShowsAnotherRuntimesCommands: Claude Code's menu is its
// built-ins and its host's files; opencode's is its host's opencode list and
// nothing else; a runtime with no list has none. A catalog that is not the
// window's runtime's is not used, an older host's (Claude Code's files, naming
// no runtime) included.
func TestAMenuNeverShowsAnotherRuntimesCommands(t *testing.T) {
	files := mirror.Catalog{Commands: []mirror.CatalogEntry{{Name: "handoff", Source: "user", Kind: "skill"}}}
	list := mirror.Catalog{Runtime: "opencode", Commands: []mirror.CatalogEntry{{Name: "review", Source: "runtime", Kind: "command"}}}
	claude := mirror.SessionView{Claude: true}
	oc := mirror.SessionView{Runtime: "opencode", AgentSession: "ses_0fixture1a2b"}
	codex := mirror.SessionView{Runtime: "codex", AgentSession: "00000000-0000-7000-8000-000000000001"}
	skills := mirror.Catalog{Runtime: "codex", Commands: []mirror.CatalogEntry{{Name: "tidy", Source: "user", Kind: "skill"}}}
	none := mirror.SessionView{Runtime: "somecli"}
	for _, c := range []struct {
		name            string
		e               mirror.SessionView
		host            mirror.Catalog
		hasMenu, isHost bool
		want            string // one name that must be there
		wantN           int
	}{
		{"Claude Code", claude, files, true, true, "handoff", 40},
		{"Claude Code, opencode's list", claude, list, true, false, "compact", 39},
		{"opencode", oc, list, true, true, "review", 1},
		{"opencode, an older host's files", oc, files, true, false, "", 0},
		{"Codex", codex, skills, true, true, "tidy", 1},
		{"Codex, an older host's files", codex, files, true, false, "", 0},
		{"Codex, opencode's list", codex, list, true, false, "", 0},
		{"a runtime with no list", none, files, false, false, "", 0},
		{"a runtime with no list, opencode's list", none, list, false, false, "", 0},
	} {
		r := c.e.MenuSpec()
		menu, fromHost := r.Menu(c.host)
		n := menuNamesOf(menu)
		if r.HasMenu() != c.hasMenu || fromHost != c.isHost || len(n) != c.wantN || (c.want != "" && n[c.want] == "") {
			t.Errorf("%s: has a menu %v, the host's %v, %d commands %v; want %v, %v, %d with %q", c.name, r.HasMenu(), fromHost, len(n), n, c.hasMenu, c.isHost, c.wantN, c.want)
		}
	}
}

// TestACatalogNamesARuntimeThisMusterKnows: the name survives the wire's
// normalising, and a catalog of an unknown runtime is dropped whole.
func TestACatalogNamesARuntimeThisMusterKnows(t *testing.T) {
	in := mirror.Catalog{Runtime: "opencode", Commands: []mirror.CatalogEntry{{Name: "review", Source: "runtime", Kind: "command"}}}
	if out := mirror.NormalizeCatalog(in); out.Runtime != "opencode" || len(out.Commands) != 1 {
		t.Fatalf("opencode's: %+v", out)
	}
	in.Runtime = "somecli"
	if out := mirror.NormalizeCatalog(in); out.Runtime != "" || len(out.Commands) != 0 {
		t.Fatalf("an unknown runtime's: %+v", out)
	}
}
