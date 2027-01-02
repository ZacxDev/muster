package officers

import (
	"context"
	"errors"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// HOST SPAWNS (migration 0125; docs/design/officers-on-hosts.md): one row per
// host-spawned session muster asked a mirror host to start for an instance of
// a RuntimeHost officer.
//
// 🔴 STATE COMES FROM THIS TABLE AND THE HOST'S LISTING, NOT FROM MEMORY — the
// wake loop's own rule. A restarted muster reads which spawn is each
// instance's latest here, and whether its window is alive from the host's
// listing, so it never starts a second window beside a live one.
//
// 🔴 THE ID IS A HOST DISPATCH ID ON THE WIRE. A row's id travels as the
// spawn's `dispatch` (the window's @muster-dispatch, the worktree directory,
// the branch muster/<id>-<slug>), so it is drawn from host_dispatches' own
// sequence: it can never equal a chief dispatch's id on any host.
//
// 🔴 EIGHT WRITERS, EACH WITH ITS NAMED CALLER (a ledger test asserts them over
// internal/api): InsertHostSpawn (the fleet's Start), RecordHostSpawnWindow
// and RecordHostSpawnRefusal (the one reply application, for the waiter and
// the hub's late-reply hook alike), RecordHostSpawnSession (the fleet's
// read, when the recorded window runs another conversation),
// ObserveHostListing (the hub's listing hook, which counts a recorded window's
// missing listings and closes it for good), and migration 0139's three:
// MarkHostSpawnClaimed (a host instance's claim), SetUnclaimedNotice and
// SettleUnclaimedNotice (the unclaimed-instance sweep). The two records write only a row whose
// window and refusal are both still empty, on the row's own host: a late or
// repeated reply never moves a recorded window.
// ---------------------------------------------------------------------------

// HostSpawn is one row.
type HostSpawn struct {
	ID int64
	// Officer is the officer id, Instance the instance agent name
	// (InstanceName) the spawn is for, Host the mirror host it was sent to.
	Officer, Instance, Host string
	// Runtime is what the spawn was started as (mirror.SpawnRuntime…, migration
	// 0268).
	Runtime string
	// Window and AgentSession are what the host's reply named: the tmux window
	// id and the conversation's session key (mirror.SpawnSessionKey: for Claude
	// Code its session id). "" until the reply; AgentSession also while a runtime
	// that names its conversation late has not.
	Window, AgentSession string
	// Refusal is the host's refusal ("code: detail"), "" for none.
	Refusal   string
	CreatedAt time.Time
	// OwnerID is the row's owner: the officer's owner (a person, or a team
	// for a team officer).
	OwnerID int64
	// SharedTeam is the team its owner LENT it to (migration 0130, team
	// sharing phase 3), 0 for none: that team's members read the row, and
	// only its owner writes it. Personal by default.
	SharedTeam int64
	// MissingListings is how many of its host's listings in a row have not
	// listed its recorded window (migration 0136, ObserveHostListing). At
	// HostSpawnMissingToClose the window is GONE for good: the count no longer
	// moves, and HostSpawnsInWindows never answers the row again, so a tmux
	// window id the host later reissues to another window is not this one.
	MissingListings int
	// ClaimedAt is when the instance this spawn started first claimed an
	// item (migration 0139, MarkHostSpawnClaimed); nil until it has.
	ClaimedAt *time.Time
	// UnclaimedNotice is the Attention notice raised because the instance
	// had not claimed its item in time (SetUnclaimedNotice), 0 for none;
	// NoticeSettled reports it withdrawn (SettleUnclaimedNotice).
	UnclaimedNotice int64
	NoticeSettled   bool
}

// ownRowSQL confines a statement to the ACTING PRINCIPAL'S OWN rows: the
// spawn's owner is the principal itself (muster.uid), never a team it is a
// member of (team_owner_read, migration 0133) nor a team a teammate lent a row
// to (team_lent_read, 0130).
//
// 🔴 ROW-LEVEL SECURITY ALONE IS TOO WIDE FOR THE RUNTIME. Those two policies
// let a person READ their teams' spawn rows (the /officers/spawns page,
// VisibleHostSpawns — the one read that wants them). Every other read here is
// the officer runtime acting AS ONE OWNER (officerPrincipal, the mirror door,
// the reconcilers), and a row another owner holds is not that owner's to
// settle, count, bind a session to or recognise as one of its windows: round
// 0 of O-B found the unclaimed-notice settle withdrawing a team's notice from
// a member's sweep. Hosts are named per owner, so a host-keyed read without it
// reaches a team's host of the same name.
const ownRowSQL = `owner_id = nullif(current_setting('muster.uid', true), '')::bigint`

// HostSpawnMissingToClose is how many listings in a row must miss a recorded
// window before it is gone for good: one transient miss closes nothing (the
// host-dispatch reconciler's hostMissingToEnd, for the same reason).
const HostSpawnMissingToClose = 2

// ErrHostSpawnNotFound: no row of the principal's matches.
var ErrHostSpawnNotFound = errors.New("officers: no such host spawn")

// HostSpawnStore keeps the host spawns. Every call acts as the principal on
// ctx, and reads ONLY that principal's own rows (ownRowSQL) — never a team's,
// which row-level security alone would admit (VisibleHostSpawns, the
// HostSpawnLender's, is the one read that includes them).
type HostSpawnStore interface {
	// InsertHostSpawn records a spawn about to be sent and returns its row.
	InsertHostSpawn(ctx context.Context, officer, instance, host, runtime string) (HostSpawn, error)
	// RecordHostSpawnWindow records the host's reply on row id of host,
	// reporting whether it wrote (false: a window or refusal is already
	// recorded, or the row is not host's).
	RecordHostSpawnWindow(ctx context.Context, id int64, host, window, session string) (bool, error)
	// RecordHostSpawnRefusal records the host's refusal on row id of host,
	// under the same rule.
	RecordHostSpawnRefusal(ctx context.Context, id int64, host, refusal string) (bool, error)
	// RecordHostSpawnSession re-records the conversation of row id, ONLY on
	// its host and its recorded window (never another window): the recorded
	// window now runs another conversation (a /clear in it), and the instance is
	// that window's. A first record only for a row that is not Claude Code's,
	// whose window can be recorded before its conversation is.
	RecordHostSpawnSession(ctx context.Context, id int64, host, window, session string) (bool, error)
	// LatestHostSpawns is officer's newest row per instance name.
	LatestHostSpawns(ctx context.Context, officer string) (map[string]HostSpawn, error)
	// HostSpawnByID is row id.
	HostSpawnByID(ctx context.Context, id int64) (HostSpawn, error)
	// HostSpawnForSession is the newest row of host whose recorded session
	// key is session: how a mirrored caller is found (never by its
	// window's tag, which anything in the window can set).
	HostSpawnForSession(ctx context.Context, host, session string) (HostSpawn, error)
	// HostSpawnIDs is which of ids are host spawns of the principal's on host.
	HostSpawnIDs(ctx context.Context, host string, ids []int64) (map[int64]bool, error)
	// HostSpawnsInWindows is the principal's spawns on host whose RECORDED
	// window (the id from the host's own spawn reply, never a tag) is one of
	// windows, and is not closed (ObserveHostListing): the officer windows
	// among a host's listing.
	HostSpawnsInWindows(ctx context.Context, host string, windows []string) ([]HostSpawn, error)
	// ObserveHostListing applies one listing of host (its window ids) to the
	// principal's rows there: a row whose recorded window is listed has its
	// count of missing listings reset; one whose window is not listed, and
	// that was created before settled (a younger row's window may not be
	// listed yet), has it counted up — until HostSpawnMissingToClose, after
	// which the row is closed and neither moves again (round 2's second
	// finding: a reissued window id).
	ObserveHostListing(ctx context.Context, host string, windows []string, settled time.Time) error
	// CountHostSpawnsSince is how many of officer's spawns were recorded at
	// or after since: the officer's own spawn budget (SpawnBudgetFor).
	CountHostSpawnsSince(ctx context.Context, officer string, since time.Time) (int, error)
	// MarkHostSpawnClaimed records, once, that row id's instance on host
	// claimed an item, reporting whether it wrote (false: already recorded,
	// or not host's row).
	MarkHostSpawnClaimed(ctx context.Context, id int64, host string) (bool, error)
	// SetUnclaimedNotice records notice as row id's unclaimed notice, ONLY
	// while it has none (a compare-and-swap from none): false means another
	// writer raised one first, and the caller withdraws its own.
	SetUnclaimedNotice(ctx context.Context, id, notice int64) (bool, error)
	// SettleUnclaimedNotice marks row id's notice withdrawn, once.
	SettleUnclaimedNotice(ctx context.Context, id int64) (bool, error)
	// OpenUnclaimedNotices is the principal's rows whose unclaimed notice is
	// raised and not settled.
	OpenUnclaimedNotices(ctx context.Context) ([]HostSpawn, error)
}

// PGHostSpawnStore is HostSpawnStore over muster's Postgres.
type PGHostSpawnStore struct{ pool *pgxpool.Pool }

// NewPGHostSpawnStore is the store over pool.
func NewPGHostSpawnStore(pool *pgxpool.Pool) *PGHostSpawnStore { return &PGHostSpawnStore{pool: pool} }

const hostSpawnCols = `id, officer, instance, host, tmux_window, agent_session, refusal, created_at, owner_id, coalesce(shared_team_id, 0), missing_listings,
	claimed_at, coalesce(unclaimed_notice_id, 0), unclaimed_notice_settled, runtime`

func scanHostSpawn(row pgx.Row) (HostSpawn, error) {
	var h HostSpawn
	err := row.Scan(&h.ID, &h.Officer, &h.Instance, &h.Host, &h.Window, &h.AgentSession, &h.Refusal, &h.CreatedAt, &h.OwnerID, &h.SharedTeam, &h.MissingListings,
		&h.ClaimedAt, &h.UnclaimedNotice, &h.NoticeSettled, &h.Runtime)
	if errors.Is(err, pgx.ErrNoRows) {
		return HostSpawn{}, ErrHostSpawnNotFound
	}
	return h, err
}

// InsertHostSpawn implements HostSpawnStore.
func (s *PGHostSpawnStore) InsertHostSpawn(ctx context.Context, officer, instance, host, runtime string) (HostSpawn, error) {
	return scanHostSpawn(s.pool.QueryRow(ctx, `INSERT INTO officer_host_spawns (officer, instance, host, runtime) VALUES ($1, $2, $3, $4)
		RETURNING `+hostSpawnCols, officer, instance, host, runtime))
}

// RecordHostSpawnWindow implements HostSpawnStore.
func (s *PGHostSpawnStore) RecordHostSpawnWindow(ctx context.Context, id int64, host, window, session string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET tmux_window = $3, agent_session = $4
		WHERE id = $1 AND host = $2 AND tmux_window = '' AND refusal = ''`, id, host, window, session)
	return tag.RowsAffected() == 1, err
}

// RecordHostSpawnRefusal implements HostSpawnStore.
func (s *PGHostSpawnStore) RecordHostSpawnRefusal(ctx context.Context, id int64, host, refusal string) (bool, error) {
	if len(refusal) > 500 {
		refusal = refusal[:500]
	}
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET refusal = $3
		WHERE id = $1 AND host = $2 AND tmux_window = '' AND refusal = ''`, id, host, refusal)
	return tag.RowsAffected() == 1, err
}

