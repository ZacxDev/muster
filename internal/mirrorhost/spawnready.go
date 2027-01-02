package mirrorhost

import (
	"context"
	"encoding/json"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/mirror"
)

// THIS HOST'S SPAWN READINESS (internal/mirror/spawnready.go): what it tells
// muster in its hello, and again whenever it changes, about starting an
// officer instance here — its allow-list, scratch spawns, and whether claude
// is found and logged in.
//
// 🔴 IT READS, IT NEVER DECIDES. Every spawn still runs every check in
// agentspawn.go; the readiness only lets muster say why a start would fail
// before it asks.
//
// 🔴 THE LOGIN CHECK PRINTS NO SECRET. `claude auth status --json` answers
// {loggedIn, authMethod, …, email, orgName …}; only loggedIn is read, and
// nothing of the answer is logged or sent.

// spawnReadyEvery is how often a connection re-reads its readiness, sending
// it only when it changed (a login done in the meantime, a PATH fixed).
const spawnReadyEvery = time.Minute

// claudeAuthTimeout bounds the login check (measured: about 0.1 s).
const claudeAuthTimeout = 5 * time.Second

// spawnReadiness is this connection's readiness now; nil for a host that
// advertises none: a v1 tunnel, a read-only host, or the browser suite's
// fake spawn (whose fixture answers every spawn itself).
func (h *hostSide) spawnReadiness() *mirror.SpawnReadiness {
	if h.version < 2 || !h.c.cfg.Interactive || h.c.cfg.FakeSpawn != nil {
		return nil
	}
	sc := h.c.cfg.AgentSpawn
	mcpUp := h.c.spawnMCP.Load() != nil
	r := &mirror.SpawnReadiness{Unavailable: agentSpawnUnavailable(h.c.cfg), Repos: slices.Clone(sc.Repos), Scratch: sc.Enabled,
		// The chief kind (mirror.ChiefSpawnPreface) is started where a
		// scratch spawn is, on with -agent-spawn itself, but ONLY with this
		// mirror's MCP endpoint up: without it the chief's spawn is refused
		// (spawnChiefNoMCP), so muster neither offers this host nor retries
		// the chief here. The endpoint can come up after the hello (startMCP
		// runs on its own goroutine); the next re-read (spawnReadyEvery)
		// sends the change.
		Chief: sc.Enabled && mcpUp, ChiefNoMCP: sc.Enabled && !mcpUp,
		// An admin's update agent (mirror.UpdateSpawnPreface) starts where
		// any scratch spawn does: it needs no MCP endpoint of its own.
		Update: sc.Enabled,
		Claude: mirror.ClaudeMissing, Login: mirror.LoginUnknown}
	if r.Repos == nil {
		r.Repos = []string{}
	}
	// Codex, for the chief, an officer or an update agent: where this host starts one
	// and sends to it, since muster's turns reach it only so.
	if r.Unavailable == "" && h.codexSend() && h.c.codexOff(h.ctx) == "" {
		if bin, err := h.c.codexBinary(h.ctx); err == nil {
			r.Standing = map[string]string{mirror.SpawnRuntimeCodex: h.c.codexLogin(h.ctx, bin)}
		}
	}
	// The PATH read bounds itself (tmuxServerPath); claudeAuthTimeout is the
	// login check's alone.
	bin, err := h.c.claudeBinary(h.ctx)
	if err != nil {
		r.ClaudeDetail = err.Error() + claudePathHint
		return r
	}
	r.Claude = mirror.ClaudeFound
	if r.Unavailable != "" {
		// 🔴 NO SPAWN CAPABILITY, NO LOGIN CHECK (O-B round 0): a host that
		// starts no agent never runs `claude auth status` (every minute, on
		// spawnReadyEvery) for an answer nothing reads.
		return r
	}
	ctx, cancel := context.WithTimeout(h.ctx, claudeAuthTimeout)
	defer cancel()
	r.Login = claudeLogin(ctx, bin)
	return r
}

// claudePathHint follows a "claude is not found" detail: what to do about it.
const claudePathHint = "; set -claude-path (" + "MUSTER_MIRROR_CLAUDE_PATH" + ") to its absolute path, or put its directory on the tmux server's PATH (`tmux set-environment -g PATH …`)"

