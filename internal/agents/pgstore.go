package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/db"
)

// ownerOfAgent is the owner_id a CHILD row of agent $1 (a chat session or
// message) is inserted with: the agent's own (accounts PR 3a). 0006's composite
// foreign keys already demand child.owner_id = agent.owner_id, so it is the only
// legal value — and the kickoff deliverer, which runs as authz.System and names
// no user, writes chat rows for whichever user's agent it is delivering to. An
// agent the caller cannot see, or none, yields the caller's own id instead, so
// the foreign key refuses the row as it did before.
const ownerOfAgent = `COALESCE((SELECT owner_id FROM agents WHERE id = $1), nullif(current_setting('muster.uid', true), '')::bigint)`

// PGStore is the Postgres-backed agents Store.
type PGStore struct{ pool querier }

// querier is what every PGStore statement goes through: a pool, or one
// transaction (NewPGTx).
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	// Begin opens a transaction (on a pool) or a savepoint (inside NewPGTx's).
	Begin(ctx context.Context) (pgx.Tx, error)
}

// NewPG constructs a Postgres-backed agents Store.
func NewPG(pool *pgxpool.Pool) *PGStore { return &PGStore{pool: pool} }

// NewPGTx is a Store whose every statement runs inside tx, so several calls
// commit or roll back together. The caller owns tx (Commit / Rollback).
func NewPGTx(tx pgx.Tx) *PGStore { return &PGStore{pool: tx} }

// agentCols is what every ordinary read of an agents row selects.
//
// 🔴 IT NAMES NEITHER hooks_token NOR gateway_secret, AND THAT IS THE POINT
// (team sharing phase 4, slice 4.2). Those are the agent's credentials; they
// are read only through [PGStore.Secrets] (agent_secrets), so a read of the
// row — the one a later slice shares with a team's members — never loads
// them. secrets_ledger_test.go pins it.
const agentCols = `id, name, namespace, display_name, repo, repo_branch, note_id, note_text,
	pending_note, model, status, kicked_off, last_output, error_message, created_at, updated_at,
	kickoff_pod, kickoff_restarts, kickoff_attempts, kickoff_error, kind, cc_account, owner_id, worker_pool,
	cc_account_pinned, cc_failover,
	outcome, outcome_reason, outcome_at, activity_at, first_reply_at, dispatched_by, outcome_told_at, display_name_source,
	display_name_at, runs_on_host, outcome_dismissed_at, outcome_failure_type, COALESCE(outcome_failure_code, '') AS outcome_failure_code,
	asleep_at, message_at, terminal_at, wake_wanted_at, wake_tried_at, wake_tries, wake_failed_at, awake_told_at, kept_at, unkept_told_at, keep_fails, keep_tried_at`

func scanAgent(row interface {
	Scan(dest ...any) error
}) (Agent, error) {
	var a Agent
	err := row.Scan(&a.ID, &a.Name, &a.Namespace, &a.DisplayName, &a.Repo, &a.RepoBranch,
		&a.NoteID, &a.NoteText, &a.PendingNote, &a.Model, &a.Status, &a.KickedOff,
		&a.LastOutput, &a.ErrorMessage, &a.CreatedAt, &a.UpdatedAt,
		&a.KickoffPod, &a.KickoffRestarts, &a.KickoffAttempts, &a.KickoffError, &a.Kind, &a.CCAccount, &a.OwnerID, &a.WorkerPool,
		&a.CCAccountPinned, &a.CCFailover,
		&a.Outcome, &a.OutcomeReason, &a.OutcomeAt, &a.ActivityAt, &a.FirstReplyAt, &a.DispatchedBy, &a.OutcomeToldAt,
		&a.DisplayNameSource, &a.DisplayNameAt, &a.RunsOnHost, &a.OutcomeDismissedAt,
		&a.OutcomeFailureType, &a.OutcomeFailureCode,
		&a.AsleepAt, &a.MessageAt, &a.TerminalAt, &a.WakeWantedAt, &a.WakeTriedAt, &a.WakeTries, &a.WakeFailedAt, &a.AwakeToldAt, &a.KeptAt, &a.UnkeptToldAt, &a.KeepFails, &a.KeepTriedAt)
	return a, err
}

// Create inserts an agent and returns it with generated id/timestamps. A
// HooksToken on a is stored as SetHooksToken stores one, in the same
// statement; like every read, the returned row does not carry it.
//
// 🔴 FOR A TEAM OWNER THE OLD COLUMN STAYS '' (migration 0131's
// agents_team_no_secret trigger forces it, whatever this statement writes):
// agents is shared with the team's members since 0131, so only a person's
// agent is dual-written. pgstore_team_secrets_test.go pins it.
func (s *PGStore) Create(ctx context.Context, a Agent) (Agent, error) {
	row := s.pool.QueryRow(ctx, `
		WITH a AS (
			INSERT INTO agents (name, namespace, display_name, repo, repo_branch, note_id, note_text, pending_note, model, status, hooks_token, kind, cc_account, worker_pool,
				cc_account_pinned, cc_failover, display_name_source, runs_on_host)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
			RETURNING `+agentCols+`
		), s AS (
			INSERT INTO agent_secrets (agent_id, owner_id, hooks_token)
			SELECT id, owner_id, $11 FROM a WHERE $11 <> ''
		)
		SELECT `+agentCols+` FROM a`,
		a.Name, a.Namespace, a.DisplayName, a.Repo, a.RepoBranch, a.NoteID, a.NoteText,
		a.PendingNote, a.Model, nonEmptyStatus(a.Status), a.HooksToken, ResolveKind(a.Kind), a.CCAccount, a.WorkerPool,
		a.CCAccountPinned, a.CCFailover, ResolveDisplayNameSource(a.DisplayNameSource), a.RunsOnHost)
	return scanAgent(row)
}

func (s *PGStore) Get(ctx context.Context, id int64) (Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents WHERE id=$1`, id))
}

func (s *PGStore) GetByName(ctx context.Context, name string) (Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents WHERE name=$1`, name))
}

// GetByHooksToken looks an agent up by its per-agent hooks token. This is the
// agent self-service auth path: the token is unique per agent and injected into
// the pod, so a valid bearer both authenticates and identifies the caller.
//
// agent_secrets answers first; the old agents.hooks_token column answers only
// when it has no row (an agent minted by an older image after 0128 ran — see
// [PGStore.Secrets]). An empty token matches nothing. The row returned carries
// no credentials, as every read's does.
func (s *PGStore) GetByHooksToken(ctx context.Context, token string) (Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx, `SELECT `+agentCols+` FROM agents
		WHERE $1 <> '' AND id = COALESCE(
			(SELECT agent_id FROM agent_secrets WHERE hooks_token = $1),
			(SELECT id FROM agents WHERE hooks_token = $1))`, token))
}

// Secrets is [SecretReader]: agent id's credentials, from agent_secrets.
//
// ⚠ EACH FALLS BACK TO THE OLD agents COLUMN WHEN agent_secrets HAS NONE, FOR
// ROLLBACK. Until those columns are dropped (a later migration, one release
// after 0128), every write lands in both; an older image rolled back to writes
// only the old column, so a token it minted would otherwise be invisible here
// when this image comes back, and the agent would be re-minted a credential its
// running pod does not hold. When the columns are dropped, this reads
// agent_secrets alone.
//
// 🔴 ONLY THE AGENT'S OWNER (OR THE SYSTEM SCOPE) READS THEM, AND ANYONE ELSE
// IS pgx.ErrNoRows — NOT EMPTY CREDENTIALS. Since 0131 a team's agents row is
// readable by the team's members (agents is shared), while agent_secrets stays
// owner-isolated; without the owner arm below, a member's read would join no
// secrets row, fall back to the (blank, 0131) old columns and answer two empty
// strings with no error — a turn would then go out with a derived bearer the
// runtime rejects, read as "a rotated secret". A turn a member triggers on a
// team agent reads this as the TEAM ACTING PRINCIPAL (internal/api
// turnActingContext); a member's own principal fails closed here.
func (s *PGStore) Secrets(ctx context.Context, id int64) (Secrets, error) {
	var out Secrets
	err := s.pool.QueryRow(ctx, `SELECT COALESCE(NULLIF(s.hooks_token, ''), a.hooks_token),
			COALESCE(NULLIF(s.gateway_secret, ''), a.gateway_secret)
		FROM agents a LEFT JOIN agent_secrets s ON s.agent_id = a.id
		WHERE a.id = $1
		  AND (a.owner_id = nullif(current_setting('muster.uid', true), '')::bigint
		       OR current_setting('muster.scope', true) = 'all')`, id).Scan(&out.HooksToken, &out.GatewaySecret)
	return out, err
}

func (s *PGStore) List(ctx context.Context) ([]Agent, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+agentCols+` FROM agents ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Agent, 0)
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AgentsByNoteIDs returns the latest agent per requested note id. It queries with
// `note_id = ANY($1)` ordered created_at ASC so, as rows are scanned, a later
// (more recent) agent overwrites an earlier one for the same note — leaving the
// most-recent linked agent in the map. Uses the STORED status column (no k8s).
func (s *PGStore) AgentsByNoteIDs(ctx context.Context, ids []int64) (map[int64]Agent, error) {
	out := make(map[int64]Agent, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+agentCols+` FROM agents WHERE note_id = ANY($1) ORDER BY created_at ASC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		if a.NoteID != nil {
			out[*a.NoteID] = a // ASC order → most-recent agent wins
		}
	}
	return out, rows.Err()
}

