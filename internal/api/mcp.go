package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/agentspec"
	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/mirror"
)

// muster's MCP server: the connector store's tools for agents, over MCP's
// streamable-HTTP transport (one JSON-RPC message per POST, one JSON response).
//
// It is served at POST /mcp behind requireConnectorAgent — the same door as the
// proxy — so a tool call acts as the CALLING AGENT and the shared hook token is
// refused exactly as it is there. It speaks the subset of MCP a tool server
// needs: initialize, notifications/initialized, ping, tools/list, tools/call.
// There is no server-initiated stream (GET /mcp answers 405, which the
// transport defines as "this server offers none") and no session id: every
// call carries the agent's own token, so there is nothing to resume.
//
// 🔴 THIS FILE IS A TRANSPORT, NOT A TOOL SET. It declares no tool and executes
// none: tools/list is the agent tool registry's MCP subset ([Server.MCPToolDefsFor],
// filtered to what the calling agent may see)
// and tools/call runs the registry's one dispatcher (dispatchAgentTool). Which
// tools are on /mcp is a per-tool flag in agentTools (agent.go), whose comment
// says which tools carry it and why. The one tool it adds itself is muster_help,
// with a refusal's current_definition (mcp_help.go): those are about the
// served definitions, so they live with the transport.

// The protocol revisions this server answers are mirror.MCPProtocolVersions,
// shared with a host's local MCP endpoint, which answers `initialize` itself
// for a caller outside its tmux server.

type mcpRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

// mcpInstructions is the initialize result's instructions. The proxy recipe in
// it is ProxyRecipe's — the same sentence a connector's usage line carries — so
// the two cannot teach different URL shapes.
//
// The git sentence is true because ccd keeps git's routing in step with the
// grants by itself (cmd/ccd/connect.go, syncGitRouting): the MCP server is
// served only to claude-code agents, and ccd runs in every one of them.
func mcpInstructions() string {
	return "muster's connector store. To reach an external platform (e.g. GitHub), call connector_request " +
		"for it, wait for the operator's approval with connector_status, then call it through muster's proxy: " +
		ProxyRecipe("<connector>", "<host>") + " You never see the credential. " + mcpGitNote
}

// mcpChiefInstructions is mcpInstructions for the chief, which is not offered
// connector_request / connector_status (agentTool's notChief): its connectors
// are the ones its owner granted it.
func mcpChiefInstructions() string {
	return "muster's connector store. connectors_list shows the platform connectors your owner has granted you; " +
		"call one through muster's proxy: " + ProxyRecipe("<connector>", "<host>") + " You never see the credential. " + mcpGitNote
}

// mcpComposeChiefInstructions is the initialize instructions for the chief on
// the Docker Compose install (composeChiefRefuses).
const mcpComposeChiefInstructions = "muster's tools for the chief on this install (Docker Compose): the tools this server " +
	"lists are exactly the ones you can run. " + agentspec.ComposeChiefUnavailable

// mcpInstructionsFor is the initialize instructions this server gives agent a:
// the connector store's (the chief's own when a is the chief), and the
// attention queue's paragraph when its tools are offered (attention_tools.go's
// attentionInstructionFor: an officer instance's differs).
func (s *Server) mcpInstructionsFor(ctx context.Context, a agents.Agent) string {
	// The Compose chief: none of the connector store's or the attention
	// queue's tools is among the ones it can run, so neither paragraph is true
	// for it; it is told what this install lacks (agentspec.ComposeChiefUnavailable).
	if s.isComposeChief(ctx, a) {
		return mcpComposeChiefInstructions
	}
	in := mcpInstructions()
	if s.isChiefAgent(ctx, a) {
		in = mcpChiefInstructions()
	} else {
		// 🔴 TWO NOTES, TWO AUDIENCES, APPENDED INDEPENDENTLY — never two cases
		// of one switch: a task agent with a repository and public egress
		// needs BOTH, and a switch would give it only the first that matched.
		if s.publicEgress(a) {
			in += " " + mcpToolchainNote
			// Leave the database tests to CI by PUSHING only when the agent
			// publishes to GitHub (readOnlyCloseOut never tells one to push).
			if s.publishesToGitHub(a) {
				in += " " + mcpCINote
			} else {
				in += " " + mcpNoCINote
			}
		}
		if s.publishesToGitHub(a) {
			in += " " + mcpPushNote
		}
	}
	if s.attentionToolsOn() {
		return in + " " + s.attentionInstructionFor(a)
	}
	return in
}

