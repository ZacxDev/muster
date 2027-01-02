package errlog

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	mrand "math/rand/v2"
	"net/http"
	"regexp"
	"sort"
	"sync"
	"time"
)

// OPT-IN REPORTING (docs/errors.md, "Sending reports to the muster project"):
// with MUSTER_ERROR_REPORT_URL set, a Reporter forwards this install's error
// GROUPS to that intake — another muster server's POST /api/error-reports.
// OFF unless that is set: the server builds no Reporter at all
// (internal/cmd/server errorReportProblem).
//
// 🔴 WHAT IS SENT, EXACTLY (ReportedError; the docs print the same list): per
// fingerprint and version set, its kind, source and code location, its
// message NORMALISED (already redacted when stored, then with every id,
// number, path, address, URL, email and quoted value taken out: Normalise),
// its count, first and last seen, the muster, muster-mirror and Claude Code
// versions — and this install's random id (ReportState.InstallID, made once,
// used for nothing else) and muster version. NEVER a host's name (a row's
// origin), an address, a user, an email, a prompt or any content: a row's
// raw message never leaves; only its Normalise does.
//
// 🔴 NEVER ON A REQUEST'S PATH, BOUNDED. One goroutine (Run) reads the rows
// changed since the last report from the table, sends them in batches of at
// most ReportBatchMax, and backs off on a failure (ReportBackoffMax at most);
// nothing is held in memory between passes but the state row.

// ReportFormat names a report's shape.
const ReportFormat = "muster-error-report/1"

// ReportBatchMax bounds the errors in one report; ReportMaxBody one report's
// encoded size (the intake refuses anything larger).
const (
	ReportBatchMax = 200
	ReportMaxBody  = 512 << 10
)

// The reporter's timing: a pass every ReportEvery, a failed one retried after
// ReportBackoff doubling to ReportBackoffMax.
const (
	ReportEvery      = 15 * time.Minute
	ReportFirstAfter = time.Minute
	ReportBackoff    = time.Minute
	ReportBackoffMax = 6 * time.Hour
	// ReportOverlap is how far behind the newest written_at a pass read its
	// cursor stays, for the pass that first read it (Pass).
	ReportOverlap = 5 * time.Second
	reportTimeout = 30 * time.Second
)

// Batch is one report: one POST to an intake.
type Batch struct {
	Format    string          `json:"format"`
	InstallID string          `json:"install_id"`
	Version   string          `json:"version"`
	SentAt    time.Time       `json:"sent_at"`
	Errors    []ReportedError `json:"errors"`
}

// ReportedError is one fingerprint at one version set, as a report carries
// it: THE list of what leaves an install.
type ReportedError struct {
	Fingerprint   string    `json:"fingerprint"`
	Source        string    `json:"source"`
	Kind          string    `json:"kind"`
	Location      string    `json:"location"`
	Message       string    `json:"message"`
	Count         int64     `json:"count"`
	FirstSeen     time.Time `json:"first_seen"`
	LastSeen      time.Time `json:"last_seen"`
	Version       string    `json:"version"`
	MirrorVersion string    `json:"mirror_version,omitempty"`
	ClaudeVersion string    `json:"claude_version,omitempty"`
}

// ReportedErrors is rows as a report carries them: each message SCRUBBED
// (Scrub: names, addresses and paths gone — the export's function too), the
// origin dropped, and the rows that differ only by origin folded into one
// (counts summed, first and last widened), so each error's count is this
// install's TOTAL for it. The ONE place a row becomes what leaves the
// install.
func ReportedErrors(rows []Row) []ReportedError {
	idx := map[reportKey]int{}
	var out []ReportedError
	for _, r := range rows {
		k := keyOfReport(r)
		if i, ok := idx[k]; ok {
			e := &out[i]
			e.Count += r.Count
			if r.FirstSeen.Before(e.FirstSeen) {
				e.FirstSeen = r.FirstSeen.UTC()
			}
			if r.LastSeen.After(e.LastSeen) {
				e.LastSeen = r.LastSeen.UTC()
			}
			continue
		}
		idx[k] = len(out)
		out = append(out, ReportedError{Fingerprint: k.fp, Source: r.Source, Kind: r.Kind, Location: ScrubLocation(r.Location),
			Message: Scrub(r.Message), Count: r.Count, FirstSeen: r.FirstSeen.UTC(), LastSeen: r.LastSeen.UTC(),
			Version: r.Version, MirrorVersion: r.MirrorVersion, ClaudeVersion: r.ClaudeVersion})
	}
	return out
}

