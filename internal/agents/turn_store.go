package agents

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// turnStoreRetryTimeout bounds each further try at storing a turn
// (StoreTurnParts), on a context of its own.
const turnStoreRetryTimeout = 10 * time.Second

// turnStoreTries is how many times a turn is tried whole, at most: once on the
// caller's context, then on a fresh one each.
const turnStoreTries = 3

// errTurnStored: an earlier try, whose commit's outcome was not known, did
// store the turn.
var errTurnStored = errors.New("agents: the turn is already stored")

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
// 🔴 A TRANSACTION THAT ENDS EARLY TAKES EVERY ROW WITH IT, so a further try
// never runs on the caller's context, which may be what ended it:
//
//   - failed BEFORE its commit: nothing is stored. The turn is tried whole once
//     more, then part by part without the part that is refused (Postgres takes
//     no NUL byte, in a tool's output say): a chat that lacks one row is better
//     than one that lacks the turn.
//   - failed AT its commit, outcome unknown: the turn is tried whole again, and
//     that try, before it commits, looks for the earlier one's last row. By then
//     the earlier one is over: both update the session's row (AddChatMessage),
//     so this one has waited for it. Found, this one is rolled back. Never part
//     by part while an outcome is unknown: that could store the turn twice.
//
// The error is why the turn is not stored whole, nil when it is.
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
	fresh := func() (context.Context, context.CancelFunc) {
		return context.WithTimeout(context.WithoutCancel(ctx), turnStoreRetryTimeout)
	}
	var unknown []int64 // the last row of each try whose commit's outcome is not known
	try := func(ctx context.Context) (lastID int64, err error) {
		written := false
		err = tx.InChatTx(ctx, func(txCtx context.Context) error {
			id, err := write(txCtx, true)
			if err != nil {
				return err
			}
			for _, u := range unknown {
				last, err := store.ListChatMessagesPage(ctx, sessionID, u+1, 1)
				if err != nil {
					return err
				}
				if len(last) == 1 && last[0].ID == u {
					lastID = u
					return errTurnStored
				}
			}
			lastID, written = id, true
			return nil
		})
		switch {
		case err == nil, errors.Is(err, errTurnStored):
			return lastID, nil
		case written && !errors.Is(err, pgx.ErrTxCommitRollback):
			unknown = append(unknown, lastID)
		}
		return 0, err
	}
	lastID, err := try(ctx)
	for n := 1; err != nil && n < turnStoreTries; n++ {
		if n > 1 && len(unknown) == 0 {
			break // failed twice, and nothing of it is stored: part by part
		}
		tctx, cancel := fresh()
		lastID, err = try(tctx)
		cancel()
	}
	if err == nil || len(unknown) > 0 {
		return lastID, err
	}
	fctx, cancel := fresh()
	defer cancel()
	return write(fctx, false)
}
