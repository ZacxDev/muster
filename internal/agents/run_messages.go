package agents

import (
	"context"
	"time"
)

// RunMessageStore is the store's read of an officer instance's own
// conversation over a span of time: what one of its runs did (internal/api
// officer_run_chat.go).
type RunMessageStore interface {
	// RunMessages is agent agentID's messages written from from to to
	// (inclusive), oldest first, at most limit — on its OWN conversations
	// only: never an officer chat lane's (a person's or an HQ chat's,
	// original or set aside: notAnOfficerChatLane, ClassifySessionKey's
	// reading), whatever ran beside the run. more reports that the span held
	// more than limit (the newest are the ones left out).
	RunMessages(ctx context.Context, agentID int64, from, to time.Time, limit int) (msgs []ChatMessage, more bool, err error)
}

var _ RunMessageStore = (*PGStore)(nil)

// RunMessages implements RunMessageStore.
func (s *PGStore) RunMessages(ctx context.Context, agentID int64, from, to time.Time, limit int) ([]ChatMessage, bool, error) {
	if limit <= 0 {
		return []ChatMessage{}, false, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE session_id IN (SELECT id FROM chat_sessions WHERE agent_id = $1 AND `+notAnOfficerChatLane("session_key")+`)
		  AND created_at >= $2 AND created_at <= $3
		ORDER BY created_at, id LIMIT $4`, agentID, from, to, limit+1)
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
