package agents

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

// StoreTurnParts stores a finished turn's parts in session sessionID of agent
// agentID, in order — its text and its tool rows, as the transcript draws them
// — and answers the last stored row's id (0 for none). THE ONE writer of a
// turn's parts: every agent chat door and an officer's chat lane (internal/api
// storeTurnParts), and a plugin message's delivery (internal/plugins Deliver).
//
// 🔴 ONE TRANSACTION (ChatTxStore), SO NO READER SEES HALF A TURN. An open chat
// re-reads its rows whenever it hears an event, and a turn's end sends one just
// as its rows are written. Written one by one, a read could land between a
// tool_call row and its tool_result row. For ask_owner that drew a question
// card which named no ask (the result is what names it): the owner's tap on it
// was sent as a plain line, the stored ask was never settled, and the card then
// read "waiting for you" under the owner's own answer, on every reload, until
// somebody answered the ask again.
//
// A turn the transaction refuses (one part Postgres will not take, a NUL byte
// in a tool's output) is stored part by part, without the refused one: a chat
// that lacks one row is better than one that lacks the turn. Not when the
// COMMIT itself failed without saying it rolled back: the rows may be stored,
// and writing them again would draw the turn twice.
//
// The error is the first one met, for the caller's log; the parts that could
// be stored are.
func StoreTurnParts(ctx context.Context, store Store, agentID, sessionID int64, parts []TurnPart) (int64, error) {
	if len(parts) == 0 {
		return 0, nil
	}
	// write stores the parts and answers the last id. With whole it stops at
	// the first refusal, else it goes on without that part.
	write := func(ctx context.Context, whole bool) (lastID int64, first error) {
		for _, p := range parts {
			m, err := store.AddChatMessage(ctx, ChatMessage{AgentID: agentID, SessionID: sessionID, Role: "assistant",
				Kind: p.Kind, Content: p.Content, ToolID: p.ToolID, ToolName: p.ToolName, ToolOK: p.ToolOK, ToolMS: p.ToolMS})
			switch {
			case err == nil:
				lastID = max(lastID, m.ID)
			case whole:
				return 0, err
			case first == nil:
				first = err
			}
		}
		return lastID, first
	}
	tx, ok := store.(ChatTxStore)
	if !ok {
		return write(ctx, false)
	}
	var lastID int64
	written := false
	err := tx.InChatTx(ctx, func(ctx context.Context) error {
		id, err := write(ctx, true)
		lastID, written = id, err == nil
		return err
	})
	switch {
	case err == nil:
		return lastID, nil
	case written && !errors.Is(err, pgx.ErrTxCommitRollback):
		return 0, err // the commit's outcome is not known
	}
	lastID, _ = write(ctx, false)
	return lastID, err
}
