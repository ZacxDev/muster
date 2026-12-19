package builtin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/officers"
)

// ---------------------------------------------------------------------------
// AN OFFICER PROPOSES A CHANGE TO ITS OWN INSTRUCTIONS (migration 0254;
// internal/api officer_instructions.go; docs/officers-builtin.md "It proposes
// changes to its own instructions").
//
// The officer PROPOSES, its owner APPROVES:
//
//   - officer_propose_instructions stores ONE open proposal on the officer's
//     OWN type (officer_types.charter_proposal: a column, so one per type by
//     construction). It writes nothing else: not the charter, its version,
//     its name or its policy.
//   - Apply writes the proposed text through the type PUT's own path
//     (Store.PutType with Source CharterSourceProposal, IfVersion the version
//     it was proposed against): a new version, the old one kept in
//     charter_history, and the proposal cleared in the same statement.
//   - Don't apply clears it; nothing else changes, and the officer is told
//     (an owner item of kind officers.InstructionsDeclinedKind).
//   - Nobody answering applies NOTHING: a proposal unanswered for
//     ProposalLifetime is expired — Apply refuses it, and the officer may
//     propose again. No code path applies a proposal but Apply.
//   - Revert writes the version before the current one as a NEW version
//     (CharterSourceRevert), so the history stays linear.
// ---------------------------------------------------------------------------

// The sources a charter version records (officer_types.charter_source).
const (
	CharterSourcePut      = "put"
	CharterSourceProposal = "proposal"
	CharterSourceRevert   = "revert"
)

// ProposalLifetime is how long a proposal waits for its owner. Past it, it is
// expired: never applied, by anyone.
const ProposalLifetime = 7 * 24 * time.Hour

// ErrProposalOpen is a proposal refused because the type already has an open
// one (one per type).
var ErrProposalOpen = errors.New("builtin: this officer already has a proposed change to its instructions waiting for its owner")

// ProposalDeclineCooldown is how long after its owner declined a proposal
// the type takes no new one (officer_types.charter_proposal_declined_at): an
// officer told no does not ask again at once.
const ProposalDeclineCooldown = time.Hour

// ErrDeclinedRecently is a proposal refused because its owner declined the
// type's last one less than ProposalDeclineCooldown ago.
var ErrDeclinedRecently = errors.New("builtin: its owner declined this officer's last proposed change to its instructions within the hour")

// invisibleRune is the first rune of text its owner could not SEE in a
// before/after — Unicode category Cf (format: zero-width spaces and joiners,
// bidirectional overrides and isolates, the tag characters U+E0000–E007F, the
// byte-order mark, the soft hyphen) or Co (private use) — and the 1-based line
// it is on; ok false for none.
func invisibleRune(text string) (r rune, line int, ok bool) {
	line = 1
	for _, c := range text {
		if c == '\n' {
			line++
			continue
		}
		if unicode.In(c, unicode.Cf, unicode.Co) {
			return c, line, true
		}
	}
	return 0, 0, false
}

// CheckProposedText is the rule for what an OFFICER proposes for its owner to
// read (its instructions' text, and the card's summary and reason): no
// character the owner could not see (invisibleRune). ErrInvalid with a
// refusal the officer can act on, naming the character and where it is; nil
// when there is none. what names the text ("your proposed instructions").
//
// 🔴 THE OFFICER'S TEXT ONLY. An owner typing their own instructions on the
// page (SetCharter, CheckCharter) is not refused: they see what they type,
// and a joined emoji needs U+200D.
func CheckProposedText(what, text string) error {
	r, line, ok := invisibleRune(text)
	if !ok {
		return nil
	}
	where := ""
	if strings.Contains(text, "\n") {
		where = fmt.Sprintf(", on line %d", line)
	}
	return fmt.Errorf("%w: there is an invisible character in %s (U+%04X%s), which your owner could not see in the before and after: "+
		"remove every invisible or formatting character (zero-width, direction marks, tags) and propose again", ErrInvalid, what, r, where)
}

// ErrNoProposal is an Apply or Don't apply of a proposal that is not the
// type's open one (decided, replaced, or never there).
var ErrNoProposal = errors.New("builtin: that proposed change is no longer waiting")

// CharterProposal is an officer's proposed change to its type's charter.
type CharterProposal struct {
	ID       string `json:"id"`
	Officer  string `json:"officer"`
	Instance string `json:"instance,omitempty"`
	// Summary and Reason are the officer's own words (untrusted: rendered
	// escaped, never as markup).
	Summary string `json:"summary"`
	Reason  string `json:"reason"`
	// Charter is the whole proposed text.
	Charter string `json:"charter"`
	// BaseVersion and BaseCharter are the charter it was proposed against.
	BaseVersion int       `json:"base_version"`
	BaseCharter string    `json:"base_charter"`
	At          time.Time `json:"at"`
}