// LastMessageByAgentIDs returns the newest chat_messages.created_at per requested
// agent id, in ONE grouped query (no per-agent fan-out — the machine API resolves
// a whole page of agents at once). Agents with no persisted transcript row are
// absent from the map rather than mapped to the zero time, so the caller can tell
// "never produced a turn" from "produced one at the epoch".
func (s *PGStore) LastMessageByAgentIDs(ctx context.Context, ids []int64) (map[int64]time.Time, error) {
	out := make(map[int64]time.Time, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT agent_id, max(created_at) FROM chat_messages WHERE agent_id = ANY($1) GROUP BY agent_id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at
	}
	return out, rows.Err()
}

// NameExists reports whether a name is TAKEN — by a live agent, or forever by
// one that was destroyed.
//
// 🔴 THE SECOND EXISTS IS THE ENFORCEMENT POINT FOR THE NAME TOMBSTONE, AND IT
// IS HERE BECAUSE THIS IS THE ONLY THING THE GENERATOR ASKS. BuildUniqueAgentName
// accepts any candidate this returns false for. Delete is a HARD delete, so
// without the second clause a destroyed agent's name goes straight back into the
// bounded pool in names.go and the next generated agent can be its namesake —
// landing in the per-instance namespace and ServiceAccount NAMED after the dead
// one. Destroy can leave objects behind (a partial teardown that keeps going, a
// stranger's object it refuses to delete), and anything bound to that name out
// of band — a hand-made RoleBinding naming the ServiceAccount, say — would pass
// to the namesake silently. See migration 0002 for the trigger that fills the
// ledger this reads.
//
// ⚠ THE LEDGER IS ONLY EVER READ HERE. Nothing refuses an INSERT of a retired
// name, deliberately (migration 0002 says why: `chief` is provisioned with a
// hand-set name and a refusal would make re-provisioning it impossible). So this
// closes the AUTO-GENERATED path and no other.
//
// 🔴 THIS SELECT RUNS AS THE CONNECTING ROLE, WHICH IS WHY 0002 GRANTS SELECT ON
// THE LEDGER. The write side is a SECURITY DEFINER trigger and needs no grant;
// this side is ordinary application SQL and cannot be made to run as anyone
// else. `CREATE TABLE` grants nothing to anyone but the owner, so a deployment
// whose migrating role is not its connecting role got
// `permission denied for table agent_retired_names` (42501) here — on EVERY
// auto-named agent creation, since BuildUniqueAgentName asks nothing else.
// TestANonOwnerRoleCanBothRetireANameAndReadTheLedger pins both halves together;
// each passes alone while the pair is broken.
//
// 🔴 IT ASKS A SECURITY DEFINER FUNCTION, NOT THE TABLE (accounts PR 3a). An
// agent name is ONE GLOBAL NAMESPACE — it becomes a Kubernetes namespace — but
// under row-level security a plain SELECT on agents sees only the caller's own
// agents, so user B would be told user A's agent's name is free and fail later
// on the UNIQUE index (or, for a retired name, not at all). Migration 0007's
// muster_agent_name_taken reads every user's names and returns ONLY the
// boolean; it is the same two EXISTS clauses this method used to run.
func (s *PGStore) NameExists(ctx context.Context, name string) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT public.muster_agent_name_taken($1)`, name).Scan(&exists)
	return exists, err
}

func (s *PGStore) UpdateStatus(ctx context.Context, id int64, status, lastOutput, errMsg string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET status=$2, last_output=$3, error_message=$4, updated_at=now() WHERE id=$1`,
		id, status, lastOutput, errMsg)
	return err
}

func (s *PGStore) SetModel(ctx context.Context, id int64, model string) (Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx,
		`UPDATE agents SET model=$2, updated_at=now() WHERE id=$1 RETURNING `+agentCols, id, model))
}

// MoveHostRow moves HOST ROW id from host from to host to (the chief on a host
// chosen again on another machine: internal/api chief_host.go), reporting
// whether it moved. Only a row that runs on from now, and only to another
// host: a provisioned row (runs_on_host '') never becomes a host row here, and
// a row already moved by a racing request is not moved again. The table's
// CHECK keeps the shape; row-level security, the owner.
func (s *PGStore) MoveHostRow(ctx context.Context, id int64, from, to string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE agents SET runs_on_host=$3, updated_at=now()
		WHERE id=$1 AND runs_on_host=$2 AND $2 <> '' AND $3 <> ''`, id, from, to)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// ErrSwapGone is SwapForHostRow's refusal of a row that is no longer the
// provisioned row it named (gone, moved to a host already, or another
// owner's or name's).
var ErrSwapGone = errors.New("agents: the row to swap is no longer that provisioned agent")

// SwapForHostRow replaces the PROVISIONED row id with host row a, in ONE
// transaction: the delete of id (only while it is a's name and owner and runs
// on no host) and the insert of a (which must run on a host) commit together
// or not at all (three components PR 5c: the chief moved from its container to
// a machine). So a reader sees the old row or the new one, never both and
// never neither, and a failed insert keeps the old row. The old row's children
// go with it (its chat history, its secrets), as with Delete.
func (s *PGStore) SwapForHostRow(ctx context.Context, id int64, a Agent) (Agent, error) {
	if a.RunsOnHost == "" {
		return Agent{}, errors.New("agents: SwapForHostRow inserts a host row; this one runs on no host")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Agent{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `DELETE FROM agents WHERE id=$1 AND name=$2 AND owner_id=$3 AND runs_on_host=''`, id, a.Name, a.OwnerID)
	if err != nil {
		return Agent{}, err
	}
	if tag.RowsAffected() != 1 {
		return Agent{}, ErrSwapGone
	}
	got, err := NewPGTx(tx).Create(ctx, a)
	if err != nil {
		return Agent{}, err
	}
	return got, tx.Commit(ctx)
}

// DeleteHostRow deletes row id ONLY while it runs on a host (a host officer
// instance's, or a host chief's), reporting whether it did: the one delete of
// a host chief's row, which no provisioner removes (three components PR 5c:
// the chief back from a machine to a pod).
func (s *PGStore) DeleteHostRow(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM agents WHERE id=$1 AND runs_on_host <> ''`, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SetDisplayName updates an agent's display name — the person's own name for it,
// so its source becomes NameManual (migration 0090), which nothing automatic
// overwrites. A blank name falls back to the agent's immutable slug (the `name`
// column), source NameDefault, so the card is never label-less and the auto name
// may head it again.
func (s *PGStore) SetDisplayName(ctx context.Context, id int64, name string) (Agent, error) {
	return scanAgent(s.pool.QueryRow(ctx,
		`UPDATE agents SET display_name=COALESCE(NULLIF($2,''), name),
			display_name_source=CASE WHEN $2 = '' THEN 'default' ELSE 'manual' END, display_name_at=now(), updated_at=now()
		 WHERE id=$1 RETURNING `+agentCols, id, name))
}

// SetHooksToken stores agent id's muster identity in agent_secrets, and —
// DUAL-WRITTEN for rollback, until a later migration drops the column one
// release after 0128 — in agents.hooks_token, which an older image still reads.
// One statement, so the two cannot disagree.
//
// 🔴 FOR A TEAM OWNER THE OLD COLUMN STAYS '' (migration 0131's
// agents_team_no_secret trigger forces it, whatever this statement writes):
// agents is shared with the team's members since 0131, so only a person's
// agent is dual-written. pgstore_team_secrets_test.go pins it.
func (s *PGStore) SetHooksToken(ctx context.Context, id int64, token string) error {
	_, err := s.pool.Exec(ctx, `WITH a AS (
			UPDATE agents SET hooks_token=$2, updated_at=now() WHERE id=$1 RETURNING id, owner_id
		)
		INSERT INTO agent_secrets (agent_id, owner_id, hooks_token) SELECT id, owner_id, $2 FROM a
		ON CONFLICT (agent_id) DO UPDATE SET hooks_token = EXCLUDED.hooks_token`, id, token)
	return err
}

// FoldResult is what FoldIntoPendingNote did.
type FoldResult int

const (
	// FoldNotOwed: the first message is no longer owed (stamped, or none);
	// nothing was written and the caller delivers another way.
	FoldNotOwed FoldResult = iota
	// FoldAdded: the text was folded in.
	FoldAdded
	// FoldOverLimit: the text was NOT added — the first message is at its
	// size bound; it says so (the over line, once). The text was not delivered.
	FoldOverLimit
)

// jsonLen is s's length once JSON-encoded as a string, by encoding/json (what
// the turn's request body uses): `<`, `>` and `&` become six bytes, a quote,
// a backslash and a newline two.
func jsonLen(s string) int {
	b, err := json.Marshal(s)
	if err != nil {
		return 6 * len(s) // worst case; Marshal of a string does not fail
	}
	return len(b) - 2
}

// FoldIntoPendingNote is AppendPendingNote for a message folded into an owed
// first turn by someone other than its author (a forward): text goes BEFORE
// last when the note ends with it (muster's rules stay the last word), else at
// the end. 🔴 THE BOUND IS ON THE ENCODED SIZE: maxBytes is compared with the
// note's JSON-encoded length (jsonLen), because the runtime's read limit
// applies to the encoded request, and an HTML-heavy text grows up to six-fold.
// Past it the text is not added and over is (once): FoldOverLimit.
func (s *PGStore) FoldIntoPendingNote(ctx context.Context, id int64, text, last string, maxBytes int, over string) (FoldResult, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return FoldNotOwed, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var note string
	if err := tx.QueryRow(ctx, `SELECT pending_note FROM agents
		WHERE id = $1 AND NOT kicked_off AND pending_note <> '' FOR UPDATE`, id).Scan(&note); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return FoldNotOwed, nil
		}
		return FoldNotOwed, err
	}
	add, res := text, FoldAdded
	if jsonLen(note)+jsonLen(text) > maxBytes {
		if strings.Contains(note, over) {
			return FoldOverLimit, tx.Commit(ctx) // already says so
		}
		add, res = over, FoldOverLimit
	}
	if last != "" && strings.HasSuffix(note, last) {
		note = strings.TrimSuffix(note, last) + add + last
	} else {
		note += add
	}
	if _, err := tx.Exec(ctx, `UPDATE agents SET pending_note = $2 WHERE id = $1`, id, note); err != nil {
		return FoldNotOwed, err
	}
	return res, tx.Commit(ctx)
}

