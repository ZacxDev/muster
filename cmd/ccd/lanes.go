package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
)

// LANES: ONE CLAUDE CODE CLI PER EXPLICIT MUSTER SESSION.
//
// ccd has always run ONE interactive CLI (the "primary", tmux session `cc`), and
// every muster chat session landed in it. A muster session started on the
// claude-code runtime with a model of its own (muster's chat_sessions.runtime,
// migration 0030) needs a conversation and a model of its own, so ccd runs it in
// a CLI of its own — a LANE:
//
//   - a request carrying X-Muster-CC-Session (the muster session key) is that
//     lane's turn; one WITHOUT it is the primary's, exactly as before, so every
//     session muster had before 0030 keeps landing in the one conversation it
//     always had;
//   - each lane is a tmux session `cc-<laneID(key)>` on ccd's socket, running
//     `env CCD_LANE=<id> claude [--model <m>] --session-id <laneUUID(key)>` the
//     first time and `… --resume <laneUUID(key)>` once its transcript exists —
//     the same resume-never-fork rule the primary keeps (supervise.go). A JOB
//     lane (a sha job's worktree) on a pool muster opted in also gets
//     `--permission-mode bypassPermissions` (jobmode.go); no other CLI does;
//   - each lane is its own *server (busy, the pending turn, the turn slot, the
//     session hooks) and its own *supervisor (restarts, crash loop), so two
//     lanes run turns at the same time and one lane's turn never answers
//     another's;
//   - a lane's hooks say which lane they are from: the CLI's environment holds
//     CCD_LANE, `ccd hook` sends it as ?lane=, and the hook listener hands the
//     event to that lane. A hook with no lane is the primary's.
//
// 🔴 THE PRIMARY RESUMES ITS OWN CONVERSATION BY ID, NEVER "THE NEWEST". Lanes
// write their transcripts in the same project directory (same workspace), so
// `claude --continue` — "the most recent conversation in this directory", read
// as the CLI boots — could resume a LANE's conversation in the primary. So the
// primary's session id is recorded when its SessionStart arrives
// (primaryRecordFile) — only when the primary's own process fired it, never a
// `claude` running inside it (proctree.go) — and every later primary start is
// `--resume <that id>`. With no usable record it is `--resume` of the newest
// transcript that is not a lane's, an interactive CLI's preferred
// (newestPrimaryTranscript), chosen by ccd before the start, so a lane
// transcript written while the CLI boots cannot be taken; it is never a bare
// `--continue` (supervisor.argv). So a lane may start before the primary ever
// has: a primary that crash-loops, or never reaches its prompt for a reason of
// its own, never sends SessionStart, and gating lanes on it refused every lane
// turn (503 not_ready, which muster's interactive chat does not re-send) for as
// long as it lasted. What a lane DOES wait for is the repository checkout, like
// the primary (server.laneFor).
//
// 🔴 MEMORY IS WHY THERE IS A CAP. A Claude Code CLI is a node process: measured
// at about 250MiB (median) to 550MiB (largest) on workstation CLIs, against the
// pod's 3Gi limit. At most maxLanes lanes run at once (CCD_MAX_SESSIONS, default
// 3). A lane needed beyond that stops the least recently used IDLE lane that no
// turn holds (lane.reserved): its conversation is on disk, and its next turn
// resumes it. When no lane is free to stop the new one is refused (503
// capacity), never queued.
//
// 🔴 A CHECK LANE IS THROWAWAY (X-Muster-CC-Ephemeral: 1 — muster sets it on a
// chief's stall check, internal/api nudgeRoute). Its key is one decision's, so
// its conversation is never wanted again:
//
//   - its CLI is STOPPED, and its slot freed, as soon as the last turn holding
//     it releases it — whatever the turn's outcome, a refusal before the paste
//     included (lanes.release). Nothing keeps an idle check CLI resident;
//   - it NEVER takes an operator lane's slot: at the cap a check may stop only
//     another check lane (pickEvictLocked); failing that it is refused with the
//     same typed 503 capacity, which muster reads as "not sent, retry next pass"
//     (agentgateway.LanesFull);
//   - an operator lane at the cap may stop an idle check lane like any other
//     (with the first rule there is none to stop).
//
// Its transcript stays on disk (a few KiB a check); nothing deletes it.
//
// 🔴 A CHAT LANE SAYS WHO IT IS (X-Muster-CC-MCP-Session: 1 — muster sets it
// on an officer's chat lane only, internal/api officerChatTurnContext). Every
// CLI in the pod calls muster's MCP server with the agent's one token, so a
// lane's call is otherwise indistinguishable from the primary's — and muster
// must charge a chat lane's reads to its chat, and refuse it queue work. Such a
// lane's CLI starts with `--mcp-config <file> --strict-mcp-config`: the file
// (laneMCPConfig, written on every start) is the user-scope mcpServers `ccd
// seed` registered, with muster's entry carrying X-Muster-CC-Session: <the
// lane's key> on every request. Fixed for the lane's life. Every other lane
// (the chief's, a job's) starts exactly as before.
//
// 🔴 A CHECK LANE HAS NO TOOLS (X-Muster-CC-Toolless: 1 — muster sets it on the
// same route as ephemeral, internal/api withRoute). A check's prompt quotes
// OTHER sessions' transcripts; fencing them as "data, not instructions" is
// prose, and a CLI with the chief's tools (Bash, Edit, WebFetch, muster's MCP
// route_to_session/agent_dispatch/…) could be steered into calling one. So the
// lane's CLI is started with toollessArgs: no built-in tool and no MCP server,
// and its only possible effect is its text reply, which muster parses and
// validates. Hooks are not tools: SessionStart, UserPromptSubmit and Stop still
// reach ccd, so the turn is driven exactly as any lane's. Fixed for the lane's
// life like ephemeral; operator lanes and the primary never carry the flags.
//
// A lane at a permission prompt shows on the agent's "awaiting approval" badge
// like the primary (blockedReporter), and one left there past stuckAfter may be
// stopped for a new session (pickEvictLocked).
//
// 🔴 THE PINNED LANE (X-Muster-CC-Pinned: 1 — muster sets it on every turn of
// the chief's PRIMARY chat when that chat is a lane, internal/api withRoute).
// Every delivery muster makes to the chief goes to its primary, so its CLI must
// never be the one stopped for an owner's side chat, nor refused at the cap:
//
//   - it is never evicted (pickEvictLocked skips it);
//   - it does not count against maxLanes: a pinned lane is started whatever the
//     cap, and an unpinned one is refused or evicts only among the unpinned;
//   - ONE lane is pinned at a time — a turn that pins its lane unpins every
//     other (after a fresh primary the old primary's lane becomes an ordinary
//     one) — and an unpinning that leaves more unpinned lanes than the cap
//     stops the least recently used idle ones until it does not (trimLocked),
//     as does every release. So the cap is exceeded by the ONE pinned CLI, and
//     beyond that only while every excess lane is held by a turn: each is
//     stopped as soon as the turn holding it releases it (PR #609 round 2 N1 —
//     before, each pin move left one more CLI running for good);
//   - pinning is the LATEST turn's word, not fixed for the lane's life: a turn
//     without the header unpins its lane (an old primary unarchived and talked
//     to as a side chat).
//
// ⚠ WHAT A LANE DOES NOT HAVE, STATED: /healthz's ok is the primary's alone — a
// lane that crash-loops is dropped and restarted by its next turn, it does not
// fail the pod.