// mcpPushNote tells an agent that publishes to GitHub (publishesToGitHub,
// the same predicate that files its request at dispatch) how to publish its
// work: push,
// then a DRAFT pull request through the pod's gh shim (cmd/ccd/ghshim.go, its
// one write), and what to do when either is refused — its `github` request,
// filed at dispatch (requestGitHubAtDispatch), is still waiting.
const mcpPushNote = "To publish your work: commit on a branch, `git push origin <branch>`, then open a DRAFT pull request " +
	"with `gh pr create --draft --title <title> --body-file <file>` (the `gh` here is muster's: reads, and this one write " +
	"on your own repository). Both need your `github` grant, which muster requested when you were dispatched. If " +
	"`git push` or `gh pr create` is refused, call connector_status{name: \"github\"}: while it is pending, ask your " +
	"owner to approve your github request in muster, wait with connector_status{name: \"github\", wait_seconds: 50}, " +
	"then retry; if it shows no request and no grant at all, file one with connector_request{name: \"github\", " +
	"reason: \"push <branch> and open a draft pull request\"} and wait the same way — do not report the refusal as a " +
	"blocker before that."

// mcpToolchainNote tells a claude-code agent whose pod has PUBLIC EGRESS
// (publicEgress; never the chief, whose own prose is separate) where its build
// and test tools come from. 🔴 IT IS TRUE BECAUSE OF THE IMAGE AND THE
// EGRESS: the claude-code-agent image carries Nix, single-user, for uid 1000,
// and no Go, make, python3 or compiler of its own
// (images/claude-code-agent/Dockerfile, smoke step 14), and Nix fetches from a
// public binary cache over 443 — which an egress-locked pod cannot reach, so
// it is not told to. An agent told nothing reports "no Go" as a blocker; one
// told this fetches the toolchain. And a test that needs a database or another
// service the pod cannot start (no root, no Docker) is CI's to run.
const mcpToolchainNote = "Build and test tools are not preinstalled: get them from Nix. In a repository with a flake.nix, " +
	"run `nix develop` (or `nix develop -c <command>`) for its own dev shell; otherwise " +
	"`nix shell nixpkgs#<package> … -c <command>` (e.g. nixpkgs#go nixpkgs#gnumake nixpkgs#python3). " +
	"Packages download from the public binary cache on first use."

// mcpCINote follows mcpToolchainNote for an agent with a repository on a
// deployment whose GitHub access is not read-only: the tests this pod cannot
// run are CI's, reached by pushing.
const mcpCINote = "Tests that need a database or another service this pod cannot run (it has no root and no Docker) " +
	"run in the repository's CI: push your branch and read CI's result rather than reporting the missing service as a blocker."

// mcpNoCINote follows mcpToolchainNote for every other agent (no repository,
// or MUSTER_GITHUB_APP_ACCESS=read, whose close-out never pushes).
const mcpNoCINote = "Tests that need a database or another service this pod cannot run (it has no root and no Docker) " +
	"cannot run here: name them in your report as not run, rather than as a blocker."

// publicEgress reports whether claude-code agent a's pod reaches public hosts
// (DNS and TCP 443): NOT an officer instance (egress-locked: agentspec
// ClaudeCodeSession.EgressLocked) and NOT a worker of an egress-locked or
// deploy-key pool (Extensions.PoolEgressLocked).
func (s *Server) publicEgress(a agents.Agent) bool {
	if _, _, officer := s.officerOf(a); officer {
		return false
	}
	return s.ext.PoolEgressLocked == nil || !s.ext.PoolEgressLocked(a)
}

// mcpGitNote tells a claude-code agent how git follows a grant.
const mcpGitNote = "For git, plain `git clone/fetch/push https://<host>/...` goes through the proxy on its own: " +
	"once a connector is approved, git is routed through muster for its hosts within " +
	"about 15 seconds (run `ccd connect-git <connector>` to apply it at once), and the routing is removed " +
	"the same way when access is revoked."

