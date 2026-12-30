package api

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ui"
)

// THE CHIEF'S SESSIONS ON MORE THAN ONE RUNTIME (migration 0030,
// internal/agents/session_runtime.go).
//
// A chief chat session is started on a runtime and a model, fixed for its life;
// muster routes each of its turns by them (sessionRoute). One session per agent
// is the DEFAULT: plugin deliveries and `chief ask` go to it (primarySession).
//
// 🔴 EVERY SESSION THAT EXISTED BEFORE 0030 IS LEGACY AND ROUTES EXACTLY AS IT
// DID. Its turns carry no route header, so a claude-code chief's ccd puts them
// in the one CLI it has always run — which is what keeps the live chief's
// conversation where it is through the upgrade.

// sessionRuntimeStore is the store's 0030 half, when it has one.
func (s *Server) sessionRuntimeStore() (agents.SessionRuntimeStore, bool) {
	st, ok := s.ext.Agents.(agents.SessionRuntimeStore)
	return st, ok
}

// primarySession is THE session a's deliveries go to — the chief's PRIMARY
// chat (chief_chats.go): its default, elected on first use. A store without
// the 0030 half keeps the pre-0030 answer, the latest session.
//
// 🔴 ONE RULE, ONE PLACE. Every muster-made write to the chief's chat — plugin
// mail (the Deliverer's Primary hook), an attention answer with no asking chat,
// a session's question, a route's note, answer and hand-back, an outcome note,
// `muster chief ask`, a task mention, a refused draft, a closed PR — picks its
// session here and nowhere else, so none can land in a SIDE chat, and a fresh
// primary (agents.ChatStore.FreshPrimary) moves all of them at once.
// TestEveryChiefSessionPickerIsLedgered pins the set of pickers.
func (s *Server) primarySession(ctx context.Context, a agents.Agent) (agents.ChatSession, error) {
	if st, ok := s.sessionRuntimeStore(); ok {
		return st.DefaultSession(ctx, a.ID, a.Name)
	}
	return s.ext.Agents.LatestOrCreateSession(ctx, a.ID, a.Name)
}

// deliverySession is the session a message muster delivers to agent a goes
// to: the chief's PRIMARY chat (primarySession), any other agent's latest
// session, as before. For a caller that can be handed either (the machine
// message door, a task mention).
func (s *Server) deliverySession(ctx context.Context, a agents.Agent) (agents.ChatSession, error) {
	if s.isChiefAgent(ctx, a) {
		return s.primarySession(ctx, a)
	}
	return s.ext.Agents.LatestOrCreateSession(ctx, a.ID, a.Name)
}

// sessionRoute returns ctx carrying the route of a's session sessionKey
// (agents.TurnRoute), for the transport to put on every request of the turn.
//
//	legacy       no route: the agent's own runtime, and for a claude-code agent
//	             ccd's original CLI.
//	claude-code  X-Muster-CC-Session (the key) and X-Muster-CC-Model: ccd runs
//	             the session in a CLI of its own, started with --model.
//
// 🔴 A SESSION THAT CANNOT BE READ IS ROUTED AS LEGACY, AND THAT IS THE ONE
// DIRECTION THAT CANNOT MISROUTE A SESSION THAT EXISTED BEFORE 0030. The cost is
// on an explicit session whose row read failed: its turn lands in the default
// CLI, and is logged.
func (s *Server) sessionRoute(ctx context.Context, a agents.Agent, sessionKey string) context.Context {
	st, ok := s.sessionRuntimeStore()
	if !ok || sessionKey == "" {
		return ctx
	}
	sess, err := st.SessionByKey(ctx, a.ID, sessionKey)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			s.logger.Printf("agents: %s: read session %q to route its turn: %v (routing it as a legacy session)", a.Name, sessionKey, err)
		}
		return ctx
	}
	return withSessionRoute(ctx, a, sess)
}

// withSessionRoute is sessionRoute for a caller holding the session row.
func withSessionRoute(ctx context.Context, a agents.Agent, sess agents.ChatSession) context.Context {
	return withRoute(ctx, a, sess, false)
}

