package attention

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ---------------------------------------------------------------------------
// THE ROUTE AN OWNER CARD PROPOSES (migration 0230; internal/api
// ask_answer_authority.go).
//
// A chief's ask_owner card may propose ONE route: a session and the exact
// text to send it, and the ONE option that approves it. When the owner
// answers with that exact option through their own door, muster itself sends
// that text to that session as the owner's request — once.
//
// 🔴 THE BINDING IS THIS STRUCTURE, NEVER THE QUESTION'S PROSE. Proposes is
// stored beside the question, set only from the asker's structured arguments
// at Create, and never changed after (no statement updates the column).
// internal/api decides what may be proposed; this package checks only that the
// card can carry it.
// ---------------------------------------------------------------------------

// Proposal is the route an owner card proposes, and the option approving it.
// internal/api writes every field but Text and Subject itself: the session's
// name and both option labels are muster's, never the asker's words.
type Proposal struct {
	// Approve is the option label whose answer approves the route: exactly
	// one of the card's own stored options, written by muster.
	Approve string `json:"approve"`
	// Tool is "route_to_session" (a chief's ask_owner) or "call_invite" (a
	// card muster raises for the chief's call_invite when a teammate, not the
	// owner, asked in the call).
	Tool string `json:"tool"`
	// Subject is the session ("mirror:<claude session id>").
	Subject string `json:"subject"`
	// SubjectName is the session's name as muster named it when the card was
	// raised (the name the sessions list shows). The chief can set it
	// (session_rename), so it is never the only thing that names the session.
	SubjectName string `json:"subject_name"`
	// SubjectWhere is the session's place as its HOST reports it when the
	// card was raised — "tmux <session>:<index> @ <host>" (mirror.WhereTarget):
	// a name no muster tool lets the chief set.
	SubjectWhere string `json:"subject_where"`
	// Text is the exact text muster sends, drawn whole on the card. On a
	// call-invite card (Tool "call_invite", internal/api call_invite.go) it is
	// the chief's one-line reason, drawn whole as the chief's words: what muster
	// pastes is its own fixed call-invite prompt with the reason quoted in it.
	Text string `json:"text"`
	// InviteID and InviteCode are, on a call-invite card only, the HQ call
	// invite the approval sends; InviteRecordingID and InviteExpiresAt are
	// what HQ vouched for when the card was raised (the recording the prompt
	// names, the expiry it states). The approval does NOT ask HQ again: the
	// route goes to the send queue, whose paste-time gate asks HQ before
	// anything is pasted (internal/api callInvitePasteGate). Never drawn; zero
	// on every other card.
	InviteID          int64  `json:"invite_id,omitempty"`
	InviteCode        string `json:"invite_code,omitempty"`
	InviteRecordingID int64  `json:"invite_recording_id,omitempty"`
	InviteExpiresAt   string `json:"invite_expires_at,omitempty"`
}

// Bounds on a proposal's fields.
const (
	MaxProposalFieldRunes = 200
	// MaxProposalTextRunes bounds the routed text: shown whole on the card
	// with muster's line and the question, inside MaxQuestionRunes.
	MaxProposalTextRunes = 2000
)

// cleanProposal checks that n can carry its proposal: an agent's OWNER card,
// single-select, whose Approve is one of n's (already cleaned) options.
func cleanProposal(n New) (*Proposal, error) {
	p := n.Proposes
	if p == nil {
		return nil, nil
	}
	c := *p
	c.Approve, c.Tool, c.Subject = strings.TrimSpace(c.Approve), strings.TrimSpace(c.Tool), strings.TrimSpace(c.Subject)
	c.SubjectName, c.SubjectWhere = strings.TrimSpace(c.SubjectName), strings.TrimSpace(c.SubjectWhere)
	c.Text = strings.TrimSpace(c.Text)
	switch {
	case !n.OwnerCard || n.Asker.AgentID <= 0 || n.Asker.System || n.Notice || n.ToChief:
		return nil, fmt.Errorf("%w: only an agent's own card can propose an action", ErrInvalid)
	case n.Multi:
		return nil, fmt.Errorf("%w: a multi-select card cannot propose an action", ErrInvalid)
	case c.Tool == "" || c.Subject == "" || c.Text == "":
		return nil, fmt.Errorf("%w: a proposal names its tool, its session and its text", ErrInvalid)
	case utf8.RuneCountInString(c.Text) > MaxProposalTextRunes:
		return nil, fmt.Errorf("%w: a proposal's text is longer than %d characters", ErrInvalid, MaxProposalTextRunes)
	}
	for _, f := range []string{c.Approve, c.Tool, c.Subject, c.SubjectName, c.SubjectWhere} {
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
// caller's question (AnsweredVia, AnsweredByUser).
func (a Ask) Approved() bool {
	if a.Proposes == nil || a.Status != Answered {
		return false
	}
	i, ok := a.ChosenOption()
	return ok && a.Options[i] == a.Proposes.Approve
}

// ProposalRouting is ProposalOutcome while muster is making the route.
const ProposalRouting = "routing"

// MaxProposalOutcomeRunes bounds ProposalOutcome (0230's CHECK).
const MaxProposalOutcomeRunes = 600

// ClaimProposal takes card id's ONE use: it moves proposal_outcome from NULL
// to ProposalRouting on an answered card with a proposal, and reports whether
// this call did. A second call — a retry, a second process — gets false and
// routes nothing. Runs under the caller's principal (row-level security).
func (s *PGStore) ClaimProposal(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE attention_asks SET proposal_outcome = $2
		WHERE id = $1 AND status = 'answered' AND proposes IS NOT NULL AND proposal_outcome IS NULL`, id, ProposalRouting)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SettleProposal records what the claimed use of card id did (a routed
// route's id, or why it was refused), once: only over ProposalRouting.
func (s *PGStore) SettleProposal(ctx context.Context, id int64, outcome string) error {
	outcome = truncateRunes(outcome, MaxProposalOutcomeRunes)
	_, err := s.pool.Exec(ctx, `UPDATE attention_asks SET proposal_outcome = $2
		WHERE id = $1 AND proposal_outcome = $3`, id, outcome, ProposalRouting)
	return err
}
