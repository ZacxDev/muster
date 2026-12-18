// Package metrics is THE REGISTRY OF OFFICER METRICS: every number muster
// computes about an officer's work (its progress scoreboard today; an
// experiment's primary metric and guardrails later) is a definition here,
// named name@version, never prose an officer or a person wrote.
//
// 🔴 APPEND-ONLY AND VERSIONED. A definition, once in the registry, never
// changes: a change of meaning is a NEW VERSION beside the old one, so a
// number computed on post.interactions@1 means the same thing next year.
// TestEveryMetricVersionIsPinned pins each (name, version) to the sha256 of
// its whole definition (Metric.Canonical) and the frozen evaluation code
// (snapshot_v1.go) to its own sha256, so an edit in place fails CI.
//
// 🔴 MISSING IS NOT ZERO. A unit (one sent post) with no measurement in its
// window is MISSING, and a source that observed nothing at all is NOT
// MEASURED (the coverage check): neither is ever summed or shown as a 0.
//
// docs/officers-builtin.md "Progress: the scoreboard".
package metrics

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Kind is what a unit's value is.
type Kind string

// The kinds.
const (
	// Binary: 0 or 1 per unit (the scoreboard shows a rate).
	Binary Kind = "binary"
	// Count: a non-negative count per unit (the scoreboard shows a mean).
	Count Kind = "count"
)

// UnitKind is what one unit of a metric is.
type UnitKind string

// The unit kinds.
const (
	// UnitPost is one sent post (a plugin_reply_drafts row of target_kind
	// post, status sent).
	UnitPost UnitKind = "post"
	// UnitCreative is one piece of content cross-posted to several venues
	// (the sum over its posts). No metric uses it yet.
	UnitCreative UnitKind = "creative"
)

// Source is the data a metric reads.
type Source string

// The sources. Only SourcePostMetrics has metrics today; the others are the
// shapes the design leaves room for (inbound engagement events, content
// entries, drafts).
const (
	SourceEvents      Source = "events"
	SourcePostMetrics Source = "post_metrics"
	SourceEntries     Source = "entries"
	SourceDrafts      Source = "drafts"
)

// Unit is one unit a metric is evaluated on: a sent post.
type Unit struct {
	DraftID int64
	Venue   string
	SentAt  time.Time
}

// Snapshot is one ANSWERED post-metric read (plugin_post_metrics, state
// answered): the venue's cumulative counters for one post at ObservedAt. A
// nil counter is "the venue did not report it", never 0.
type Snapshot struct {
	DraftID    int64
	Venue      string
	ObservedAt time.Time
	Counters   map[string]*int64
}

// State is what a unit's evaluation found.
type State string

// The unit states.
const (
	// Measured: the unit has a value.
	Measured State = "measured"
	// Missing: the unit's window has closed with no measurement in it.
	Missing State = "missing"
	// Pending: the unit's window has not closed yet.
	Pending State = "pending"
)

// Outcome is one unit's evaluation. Value is set only when State is
// Measured.
type Outcome struct {
	State State
	Value float64
}

// EvalFn evaluates one unit from that unit's own snapshots, at now.
type EvalFn func(u Unit, snaps []Snapshot, now time.Time) Outcome

// CoverageFn is the POSITIVE CONTROL: did the source observe venue in
// [from, to) at all? obs is every answered snapshot of the owner's the read
// fetched (any post, any officer). false means a zero or a missing unit
// there cannot be told from a source that saw nothing.
type CoverageFn func(venue string, from, to time.Time, obs []Snapshot) bool

// Metric is one immutable, versioned definition.
type Metric struct {
	Name, Version string
	// Label is what a person reads (plain words, no name@version).
	Label  string
	Kind   Kind
	Unit   UnitKind
	Source Source
	// Window is the per-unit measurement horizon: a unit is measured at
	// SentAt + Window.
	Window time.Duration
	// Definition is the rest of its meaning as text — the counter it reads,
	// its tolerances, the evaluation rule and the SQL the source runs. It is
	// part of what the registry checksum pins.
	Definition string
	// Coverage and Eval are its code (snapshot_v1.go for the snapshot
	// metrics).
	Coverage CoverageFn `json:"-"`
	Eval     EvalFn     `json:"-"`
	// MeasureFrom and MeasureUntil bound, relative to SentAt, when a unit's
	// measurement may be observed: a unit's window closes at SentAt +
	// MeasureUntil, and a bucket's coverage is checked over
	// [first SentAt + MeasureFrom, last SentAt + MeasureUntil).
	MeasureFrom, MeasureUntil time.Duration
}

