package mirrorhost

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// codexSkillsFixture is a home with a Codex home in it, a repository, and a directory
// of that to work in.
func codexSkillsFixture(t *testing.T) (s *CatalogScanner, codexHome, agents, repo, cwd string) {
	t.Helper()
	home := t.TempDir()
	codexHome, agents, repo = filepath.Join(home, ".codex"), filepath.Join(home, ".agents"), filepath.Join(home, "work", "repo")
	cwd = filepath.Join(repo, "pkg")
	for _, d := range []string{codexHome, agents, cwd, filepath.Join(repo, ".git")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return &CatalogScanner{Home: home}, codexHome, agents, repo, cwd
}

func codexSkillNames(t *testing.T, s *CatalogScanner, codexHome, cwd string) []string {
	t.Helper()
	got, err := s.codexSkills(codexHome, cwd)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range got {
		if e.Kind != "skill" {
			t.Errorf("%s is a %s", e.Name, e.Kind)
		}
		out = append(out, e.Source+":"+e.Name)
	}
	slices.Sort(out)
	return out
}

// TestACodexMenuIsTheSkillsAQueuedMessageRuns: the skills Codex finds for the session's
// directory, by the names it reads after a `$`, and none it would not run: one that is
// turned off, that shares its name with another, that has no description, whose name is
// a shell variable's or cannot be read whole, or that no `.agents` directory of the
// repository holds. No prompt file and none of Claude Code's skills is one.
func TestACodexMenuIsTheSkillsAQueuedMessageRuns(t *testing.T) {
	s, codexHome, agents, repo, cwd := codexSkillsFixture(t)
	skillAt := func(root, dir, name string) string {
		p := filepath.Join(root, dir, "SKILL.md")
		write(t, p, skill(name, "about "+name))
		return p
	}
	skillAt(filepath.Join(cwd, ".agents/skills"), "near", "near-skill")
	skillAt(filepath.Join(repo, ".agents/skills"), "group/deep", "deep-skill")
	skillAt(filepath.Join(filepath.Dir(repo), ".agents/skills"), "above", "above-the-repo")
	skillAt(filepath.Join(agents, "skills"), "mine", "mine")
	skillAt(filepath.Join(codexHome, "skills"), "old", "old-place")
	skillAt(filepath.Join(codexHome, "skills/.system"), "sys", "bundled")
	skillAt(filepath.Join(codexHome, "skills"), ".hidden/x", "hidden")
	skillAt(filepath.Join(agents, "skills"), "twice-a", "twice")
	skillAt(filepath.Join(repo, ".agents/skills"), "twice-b", "twice")
	skillAt(filepath.Join(agents, "skills"), "var", "path")
	skillAt(filepath.Join(agents, "skills"), "dot", "dotted.name")
	skillAt(filepath.Join(agents, "skills"), "off-name", "off-by-name")
	off := skillAt(filepath.Join(agents, "skills"), "off-path", "off-by-path")
	write(t, filepath.Join(agents, "skills/undescribed/SKILL.md"), "---\nname: undescribed\n---\nbody\n")
	write(t, filepath.Join(codexHome, "prompts/mine.md"), "a custom prompt\n")
	write(t, filepath.Join(repo, ".claude/skills/other/SKILL.md"), skill("claudes", "about it"))
	// The same skill, linked in from another place, is one skill.
	if err := os.Symlink(filepath.Join(agents, "skills/mine"), filepath.Join(codexHome, "skills/mine")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(codexHome, "config.toml"), "model = \"m\"\n[[skills.config]] # one\npath = \""+off+
		"\"\nenabled = false\n\n[[skills.config]]\nname = 'off-by-name'\nenabled = false # why\n[tui]\nconfig = \"x\"\n")

	want := []string{"project:deep-skill", "project:near-skill", "runtime:bundled", "user:mine", "user:old-place"}
	if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
		t.Fatalf("offered %q, want %q", got, want)
	}
	// 🔴 A repository's own configuration decides nothing: not what the person turned
	// off, not what they have, not whether there is a menu.
	rules := "[[skills.config]]\nname = \"off-by-name\"\nenabled = true\n" +
		"[[skills.config]]\npath = \"" + filepath.Join(agents, "skills/twice-a") + "\"\nenabled = false\n"
	for _, toml := range []string{rules, "[[skills.config]]\nname = \"mine\"\nenabled = false\n", "skills.config = [{ name = \"mine\", enabled = false }]\n"} {
		write(t, filepath.Join(repo, ".codex/config.toml"), toml)
		if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
			t.Fatalf("with the repository's %q: offered %q, want %q", toml, got, want)
		}
	}
	// The same rules in the person's: turned on again by a later one, and one of the two
	// that shared a name turned off.
	config, err := os.ReadFile(filepath.Join(codexHome, "config.toml"))
	must(t, err)
	write(t, filepath.Join(codexHome, "config.toml"), string(config)+rules)
	want = []string{"project:deep-skill", "project:near-skill", "project:twice", "runtime:bundled", "user:mine", "user:off-by-name", "user:old-place"}
	if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
		t.Fatalf("after the person's later rules: offered %q, want %q", got, want)
	}
}