// SetGatewaySecret stores agent id's turn credential, dual-written as
// SetHooksToken's is.
//
// 🔴 FOR A TEAM OWNER THE OLD COLUMN STAYS '' (migration 0131's
// agents_team_no_secret trigger forces it, whatever this statement writes):
// agents is shared with the team's members since 0131, so only a person's
// agent is dual-written. pgstore_team_secrets_test.go pins it.
func (s *PGStore) SetGatewaySecret(ctx context.Context, id int64, secret string) error {
	_, err := s.pool.Exec(ctx, `WITH a AS (
			UPDATE agents SET gateway_secret=$2, updated_at=now() WHERE id=$1 RETURNING id, owner_id
		)
		INSERT INTO agent_secrets (agent_id, owner_id, gateway_secret) SELECT id, owner_id, $2 FROM a
		ON CONFLICT (agent_id) DO UPDATE SET gateway_secret = EXCLUDED.gateway_secret`, id, secret)
	return err
}

// CredentialsWriter is the store write a credential ROTATION takes
// (agentprovision.Adapter.RotateCredentials): agent id's hooks token and turn
// credential together, in ONE transaction. Asserted, not on Store, for
// RebindCCAccount's reason: one caller, and every fake of Store would need it.
type CredentialsWriter interface {
	// SetCredentials stores hooksToken and — when gatewaySecret is not "" —
	// gatewaySecret, each as SetHooksToken / SetGatewaySecret stores it.
	// Neither changes unless both do.
	SetCredentials(ctx context.Context, id int64, hooksToken, gatewaySecret string) error
}