// withRoute builds a session's route: the one place it is built. check marks
// the route a CHECK's (only a chief's stall check asks, nudgeRoute) and adds
// two headers to a claude-code route, always together:
//
//   - agents.HeaderCCEphemeral: ccd stops the session's CLI once its turn is
//     over and never stops another session's CLI to make room for it;
//   - agents.HeaderCCToolless: ccd starts the session's CLI with NO tools — no
//     built-in tool, no MCP server — so a check prompt quoting other sessions'
//     transcripts cannot steer the chief into calling one; its only effect is
//     its text reply, which muster parses and validates.
//
// 🔴 ONE PARAMETER FOR BOTH, so a check route cannot be built throwaway but
// with tools. ccd reads them as two headers because they are two properties
// of a lane (its lifetime, its capability), not because muster ever wants one
// without the other.
func withRoute(ctx context.Context, a agents.Agent, sess agents.ChatSession, check bool) context.Context {
	h := http.Header{}
	switch sess.Runtime {
	case agents.SessionRuntimeClaudeCode:
		h.Set(agents.HeaderCCSession, sess.SessionKey)
		if sess.Model != "" {
			h.Set(agents.HeaderCCModel, sess.Model)
		}
		if check {
			h.Set(agents.HeaderCCEphemeral, "1")
			h.Set(agents.HeaderCCToolless, "1")
		} else if sess.IsDefault {
			// 🔴 THE PRIMARY'S LANE IS PINNED (PR #609 round 1 F1): after a fresh
			// primary a claude-code chief's primary is a ccd lane like a side
			// chat's, and an unpinned lane can be evicted or refused at the cap —
			// every delivery would then queue behind the owner's side chats.
			h.Set(agents.HeaderCCPinned, "1")
		}
	case agents.SessionRuntimeOpencode:
		// An opencode session: its own headers and its own ccd path
		// (agents.OpencodeResponsesPath), so a ccd that predates opencode
		// lanes answers 404 and runs nothing. Never a check's (a stall check
		// is always a claude-code route, nudgeRoute).
		h.Set(agents.HeaderOCSession, sess.SessionKey)
		h.Set(agents.HeaderOCModel, sess.Model)
		if sess.IsDefault && !check {
			// 🔴 THE PRIMARY'S LANE IS PINNED, as a Claude Code primary's is:
			// a primary on OpenRouter (the owner's choice,
			// chief_primary_model.go) must not be the lane stopped for a side
			// chat, nor refused at the cap. It also opens the lane with the
			// primary's instructions, not a side session's.
			h.Set(agents.HeaderOCPinned, "1")
		}
	case agents.SessionRuntimeCodex:
		// A Codex session: likewise (agents.CodexResponsesPath). It is never the
		// primary (handleAgentSessionDefault), so it is never pinned.
		h.Set(agents.HeaderCodexSession, sess.SessionKey)
		h.Set(agents.HeaderCodexModel, sess.Model)
	default:
		return ctx
	}
	return agents.WithTurnRoute(ctx, agents.TurnRoute{Runtime: sess.Runtime, Header: h})
}

// sessionRuntimesFor is the explicit runtimes a NEW session of a may be started
// on: the deployment's (MUSTER_CHIEF_SESSION_RUNTIMES), for the chief only, and
// claude-code only for a claude-code chief (ccd is what runs it). opencode
// needs a claude-code chief too (ccd runs it as well), AND the spend door it
// reaches its model through (opencodeOffered). Codex, run by the same ccd, has a
// switch of its own that needs nothing in the list (codexOffered). Empty: no
// picker.
func (s *Server) sessionRuntimesFor(ctx context.Context, a agents.Agent) []string {
	if len(s.ext.SessionRuntimes) == 0 && s.codex == nil {
		return nil
	}
	if _, ok := s.sessionRuntimeStore(); !ok || !s.isChiefAgent(ctx, a) {
		return nil
	}
	var out []string
	for _, rt := range agents.SessionRuntimes {
		if rt == agents.SessionRuntimeCodex {
			if !s.codexOffered(a) {
				continue
			}
		} else if !slices.Contains(s.ext.SessionRuntimes, rt) {
			continue
		}
		if agents.ResolveKind(a.Kind) != agents.KindClaudeCode {
			continue
		}
		if rt == agents.SessionRuntimeOpencode && !s.opencodeOffered(a) {
			continue
		}
		out = append(out, rt)
	}
	return out
}