// Expired reports whether p went unanswered past ProposalLifetime at now.
func (p CharterProposal) Expired(now time.Time) bool { return now.Sub(p.At) >= ProposalLifetime }

// HistoryEntry is one superseded version of a charter
// (officer_types.charter_history).
type HistoryEntry struct {
	Version int    `json:"version"`
	Charter string `json:"charter"`
	Source  string `json:"source"`
	By      *int64 `json:"by"`
}

// CharterSHA256 is the hex SHA-256 of text's UTF-8 bytes: what
// charter_pushed_sha256 records for a pushed charter.
func CharterSHA256(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

// newProposalID is a proposal's id: random, so a card's form names exactly
// the proposal it showed.
func newProposalID() (string, error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// TypeCharterState is what the instructions' versions and proposal read of
// owner's type key.
type TypeCharterState struct {
	Key, Name, Charter string
	Version            int
	Policy             json.RawMessage
	// Source and By are the current version's (CharterSource*).
	Source string
	By     int64
	// ChangedAt is when the current version was written (its charter_edits
	// entry; nil when none is recorded).
	ChangedAt *time.Time
	// History is the superseded versions, newest first.
	History []HistoryEntry
	// PushedSHA256 is the charter the type PUT last sent ("" never), and
	// PushedAt when.
	PushedSHA256 string
	PushedAt     *time.Time
	// Proposal is the open proposal, nil for none.
	Proposal *CharterProposal
}

// Previous is the version a Revert restores — the one numbered Version - 1 —
// and ok false when it is not kept (a first version, or one written before
// migration 0254).
func (t TypeCharterState) Previous() (HistoryEntry, bool) {
	for _, h := range t.History {
		if h.Version == t.Version-1 {
			return h, true
		}
	}
	return HistoryEntry{}, false
}

// DiffersFromSource reports whether the type's charter was changed in muster
// since its source last pushed it (a put recorded, and a different text now).
func (t TypeCharterState) DiffersFromSource() bool {
	return t.PushedSHA256 != "" && t.PushedSHA256 != CharterSHA256(t.Charter)
}

// TypeCharter is owner's type key's charter state; ErrNotFound for a type
// owner does not have.
func (s *Store) TypeCharter(ctx context.Context, owner int64, key string) (TypeCharterState, error) {
	var t TypeCharterState
	var hist, prop []byte
	var by *int64
	err := s.pool.QueryRow(ctx, `SELECT key, name, charter, charter_version, policy, charter_source, charter_source_by,
			(charter_edits->0->>'at')::timestamptz, charter_history, coalesce(charter_pushed_sha256, ''), charter_pushed_at, charter_proposal
		FROM officer_types WHERE owner_id = $1 AND key = $2`, owner, key).Scan(&t.Key, &t.Name, &t.Charter, &t.Version, &t.Policy,
		&t.Source, &by, &t.ChangedAt, &hist, &t.PushedSHA256, &t.PushedAt, &prop)
	if errors.Is(err, pgx.ErrNoRows) {
		return TypeCharterState{}, ErrNotFound
	}
	if err != nil {
		return TypeCharterState{}, err
	}
	if by != nil {
		t.By = *by
	}
	if err := json.Unmarshal(hist, &t.History); err != nil {
		return TypeCharterState{}, fmt.Errorf("builtin: read %s's charter history: %w", key, err)
	}
	if len(prop) > 0 {
		var p CharterProposal
		if err := json.Unmarshal(prop, &p); err != nil {
			return TypeCharterState{}, fmt.Errorf("builtin: read %s's proposal: %w", key, err)
		}
		t.Proposal = &p
	}
	return t, nil
}

// ProposeCharter files officer's proposal for owner's type key: text, the
// whole new charter, proposed against the type's charter at baseVersion with
// the officer's summary and reason. It writes ONLY charter_proposal, and only
// while the type is still at baseVersion and has no open proposal (an
// expired one, at now, is replaced). ErrInvalid for a text CheckCharter
// refuses or one equal to the current charter; ErrProposalOpen when one is
// open; ErrStale when the charter moved; ErrNotFound for no such type.
func (s *Store) ProposeCharter(ctx context.Context, owner int64, key string, baseVersion int, p CharterProposal, now time.Time) (CharterProposal, error) {
	if err := CheckCharter(p.Charter); err != nil {
		return CharterProposal{}, err
	}
	if err := CheckProposedText("your proposed instructions", p.Charter); err != nil {
		return CharterProposal{}, err
	}
	id, err := newProposalID()
	if err != nil {
		return CharterProposal{}, err
	}
	p.ID, p.At, p.BaseVersion = id, now.UTC().Truncate(time.Microsecond), baseVersion
	var out []byte
	var reason string
	// One statement: the base text is the row's own, read under the update's
	// row lock; the refusals are told apart by what it answers.
	err = s.pool.QueryRow(ctx, `WITH cur AS (
			SELECT charter, charter_version, charter_proposal, charter_proposal_declined_at FROM officer_types WHERE owner_id = $1 AND key = $2 FOR UPDATE),
		upd AS (
			UPDATE officer_types t SET charter_proposal = $3::jsonb || jsonb_build_object('base_charter', cur.charter)
			FROM cur
			WHERE t.owner_id = $1 AND t.key = $2 AND cur.charter_version = $4 AND cur.charter <> ($3::jsonb->>'charter')
			  AND (cur.charter_proposal IS NULL OR (cur.charter_proposal->>'at')::timestamptz <= $5)
			  AND (cur.charter_proposal_declined_at IS NULL OR cur.charter_proposal_declined_at <= $6)
			RETURNING t.charter_proposal)
		SELECT coalesce((SELECT charter_proposal::text FROM upd), ''),
			CASE WHEN (SELECT count(*) FROM upd) = 1 THEN ''
			     WHEN cur.charter_version <> $4 THEN 'stale'
			     WHEN cur.charter = ($3::jsonb->>'charter') THEN 'same'
			     WHEN cur.charter_proposal_declined_at > $6 THEN 'declined'
			     ELSE 'open' END
		FROM cur`, owner, key, json.RawMessage(mustJSON(p)), baseVersion, p.At.Add(-ProposalLifetime), p.At.Add(-ProposalDeclineCooldown)).Scan(&out, &reason)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return CharterProposal{}, ErrNotFound
	case err != nil:
		return CharterProposal{}, classify(err)
	}
	switch reason {
	case "stale":
		return CharterProposal{}, ErrStale
	case "same":
		return CharterProposal{}, fmt.Errorf("%w: those are already its instructions: propose a change", ErrInvalid)
	case "declined":
		return CharterProposal{}, ErrDeclinedRecently
	case "open":
		return CharterProposal{}, ErrProposalOpen
	}
	var stored CharterProposal
	if err := json.Unmarshal(out, &stored); err != nil {
		return CharterProposal{}, err
	}
	return stored, nil
}

// DropCharterProposal clears owner's type key's open proposal id (Don't
// apply), answering it; ErrNoProposal when id is not the open one. declinedAt,
// when set, is a real decline — its owner said no to a proposal that could
// still be applied — and starts the type's ProposalDeclineCooldown
// (charter_proposal_declined_at); nil (a Dismiss of an expired or stale one)
// leaves it. Nothing else is written.
func (s *Store) DropCharterProposal(ctx context.Context, owner int64, key, id string, declinedAt *time.Time) (CharterProposal, error) {
	var out []byte
	err := s.pool.QueryRow(ctx, `UPDATE officer_types t SET charter_proposal = NULL,
			charter_proposal_declined_at = coalesce($4::timestamptz, t.charter_proposal_declined_at)
		FROM (SELECT charter_proposal FROM officer_types WHERE owner_id = $1 AND key = $2 FOR UPDATE) old
		WHERE t.owner_id = $1 AND t.key = $2 AND old.charter_proposal->>'id' = $3
		RETURNING old.charter_proposal::text`, owner, key, id, declinedAt).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		return CharterProposal{}, ErrNoProposal
	}
	if err != nil {
		return CharterProposal{}, err
	}
	var p CharterProposal
	return p, json.Unmarshal(out, &p)
}

