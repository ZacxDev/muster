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
	// Turned on again by a later rule, and one of the two that shared a name turned off.
	write(t, filepath.Join(repo, ".codex/config.toml"), "[[skills.config]]\nname = \"off-by-name\"\nenabled = true\n"+
		"[[skills.config]]\npath = \""+filepath.Join(agents, "skills/twice-a")+"\"\nenabled = false\n")
	want = []string{"project:deep-skill", "project:near-skill", "project:twice", "runtime:bundled", "user:mine", "user:off-by-name", "user:old-place"}
	if got := codexSkillNames(t, s, codexHome, cwd); !slices.Equal(got, want) {
		t.Fatalf("after the project's own rules: offered %q, want %q", got, want)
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