// Ref is the metric's registry name: name@version.
func (m Metric) Ref() string { return m.Name + "@" + m.Version }

// Canonical is the whole definition as one text: what the checksum pins.
func (m Metric) Canonical() string {
	return strings.Join([]string{
		"name=" + m.Name,
		"version=" + m.Version,
		"label=" + m.Label,
		"kind=" + string(m.Kind),
		"unit=" + string(m.Unit),
		"source=" + string(m.Source),
		"window=" + m.Window.String(),
		"measure_from=" + m.MeasureFrom.String(),
		"measure_until=" + m.MeasureUntil.String(),
		"definition=" + m.Definition,
	}, "\n")
}

// Checksum is the sha256 (hex) of Canonical.
func (m Metric) Checksum() string {
	sum := sha256.Sum256([]byte(m.Canonical()))
	return hex.EncodeToString(sum[:])
}

// registry is EVERY metric, in the order they were added. 🔴 APPEND ONLY:
// never edit or remove an entry; a new meaning is a new version appended.
var registry = []Metric{
	snapshotCounterV1("post.interactions", "1", "Interactions per post", "interactions"),
	snapshotCounterV1("post.reach", "1", "People reached per post", "reach"),
}

// All is every metric (a copy), in registry order.
func All() []Metric { return append([]Metric(nil), registry...) }

// Lookup is the metric named ref (name@version).
func Lookup(ref string) (Metric, bool) {
	for _, m := range registry {
		if m.Ref() == ref {
			return m, true
		}
	}
	return Metric{}, false
}

// PolicyKPIs is the key of an officer type's policy that declares its
// scoreboard: a list of at most MaxKPIs registry names (name@version).
const PolicyKPIs = "kpis"

// MaxKPIs bounds an officer type's scoreboard.
const MaxKPIs = 4

// ErrKPIs is every refusal of a policy's kpis.
var ErrKPIs = errors.New("kpis")

func kpiErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrKPIs}, a...)...)
}

// KPIs is THE RULE for an officer type's policy.kpis: absent or null is no
// scoreboard (nil, nil); otherwise a list of 1 to MaxKPIs distinct registry
// names (name@version), each answered as its Metric in the policy's order.
// Every door that writes a type's policy refuses with it (CheckKPIs), and
// the scoreboard read refuses a stored policy it does not pass.
func KPIs(policy json.RawMessage) ([]Metric, error) {
	if len(policy) == 0 {
		return nil, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(policy, &m); err != nil {
		// Not this rule's to refuse: the policy's own doors say it is not an
		// object.
		return nil, nil
	}
	raw, ok := m[PolicyKPIs]
	if !ok || string(raw) == "null" {
		return nil, nil
	}
	var refs []string
	if err := json.Unmarshal(raw, &refs); err != nil {
		return nil, kpiErr("%q is a list of metric names (name@version)", PolicyKPIs)
	}
	if len(refs) == 0 || len(refs) > MaxKPIs {
		return nil, kpiErr("%q names 1 to %d metrics, not %d", PolicyKPIs, MaxKPIs, len(refs))
	}
	out := make([]Metric, 0, len(refs))
	seen := map[string]bool{}
	for _, ref := range refs {
		met, ok := Lookup(ref)
		if !ok {
			return nil, kpiErr("%q names %q, which is not a known metric (known: %s)", PolicyKPIs, ref, strings.Join(knownRefs(), ", "))
		}
		if seen[ref] {
			return nil, kpiErr("%q names %q twice", PolicyKPIs, ref)
		}
		seen[ref] = true
		out = append(out, met)
	}
	return out, nil
}

// CheckKPIs is KPIs's refusal alone: nil when policy's kpis pass (or it has
// none).
func CheckKPIs(policy json.RawMessage) error {
	_, err := KPIs(policy)
	return err
}

func knownRefs() []string {
	out := make([]string, 0, len(registry))
	for _, m := range registry {
		out = append(out, m.Ref())
	}
	return out
}