// The request headers a lane turn carries. A WIRE CONTRACT with muster's
// internal/agents (turnroute.go), which this binary does not import;
// TestTheLaneHeadersAreMustersHeaders pins the two together.
const (
	headerCCSession = "X-Muster-CC-Session"
	headerCCModel   = "X-Muster-CC-Model"
	// headerCCWorkdir: the directory the lane's CLI works in, a machine job's
	// worktree (laneFor). Absent: ccd's own workspace.
	headerCCWorkdir = "X-Muster-CC-Workdir"
	// headerCCWorkdirUsed: ccd's answer on every lane turn — the directory the
	// lane's CLI works in — so muster can tell a ccd that honoured
	// headerCCWorkdir from one that predates it.
	headerCCWorkdirUsed = "X-Muster-CC-Workdir-Used"
	// headerCCEphemeral: "1" marks the lane a THROWAWAY check lane (see above).
	// Read only on a turn that names a session (headerCCSession); any other
	// value is an ordinary lane.
	headerCCEphemeral = "X-Muster-CC-Ephemeral"
	// headerCCToolless: "1" starts the lane's CLI with NO tools (see "A CHECK
	// LANE HAS NO TOOLS" above). Read only on a turn that names a session; any
	// other value is a lane with the CLI's usual tools.
	headerCCToolless = "X-Muster-CC-Toolless"
	// headerCCMCPSession: "1" starts the lane's CLI with an MCP config of its
	// own naming its session (see "A CHAT LANE SAYS WHO IT IS" above). Read
	// only on a turn that names a session; any other value changes nothing.
	headerCCMCPSession = "X-Muster-CC-MCP-Session"
	// headerCCLaneSecret: a chat lane's secret, required beside
	// headerCCMCPSession and written into its MCP config, so its calls prove
	// they are the lane's (internal/agents HeaderCCLaneSecret).
	headerCCLaneSecret = "X-Muster-CC-Lane-Secret"
	// headerCCLane: a CLI's lane on its MCP requests to muster, "" for the
	// original CLI (muster's agents.HeaderCCLane): laneRef in the MCP config,
	// which the CLI expands from its CCD_LANE.
	headerCCLane = "X-Muster-CC-Lane"
	laneRef      = "${CCD_LANE:-}"
	// headerCCPinned: "1" pins the lane — the chief's PRIMARY chat (see "THE
	// PINNED LANE" above). Read only on a turn that names a session.
	headerCCPinned = "X-Muster-CC-Pinned"
	// headerCCPromptAccepted: "1" on the 103 informational answer ccd writes
	// the moment the CLI accepted the pasted prompt (its UserPromptSubmit
	// matched it) — muster's agents.HeaderCCPromptAccepted, which marks an
	// owner's turn in flight from then until the turn's answer.
	headerCCPromptAccepted = "X-Muster-CC-Prompt-Accepted"
	// headerCCNewConversation: "1" on a turn of the PRIMARY (no
	// headerCCSession) starts a new conversation in its CLI before the turn
	// is typed (server.startNewConversation). Ignored on a lane's turn: an
	// explicit session is a conversation of its own already.
	headerCCNewConversation = "X-Muster-CC-New-Conversation"
	// headerCCNewConversationSession: ccd's answer to a turn carrying
	// headerCCNewConversation — the session id of the new conversation the
	// turn was typed into, on the 103 and the final answer (muster's
	// agents.HeaderCCNewConversationSession). Its absence is how muster tells
	// a ccd that predates the request header.
	headerCCNewConversationSession = "X-Muster-CC-New-Conversation-Session"
)

// toollessArgs are the flags a tool-less lane's CLI starts with: no built-in
// tool (`--tools=`, the one-token spelling of the CLI's documented `--tools ""`
// — "Use "" to disable all tools") and no MCP server (`--strict-mcp-config`
// with no --mcp-config: only the servers --mcp-config names are loaded, which
// is none, so the user-scope muster server `ccd seed` registers in .claude.json
// and any project .mcp.json are not even started).
//
// 🔴 BOTH ARE NEEDED; NEITHER IS A DENY-LIST. `--tools` governs the BUILT-IN set
// only: measured on the pinned CLI (2.1.296), `--tools=` alone still starts
// every configured MCP server, and `--strict-mcp-config` alone keeps all 24
// built-ins. Together the CLI's init reports tools [] and mcp_servers [], no
// MCP server process is spawned, and SessionStart/UserPromptSubmit hooks still
// fire (docs/configuration.md, "Tool-less check lanes"). Both are allow-lists
// that are empty, so a tool added to a later CLI is not in them.
//
// One token, not `--tools ""`: an empty argv element must survive tmux
// new-session and env intact, and this spelling does not depend on it.
var toollessArgs = []string{"--tools=", "--strict-mcp-config"}

// laneMode is what a turn's headers say about its lane beyond model and
// workdir. Both are fixed for the lane's life (acquireIn refuses a turn that
// disagrees with the running lane).
type laneMode struct {
	// ephemeral: headerCCEphemeral — a throwaway check lane.
	ephemeral bool
	// toolless: headerCCToolless — the CLI starts with toollessArgs.
	toolless bool
	// mcpSession: headerCCMCPSession — the CLI starts with laneMCPConfig.
	mcpSession bool
	// mcpSecret: headerCCLaneSecret — the lane's secret, which its MCP config
	// sends muster (required with mcpSession).
	mcpSecret string
	// pinned: headerCCPinned — the chief's primary (see "THE PINNED LANE").
	// Unlike the two above it is the latest turn's word (setPinnedLocked).
	pinned bool
}