// reportKey is what one reported error is: its SHARED fingerprint
// (SharedFingerprint: a hash of the scrubbed message, never the local one)
// at a version set — the intake's row, per install. Rows whose messages
// differ only in a name are one reported error.
type reportKey struct{ fp, v, mv, cv string }

func keyOfReport(r Row) reportKey {
	return reportKey{SharedFingerprint(r.Kind, r.Message, r.Location), r.Version, r.MirrorVersion, r.ClaudeVersion}
}

// ReportState is the reporter's one row (error_report_state, 0259): this
// install's random id and how reporting has gone.
type ReportState struct {
	// InstallID is 32 hex digits, made once (NewReportInstallID) and used
	// for nothing but reports.
	InstallID string
	// SentThrough is the newest written_at (the server's WRITE time, never an
	// event's) of the rows the last successful pass carried: the next pass
	// sends every error with a row written after it.
	SentThrough time.Time
	// LastSuccess and LastAttempt are when a report last succeeded and was
	// last tried; LastError why the last attempt failed ("" when it did not).
	LastSuccess, LastAttempt time.Time
	LastError                string
	// SeenThrough is the newest written_at the last successful pass read
	// (SentThrough stays an overlap behind it for one pass).
	SeenThrough time.Time
}

// StateStore keeps the ReportState.
type StateStore interface {
	// Load is the state, its install id made on the first call.
	Load(ctx context.Context) (ReportState, error)
	// Save writes the state's progress (never its install id).
	Save(ctx context.Context, st ReportState) error
}