// isToolErr reports whether a dispatched tool's text is toolErr's encoding —
// the registry's one spelling of a failed tool call — so MCP can flag it isError.
// serveMCP adds current_definition to such a text (withCurrentDefinition), and
// the result must still read as an error, so that key is allowed too.
func isToolErr(text string) bool {
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &m) != nil {
		return false
	}
	if _, ok := m["error"]; !ok {
		return false
	}
	// toolErr's {error}, plus only the keys a structured refusal adds:
	// `refused` (session_routes.go's routeRefusal), `budget`
	// (agent_dispatch's dispatchRefusal), `slots_card` (a live-cap refusal's
	// card: chief_slots_card.go liveCapRefusal) and `candidates`
	// (plugin_message_route's subject refusals), `retryable` (an officer
	// tool's HQ failure HQ says to retry, officerToolResult),
	// `model_suggestions` (the model check's closest ids, dispatchModelRefusal),
	// `current_definition` (serveMCP's, on any of them), `outside_text`
	// (toolErrOutsideText's mark), `own_text` (spawnRefusal's mark) and
	// `held_again` (the new hold of a start whose task changed, holdAgain) —
	// nothing else.
	for k := range m {
		switch k {
		case "error", "refused", "budget", "slots_card", "candidates", "retryable", "model_suggestions", "current_definition",
			toolErrOutsideTextKey, toolErrOwnTextKey, heldAgainKey:
		default:
			return false
		}
	}
	return true
}

func (s *Server) writeMCP(w http.ResponseWriter, id json.RawMessage, result any, rpcErr *mcpError) {
	body := map[string]any{"jsonrpc": "2.0", "id": id}
	if rpcErr != nil {
		body["error"] = rpcErr
	} else {
		body["result"] = result
	}
	if len(id) == 0 {
		body["id"] = nil
	}
	s.writeJSON(w, http.StatusOK, body)
}

// handleMCP serves POST /mcp: the calling agent's tools.
func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	// 🔴 WHETHER a IS THE CHIEF DECIDES ITS WHOLE TOOL LIST (the chief-only and
	// not-chief axes, and the Compose chief's restriction to its pre-allowed
	// tools). An agent list that cannot be read is answered with an error, never
	// with a list built on a guess: the CLI caches the list it is given for the
	// session, so a guessed one would stand for the whole session.
	if _, _, err := s.agentIsChief(r.Context(), a.ID); err != nil {
		s.logger.Printf("mcp: agent %d: could not decide whether it is the chief: %v", a.ID, err)
		s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error": "muster could not read its agents to decide which tools this agent is offered; retry"})
		return
	}
	disabled, off := s.mcpFeatureHooks(agentDoor)
	compose := s.isComposeChief(r.Context(), a)
	// The session the call says it comes from (agents.HeaderCCSession): only
	// an officer CHAT lane's key means anything here (withChatLaneCall,
	// officer_chat.go) — its ccd starts it with an MCP config that sends it.
	session, secret := r.Header.Get(agents.HeaderCCSession), r.Header.Get(agents.HeaderCCLaneSecret)
	// An opencode lane's calls name its session (agents.HeaderOCSession, in
	// the MCP config ccd generates): what they write is stamped with the
	// session's model (mcpOpencodeSession).
	ocSession := r.Header.Get(agents.HeaderOCSession)
	// A Codex chat's name theirs, whatever the header's value (codex_containers.go).
	_, codex := r.Header[http.CanonicalHeaderKey(agents.HeaderCodexSession)]
	codex = codex || s.codexAgentModel(a) != ""
	codexSession := r.Header.Get(agents.HeaderCodexSession)
	s.serveMCP(w, r, mcpSurface{
		// A chat lane's listing is its lane's (verifyChatLaneCall, as its
		// calls are): officers.OperatorChatOnlyTool's tools are listed only
		// to the officer's owner's chat. A key without its secret lists as
		// the primary.
		tools: func() []agents.ToolDef {
			lctx, refusal := s.verifyChatLaneCall(r.Context(), a, session, secret)
			if refusal != "" {
				lctx = r.Context()
			}
			return s.MCPToolDefsFor(lctx, a)
		},
		call: func(ctx context.Context, name, args string) string {
			// Which of the agent's CLIs it comes from, when its ccd says:
			// present and empty is the original one (laneSession).
			if l := r.Header.Values(agents.HeaderCCLane); len(l) > 0 {
				ctx = withCallLane(ctx, l[0])
			}
			// 🔴 A CALL NAMING A CHAT SESSION IS THAT LANE'S ONLY WITH ITS
			// SECRET (verifyChatLaneCall); without it the call is refused,
			// never run as the lane nor as the primary.
			ctx, refusal := s.verifyChatLaneCall(ctx, a, session, secret)
			if refusal != "" {
				return refusal
			}
			if codex {
				return s.codexToolCall(ctx, a, codexSession, name, args)
			}
			if ocSession != "" {
				sctx, sm, refusal := s.mcpOpencodeSession(ctx, a, ocSession)
				if refusal != "" {
					return refusal
				}
				// Its chat is the one it names, running turn or not.
				sctx = withTurnSession(sctx, ocSession)
				out := s.dispatchAgentTool(sctx, a, name, args)
				s.auditOpencodeToolCall(sctx, a, sm, name, out)
				return out
			}
			return s.dispatchAgentTool(ctx, a, name, args)
		},
		instructions: s.mcpInstructionsFor(r.Context(), a),
		disabled:     disabled,
		offFeatures:  off,
		// The Compose chief is offered exactly its pre-allowed tools, and
		// muster_help is not one of them (composeChiefRefuses).
		noHelp: compose && !agentspec.ComposeChiefAllowed(mcpHelpTool),
		listed: func() { s.mcpStarts.note(a.ID, r.Header.Get(agents.HeaderCCStart), time.Now()) },
	})
}

