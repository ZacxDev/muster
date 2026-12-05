package api

import (
	"context"
	"io"
	"log"
	"strconv"
	"testing"
	"time"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/chiefnudge"
	"github.com/ZacxDev/muster/internal/sessionstate"
)

// scopeReader is a chiefChatReader that answers rows as given, whatever it is
// asked, and records the session key it was asked for: a store that does not
// filter, so nudgeChiefChat's own hold is what is tested.
type scopeReader struct {
	agents.Store
	rows  []agents.ChatMessage
	about []string
}

func (r *scopeReader) OwnerTypedChatMessages(_ context.Context, _, _ int64, about string, _ time.Time, _ int) ([]agents.ChatMessage, error) {
	r.about = append(r.about, about)
	return r.rows, nil
}

// TestNudgeChiefChatKeepsOnlyThisSessionsLines (decision 10 as amended): the
// stall check's Chief-chat read asks the store for the candidate's key, and
// holds the scope again over what comes back — a store that returned a line
// about another session (or another typer's) has it dropped. Plain lines and
// the candidate's own view lines are kept. Ids and texts are pairwise
// distinct; the keys are a Claude Code id and an opencode key.
func TestNudgeChiefChatKeepsOnlyThisSessionsLines(t *testing.T) {
	const key, other = "opencode:ses_0scopeunit1a2b3c", "4f3e2d1c-0b9a-4876-9543-210fedcba987"
	now := time.Now()
	r := &scopeReader{rows: []agents.ChatMessage{
		{ID: 11, Role: "user", Content: "plain line", TypedBy: 1, CreatedAt: now.Add(-4 * time.Minute)},
		{ID: 12, Role: "user", Content: "about this session", TypedBy: 1, AboutKey: key, CreatedAt: now.Add(-3 * time.Minute)},
		{ID: 13, Role: "user", Content: "about another session", TypedBy: 1, AboutKey: other, CreatedAt: now.Add(-2 * time.Minute)},
		{ID: 14, Role: "user", Content: "typed by someone else", TypedBy: 2, CreatedAt: now.Add(-1 * time.Minute)},
	}}
	s := &Server{logger: log.New(io.Discard, "", 0), now: func() time.Time { return now }}
	s.ext.Agents = r
	s.ext.Episodes = sessionstate.NewPG(nil) // session state on
	got := s.nudgeChiefChat(context.Background(), agents.Agent{ID: 5}, 1, key)
	if len(r.about) != 1 || r.about[0] != key {
		t.Errorf("SCOPE/READ: the store was asked for sessions %q, want [%q]", r.about, key)
	}
	var ids []string
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{chiefnudge.ChiefChatIDPrefix + strconv.Itoa(11), chiefnudge.ChiefChatIDPrefix + strconv.Itoa(12)}
	if len(ids) != len(want) || ids[0] != want[0] || ids[1] != want[1] {
		t.Errorf("SCOPE/HOLD: kept %v, want %v (the plain line and this session's own; never another session's)", ids, want)
	}
}