// SetCredentials is CredentialsWriter's write: SetHooksToken's statement and
// SetGatewaySecret's, in ONE transaction, so a failure of either leaves the
// agent on its old credentials — never on a new token and an old turn
// credential. A gatewaySecret of "" leaves the turn credential as it is (a
// gateway agent has none to rotate). 0131's trigger blanks a team agent's
// legacy columns on both statements, as on the single writes.
func (s *PGStore) SetCredentials(ctx context.Context, id int64, hooksToken, gatewaySecret string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	in := &PGStore{pool: tx}
	if err := in.SetHooksToken(ctx, id, hooksToken); err != nil {
		return err
	}
	if gatewaySecret != "" {
		if err := in.SetGatewaySecret(ctx, id, gatewaySecret); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// RebindCCAccount moves claude-code agent id from Claude account from to
// account to, and reports whether it did. It is the ACCOUNT FAILOVER's one
// write (internal/ccfailover, through agentprovision.Adapter.Rebind), and not
// on the Store interface for RearmKickoff's reason.
//
// 🔴 CONDITIONAL ON from, SO A REBIND IS IDEMPOTENT ON (agent, from). Two turns
// on one agent hitting the limit at once — in this process or another — both
// ask to move it off from; the first moves it, and the second matches no row
// (false) instead of moving it again. Migration 0066's trigger refuses this
// UPDATE unless the transaction set muster.cc_account_rebind, which only this
// statement does.
func (s *PGStore) RebindCCAccount(ctx context.Context, id int64, from, to string) (bool, error) {
	if from == "" || to == "" || from == to {
		return false, fmt.Errorf("agents: rebind agent %d: from %q to %q is not a move between two accounts", id, from, to)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT set_config('muster.cc_account_rebind', 'on', true)`); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `UPDATE agents SET cc_account=$3, updated_at=now()
		WHERE id=$1 AND cc_account=$2 AND kind='claude-code'`, id, from, to)
	if err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// AppendPendingNote appends text to agent id's first message while that
// message is still owed — not kicked off, and non-empty — and reports whether
// it did. The kickoff re-reads the note AFTER stamping kicked_off
// (agentkickoff.deliver), so an append either lands before the stamp and rides
// the first turn, or is refused (false) and the caller delivers another way.
// updated_at is left alone: an append is not the agent's activity, and the
// kickoff's dwell bound reads it.
func (s *PGStore) AppendPendingNote(ctx context.Context, id int64, text string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE agents SET pending_note = pending_note || $2
		WHERE id = $1 AND NOT kicked_off AND pending_note <> ''`, id, text)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RearmKickoff makes agent id owe a NEW first turn: note becomes its pending
// note and every kickoff marker is reset, so the kickoff deliverer
// (internal/agentkickoff) hands note to the agent once its instance is ready —
// the same path, claim and bookkeeping as a dispatch's first turn.
//
// 🔴 ITS ONE CALLER IS THE OFFICER RUNTIME waking a stopped instance
// (internal/api's officer fleet). agentkickoff deliberately never re-sends a
// delivered note by itself ("deciding to re-send a task is a different,
// costlier decision … not taken here by omission"); this method is that
// decision, taken explicitly, for an agent whose every wake IS a new session
// of work. It is not on the Store interface for that reason: a caller has to
// name *PGStore (or a test fake) to reach it.
func (s *PGStore) RearmKickoff(ctx context.Context, id int64, note string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET pending_note=$2, kicked_off=false,
		kickoff_pod='', kickoff_restarts=0, kickoff_attempts=0, kickoff_error='', updated_at=now()
		WHERE id=$1`, id, note)
	return err
}

func (s *PGStore) SetKickedOff(ctx context.Context, id int64, v bool) error {
	// The wait markers are cleared by the stamp itself (see Store.SetKickedOff).
	_, err := s.pool.Exec(ctx, `UPDATE agents SET kicked_off=$2,
		kickoff_error = CASE WHEN $2 AND (starts_with(kickoff_error, $3) OR starts_with(kickoff_error, $4))
			THEN '' ELSE kickoff_error END,
		updated_at=now() WHERE id=$1`, id, v, KickoffAwaitingGrantReason, KickoffAwaitingCloneReason)
	return err
}

// RecordKickoffDelivery stamps the recipient pod + restart count, burns one unit
// of the re-send budget, and clears the previous send error. updated_at is
// deliberately bumped: this IS a state transition worth showing as activity.
func (s *PGStore) RecordKickoffDelivery(ctx context.Context, id int64, pod string, restarts int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_pod=$2, kickoff_restarts=$3,
		       kickoff_attempts=kickoff_attempts+1, kickoff_error='', updated_at=now()
		 WHERE id=$1`, id, pod, restarts)
	return err
}

// SetKickoffError records a kickoff send failure. It touches neither status nor
// updated_at — the status verdict belongs to the reconciler.
//
// 🔴 updated_at IS DELIBERATELY NOT BUMPED, AND THIS WAS A LATENT DEFECT UNTIL A
// DELIVERER DROVE THE DECISION TABLE. agents.DecideReconcile bounds the
// ActionRetryKickoff branch ONLY by `now − updated_at > ProvisioningStuckTimeout`,
// so a write here that bumped it reset that clock on every failed retry and made
// ActionError unreachable — an agent whose send failed every tick stayed in
// `provisioning` for ever. A failed send is evidence, not activity.
// RecordKickoffDelivery still bumps it: a delivery IS a transition. Pinned by
// TestSetKickoffErrorDoesNotMoveTheDwellClock (and, behaviourally, by
// internal/agentkickoff's dwell-boundary test against this store).
func (s *PGStore) SetKickoffError(ctx context.Context, id int64, msg string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET kickoff_error=$2 WHERE id=$1`, id, msg)
	return err
}

// ClearKickoffFailure erases a stale first-turn failure once a later turn on the
// agent completed (see the Store contract). At-most-once kickoff is untouched:
// kicked_off and kickoff_attempts are not written, so nothing is re-sent.
//
// 🔴 updated_at IS DELIBERATELY NOT BUMPED, for the same reason SetKickoffError
// does not bump it. The dwell clock (agents.DecideReconcile's ActionRetryKickoff
// bound, MarkKickoffStuck's equality) is read only for OWED rows, which the
// `kicked_off` conjunct already excludes — so bumping could not help there and
// could only disturb a row it was never meant to touch. Erasing stale evidence is
// not a transition; the turn that justified it already moved the agent's order
// through its transcript message.
//
// ⚠ THE `kicked_off` CONJUNCT IS LOAD-BEARING: on a row that is NOT kicked off,
// kickoff_error is the checkout-wait marker (WaitedForCheckout) or a
// not-delivered record, and an operator chat turn to such an agent must not erase
// either. Pinned by TestClearKickoffFailureLeavesAnOwedRowAlone.
//
// 🔴 A RESEND-SAFE CAUSE IS KEPT (operator decision). A first turn whose recorded
// cause PROVES the task was never delivered — [KickoffResendSafe]: the
// never-connected, not-accepted and busy prefixes — keeps its badge and its
// "safe to re-send" remedy after a later turn completes, because that later turn
// did not carry the task and the operator still owes the re-send. Only causes
// under which the task may have arrived (timeout, shutdown, transport error,
// empty reply, unrecognised text) are cleared. The three prefixes are the SAME
// constants KickoffResendSafe reads, passed as parameters, so the SQL cannot drift
// from it. Pinned by TestClearKickoffFailureKeepsAResendSafeCause.
func (s *PGStore) ClearKickoffFailure(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET kickoff_error=''
		WHERE id=$1 AND kicked_off AND kickoff_error<>''
		  AND NOT starts_with(kickoff_error, $2)
		  AND NOT starts_with(kickoff_error, $3)
		  AND NOT starts_with(kickoff_error, $4)`,
		id, KickoffNeverConnectedReason, KickoffNotAcceptedReason, KickoffBusyReason)
	return err
}

// MarkKickoffStuck is the conditional `error` write for an owed row the deliverer
// judged stuck (see the Store contract). updated_at is compared for EQUALITY with
// the value the caller read: every writer that moves the row on (UpdateStatus,
// SetKickedOff, RecordKickoffDelivery) bumps it, and SetKickoffError, which a
// failed retry writes every tick, deliberately does not.
//
// ⚠ THERE IS NO `NOT kicked_off` CONJUNCT, AND THAT IS NOT AN OMISSION. The caller
// only judges rows it read with kicked_off=f, and the only writer of kicked_off
// (SetKickedOff) bumps updated_at, so the equality already refuses a stamped row; a
// second conjunct could not change any outcome and no test could fail without it.
// The claim conjunct is separate because ClaimKickoff deliberately does NOT bump
// updated_at.
func (s *PGStore) MarkKickoffStuck(ctx context.Context, id int64, seenUpdatedAt time.Time, errMsg string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET status=$2, last_output='', error_message=$3, updated_at=now()
		 WHERE id=$1
		   AND updated_at=$4
		   AND (kickoff_claim_expires_at IS NULL OR kickoff_claim_expires_at <= now())`,
		id, StatusError, errMsg, seenUpdatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// MarkRunning promotes a provisioning row the caller saw at seenUpdatedAt to
// running (see the Store contract). updated_at is bumped: this IS a status
// transition, and it is what moves agents.LastActivity for the sidebar's order.
func (s *PGStore) MarkRunning(ctx context.Context, id int64, seenUpdatedAt time.Time) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET status=$2, error_message='', updated_at=now()
		 WHERE id=$1
		   AND status=$3
		   AND updated_at=$4`,
		id, StatusRunning, StatusProvisioning, seenUpdatedAt)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ClearKickoffDelivery drops the recipient stamp (see the Store contract). The
// attempt counter and the last send error are left alone — they are history.
func (s *PGStore) ClearKickoffDelivery(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE agents SET kickoff_pod='', kickoff_restarts=0, updated_at=now() WHERE id=$1`, id)
	return err
}

// ClaimKickoff takes the agent's cross-process kickoff claim (see the Store
// contract; the columns are in internal/db/migrations/0001_init.sql). One atomic
// conditional UPDATE: it wins iff the
// claim is unheld (NULL) or already expired, and holds NO connection afterwards
// — which is the whole reason this is a row and not pg_try_advisory_lock (a
// session lock would pin one of the pool's connections — db.DefaultMaxConns,
// 8, unless DATABASE_URL sets pool_max_conns — for up to KickoffWorkTimeout).
//
// `now()` is Postgres's clock on BOTH sides of the comparison, so two pods with
// skewed system clocks still agree about whether a claim has expired.
//
// updated_at is deliberately NOT bumped: a claim is bookkeeping about who is
// working, not a state transition worth surfacing as agent activity (and the
// renew ticker would otherwise make every long kickoff look continuously busy).
func (s *PGStore) ClaimKickoff(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_claim_owner=$2, kickoff_claim_expires_at=now()+make_interval(secs => $3)
		 WHERE id=$1
		   AND (kickoff_claim_expires_at IS NULL OR kickoff_claim_expires_at <= now())`,
		id, owner, ttl.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ClaimKickoffForDelivery is ClaimKickoff that also loses while an owner turn
// is in flight (see the Store contract): one atomic UPDATE, the owner-turn
// conjunct being ownerTurnLive — the predicate OwnerTurnInFlight reads — so
// the claim and the marker are judged on one row, at one instant, by one clock.
// It loses too while the agent sleeps or is being put to sleep (sleep.go).
func (s *PGStore) ClaimKickoffForDelivery(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_claim_owner=$2, kickoff_claim_expires_at=now()+make_interval(secs => $3)
		 WHERE id=$1
		   AND asleep_at IS NULL
		   AND (kickoff_claim_expires_at IS NULL OR kickoff_claim_expires_at <= now())
		   AND NOT (`+ownerTurnLive+`)`,
		id, owner, ttl.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// RenewKickoffClaim extends this owner's claim (see the Store contract). The
// owner predicate is load-bearing: without it a process whose TTL lapsed would
// stamp over the claim another pod legitimately took, and two kickoffs would run.
func (s *PGStore) RenewKickoffClaim(ctx context.Context, id int64, owner string, ttl time.Duration) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_claim_expires_at=now()+make_interval(secs => $3)
		 WHERE id=$1 AND kickoff_claim_owner=$2`,
		id, owner, ttl.Seconds())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ReleaseKickoffClaim clears this owner's claim (see the Store contract). Same
// owner predicate, same reason: releasing someone else's claim would hand a
// third process a green light while the second is still working.
func (s *PGStore) ReleaseKickoffClaim(ctx context.Context, id int64, owner string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_claim_owner='', kickoff_claim_expires_at=NULL
		 WHERE id=$1 AND kickoff_claim_owner=$2`, id, owner)
	return err
}

// KickoffClaimHolder reads who holds the agent's claim (see the Store
// contract): "" when unheld or expired — by Postgres's clock, as ClaimKickoff
// judges it — and for a row that does not exist.
func (s *PGStore) KickoffClaimHolder(ctx context.Context, id int64) (string, error) {
	var owner string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(kickoff_claim_owner, '') FROM agents
		 WHERE id=$1 AND kickoff_claim_expires_at > now()`, id).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

// ClearKickoffClaimsByOwnerPrefix clears claims whose owner begins with prefix
// (see the Store contract). An empty prefix is REFUSED rather than treated as
// "match everything": `LIKE '%'` would clear every live peer pod's claim.
//
// The prefix is escaped for LIKE, so a hostname containing % or _ (legal in a
// container hostname override) cannot widen the match.
func (s *PGStore) ClearKickoffClaimsByOwnerPrefix(ctx context.Context, prefix string) (int64, error) {
	if prefix == "" {
		return 0, errors.New("clear kickoff claims: empty owner prefix would clear every pod's claims")
	}
	esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents
		   SET kickoff_claim_owner='', kickoff_claim_expires_at=NULL
		 WHERE kickoff_claim_owner LIKE $1 || '%'`, esc)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s *PGStore) Delete(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM agents WHERE id=$1`, id)
	return err
}

const sessionCols = `id, agent_id, session_key, title, created_at, updated_at, read_at, runtime, model, is_default, archived_at`

func scanSession(row interface {
	Scan(dest ...any) error
}) (ChatSession, error) {
	var c ChatSession
	err := row.Scan(&c.ID, &c.AgentID, &c.SessionKey, &c.Title, &c.CreatedAt, &c.UpdatedAt, &c.ReadAt, &c.Runtime, &c.Model, &c.IsDefault, &c.ArchivedAt)
	return c, err
}

// legacySessionKey is the pre-multi-session fixed gateway key. A pre-sessions
// agent's first auto-created session reuses it so its existing gateway context
// carries over; brand-new sessions get unique keys via newSessionKey.
func legacySessionKey(agentName string) string { return "agent:" + agentName + ":webchat" }

// newSessionKey is a fresh, unique gateway session key for a new conversation.
func newSessionKey(agentName string) string {
	return fmt.Sprintf("agent:%s:webchat:%d", agentName, time.Now().UnixNano())
}

func (s *PGStore) CreateSession(ctx context.Context, agentID int64, agentName string) (ChatSession, error) {
	return scanSession(s.pool.QueryRow(ctx, `
		INSERT INTO chat_sessions (agent_id, owner_id, session_key, title) VALUES ($1, `+ownerOfAgent+`, $2, '')
		RETURNING `+sessionCols, agentID, newSessionKey(agentName)))
}

func (s *PGStore) ListSessions(ctx context.Context, agentID int64) ([]ChatSession, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+sessionCols+` FROM chat_sessions WHERE agent_id=$1 ORDER BY updated_at DESC, id DESC`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChatSession, 0)
	for rows.Next() {
		c, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// searchSnippetLateral picks the NEWEST matching text row of session s and
// cuts the excerpt in SQL (see SearchSnippetRadius): $2 the query, $3 its
// %pattern%, $4/$5 the radius and length. One copy, used by both reads.
const searchSnippetLateral = `
		LEFT JOIN LATERAL (
			SELECT substring(
			           cm.content
			           FROM greatest(1, position(lower($2) IN lower(cm.content)) - $4::int)
			           FOR $5::int
			       ) AS snippet
			FROM chat_messages cm
			WHERE cm.session_id = s.id
			  AND cm.kind = 'text'
			  AND cm.content ILIKE $3 ESCAPE '\'
			ORDER BY cm.created_at DESC, cm.id DESC
			LIMIT 1
		) m ON TRUE`

// searchRankedTitlesSQL is the RANKED read: the sessions whose TITLE starts
// with the query ($7, rank 0) or has a word that does ($8, rank 1), best then
// newest, at most $6 — and only those $6 have their messages read (the
// snippet's lateral runs over the bounded candidates, not every session).
//
// 🔴 ONE RANKED SCAN OVER TITLE-OR-BODY WAS A REGRESSION, MEASURED. Ordering the
// whole title-or-body match set by rank made Postgres evaluate the message
// lateral for EVERY session of the agent before the LIMIT could apply. Measured
// with EXPLAIN ANALYZE at 3000 sessions × 20 messages: that shape took 52–60 ms
// warm (947 ms cold); this read 2.2–2.5 ms, one recent batch 1.5–2.2 ms. (An
// earlier comment here said "~1.8 ms → ~200 ms"; that run was not reproduced,
// and these are the figures the commit quotes.) This read touches only the
// agent's session titles before its LIMIT. TestSearchSessionsReadsABoundedNumberOfMessageSets
// counts the sessions' messages each read looked at, on the plan the test
// server chose.
const searchRankedTitlesSQL = `
		WITH cand AS (
			SELECT s.id, s.agent_id, s.session_key, s.title, s.created_at, s.updated_at, s.read_at,
		       s.runtime, s.model, s.is_default, s.archived_at,
			       CASE WHEN s.title ILIKE $7 ESCAPE '\' THEN 0 ELSE 1 END AS rank
			FROM chat_sessions s
			WHERE s.agent_id = $1
			  AND s.title ILIKE $3 ESCAPE '\'
			  AND (s.title ILIKE $7 ESCAPE '\' OR s.title ~* $8)
			ORDER BY rank, s.updated_at DESC, s.id DESC
			LIMIT $6
		)
		SELECT s.id, s.agent_id, s.session_key, s.title, s.created_at, s.updated_at, s.read_at,
		       s.runtime, s.model, s.is_default, s.archived_at,
		       COALESCE(m.snippet, '') AS snippet
		FROM cand s` + searchSnippetLateral + `
		ORDER BY s.rank, s.updated_at DESC, s.id DESC`

// searchRecentSQL is the RECENT read: ONE BATCH of the agent's sessions,
// newest first, after the keyset cursor ($6 updated_at, $7 id; NULL for the
// first), at most $8 of them — each with its snippet and whether it matches
// (title or a text message). SearchSessions walks batches until it has its limit of
// matches or the sessions run out.
//
// THE BATCH'S LIMIT IS INSIDE THE SUBQUERY. The query's original
// single-statement shape (title-or-body, ORDER BY updated_at, LIMIT) stops
// early only when the planner walks idx_chat_sessions_agent; in one full
// package run it was MEASURED to choose a sequential scan and a sort instead
// and read all 1000 sessions' messages for a limit of 10. With the LIMIT in
// the subquery the lateral is written over at most $8 rows.
// ⚠ WHAT THE GUARD PROVES IS NARROWER: TestSearchSessionsReadsABoundedNumberOfMessageSets
// counts the loops on the plan its server chose for this fixture, and on PG16
// that plan is bounded for BOTH shapes — it does not pin the subquery's LIMIT as
// the reason, nor the bound under another plan. TestSearchSessionsIsTheTwoBoundedReads
// pins only that these are the statements SearchSessions sends.
const searchRecentSQL = `
		SELECT s.id, s.agent_id, s.session_key, s.title, s.created_at, s.updated_at, s.read_at,
		       s.runtime, s.model, s.is_default, s.archived_at,
		       COALESCE(m.snippet, '') AS snippet,
		       (s.title ILIKE $3 ESCAPE '\' OR m.snippet IS NOT NULL) AS matched
		FROM (
			SELECT id, agent_id, session_key, title, created_at, updated_at, read_at, runtime, model, is_default, archived_at
			FROM chat_sessions
			WHERE agent_id = $1
			  AND ($6::timestamptz IS NULL OR (updated_at, id) < ($6::timestamptz, $7::bigint))
			ORDER BY updated_at DESC, id DESC
			LIMIT $8
		) s` + searchSnippetLateral + `
		ORDER BY s.updated_at DESC, s.id DESC`

// searchRecentBatch is how many sessions the FIRST recent read looks at;
// nextRecentBatch is the next read's, doubling up to searchRecentMaxBatch.
//
// 🔴 GEOMETRIC, BECAUSE A SEARCH THAT FINDS FEW OR NOTHING READS EVERY SESSION.
// With fewer matches than the limit the walk only stops when the sessions run
// out, so its WORK is the agent's whole history whatever the batch — the same
// as main's single query, which also read every session's messages for such a
// search. What the batch size decides is the ROUND TRIPS: a fixed 2×limit was
// 30 of them at 3000 sessions (measured 114–144 ms for no match vs main's
// 60–72 ms). Doubling makes it logarithmic (5 at 3000 for limit 50), while a
// search that fills its limit early still stops after the first small read.
func searchRecentBatch(limit int) int { return 2 * limit }

const searchRecentMaxBatch = 3200

func nextRecentBatch(b int) int {
	if b*2 > searchRecentMaxBatch {
		return searchRecentMaxBatch
	}
	return b * 2
}

// SearchSessions implements Store.
//
// 🔴 A PLAIN ILIKE AND NO INDEX, AND THE DECISION IS MEASURED RATHER THAN
// ASSUMED. On the deployment this was extracted from: chat_messages held 34 rows
// in total (12 of them kind='text'), and the whole relation — table plus its two
// indexes — was 248 kB. A sequential scan of 248 kB is sub-millisecond, so an
// index here would be pure cost. pg_trgm IS available on that server (1.6,
// uninstalled) should the table ever grow enough to need one, but installing it
// means CREATE EXTENSION in a migration, which is a privilege a managed Postgres
// can refuse — so it is a deliberate later decision, not a default.
//
// ⚠ THE FIGURE TO RE-MEASURE BEFORE ADDING ONE IS THE kind='text' ROW COUNT,
// not the total: the scan this query does is already restricted to those rows by
// the subquery's predicate.
func (s *PGStore) SearchSessions(ctx context.Context, agentID int64, q string, limit int) ([]SessionMatch, error) {
	q = strings.TrimSpace(q)
	if q == "" || limit <= 0 {
		return []SessionMatch{}, nil
	}
	if limit > SearchSessionsMaxLimit {
		limit = SearchSessionsMaxLimit
	}
	pattern := "%" + db.LikeEscape(q) + "%"
	prefix := db.LikeEscape(q) + "%"
	wordStart := `(^|[^[:alnum:]])` + regexpLiteral(q)

	// TWO BOUNDED READS, NOT ONE RANKED SCAN — see searchRankedTitlesSQL. The
	// ranked read answers the title matches that rank 0 and 1, at most `limit`;
	// the recent read answers title-or-body matches newest first, at most
	// `limit`, stopping as soon as it has them (idx_chat_sessions_agent). What
	// the first did not answer is rank 2, in the second's (recency) order.
	ranked, err := s.searchRows(ctx, searchRankedTitlesSQL,
		agentID, q, pattern, SearchSnippetRadius, SearchSnippetLen, limit, prefix, wordStart)
	if err != nil {
		return nil, err
	}
	out := ranked
	if len(out) < limit {
		seen := make(map[int64]bool, len(out))
		for _, m := range out {
			seen[m.ID] = true
		}
		var after *time.Time
		var afterID int64
		batch := searchRecentBatch(limit)
		for len(out) < limit {
			rows, err := s.pool.Query(ctx, searchRecentSQL,
				agentID, q, pattern, SearchSnippetRadius, SearchSnippetLen, after, afterID, batch)
			if err != nil {
				return nil, err
			}
			n := 0
			for rows.Next() {
				var m SessionMatch
				var matched bool
				if err := rows.Scan(&m.ID, &m.AgentID, &m.SessionKey, &m.Title,
					&m.CreatedAt, &m.UpdatedAt, &m.ReadAt, &m.Runtime, &m.Model, &m.IsDefault, &m.ArchivedAt, &m.Snippet, &matched); err != nil {
					rows.Close()
					return nil, err
				}
				n++
				at := m.UpdatedAt
				after, afterID = &at, m.ID
				if matched && !seen[m.ID] && len(out) < limit {
					m.Snippet = strings.Join(strings.Fields(m.Snippet), " ")
					seen[m.ID] = true
					out = append(out, m)
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			if n < batch {
				break // the sessions ran out
			}
			batch = nextRecentBatch(batch)
		}
	}
	return out, nil
}

// searchRows runs one of the two search reads and scans its rows.
func (s *PGStore) searchRows(ctx context.Context, query string, args ...any) ([]SessionMatch, error) {
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]SessionMatch, 0)
	for rows.Next() {
		var m SessionMatch
		if err := rows.Scan(&m.ID, &m.AgentID, &m.SessionKey, &m.Title,
			&m.CreatedAt, &m.UpdatedAt, &m.ReadAt, &m.Runtime, &m.Model, &m.IsDefault, &m.ArchivedAt, &m.Snippet); err != nil {
			return nil, err
		}
		m.Snippet = strings.Join(strings.Fields(m.Snippet), " ")
		out = append(out, m)
	}
	return out, rows.Err()
}

// regexpLiteral is q as a Postgres regular expression that matches q itself:
// every character that is not a letter or a digit is backslash-escaped.
//
// ⚠ ONLY THOSE. In an ARE a backslash before a letter or digit is an escape of
// its own (\d, \w, \1), so escaping everything would turn "d" into a digit
// class; a backslash before anything else is that character, literally.
func regexpLiteral(q string) string {
	var b strings.Builder
	for _, r := range q {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// SetSessionTitle names chat session sessionID title (cut to the title
// column's bound), as the caller's principal: a session that is not theirs is
// pgx.ErrNoRows. The chief's Fleet side chat is named so (internal/api
// fleet_digest.go); a session's title is otherwise its first message's.
func (s *PGStore) SetSessionTitle(ctx context.Context, sessionID int64, title string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE chat_sessions SET title = left($2, 200) WHERE id = $1`, sessionID, title)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return pgx.ErrNoRows
	}
	return nil
}

func (s *PGStore) GetSession(ctx context.Context, sessionID int64) (ChatSession, error) {
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM chat_sessions WHERE id=$1`, sessionID))
}

// latestSessionOrder is what "an agent's latest session" means: the order
// LatestOrCreateSession takes its first row in (the session a bare
// GET /agents/{name} redirects to) and LatestSessionIDs takes each agent's first
// row in (the session an in-app link names, ui.AgentSessionHref). ONE spelling,
// so a link can never name a different session than the redirect would pick.
const latestSessionOrder = `updated_at DESC, id DESC`

// LatestSessionIDs returns, per requested agent id, the id of the session
// LatestOrCreateSession would return for it, in ONE query, WITHOUT creating
// anything: an agent with no session is absent from the map (its link stays the
// bare page, whose handler creates one). It exists so a list of agent links can
// name each agent's canonical ?session= URL instead of paying the bare URL's 303.
func (s *PGStore) LatestSessionIDs(ctx context.Context, ids []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT DISTINCT ON (agent_id) agent_id, id FROM chat_sessions WHERE agent_id = ANY($1) AND `+notAnOfficerChatLane("session_key")+` ORDER BY agent_id, `+latestSessionOrder, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var agentID, id int64
		if err := rows.Scan(&agentID, &id); err != nil {
			return nil, err
		}
		out[agentID] = id
	}
	return out, rows.Err()
}

// LatestOrCreateSession returns the agent's most-recently-updated session, or
// creates one. The created session uses the LEGACY key (so a pre-sessions agent
// keeps its gateway context) — the legacy key is UNIQUE, so a second call after
// one exists takes the latest branch and never collides. An officer chat lane
// is never its answer (notAnOfficerChatLane).
func (s *PGStore) LatestOrCreateSession(ctx context.Context, agentID int64, agentName string) (ChatSession, error) {
	latest := func() (ChatSession, error) {
		return scanSession(s.pool.QueryRow(ctx,
			`SELECT `+sessionCols+` FROM chat_sessions WHERE agent_id=$1 AND `+notAnOfficerChatLane("session_key")+` ORDER BY `+latestSessionOrder+` LIMIT 1`, agentID))
	}
	c, err := latest()
	if err == nil {
		return c, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return ChatSession{}, err
	}
	// Two first calls at once: the second's INSERT meets the first's row
	// under the same (unique) legacy key, inserts nothing, and reads it.
	c, err = scanSession(s.pool.QueryRow(ctx, `
		INSERT INTO chat_sessions (agent_id, owner_id, session_key, title) VALUES ($1, `+ownerOfAgent+`, $2, '')
		ON CONFLICT (session_key) DO NOTHING
		RETURNING `+sessionCols, agentID, legacySessionKey(agentName)))
	if errors.Is(err, pgx.ErrNoRows) {
		return latest()
	}
	return c, err
}

// CreateSessionOn implements SessionRuntimeStore. The pair is validated here as
// well as by the caller: it is argv to a CLI (a Claude model) or a request
// header (an OpenRouter model), and the store is the last place a bad value
// could be stopped before it is written for good.
func (s *PGStore) CreateSessionOn(ctx context.Context, agentID int64, agentName, runtime, model string) (ChatSession, error) {
	model, err := ValidateSessionRuntime(runtime, model)
	if err != nil {
		return ChatSession{}, err
	}
	return scanSession(s.pool.QueryRow(ctx, `
		INSERT INTO chat_sessions (agent_id, owner_id, session_key, title, runtime, model) VALUES ($1, `+ownerOfAgent+`, $2, '', $3, $4)
		RETURNING `+sessionCols, agentID, newSessionKey(agentName), runtime, model))
}

// DefaultSession implements SessionRuntimeStore.
//
// 🔴 THE ELECTION IS THE MIGRATION'S RULE, IN ONE PLACE PER LAYER: the legacy-key
// session first, then the oldest. "Latest" would be wrong — it is whatever was
// touched last, which for a chief is usually a plugin's session — and a default
// that moved every time a message arrived would not be a default.
//
// ⚠ TWO CALLERS ELECTING AT ONCE: the partial unique index lets one UPDATE win;
// the other matches no row it may set (its WHERE re-checks that the agent still
// has no default) and falls through to the re-read, which returns the winner.
func (s *PGStore) DefaultSession(ctx context.Context, agentID int64, agentName string) (ChatSession, error) {
	read := func() (ChatSession, error) {
		return scanSession(s.pool.QueryRow(ctx,
			`SELECT `+sessionCols+` FROM chat_sessions WHERE agent_id=$1 AND is_default`, agentID))
	}
	c, err := read()
	if err == nil || !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	if _, err := s.LatestOrCreateSession(ctx, agentID, agentName); err != nil {
		return ChatSession{}, err
	}
	// 🔴 NEVER AN OFFICER CHAT LANE (notAnOfficerChatLane): a person's chat
	// with an officer, or an HQ chat's, is never an agent's primary — every
	// delivery to the agent would land in it.
	// 🔴 NEVER AN ARCHIVED SESSION (0115): the primary is never archived
	// (chat_sessions_primary_not_archived), so electing one failed the CHECK —
	// and every delivery to the agent with it, for as long as the agent had no
	// default (PR #609 round 1 F4).
	elect := func() error {
		_, err := s.pool.Exec(ctx, `
		UPDATE chat_sessions SET is_default = true
		WHERE id = (
			SELECT id FROM chat_sessions
			WHERE agent_id = $1 AND archived_at IS NULL AND `+notAnOfficerChatLane("session_key")+`
			ORDER BY (session_key = $2) DESC, created_at, id
			LIMIT 1)
		  AND NOT EXISTS (SELECT 1 FROM chat_sessions WHERE agent_id = $1 AND is_default)`,
			agentID, legacySessionKey(agentName))
		if err != nil && !isUniqueViolation(err) {
			return err
		}
		return nil
	}
	if err := elect(); err != nil {
		return ChatSession{}, err
	}
	c, err = read()
	if !errors.Is(err, pgx.ErrNoRows) {
		return c, err
	}
	// Every session is archived: a new one is the primary.
	if _, err := s.CreateSession(ctx, agentID, agentName); err != nil {
		return ChatSession{}, err
	}
	if err := elect(); err != nil {
		return ChatSession{}, err
	}
	return read()
}

// isUniqueViolation: another election set the agent's default first
// (chat_sessions_one_default).
func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && pg.ConstraintName == "chat_sessions_one_default"
}

// SetDefaultSession implements SessionRuntimeStore.
func (s *PGStore) SetDefaultSession(ctx context.Context, agentID, sessionID int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var owner int64
	if err := tx.QueryRow(ctx, `SELECT agent_id FROM chat_sessions WHERE id = $1`, sessionID).Scan(&owner); err != nil {
		return err
	}
	if owner != agentID {
		return fmt.Errorf("session %d is not agent %d's", sessionID, agentID)
	}
	if _, err := tx.Exec(ctx, `UPDATE chat_sessions SET is_default = false WHERE agent_id = $1 AND is_default AND id <> $2`, agentID, sessionID); err != nil {
		return err
	}
	// An archived session made primary is unarchived with it: the primary is never
	// archived (0115's chat_sessions_primary_not_archived).
	if _, err := tx.Exec(ctx, `UPDATE chat_sessions SET is_default = true, archived_at = NULL WHERE id = $1`, sessionID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// SessionByKey implements SessionRuntimeStore.
func (s *PGStore) SessionByKey(ctx context.Context, agentID int64, sessionKey string) (ChatSession, error) {
	return scanSession(s.pool.QueryRow(ctx,
		`SELECT `+sessionCols+` FROM chat_sessions WHERE agent_id=$1 AND session_key=$2`, agentID, sessionKey))
}

// AddChatMessage inserts a message scoped to m.SessionID, then (in the same
// best-effort follow-up) bumps the session's updated_at and names it from the
// first user message when it's still untitled.
func (s *PGStore) AddChatMessage(ctx context.Context, m ChatMessage) (ChatMessage, error) {
	if m.Kind == "" {
		m.Kind = "text"
	}
	// ON CONFLICT on 0197's index (named by its columns and predicate, so any
	// OTHER conflict is still an error): a terminal turn's user row already in
	// the session is refused, not stored.
	q := s.chatQuerier(ctx)
	stored, err := scanChatMessage(q.QueryRow(ctx, `
		INSERT INTO chat_messages (agent_id, owner_id, session_id, role, content, kind, tool_id, tool_name, tool_ok, typed_by, plugin_message_id, about, terminal_turn, tool_ms)
		VALUES ($1, `+ownerOfAgent+`, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		ON CONFLICT (session_id, terminal_turn) WHERE terminal_turn IS NOT NULL AND role = 'user' DO NOTHING
		RETURNING `+chatMessageCols,
		m.AgentID, m.SessionID, m.Role, m.Content, m.Kind, m.ToolID, m.ToolName, m.ToolOK, typedByArg(m), pluginMessageArg(m), aboutArg(m), terminalTurnArg(m), toolMSArg(m)))
	if errors.Is(err, pgx.ErrNoRows) && m.TerminalTurn != "" {
		return m, ErrTerminalTurnStored
	}
	if err != nil {
		return m, err
	}
	touch := !m.NoSessionTouch
	m = stored
	if m.SessionID != 0 && touch {
		// Bump updated_at so the session sorts most-recent-first; set the title from
		// the first user message when it's still blank (COALESCE keeps any existing
		// title, the NULLIF/'' guard only names an as-yet-untitled session).
		var title string
		if m.Role == "user" {
			title = deriveSessionTitle(m.Content)
		}
		_, _ = q.Exec(ctx, `
			UPDATE chat_sessions
			SET updated_at = now(),
			    title = CASE WHEN title = '' AND $2 <> '' THEN $2 ELSE title END
			WHERE id = $1`, m.SessionID, title)
	}
	return m, nil
}

// chatMessageCols is the column list every chat_messages read (and the insert's
// RETURNING) scans with scanChatMessage — ONE list, so a column added to the row
// (typed_by 0081, plugin_message_id 0096) cannot be read by one path and
// silently zero on another.
//
// Its last column is WrittenBeforeRelayLink: the row's created_at against 0096's
// own applied_at in schema_migrations — the moment from which every relay row
// carries plugin_message_id. 🔴 CHOSEN OVER AN ID CUTOVER the migration would
// record, because that needs a table of its own (a one-row global table beside
// the owned ones, under 0007's grants and RLSOn's ledger) to hold one number,
// while applied_at is already written, by the migrator, at exactly that
// moment, and nothing ever changes it. The read is an uncorrelated subquery
// on schema_migrations' primary key, which Postgres evaluates ONCE per
// statement (an InitPlan), so a page of messages pays one key lookup. With no
// 0096 row (never, after migrating) it is false: the text fallback is off.
const chatMessageCols = `id, agent_id, coalesce(session_id, 0), role, content, kind, tool_id, tool_name, tool_ok, created_at, coalesce(typed_by, 0), coalesce(plugin_message_id, 0), ` +
	`coalesce(created_at < (SELECT applied_at FROM schema_migrations WHERE version = ` + relayLinkMigrationVersion + `), false), coalesce(about, ''), coalesce(terminal_turn, ''), coalesce(tool_ms, 0)`

// relayLinkMigrationVersion is the migration that added
// chat_messages.plugin_message_id (0096_chat_plugin_message.sql). 🔴 RENUMBER IT
// WITH THE FILE if the migration is renumbered at merge
// (TestTheRelayCutoverNamesTheLinkMigration checks the two agree).
const relayLinkMigrationVersion = "96"

// scanChatMessage scans one row of chatMessageCols.
func scanChatMessage(row pgx.Row) (ChatMessage, error) {
	var m ChatMessage
	err := row.Scan(&m.ID, &m.AgentID, &m.SessionID, &m.Role, &m.Content, &m.Kind, &m.ToolID, &m.ToolName, &m.ToolOK, &m.CreatedAt, &m.TypedBy, &m.PluginMessageID, &m.WrittenBeforeRelayLink, &m.AboutKey, &m.TerminalTurn, &m.ToolMS)
	return m, err
}

// toolMSArg is m's tool_ms (migration 0242): NULL unless m is a tool_result
// row with a measured duration (ToolMS > 0), at most MaxToolMS — the column
// is a 32-bit INTEGER, and a clock that stepped (a host's, a transcript's)
// must never make the row's insert fail.
func toolMSArg(m ChatMessage) any {
	if m.ToolMS <= 0 || m.Kind != "tool_result" {
		return nil
	}
	return min(m.ToolMS, MaxToolMS)
}

// MaxToolMS is the longest tool time stored: a day. Past it the clock, not
// the tool, is what moved.
const MaxToolMS = int64(24 * 60 * 60 * 1000)

// aboutArg is m's about (migration 0098): NULL unless m is a USER row with a
// subject's key (only runEnteredTurn sets one, from the view's chief door).
// 🔴 An assistant row is never about anything the owner was viewing.
func aboutArg(m ChatMessage) any {
	if m.AboutKey == "" || m.Role != "user" {
		return nil
	}
	return m.AboutKey
}

// pluginMessageArg is m's plugin_message_id: NULL unless m is a USER row
// relaying a plugin message (only internal/plugins' Deliverer sets it).
func pluginMessageArg(m ChatMessage) any {
	if m.PluginMessageID <= 0 || m.Role != "user" {
		return nil
	}
	return m.PluginMessageID
}

// chatTxKey carries InChatTx's transaction to the AddChatMessage calls its
// function makes.
type chatTxKey struct{}

// chatQuerier is the transaction InChatTx put in ctx, else the pool.
func (s *PGStore) chatQuerier(ctx context.Context) interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
} {
	if tx, ok := ctx.Value(chatTxKey{}).(pgx.Tx); ok {
		return tx
	}
	return s.pool
}

// InChatTx implements ChatTxStore: every AddChatMessage fn makes with the
// context it is given runs in ONE transaction, committed when fn returns nil
// and rolled back otherwise — so a run of rows is stored whole or not at all.
func (s *PGStore) InChatTx(ctx context.Context, fn func(ctx context.Context) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(context.WithValue(ctx, chatTxKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// terminalTurnArg is m's terminal_turn (migration 0197): NULL for every row
// that is not part of a turn typed in an opencode chat's Terminal.
func terminalTurnArg(m ChatMessage) any {
	if m.TerminalTurn == "" {
		return nil
	}
	return m.TerminalTurn
}

// ErrTerminalTurnStored is AddChatMessage's refusal of a terminal turn's user
// row that session already holds (0197's unique index): the turn was
// ingested before, and nothing was written.
var ErrTerminalTurnStored = errors.New("agents: that terminal turn is already in the chat")

// LatestTerminalTurn implements TerminalTurnStore.
func (s *PGStore) LatestTerminalTurn(ctx context.Context, sessionID int64) (string, error) {
	// The newest by the ROW's order (ids ascend with insertion, and turns are
	// stored in the order ccd lists them), never by comparing opencode ids as
	// text.
	var id string
	err := s.pool.QueryRow(ctx, `SELECT terminal_turn FROM chat_messages
		WHERE session_id = $1 AND role = 'user' AND terminal_turn IS NOT NULL
		ORDER BY id DESC LIMIT 1`, sessionID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// typedByArg is m's typed_by: NULL unless m is a USER row with a typer. 🔴 An
// assistant row is never anyone's typing, whatever its caller set.
func typedByArg(m ChatMessage) any {
	if m.TypedBy <= 0 || m.Role != "user" {
		return nil
	}
	return m.TypedBy
}

// OwnerTypedChatMessages is up to limit of agentID's text USER rows that user
// by TYPED (typed_by, migration 0081), written at or after since, in every
// chat session of the agent, oldest first: the newest limit of them. The stall
// sweep reads it for the owner's Chief chat (docs/design/session-state.md,
// step 3b-1); a caller that must vouch for the whole window asks for one more
// than it shows and treats a full page as a partial read.
//
// 🔴 SCOPED TO ONE SESSION: a row typed on a session's view (about, migration
// 0098) is returned only when about is that session's key; a row with no
// about (typed in the Chief chat itself) is returned for every session. The
// filter is in the SQL, before the LIMIT, so lines typed about OTHER sessions
// can never fill the page and push this session's lines out of it.
func (s *PGStore) OwnerTypedChatMessages(ctx context.Context, agentID, by int64, about string, since time.Time, limit int) ([]ChatMessage, error) {
	if limit <= 0 || by <= 0 {
		return []ChatMessage{}, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE agent_id = $1 AND typed_by = $2 AND role = 'user' AND kind = 'text' AND created_at >= $3
			AND coalesce(about, '') IN ('', $5)
		ORDER BY id DESC LIMIT $4`, agentID, by, since, limit, about)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChatMessage, 0, limit)
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	reverseChatChronological(out)
	return out, nil
}

// TypedTurnReader reads when a person last TYPED a line into a chat session
// (chat_messages.typed_by, migration 0081: the one record that a person typed
// a line, which only the owner's chat doors write). PGStore implements it; a
// separate interface so the many Store fakes need not.
type TypedTurnReader interface {
	// LastTypedAt is the newest typed USER line of session sessionID; ok
	// false when it has none.
	LastTypedAt(ctx context.Context, sessionID int64) (at time.Time, ok bool, err error)
}

var _ TypedTurnReader = (*PGStore)(nil)

// LastTypedAt implements TypedTurnReader.
func (s *PGStore) LastTypedAt(ctx context.Context, sessionID int64) (time.Time, bool, error) {
	var at *time.Time
	if err := s.pool.QueryRow(ctx, `SELECT max(created_at) FROM chat_messages
		WHERE session_id = $1 AND role = 'user' AND typed_by IS NOT NULL`, sessionID).Scan(&at); err != nil {
		return time.Time{}, false, err
	}
	if at == nil {
		return time.Time{}, false, nil
	}
	return *at, true, nil
}

func (s *PGStore) ListChatMessages(ctx context.Context, sessionID int64) ([]ChatMessage, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE session_id=$1 ORDER BY created_at, id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChatMessage, 0)
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListRecentChatMessages returns the most recent limit messages for ONE session
// in chronological order. A limit <= 0 falls back to the full session transcript.
//
// 🔴 IT IS ONE CALL TO ListChatMessagesPage RATHER THAN A SECOND COPY OF THE SAME
// QUERY. It used to open-code `ORDER BY id DESC LIMIT $2` + reverse; the paged
// reader needs exactly that plus a cursor predicate, and two spellings of "the
// newest N rows of a session, chronological" is two places for the ordering or the
// reversal to be got wrong — with the disagreement visible only as the page render
// and the machine read describing the same conversation differently.
func (s *PGStore) ListRecentChatMessages(ctx context.Context, sessionID int64, limit int) ([]ChatMessage, error) {
	if limit <= 0 {
		return s.ListChatMessages(ctx, sessionID)
	}
	return s.ListChatMessagesPage(ctx, sessionID, 0, limit)
}

// ListChatMessagesPage returns up to limit messages for ONE session in
// chronological order, ending immediately before beforeID (0 = the newest page).
//
// It selects newest-first with a LIMIT — so a huge transcript only ships the tail,
// and the `(session_id, created_at)` index's sibling primary key does the ordering
// — then reverses to chronological in Go. See the interface comment for why the
// cursor is the id and not a timestamp.
func (s *PGStore) ListChatMessagesPage(ctx context.Context, sessionID, beforeID int64, limit int) ([]ChatMessage, error) {
	if limit <= 0 {
		return []ChatMessage{}, nil
	}
	// 🔴 `$2 <= 0 OR id < $2` RATHER THAN TWO QUERIES. A separate no-cursor
	// statement would be a second place for the column list and the ordering to
	// drift, and the drift would present as the first page of a paged read
	// disagreeing with an unpaged one about what the conversation says.
	rows, err := s.pool.Query(ctx, `
		SELECT `+chatMessageCols+` FROM chat_messages
		WHERE session_id=$1 AND ($2 <= 0 OR id < $2) ORDER BY id DESC LIMIT $3`, sessionID, beforeID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]ChatMessage, 0, limit)
	for rows.Next() {
		m, err := scanChatMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	reverseChatChronological(out)
	return out, nil
}

// OwnerTurn is the marker of an owner-typed turn in flight on an agent
// (migration 0069): the user who typed it, the chat row it stored, and when the
// marker lapses. The zero value is "no owner turn in flight".
type OwnerTurn struct {
	By        int64
	MessageID int64
	// Lane is the ccd lane (chat session key) the turn runs in; "" = ccd's
	// primary CLI.
	Lane      string
	ExpiresAt time.Time
}

// SetOwnerTurn marks agentID as running, in ccd lane lane, a turn user by
// typed (chat row messageID), until ttl from now by Postgres's clock. It
// overwrites any earlier marker: one owner turn in flight per agent.
func (s *PGStore) SetOwnerTurn(ctx context.Context, agentID, by, messageID int64, lane string, ttl time.Duration) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET owner_turn_message_id = $2, owner_turn_by = $3, owner_turn_lane = $5,
		       owner_turn_expires_at = now() + make_interval(secs => $4)
		 WHERE id = $1`, agentID, messageID, by, ttl.Seconds(), lane)
	return err
}

// ClearOwnerTurn removes agentID's marker IF it is still the one for
// messageID: a turn ending never clears a later turn's marker.
func (s *PGStore) ClearOwnerTurn(ctx context.Context, agentID, messageID int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET owner_turn_message_id = NULL, owner_turn_by = NULL, owner_turn_expires_at = NULL, owner_turn_lane = NULL
		 WHERE id = $1 AND owner_turn_message_id = $2`, agentID, messageID)
	return err
}

