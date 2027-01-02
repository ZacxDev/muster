package api

import (
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// WHICH CLI STARTS HAVE BEEN GIVEN THEIR TOOLS (docs/chief.md "A chat's first
// message waits for its tools").
//
// The Claude Code CLI fixes the tools a turn has when the prompt is SUBMITTED,
// and in a terminal it never waits for an MCP server that is still connecting.
// So the pod's ccd holds the first message of a CLI it has just started until
// that CLI has muster's tools. ccd cannot see the CLI's MCP connection; muster
// is the other end of it. ccd gives every CLI start a random name, the CLI
// sends it on every MCP request (agents.HeaderCCStart, in the MCP config `ccd
// seed` writes), and muster remembers when it answered a tools/list carrying
// it. ccd asks here.
//
// 🔴 ONE START, NOT ONE SESSION: a CLI restarted into the same conversation has
// a new name, so the connection of the process before it never answers for it.
//
// In memory, and that is enough: muster is one replica, and ccd keeps an
// answer once it has it. A muster restarted between a CLI's tools/list and
// ccd's question has forgotten it; ccd then restarts that CLI, which asks
// again (cmd/ccd toolgate.go).

// mcpStartPattern is a CLI start's name as ccd makes it: 16 random bytes, hex.
var mcpStartPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

const (
	// mcpStartsPerAgent bounds what one agent's token can make muster
	// remember: its newest starts. ccd asks about a start within seconds of it.
	mcpStartsPerAgent = 64
	// mcpReadyMaxWait bounds one GET /mcp/ready?wait=.
	mcpReadyMaxWait = 25 * time.Second
)

// mcpStarts is when each CLI start was last answered a tools/list, by agent.
type mcpStarts struct {
	mu      sync.Mutex
	byAgent map[int64][]mcpStart // oldest first
	changed chan struct{}        // closed, and replaced, on every note
}

type mcpStart struct {
	name string
	at   time.Time
}

// note records that agent's CLI start name was answered its tools at now. The
// FIRST answer is kept: a list asked for again does not make the tools newer.
func (m *mcpStarts) note(agent int64, name string, now time.Time) {
	if !mcpStartPattern.MatchString(name) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.byAgent[agent] {
		if s.name == name {
			return
		}
	}
	if m.byAgent == nil {
		m.byAgent = map[int64][]mcpStart{}
	}
	l := append(m.byAgent[agent], mcpStart{name, now})
	if len(l) > mcpStartsPerAgent {
		l = append([]mcpStart(nil), l[len(l)-mcpStartsPerAgent:]...)
	}
	m.byAgent[agent] = l
	if m.changed != nil {
		close(m.changed)
		m.changed = nil
	}
}

// listed is when agent's start name was answered its tools, and a channel
// closed on the next note of any start.
func (m *mcpStarts) listed(agent int64, name string) (at time.Time, ok bool, changed <-chan struct{}) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.changed == nil {
		m.changed = make(chan struct{})
	}
	for _, s := range m.byAgent[agent] {
		if s.name == name {
			return s.at, true, m.changed
		}
	}
	return time.Time{}, false, m.changed
}

// handleMCPReady serves GET /mcp/ready?start=<name>[&wait=<seconds>]: whether
// the calling agent's CLI start was answered its tools ({"listed":true,
// "age_ms":…}), waiting up to wait for it. Another agent's start reads as not
// listed.
func (s *Server) handleMCPReady(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	name := r.URL.Query().Get("start")
	if !mcpStartPattern.MatchString(name) {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "start is a CLI start's name (" + agents.HeaderCCStart + ")"})
		return
	}
	var wait time.Duration
	if v := r.URL.Query().Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "wait is a number of seconds"})
			return
		}
		wait = min(time.Duration(min(n, 3600))*time.Second, mcpReadyMaxWait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for waiting := wait > 0; ; {
		at, ok, changed := s.mcpStarts.listed(a.ID, name)
		if ok {
			s.writeJSON(w, http.StatusOK, map[string]any{"listed": true, "age_ms": max(time.Since(at).Milliseconds(), 0)})
			return
		}
		if !waiting {
			s.writeJSON(w, http.StatusOK, map[string]any{"listed": false})
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			waiting = false
		case <-r.Context().Done():
			return
		}
	}
}