// RecordHostSpawnSession implements HostSpawnStore.
func (s *PGHostSpawnStore) RecordHostSpawnSession(ctx context.Context, id int64, host, window, session string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET agent_session = $4
		WHERE id = $1 AND host = $2 AND tmux_window = $3 AND tmux_window <> '' AND (agent_session <> '' OR runtime <> 'claude') AND agent_session <> $4`, id, host, window, session)
	return tag.RowsAffected() == 1, err
}

// LatestHostSpawns implements HostSpawnStore.
func (s *PGHostSpawnStore) LatestHostSpawns(ctx context.Context, officer string) (map[string]HostSpawn, error) {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (instance) `+hostSpawnCols+` FROM officer_host_spawns
		WHERE officer = $1 AND `+ownRowSQL+` ORDER BY instance, id DESC`, officer)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]HostSpawn{}
	for rows.Next() {
		h, err := scanHostSpawn(rows)
		if err != nil {
			return nil, err
		}
		out[h.Instance] = h
	}
	return out, rows.Err()
}

// HostSpawnByID implements HostSpawnStore.
func (s *PGHostSpawnStore) HostSpawnByID(ctx context.Context, id int64) (HostSpawn, error) {
	return scanHostSpawn(s.pool.QueryRow(ctx, `SELECT `+hostSpawnCols+` FROM officer_host_spawns WHERE id = $1`, id))
}

