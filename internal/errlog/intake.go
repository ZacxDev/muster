package errlog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// THE INTAKE (docs/errors.md, "Running an intake"): a muster server that
// takes other installs' reports (POST /api/error-reports, an error-report
// scope key) keeps them in error_reports (0259), one row per (install id,
// fingerprint, version set), its count the install's LATEST total — a report
// re-sent is the same row, never a second count. The admin page groups them
// across installs: by fingerprint, then by version.
//
// 🔴 A REPORT IS CHECKED, AND ITS TEXT SCRUBBED AGAIN, HERE. Whatever an
// install sent, a row holds a valid source and kind, a message scrubbed
// (prepareReported: Scrub, the reporter's own function) and bounded fields.
//
// 🔴 BOUNDED, AND A FULL INTAKE SAYS SO. At most IntakeMaxRows rows, and
// IntakeInstallRows of any one install: past its share an install's OLDEST
// row makes way for a newer one (so its newest errors always land). New rows
// and new installs are budgeted per hour across every install (IntakeBudget,
// counted from the table so it holds across restarts and replicas: the key
// is public, and one holder minting install ids must not fill the table),
// and a full table evicts its least recently active other install, once per
// report — only for a row the budget has room for. A report whose new rows still find no room is answered
// ErrIntakeFull (507), which the reporter takes as NOT delivered: it keeps
// its cursor and sends them again later. A row is deleted
// IntakeRowTTL after it was last received, and IntakeMaxLifetime after it was
// first, however often it is re-sent.

// The intake's bounds.
const (
	IntakeMaxRows     = 50000
	IntakeInstallRows = 1000
	IntakeRowTTL      = 90 * 24 * time.Hour
	IntakeMaxLifetime = 180 * 24 * time.Hour
)

// ErrIntakeFull: some of a report's NEW rows found no room (the table's
// bound or the install's); the rest were kept.
var ErrIntakeFull = errors.New("errlog: the intake is full")

// ErrBadReport: a report the intake refuses whole.
var ErrBadReport = errors.New("errlog: not a valid error report")

// lifetimeCutoff is, for a Prune of the rows received before before (which
// is now - IntakeRowTTL), when a row must have been first received to stay:
// now - IntakeMaxLifetime.
func lifetimeCutoff(before time.Time) time.Time { return before.Add(IntakeRowTTL - IntakeMaxLifetime) }

// IntakeRow is one row of error_reports.
type IntakeRow struct {
	// CreatedAt is when the row was FIRST received (Mem only; PG's
	// created_at): a re-send never moves it.
	CreatedAt time.Time
	InstallID string
	ReportedError
	ReceivedAt time.Time
}

// IntakeGroup is one fingerprint across installs (the admin page's line).
type IntakeGroup struct {
	Fingerprint, Source, Kind, Location, Message string
	Installs                                     int
	Count                                        int64
	FirstSeen, LastSeen                          time.Time
	// Versions is, per muster version, how many installs and errors: the
	// "N installs hit X on version Y" lines, newest last seen first.
	Versions []IntakeVersion
}

// IntakeVersion is one fingerprint at one muster version, across installs.
type IntakeVersion struct {
	Version        string
	Installs       int
	Count          int64
	LastSeen       time.Time
	MirrorVersions []string
	ClaudeVersions []string
}

// IntakeStore keeps the reports an intake took.
type IntakeStore interface {
	// Take stores a report's errors (each checked and redacted; an invalid
	// one is skipped) and returns how many were kept.
	Take(ctx context.Context, rep Batch, now time.Time) (int, error)
	// Rows is every row received at or after since, the newest first.
	Rows(ctx context.Context, since time.Time) ([]IntakeRow, error)
	// Prune deletes the rows received before before, and the rows first
	// received more than IntakeMaxLifetime ago (lifetimeCutoff), however
	// recently re-sent.
	Prune(ctx context.Context, before time.Time) (int, error)
}

// CheckReport is rep's whole-report check: its format, an install id, at
// most ReportBatchMax errors.
func CheckReport(rep Batch) error {
	switch {
	case rep.Format != ReportFormat:
		return fmt.Errorf("%w: format %q, want %q", ErrBadReport, rep.Format, ReportFormat)
	case !ValidInstallID(rep.InstallID):
		return fmt.Errorf("%w: install_id is not 32 hex digits", ErrBadReport)
	case len(rep.Errors) == 0 || len(rep.Errors) > ReportBatchMax:
		return fmt.Errorf("%w: %d errors, want 1 to %d", ErrBadReport, len(rep.Errors), ReportBatchMax)
	}
	return nil
}

var fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)

// prepareReported is e as the intake stores it, or false: a known source, a
// well-formed kind and fingerprint, its message redacted and Normalise'd
// again, every field bounded, its times sane.
func prepareReported(e ReportedError, now time.Time) (ReportedError, bool) {
	if !ValidSource(e.Source) || !ValidKind(e.Kind) || !fingerprintPattern.MatchString(e.Fingerprint) {
		return ReportedError{}, false
	}
	e.Message = cut(Scrub(e.Message), MaxMessage)
	e.Location = label(ScrubLocation(e.Location), MaxLocation)
	// The stored fingerprint is the intake's OWN, over the fields as
	// re-scrubbed: never the sender's, which could be anything.
	e.Fingerprint = SharedFingerprint(e.Kind, e.Message, e.Location)
	e.Version, e.MirrorVersion, e.ClaudeVersion = label(e.Version, MaxVersion), label(e.MirrorVersion, MaxVersion), label(e.ClaudeVersion, MaxVersion)
	e.Count = min(max(e.Count, 1), 1<<40)
	if e.LastSeen.IsZero() || e.LastSeen.After(now) {
		e.LastSeen = now
	}
	if e.FirstSeen.IsZero() || e.FirstSeen.After(e.LastSeen) {
		e.FirstSeen = e.LastSeen
	}
	return e, true
}

// GroupIntake folds rows into one group per fingerprint, the most recently
// seen first. The ONE grouping the page and its tests read.
func GroupIntake(rows []IntakeRow) []IntakeGroup {
	type vkey struct{ fp, v string }
	gi := map[string]int{}
	installs := map[string]map[string]bool{}
	vInstalls := map[vkey]map[string]bool{}
	var out []IntakeGroup
	for _, r := range rows {
		i, ok := gi[r.Fingerprint]
		if !ok {
			i = len(out)
			gi[r.Fingerprint] = i
			out = append(out, IntakeGroup{Fingerprint: r.Fingerprint, Source: r.Source, Kind: r.Kind, Location: r.Location, FirstSeen: r.FirstSeen})
			installs[r.Fingerprint] = map[string]bool{}
		}
		g := &out[i]
		g.Count += r.Count
		installs[r.Fingerprint][r.InstallID] = true
		if r.FirstSeen.Before(g.FirstSeen) {
			g.FirstSeen = r.FirstSeen
		}
		if !r.LastSeen.Before(g.LastSeen) {
			g.LastSeen, g.Message = r.LastSeen, r.Message
		}
		vk := vkey{r.Fingerprint, r.Version}
		if vInstalls[vk] == nil {
			vInstalls[vk] = map[string]bool{}
			g.Versions = append(g.Versions, IntakeVersion{Version: r.Version})
		}
		vInstalls[vk][r.InstallID] = true
		for j := range g.Versions {
			v := &g.Versions[j]
			if v.Version != r.Version {
				continue
			}
			v.Count += r.Count
			if r.LastSeen.After(v.LastSeen) {
				v.LastSeen = r.LastSeen
			}
			v.MirrorVersions = addOnce(v.MirrorVersions, r.MirrorVersion)
			v.ClaudeVersions = addOnce(v.ClaudeVersions, r.ClaudeVersion)
		}
	}
	for i := range out {
		g := &out[i]
		g.Installs = len(installs[g.Fingerprint])
		for j := range g.Versions {
			g.Versions[j].Installs = len(vInstalls[vkey{g.Fingerprint, g.Versions[j].Version}])
		}
		sort.SliceStable(g.Versions, func(a, b int) bool { return g.Versions[a].LastSeen.After(g.Versions[b].LastSeen) })
	}
	sort.SliceStable(out, func(a, b int) bool {
		if !out[a].LastSeen.Equal(out[b].LastSeen) {
			return out[a].LastSeen.After(out[b].LastSeen)
		}
		return out[a].Fingerprint < out[b].Fingerprint
	})
	return out
}

