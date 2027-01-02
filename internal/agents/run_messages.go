package agents

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// RunMessageStore is the store's read of an officer instance's own
// conversation around one of its runs (internal/api officer_run_chat.go).
// Both reads are of the agent's OWN conversations only: never an officer chat
// lane's (a person's or an HQ chat's, original or set aside:
// notAnOfficerChatLane, ClassifySessionKey's reading), whatever ran beside
// the run.
type RunMessageStore interface {
	// RunTurnPrompt is agent agentID's newest user TEXT message written at or
	// before at: the prompt of the turn that was running then — however long
	// before at that turn began. ok false for none.
	RunTurnPrompt(ctx context.Context, agentID int64, at time.Time) (m ChatMessage, ok bool, err error)
	// RunMessagesFrom is agent agentID's messages written from from on and
	// stored after message afterID (0: any), oldest first, at most limit.
	// more reports that there were more. afterID keeps what was stored
	// before the turn's prompt out of the read, however many there are.
	RunMessagesFrom(ctx context.Context, agentID int64, from time.Time, afterID int64, limit int) (msgs []ChatMessage, more bool, err error)
}

var _ RunMessageStore = (*PGStore)(nil)

// runOwnSessions is the condition that a chat_messages row is on one of agent
// $1's own conversations.
var runOwnSessions = `session_id IN (SELECT id FROM chat_sessions WHERE agent_id = $1 AND ` + notAnOfficerChatLane("session_key") + `)`

// RunTurnPrompt implements RunMessageStore.
func (s *PGStore) RunTurnPrompt(ctx context.Context, agentID int64, at time.Time) (ChatMessage, bool, error) {
	m, err := scanChatMessage(s.pool.QueryRow(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE `+runOwnSessions+` AND role = 'user' AND kind = 'text' AND created_at <= $2
		ORDER BY created_at DESC, id DESC LIMIT 1`, agentID, at))
	if errors.Is(err, pgx.ErrNoRows) {
		return ChatMessage{}, false, nil
	}
	if err != nil {
		return ChatMessage{}, false, err
	}
	return m, true, nil
}

// RunMessagesFrom implements RunMessageStore.
func (s *PGStore) RunMessagesFrom(ctx context.Context, agentID int64, from time.Time, afterID int64, limit int) ([]ChatMessage, bool, error) {
	if limit <= 0 {
		return []ChatMessage{}, false, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE `+runOwnSessions+` AND created_at >= $2 AND id > $3
		ORDER BY created_at, id LIMIT $4`, agentID, from, afterID, limit+1)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	out := make([]ChatMessage, 0, limit)
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, false, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	if len(out) > limit {
		return out[:limit], true, nil
	}
	return out, false, nil
}