// mcpSurface is one MCP door's tool set: what tools/list answers, how a
// tools/call runs, and the initialize instructions. POST /mcp (an agent's
// token) and POST /mirror/mcp (a mirrored session, through its host's token)
// are two surfaces over the ONE protocol implementation below.
type mcpSurface struct {
	tools func() []agents.ToolDef
	// call runs one tool. ctx is the request's, carrying the call's image
	// collector (withToolImages): a tool that returns an image adds it there.
	call         func(ctx context.Context, name, args string) string
	instructions string
	// disabled explains a name the door does not list because its feature is
	// off ("disabled: <feature> — set … (docs/…)"), or "" (features.go's
	// mcpDisabledTool). nil: every unlisted name is unknown.
	disabled func(name string) string
	// offFeatures is the features that gate this door's tools and are off (not
	// offered) and misconfigured (offered, degraded), which muster_help lists
	// (features.go's mcpOffFeatures). nil: none listed.
	offFeatures func() (off, degraded []mcpOffFeature)
	// noHelp: the door does not add muster_help (the Compose chief, which
	// could not run it).
	noHelp bool
	// listMeta, when set, is the tools/list result's _meta: the mirror door's
	// marker that the list is a remote caller's (remoteListMetaKey).
	listMeta map[string]any
	// listed, when set, is told once a tools/list has been answered
	// (mcp_ready.go).
	listed func()
}

// explainUnlisted is surface.disabled's answer for name, or "".
func (m mcpSurface) explainUnlisted(name string) string {
	if m.disabled == nil {
		return ""
	}
	return m.disabled(name)
}