// laneModelPattern is what a lane's --model may be: an alias ("opus") or a model
// id, optionally with the CLI's "[1m]" suffix. It is argv, so it is a closed set.
// The same set as muster's (internal/agents/session_runtime.go), pinned by test.
var laneModelPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,79}(\[1m\])?$`)

// defaultMaxLanes is CCD_MAX_SESSIONS's default (see the memory note above).
// An officer's chat sessions default to it (internal/officers
// DefaultChatSessions; TestTheChatSessionDefaultIsCcdsLaneDefault).
const defaultMaxLanes = 3

// envMaxLanes is the lane cap's variable. A WIRE CONTRACT with muster's
// agentspec.EnvCCDMaxSessions, which sets it on an officer pod that declares
// chat_sessions (TestTheChatSessionDefaultIsCcdsLaneDefault).
const envMaxLanes = "CCD_MAX_SESSIONS"

// laneStartTimeout bounds how long a lane's first turn waits for its new CLI's
// SessionStart. The CLI is starting because of THIS turn, so a not_ready on the
// first poll would refuse every first turn to a new session.
const laneStartTimeout = 60 * time.Second

// laneID is the lane's short name: tmux session `cc-<it>`, CCD_LANE, ?lane=.
// Hex, so it is safe in all three places whatever the session key holds.
// 🔴 agents.CCLaneID IS THE RULE: muster's terminal attach names a session's
// lane by it (agents.SessionTerminalLane), so a second spelling here could
// attach the Terminal view to another conversation.
func laneID(key string) string { return agents.CCLaneID(key) }

// isLaneID reports whether s has laneID's shape: agents.IsCCLaneID, the one
// check muster's terminal attach uses too.
func isLaneID(s string) bool { return agents.IsCCLaneID(s) }

// laneUUIDMarker begins every lane's session id, so a transcript file can be
// told to be a lane's by its name alone.
const laneUUIDMarker = "ccd11a9e"

// laneUUID is the lane's Claude Code session id: deterministic from the key, so
// a lane started again (after an eviction, a crash, a pod restart) resumes the
// same conversation. Shaped as a version-4, variant-1 UUID, because the pinned
// CLI checks --session-id against UUID patterns, some of which require that
// version and variant; the first 32 bits are laneUUIDMarker.
func laneUUID(key string) string {
	sum := sha256.Sum256([]byte("ccd-lane-uuid:" + key))
	b := sum[:16]
	copy(b[:4], []byte{0xcc, 0xd1, 0x1a, 0x9e})
	b[6] = 0x40 | (b[6] & 0x0f)
	b[8] = 0x80 | (b[8] & 0x3f)
	h := hex.EncodeToString(b)
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
}

// projectDir is the CLI's transcript directory for workspace (supervise.go's
// encoding, nonAlnum).
func projectDir(configDir, workspace string) string {
	return filepath.Join(configDir, "projects", nonAlnum.ReplaceAllString(workspace, "-"))
}

func transcriptExists(configDir, workspace, sessionID string) bool {
	fi, err := os.Stat(filepath.Join(projectDir(configDir, workspace), sessionID+".jsonl"))
	return err == nil && fi.Mode().IsRegular()
}

// primaryRecordFile holds the primary CLI's session id (see the type comment).
// On the volume, beside the CLI's own config, so it survives the pod.
const primaryRecordFile = "ccd-primary-session"

// sessionIDPattern is what a recorded id must look like before it becomes argv.
var sessionIDPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// recordPrimary writes the primary's session id, replacing the file atomically.
// A lane's id is never recorded (the caller is the primary's hook path; the
// marker check is the second line of defence).
func recordPrimary(configDir, sessionID string) error {
	if !sessionIDPattern.MatchString(sessionID) || strings.HasPrefix(sessionID, laneUUIDMarker) {
		return fmt.Errorf("not recording %q as the primary session id", sessionID)
	}
	path := filepath.Join(configDir, primaryRecordFile)
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == sessionID {
		return nil
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sessionID+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// recordedPrimary is the recorded primary session id when its transcript still
// exists, else "".
func recordedPrimary(configDir, workspace string) string {
	b, err := os.ReadFile(filepath.Join(configDir, primaryRecordFile))
	if err != nil {
		return ""
	}
	id := strings.TrimSpace(string(b))
	if !sessionIDPattern.MatchString(id) || strings.HasPrefix(id, laneUUIDMarker) || !transcriptExists(configDir, workspace, id) {
		return ""
	}
	return id
}

// Which tier of the unrecorded fallback chose the primary's conversation
// (newestPrimaryTranscript), for the log.
const (
	fallbackStampedCLI = "stamped cli"
	fallbackUnstamped  = "unstamped fallback"
)

// newestPrimaryTranscript chooses the conversation the primary resumes when no
// record names it, from the transcripts in the workspace's project directory
// that may be the primary's: not a lane's by name (laneUUIDMarker) and not a
// session a lane's hooks named (laneSessionsFile: a lane's /clear). It returns
// "" with none.
//
//  1. the newest of them written by an INTERACTIVE CLI (interactiveTranscript)
//     — so a newer `claude -p` run in the pod, which writes its transcript in
//     the same directory, is passed over (fallbackStampedCLI);
//  2. else the newest of them whatever its stamp (fallbackUnstamped).
//
// ⚠ TIER 2 IS DELIBERATE. A CLI that renames or drops the entrypoint stamp, or
// moves it past transcriptHeadCap, must degrade to "the newest non-lane
// transcript" (the behaviour before the stamp was read), never to a fresh start
// that silently abandons the primary's conversation.
func newestPrimaryTranscript(configDir, workspace string) (id, tier string) {
	dir := projectDir(configDir, workspace)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", ""
	}
	lanesSaw := laneSessions(configDir)
	type cand struct {
		name string
		at   time.Time
	}
	var cands []cand
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), ".jsonl")
		if !ok || !e.Type().IsRegular() || strings.HasPrefix(name, laneUUIDMarker) || !sessionIDPattern.MatchString(name) || lanesSaw[name] {
			continue
		}
		if fi, err := e.Info(); err == nil {
			cands = append(cands, cand{name, fi.ModTime()})
		}
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].at.After(cands[b].at) })
	for _, c := range cands {
		if interactiveTranscript(filepath.Join(dir, c.name+".jsonl")) {
			return c.name, fallbackStampedCLI
		}
	}
	if len(cands) > 0 {
		return cands[0].name, fallbackUnstamped
	}
	return "", ""
}

// transcriptHeadCap bounds how much of a transcript interactiveTranscript reads.
// The first entry carrying an entrypoint came within the first 6 lines and 5.7
// KiB of every workstation transcript measured that has one (811 of 813), and
// past the first KiB in most of them; the rest of a transcript can be many MiB.
const transcriptHeadCap = 64 << 10

// interactiveTranscript reports whether the transcript at path was written by an
// interactive CLI: its FIRST entry that carries an "entrypoint" says "cli".
// `claude -p` stamps "sdk-cli" (measured on CLI 2.1.289); the header entries a
// transcript opens with ("mode", "permission-mode", …) carry none. Each line is
// decoded as JSON and only the top-level field is read; a line that is not JSON
// (or that the cap cut) is skipped. No entrypoint within the cap is false: a
// fresh start beats resuming a conversation that cannot be shown to be one.
func interactiveTranscript(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	head, err := io.ReadAll(io.LimitReader(f, transcriptHeadCap))
	if err != nil {
		return false
	}
	// A line the cap cut short does not decode (a JSON object's text has no
	// shorter prefix that is one), so it is skipped like any other bad line.
	for _, line := range bytes.Split(head, []byte("\n")) {
		var entry struct {
			Entrypoint string `json:"entrypoint"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Entrypoint == "" {
			continue
		}
		return entry.Entrypoint == "cli"
	}
	return false
}

// laneSessionsFile holds the session ids lanes' SessionStart hooks named that
// are not marked as a lane's (laneUUIDMarker) — what /clear in a lane's CLI
// starts. Its transcript is an interactive CLI's like the primary's, so only
// this record tells it apart (newestPrimaryTranscript). Beside
// primaryRecordFile; the newest maxLaneSessions are kept.
const laneSessionsFile = "ccd-lane-sessions"

const maxLaneSessions = 256

// laneSessionsMu serializes laneSessionsFile's read-modify-write.
var laneSessionsMu sync.Mutex