// NewReportInstallID is a random install id: 16 bytes, hex.
func NewReportInstallID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("errlog: crypto/rand: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

var installIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// ValidInstallID reports whether s is an id NewReportInstallID could make.
func ValidInstallID(s string) bool { return installIDPattern.MatchString(s) }

// Reporter forwards this install's error groups to an intake. Build one only
// when reporting is on.
type Reporter struct {
	// URL is the intake (MUSTER_ERROR_REPORT_URL); Token its bearer token
	// (MUSTER_ERROR_REPORT_TOKEN), an intake's error-report scope key.
	URL, Token string
	// Version is this muster's build.
	Version string
	Store   Store
	State   StateStore
	Client  *http.Client
	Logf    func(string, ...any)
	// Now is the clock (nil: time.Now).
	Now func() time.Time

	mu     sync.Mutex
	status ReportState
}

// ReportStatus is how reporting has gone, for `muster doctor` and the
// banner: the state as last loaded or saved.
func (r *Reporter) ReportStatus() ReportState {
	if r == nil {
		return ReportState{}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.status
}

func (r *Reporter) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func (r *Reporter) logf(f string, a ...any) {
	if r.Logf != nil {
		r.Logf(f, a...)
	}
}

// ErrIntake is an intake's refusal.
var ErrIntake = errors.New("errlog: the intake refused the report")

// Pass sends every error with a row WRITTEN since the last successful pass
// (Row.WrittenAt, so a host's old event time cannot hide one), each with
// its ABSOLUTE total over every row of it (so the intake, which keeps an
// install's latest count, is never handed a part), in batches that each fit
// ReportMaxBody (reportBatches). Any batch refused (a full intake included)
// fails the pass and leaves the cursor where it was: the next pass sends
// them all again, which the intake takes as the same rows. It returns how
// many errors were sent.
func (r *Reporter) Pass(ctx context.Context) (int, error) {
	st, err := r.State.Load(ctx)
	if err != nil {
		return 0, fmt.Errorf("errlog: report state: %w", err)
	}
	r.setStatus(st)
	rows, err := r.Store.Rows(ctx, time.Time{}, MaxRows+len(Sources))
	if err != nil {
		return 0, err
	}
	changed := map[reportKey]bool{}
	through := st.SentThrough
	for _, row := range rows {
		if row.WrittenAt.After(st.SentThrough) {
			changed[keyOfReport(row)] = true
			if row.WrittenAt.After(through) {
				through = row.WrittenAt
			}
		}
	}
	var mine []Row
	for _, row := range rows {
		if changed[keyOfReport(row)] {
			mine = append(mine, row)
		}
	}
	errs := ReportedErrors(mine)
	// NEWEST first: an intake that holds this install to a share keeps its
	// most recent errors, so what happened last always arrives.
	sort.SliceStable(errs, func(i, j int) bool { return errs[i].LastSeen.After(errs[j].LastSeen) })
	// The cursor's overlap, in the DATABASE's clock (written_at's): a pass
	// that reads a newer written_at than any before (SeenThrough) keeps its
	// cursor ReportOverlap behind it, so a row whose write had not committed
	// when it was read — with an earlier written_at — is read by the next
	// pass; that next pass, reading nothing newer, moves the cursor up to it.
	// So a row near the end is sent at most twice, which the intake takes as
	// the same row.
	seen := through
	if seen.After(st.SeenThrough) {
		through = seen.Add(-ReportOverlap)
		if through.Before(st.SentThrough) {
			through = st.SentThrough
		}
	}
	st.LastAttempt = r.now()
	head := Batch{Format: ReportFormat, InstallID: st.InstallID, Version: r.Version, SentAt: r.now().UTC()}
	sent := 0
	for _, batch := range reportBatches(head, errs) {
		head.Errors = batch
		if err := r.post(ctx, head); err != nil {
			st.LastError = err.Error()
			r.save(ctx, st)
			return sent, err
		}
		sent += len(batch)
	}
	st.SentThrough, st.SeenThrough, st.LastSuccess, st.LastError = through, seen, st.LastAttempt, ""
	r.save(ctx, st)
	return sent, nil
}

// encodeReport is v as a report's body: JSON with < > & left as they are
// (Go's default writes each as six bytes, and a scrubbed message is full of
// "<x>").
func encodeReport(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// reportBatches cuts errs into batches of at most ReportBatchMax errors whose
// encoded report, head included, fits ReportMaxBody. An error that alone
// would not fit has its message cut until it does: it never blocks the
// rest.
func reportBatches(head Batch, errs []ReportedError) [][]ReportedError {
	head.Errors = []ReportedError{}
	hb, _ := encodeReport(head)
	room := ReportMaxBody - len(hb)
	var out [][]ReportedError
	var cur []ReportedError
	size := 0
	for _, e := range errs {
		eb, _ := encodeReport(e)
		for len(eb)+1 > room && e.Message != "" {
			r := []rune(e.Message)
			e.Message = string(r[:len(r)/2])
			eb, _ = encodeReport(e)
		}
		if len(cur) > 0 && (len(cur) >= ReportBatchMax || size+len(eb)+1 > room) {
			out = append(out, cur)
			cur, size = nil, 0
		}
		cur = append(cur, e)
		size += len(eb) + 1 // and its comma
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func (r *Reporter) setStatus(st ReportState) {
	r.mu.Lock()
	r.status = st
	r.mu.Unlock()
}

func (r *Reporter) save(ctx context.Context, st ReportState) {
	r.setStatus(st)
	if err := r.State.Save(ctx, st); err != nil {
		r.logf("error reports: saving the report state: %v", err)
	}
}

// post sends one report.
func (r *Reporter) post(ctx context.Context, rep Batch) error {
	body, err := encodeReport(rep)
	if err != nil {
		return err
	}
	if len(body) > ReportMaxBody {
		return fmt.Errorf("errlog: a report of %d errors is %d bytes, over %d", len(rep.Errors), len(body), ReportMaxBody)
	}
	ctx, cancel := context.WithTimeout(ctx, reportTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Token)
	c := r.Client
	if c == nil {
		c = &http.Client{Timeout: reportTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("errlog: the intake did not answer: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		// 507 is a full intake: not delivered, like any refusal.
		return fmt.Errorf("%w: it answered %d", ErrIntake, resp.StatusCode)
	}
	return nil
}

// Run reports until ctx ends: the first pass ReportFirstAfter after it
// starts, then every ReportEvery, a failed pass retried sooner with backoff.
// after, when set, replaces time.After (tests).
func (r *Reporter) Run(ctx context.Context, after func(time.Duration) <-chan time.Time) {
	if after == nil {
		after = time.After
	}
	wait, fails := ReportFirstAfter, 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-after(wait):
		}
		// Both may be ready, and select then picks either.
		if ctx.Err() != nil {
			return
		}
		n, err := r.Pass(ctx)
		switch {
		case err != nil:
			fails++
			wait = backoff(fails)
			r.logf("error reports: a report to the intake failed (%v); trying again in %s", err, wait.Round(time.Second))
		default:
			fails, wait = 0, ReportEvery
			if n > 0 {
				r.logf("error reports: sent %d error group(s) to the intake", n)
			}
		}
	}
}

// backoff is the wait after fails failures in a row: ReportBackoff doubling,
// at most ReportBackoffMax, each between half and all of that.
func backoff(fails int) time.Duration {
	d := time.Duration(float64(ReportBackoff) * math.Pow(2, float64(min(fails-1, 20))))
	d = min(d, ReportBackoffMax)
	return d/2 + mrand.N(d/2+1)
}

// MemState is StateStore in memory (tests).
type MemState struct {
	mu sync.Mutex
	st ReportState
}

// Load implements StateStore.
func (m *MemState) Load(context.Context) (ReportState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.st.InstallID == "" {
		m.st.InstallID = NewReportInstallID()
	}
	return m.st, nil
}

// Save implements StateStore.
func (m *MemState) Save(_ context.Context, st ReportState) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.st.InstallID
	m.st = st
	m.st.InstallID = id
	return nil
}

// PGState is StateStore on Postgres: the one error_report_state row.
type PGState struct{ pg *PG }

// NewPGState is the state over p's pool.
func NewPGState(p *PG) *PGState { return &PGState{pg: p} }

// Load implements StateStore. Two servers starting at once on one database
// keep one id (the INSERT's ON CONFLICT, then one read).
func (s *PGState) Load(ctx context.Context) (ReportState, error) {
	ctx = sys(ctx)
	if _, err := s.pg.pool.Exec(ctx, `INSERT INTO error_report_state (singleton, install_id) VALUES (true, $1) ON CONFLICT DO NOTHING`,
		NewReportInstallID()); err != nil {
		return ReportState{}, err
	}
	var st ReportState
	var through, success, attempt, seen *time.Time
	if err := s.pg.pool.QueryRow(ctx, `SELECT install_id, sent_through, last_success_at, last_attempt_at, last_error, seen_through FROM error_report_state WHERE singleton`).
		Scan(&st.InstallID, &through, &success, &attempt, &st.LastError, &seen); err != nil {
		return ReportState{}, err
	}
	for _, p := range []struct {
		src *time.Time
		dst *time.Time
	}{{through, &st.SentThrough}, {success, &st.LastSuccess}, {attempt, &st.LastAttempt}, {seen, &st.SeenThrough}} {
		if p.src != nil {
			*p.dst = *p.src
		}
	}
	return st, nil
}

// Save implements StateStore.
func (s *PGState) Save(ctx context.Context, st ReportState) error {
	opt := func(t time.Time) *time.Time {
		if t.IsZero() {
			return nil
		}
		return &t
	}
	_, err := s.pg.pool.Exec(sys(ctx), `UPDATE error_report_state SET sent_through = $1, last_success_at = $2, last_attempt_at = $3, last_error = $4, seen_through = $5 WHERE singleton`,
		opt(st.SentThrough), opt(st.LastSuccess), opt(st.LastAttempt), cut(st.LastError, MaxMessage), opt(st.SeenThrough))
	return err
}