// HostSpawnForSession implements HostSpawnStore.
func (s *PGHostSpawnStore) HostSpawnForSession(ctx context.Context, host, session string) (HostSpawn, error) {
	if session == "" {
		return HostSpawn{}, ErrHostSpawnNotFound
	}
	return scanHostSpawn(s.pool.QueryRow(ctx, `SELECT `+hostSpawnCols+` FROM officer_host_spawns
		WHERE host = $1 AND agent_session = $2 AND `+ownRowSQL+` ORDER BY id DESC LIMIT 1`, host, session))
}

// HostSpawnIDs implements HostSpawnStore.
func (s *PGHostSpawnStore) HostSpawnIDs(ctx context.Context, host string, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id FROM officer_host_spawns WHERE host = $1 AND id = ANY($2) AND `+ownRowSQL, host, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// HostSpawnsInWindows implements HostSpawnStore.
func (s *PGHostSpawnStore) HostSpawnsInWindows(ctx context.Context, host string, windows []string) ([]HostSpawn, error) {
	if len(windows) == 0 {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+hostSpawnCols+` FROM officer_host_spawns
		WHERE host = $1 AND tmux_window = ANY($2) AND tmux_window <> '' AND refusal = '' AND missing_listings < $3 AND `+ownRowSQL+` ORDER BY id`,
		host, windows, HostSpawnMissingToClose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostSpawn
	for rows.Next() {
		h, err := scanHostSpawn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ObserveHostListing implements HostSpawnStore. Two statements, each its own
// rule: a listed window resets its row (a closed row never reopens), an
// unlisted one counts its settled row up to the close. 🔴 windows is never
// passed as NULL: `= ANY(NULL)` is NULL, and NOT NULL would skip every row.
func (s *PGHostSpawnStore) ObserveHostListing(ctx context.Context, host string, windows []string, settled time.Time) error {
	if windows == nil {
		windows = []string{}
	}
	if _, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET missing_listings = 0
		WHERE host = $1 AND tmux_window = ANY($2) AND missing_listings > 0 AND missing_listings < $3`,
		host, windows, HostSpawnMissingToClose); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET missing_listings = missing_listings + 1
		WHERE host = $1 AND tmux_window <> '' AND refusal = '' AND NOT (tmux_window = ANY($2))
		AND missing_listings < $3 AND created_at < $4`, host, windows, HostSpawnMissingToClose, settled)
	return err
}

// CountHostSpawnsSince implements HostSpawnStore.
func (s *PGHostSpawnStore) CountHostSpawnsSince(ctx context.Context, officer string, since time.Time) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM officer_host_spawns WHERE officer = $1 AND created_at >= $2 AND `+ownRowSQL, officer, since).Scan(&n)
	return n, err
}