// serveMCP speaks MCP's streamable-HTTP transport for one surface.
func (s *Server) serveMCP(w http.ResponseWriter, r *http.Request, surface mcpSurface) {
	// A browser page must not be able to drive an agent's tools (DNS-rebinding
	// defence the transport asks servers to apply). Agent clients send no Origin.
	if r.Header.Get("Origin") != "" {
		s.writeJSON(w, http.StatusForbidden, map[string]any{"error": "cross-origin MCP requests are refused"})
		return
	}
	// The body is read under the LARGEST bound any tool takes (a page's
	// blocks); each tool is held to its own below (mirror.MCPRequestLimit).
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mirror.MaxMCPRequestBytes))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			// 413, as the host proxy answers it, with a JSON-RPC body that
			// names THIS side: a mixed rollout must say which hop refused.
			s.writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"jsonrpc": "2.0", "id": nil,
				"error": &mcpError{Code: -32600, Message: mirror.MCPTooLarge("muster")}})
			return
		}
		// Never mirror.LegacyMCPUnreadMessage: a host proxy reads that exact
		// reply as an OLD muster's too-large answer (#833), so this one names
		// muster and the cause.
		s.writeMCP(w, nil, nil, &mcpError{Code: -32700, Message: "muster could not read this MCP request: " + err.Error()})
		return
	}
	var req mcpRequest
	if err := json.Unmarshal(raw, &req); err != nil || req.JSONRPC != "2.0" || req.Method == "" {
		s.writeMCP(w, nil, nil, &mcpError{Code: -32600, Message: "not a JSON-RPC 2.0 request (batches are not supported)"})
		return
	}
	// Only a page writer's tools/call may use the read bound; every other
	// method keeps the tight one (a tools/call is held to its tool's below).
	if req.Method != "tools/call" && len(raw) > mirror.MCPToolInputBytes {
		s.writeMCP(w, req.ID, nil, &mcpError{Code: -32600, Message: fmt.Sprintf("muster refused this %s request: it is %d KiB, and only a tools/call of %s or %s may be larger than %d KiB",
			req.Method, len(raw)>>10, mirror.MCPPageCreateTool, mirror.MCPPageUpdateTool, mirror.MCPToolInputBytes>>10)})
		return
	}
	// A notification (no id) gets 202 and no body.
	if len(req.ID) == 0 || string(req.ID) == "null" {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := mirror.NegotiateMCPVersion(p.ProtocolVersion)
		s.writeMCP(w, req.ID, map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "muster", "version": s.version()},
			"instructions":    surface.instructions,
		}, nil)
	case "ping":
		s.writeMCP(w, req.ID, map[string]any{}, nil)
	case "tools/list":
		tools := newMCPCatalog(surface.tools(), !surface.noHelp).served
		if tools == nil {
			tools = []map[string]any{}
		}
		result := map[string]any{"tools": tools}
		if surface.listMeta != nil {
			result["_meta"] = surface.listMeta
		}
		s.writeMCP(w, req.ID, result, nil)
		if surface.listed != nil {
			surface.listed()
		}
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			s.writeMCP(w, req.ID, nil, &mcpError{Code: -32602, Message: "invalid tools/call params"})
			return
		}
		// Only a tool this surface LISTS may be called through it: a gateway-only
		// tool's name is as unknown here as a made-up one.
		catalog := newMCPCatalog(surface.tools(), !surface.noHelp)
		def, listed := catalog.lookup(p.Name)
		if !listed {
			// 🔴 HIDDEN, BUT EXPLAINED: a tool left out because its FEATURE is off
			// answers which feature and how to turn it on, as a tool error the
			// model reads — not "unknown tool", which reads as a typo and names
			// nothing to fix. Any other unlisted name is still unknown.
			if why := surface.explainUnlisted(p.Name); why != "" {
				s.writeMCP(w, req.ID, toolResult(toolErr("%s", why)), nil)
				return
			}
			s.writeMCP(w, req.ID, nil, &mcpError{Code: -32602, Message: "unknown tool " + p.Name})
			return
		}
		// 🔴 EACH TOOL ITS OWN BOUND: the body was read under the page
		// writers' (mirror.MCPRequestLimit); any other tool is refused past
		// the tight one, as a tool error the model reads — before it runs.
		if limit := mirror.MCPRequestLimit(req.Method, p.Name); len(raw) > limit {
			s.writeMCPToolResult(w, req.ID, def, nil, func() string {
				return toolErr("this %s call is %d KiB; muster takes at most %d KiB for it (only %s and %s take more, up to %d KiB)",
					p.Name, len(raw)>>10, limit>>10, mirror.MCPPageCreateTool, mirror.MCPPageUpdateTool, mirror.MaxMCPRequestBytes>>10)
			})
			return
		}
		ctx, images := withToolImages(r.Context())
		s.writeMCPToolResult(w, req.ID, def, images, func() string {
			if p.Name == mcpHelpTool {
				return catalog.help(string(p.Arguments), surface)
			}
			return surface.call(ctx, p.Name, string(p.Arguments))
		})
	default:
		s.writeMCP(w, req.ID, nil, &mcpError{Code: -32601, Message: "method not found: " + req.Method})
	}
}