// opencodeOffered reports whether chief a may start an opencode session: the
// spend door is on (EnableChiefSessionsLLM; MUSTER_CHIEF_SESSIONS_OPENROUTER=1
// with its key) and a is the admin's, the one owner the door serves
// (ChiefLLMOwner). 🔴 THE SAME PREDICATES AS THE DOOR (serveChiefSessionLLM),
// so the picker never offers a session whose every model call the door would
// refuse. The boot banner names which one is missing (internal/cmd/server).
func (s *Server) opencodeOffered(a agents.Agent) bool {
	return s.chiefSessions != nil && ChiefLLMOwner(agentOwnerID(a))
}

// createRuntimeSession opens a's new session on (runtime, model) after checking
// the pair is one a may have. The error is the operator-facing reason.
func (s *Server) createRuntimeSession(ctx context.Context, a agents.Agent, runtime, model string) (agents.ChatSession, error) {
	model, err := s.runtimeSessionModel(ctx, a, runtime, model)
	if err != nil {
		return agents.ChatSession{}, err
	}
	st, _ := s.sessionRuntimeStore()
	return st.CreateSessionOn(ctx, a.ID, a.Name, runtime, model)
}

// runtimeSessionModel is THE check of an explicit (runtime, model) pair a new
// session of a is asked to carry: the runtime is offered for a
// (sessionRuntimesFor) and the model is one it takes
// (agents.ValidateSessionRuntime). It returns the model as it will be stored;
// the error is the operator-facing reason.
//
// 🔴 ONE PREDICATE FOR EVERY DOOR THAT TAKES A MODEL: New session and Continue
// (createRuntimeSession) and the side chat route's "+" menu (sideChatModel), so
// no door can start a session on a model another would refuse.
func (s *Server) runtimeSessionModel(ctx context.Context, a agents.Agent, runtime, model string) (string, error) {
	if !slices.Contains(s.sessionRuntimesFor(ctx, a), runtime) {
		return "", errRuntimeNotOffered
	}
	if runtime == agents.SessionRuntimeOpencode {
		// 🔴 THE CATALOGUE CHECK (ResolveChiefSessionModel): a stored model is
		// spent on, so it must be an exact OpenRouter catalogue id (or a case
		// or name variant of exactly one), never a guess; then the shape check
		// below, the store's.
		m := s.ResolveChiefSessionModel(ctx, model)
		if m.Refusal != "" {
			msg := m.Refusal
			if len(m.Suggestions) > 0 {
				msg += " (closest: " + strings.Join(m.Suggestions, ", ") + ")"
			}
			return "", errors.New(msg)
		}
		model = m.Model
	}
	return agents.ValidateSessionRuntime(runtime, model)
}

var errMakePrimaryCodex = errors.New("a Codex chat cannot be the primary chat: every message to your chief would then be billed by use")

var errRuntimeNotOffered = errors.New("that runtime is not offered for this agent's sessions " +
	"(only the chief's, and only those MUSTER_CHIEF_SESSION_RUNTIMES names)")