// recordLaneSession adds id to laneSessionsFile. A lane's own id is not
// recorded: its name already says it is a lane's. Nor is the primary's
// recorded id: a lane that `/resume`s the primary's conversation must not mark
// it as a lane's, or the primary's fallback would pass over its own.
func recordLaneSession(configDir, id string) error {
	if !sessionIDPattern.MatchString(id) || strings.HasPrefix(id, laneUUIDMarker) {
		return nil
	}
	if b, err := os.ReadFile(filepath.Join(configDir, primaryRecordFile)); err == nil && strings.TrimSpace(string(b)) == id {
		return nil
	}
	laneSessionsMu.Lock()
	defer laneSessionsMu.Unlock()
	path := filepath.Join(configDir, laneSessionsFile)
	var ids []string
	if b, err := os.ReadFile(path); err == nil {
		for _, l := range strings.Fields(string(b)) {
			if l == id {
				return nil
			}
			ids = append(ids, l)
		}
	}
	ids = append(ids, id)
	if len(ids) > maxLaneSessions {
		ids = ids[len(ids)-maxLaneSessions:]
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strings.Join(ids, "\n")+"\n"), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// laneSessions is the set laneSessionsFile holds (empty when it is missing).
func laneSessions(configDir string) map[string]bool {
	b, err := os.ReadFile(filepath.Join(configDir, laneSessionsFile))
	if err != nil {
		return nil
	}
	set := map[string]bool{}
	for _, id := range strings.Fields(string(b)) {
		set[id] = true
	}
	return set
}

// laneTerminal is what a lane needs of tmux beyond what its supervisor does:
// ending its session when the lane is stopped.
type laneTerminal interface {
	cliPane
	terminal
	KillSession(ctx context.Context) error
}

// panePIDReader is a terminal that can name its pane's process
// (tmuxTerminal.PanePID).
type panePIDReader interface {
	PanePID(ctx context.Context, ref paneRef) (int, error)
}

// lane is one explicit session's CLI.
type lane struct {
	id, key, model string
	// workdir is the directory the lane's CLI works in: a job's worktree
	// (X-Muster-CC-Workdir), or "" for ccd's own workspace. Like the model it is
	// fixed for the lane's life.
	workdir string
	// ephemeral: a throwaway check lane (headerCCEphemeral), stopped when its
	// last turn releases it and never the reason an operator lane is stopped.
	// Fixed for the lane's life.
	ephemeral bool
	// toolless: the CLI starts with toollessArgs (headerCCToolless). Fixed for
	// the lane's life; set before its supervisor first builds argv.
	toolless bool
	// mcpSession: the CLI starts with an MCP config naming its session
	// (headerCCMCPSession, laneMCPConfig). Fixed for the lane's life, like
	// toolless; mcpSecret with it.
	mcpSession bool
	mcpSecret  string
	// mcpPath is the lane's written MCP config (removed when it stops), and
	// mcpBroken is set when a (re)start could not write it: the CLI then runs
	// with no MCP server, and the lane's next turn is refused (and the lane
	// stopped) rather than answered without tools. Guarded by startMu.
	mcpPath   string
	mcpBroken bool
	// pinned: the chief's primary (headerCCPinned): never evicted, not counted
	// against the cap. Guarded by lanes.mu; set by setPinnedLocked.
	pinned   bool
	srv      *server
	sup      *supervisor
	term     laneTerminal
	cancel   context.CancelFunc
	done     chan struct{} // closed when the supervisor's run returns
	lastUsed time.Time
	// reserved counts the turns holding this lane, from acquire until their
	// runTurn has returned (lanes.release). Guarded by lanes.mu.
	//
	// 🔴 A RESERVED LANE IS NEVER EVICTED, HOWEVER IDLE ITS SERVER LOOKS. From
	// acquire until runTurn takes the lane's turn slot — waitStarted included,
	// up to laneStartTimeout for a lane that is starting — the server's own
	// idle() is true: no slot held, nothing pending, nothing submitted. Counting
	// that as idle let two sessions at the cap evict each other's starting CLI
	// in turn, and let a paste land just before the eviction's kill-session (a
	// 504 and an unanswered prompt). The count is read and written under
	// lanes.mu, the lock eviction chooses under, so a turn that has its lane
	// cannot lose it.
	reserved int
	// startReturned: the CLI's `tmux new-session` has returned (laneStartWatch);
	// stoppedMidStart: stop ran before it had. Guarded by startMu.
	startMu         sync.Mutex
	startReturned   bool
	stoppedMidStart bool
}

// lanes is the set of running lanes.
type lanes struct {
	// newTerm builds the terminal for a lane's tmux session.
	newTerm func(target string) laneTerminal
	// newServer builds a lane's server (the primary's configuration).
	newServer                 func(term terminal) *server
	bin, configDir, workspace string
	max                       int
	startTimeout              time.Duration
	now                       func() time.Time
	// stuckAfter is how long a lane may sit at a permission prompt before it
	// may be stopped like an idle one (stuckLaneAfter; tests shorten it).
	stuckAfter time.Duration
	// tweak, when set, adjusts a new lane's supervisor (tests shorten its poll).
	tweak func(*supervisor)
	// jobBypass starts JOB lanes (workdir != "") with `--permission-mode
	// bypassPermissions` (CCD_JOB_PERMISSION_MODE, jobmode.go). Never a lane in
	// ccd's own workspace, never the primary.
	jobBypass bool
	// llmRouted: this pod's CLIs reach their model through muster's LLM proxy
	// (CCD_LLM_ROUTE=muster, images/claude-code-agent/credentials.sh). Only
	// then does a chat lane send its session key and secret on its model
	// requests (laneLLMEnv): on any other route they would go to the
	// provider.
	llmRouted bool
	// newTools builds a lane's toolGate (toolgate.go); nil when the pod is not
	// offered muster's MCP server. A tool-less lane gets none.
	newTools func() *toolGate
	// store is the muster whose server a chat lane's MCP config names.
	store musterStore

	// ocCfg runs opencode sessions (opencode.go); nil when ccd runs none, and
	// ocOff then says why.
	ocCfg *ocConfig
	ocOff string
	// ocTUITerm builds the tmux session an opencode lane's Terminal TUI runs
	// in (opencode_tui.go), by its name; nil: ccd starts none. ocTUIGrace is
	// how long one is kept with no client attached: the constant ocTUIGrace
	// when 0 (tests shorten it).
	ocTUITerm  func(target string) ocTUITerminal
	ocTUIGrace time.Duration
	// ocBusy is the opencode servers' own account of whether each runs a
	// session, by lane id (ocServersBusy), read off the lock just before every
	// lock that may evict or trim: pickOCEvictLocked takes no lane it marks,
	// or does not name. Guarded by mu.
	ocBusy map[string]bool

	mu  sync.Mutex
	set map[string]*lane // by laneID
	// oc is the running opencode lanes, by laneID (opencode.go). They count
	// against max with the Claude lanes, and either kind may be stopped for
	// the other at the cap.
	oc map[string]*ocLane
	// cx is the Codex turns running now, by laneID (codex.go): each counts
	// against max while it runs, and none is stopped for another session.
	cx map[string]*codexTurn
	// cxCfg runs Codex sessions; nil when ccd runs none, and cxOff then says why.
	cxCfg *codexConfig
	cxOff string

	// runs counts the lanes' run goroutines still going, stopped or not, so a
	// test can wait for every one of them to end (stopAll) before the next
	// test swaps the global logger they write to.
	runs sync.WaitGroup
}

// errLanesFull: every lane is mid-turn and the cap is reached.
var errLanesFull = errors.New("every Claude Code session ccd may run at once is mid-turn")

// errChecksFull: a throwaway check found the cap reached with no other check
// lane to stop (pickEvictLocked).
var errChecksFull = errors.New("every Claude Code session ccd may run at once is in use")

// dir is the directory ln's CLI works in.
func (l *lanes) dir(ln *lane) string {
	if ln.workdir != "" {
		return ln.workdir
	}
	return l.workspace
}

// get returns the running lane for id, if any (the hook path).
func (l *lanes) get(id string) *lane {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.set[id]
}

// acquire is acquireIn in ccd's own workspace, for an operator lane.
func (l *lanes) acquire(ctx context.Context, key, model string) (*lane, *failure) {
	return l.acquireIn(ctx, key, model, "", laneMode{})
}

// acquireIn returns key's lane, starting it in workdir ("" = ccd's workspace;
// the caller has validated it, laneFor) — and stopping an idle, unreserved one
// when at the cap — if it is not running. model and workdir must match a
// running lane's. The lane comes back RESERVED (lane.reserved): the caller
// releases it once its turn is over.
//
// mode.ephemeral marks a throwaway check lane: at the cap it may stop only
// another check lane, never an operator's (pickEvictLocked), and release stops
// it. mode.toolless starts its CLI with toollessArgs.
func (l *lanes) acquireIn(ctx context.Context, key, model, workdir string, mode laneMode) (*lane, *failure) {
	ephemeral := mode.ephemeral
	id := laneID(key)
	busy := l.ocServersBusy()
	l.mu.Lock()
	l.ocBusy = busy
	if ln, ok := l.set[id]; ok {
		if ln.model != model {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q runs on model %q, not %q: a session's model is fixed", key, ln.model, model)}
		}
		if ln.workdir != workdir {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q works in %q, not %q: a session's working directory is fixed", key, l.dir(ln), workdir)}
		}
		if ln.ephemeral != ephemeral {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q is ephemeral=%v, not %v: whether a session is a throwaway check is fixed", key, ln.ephemeral, ephemeral)}
		}
		// 🔴 A running lane's tools are what it was started with: a turn asking
		// for a tool-less CLI must never be pasted into one that has tools.
		if ln.toolless != mode.toolless {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q is toolless=%v, not %v: whether a session's CLI has tools is fixed", key, ln.toolless, mode.toolless)}
		}
		if ln.mcpSession != mode.mcpSession || ln.mcpSecret != mode.mcpSecret {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q is mcp_session=%v with its own lane secret, not this turn's: whether a session's MCP calls name it, and its secret, are fixed", key, ln.mcpSession)}
		}
		if ln.mcpConfigBroken() {
			// Its CLI is running with no MCP server: never answer a chat on it.
			delete(l.set, id)
			l.mu.Unlock()
			go ln.stop()
			return nil, &failure{Status: http.StatusInternalServerError, Type: failMCPConfig,
				Message: fmt.Sprintf("session %q: its MCP config could not be written when its CLI restarted; the lane is stopped, and the next turn starts it again", key)}
		}
		ln.reserved++
		l.setPinnedLocked(ln, mode.pinned)
		l.mu.Unlock()
		return ln, nil
	}
	if mode.mcpSession {
		// 🔴 A CHAT LANE'S CONFIG IS WRITTEN BEFORE ITS CLI IS STARTED (and
		// before another lane is evicted for it): a lane that would start with
		// no MCP server is refused, never run.
		if mode.mcpSecret == "" {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
				Message: fmt.Sprintf("session %q asks for an MCP config naming it (%s) without its lane secret (%s)", key, headerCCMCPSession, headerCCLaneSecret)}
		}
		if _, err := writeLaneMCPConfig(l.configDir, l.store, id, key, mode.mcpSecret); err != nil {
			l.mu.Unlock()
			return nil, &failure{Status: http.StatusInternalServerError, Type: failMCPConfig,
				Message: fmt.Sprintf("session %q: its MCP config could not be written: %v", key, err)}
		}
	}
	if l.cx[id] != nil {
		l.mu.Unlock()
		return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
			Message: fmt.Sprintf("session %q runs in Codex, not a Claude Code CLI: a session's runtime is fixed", key)}
	}
	if _, ok := l.oc[id]; ok {
		l.mu.Unlock()
		return nil, &failure{Status: http.StatusBadRequest, Type: failBadRequest,
			Message: fmt.Sprintf("session %q runs in opencode, not a Claude Code CLI: a session's runtime is fixed", key)}
	}
	var evict *lane
	var evictOC *ocLane
	stuck := false
	// A pinned lane (the chief's primary) is started whatever the cap, and is
	// not counted against it.
	if !mode.pinned && l.unpinnedLocked() >= l.max {
		if ephemeral {
			// A check stops only another check lane, never an opencode one.
			evict, stuck = l.pickEvictLocked(true)
		} else {
			evict, stuck, evictOC = l.pickAnyEvictLocked()
		}
		switch {
		case evictOC != nil:
			delete(l.oc, evictOC.id)
		case evict != nil:
			delete(l.set, evict.id)
		default:
			l.mu.Unlock()
			if ephemeral {
				return nil, &failure{Status: http.StatusServiceUnavailable, Type: failCapacity,
					Message: fmt.Sprintf("%v (%d; CCD_MAX_SESSIONS), and a throwaway check never stops a session's CLI — retry later", errChecksFull, l.max)}
			}
			return nil, &failure{Status: http.StatusServiceUnavailable, Type: failCapacity,
				Message: fmt.Sprintf("%v (%d; CCD_MAX_SESSIONS) — retry when one finishes", errLanesFull, l.max)}
		}
	}
	ln := l.newLane(id, key, model, workdir)
	ln.ephemeral, ln.toolless, ln.mcpSession, ln.mcpSecret = ephemeral, mode.toolless, mode.mcpSession, mode.mcpSecret
	if l.newTools != nil && !mode.toolless {
		ln.sup.tools = l.newTools()
	}
	l.setPinnedLocked(ln, mode.pinned)
	// Detached from the turn's request: the CLI outlives the turn that started it.
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	ln.cancel = cancel
	ln.reserved = 1
	l.set[id] = ln
	l.mu.Unlock()
	if evictOC != nil {
		log.Printf("ccd: stopping idle opencode session %s (%s) to start %s: at most %d run at once", evictOC.id, evictOC.key, id, l.max)
		evictOC.stop()
	}
	if evict != nil {
		if stuck {
			since, _ := evict.srv.awaitingSince()
			log.Printf("ccd: WARNING stopping session %s (%s), stuck at a permission prompt since %s, to start %s: "+
				"at most %d run at once; the prompt was never answered and its turn is abandoned",
				evict.id, evict.key, since.UTC().Format(time.RFC3339), id, l.max)
		} else {
			log.Printf("ccd: stopping idle session %s (%s) to start %s: at most %d run at once", evict.id, evict.key, id, l.max)
		}
		evict.stop()
	}
	l.runs.Add(1)
	go func() {
		defer l.runs.Done()
		ln.run(runCtx, l)
	}()
	return ln, nil
}

