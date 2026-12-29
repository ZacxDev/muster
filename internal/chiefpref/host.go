package chiefpref

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/authz"
	"github.com/ZacxDev/muster/internal/mirror"
)

// ---------------------------------------------------------------------------
// THE CHIEF ON A HOST (migration 0207; docs/design/three-components.md, "The
// chief on a host", PR 5a): which of the owner's machines their chief runs on,
// and the record of the spawn muster sent that machine for it.
//
// 🔴 THE RECORD IS THE BINDING. A call through a host's mirror door is the
// chief's only when it comes from the recorded host, from the window the
// host's own spawn reply named, running the Claude session that reply named
// (internal/api chief_host.go). Nothing a pane sets — its dispatch tag, its
// name, a header — moves the record: only BeginChiefSpawn (a new spawn muster
// is about to send) and the two Record writes (that spawn's reply), which
// write only the record whose spawn id, host and still-empty outcome match.
//
// 🔴 ONLY ONE RECORD PER OWNER. A new spawn replaces the last one, so a window
// of an earlier spawn is no longer the chief's the moment the next spawn is
// recorded, and a late reply for the earlier spawn changes nothing.
//
// 🔴 A RECORD NEVER OUTLIVES ITS ROW. When the chief's host row is deleted
// (the chief replaced by a pod) or a new host row replaces a pod chief (the
// move), ClearHostChief forgets the record, so an earlier window is never
// read as the running chief, nor bound as it (PR 5c round 1). It too writes
// only the record whose spawn id matches.
// ---------------------------------------------------------------------------

// HostChief is an owner's host chief: the machine chosen and the spawn record.
// The zero value is "no machine chosen".
type HostChief struct {
	// Host is the mirror host chosen, "" for none.
	Host string
	// SpawnID is the latest spawn's id (its `dispatch` on the wire), 0 for
	// none.
	SpawnID int64
	// Runtime is what the chief was started as, and is started as again
	// (mirror.SpawnRuntime…, migration 0268); "" with no host. Read through startedAs.
	Runtime string
	// Window and Session are what the host's reply named: the tmux window id
	// and the conversation's session key (mirror.SpawnSessionKey: for Claude Code
	// its session id). "" until the reply; Session also while a runtime that names
	// its conversation late has not.
	Window, Session string
	// Refusal is the host's refusal ("code: detail"), "" for none.
	Refusal string
	// SpawnedAt is when the spawn was recorded (zero for none).
	SpawnedAt time.Time
}

// startedAs is h with the Runtime its conversation is of. 🔴 THE SESSION KEY WINS over the
// stored runtime: a server from before migration 0268 (a rollback) starts the chief as
// Claude Code and records its conversation without touching that column, and a chief read
// as the wrong runtime has no tools and takes no turn. Until a conversation is recorded
// the column is all there is.
func (h HostChief) startedAs() HostChief {
	if h.Session != "" {
		h.Runtime = mirror.RuntimeOfKey(h.Session)
	}
	return h
}

// MaxRefusal bounds a stored refusal, in runes (the column's CHECK).
const MaxRefusal = 500

// HostStore keeps each owner's host chief. Every call acts as the principal
// on ctx; row-level security confines it to that principal's own row.
type HostStore interface {
	// HostChief is owner's host chief (the zero value: none chosen).
	HostChief(ctx context.Context, owner int64) (HostChief, error)
	// BeginChiefSpawn chooses host for owner's chief, and what it runs as, and
	// records a new spawn about to be sent there, with a fresh id from the host-dispatch
	// sequence and no outcome yet. It replaces any earlier record.
	BeginChiefSpawn(ctx context.Context, owner int64, host, runtime string) (HostChief, error)
	// RecordChiefSpawnWindow records the host's reply on owner's spawn id,
	// ONLY when that spawn is still the record, was sent to host, and has no
	// outcome yet: reporting whether it wrote.
	RecordChiefSpawnWindow(ctx context.Context, owner, id int64, host, window, session string) (bool, error)
	// RecordChiefSpawnRefusal records the host's refusal under the same rule.
	RecordChiefSpawnRefusal(ctx context.Context, owner, id int64, host, refusal string) (bool, error)
	// RecordChiefSpawnSession moves owner's recorded conversation to session
	// (PR 5b: a /clear in the chief's window, or Claude Code restarted there),
	// ONLY when spawn id is still the record, on host, its reply named window
	// (not ""), it was not refused, and the session differs: reporting whether
	// it wrote. The window never moves: it is muster's record.
	RecordChiefSpawnSession(ctx context.Context, owner, id int64, host, window, session string) (bool, error)
	// HostChiefs is every owner's chosen host ("" never listed), for the host
	// chief's sweep (PR 5b). ctx must see every row (authz.System).
	HostChiefs(ctx context.Context) (map[int64]string, error)
	// ClearHostChief forgets owner's host chief (no machine chosen, no spawn
	// record: the zero value) ONLY while spawn id is still the record,
	// reporting whether it wrote (PR 5c round 1: the record of a row that is
	// gone). A spawn begun since is kept.
	ClearHostChief(ctx context.Context, owner, id int64) (bool, error)
}

