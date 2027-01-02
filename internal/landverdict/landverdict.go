// Package landverdict is what the Lander (internal/lander) and the runs that do
// its reviews (internal/landreview) say to each other: a claim, and a verdict
// with its one reading. It needs nothing of either, so the muster client can
// carry it.
package landverdict

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// The reviewers there can be. 🔴 EACH NAME IS ONE REVIEWER, never a place that
// another may fill: the second Claude has a name of its own, so that no verdict
// is ever read as one of somebody else.
const (
	Claude = "claude"
	// ClaudeB is a second Claude: another sign-in, and another model.
	ClaudeB = "claude-b"
	Codex   = "codex"
)

// Default is the two a change needs when the configuration names none.
// (A function, so that no other code can change it.)
func Default() []string { return []string{Claude, Codex} }

// Needed is how many approvals a change needs, from as many reviewers.
const Needed = 2

// Name is a reviewer's name as people read it.
func Name(reviewer string) string {
	switch reviewer {
	case Claude:
		return "Claude"
	case ClaudeB:
		return "Claude B"
	case Codex:
		return "Codex"
	}
	return reviewer
}

// IsClaude reports whether a reviewer is run with Claude Code.
func IsClaude(reviewer string) bool { return reviewer == Claude || reviewer == ClaudeB }

// CheckPair is why names are not two reviewers, nil when they are.
func CheckPair(names []string) error {
	ok := len(names) == Needed && names[0] != names[1]
	for _, n := range names {
		ok = ok && (n == Claude || n == ClaudeB || n == Codex)
	}
	if !ok {
		return fmt.Errorf("reviewers names exactly two different ones of %q, %q and %q", Claude, ClaudeB, Codex)
	}
	return nil
}

// Why a reviewer gave no verdict (Answer.Trouble), "" for anything else.
const (
	// SignIn: its sign-in was refused. Only its owner can mend that.
	SignIn = "sign_in"
	// Allowance: its subscription has none left for now.
	Allowance = "allowance"
)

// What a verdict may be.
const (
	Approve = "approve"
	Block   = "block"
)

// Why a change cannot be reviewed at all (Cannot.Kind).
const (
	// Unseen: something in it cannot be shown to a reviewer in full as text.
	Unseen = "unseen"
	// TooLarge: nobody could say it was read.
	TooLarge = "size"
)

// Cannot is a change no reviewer can judge, said at once and never as a
// reviewer that did not answer. Files names what cannot be shown, each with
// why.
type Cannot struct {
	Kind  string   `json:"kind"`
	Files []string `json:"files,omitempty"`
}

func (c *Cannot) Error() string {
	if c.Kind == TooLarge {
		return "the change is too large to be reviewed: split it"
	}
	return "it holds what cannot be shown to a reviewer as text: " + strings.Join(c.Files, "; ")
}

// Valid reports whether c is one of the two.
func (c *Cannot) Valid() bool {
	return c.Kind == TooLarge || (c.Kind == Unseen && len(c.Files) > 0)
}

// Answer is what a run says of a review it claimed: a verdict, that the change
// cannot be reviewed, or (both nil) why it has none.
type Answer struct {
	Verdict *Verdict
	Cannot  *Cannot
	Why     string
	// Trouble is what kind of reason Why is: SignIn, Allowance or "".
	Trouble string
	// Stopped: the run was ended from outside before it was done, which says
	// nothing about the reviewer. The review is due again at once.
	Stopped bool
}

// MaxDiff is the largest diff a reviewer is given, in bytes. (Measured on a month
// of this repository's changes: 99 in 100 are under it.) A larger change is
// refused when it is asked for.
const MaxDiff = 700 << 10

// Lease is how long a claimed review may take before another run may claim it.
const Lease = 45 * time.Minute

// Claim is a review handed to a run: what it may know, and nothing that says
// whose change it is.
type Claim struct {
	ID      int64  `json:"id"`
	Lease   string `json:"lease"`
	Vendor  string `json:"vendor"`
	Repo    string `json:"repo"`
	Base    string `json:"base"`
	HeadSHA string `json:"head_sha"`
	// OwnerSaw: the owner looked at what cannot be shown in it, so it is
	// reviewed without that.
	OwnerSaw bool `json:"owner_saw,omitempty"`
	// Checks are the files of it that CI runs or reads to decide.
	Checks []string `json:"checks,omitempty"`
	// Risk: it changes what decides which changes land, so the reviewer is asked
	// whether that is routine as well (Verdict.Risk). An older run does not know
	// the word and answers without.
	Risk bool `json:"risk,omitempty"`
}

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
	// Risk is the answer to Claim.Risk, nil for none that can be read. 🔴 NIL IS
	// NOT ROUTINE: its owner is asked.
	Risk *Risk `json:"risk,omitempty"`
}

// What a change to the checks may be called.
const (
	Routine   = "routine"
	Sensitive = "sensitive"
)