// unpinnedLocked is how many running lanes count against maxLanes: every one
// but the pinned, of either kind (a Claude lane or an opencode one).
// Caller holds l.mu.
func (l *lanes) unpinnedLocked() int {
	n := 0
	for _, t := range l.cx {
		if !t.own {
			n++
		}
	}
	for _, ln := range l.oc {
		if !ln.pinned {
			n++
		}
	}
	for _, ln := range l.set {
		if !ln.pinned {
			n++
		}
	}
	return n
}

// setPinnedLocked records the latest turn's word on whether ln is pinned: a
// pin unpins every other lane (one pinned lane at a time). Caller holds l.mu.
func (l *lanes) setPinnedLocked(ln *lane, pinned bool) {
	unpinned := ln.pinned && !pinned
	if pinned && l.unpinOthersLocked(ln, nil, ln.id, ln.key) {
		unpinned = true
	}
	ln.pinned = pinned
	if unpinned {
		l.trimLocked()
	}
}

// setOCPinnedLocked is setPinnedLocked for an opencode lane (the chief's
// primary on OpenRouter, headerOCPinned): ONE pinned lane of either kind at a
// time. Caller holds l.mu.
func (l *lanes) setOCPinnedLocked(ln *ocLane, pinned bool) {
	unpinned := ln.pinned && !pinned
	if pinned && l.unpinOthersLocked(nil, ln, ln.id, ln.key) {
		unpinned = true
	}
	ln.pinned = pinned
	if unpinned {
		l.trimLocked()
	}
}