// ErrNotOwnerHost refuses a read whose ctx can see neither owner's row nor
// every row (Choice's rule: an invisible row would read as "no machine").
var ErrNotOwnerHost = errors.New("chiefpref: the host chief is read only as its owner or as the system")

// readable is Choice's rule for a read of owner's row on ctx.
func readable(ctx context.Context, owner int64) bool {
	pr, ok := authz.From(ctx)
	return ok && (pr.All() || pr.UserID == owner)
}

// capRefusal bounds a refusal to MaxRefusal runes.
func capRefusal(s string) string {
	r := []rune(s)
	if len(r) > MaxRefusal {
		return string(r[:MaxRefusal])
	}
	return s
}

// HostChief implements HostStore.
func (p *PG) HostChief(ctx context.Context, owner int64) (HostChief, error) {
	if !readable(ctx, owner) {
		return HostChief{}, ErrNotOwnerHost
	}
	var h HostChief
	var at *time.Time
	err := p.pool.QueryRow(ctx, `SELECT host, coalesce(spawn_id, 0), spawn_window, spawn_session, spawn_refusal, spawned_at, CASE WHEN host = '' THEN '' ELSE spawn_runtime END
		FROM chief_preferences WHERE owner_id = $1`, owner).Scan(&h.Host, &h.SpawnID, &h.Window, &h.Session, &h.Refusal, &at, &h.Runtime)
	if errors.Is(err, pgx.ErrNoRows) {
		return HostChief{}, nil
	}
	if err != nil {
		return HostChief{}, err
	}
	if at != nil {
		h.SpawnedAt = *at
	}
	return h.startedAs(), nil
}

// BeginChiefSpawn implements HostStore. A user with no row yet gets one that
// is on: choosing a machine is turning the chief on.
func (p *PG) BeginChiefSpawn(ctx context.Context, owner int64, host, runtime string) (HostChief, error) {
	h := HostChief{Host: host, Runtime: runtime}
	err := p.pool.QueryRow(ctx, `INSERT INTO chief_preferences (owner_id, enabled, host, spawn_runtime, spawn_id, spawn_window, spawn_session, spawn_refusal, spawned_at)
		VALUES ($1, true, $2, $3, nextval('public.host_dispatches_id_seq'), '', '', '', now())
		ON CONFLICT (owner_id) DO UPDATE SET host = EXCLUDED.host, spawn_runtime = EXCLUDED.spawn_runtime, spawn_id = EXCLUDED.spawn_id, spawn_window = '',
			spawn_session = '', spawn_refusal = '', spawned_at = EXCLUDED.spawned_at, updated_at = now()
		RETURNING spawn_id, spawned_at`, owner, host, runtime).Scan(&h.SpawnID, &h.SpawnedAt)
	if err != nil {
		return HostChief{}, err
	}
	return h, nil
}

// RecordChiefSpawnWindow implements HostStore.
func (p *PG) RecordChiefSpawnWindow(ctx context.Context, owner, id int64, host, window, session string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE chief_preferences SET spawn_window = $4, spawn_session = $5, updated_at = now()
		WHERE owner_id = $1 AND spawn_id = $2 AND host = $3 AND spawn_window = '' AND spawn_refusal = ''`, owner, id, host, window, session)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RecordChiefSpawnRefusal implements HostStore.
func (p *PG) RecordChiefSpawnRefusal(ctx context.Context, owner, id int64, host, refusal string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE chief_preferences SET spawn_refusal = $4, updated_at = now()
		WHERE owner_id = $1 AND spawn_id = $2 AND host = $3 AND spawn_window = '' AND spawn_refusal = ''`, owner, id, host, capRefusal(refusal))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// RecordChiefSpawnSession implements HostStore.
