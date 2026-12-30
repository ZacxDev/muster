package lander

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// ReviewState is where one vendor's review is.
type ReviewState string

const (
	ReviewQueued  ReviewState = "queued"
	ReviewRunning ReviewState = "running"
	ReviewApprove ReviewState = "approve"
	ReviewBlock   ReviewState = "block"
)

// Review is one vendor's verdict on one change.
type Review struct {
	ID         int64
	ChangeID   int64
	Vendor     string
	HeadSHA    string
	State      ReviewState
	Attempts   int // runs that gave no verdict
	RetryAt    time.Time
	LeaseUntil time.Time
	Verdict    Verdict
	Error      string // why the last run gave none
	QueuedAt   time.Time
	DoneAt     time.Time
}

// Decided reports whether the review has a verdict.
func (r Review) Decided() bool { return r.State == ReviewApprove || r.State == ReviewBlock }

// Finding is one thing a reviewer says is wrong.
type Finding struct {
	File string `json:"file"`
	Line int    `json:"line"`
	// Blocking: the change must not land with it.
	Blocking bool `json:"blocking"`
	// Scenario is how it fails: the input or state, and the wrong result.
	Scenario string `json:"scenario"`
	// Evidence is a reproduction, or the code that proves it.
	Evidence string `json:"evidence"`
}

// Verdict is a reviewer's answer.
type Verdict struct {
	Verdict  string    `json:"verdict"` // approve or block
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
}

// VerdictSchema is the JSON Schema both CLIs are given for their answer.
// Every property is required and none is extra, which Codex's structured
// output demands.
const VerdictSchema = `{"type":"object","additionalProperties":false,"required":["verdict","summary","findings"],"properties":{` +
	`"verdict":{"type":"string","enum":["approve","block"]},"summary":{"type":"string"},` +
	`"findings":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["file","line","blocking","scenario","evidence"],` +
	`"properties":{"file":{"type":"string"},"line":{"type":"integer"},"blocking":{"type":"boolean"},"scenario":{"type":"string"},"evidence":{"type":"string"}}}}}}`

const (
	maxFindings    = 50
	maxFindingText = 4000
	// MaxVerdictBytes bounds a verdict as it is sent and stored.
	MaxVerdictBytes = 256 << 10
)

// ErrVerdict is an answer that is not a verdict: the change waits.
var ErrVerdict = errors.New("not a verdict muster can read")

// ParseVerdict reads a reviewer's answer. 🔴 THE ONE READING, used on the host
// and again on the server. An answer that contradicts itself (approve with a
// blocking finding, block without one that says how it fails and shows it) is
// no verdict.
func ParseVerdict(raw []byte) (Verdict, error) {
	var v Verdict
	if len(raw) > MaxVerdictBytes {
		return v, fmt.Errorf("%w: it is over %d bytes", ErrVerdict, MaxVerdictBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&v); err != nil {
		return Verdict{}, fmt.Errorf("%w: %v", ErrVerdict, err)
	}
	if dec.More() {
		return Verdict{}, fmt.Errorf("%w: something follows it", ErrVerdict)
	}
	if len(v.Findings) > maxFindings {
		return Verdict{}, fmt.Errorf("%w: %d findings", ErrVerdict, len(v.Findings))
	}
	blocking := 0
	for i := range v.Findings {
		f := &v.Findings[i]
		f.File, f.Scenario, f.Evidence = clean(f.File, 500), clean(f.Scenario, maxFindingText), clean(f.Evidence, maxFindingText)
		if !f.Blocking {
			continue
		}
		blocking++
		if f.File == "" || f.Scenario == "" || f.Evidence == "" {
			return Verdict{}, fmt.Errorf("%w: a blocking finding names its file, how it fails and the evidence", ErrVerdict)
		}
	}
	if v.Summary = clean(v.Summary, maxFindingText); v.Summary == "" {
		return Verdict{}, fmt.Errorf("%w: it has no summary", ErrVerdict)
	}
	switch v.Verdict {
	case string(ReviewApprove):
		if blocking > 0 {
			return Verdict{}, fmt.Errorf("%w: it approves with %d blocking findings", ErrVerdict, blocking)
		}
	case string(ReviewBlock):
		if blocking == 0 {
			return Verdict{}, fmt.Errorf("%w: it blocks with no blocking finding", ErrVerdict)
		}
	default:
		return Verdict{}, fmt.Errorf("%w: verdict is approve or block", ErrVerdict)
	}
	return v, nil
}

// clean is s as valid text without control characters, at most max runes.
func clean(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || (r < ' ' && r != '\n' && r != '\t') || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}

// ReviewLease is how long a claimed review may take before another run may
// claim it.
const ReviewLease = 45 * time.Minute

// retryAfter is when a review that gave no verdict is tried again: a reviewer
// out of quota is asked again and again, never counted as a pass.
func retryAfter(attempts int) time.Duration {
	d := 10 * time.Minute
	for i := 1; i < attempts && d < 2*time.Hour; i++ {
		d *= 2
	}
	return min(d, 2*time.Hour)
}

// reviewOutcome is what a change's reviews say together.
type reviewOutcome int

const (
	reviewsPending reviewOutcome = iota
	reviewsApproved
	reviewsBlocked
)

// judge reads a change's reviews. 🔴 APPROVED NEEDS EVERY VENDOR'S APPROVAL OF
// THIS COMMIT; one missing, still running, failed or about another commit is
// pending. A block is answered once every reviewer has, so the author gets
// both lists in one round — unless the other has already failed to answer.
func judge(c Change, rs []Review) reviewOutcome {
	by := map[string]Review{}
	for _, r := range rs {
		if r.ChangeID == c.ID && r.HeadSHA == c.HeadSHA {
			by[r.Vendor] = r
		}
	}
	approved, blocked, waiting := 0, 0, 0
	for _, v := range Vendors {
		switch r := by[v]; {
		case r.State == ReviewApprove:
			approved++
		case r.State == ReviewBlock:
			blocked++
		case r.Attempts == 0:
			waiting++
		}
	}
	switch {
	case blocked > 0 && waiting == 0:
		return reviewsBlocked
	case approved == len(Vendors):
		return reviewsApproved
	}
	return reviewsPending
}
