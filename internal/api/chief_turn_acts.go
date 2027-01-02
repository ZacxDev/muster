package api

import (
	"context"
	"encoding/json"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefusage"
)

// ---------------------------------------------------------------------------
// WHAT THE CHIEF DOES IN A MESSAGE'S TURN WITHOUT NAMING THE MESSAGE
// (docs/plugins.md#a-message-the-chiefs-turn-ended-without). A route, a draft and a gated
// task can cite the message, and a question can name it (message_id). A comment, a page or
// a notification cannot, and a task need not. muster knows whose turn it is, so it notes
// them on the message itself (plugins.ActionTurnActed), and dropped_messages.go does not
// give a message whose turn did something to the chief again.
//
// 🔴 A NOTE IS NOT AN ANSWER. The turn may have been finishing something older, so only a
// gated task counts as dealing with the message, and only when muster runs the turn itself
// and the call is surely its own (sure). Anything else leaves the message for its owner.
//
// ⚠ WHAT IT CANNOT SEE: a command the chief runs in its shell, and a tool of another MCP
// server. For a chief on a machine muster sees no turn at all, only the last message pasted
// into its window: what its owner types there meanwhile counts as that message's turn.
// ---------------------------------------------------------------------------

// quietInTurn is every tool that is noted on no message: those that change nothing, those
// that only ask the owner, and those that name their message themselves. 🔴 A TOOL NOT HERE
// IS NOTED: the owner is then told of a dropped message instead of a turn done twice.
var quietInTurn = map[string]bool{
	"agent_get_task": true, "agent_list_pull_requests": true, "attention_list": true, attentionWaitTool: true, "chief_officer_read": true,
	"chief_officers_list": true, "connector_status": true, "connectors_list": true, "fleet_find": true, "fleet_list": true, "fleet_report": true,
	"focus_search": true, "page_get": true, "page_list": true, "page_responses": true, "repos_list": true, "session_arc": true,
	"session_cairn_search": true, "session_context": true, "sessions_overview": true, taskGetTool: true, tasksListTool: true, "user_messages": true,
	askOwnerTool: true, attentionAskTool: true, attentionCancelTool: true,
	pluginMessageSettleToolName: true, replyDraftToolName: true,
}

// turnActStore is the store's half (plugins.PGStore); a store without it, a test's, notes
// nothing.
type turnActStore interface {
	MessageOfTurn(ctx context.Context, agentID int64, onHost bool) (int64, error)
	RecordTurnActed(ctx context.Context, id int64, tool string, sure bool) error
	RecordAskedAbout(ctx context.Context, id, askID int64) error
	TakeBackLate(ctx context.Context, agentID, id int64) (bool, error)
}

// calledMessage is the plugin message a tool call names (message_id), 0 for none.
func calledMessage(arguments string) int64 {
	var in struct {
		MessageID int64 `json:"message_id"`
	}
	if json.Unmarshal([]byte(orEmptyJSON(arguments)), &in) != nil || in.MessageID < 0 {
		return 0
	}
	return in.MessageID
}

// takeBackLateCall lets agent a's call about a message muster just handed back from it be
// accepted as before (plugins.PGStore.TakeBackLate): its turn was not over after all.
func (s *Server) takeBackLateCall(ctx context.Context, a agents.Agent, arguments string) {
	st, ok := s.ext.Plugins.(turnActStore)
	id := calledMessage(arguments)
	if !ok || id == 0 {
		return
	}
	if took, err := st.TakeBackLate(ctx, a.ID, id); err != nil {
		s.logger.Printf("plugins: message %d: agent %d's late call: %v", id, a.ID, err)
	} else if took {
		s.logger.Printf("plugins: message %d: agent %d was still on it; not given again", id, a.ID)
	}
}

// noteTurnAct notes on the message of agent a's turn that it ran tool name, which answered
// out (quietInTurn's and a refused one aside).
func (s *Server) noteTurnAct(ctx context.Context, a agents.Agent, name, arguments, out string) {
	st, ok := s.ext.Plugins.(turnActStore)
	if !ok || quietInTurn[name] || calledMessage(arguments) > 0 || isToolErr(out) || !s.isChiefAgent(ctx, a) {
		return
	}
	id, sure, err := s.messageOfTurn(ctx, st, a)
	if err == nil && id > 0 {
		err = st.RecordTurnActed(ctx, id, name, sure)
	}
	if err != nil {
		s.logger.Printf("plugins: agent %d: note %s on its turn's message: %v", a.ID, name, err)
	}
}

// messageOfTurn is the plugin message whose turn a's tool call is made in, 0 for none, and
// whether that is sure: the turn is one this process runs, and the call comes from it.
func (s *Server) messageOfTurn(ctx context.Context, st turnActStore, a agents.Agent) (id int64, sure bool, err error) {
	message := func(r turnRecord) int64 {
		if r.trigger.Kind != chiefusage.TriggerPlugin {
			return 0
		}
		return r.trigger.MessageID
	}
	if r, ok := ctx.Value(turnRecordKey{}).(turnRecord); ok && r.serial > 0 {
		return message(r), true, nil
	}
	if r, ok := s.turnRecords.only(a.ID); ok && message(r) > 0 {
		// A CLI also calls tools outside its turn: work left in the background, or its
		// owner typing in another of its chats.
		chat := s.turnSessionOf(ctx, a.ID)
		return message(r), chat != "" && chat == s.turnSessions.current(a.ID), nil
	}
	id, err = st.MessageOfTurn(ctx, a.ID, a.RunsOnHost != "")
	return id, false, err
}

// askAbout checks message id, which a question of c's names, and answers what records the
// question on it (its ask, 0 for one asked in the chat only); refused says why it may not
// name it. 0: the question names none.
func (s *Server) askAbout(ctx context.Context, c toolCaller, id int64) (record func(askID int64), refused string) {
	record = func(int64) {}
	if id == 0 {
		return record, ""
	}
	st, ok := s.ext.Plugins.(turnActStore)
	chief := c.agent
	if chief == nil {
		if a, is := s.hostChiefCaller(ctx, c.asker.MirrorHost, c); is {
			chief = &a
		}
	}
	if !ok || chief == nil {
		return record, toolErr("message_id is for a plugin message delivered to you, and none is: leave it out")
	}
	if c.agent == nil {
		s.takeBackLateCall(ctx, *chief, toolJSON(map[string]any{"message_id": id}))
	}
	if _, err := s.pluginMessageFor(ctx, *chief, id); err != nil {
		return record, toolErr("message_id %d is not a plugin message delivered to you", id)
	}
	return func(askID int64) {
		if err := st.RecordAskedAbout(ctx, id, askID); err != nil {
			s.logger.Printf("plugins: message %d: record ask %d about it: %v", id, askID, err)
		}
	}, ""
}