func (p *PG) RecordChiefSpawnSession(ctx context.Context, owner, id int64, host, window, session string) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE chief_preferences SET spawn_session = $5, updated_at = now()
		WHERE owner_id = $1 AND spawn_id = $2 AND host = $3 AND spawn_window = $4 AND spawn_window <> ''
			AND spawn_refusal = '' AND spawn_session <> $5`, owner, id, host, window, session)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// HostChiefs implements HostStore.
func (p *PG) HostChiefs(ctx context.Context) (map[int64]string, error) {
	if pr, ok := authz.From(ctx); !ok || !pr.All() {
		return nil, ErrNotOwnerHost
	}
	rows, err := p.pool.Query(ctx, `SELECT owner_id, host FROM chief_preferences WHERE host <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]string{}
	for rows.Next() {
		var owner int64
		var host string
		if err := rows.Scan(&owner, &host); err != nil {
			return nil, err
		}
		out[owner] = host
	}
	return out, rows.Err()
}

// ClearHostChief implements HostStore.
func (p *PG) ClearHostChief(ctx context.Context, owner, id int64) (bool, error) {
	tag, err := p.pool.Exec(ctx, `UPDATE chief_preferences SET host = '', spawn_runtime = 'claude', spawn_id = NULL, spawn_window = '', spawn_session = '',
			spawn_refusal = '', spawned_at = NULL, updated_at = now()
		WHERE owner_id = $1 AND spawn_id = $2`, owner, id)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// MemHost is HostStore in memory, for tests: the same write rules, ids from
// its own counter (NextID, starting at 9000 so they are distinct from any
// fixture's dispatch ids).
type MemHost struct {
	mu     sync.Mutex
	rows   map[int64]HostChief
	NextID int64
	// Now is the clock (time.Now when nil).
	Now func() time.Time
}

// NewMemHost is an empty MemHost.
func NewMemHost() *MemHost { return &MemHost{rows: map[int64]HostChief{}, NextID: 9000} }

// HostChief implements HostStore.
func (m *MemHost) HostChief(ctx context.Context, owner int64) (HostChief, error) {
	if !readable(ctx, owner) {
		return HostChief{}, ErrNotOwnerHost
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[owner].startedAs(), nil
}

// BeginChiefSpawn implements HostStore.
func (m *MemHost) BeginChiefSpawn(_ context.Context, owner int64, host, runtime string) (HostChief, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.NextID++
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	h := HostChief{Host: host, Runtime: runtime, SpawnID: m.NextID, SpawnedAt: now}
	m.rows[owner] = h
	return h, nil
}

// RecordChiefSpawnWindow implements HostStore.
func (m *MemHost) RecordChiefSpawnWindow(_ context.Context, owner, id int64, host, window, session string) (bool, error) {
	return m.record(owner, id, host, func(h *HostChief) { h.Window, h.Session = window, session })
}

// RecordChiefSpawnRefusal implements HostStore.
func (m *MemHost) RecordChiefSpawnRefusal(_ context.Context, owner, id int64, host, refusal string) (bool, error) {
	return m.record(owner, id, host, func(h *HostChief) { h.Refusal = capRefusal(refusal) })
}

// RecordChiefSpawnSession implements HostStore.
func (m *MemHost) RecordChiefSpawnSession(_ context.Context, owner, id int64, host, window, session string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.rows[owner]
	if !ok || h.SpawnID != id || h.Host != host || h.Window == "" || h.Window != window || h.Refusal != "" || h.Session == session {
		return false, nil
	}
	h.Session = session
	m.rows[owner] = h
	return true, nil
}

// HostChiefs implements HostStore.
func (m *MemHost) HostChiefs(ctx context.Context) (map[int64]string, error) {
	if pr, ok := authz.From(ctx); !ok || !pr.All() {
		return nil, ErrNotOwnerHost
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[int64]string{}
	for owner, h := range m.rows {
		if h.Host != "" {
			out[owner] = h.Host
		}
	}
	return out, nil
}

// ClearHostChief implements HostStore.
func (m *MemHost) ClearHostChief(_ context.Context, owner, id int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.rows[owner]
	if !ok || h.SpawnID != id {
		return false, nil
	}
	delete(m.rows, owner)
	return true, nil
}

func (m *MemHost) record(owner, id int64, host string, set func(*HostChief)) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	h, ok := m.rows[owner]
	if !ok || h.SpawnID != id || h.Host != host || h.Window != "" || h.Refusal != "" {
		return false, nil
	}
	set(&h)
	m.rows[owner] = h
	return true, nil
}