// TestCodexsOwnSkillsCanBeTurnedOff: in each way TOML writes it.
func TestCodexsOwnSkillsCanBeTurnedOff(t *testing.T) {
	for toml, on := range map[string]bool{
		"": true, "[skills.bundled]\nenabled = true\n": true, "[other]\nbundled.enabled = false\n": true,
		"[skills.bundled]\nenabled = false # no\n": false, "[skills]\nbundled = { enabled = false }\n": false,
		"[skills]\nbundled.enabled = false\n": false, "skills.bundled.enabled = false\n": false,
	} {
		s, codexHome, agents, _, cwd := codexSkillsFixture(t)
		write(t, filepath.Join(agents, "skills/mine/SKILL.md"), skill("mine", "about it"))
		write(t, filepath.Join(codexHome, "skills/.system/sys/SKILL.md"), skill("bundled", "about it"))
		write(t, filepath.Join(codexHome, "config.toml"), toml)
		want := []string{"user:mine"}
		if on {
			want = []string{"runtime:bundled", "user:mine"}
		}
		if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
			t.Errorf("%q: offered %q, want %q", toml, got, want)
		}
	}
}

// TestASkillLinkedFromElsewhereIsNotOfferedAndHoldsItsName: neither a repository's link out
// of it nor the person's out of their own skill directories is shown; but Codex loads
// both, so another skill of that name runs no more than they do. A link to a skill that
// is offered under its own place is that one skill.
func TestASkillLinkedFromElsewhereIsNotOfferedAndHoldsItsName(t *testing.T) {
	s, codexHome, agents, repo, cwd := codexSkillsFixture(t)
	out := filepath.Join(filepath.Dir(filepath.Dir(repo)), "elsewhere")
	link := func(from, to string) {
		must(t, os.MkdirAll(filepath.Dir(from), 0o755))
		must(t, os.Symlink(to, from))
	}
	for _, n := range []string{"from-repo", "from-home", "clash"} {
		write(t, filepath.Join(out, n, "SKILL.md"), skill(n, "about "+n))
	}
	link(filepath.Join(repo, ".agents/skills/a"), filepath.Join(out, "from-repo"))
	link(filepath.Join(agents, "skills/b"), filepath.Join(out, "from-home"))
	link(filepath.Join(codexHome, "skills/c"), filepath.Join(out, "clash"))
	write(t, filepath.Join(repo, ".agents/skills/d/SKILL.md"), skill("clash", "the repository's"))
	write(t, filepath.Join(repo, ".agents/skills/e/SKILL.md"), skill("plain", "the repository's"))
	write(t, filepath.Join(agents, "skills/shared/SKILL.md"), skill("shared", "the person's"))
	link(filepath.Join(repo, ".agents/skills/f"), filepath.Join(agents, "skills/shared"))
	want := []string{"project:plain", "user:shared"}
	if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
		t.Fatalf("offered %q, want %q", got, want)
	}
}

// TestCodexSkillRulesThatCannotBeReadOfferNothing: which skills are off is then not
// known, so none is offered.
func TestCodexSkillRulesThatCannotBeReadOfferNothing(t *testing.T) {
	for _, c := range []struct{ name, toml string }{
		{"a list under [skills]", "[skills]\nconfig = [\n  { name = \"mine\", enabled = false },\n]\n"},
		{"a list at the top", "skills.config = [{ name = \"mine\", enabled = false }]\n"},
		{"an inline table", "skills = { config = [{ name = \"mine\", enabled = false }] }\n"},
		{"a value of another kind", "[[skills.config]]\nname = \"mine\"\nenabled = maybe\n"},
		{"the bundled table in another form", "[skills]\nbundled = { enabled = maybe }\n"},
		{"a multi-line string", "[[skills.config]]\nname = \"\"\"mine\"\"\"\nenabled = false\n"},
	} {
		s, codexHome, agents, _, cwd := codexSkillsFixture(t)
		write(t, filepath.Join(agents, "skills/mine/SKILL.md"), skill("mine", "about it"))
		if got := codexSkillNames(t, s, codexHome, cwd); len(got) != 1 {
			t.Fatalf("%s: control: %q", c.name, got)
		}
		write(t, filepath.Join(codexHome, "config.toml"), c.toml)
		if got, err := s.codexSkills(codexHome, cwd); err == nil || len(got) != 0 {
			t.Errorf("%s: offered %+v (%v)", c.name, got, err)
		}
	}
}

// TestASkillsDescriptionIsRedactedBeforeItIsCut: a description is host file content on
// its way to a phone, and what is cut must not lose the end a pattern needs.
func TestASkillsDescriptionIsRedactedBeforeItIsCut(t *testing.T) {
	s, codexHome, agents, _, cwd := codexSkillsFixture(t)
	const secret = "hunter2hunter2hunter2hunter2"
	write(t, filepath.Join(agents, "skills/mine/SKILL.md"), skill("mine", strings.Repeat("word ", 32)+"postgres://app:"+secret+"@db.example/x"))
	got, err := s.codexSkills(codexHome, cwd)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0].Description, "word word") {
		t.Fatalf("%+v (%v)", got, err)
	}
	if strings.Contains(got[0].Description, "hunter2") {
		t.Errorf("the description shows a password: %q", got[0].Description)
	}
}