// unpinOthersLocked unpins every pinned lane of either kind but cl or oc (the
// one being pinned, id and key for the log line), reporting whether it
// unpinned any. Caller holds l.mu.
func (l *lanes) unpinOthersLocked(cl *lane, oc *ocLane, id, key string) bool {
	did := false
	for _, o := range l.set {
		if o != cl && o.pinned {
			log.Printf("ccd: session %s (%s) is no longer pinned: %s (%s) is", o.id, o.key, id, key)
			o.pinned = false
			did = true
		}
	}
	for _, o := range l.oc {
		if o != oc && o.pinned {
			log.Printf("ccd: opencode session %s (%s) is no longer pinned: %s (%s) is", o.id, o.key, id, key)
			o.pinned = false
			did = true
		}
	}
	return did
}

// trimLocked stops the least recently used idle unpinned lanes no turn holds
// while more unpinned lanes run than the cap allows — the excess an unpinning
// leaves (setPinnedLocked). A lane a turn holds is never taken
// (pickEvictLocked); release trims again once its turn is over. Caller holds
// l.mu; each stop is lane.stop's bounded teardown, as release's is.
func (l *lanes) trimLocked() {
	for l.max > 0 && l.unpinnedLocked() > l.max {
		ev, _, oc := l.pickAnyEvictLocked()
		switch {
		case oc != nil:
			delete(l.oc, oc.id)
			log.Printf("ccd: stopping idle opencode session %s (%s): more sessions run than the cap (%d)", oc.id, oc.key, l.max)
			// Off the lock: an opencode server's stop waits for it to exit.
			go oc.stop()
		case ev != nil:
			delete(l.set, ev.id)
			log.Printf("ccd: stopping idle session %s (%s): more sessions run than the cap (%d) since the pinned primary moved", ev.id, ev.key, l.max)
			ev.stop()
		default:
			return
		}
	}
}

// stuckLaneAfter is stuckAfter's default.
const stuckLaneAfter = 10 * time.Minute

// pickEvictLocked chooses the lane to stop for a new one: the least recently
// used IDLE lane no turn holds; failing that, the lane no turn holds that has
// sat at a permission prompt longest, once that is past stuckAfter. Caller
// holds l.mu.
//
// 🔴 A LANE AT A PERMISSION PROMPT IS BUSY FOR EVER WITHOUT THIS. Its prompt was
// submitted and no Stop follows until someone answers in its terminal, so its
// server is never idle(); and the turn that drove it gives up (the caller's
// timeout) and releases the lane long before. CCD_MAX_SESSIONS such lanes
// refused every new session with 503 until the pod restarted. Answering is the
// operator's — the "awaiting approval" badge now shows a lane's prompt as well
// as the primary's (blockedReporter) — but after stuckAfter unanswered the lane
// is fair game: its conversation is on disk and its next turn resumes it.
//
// ⚠ NOT A TIMEOUT TO IDLE: the CLI would still be showing the dialog, and a
// paste into it would answer the dialog rather than reach the model.
//
// ⚠ A LANE A TURN STILL HOLDS IS NEVER TAKEN, stuck or not (lane.reserved).
//
// 🔴 FOR A CHECK (forCheck), ONLY ANOTHER CHECK LANE IS A CANDIDATE: a throwaway
// stall check is never the reason an operator's session loses its CLI. With no
// check lane to take, the caller refuses the check (503 capacity).
func (l *lanes) pickEvictLocked(forCheck bool) (evict *lane, stuck bool) {
	for _, ln := range l.set {
		// The pinned lane (the chief's primary) is never stopped for another.
		if ln.pinned || forCheck && !ln.ephemeral {
			continue
		}
		if ln.reserved == 0 && ln.srv.idle() && (evict == nil || ln.lastUsed.Before(evict.lastUsed)) {
			evict = ln
		}
	}
	if evict != nil {
		return evict, false
	}
	var oldest time.Time
	for _, ln := range l.set {
		if ln.pinned || ln.reserved != 0 || forCheck && !ln.ephemeral {
			continue
		}
		since, waiting := ln.srv.awaitingSince()
		if waiting && l.now().Sub(since) >= l.stuckAfterOr() && (evict == nil || since.Before(oldest)) {
			evict, oldest = ln, since
		}
	}
	return evict, evict != nil
}

func (l *lanes) stuckAfterOr() time.Duration {
	if l.stuckAfter > 0 {
		return l.stuckAfter
	}
	return stuckLaneAfter
}

// release ends one reservation acquire took — and, for a throwaway check lane
// no other turn holds, stops its CLI and frees its slot.
//
// 🔴 THE CHECK LANE IS STOPPED UNDER l.mu, out of the set AND killed in one
// critical section. Its tmux session is killed BY NAME, and a lane started again
// for the same key has the same name: removed from the set first and killed
// after the lock, a turn for that key arriving in between would start a new CLI
// that the kill then took down (the hazard lane.run's ownership check names).
// Under the lock such a turn waits, then starts a fresh lane. The kill is two
// tmux commands bounded by 5s (lane.stop) — the same teardown an eviction does.
//
// ⚠ ONLY THE LANE THIS RELEASE HOLDS (l.set[ln.id] == ln): one whose CLI ended
// on its own was already dropped and killed by lane.run, and a replacement for
// the key is a different lane with turns of its own.
func (l *lanes) release(ln *lane) {
	busy := l.ocServersBusy()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ocBusy = busy
	if ln.reserved > 0 {
		ln.reserved--
	}
	if ln.ephemeral && ln.reserved == 0 && l.set[ln.id] == ln {
		delete(l.set, ln.id)
		log.Printf("ccd: stopping check session %s (%s): its turn is over and a check's CLI is never kept", ln.id, ln.key)
		ln.stop()
	} else if !ln.pinned && ln.reserved == 0 && l.set[ln.id] == ln && ln.srv.parkedOnLimitMenu() {
		// 🔴 A LANE PARKED ON THE USAGE-LIMIT MENU IS STOPPED, NOT KEPT. The
		// menu stays until someone answers it — past the limit's reset — and
		// every turn meanwhile is refused 409 rate_limited before anything is
		// typed; nothing else ends it (the lane is idle, so only a cap
		// eviction would). Its conversation is on disk: its next turn starts
		// a fresh CLI that resumes it (--resume), and if the limit still
		// holds that turn says so again. Stopped under l.mu, as a check lane
		// is, so a turn for the key arriving now starts a new lane after it.
		// Never the pinned lane (the chief's primary chat).
		delete(l.set, ln.id)
		log.Printf("ccd: stopping session %s (%s): its pane is parked on the CLI's usage-limit menu; its next turn resumes it in a fresh CLI", ln.id, ln.key)
		ln.stop()
	}
	// An excess an unpinning left while every candidate was held (trimLocked).
	l.trimLocked()
}

