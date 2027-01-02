package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/codexspend"
	"github.com/ZacxDev/muster/internal/llmproxy"
	"github.com/ZacxDev/muster/internal/metrics"
	"github.com/ZacxDev/muster/internal/openaiprice"
	"github.com/ZacxDev/muster/internal/users"
)

// ---------------------------------------------------------------------------
// CODEX IN A CONTAINER (docs/codex-containers.md): THE SERVER'S SIDE
//
// A chat may run in Codex instead of Claude Code (agents.SessionRuntimeCodex). Its
// container's ccd starts Codex for each turn; the model is reached through
// POST /llm/v1/responses here, on an OpenAI key that only the server holds, billed by use
// and kept to the owner's limits (internal/codexspend).
//
// Or the whole container does: an agent started for a task (agents.RunsCodex), or an
// officer's instance on muster's servers (officers.Officer.CodexModel).
//
// 🔴 ONE RULE FOR WHO IS A CODEX SESSION, codexSession: both doors, the model's and the
// tools', ask it. A container that runs Codex alone is one by muster's own record of it,
// whatever a call says or leaves out. In any other, the call names its chat
// (agents.HeaderCodexSession), which is served only when it is the calling agent's own,
// runs in Codex, and has a model with a price. A Claude Code container's token opens
// neither.
//
// ⚠ IN A CHIEF'S CONTAINER THE HEADER IS THE CONTAINER'S WORD. Its chats share it and its
// token, so a program there that has the token could name none at the tool door and be taken
// for the Claude Code session beside it, which needs no tap. So a Codex chat there runs no
// program: it has muster's tools and nothing else (cmd/ccd/codex.go; ccd codex-check proves
// it on the real binary).
// ---------------------------------------------------------------------------

// LLMResponsesRoute is the model door of a container's Codex.
const LLMResponsesRoute = "POST /llm/v1/responses"

// codexLabel is its name in the proxy's metrics, log lines and audit rows.
const codexLabel = "codex-containers"

// DefaultCodexDailyUSD is MUSTER_CODEX_DAILY_USD's default.
const DefaultCodexDailyUSD = 20.0

// CodexContainers is EnableCodexContainers' input. Everything but the last three is
// required.
type CodexContainers struct {
	Key    string
	Limits codexspend.Limits
	Store  *codexspend.Store
	// TaskAgents: an agent started for a task runs commands without asking
	// (MUSTER_AGENT_CC_BYPASS_TASKS), without which Codex could run none there.
	TaskAgents bool
	// Upstream, HTTP and Now are the tests'.
	Upstream string
	HTTP     *http.Client
	Now      func() time.Time
}

type codexContainers struct {
	px     *llmproxy.Proxy
	key    string
	limits codexspend.Limits
	tasks  bool
	// spent and ledger are the book's (codexspend.Store); the tests replace them.
	spent  func(ctx context.Context, session string, day time.Time) (codexspend.Spent, error)
	ledger func(a agents.Agent, session string) llmproxy.ResponsesLedger
	now    func() time.Time
}

