package attention

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// WHAT AN OWNER CARD PROPOSES (migration 0229; internal/api
// ask_answer_authority.go).
//
// A chief's ask_owner card may name ONE action it proposes — a tool and its
// target — and the ONE option that approves it. The owner's answer with that
// exact option, given through one of their own doors, is what lets the chief
// take exactly that action with owner_asked: true, in the turn that delivers
// the answer, and in no other.
//
// 🔴 THE BINDING IS THIS STRUCTURE, NEVER THE QUESTION'S PROSE. The question
// is the asker's words; Proposes is stored beside it, set only from the
// asker's structured arguments at Create, and never changed after (no UPDATE
// writes the column). internal/api decides which tools and targets may be
// proposed; this package checks only that the card can carry it.
// ---------------------------------------------------------------------------

// Proposal is the action an owner card proposes, and the option approving it.
type Proposal struct {
	// Approve is the option label whose answer approves the action: exactly
	// one of the card's own stored options.
	Approve string `json:"approve"`
	// Tool is the tool the action is ("route_to_session", "agent_dispatch").
	Tool string `json:"tool"`
	// Subject is a route's session ("mirror:<claude session id>").
	Subject string `json:"subject,omitempty"`
	// Target, TaskID and Repo are an agent start's target, task (0: none)
	// and repository ("" : none named).
	Target string `json:"target,omitempty"`
	TaskID int64  `json:"task_id,omitempty"`
	Repo   string `json:"repo,omitempty"`
}

// MaxProposalFieldRunes bounds each text field of a Proposal.
const MaxProposalFieldRunes = 200

// cleanProposal checks that n can carry its proposal: an agent's OWNER card,
// single-select, whose Approve is one of n's (already cleaned) options.
func cleanProposal(n New) (*Proposal, error) {
	p := n.Proposes
	if p == nil {
		return nil, nil
	}
	c := *p
	c.Approve, c.Tool = strings.TrimSpace(c.Approve), strings.TrimSpace(c.Tool)
	c.Subject, c.Target, c.Repo = strings.TrimSpace(c.Subject), strings.TrimSpace(c.Target), strings.TrimSpace(c.Repo)
	switch {
	case !n.OwnerCard || n.Asker.AgentID <= 0 || n.Asker.System || n.Notice || n.ToChief:
		return nil, fmt.Errorf("%w: only an agent's own card can propose an action", ErrInvalid)
	case n.Multi:
		return nil, fmt.Errorf("%w: a multi-select card cannot propose an action", ErrInvalid)
	case c.Tool == "":
		return nil, fmt.Errorf("%w: a proposal names its tool", ErrInvalid)
	case c.TaskID < 0:
		return nil, fmt.Errorf("%w: a proposal's task_id is not negative", ErrInvalid)
	}
	for _, f := range []string{c.Approve, c.Tool, c.Subject, c.Target, c.Repo} {
		if utf8.RuneCountInString(f) > MaxProposalFieldRunes {
			return nil, fmt.Errorf("%w: a proposal's field is longer than %d characters", ErrInvalid, MaxProposalFieldRunes)
		}
	}
	for _, o := range n.Options {
		if o == c.Approve {
			return &c, nil
		}
	}
	return nil, fmt.Errorf("%w: the proposal's approve is not one of the card's options", ErrInvalid)
}

// Approved reports whether a is an answered card whose answer is exactly the
// option its proposal names — the stored option (ChosenOption), never text
// that merely spells it. Who answered, and through which door, is the
// caller's question (AnsweredVia.OwnerDoor, AnsweredByUser).
func (a Ask) Approved() bool {
	if a.Proposes == nil || a.Status != Answered {
		return false
	}
	i, ok := a.ChosenOption()
	return ok && a.Options[i] == a.Proposes.Approve
}

// MarkAnsweredFresh records that the answer to ask id was given on a fresh
// sign-in (or the owner's paired phone): what lets an approved proposal START
// AN AGENT (internal/api ask_answer_authority.go). Only an answered card with
// a proposal is marked; an older image never sets it, so its answer counts as
// stale. Runs under the answering principal (row-level security).
func (s *PGStore) MarkAnsweredFresh(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE attention_asks SET answered_fresh = true
		WHERE id = $1 AND status = 'answered' AND proposes IS NOT NULL`, id)
	return err
}