// Risk is what a reviewer calls a change to the checks, and why in one
// sentence for its owner.
type Risk struct {
	Answer string `json:"answer"`
	Why    string `json:"why"`
}

// maxWhy is the longest sentence of a Risk.
const maxWhy = 400

// readRisk is the risk in an answer, nil for one that is not there or not in
// full what was asked for. It never spoils the verdict beside it.
func readRisk(raw json.RawMessage) *Risk {
	var r Risk
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if len(raw) == 0 || dec.Decode(&r) != nil || dec.More() {
		return nil
	}
	// A model's words, put between quotes in the owner's sight: one line, with
	// nothing that does not show and no quote that ends them.
	r.Why = strings.Map(func(c rune) rune {
		switch {
		case unicode.Is(unicode.Cf, c):
			return -1
		case c == '“' || c == '”':
			return '"'
		}
		return c
	}, r.Why)
	r.Why = Clean(strings.Join(strings.Fields(r.Why), " "), maxWhy)
	if (r.Answer != Routine && r.Answer != Sensitive) || r.Why == "" {
		return nil
	}
	return &r
}

// Schema is the JSON Schema both CLIs are given for their answer.
// Every property is required and none is extra, which Codex's structured
// output demands.
const Schema = `{"type":"object","additionalProperties":false,"required":["verdict","summary","findings"],"properties":{` + answers + `}}`

// RiskSchema is Schema for a change whose Claim asks for the Risk.
const RiskSchema = `{"type":"object","additionalProperties":false,"required":["verdict","summary","findings","risk"],"properties":{` + answers +
	`,"risk":{"type":"object","additionalProperties":false,"required":["answer","why"],"properties":{"answer":{"type":"string","enum":["routine","sensitive"]},"why":{"type":"string"}}}}}`

const answers = `"verdict":{"type":"string","enum":["approve","block"]},"summary":{"type":"string"},` +
	`"findings":{"type":"array","items":{"type":"object","additionalProperties":false,"required":["file","line","blocking","scenario","evidence"],` +
	`"properties":{"file":{"type":"string"},"line":{"type":"integer"},"blocking":{"type":"boolean"},"scenario":{"type":"string"},"evidence":{"type":"string"}}}}`

const (
	maxFindings    = 50
	maxFindingText = 4000
	// MaxBytes bounds a verdict as it is sent and stored.
	MaxBytes = 256 << 10
)

// ErrUnreadable is an answer that is not a verdict: the change waits.
var ErrUnreadable = errors.New("not a verdict muster can read")

// Parse reads a reviewer's answer. 🔴 THE ONE READING, used on the host
// and again on the server. An answer that contradicts itself (approve with a
// blocking finding, block without one that says how it fails and shows it) is
// no verdict.
func Parse(raw []byte) (Verdict, error) {
	var in struct {
		Verdict  string          `json:"verdict"`
		Summary  string          `json:"summary"`
		Findings []Finding       `json:"findings"`
		Risk     json.RawMessage `json:"risk"`
	}
	if len(raw) > MaxBytes {
		return Verdict{}, fmt.Errorf("%w: it is over %d bytes", ErrUnreadable, MaxBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		return Verdict{}, fmt.Errorf("%w: %v", ErrUnreadable, err)
	}
	if dec.More() {
		return Verdict{}, fmt.Errorf("%w: something follows it", ErrUnreadable)
	}
	v := Verdict{Verdict: in.Verdict, Summary: in.Summary, Findings: in.Findings, Risk: readRisk(in.Risk)}
	if len(v.Findings) > maxFindings {
		return Verdict{}, fmt.Errorf("%w: %d findings", ErrUnreadable, len(v.Findings))
	}
	blocking := 0
	for i := range v.Findings {
		f := &v.Findings[i]
		f.File, f.Scenario, f.Evidence = Clean(f.File, 500), Clean(f.Scenario, maxFindingText), Clean(f.Evidence, maxFindingText)
		if !f.Blocking {
			continue
		}
		blocking++
		if f.File == "" || f.Scenario == "" || f.Evidence == "" {
			return Verdict{}, fmt.Errorf("%w: a blocking finding names its file, how it fails and the evidence", ErrUnreadable)
		}
	}
	if v.Summary = Clean(v.Summary, maxFindingText); v.Summary == "" {
		return Verdict{}, fmt.Errorf("%w: it has no summary", ErrUnreadable)
	}
	switch v.Verdict {
	case Approve:
		if blocking > 0 {
			return Verdict{}, fmt.Errorf("%w: it approves with %d blocking findings", ErrUnreadable, blocking)
		}
	case Block:
		if blocking == 0 {
			return Verdict{}, fmt.Errorf("%w: it blocks with no blocking finding", ErrUnreadable)
		}
	default:
		return Verdict{}, fmt.Errorf("%w: verdict is approve or block", ErrUnreadable)
	}
	return v, nil
}

// Clean is s as valid text without control characters, at most max runes.
func Clean(s string, max int) string {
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