// EnableCodexContainers lets chats run in Codex. Call it after UseExtensions. An error is
// for the caller to refuse to boot on.
func (s *Server) EnableCodexContainers(c CodexContainers) error {
	c.Key = strings.TrimSpace(c.Key)
	switch {
	case s.ext.Connectors == nil || s.ext.Agents == nil:
		return errors.New("codex containers: this server has no connector store or agents store, which a container is known by")
	case c.Key == "":
		return errors.New("codex containers: there is no OpenAI API key")
	case !(c.Limits.DailyUSD > 0) || c.Limits.SessionUSD < 0:
		return errors.New("codex containers: the daily limit must be above 0, and a chat's own 0 (none) or above")
	case c.Store == nil:
		return errors.New("codex containers: there is no database to keep the spending in")
	}
	if c.Upstream == "" {
		c.Upstream = llmproxy.OpenAIUpstream
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	px, err := llmproxy.New(llmproxy.Config{Upstream: c.Upstream, HTTP: c.HTTP, Logger: s.logger, Now: c.Now,
		Audit: s.llmAuditAt(c.Upstream, "/v1"+llmproxy.ResponsesPath)})
	if err != nil {
		return err
	}
	s.codex = &codexContainers{px: px, key: c.Key, limits: c.Limits, tasks: c.TaskAgents, now: c.Now, spent: c.Store.Spent,
		ledger: func(a agents.Agent, session string) llmproxy.ResponsesLedger {
			return codexspend.Ledger{Store: c.Store, Limits: s.codexLimits(a), AgentID: a.ID, Session: session}
		}}
	per := "no limit on one chat"
	if c.Limits.SessionUSD > 0 {
		per = fmt.Sprintf("$%.2f a chat", c.Limits.SessionUSD)
	}
	s.logger.Printf("codex containers: ON, billed by use to MUSTER_CODEX_OPENAI_API_KEY: $%.2f a UTC day, %s", c.Limits.DailyUSD, per)
	return nil
}

// codexOffered reports whether a chat of agent a may run in Codex: it is switched on, and
// a is the admin's, whose money the key is (ChiefLLMOwner).
func (s *Server) codexOffered(a agents.Agent) bool {
	return s.codexRefusal(agentOwnerID(a)) == ""
}

// codexRefusal is why owner's agents may not run Codex in containers, "" when they may.
func (s *Server) codexRefusal(owner int64) string {
	switch {
	case s.codex == nil:
		return "Codex in containers is off on this server"
	case !ChiefLLMOwner(owner):
		return "Codex in containers is for this server's admin's agents only"
	}
	return ""
}

// codexLimits are the limits agent a's requests are held to. An officer goes by the day's
// alone: its conversation is one for its whole life, so a limit on what one may ever spend
// would stop it for good.
func (s *Server) codexLimits(a agents.Agent) codexspend.Limits {
	l := s.codex.limits
	if _, _, officer := s.officerOf(a); officer {
		l.SessionUSD = 0
	}
	return l
}

// codexTaskRefusal is codexRefusal for an agent started for a task.
func (s *Server) codexTaskRefusal(owner int64) string {
	if why := s.codexRefusal(owner); why != "" {
		return why
	}
	if !s.codex.tasks {
		return "Codex could run no command there: this server's agents ask before they run one (MUSTER_AGENT_CC_BYPASS_TASKS), and in a container Codex has nobody to ask"
	}
	return ""
}

// codexAgentModel is the model agent a's container runs Codex on, "" for one that runs
// Claude Code (its chats in Codex included).
func (s *Server) codexAgentModel(a agents.Agent) string {
	if o, _, ok := s.officerOf(a); ok {
		return o.CodexModel()
	}
	if agents.RunsCodex(a.Kind, a.Model) {
		return a.Model
	}
	return ""
}

// codexSession is the Codex chat of agent a that key names and its model, or why there is
// none (a metric's word, and the sentence the container is answered with).
func (s *Server) codexSession(ctx context.Context, a agents.Agent, key string) (sess agents.ChatSession, m openaiprice.Model, reason, why string) {
	st, ok := s.sessionRuntimeStore()
	if why := s.codexRefusal(agentOwnerID(a)); why != "" {
		return sess, m, "not_offered", why
	}
	// 🔴 ONE LIMIT FOR THE WHOLE CONTAINER, on the agent's own id: a name it gives, key,
	// would be a fresh limit for each name it makes up.
	if m, whole := openaiprice.Lookup(s.codexAgentModel(a)); whole {
		return agents.ChatSession{AgentID: a.ID, SessionKey: fmt.Sprintf("agent:%d", a.ID), Runtime: agents.SessionRuntimeCodex, Model: m.ID}, m, "", ""
	}
	switch {
	case key == "" || len(key) > chiefSessionMaxKeyLen || !ok:
		return sess, m, "bad_session", "the request names no Codex chat"
	}
	sess, err := st.SessionByKey(ctx, a.ID, key)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return sess, m, "unknown_session", "the chat it names is not one of this agent's"
	case err != nil:
		s.logger.Printf("codex: agent %d: read chat %q: %v", a.ID, key, err)
		return sess, m, "session_read", "the chat it names could not be read just now; try again shortly"
	case sess.AgentID != a.ID:
		return sess, m, "unknown_session", "the chat it names is not one of this agent's"
	case sess.Runtime != agents.SessionRuntimeCodex:
		return sess, m, "not_codex", "the chat it names does not run in Codex"
	}
	if m, ok = openaiprice.Lookup(sess.Model); !ok {
		return sess, m, "no_price", "muster does not know what the model " + sess.Model + " costs, so it is not run"
	}
	return sess, m, "", ""
}