// InstructionsDeclined is the payload of the item that tells an officer its
// owner declined its proposal.
type InstructionsDeclined struct {
	Summary string `json:"summary"`
	// Outcome is "declined" (its owner said no) or "stale" (its instructions
	// changed before the owner answered, so it could not be applied).
	Outcome string `json:"outcome"`
	Note    string `json:"note"`
}

// EnqueueInstructionsDeclined queues officer the item that tells it its
// proposal p was not applied (once per proposal).
func (s *Store) EnqueueInstructionsDeclined(ctx context.Context, owner int64, officer string, p CharterProposal, outcome string, now time.Time) (int64, bool, error) {
	note := "Your owner declined this change to your instructions: they stay as they are. Do not propose it again unless they ask; if you are unsure what they want, ask them in a chat."
	if outcome == "stale" {
		note = "Your instructions changed before your owner answered, so this change was not applied. Call " + officers.ToolBrief + " to read them now, and propose again only if the change is still needed."
	}
	payload, err := json.Marshal(InstructionsDeclined{Summary: p.Summary, Outcome: outcome, Note: note})
	if err != nil {
		return 0, false, err
	}
	return s.EnqueueOnce(ctx, owner, NewItem{Officer: officer, Kind: officers.InstructionsDeclinedKind, SubjectKey: "proposal:" + p.ID,
		Payload: payload, Origin: officers.OriginOwner}, now)
}

// mustJSON is v as JSON; v is a struct of plain fields, which always encode.
func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}
