package mirror

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

// WHAT A HOST CAN START FOR AN OFFICER NOW (officers redesign O-B): the host's
// spawn readiness, advertised in its hello (Msg.SpawnReady) and again whenever
// it changes (TypeSpawnReady), so muster can tell — before it asks — whether a
// host officer's start would land, and say why not:
//
//   - its -agent-spawn-repos allow-list (Repos), whether it starts an
//     officer with no repository in a scratch directory (Scratch), and whether
//     it starts the chief itself there (Chief);
//   - whether claude resolves on the tmux server's PATH, or -claude-path
//     (Claude, ClaudeDetail);
//   - whether that claude is logged in (Login): Claude Code's own `claude auth
//     status`, read for its yes/no only — never its account, e-mail or token.
//
// 🔴 A HINT, NEVER A GATE ON THE HOST. The host still enforces its own
// allow-list, rate limit and audit log on every spawn (a compromised server
// gains nothing by reading this). muster uses it to choose a host for a
// "runtime": "auto" officer, to refuse a start it knows the host would refuse,
// in `muster doctor`, and to name the likely cause of an instance that never
// claims its item.
//
// BACKWARD-COMPATIBLE BOTH WAYS: an older muster ignores the field and the
// message type; an older host never sends them, and muster reads a nil
// readiness as "unknown" — it qualifies as before.

// TypeSpawnReady (host → muster): the host's spawn readiness changed
// (Msg.SpawnReady): sent only by a host that advertised one in its hello.
const TypeSpawnReady = "spawn-ready"

// What SpawnReadiness.Claude says about the claude binary.
const (
	// ClaudeFound: claude resolves (on the tmux server's PATH, or -claude-path).
	ClaudeFound = "found"
	// ClaudeMissing: it does not; ClaudeDetail says why.
	ClaudeMissing = "missing"
)

// What SpawnReadiness.Login says about Claude Code's login.
const (
	LoginYes = "yes"
	LoginNo  = "no"
	// LoginUnknown: the check could not answer (an older claude with no
	// `auth status`, a timeout, an answer that does not parse).
	LoginUnknown = "unknown"
)

// Bounds of a readiness as muster keeps it (CleanSpawnReady).
const (
	MaxReadyRepos  = 200
	MaxReadyDetail = 200
)

// SpawnReadiness is a host's spawn readiness (Msg.SpawnReady).
type SpawnReadiness struct {
	// Unavailable is why the host starts nothing at all now ("" when it can):
	// its -agent-spawn preconditions (not interactive, spawn off, no git …).
	Unavailable string `json:"unavailable,omitempty"`
	// Repos is the -agent-spawn-repos allow-list: lower-cased <owner>/<repo>
	// and <owner>/* entries (SpawnRepoAllowed reads it).
	Repos []string `json:"repos"`
	// Scratch: the host starts an OFFICER instance that has no repository in
	// a private scratch directory of its own (any host with -agent-spawn; an
	// older muster-mirror sends false).
	Scratch bool `json:"scratch,omitempty"`
	// Chief: the host starts THE CHIEF itself in a scratch directory (a
	// prompt beginning with ChiefSpawnPreface; three components PR 5a). An
	// older muster-mirror sends false, and refuses such a spawn.
	Chief bool `json:"chief,omitempty"`
	// ChiefNoMCP: the host would start the chief but its MCP endpoint
	// (-mcp-listen) is not up, without which it refuses the chief's spawn
	// (Chief is false). An older muster-mirror never sends it.
	ChiefNoMCP bool `json:"chiefNoMCP,omitempty"`
	// Update: the host starts an UPDATE agent in a scratch directory (a
	// prompt beginning with UpdateSpawnPreface). An older muster-mirror sends
	// false, and refuses such a spawn.
	Update bool `json:"update,omitempty"`
	// Claude is ClaudeFound or ClaudeMissing; ClaudeDetail why it is missing.
	Claude       string `json:"claude"`
	ClaudeDetail string `json:"claudeDetail,omitempty"`
	// Login is LoginYes, LoginNo or LoginUnknown.
	Login string `json:"login"`
	// Standing is each runtime beside Claude Code that the host starts the
	// chief, an officer's instance or an update agent as (SpawnSpec.Kinds), by
	// name, and its login: LoginYes, LoginNo or LoginUnknown. A muster-mirror
	// that starts Codex for the chief's own agents alone sends none. The chief
	// needs Chief beside it, whatever it runs as.
	Standing map[string]string `json:"standing,omitempty"`
}