// serveCodexResponses is LLMResponsesRoute, once requireConnectorAgent knows the agent.
func (s *Server) serveCodexResponses(w http.ResponseWriter, r *http.Request) {
	a, _ := agentFromContext(r.Context())
	sess, m, reason, why := s.codexSession(r.Context(), a, strings.TrimSpace(r.Header.Get(agents.HeaderCodexSession)))
	if reason == "" {
		switch _, chief, err := s.agentIsChief(r.Context(), a.ID); {
		case err != nil:
			reason, why = "agents_read", "muster could not read its agents just now; try again shortly"
		case chief && !s.chiefActing(r.Context(), a):
			reason, why = "chief_off", "your owner turned the chief off"
		}
	}
	if reason != "" {
		metrics.OfficerLLMRefused.WithLabelValues(codexLabel, reason).Inc()
		s.logger.Printf("llm proxy: refused a Codex request of agent %d (%q): %s (nothing sent)", a.ID, a.Name, reason)
		llmproxy.RefuseResponses(w, http.StatusBadRequest, why+"; nothing was sent")
		return
	}
	s.codex.px.ServeResponses(w, r, llmproxy.ResponsesCaller{Label: codexLabel, AgentID: a.ID, AgentName: a.Name,
		Model: m, Key: s.codex.key, Ledger: s.codex.ledger(a, sess.SessionKey)})
}

// codexSpendRefusal is why chat sess may not start a turn now, "" when it may. A spend
// that cannot be read refuses nothing here: the model door decides each request itself.
func (s *Server) codexSpendRefusal(ctx context.Context, sess agents.ChatSession) (codexspend.Spent, string) {
	sp, err := s.codex.spent(ctx, sess.SessionKey, llmproxy.Day(s.codex.now()))
	if err != nil {
		s.logger.Printf("codex: chat %d's spending before its turn: %v (the turn goes on; each request is decided on its own)", sess.ID, err)
		return sp, ""
	}
	return sp, s.codex.limits.Refusal(sp)
}

// ---------------------------------------------------------------------------
// ITS CALLS OF MUSTER'S TOOLS (POST /mcp)
//
// 🔴 A CODEX SESSION ASKS BEFORE IT ACTS FOR ITS OWNER, HERE AS ON A MACHINE: a tool that
// does files the owner's confirmation card (fileStepUp) and runs nothing until they
// confirm it. The chief's own tools go by the same list as a chief's on a machine
// (chiefStepUpAsks), the others by the mirror door's (stepUpAsks); what is in no list
// needs the tap. A Claude Code session's calls are not touched.
// ---------------------------------------------------------------------------

// containerNoTapTools are the tools only a container's agent has that need no tap. A
// connector's call uses a grant its owner gave this agent, which the container can use
// without the tool as well; a browser flow waits for its owner by itself.
var containerNoTapTools = map[string]bool{
	"connectors_list": true, "connector_request": true, "connector_status": true, postgresQueryToolName: true, internalHTTPToolName: true,
	"browser_flow_request": true, "browser_flow_status": true,
}

// containerTapAsks is what the card of a container's Codex says tool name asks to do, and
// whether it needs one.
func containerTapAsks(name string, chiefOnly bool) (string, bool) {
	switch {
	case chiefOnly:
		return chiefStepUpAsks(name)
	case containerNoTapTools[name]:
		return "", false
	}
	return stepUpAsks(name, true)
}

// codexToolCall runs a's call of name from the Codex chat key names, or files its card.
func (s *Server) codexToolCall(ctx context.Context, a agents.Agent, key, name, args string) string {
	sess, _, reason, why := s.codexSession(ctx, a, key)
	if reason != "" {
		return toolErr("%s", why)
	}
	sm := users.SessionModel{SessionKey: sess.SessionKey, Model: sess.Model}
	ctx = users.WithSessionModel(ctx, sm)
	out := s.codexTool(ctx, a, key, name, args)
	s.auditOpencodeToolCall(ctx, a, sm, name, out)
	return out
}