func (l *lanes) newLane(id, key, model, workdir string) *lane {
	dir := l.workspace
	if workdir != "" {
		dir = workdir
	}
	term := l.newTerm(agents.CCLaneTmuxPrefix + id)
	ln := &lane{id: id, key: key, model: model, workdir: workdir, term: term,
		done: make(chan struct{}), lastUsed: l.now()}
	sup := newSupervisor(laneStartWatch{laneTerminal: term, ln: ln, routed: l.llmRouted}, l.bin, l.configDir, dir)
	if l.tweak != nil {
		l.tweak(sup)
	}
	uuid := laneUUID(key)
	sup.argvFn = func() ([]string, string) {
		argv := []string{"env", "CCD_LANE=" + id, l.bin}
		if model != "" {
			argv = append(argv, "--model", model)
		}
		// 🔴 JOB LANES ONLY (a sha job's worktree), and only on a pool muster
		// opted in (jobmode.go). The seeded settings refuse this flag otherwise.
		if workdir != "" && l.jobBypass {
			argv = append(argv, "--permission-mode", jobPermissionBypass)
		}
		// 🔴 A CHECK LANE'S CLI HAS NO TOOLS (see "A CHECK LANE HAS NO TOOLS").
		// Read on every start, so a restart or a resume is tool-less too.
		if ln.toolless {
			argv = append(argv, toollessArgs...)
		} else if ln.mcpSession {
			// 🔴 A CHAT LANE SAYS WHO IT IS. Fail CLOSED: a config that cannot
			// be written starts the lane with no MCP server at all, never with
			// the user-scope one, whose calls would read as the primary's.
			path, err := writeLaneMCPConfig(l.configDir, l.store, id, key, ln.mcpSecret)
			ln.startMu.Lock()
			ln.mcpBroken = err != nil
			if err == nil {
				ln.mcpPath = path
			}
			ln.startMu.Unlock()
			if err != nil {
				log.Printf("ccd: lane %s: its MCP config: %v; starting it with no MCP server, and refusing its next turn", id, err)
				argv = append(argv, "--strict-mcp-config")
			} else {
				argv = append(argv, "--mcp-config", path, "--strict-mcp-config")
			}
		}
		if transcriptExists(l.configDir, dir, uuid) {
			return append(argv, "--resume", uuid), modeContinue
		}
		return append(argv, "--session-id", uuid), modeFresh
	}
	srv := l.newServer(term)
	srv.supervisedBy(sup)
	// The lane CLI's own process, for the work counter (work.go): its pane's
	// process is the CLI (`env CCD_LANE=… claude` execs it).
	if pp, ok := term.(panePIDReader); ok {
		srv.cliPID = func(ctx context.Context) (int, error) { return sup.runningPID(ctx, pp.PanePID) }
	}
	srv.blockedSrc = id
	ln.srv, ln.sup = srv, sup
	return ln
}

// laneStartWatch is a lane's terminal as its supervisor sees it: it notes when
// the lane's `tmux new-session` has returned (lane.startReturned), so lane.stop
// can tell whether its kill could have missed a session that command was still
// creating.
//
// It also hands a chat lane's CLI its model-request headers (laneLLMEnv)
// through the pane's ENVIRONMENT, on its start and every restart.
type laneStartWatch struct {
	laneTerminal
	ln     *lane
	routed bool
}

// envStarter is a terminal that can start or respawn a pane with extra
// environment (tmuxTerminal: tmux -e). A terminal that cannot gets none: a
// chat lane then sends no lane headers and reads as the primary's.
type envStarter interface {
	StartEnv(ctx context.Context, dir string, argv, env []string) (paneRef, error)
	RespawnEnv(ctx context.Context, ref paneRef, dir string, argv, env []string) error
}

// tmuxTerminal is the envStarter a pod's lanes run on.
var _ envStarter = tmuxTerminal{}

func (w laneStartWatch) Start(ctx context.Context, dir string, argv []string) (paneRef, error) {
	var ref paneRef
	var err error
	if es, ok := w.laneTerminal.(envStarter); ok {
		ref, err = es.StartEnv(ctx, dir, argv, w.ln.laneLLMEnv(w.routed))
	} else {
		ref, err = w.laneTerminal.Start(ctx, dir, argv)
	}
	w.ln.startMu.Lock()
	w.ln.startReturned = true
	w.ln.startMu.Unlock()
	return ref, err
}

func (w laneStartWatch) Respawn(ctx context.Context, ref paneRef, dir string, argv []string) error {
	if es, ok := w.laneTerminal.(envStarter); ok {
		return es.RespawnEnv(ctx, ref, dir, argv, w.ln.laneLLMEnv(w.routed))
	}
	return w.laneTerminal.Respawn(ctx, ref, dir, argv)
}

// laneLLMEnv is the extra environment of a chat lane's CLI: its
// ANTHROPIC_CUSTOM_HEADERS (laneLLMHeaders), so every request it sends to its
// model base URL names its session and carries its lane secret — muster's
// LLM proxy then charges no item to it. None for any other lane, and none
// unless the pod is on muster's LLM route (routed): elsewhere the base URL is
// the provider's, which must never see the secret.
//
// 🔴 IN THE ENVIRONMENT, NEVER IN argv: the supervisor logs argv on every
// start and restart, and ccd's log leaves the pod.
func (ln *lane) laneLLMEnv(routed bool) []string {
	// Read as argvFn reads the lane's mode: fixed for the lane's life, set
	// before its CLI is first started.
	chat, secret := ln.mcpSession, ln.mcpSecret
	if !routed || !chat || secret == "" {
		return nil
	}
	return []string{envAnthropicCustomHeaders + "=" + laneLLMHeaders(os.Getenv(envAnthropicCustomHeaders), ln.key, secret)}
}

// run supervises the lane's CLI until it is stopped, crash-loops or loses its
// terminal; then the lane is dropped (its next turn starts it again).
func (ln *lane) run(ctx context.Context, l *lanes) {
	defer close(ln.done)
	err := ln.sup.run(ctx)
	if ctx.Err() != nil {
		ln.killLateSession(l)
		return
	}
	st := ln.sup.state()
	log.Printf("ccd: session %s (%s) ended: %s %s (err=%v); its next turn starts it again", ln.id, ln.key, st.CLI, st.Detail, err)
	// 🔴 OWNERSHIP FIRST, THEN THE KILL. The session is killed BY NAME, and
	// a lane started again for this key (after this one was taken out of
	// the set) has the SAME name: killing it unconditionally here killed the
	// replacement's CLI. A lane no longer in the set was removed by whoever
	// took it out (an eviction stops it itself).
	l.mu.Lock()
	owned := l.set[ln.id] == ln
	if owned {
		delete(l.set, ln.id)
	}
	l.mu.Unlock()
	if !owned {
		return
	}
	ln.clearBlocked()
	ln.removeMCPConfig()
	kctx, kcancel := context.WithTimeout(context.Background(), 5*time.Second)
	_ = ln.term.KillSession(kctx)
	kcancel()
}

// killLateSession runs once a stopped lane's supervisor has returned. When the
// stop came while the CLI's `tmux new-session` was still running (a release
// after waitStarted gave up on a slow start, or after the caller went away),
// stop's kill-session found no session yet — and new-session may then have
// created one: a cc-<id> CLI nothing would ever kill (a check's key is never
// used again). So it is killed now, by name, under l.mu, and only while NO lane
// holds that name: a replacement started for the key in between owns it (and
// if the late session is still there, the replacement's own new-session fails
// on the duplicate name, and its cleanup, lane.run, kills that session by name).
//
// A stop after new-session returned killed the session itself; nothing is done
// again then.
func (ln *lane) killLateSession(l *lanes) {
	ln.startMu.Lock()
	late := ln.stoppedMidStart
	ln.startMu.Unlock()
	if !late {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.set[ln.id] != nil {
		return
	}
	log.Printf("ccd: session %s (%s) was stopped while its CLI was starting: killing its tmux session by name in case the start created it", ln.id, ln.key)
	kctx, kcancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer kcancel()
	_ = ln.term.KillSession(kctx)
}

// clearBlocked withdraws the lane's "awaiting approval" from the agent's badge:
// a stopped lane's prompt is gone with its CLI.
func (ln *lane) clearBlocked() {
	if ln.srv.blocked != nil {
		ln.srv.blocked.setFrom(ln.id, false)
		ln.srv.blocked.setFrom(screenSource(ln.id), false)
	}
}

// mcpConfigBroken reports whether the lane's CLI last started with no MCP
// server because its config could not be written.
func (ln *lane) mcpConfigBroken() bool {
	ln.startMu.Lock()
	defer ln.startMu.Unlock()
	return ln.mcpBroken
}

// removeMCPConfig deletes the lane's MCP config (it holds the agent's token
// and the lane's secret): nothing keeps a stopped lane's.
func (ln *lane) removeMCPConfig() {
	ln.startMu.Lock()
	path := ln.mcpPath
	ln.mcpPath = ""
	ln.startMu.Unlock()
	if path != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			log.Printf("ccd: lane %s: remove its MCP config: %v", ln.id, err)
		}
	}
}