// claudeLogin is whether the claude at bin is logged in, by its own `auth
// status --json` (LoginUnknown when it cannot say: an older claude with no
// such subcommand, a timeout, an answer that does not parse).
func claudeLogin(ctx context.Context, bin string) string {
	out, err := exec.CommandContext(ctx, bin, "auth", "status", "--json").Output()
	if err != nil {
		return mirror.LoginUnknown
	}
	var st struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(string(out))), &st) != nil || st.LoggedIn == nil {
		return mirror.LoginUnknown
	}
	if *st.LoggedIn {
		return mirror.LoginYes
	}
	return mirror.LoginNo
}

// watchSpawnReady re-reads the readiness every spawnReadyEvery and sends it
// (TypeSpawnReady, through send: the connection's own) when it differs from
// what this connection last sent: the hello's at first. offered is whether
// the hello offered claude (Msg.AgentSpawn); when a re-read disagrees with it,
// reconnect ends the connection so a fresh hello carries the new offer. It
// ends with the connection.
func (h *hostSide) watchSpawnReady(sent *mirror.SpawnReadiness, offered bool, reconnect func(), send func(mirror.Msg) error) {
	if sent == nil {
		return
	}
	every := spawnReadyEvery
	if h.c.cfg.SpawnReadyEvery > 0 {
		every = h.c.cfg.SpawnReadyEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-t.C:
		}
		now := h.spawnReadiness()
		if h.ctx.Err() != nil {
			return // the connection ended during the read, which may have cut it short
		}
		if now == nil {
			continue
		}
		if offered != offersClaude(now) {
			// 🔴 THE OFFER IS THE HELLO'S, AND ONLY A NEW HELLO CHANGES IT.
			// muster places agents by Msg.AgentSpawn, which it reads from the
			// hello alone; a spawn-ready frame does not touch it. A mirror
			// that connected before its tmux server existed (a host just
			// booted) read "claude is not offered" and kept that for the whole
			// connection, though the readiness said "found" a minute later:
			// muster never placed an agent here. Reconnecting sends a fresh
			// hello, which re-reads the offer (and carries this readiness).
			// Compared against every re-read, not only a changed one: the
			// hello's offer and its readiness are two reads, and the binary
			// can appear between them.
			h.c.log.Printf("muster-mirror: -agent-spawn: the claude offer changed since this connection's hello; reconnecting to send it")
			reconnect()
			return
		}
		if now.Same(sent) {
			continue
		}
		if err := send(mirror.Msg{Type: mirror.TypeSpawnReady, SpawnReady: now}); err != nil {
			return
		}
		h.logReadyChange(sent, now)
		sent = now
	}
}

// offersClaude is whether readiness r means the hello would offer claude now:
// the same two conditions agentSpawnRuntimes checks (spawning available, and
// the binary resolves).
func offersClaude(r *mirror.SpawnReadiness) bool {
	return r.Unavailable == "" && r.Claude == mirror.ClaudeFound
}

// logSpawnReady logs a readiness as the mirror's startup sees it: what would
// keep an officer from starting here.
func (h *hostSide) logSpawnReady(r *mirror.SpawnReadiness) {
	// (claude not found is agentSpawnRuntimes' own line.)
	if r == nil || r.Unavailable != "" || r.Claude != mirror.ClaudeFound {
		return
	}
	if r.Login == mirror.LoginNo {
		h.c.log.Printf("muster-mirror: -agent-spawn: Claude Code is not logged in for this user: a spawned agent would stop at its login screen; run `claude` once here and log in")
	}
}

// logReadyChange logs what changed between two readinesses.
func (h *hostSide) logReadyChange(was, now *mirror.SpawnReadiness) {
	switch {
	case was.Claude != now.Claude && now.Claude == mirror.ClaudeFound:
		h.c.log.Printf("muster-mirror: -agent-spawn: claude is found now")
	case was.Claude != now.Claude:
		h.c.log.Printf("muster-mirror: -agent-spawn: claude is not offered: %s", now.ClaudeDetail)
	}
	if was.Login != now.Login {
		h.c.log.Printf("muster-mirror: -agent-spawn: Claude Code's login now reads %s", now.Login)
	}
}