// intakeCount replaces an existing row's count with the install's latest
// total (first and last widened); intakeInsert makes a new row (a row made
// by another request meanwhile is the conflict's update). The room for a new
// row is counted ONCE per report (Take), not per insert.
const (
	intakeCount = `UPDATE error_reports SET count = $6, message = $7, location = $8,
		first_seen = least(first_seen, $9), last_seen = greatest(last_seen, $10), received_at = $11
	 WHERE install_id = $1 AND fingerprint = $2 AND version = $3 AND mirror_version = $4 AND claude_version = $5
	RETURNING id`
	intakeInsert = `INSERT INTO error_reports (install_id, fingerprint, source, kind, location, message, version, mirror_version, claude_version,
	count, first_seen, last_seen, received_at, created_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13)
ON CONFLICT (install_id, fingerprint, version, mirror_version, claude_version) DO UPDATE
   SET count = EXCLUDED.count, message = EXCLUDED.message, location = EXCLUDED.location,
       first_seen = least(error_reports.first_seen, EXCLUDED.first_seen),
       last_seen = greatest(error_reports.last_seen, EXCLUDED.last_seen), received_at = EXCLUDED.received_at
RETURNING id`
)

// PGIntake is IntakeStore on Postgres (the table is the system's: scope_all).
type PGIntake struct {
	pg *PG
	// Budget bounds the new rows and new installs taken per hour.
	Budget IntakeBudget
}

// NewPGIntake is the intake over p's pool.
func NewPGIntake(p *PG) *PGIntake { return &PGIntake{pg: p} }

// The intake's hourly budget, across every install: so one key holder minting
// install ids cannot fill the table in minutes and keep honest installs out.
const (
	IntakeNewRowsPerHour     = 2000
	IntakeNewInstallsPerHour = 100
)

// IntakeBudget is the hourly limits (the zero value is the defaults above).
// The hour's use is not kept in memory: it is COUNTED from the table
// (created_at, first received), once per report, so it holds across a
// restart and across every replica sharing the database.
type IntakeBudget struct {
	// RowsPerHour and InstallsPerHour replace the defaults (tests).
	RowsPerHour, InstallsPerHour int
}

// hourUse is one report's view of the last hour: the new rows and new
// installs the table holds from it, then each one this report adds.
type hourUse struct{ rows, installs, rowsMax, installsMax int }

func (b IntakeBudget) use(rows, installs int) *hourUse {
	u := &hourUse{rows: rows, installs: installs, rowsMax: b.RowsPerHour, installsMax: b.InstallsPerHour}
	if u.rowsMax == 0 {
		u.rowsMax = IntakeNewRowsPerHour
	}
	if u.installsMax == 0 {
		u.installsMax = IntakeNewInstallsPerHour
	}
	return u
}

// take charges one new row (and one new install when install); false when
// the hour has no room, and then nothing is charged.
func (u *hourUse) take(install bool) bool {
	if u.rows >= u.rowsMax || (install && u.installs >= u.installsMax) {
		return false
	}
	u.rows++
	if install {
		u.installs++
	}
	return true
}

