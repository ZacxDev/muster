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
// 🔴 A REPORT IS CHECKED, AND ITS TEXT REDACTED AGAIN, HERE. Whatever an
// install sent, a row holds a valid source and kind, a message Normalise'd
// and redacted (prepareReported), and bounded fields; the table is bounded
// (IntakeMaxRows; a new row past it is dropped and counted) and a row is
// deleted IntakeRowTTL after it was last received.

// The intake's bounds.
const (
	IntakeMaxRows = 50000
	IntakeRowTTL  = 90 * 24 * time.Hour
)

// ErrBadReport: a report the intake refuses whole.
var ErrBadReport = errors.New("errlog: not a valid error report")

// IntakeRow is one row of error_reports.
type IntakeRow struct {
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
	// Prune deletes the rows received before before.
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
	e.Message = cut(Normalise(RedactMessage(e.Message)), MaxMessage)
	e.Location = label(RedactMessage(e.Location), MaxLocation)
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

// intakeUpsert keeps an install's latest total for a row: the count is
// replaced, first and last widened.
const intakeUpsert = `INSERT INTO error_reports (install_id, fingerprint, source, kind, location, message, version, mirror_version, claude_version,
	count, first_seen, last_seen, received_at)
SELECT $1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13
 WHERE EXISTS (SELECT 1 FROM error_reports WHERE install_id = $1 AND fingerprint = $2 AND version = $7 AND mirror_version = $8 AND claude_version = $9)
    OR (SELECT count(*) FROM error_reports) < $14
ON CONFLICT (install_id, fingerprint, version, mirror_version, claude_version) DO UPDATE
   SET count = EXCLUDED.count, message = EXCLUDED.message, location = EXCLUDED.location,
       first_seen = least(error_reports.first_seen, EXCLUDED.first_seen),
       last_seen = greatest(error_reports.last_seen, EXCLUDED.last_seen), received_at = EXCLUDED.received_at
RETURNING id`

// PGIntake is IntakeStore on Postgres (the table is the system's: scope_all).
type PGIntake struct{ pg *PG }

// NewPGIntake is the intake over p's pool.
func NewPGIntake(p *PG) *PGIntake { return &PGIntake{pg: p} }

// Take implements IntakeStore.
func (s *PGIntake) Take(ctx context.Context, rep Batch, now time.Time) (int, error) {
	if err := CheckReport(rep); err != nil {
		return 0, err
	}
	ctx = sys(ctx)
	n := 0
	for _, e := range rep.Errors {
		e, ok := prepareReported(e, now)
		if !ok {
			continue
		}
		var id int64
		err := s.pg.pool.QueryRow(ctx, intakeUpsert, rep.InstallID, e.Fingerprint, e.Source, e.Kind, e.Location, e.Message, e.Version,
			e.MirrorVersion, e.ClaudeVersion, e.Count, e.FirstSeen, e.LastSeen, now, IntakeMaxRows).Scan(&id)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				continue // the table is full
			}
			return n, fmt.Errorf("errlog: intake: %w", err)
		}
		n++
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
	tag, err := s.pg.pool.Exec(sys(ctx), `DELETE FROM error_reports WHERE received_at < $1`, before)
	if err != nil {
		return 0, fmt.Errorf("errlog: intake prune: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// MemIntake is IntakeStore in memory (tests), with PG's keys and bound.
type MemIntake struct {
	mu   sync.Mutex
	rows []IntakeRow
}

// Take implements IntakeStore.
func (m *MemIntake) Take(_ context.Context, rep Batch, now time.Time) (int, error) {
	if err := CheckReport(rep); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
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
			if len(m.rows) >= IntakeMaxRows {
				continue
			}
			m.rows = append(m.rows, IntakeRow{InstallID: rep.InstallID, ReportedError: e, ReceivedAt: now})
		}
		n++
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
	for _, r := range m.rows {
		if r.ReceivedAt.Before(before) {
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