// stop ends the lane's CLI and its tmux session.
func (ln *lane) stop() {
	ln.startMu.Lock()
	if !ln.startReturned {
		ln.stoppedMidStart = true
	}
	ln.startMu.Unlock()
	defer ln.removeMCPConfig()
	if ln.cancel != nil {
		ln.cancel()
	}
	ln.clearBlocked()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = ln.term.KillSession(ctx)
}

// touch marks the lane used now.
func (l *lanes) touch(ln *lane) {
	l.mu.Lock()
	ln.lastUsed = l.now()
	l.mu.Unlock()
}

// waitStarted waits until the lane's CLI is ready for a turn, its supervisor
// gave up, or d passes. Ready is BOTH halves:
//   - the CLI has sent SessionStart (it is at its prompt) since the last exit
//     the supervisor recorded (cliExited), and
//   - the supervisor has recorded the start (its pane is the input pane).
//
// 🔴 EITHER CAN COME FIRST. tmux new-session runs the CLI before it prints the
// pane id that Start returns, so the CLI's SessionStart can land while the
// supervisor is still `starting` (startedRef) — and a turn then has no pane to
// paste into: runTurn answers 503 not_ready. Waiting on SessionStart alone made
// a lane's first turn fail whenever new-session was slow to return.
func (ln *lane) waitStarted(ctx context.Context, d time.Duration) *failure {
	deadline := time.NewTimer(d)
	defer deadline.Stop()
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		hooked := ln.srv.started()
		_, running := ln.sup.inputPane()
		if hooked && running {
			return nil
		}
		select {
		case <-ln.done:
			st := ln.sup.state()
			return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady,
				Message: fmt.Sprintf("the session's Claude Code CLI did not stay up (%s: %s)", st.CLI, st.Detail)}
		case <-deadline.C:
			why := "no SessionStart"
			if hooked {
				why = "SessionStart seen, but the supervisor has not recorded the CLI as running: " + ln.sup.state().CLI
			}
			return &failure{Status: http.StatusServiceUnavailable, Type: failNotReady,
				Message: fmt.Sprintf("the session's Claude Code CLI did not reach its prompt within %s (%s)", d, why)}
		case <-ctx.Done():
			return &failure{Status: http.StatusGatewayTimeout, Type: failTurnTimeout, Message: "caller went away while the session's CLI started"}
		case <-tick.C:
		}
	}
}

// laneHealth is one lane on /healthz.
type laneHealth struct {
	ID      string `json:"id"`
	Model   string `json:"model,omitempty"`
	CLI     string `json:"cli"`
	Session string `json:"session"`
	Busy    bool   `json:"busy"`
	// Ephemeral: a throwaway check lane (headerCCEphemeral), stopped when its
	// turn is over — seen here only while that turn runs.
	Ephemeral bool `json:"ephemeral,omitempty"`
	// Toolless: the lane's CLI was started with no tools (headerCCToolless).
	Toolless bool `json:"toolless,omitempty"`
	// AwaitingApproval: the lane's CLI is at a permission prompt (since
	// AwaitingSince); Stuck: for longer than stuckAfter, so a new session at
	// the cap may stop it (pickEvictLocked).
	AwaitingApproval bool   `json:"awaiting_approval,omitempty"`
	AwaitingSince    string `json:"awaiting_since,omitempty"`
	Stuck            bool   `json:"stuck,omitempty"`
}

func (l *lanes) health() []laneHealth {
	l.mu.Lock()
	list := make([]*lane, 0, len(l.set))
	for _, ln := range l.set {
		list = append(list, ln)
	}
	l.mu.Unlock()
	out := make([]laneHealth, 0, len(list))
	for _, ln := range list {
		started, ended, busy := ln.srv.snapshot()
		h := laneHealth{ID: ln.id, Model: ln.model, CLI: ln.sup.state().CLI,
			Session: ln.srv.sessionState(started, ended), Busy: busy, Ephemeral: ln.ephemeral, Toolless: ln.toolless}
		if since, waiting := ln.srv.awaitingSince(); waiting {
			h.AwaitingApproval, h.AwaitingSince = true, since.UTC().Format(time.RFC3339)
			h.Stuck = l.now().Sub(since) >= l.stuckAfterOr()
		}
		out = append(out, h)
	}
	return out
}

// laneMCPDir is where a chat lane's MCP config is written, under ccd's
// config dir.
const laneMCPDir = "ccd-lanes"

// writeLaneMCPConfig writes the MCP config a chat lane id (session key) starts
// with — `{"mcpServers": …}`: every user-scope server in <configDir>/.claude.json,
// muster's (mcpServerName) with headerCCSession: key added to its headers —
// and answers its path. The file holds the agent's muster token, as
// .claude.json does, and is written 0600. Muster's entry is store's, put back in
// .claude.json when it is not (registeredState), also when there is no such file; with no
// store and no entry it is an error (the lane would have no muster tools, and nothing to
// name its session to).
// envAnthropicCustomHeaders is the Claude Code CLI's variable of extra
// request headers: newline-separated `Name: Value` lines.
const envAnthropicCustomHeaders = "ANTHROPIC_CUSTOM_HEADERS"

// laneLLMHeaders is a chat lane CLI's ANTHROPIC_CUSTOM_HEADERS: base (the
// pod's own, kept) plus the lane's session key and secret, by the names its
// MCP config sends them under (headerCCSession, headerCCLaneSecret).
func laneLLMHeaders(base, key, secret string) string {
	lines := []string{headerCCSession + ": " + key, headerCCLaneSecret + ": " + secret}
	if b := strings.TrimSpace(base); b != "" {
		lines = append([]string{b}, lines...)
	}
	return strings.Join(lines, "\n")
}

func writeLaneMCPConfig(configDir string, store musterStore, id, key, secret string) (string, error) {
	st, err := registeredState(configDir, store)
	if err != nil {
		return "", err
	}
	servers, _ := st["mcpServers"].(map[string]any)
	m, ok := servers[mcpServerName].(map[string]any)
	if !ok {
		return "", fmt.Errorf("no %q server in .claude.json's mcpServers", mcpServerName)
	}
	out := map[string]any{}
	for name, v := range servers {
		out[name] = v
	}
	entry := map[string]any{}
	for k, v := range m {
		entry[k] = v
	}
	headers := map[string]any{}
	if h, ok := m["headers"].(map[string]any); ok {
		for k, v := range h {
			headers[k] = v
		}
	}
	headers[headerCCSession] = key
	headers[headerCCLaneSecret] = secret
	entry["headers"] = headers
	out[mcpServerName] = entry
	b, err := json.Marshal(map[string]any{"mcpServers": out})
	if err != nil {
		return "", err
	}
	dir := filepath.Join(configDir, laneMCPDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".mcp.json")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return "", err
	}
	return path, nil
}