// readyRepoRE is an allow-list entry's shape as muster keeps it: an
// <owner>/<repo> or <owner>/* (the host's ParseAgentSpawnRepos wrote it).
var readyRepoRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}/(\*|[a-z0-9._-]{1,100})$`)

// CleanSpawnReady is r as muster keeps it: nil stays nil; an entry of Repos
// that is not an allow-list entry is dropped (and the list bounded); Claude
// and Login outside their values read as missing and unknown; the free text
// is bounded. A host's word, kept only as a hint.
func CleanSpawnReady(r *SpawnReadiness) *SpawnReadiness {
	if r == nil {
		return nil
	}
	out := SpawnReadiness{Scratch: r.Scratch, Chief: r.Chief, ChiefNoMCP: r.ChiefNoMCP, Update: r.Update, Unavailable: capText(r.Unavailable, MaxReadyDetail), Repos: []string{},
		Claude: r.Claude, ClaudeDetail: capText(r.ClaudeDetail, MaxReadyDetail), Login: r.Login}
	for _, e := range r.Repos {
		e = strings.ToLower(strings.TrimSpace(e))
		if len(out.Repos) < MaxReadyRepos && readyRepoRE.MatchString(e) && !strings.Contains(e, "..") && !slices.Contains(out.Repos, e) {
			out.Repos = append(out.Repos, e)
		}
	}
	if out.Claude != ClaudeFound {
		out.Claude = ClaudeMissing
	}
	out.Login = cleanLogin(out.Login)
	for name, login := range r.Standing {
		if spec, ok := SpawnSpecOf(name); ok && name != SpawnRuntimeClaude && len(spec.Kinds) > 0 {
			if out.Standing == nil {
				out.Standing = map[string]string{}
			}
			out.Standing[name] = cleanLogin(login)
		}
	}
	return &out
}

// cleanLogin is a host's word on a login as muster keeps it.
func cleanLogin(s string) string {
	if s == LoginYes || s == LoginNo {
		return s
	}
	return LoginUnknown
}

// capText is s, trimmed, at most n bytes on a rune boundary.
func capText(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	for n > 0 && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }

// SpawnRepoAllowed reports whether repo (an <owner>/<repo>) is on allow-list
// list: its exact lower-cased name, or the entry "<its owner>/*" — built from
// repo's own owner and compared for EQUALITY, never as a prefix, so
// "acme-evil/x" does not match "acme/*". THE one rule: the host's own check of
// every spawn (internal/mirrorhost) and muster's reading of a readiness.
func SpawnRepoAllowed(list []string, repo string) bool {
	r := strings.ToLower(repo)
	owner, _, _ := strings.Cut(r, "/")
	return slices.Contains(list, r) || slices.Contains(list, owner+"/*")
}

// clone is a copy of r (nil for nil): a HostView never shares the hub's.
func (r *SpawnReadiness) clone() *SpawnReadiness {
	if r == nil {
		return nil
	}
	c := *r
	c.Repos, c.Standing = slices.Clone(r.Repos), maps.Clone(r.Standing)
	return &c
}

// Same reports whether r and o say the same thing (nil equals nil only).
func (r *SpawnReadiness) Same(o *SpawnReadiness) bool {
	if r == nil || o == nil {
		return r == nil && o == nil
	}
	return r.Unavailable == o.Unavailable && slices.Equal(r.Repos, o.Repos) && r.Scratch == o.Scratch && r.Chief == o.Chief && r.ChiefNoMCP == o.ChiefNoMCP && r.Update == o.Update &&
		r.Claude == o.Claude && r.ClaudeDetail == o.ClaudeDetail && r.Login == o.Login && maps.Equal(r.Standing, o.Standing)
}