// ownerTurnLive is THE "an owner-typed turn is in flight" predicate on an
// agents row: what OwnerTurnInFlight reads and what ClaimKickoffForDelivery
// refuses on. One string, so the two can never disagree about a marker.
const ownerTurnLive = `(owner_turn_message_id IS NOT NULL AND owner_turn_by IS NOT NULL AND owner_turn_expires_at > now())`

// OwnerTurnInFlight reads agentID's marker; the zero OwnerTurn when there is
// none, it has lapsed (by Postgres's clock), or the agent does not exist.
func (s *PGStore) OwnerTurnInFlight(ctx context.Context, agentID int64) (OwnerTurn, error) {
	var t OwnerTurn
	err := s.pool.QueryRow(ctx, `
		SELECT owner_turn_by, owner_turn_message_id, COALESCE(owner_turn_lane, ''), owner_turn_expires_at FROM agents
		 WHERE id = $1 AND `+ownerTurnLive, agentID).Scan(&t.By, &t.MessageID, &t.Lane, &t.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OwnerTurn{}, nil
	}
	return t, err
}

// ChatMessage reads one chat row by id (pgx.ErrNoRows when there is none
// visible to ctx's principal).
func (s *PGStore) ChatMessage(ctx context.Context, id int64) (ChatMessage, error) {
	return scanChatMessage(s.pool.QueryRow(ctx, `SELECT `+chatMessageCols+` FROM chat_messages WHERE id = $1`, id))
}