// mcpHeartbeatEvery is how often a tool call still running writes a keep-alive
// byte. A var so a test can shorten it.
var mcpHeartbeatEvery = 15 * time.Second

// toolResult is a dispatched tool's text as an MCP tools/call result.
func toolResult(text string) map[string]any { return toolResultWithImages(text, nil) }

// toolResultWithImages is toolResult with images after the text, each an MCP
// image content block ({type: "image", data: base64, mimeType}) the model
// client shows. A refusal carries none.
func toolResultWithImages(text string, images []connectors.InternalHTTPImage) map[string]any {
	content := []map[string]any{{"type": "text", "text": text}}
	result := map[string]any{}
	if isToolErr(text) {
		result["isError"] = true
	} else {
		for _, img := range images {
			content = append(content, map[string]any{"type": "image", "mimeType": img.MIMEType,
				"data": base64.StdEncoding.EncodeToString(img.Data)})
		}
	}
	result["content"] = content
	return result
}

// toolImages collects the images one MCP tools/call returns beside its text
// (toolResultWithImages). Only an MCP door installs one (serveMCP): a tool
// called with none in its context — the in-process gateway runtime, whose
// tool results are text only — returns its whole answer as text.
type toolImages struct {
	mu   sync.Mutex
	list []connectors.InternalHTTPImage
}

type toolImagesKey struct{}

// withToolImages returns ctx carrying a new image collector, and the collector.
func withToolImages(ctx context.Context) (context.Context, *toolImages) {
	t := &toolImages{}
	return context.WithValue(ctx, toolImagesKey{}, t), t
}

// toolImagesFrom is ctx's image collector, or nil when the caller cannot be
// handed an image.
func toolImagesFrom(ctx context.Context) *toolImages {
	t, _ := ctx.Value(toolImagesKey{}).(*toolImages)
	return t
}

func (t *toolImages) add(imgs ...connectors.InternalHTTPImage) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.list = append(t.list, imgs...)
}

// take returns the collected images; nil-safe.
func (t *toolImages) take() []connectors.InternalHTTPImage {
	if t == nil {
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.list
}

// writeMCPToolResult runs one tool call and writes its JSON-RPC answer.
//
// 🔴 A LONG CALL KEEPS THE CONNECTION ALIVE WITH WHITESPACE. attention_wait
// blocks for up to ten minutes, longer than the idle timeout of any proxy
// between an agent and muster (and connector_status for fifty seconds). So once
// a call has run for mcpHeartbeatEvery, the response's status and
// Content-Type are sent and a newline follows every mcpHeartbeatEvery until the
// answer, which is then written after them. Leading whitespace is legal JSON
// (RFC 8259 §2), so the body still parses as the one JSON-RPC response the
// transport promises; a call that finishes sooner is written exactly as before.
//
// images is the call's image collector (withToolImages): what the tool added
// there is written after its text (toolResultWithImages).
//
// def is the called tool's served definition. Whatever the call answers — the
// tool's own text, or "the tool failed" when it panicked — a refusal carries
// def under current_definition (withCurrentDefinition, mcp_help.go): the caller
// may be holding an older one.
func (s *Server) writeMCPToolResult(w http.ResponseWriter, id json.RawMessage, def map[string]any, images *toolImages, run func() string) {
	done := make(chan string, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				s.logger.Printf("PANIC in MCP tool call: %v", rec)
				done <- withCurrentDefinition(toolErr("the tool failed"), def)
			}
		}()
		done <- withCurrentDefinition(run(), def)
	}()
	t := time.NewTicker(mcpHeartbeatEvery)
	defer t.Stop()
	rc := http.NewResponseController(w)
	started := false
	for {
		select {
		case text := <-done:
			result := toolResultWithImages(text, images.take())
			if !started {
				s.writeMCP(w, id, result, nil)
				return
			}
			if err := json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": result}); err != nil {
				s.logger.Printf("mcp: write a long call's answer: %v", err)
			}
			return
		case <-t.C:
			if !started {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				started = true
			}
			_, _ = w.Write([]byte("\n"))
			_ = rc.Flush()
		}
	}
}
