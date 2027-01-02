package mirrorhost

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ZacxDev/muster/internal/mirror"
)

// A CODEX WINDOW'S MENU: the skills its session can be asked to use by name.
//
// 🔴 ONLY WHAT A QUEUED MESSAGE RUNS IS OFFERED. Codex reads `$<name>` anywhere in a
// message's text, a queued one's included, and loads that skill for the turn
// (upstream, codex-rs/skills/src/selection.rs). Its own commands (/compact, /model)
// belong to the terminal's box: queued, they are text for the model (measured). Codex
// reads no custom prompt files any more.
//
// WHERE SKILLS ARE (upstream, codex-rs/ext/skills/src/host_roots.rs): .agents/skills in
// the session's directory and each one above it up to the repository's root,
// ~/.agents/skills, <CODEX_HOME>/skills and the ones Codex brings, under .system in
// that. Not read here: a plugin's, an administrator's in /etc/codex, and a project's
// .codex/skills, which count only in a project its owner trusts.
//
// A name that two enabled skills share runs neither (upstream), so it is not offered.

// The bounds of one skills directory's walk.
const (
	codexSkillDepth = 6
	codexSkillDirs  = 512
)

// codexSkillName is a name Codex reads whole after a `$`.
var codexSkillName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*(:[A-Za-z0-9][A-Za-z0-9_-]*)*$`)

// codexEnvNames are the `$` words Codex takes for the shell's, in any case.
var codexEnvNames = map[string]bool{"PATH": true, "HOME": true, "USER": true, "SHELL": true, "PWD": true,
	"TMPDIR": true, "TEMP": true, "TMP": true, "LANG": true, "TERM": true, "XDG_CONFIG_HOME": true}

var errCodexSkillRules = errors.New("muster cannot read which skills Codex's config.toml turns off")

func (codexRuntime) commands(_ context.Context, h *hostSide, ap AgentPane) ([]mirror.CatalogEntry, error) {
	m := codexSessionFile.FindStringSubmatch(ap.Transcript)
	if m == nil || ap.Codex == nil {
		return nil, errNoCodexViewNow
	}
	return h.c.catalog.codexSkills(m[1], ap.Codex.Cwd)
}

// codexSkills is the skills a session of the Codex home codexHome, working in cwd, runs
// by name.
func (s *CatalogScanner) codexSkills(codexHome, cwd string) ([]mirror.CatalogEntry, error) {
	type found struct {
		path string
		// foreign: its file is outside the places a skill of that directory may be read
		// from. It is not offered, but Codex does load it, so it holds its name.
		foreign bool
		mirror.CatalogEntry
	}
	var all []found
	seen := map[string]int{} // resolved path → its place in all, from 1
	add := func(root, source string, depth int, allow []string) {
		for _, p := range skillFiles(root, depth) {
			real, allowed := resolveAllowed(p, allow)
			if !allowed {
				var err error
				if real, err = filepath.EvalSymlinks(p); err != nil {
					continue
				}
			}
			if n := seen[real]; n > 0 && (!allowed || !all[n-1].foreign) {
				continue
			}
			// A foreign file is read for its name alone, which goes nowhere.
			h, ok := s.head(p, false, []string{string(filepath.Separator)})
			if !ok || h.description == "" {
				continue // Codex does not load a skill that has no description
			}
			name := h.name
			if name == "" {
				name = filepath.Base(filepath.Dir(p))
			}
			f := found{real, !allowed, mirror.CatalogEntry{Name: name, Description: h.description, Source: source, Kind: mirror.KindSkill}}
			if n := seen[real]; n > 0 {
				all[n-1] = f // the same file, found where it may be read
				continue
			}
			all = append(all, f)
			seen[real] = len(all)
		}
	}
	// 🔴 The person's own configuration alone: Codex takes no skill rule from a
	// repository's (upstream, skill_config_rules_from_stack).
	rules, bundled, err := codexSkillRules(filepath.Join(codexHome, "config.toml"))
	if err != nil {
		return nil, err
	}
	for _, d := range codexProjectDirs(cwd) {
		add(filepath.Join(d, ".agents", "skills"), mirror.SourceProject, codexSkillDepth, allowedRoots(d))
	}
	agents := filepath.Join(s.homeDir(), ".agents")
	own := append(allowedRoots(agents), allowedRoots(codexHome)...)
	add(filepath.Join(codexHome, "skills"), mirror.SourceUser, codexSkillDepth, own)
	add(filepath.Join(agents, "skills"), mirror.SourceUser, codexSkillDepth, own)
	if bundled {
		add(filepath.Join(codexHome, "skills", ".system"), mirror.SourceRuntime, 1, own)
	}

	off := map[string]bool{} // by resolved path
	for _, r := range rules {
		for _, f := range all {
			if r.name != "" && r.name == f.Name || r.path != "" && r.path == f.path {
				off[f.path] = !r.enabled
			}
		}
	}
	count := map[string]int{}
	for _, f := range all {
		if !off[f.path] {
			count[f.Name]++
		}
	}
	var out []mirror.CatalogEntry
	for _, f := range all {
		if !f.foreign && !off[f.path] && count[f.Name] == 1 && codexSkillName.MatchString(f.Name) && !codexEnvNames[strings.ToUpper(f.Name)] {
			out = append(out, f.CatalogEntry)
		}
	}
	return out, nil
}

// codexProjectDirs is cwd and the directories above it up to its repository's root;
// outside a repository, cwd alone.
func codexProjectDirs(cwd string) []string {
	if !filepath.IsAbs(cwd) {
		return nil
	}
	var out []string
	for d, i := filepath.Clean(cwd), 0; i < maxProjectDepth && d != filepath.Dir(d); d, i = filepath.Dir(d), i+1 {
		out = append(out, d)
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return out
		}
	}
	return out[:min(len(out), 1)]
}

// skillFiles is every SKILL.md at most depth directories below root, directory links
// followed and hidden directories passed over.
func skillFiles(root string, depth int) []string {
	var out []string
	dirs := 0
	var walk func(dir string, left int)
	walk = func(dir string, left int) {
		if dirs++; dirs > codexSkillDirs {
			return
		}
		ents, err := readDirBounded(dir)
		if err != nil {
			return
		}
		for _, e := range ents {
			p := filepath.Join(dir, e.Name())
			switch {
			case e.Name() == "SKILL.md":
				out = append(out, p)
			case left > 0 && (e.IsDir() || e.Type()&fs.ModeSymlink != 0 && isDir(p)):
				walk(p, left-1)
			}
		}
	}
	walk(root, depth)
	return out
}

// codexSkillRule is one [[skills.config]] table: a skill, by its name or by its
// SKILL.md's resolved path, turned on or off.
type codexSkillRule struct {
	name, path string
	enabled    bool
}

// codexBundledTable is the value of skills.bundled as an inline table.
var codexBundledTable = regexp.MustCompile(`^\{\s*enabled\s*=\s*(true|false)\s*,?\s*\}\s*(#.*)?$`)

// codexSkillRules reads what a config.toml says of skills, and nothing else of it: the
// [[skills.config]] tables, and whether Codex's own skills are on (skills.bundled.enabled). 🔴 One written in a way this does not read is an error, not a skill offered
// that Codex does not run.
func codexSkillRules(path string) (out []codexSkillRule, bundled bool, err error) {
	b, err := readBounded(path, maxConfigFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, true, nil
	}
	if err != nil {
		if _, serr := os.Stat(path); errors.Is(serr, fs.ErrNotExist) {
			return nil, true, nil
		}
		return nil, false, errCodexSkillRules
	}
	bundled = true
	section := ""
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(nil, maxConfigFile+1)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == "" || l[0] == '#' {
			continue
		}
		if l[0] == '[' {
			section, _, _ = strings.Cut(l, "#")
			if section = strings.ReplaceAll(strings.TrimSpace(section), " ", ""); section == "[[skills.config]]" {
				out = append(out, codexSkillRule{enabled: true})
			}
			continue
		}
		key, val, _ := strings.Cut(l, "=")
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		if section != "[[skills.config]]" {
			word, _, _ := strings.Cut(val, "#")
			word = strings.TrimSpace(word)
			full := strings.ReplaceAll(strings.Trim(section, "[]")+"."+key, " ", "")
			switch strings.TrimPrefix(full, ".") {
			case "skills", "skills.config":
				// The same rules as a list, or the whole table in one line.
				return nil, false, errCodexSkillRules
			case "skills.bundled.enabled":
				if word != "true" && word != "false" {
					return nil, false, errCodexSkillRules
				}
				bundled = word == "true"
			case "skills.bundled":
				t := codexBundledTable.FindStringSubmatch(val)
				if t == nil {
					return nil, false, errCodexSkillRules
				}
				bundled = t[1] == "true"
			}
			continue
		}
		r := &out[len(out)-1]
		switch key {
		case "enabled":
			word, _, _ := strings.Cut(val, "#")
			switch strings.TrimSpace(word) {
			case "true":
				r.enabled = true
			case "false":
				r.enabled = false
			default:
				return nil, false, errCodexSkillRules
			}
		case "name", "path":
			s := unquoteYAML(val) // the same two kinds of quotes
			if val == "" || val[0] != '"' && val[0] != '\'' || s == "" || s[0] == '"' || s[0] == '\'' {
				return nil, false, errCodexSkillRules
			}
			if key == "name" {
				r.name = s
				continue
			}
			if isDir(s) {
				s = filepath.Join(s, "SKILL.md")
			}
			if real, err := filepath.EvalSymlinks(s); err == nil {
				s = real
			}
			r.path = s
		}
	}
	return out, bundled, sc.Err()
}