// MarkHostSpawnClaimed implements HostSpawnStore.
func (s *PGHostSpawnStore) MarkHostSpawnClaimed(ctx context.Context, id int64, host string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET claimed_at = now() WHERE id = $1 AND host = $2 AND claimed_at IS NULL`, id, host)
	return tag.RowsAffected() == 1, err
}

// SetUnclaimedNotice implements HostSpawnStore.
func (s *PGHostSpawnStore) SetUnclaimedNotice(ctx context.Context, id, notice int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET unclaimed_notice_id = $2 WHERE id = $1 AND unclaimed_notice_id IS NULL`, id, notice)
	return tag.RowsAffected() == 1, err
}

// SettleUnclaimedNotice implements HostSpawnStore.
func (s *PGHostSpawnStore) SettleUnclaimedNotice(ctx context.Context, id int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE officer_host_spawns SET unclaimed_notice_settled = true
		WHERE id = $1 AND unclaimed_notice_id IS NOT NULL AND NOT unclaimed_notice_settled`, id)
	return tag.RowsAffected() == 1, err
}

// OpenUnclaimedNotices implements HostSpawnStore.
func (s *PGHostSpawnStore) OpenUnclaimedNotices(ctx context.Context) ([]HostSpawn, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+hostSpawnCols+` FROM officer_host_spawns
		WHERE unclaimed_notice_id IS NOT NULL AND NOT unclaimed_notice_settled AND `+ownRowSQL+` ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostSpawn
	for rows.Next() {
		h, err := scanHostSpawn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------------------
// LENDING A SPAWN TO A TEAM (migration 0130; docs/design/team-sharing.md,
// phase 3). 🔴 PERSONAL BY DEFAULT: a row is its owner's alone until the owner
// lends it to ONE team they operate. The team's members then READ it (the
// team_lent_read policy, at viewer, through the doors that carry
// muster.teams); nobody but the owner ever writes it. Unlending is setting it
// back to none.
//
// The ONE caller is internal/api's lendHostSpawn, which decides which doors
// may lend (a personal API token never may) and checks the team role; the
// database's lend_target trigger refuses a lend to a team the acting person
// does not operate, or of a row that is not theirs, again.
// ---------------------------------------------------------------------------

// ErrLendRefused: the database refused the lend (0130's lend_target): the row
// is not the acting person's, or they do not operate the team.
var ErrLendRefused = errors.New("officers: only a spawn's owner lends it, and only to a team they operate")

// lendTargetHint is the HINT lend_target refuses with.
const lendTargetHint = "muster:lend-target"

// HostSpawnLender lends and lists host spawns for a person.
type HostSpawnLender interface {
	// VisibleHostSpawns is the newest limit rows the principal reads — its
	// own, those lent to a team it is a member of, and its teams' own rows
	// (team_owner_read; a person's own doors only: the others carry no
	// teams) — narrowed by w.
	VisibleHostSpawns(ctx context.Context, w SpawnWindow, limit int) ([]HostSpawn, error)
	// LendHostSpawn lends row id of the principal's own to team (0: unlends
	// it) and returns the row. ErrHostSpawnNotFound when no row of the
	// principal's OWN has that id (a row only lent to them included);
	// ErrLendRefused when the database refuses the team.
	LendHostSpawn(ctx context.Context, id, team int64) (HostSpawn, error)
	// HostSpawnByID is row id, as the principal reads it (the team a lend is
	// taken back from, for its audit row).
	HostSpawnByID(ctx context.Context, id int64) (HostSpawn, error)
}

var _ HostSpawnLender = (*PGHostSpawnStore)(nil)

// SpawnWindow narrows a VisibleHostSpawns read, so that each section of a
// page gets its own bounded window: a busy team host officer's rows never
// push a member's own spawns (and their lends) out of the newest limit rows.
// The zero value is every visible row.
type SpawnWindow struct {
	// Team, when set, is that owner's rows only (a team's own spawns).
	Team int64
	// NotOwnedBy leaves out the rows owned by any of these (the viewer's
	// teams, for the personal section).
	NotOwnedBy []int64
}

// VisibleHostSpawns implements HostSpawnLender.
func (s *PGHostSpawnStore) VisibleHostSpawns(ctx context.Context, w SpawnWindow, limit int) ([]HostSpawn, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var team any
	if w.Team > 0 {
		team = w.Team
	}
	notOwned := w.NotOwnedBy
	if notOwned == nil {
		notOwned = []int64{}
	}
	rows, err := s.pool.Query(ctx, `SELECT `+hostSpawnCols+` FROM officer_host_spawns
		WHERE ($2::bigint IS NULL OR owner_id = $2) AND NOT (owner_id = ANY ($3::bigint[]))
		ORDER BY id DESC LIMIT $1`, limit, team, notOwned)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []HostSpawn
	for rows.Next() {
		h, err := scanHostSpawn(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// LendHostSpawn implements HostSpawnLender. The WHERE names the acting person
// as the owner, so a row only LENT to them is not theirs to re-lend (the
// UPDATE would be refused by owner_isolation anyway; this says "no such row").
func (s *PGHostSpawnStore) LendHostSpawn(ctx context.Context, id, team int64) (HostSpawn, error) {
	var to any
	if team > 0 {
		to = team
	}
	h, err := scanHostSpawn(s.pool.QueryRow(ctx, `UPDATE officer_host_spawns SET shared_team_id = $2
		WHERE id = $1 AND `+ownRowSQL+`
		RETURNING `+hostSpawnCols, id, to))
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.Hint == lendTargetHint {
		return HostSpawn{}, ErrLendRefused
	}
	return h, err
}

// MemHostSpawnStore is HostSpawnStore in memory, for tests (one owner).
// NextID is the next id it hands out (it starts at 1000, well clear of the
// small ids a test's chief dispatches use).
type MemHostSpawnStore struct {
	mu     sync.Mutex
	rows   []HostSpawn
	NextID int64
	Now    func() time.Time
}

// NewMemHostSpawnStore returns an empty store.
func NewMemHostSpawnStore() *MemHostSpawnStore { return &MemHostSpawnStore{NextID: 1000} }

func (m *MemHostSpawnStore) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// InsertHostSpawn implements HostSpawnStore.
func (m *MemHostSpawnStore) InsertHostSpawn(_ context.Context, officer, instance, host, runtime string) (HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h := HostSpawn{ID: m.NextID, Officer: officer, Instance: instance, Host: host, Runtime: runtime, CreatedAt: m.now()}
	m.NextID++
	m.rows = append(m.rows, h)
	return h, nil
}

func (m *MemHostSpawnStore) record(id int64, host string, set func(*HostSpawn)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.ID == id && r.Host == host && r.Window == "" && r.Refusal == "" {
			set(r)
			return true
		}
	}
	return false
}

// RecordHostSpawnWindow implements HostSpawnStore.
func (m *MemHostSpawnStore) RecordHostSpawnWindow(_ context.Context, id int64, host, window, session string) (bool, error) {
	return m.record(id, host, func(r *HostSpawn) { r.Window, r.AgentSession = window, session }), nil
}

// RecordHostSpawnRefusal implements HostSpawnStore.
func (m *MemHostSpawnStore) RecordHostSpawnRefusal(_ context.Context, id int64, host, refusal string) (bool, error) {
	return m.record(id, host, func(r *HostSpawn) { r.Refusal = refusal }), nil
}

// RecordHostSpawnSession implements HostSpawnStore.
func (m *MemHostSpawnStore) RecordHostSpawnSession(_ context.Context, id int64, host, window, session string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.ID == id && r.Host == host && r.Window == window && window != "" && (r.AgentSession != "" || r.Runtime != mirror.SpawnRuntimeClaude) && r.AgentSession != session {
			r.AgentSession = session
			return true, nil
		}
	}
	return false, nil
}

// LatestHostSpawns implements HostSpawnStore.
func (m *MemHostSpawnStore) LatestHostSpawns(_ context.Context, officer string) (map[string]HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]HostSpawn{}
	for _, r := range m.rows {
		if r.Officer == officer && r.ID > out[r.Instance].ID {
			out[r.Instance] = r
		}
	}
	return out, nil
}

// HostSpawnByID implements HostSpawnStore.
func (m *MemHostSpawnStore) HostSpawnByID(_ context.Context, id int64) (HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.rows {
		if r.ID == id {
			return r, nil
		}
	}
	return HostSpawn{}, ErrHostSpawnNotFound
}

// HostSpawnForSession implements HostSpawnStore.
func (m *MemHostSpawnStore) HostSpawnForSession(_ context.Context, host, session string) (HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best HostSpawn
	for _, r := range m.rows {
		if session != "" && r.Host == host && r.AgentSession == session && r.ID > best.ID {
			best = r
		}
	}
	if best.ID == 0 {
		return HostSpawn{}, ErrHostSpawnNotFound
	}
	return best, nil
}

// HostSpawnIDs implements HostSpawnStore.
func (m *MemHostSpawnStore) HostSpawnIDs(_ context.Context, host string, ids []int64) (map[int64]bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64]bool{}
	for _, r := range m.rows {
		for _, id := range ids {
			if r.ID == id && r.Host == host {
				out[id] = true
			}
		}
	}
	return out, nil
}

// HostSpawnsInWindows implements HostSpawnStore.
func (m *MemHostSpawnStore) HostSpawnsInWindows(_ context.Context, host string, windows []string) ([]HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []HostSpawn
	for _, r := range m.rows {
		if r.Host == host && r.Window != "" && r.Refusal == "" && slices.Contains(windows, r.Window) && r.MissingListings < HostSpawnMissingToClose {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// ObserveHostListing implements HostSpawnStore.
func (m *MemHostSpawnStore) ObserveHostListing(_ context.Context, host string, windows []string, settled time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.Host != host || r.Window == "" || r.MissingListings >= HostSpawnMissingToClose {
			continue
		}
		switch {
		case slices.Contains(windows, r.Window):
			r.MissingListings = 0
		case r.Refusal == "" && r.CreatedAt.Before(settled):
			r.MissingListings++
		}
	}
	return nil
}

// CountHostSpawnsSince implements HostSpawnStore.
func (m *MemHostSpawnStore) CountHostSpawnsSince(_ context.Context, officer string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.rows {
		if r.Officer == officer && !r.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

// MarkHostSpawnClaimed implements HostSpawnStore.
func (m *MemHostSpawnStore) MarkHostSpawnClaimed(_ context.Context, id int64, host string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.ID == id && r.Host == host && r.ClaimedAt == nil {
			at := m.now()
			r.ClaimedAt = &at
			return true, nil
		}
	}
	return false, nil
}

// SetUnclaimedNotice implements HostSpawnStore.
func (m *MemHostSpawnStore) SetUnclaimedNotice(_ context.Context, id, notice int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.ID == id && r.UnclaimedNotice == 0 {
			r.UnclaimedNotice = notice
			return true, nil
		}
	}
	return false, nil
}

// SettleUnclaimedNotice implements HostSpawnStore.
func (m *MemHostSpawnStore) SettleUnclaimedNotice(_ context.Context, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.rows {
		r := &m.rows[i]
		if r.ID == id && r.UnclaimedNotice != 0 && !r.NoticeSettled {
			r.NoticeSettled = true
			return true, nil
		}
	}
	return false, nil
}

// OpenUnclaimedNotices implements HostSpawnStore.
func (m *MemHostSpawnStore) OpenUnclaimedNotices(_ context.Context) ([]HostSpawn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []HostSpawn
	for _, r := range m.rows {
		if r.UnclaimedNotice != 0 && !r.NoticeSettled {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// All is every row, by id (tests).
func (m *MemHostSpawnStore) All() []HostSpawn {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := append([]HostSpawn(nil), m.rows...)
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