func (s *Server) codexTool(ctx context.Context, a agents.Agent, key, name, args string) string {
	chiefOnly, _ := s.toolAxis(name)
	what, tap := containerTapAsks(name, chiefOnly)
	if _, _, officer := s.officerOf(a); officer {
		// An officer's tools are its own: each that reaches further waits on its owner by
		// itself, as on a machine (toolHostOfficerInstance). A write that an outside tracker
		// would be sent needs a tap it has nobody to ask for, so it is refused.
		tap, ctx = false, context.WithValue(ctx, localTaskOnlyKey{}, true)
	}
	if !tap {
		return s.dispatchAgentTool(withOwnersCardOnly(ctx), a, name, args)
	}
	if chiefOnly && (!s.chiefActing(ctx, a) || s.chiefHasNoTurnFor(ctx, a, name, args)) {
		// Refused whatever its owner answers: said now, never a card for it.
		return s.dispatchAgentTool(ctx, a, name, args)
	}
	if refused := s.judgedRouteRefusal(ctx, a, name, args); refused != "" {
		return refused // the same, for a session the chief picked
	}
	c := callerOfAgent(a)
	if _, taskWrite := upstreamTaskTools[name]; taskWrite {
		if out, done := s.tapOnTaskWrite(ctx, c, name, args); done {
			return out
		}
	}
	who := "Your agent"
	if s.isChiefAgent(ctx, a) {
		who, c.asker.Label = "Your chief", ChiefDisplayName
	}
	if why := s.containerTapNobodyCanGive(ctx, name); why != "" {
		return toolErr("%s", why)
	}
	return s.fileStepUp(ctx, containerPlace, c, stepUpCall{name: name, args: args, what: what, say: stepUpDetailsWhy, log: "a container's Codex",
		why: who + " runs in Codex here, and muster asks you before it does this",
		confirm: func(ctx context.Context) string {
			return s.codexToolConfirmed(ctx, a.ID, key, name, args)
		}})
}

// containerPlace is where such a call comes from, on its card.
const containerPlace = "muster's own server"

// codexToolConfirmed runs a call its owner confirmed, as the container's own call would
// run: read again, so an agent or a chat that is gone, or a chief turned off, runs nothing.
func (s *Server) codexToolConfirmed(ctx context.Context, agentID int64, key, name, args string) string {
	a, err := s.ext.Agents.Get(ctx, agentID)
	ok := err == nil
	if ok {
		ctx, ok = s.codexCallContext(ctx, a)
	}
	if !ok {
		return toolErr("the agent that asked is gone; nothing was done")
	}
	sess, _, reason, why := s.codexSession(ctx, a, key)
	if reason != "" {
		return toolErr("%s; nothing was done", why)
	}
	ctx = users.WithSessionModel(ctx, users.SessionModel{SessionKey: sess.SessionKey, Model: sess.Model})
	return s.dispatchAgentTool(withOwnersCardOnly(context.WithValue(ctx, stepUpConfirmedKey{}, true)), a, name, args)
}

// codexCallContext is ctx as a call of a's container carries it (requireConnectorAgent);
// false for an agent whose owner has no Codex containers, a team's among them.
func (s *Server) codexCallContext(ctx context.Context, a agents.Agent) (context.Context, bool) {
	owner := agentOwnerID(a)
	if !ChiefLLMOwner(owner) {
		return nil, false
	}
	return context.WithValue(authz.WithPrincipal(context.WithoutCancel(ctx), s.principalFor(ctx, owner, authz.ViaConnect)), agentCtxKey{}, a), true
}

// containerTapNobodyCanGive is tapNobodyCanGive for a container's Codex.
func (s *Server) containerTapNobodyCanGive(ctx context.Context, name string) string {
	phone, err := s.stepUpPhonePaired(ctx)
	if err != nil {
		s.logger.Printf("step-up: read the owner's phones: %v", err)
		return name + " from a Codex chat needs your owner's confirmation, and muster could not check how they would give it; nothing was done, try again"
	}
	if !phone && !s.passkeysServed(ctx) {
		return fmt.Sprintf("%s from a Codex chat needs your owner's confirmation, and they have no way to give it yet: no paired phone, and no passkeys on this server. "+
			"Nothing was done. Tell your owner to pair the muster app (Account, Devices), or to do this themselves in muster", name)
	}
	return ""
}