// DeleteChatMessage removes agentID's user row id (see the Store contract).
func (s *PGStore) DeleteChatMessage(ctx context.Context, agentID, id int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM chat_messages WHERE id = $1 AND agent_id = $2 AND role = 'user'`, id, agentID)
	return err
}

// DeleteChatMessagesOlderThan removes chat messages created before cutoff.
func (s *PGStore) DeleteChatMessagesOlderThan(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM chat_messages WHERE created_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// MarkSessionReadThrough marks session sessionID read up to and including its
// message throughID — read_at set to that message's time, never moved back —
// so a reply stored after the one a reader was shown stays unread. A message
// of another session marks nothing.
func (s *PGStore) MarkSessionReadThrough(ctx context.Context, sessionID, throughID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE chat_sessions cs SET read_at = cm.created_at
		FROM chat_messages cm
		WHERE cs.id = $1 AND cm.id = $2 AND cm.session_id = cs.id AND cm.created_at > cs.read_at`, sessionID, throughID)
	return err
}

// MarkSessionRead stamps a session's read_at to now(), clearing its unread
// assistant replies.
func (s *PGStore) MarkSessionRead(ctx context.Context, sessionID int64) error {
	_, err := s.pool.Exec(ctx, `UPDATE chat_sessions SET read_at=now() WHERE id=$1`, sessionID)
	return err
}