// handleAgentSessionDefault handles POST /agents/{id}/sessions/{sid}/default:
// make session sid agent id's default, then answer like the session-create
// door (the chief panel body when it came from the panel, else a redirect).
func (s *Server) handleAgentSessionDefault(w http.ResponseWriter, r *http.Request) {
	id, err1 := strconv.ParseInt(r.PathValue("id"), 10, 64)
	sid, err2 := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err1 != nil || err2 != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	a, err := s.ext.Agents.Get(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			http.NotFound(w, r)
			return
		}
		s.logger.Printf("agents: default session lookup %d: %v", id, err)
		http.Error(w, "could not load agent", http.StatusInternalServerError)
		return
	}
	st, ok := s.sessionRuntimeStore()
	if !ok {
		http.Error(w, "this deployment's store has no default session", http.StatusNotImplemented)
		return
	}
	// The session must be this agent's: read through the caller's scope first, so
	// another owner's session id is a 404 and not a moved default.
	sess, err := s.ext.Agents.GetSession(ctx, sid)
	if err != nil || sess.AgentID != a.ID {
		http.NotFound(w, r)
		return
	}
	// 🔴 AN OFFICER CHAT LANE IS NEVER A PRIMARY (agents.ClassifySessionKey: a
	// person's chat with an officer or an HQ chat's, original or moved): every
	// delivery to the agent would land in it. Refused, nothing moved.
	if agents.ClassifySessionKey(sess.SessionKey).Lane {
		http.Error(w, errMakePrimaryLane.Error(), http.StatusBadRequest)
		return
	}
	// 🔴 THE CHIEF'S PRIMARY MODEL HAS ONE WRITER, the owner's Primary model
	// pick (chief_primary_model.go): an OpenRouter chat is refused here, with
	// nothing moved, pointing at that pick. Any other chat made the primary
	// clears the choice once it has moved (clearPrimaryModel), so the rollover
	// never takes the primary back to a model the owner moved off.
	chief := s.isChiefAgent(ctx, a)
	if chief && sess.Runtime == agents.SessionRuntimeOpencode {
		http.Error(w, errMakePrimaryOpenRouter.Error(), http.StatusBadRequest)
		return
	}
	// The primary takes every delivery, whoever sent it, and a Codex chat is billed
	// by use: not offered (docs/codex-containers.md, "Left out").
	if sess.Runtime == agents.SessionRuntimeCodex {
		http.Error(w, errMakePrimaryCodex.Error(), http.StatusBadRequest)
		return
	}
	if err := st.SetDefaultSession(ctx, a.ID, sess.ID); err != nil {
		s.logger.Printf("agents: set default session %d for %d: %v", sess.ID, a.ID, err)
		http.Error(w, "could not set the default session", http.StatusInternalServerError)
		return
	}
	if chief {
		s.clearPrimaryModel(ctx, a)
	}
	// Made primary from a row of ANOTHER chat than the open one: stay on the
	// open one (stayOnCurrent, chief_chats.go).
	sess = s.stayOnCurrent(ctx, r, a, sess.ID, sess)
	if chatSurfaceFromRequest(r) == ui.ChatSurfaceChiefPanel {
		s.writeChiefPanelBodyFor(ctx, w, a, strconv.FormatInt(sess.ID, 10))
		return
	}
	w.Header().Set("HX-Redirect", ui.AgentSessionHref(a.Name, sess.ID))
	w.WriteHeader(http.StatusOK)
}

// sessionViews renders a's sessions for a switcher: active marks the open one,
// and on the CHIEF each session carries its runtime and model, the default mark
// and the "make default" route — the one place a SessionView gets them, for the
// panel's first paint and both of its search answers.
func (s *Server) sessionViews(ctx context.Context, a agents.Agent, sessions []agents.ChatSession, activeID int64) []ui.SessionView {
	_, defaults := s.sessionRuntimeStore()
	chief := defaults && s.isChiefAgent(ctx, a)
	views := make([]ui.SessionView, 0, len(sessions))
	for _, sess := range sessions {
		v := ui.SessionView{ID: sess.ID, Title: sess.Title, Active: sess.ID == activeID, LastActive: sess.UpdatedAt,
			Archived: chief && sess.ArchivedAt != nil}
		if chief {
			v.Runtime, v.Model, v.IsDefault = sess.Runtime, sess.Model, sess.IsDefault
			if sess.Runtime != "" {
				v.RuntimeLabel = agents.SessionRuntimeLabel(sess.Runtime)
			}
			v.DefaultPath = "/agents/" + strconv.FormatInt(a.ID, 10) + "/sessions/" + strconv.FormatInt(sess.ID, 10) + "/default"
		}
		views = append(views, v)
	}
	return views
}

// pickerRuntimes is sessionRuntimesFor as the picker draws it.
func (s *Server) pickerRuntimes(ctx context.Context, a agents.Agent) []ui.SessionRuntimeView {
	var out []ui.SessionRuntimeView
	for _, rt := range s.sessionRuntimesFor(ctx, a) {
		out = append(out, ui.SessionRuntimeView{Runtime: rt, Label: agents.SessionRuntimeLabel(rt)})
	}
	return out
}

// errMakePrimaryLane refuses making an officer chat lane an agent's primary.
var errMakePrimaryLane = errors.New("this chat is a conversation with an officer, so it cannot be the primary: messages to this agent would land in it")