// Take implements IntakeStore.
func (s *PGIntake) Take(ctx context.Context, rep Batch, now time.Time) (int, error) {
	if err := CheckReport(rep); err != nil {
		return 0, err
	}
	ctx = sys(ctx)
	// One count per report: the table, this install, and the hour's new rows
	// and new installs (installs whose first row is from the last hour).
	var total, mine, hourRows, hourInstalls int
	if err := s.pg.pool.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE install_id = $1), count(*) FILTER (WHERE created_at > $2),
		(SELECT count(*) FROM (SELECT 1 FROM error_reports GROUP BY install_id HAVING min(created_at) > $2) x) FROM error_reports`,
		rep.InstallID, now.Add(-time.Hour)).Scan(&total, &mine, &hourRows, &hourInstalls); err != nil {
		return 0, fmt.Errorf("errlog: intake: %w", err)
	}
	use := s.Budget.use(hourRows, hourInstalls)
	newInstall := mine == 0
	n, full, evicted := 0, false, false
	for _, e := range rep.Errors {
		e, ok := prepareReported(e, now)
		if !ok {
			continue
		}
		var id int64
		err := s.pg.pool.QueryRow(ctx, intakeCount, rep.InstallID, e.Fingerprint, e.Version, e.MirrorVersion, e.ClaudeVersion,
			e.Count, e.Message, e.Location, e.FirstSeen, e.LastSeen, now).Scan(&id)
		if err == nil {
			n++
			continue
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return n, fmt.Errorf("errlog: intake: %w", err)
		}
		// 🔴 THE BUDGET FIRST: nothing is evicted for a row the hour has no
		// room for (a fresh install id must not delete anyone's rows and
		// store nothing).
		if !use.take(newInstall) {
			full = true
			continue
		}
		newInstall = false
		if mine >= IntakeInstallRows {
			// Its own share is full: its OLDEST row goes, if this one is newer
			// (else this one is the oldest, and is not kept).
			tag, err := s.pg.pool.Exec(ctx, `DELETE FROM error_reports WHERE id = (SELECT id FROM error_reports WHERE install_id = $1
				ORDER BY last_seen, id LIMIT 1) AND last_seen < $2`, rep.InstallID, e.LastSeen)
			if err != nil {
				return n, fmt.Errorf("errlog: intake: %w", err)
			}
			if tag.RowsAffected() == 0 {
				continue
			}
			total, mine = total-1, mine-1
		}
		if total >= IntakeMaxRows && !evicted {
			// The table is full: the least recently active OTHER install goes,
			// once per report.
			tag, err := s.pg.pool.Exec(ctx, `DELETE FROM error_reports WHERE install_id = (SELECT install_id FROM error_reports
				WHERE install_id <> $1 GROUP BY install_id ORDER BY max(received_at), install_id LIMIT 1)`, rep.InstallID)
			if err != nil {
				return n, fmt.Errorf("errlog: intake: %w", err)
			}
			total, evicted = total-int(tag.RowsAffected()), true
		}
		if total >= IntakeMaxRows {
			full = true
			continue
		}
		if err := s.pg.pool.QueryRow(ctx, intakeInsert, rep.InstallID, e.Fingerprint, e.Source, e.Kind, e.Location, e.Message, e.Version,
			e.MirrorVersion, e.ClaudeVersion, e.Count, e.FirstSeen, e.LastSeen, now).Scan(&id); err != nil {
			return n, fmt.Errorf("errlog: intake: %w", err)
		}
		total, mine, n = total+1, mine+1, n+1
	}
	if full {
		return n, ErrIntakeFull
	}
	return n, nil
}

// Rows implements IntakeStore.
func (s *PGIntake) Rows(ctx context.Context, since time.Time) ([]IntakeRow, error) {
	rows, err := s.pg.pool.Query(sys(ctx), `SELECT install_id, fingerprint, source, kind, location, message, version, mirror_version, claude_version,
		count, first_seen, last_seen, received_at FROM error_reports WHERE received_at >= $1 ORDER BY last_seen DESC, id DESC LIMIT $2`, since, IntakeMaxRows)
	if err != nil {
		return nil, fmt.Errorf("errlog: intake rows: %w", err)
	}
	defer rows.Close()
	var out []IntakeRow
	for rows.Next() {
		var r IntakeRow
		if err := rows.Scan(&r.InstallID, &r.Fingerprint, &r.Source, &r.Kind, &r.Location, &r.Message, &r.Version, &r.MirrorVersion,
			&r.ClaudeVersion, &r.Count, &r.FirstSeen, &r.LastSeen, &r.ReceivedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Prune implements IntakeStore.
func (s *PGIntake) Prune(ctx context.Context, before time.Time) (int, error) {
	tag, err := s.pg.pool.Exec(sys(ctx), `DELETE FROM error_reports WHERE received_at < $1 OR created_at < $2`, before, lifetimeCutoff(before))
	if err != nil {
		return 0, fmt.Errorf("errlog: intake prune: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// MemIntake is IntakeStore in memory (tests), with PG's keys and bound.
type MemIntake struct {
	mu   sync.Mutex
	rows []IntakeRow
	// Budget is PGIntake's.
	Budget IntakeBudget
	// MaxRows replaces IntakeMaxRows (tests: a full table without 50000 rows).
	MaxRows int
}

func (m *MemIntake) maxRows() int {
	if m.MaxRows > 0 {
		return m.MaxRows
	}
	return IntakeMaxRows
}

// evictLeastActive is PG's table-full eviction: every row of the install,
// other than but, whose latest receive is oldest. Under m.mu.
func (m *MemIntake) evictLeastActive(but string) {
	last := map[string]time.Time{}
	for _, r := range m.rows {
		if r.InstallID != but && r.ReceivedAt.After(last[r.InstallID]) {
			last[r.InstallID] = r.ReceivedAt
		}
	}
	victim := ""
	for id, at := range last {
		if victim == "" || at.Before(last[victim]) || (at.Equal(last[victim]) && id < victim) {
			victim = id
		}
	}
	kept := m.rows[:0]
	for _, r := range m.rows {
		if r.InstallID != victim {
			kept = append(kept, r)
		}
	}
	m.rows = kept
}

// Take implements IntakeStore.
func (m *MemIntake) Take(_ context.Context, rep Batch, now time.Time) (int, error) {
	if err := CheckReport(rep); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mine := 0
	for _, r := range m.rows {
		if r.InstallID == rep.InstallID {
			mine++
		}
	}
	// PG's count: the hour's new rows and new installs, from the rows.
	hourRows, first := 0, map[string]time.Time{}
	for _, r := range m.rows {
		if r.CreatedAt.After(now.Add(-time.Hour)) {
			hourRows++
		}
		if f, ok := first[r.InstallID]; !ok || r.CreatedAt.Before(f) {
			first[r.InstallID] = r.CreatedAt
		}
	}
	hourInstalls := 0
	for _, f := range first {
		if f.After(now.Add(-time.Hour)) {
			hourInstalls++
		}
	}
	use := m.Budget.use(hourRows, hourInstalls)
	newInstall := mine == 0
	n, full, evicted := 0, false, false
	for _, e := range rep.Errors {
		e, ok := prepareReported(e, now)
		if !ok {
			continue
		}
		found := false
		for i := range m.rows {
			r := &m.rows[i]
			if r.InstallID == rep.InstallID && r.Fingerprint == e.Fingerprint && r.Version == e.Version && r.MirrorVersion == e.MirrorVersion && r.ClaudeVersion == e.ClaudeVersion {
				first := r.FirstSeen
				last := r.LastSeen
				r.ReportedError, r.ReceivedAt = e, now
				if first.Before(r.FirstSeen) {
					r.FirstSeen = first
				}
				if last.After(r.LastSeen) {
					r.LastSeen = last
				}
				found = true
				break
			}
		}
		if !found {
			// PG's order: the budget first, then any eviction.
			if !use.take(newInstall) {
				full = true
				continue
			}
			newInstall = false
			if mine >= IntakeInstallRows {
				// PG's: its oldest row goes, if this one is newer.
				oldest := -1
				for i, r := range m.rows {
					if r.InstallID == rep.InstallID && (oldest < 0 || r.LastSeen.Before(m.rows[oldest].LastSeen)) {
						oldest = i
					}
				}
				if oldest < 0 || !m.rows[oldest].LastSeen.Before(e.LastSeen) {
					continue
				}
				m.rows = append(m.rows[:oldest], m.rows[oldest+1:]...)
				mine--
			}
			if len(m.rows) >= m.maxRows() && !evicted {
				m.evictLeastActive(rep.InstallID)
				evicted = true
			}
			if len(m.rows) >= m.maxRows() {
				full = true
				continue
			}
			m.rows = append(m.rows, IntakeRow{InstallID: rep.InstallID, ReportedError: e, ReceivedAt: now, CreatedAt: now})
			mine++
		}
		n++
	}
	if full {
		return n, ErrIntakeFull
	}
	return n, nil
}

// Rows implements IntakeStore.
func (m *MemIntake) Rows(_ context.Context, since time.Time) ([]IntakeRow, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []IntakeRow
	for _, r := range m.rows {
		if !r.ReceivedAt.Before(since) {
			out = append(out, r)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastSeen.After(out[j].LastSeen) })
	return out, nil
}

// Prune implements IntakeStore.
func (m *MemIntake) Prune(_ context.Context, before time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	kept := m.rows[:0]
	n := 0
	cutoff := lifetimeCutoff(before)
	for _, r := range m.rows {
		if r.ReceivedAt.Before(before) || r.CreatedAt.Before(cutoff) {
			n++
			continue
		}
		kept = append(kept, r)
	}
	m.rows = kept
	return n, nil
}

// SummaryLine is a group's plain one-line summary: "N installs hit this on
// version V" for its most recent version.
func (g IntakeGroup) SummaryLine() string {
	if len(g.Versions) == 0 {
		return ""
	}
	v := g.Versions[0]
	who := "1 install"
	if v.Installs != 1 {
		who = fmt.Sprintf("%d installs", v.Installs)
	}
	ver := v.Version
	if strings.TrimSpace(ver) == "" {
		ver = "an unknown version"
	}
	return who + " hit this on " + ver
}