// UnreadByAgent returns one row per agent that has at least one unread assistant
// message — the total unread count plus the agent's most-recently-active session
// id (the deep-link target). Unread = an assistant message created after its
// session's read_at. Ordered by most-recent unread message first.
//
// 🔴 A MESSAGE IS A TEXT ROW (unreadReply, ListChats' rule too), and an
// officer chat lane — a person's or an HQ chat's, original or moved — is
// never counted or linked (notAnOfficerChatLane): a person's chat is read on
// the officer's Chat tab, which keeps its own unread mark, and its link would
// hand its session to every member who can open the officer's instance.
//
// The per-agent count sums unread assistant messages across all the agent's
// sessions; the link target is the session with the newest updated_at (the one
// "New chat" / the detail page lands on), resolved via DISTINCT ON.
func (s *PGStore) UnreadByAgent(ctx context.Context) ([]AgentUnread, error) {
	rows, err := s.pool.Query(ctx, `
		WITH unread AS (
			SELECT cs.agent_id,
			       count(*)                AS cnt,
			       max(cm.created_at)      AS last_unread
			FROM chat_messages cm
			JOIN chat_sessions cs ON cs.id = cm.session_id
			WHERE `+unreadReply("cm", "cs")+` AND `+notAnOfficerChatLane("cs.session_key")+`
			GROUP BY cs.agent_id
		),
		target AS (
			SELECT DISTINCT ON (agent_id) agent_id, id AS session_id
			FROM chat_sessions
			WHERE `+notAnOfficerChatLane("session_key")+`
			ORDER BY agent_id, updated_at DESC, id DESC
		)
		SELECT u.agent_id, a.name, a.display_name, a.display_name_source, t.session_id, u.cnt
		FROM unread u
		JOIN agents a ON a.id = u.agent_id
		JOIN target t ON t.agent_id = u.agent_id
		ORDER BY u.last_unread DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]AgentUnread, 0)
	for rows.Next() {
		var u AgentUnread
		if err := rows.Scan(&u.AgentID, &u.AgentName, &u.DisplayName, &u.DisplayNameSource, &u.SessionID, &u.Count); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func nonEmptyStatus(s string) string {
	if s == "" {
		return StatusPending
	}
	return s
}

var _ Store = (*PGStore)(nil)
