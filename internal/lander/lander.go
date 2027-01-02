// Package lander is THE LANDER: the one merge queue that changes a
// repository's main branch (docs/design/lander.md, docs/lander.md).
//
// A session asks for a pull request to be landed at one exact commit. Two
// reviewers (Config.Reviewers) judge the change without knowing who wrote it
// (reviews.go, internal/landreview), CI tests it merged onto main together
// with at most two others (engine.go), and main is then moved to exactly the
// commit CI tested. The engine is one leader at a time, fenced (Store).
//
// 🔴 EVERY UNREADABLE ANSWER WAITS. Nothing here turns an error, a missing
// check, a skipped job or a reviewer's silence into a pass.
package lander

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officers"
)

// Mode is what the Lander does.
type Mode string

const (
	// ModeOff: nothing is tested and nothing lands.
	ModeOff Mode = "off"
	// ModeShadow is practice: everything except moving main.
	ModeShadow Mode = "shadow"
	// ModeOn: it lands changes.
	ModeOn Mode = "on"
)

// Valid reports whether m is a mode.
func (m Mode) Valid() bool { return m == ModeOff || m == ModeShadow || m == ModeOn }

// The reviewers there can be. Which two a change needs is Config.Pair's to say.
const (
	VendorClaude  = landverdict.Claude
	VendorClaudeB = landverdict.ClaudeB
	VendorCodex   = landverdict.Codex
)

const (
	// MaxBatch is the most changes tested together.
	MaxBatch = 3
	// MaxRounds is how many blocked reviews of one pull request it takes to
	// ask the owner. The ones before go back to whoever asked. 🔴 It is also what
	// ends the spending: after it the work is not reviewed again without them.
	MaxRounds = 5
	// MaxUnclear is how many tests that said neither yes nor no it takes to
	// ask the owner.
	MaxUnclear = 3
)

// The branches a batch is built and tested on. CI's push trigger names
// BatchPrefix (.github/workflows/ci.yml) and must not match BuildPrefix: each
// merge is a push.
const (
	BuildPrefix = "lander-build/"
	BatchPrefix = "lander-batch/"
)

// DefaultCorePaths are the paths whose changes land alone when the
// configuration names none (officers.SensitiveMatch's patterns).
var DefaultCorePaths = []string{
	".github/", "internal/db/", "internal/auth/", "internal/authz/", "internal/stepup/", "internal/apitokens/",
	"internal/connectors/", "internal/githubapp/", "internal/officership/", "internal/lander/", "internal/landreview/",
	"internal/api/auth*.go", "internal/api/login*.go", "internal/api/passkey*.go", "internal/api/stepup*.go",
	"internal/api/host_stepup*.go", "internal/api/principal.go", "internal/api/middleware.go", "internal/api/lander*.go",
	"internal/cmd/server/bootsecrets.go", "internal/cmd/server/secretfiles.go", "scripts/release*", "scripts/lib/",
	"Dockerfile*", "install.sh", "go.mod",
}

// DefaultGatePaths is the CORE for muster's own repository: what decides that a
// run is green, and the Lander itself. A batch's CI runs these as the batch
// changes them, so a change to one could make its own verdict: it needs the
// owner's yes, unless it is a routine one (risk.go).
//
// What a browser test IS, e2e/spec-files.mjs says, and that one is here;
// e2e/legs.json, which only shares them out, is watched.
//
// 🔴 A FUNCTION THAT ANSWERS A PLAIN LIST OF STRINGS, AND NOTHING ELSE: made anew each
// time, so no other code can change it; and risk.go reads it from a change's source,
// and asks the owner about anything else.
func DefaultGatePaths() []string {
	return []string{
		".github/workflows/", ".github/scripts/",
		"e2e/verdict*.mjs", "e2e/legs.mjs", "e2e/spec-files.mjs", "e2e/pick-legs*.mjs",
		// One changed download address or setting here runs any code in the job
		// that tests.
		"e2e/package.json", "e2e/package-lock.json", "e2e/playwright.config.ts",
		"tests/leakscan*", "tests/goshard*", "tests/verdict*.py",
		"internal/lander/", "internal/landreview/", "internal/landverdict/", "internal/officership/github_lander*.go", "internal/api/lander*.go",
		"internal/cmd/server/lander*.go", "cmd/muster/lander*.go", "internal/db/migrations/*_lander*.sql",
		"internal/modulegate/ci_lander_test.go", "internal/modulegate/ci_gate_paths_test.go",
		// What reads this list.
		"internal/officers/sensitive_match.go", "internal/officership/sensitive_files.go",
	}
}

// DefaultWatchedPaths is everything else ci.yml runs or reads to decide. A
// change to one asks nobody: it lands alone, and both reviewers are told that it
// touches a check. internal/modulegate's TestTheGateFilesAreWhatCIRuns follows
// ci.yml and wants every such file in one list or the other.
var DefaultWatchedPaths = []string{
	".github/", "Makefile", "flake.nix", "flake.lock", "tests/", "scripts/", "internal/modulegate/ci_*_test.go",
	"e2e/*.mjs", "e2e/*.ts", "e2e/legs.json", "e2e/lib/", "e2e/docshots/", "e2e/gotrue/",
	"images/*/test_app.py", "images/*/requirements.txt", "images/claude-code-agent/compose-smoke.sh", "examples/finance-demo/*.test.mjs",
	"package.json", "tailwind.config.js", "tailwind.pages.config.js", "docker-compose.test.yml",
}

// Config is the Lander's configuration (MUSTER_LANDER, a JSON object).
type Config struct {
	// Repo is owner/name.
	Repo string `json:"repo"`
	// Base is the branch it lands on (default main).
	Base string `json:"base"`
	// AppID is the Lander's own GitHub App.
	AppID int64 `json:"app_id"`
	// Workflow is the workflow file whose run is the gate.
	Workflow string `json:"workflow"`
	// RequiredJobs must each have succeeded in that run.
	RequiredJobs []string `json:"required_jobs"`
	// CorePaths land alone (default DefaultCorePaths).
	CorePaths []string `json:"core_paths"`
	// GatePaths are the core: a change to one also needs its owner's yes unless it
	// is routine (risk.go), and lands alone (default DefaultGatePaths).
	GatePaths []string `json:"gate_paths"`
	// WatchedPaths are the other checks: a change to one lands alone, and the
	// reviewers are told of it (default DefaultWatchedPaths).
	WatchedPaths []string `json:"watched_paths"`
	// OwnerLogins are the GitHub accounts that are the owner: a comment of
	// theirs that was deleted unread holds the change. Default: the account the
	// repository belongs to. An organization is nobody who comments, so there it
	// must be set.
	OwnerLogins []string `json:"owner_logins"`
	// Reviewers are the two that must each approve a change (default
	// landverdict.Default). Read them with Pair.
	Reviewers []string `json:"reviewers"`
	// Mode is what it does until the owner chooses on its page (default
	// shadow).
	Mode Mode `json:"mode"`
}

var repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)

// ParseConfig reads MUSTER_LANDER. Strict: an unknown field is refused.
func ParseConfig(raw string) (Config, error) {
	c := Config{Base: "main", Mode: ModeShadow}
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, fmt.Errorf("not the expected JSON object: %v", err)
	}
	if dec.More() {
		return Config{}, errors.New("more than one JSON value")
	}
	if len(c.CorePaths) == 0 {
		c.CorePaths = DefaultCorePaths
	}
	switch {
	case !repoRE.MatchString(c.Repo):
		return Config{}, errors.New(`repo is "owner/name"`)
	case !officers.ValidRefSuffix(c.Base):
		return Config{}, fmt.Errorf("base %q is not a branch name", c.Base)
	case strings.HasPrefix(c.Base+"/", BuildPrefix) || strings.HasPrefix(c.Base+"/", BatchPrefix):
		return Config{}, fmt.Errorf("base %q is one of the Lander's own branches", c.Base)
	case c.AppID <= 0:
		return Config{}, errors.New("app_id is the Lander's own GitHub App's id")
	case !strings.HasPrefix(c.Workflow, ".github/workflows/") || path.Clean(c.Workflow) != c.Workflow:
		return Config{}, errors.New(`workflow is a workflow file, ".github/workflows/<name>.yml"`)
	case len(c.RequiredJobs) == 0:
		return Config{}, errors.New("required_jobs names at least one job that must have succeeded")
	case !c.Mode.Valid():
		return Config{}, fmt.Errorf("mode %q is not off, shadow or on", c.Mode)
	}
	for _, j := range c.RequiredJobs {
		if strings.TrimSpace(j) == "" {
			return Config{}, errors.New("required_jobs holds an empty name")
		}
	}
	if len(c.GatePaths) == 0 {
		c.GatePaths = DefaultGatePaths()
	}
	if len(c.WatchedPaths) == 0 {
		c.WatchedPaths = DefaultWatchedPaths
	}
	for _, o := range c.OwnerLogins {
		if !loginRE.MatchString(o) {
			return Config{}, fmt.Errorf("owner_logins: %q is not a GitHub account", o)
		}
	}
	if c.Reviewers != nil {
		if err := landverdict.CheckPair(c.Reviewers); err != nil {
			return Config{}, err
		}
	}
	for _, p := range slices.Concat(c.CorePaths, c.GatePaths, c.WatchedPaths) {
		if _, err := path.Match(strings.TrimSuffix(p, "/"), ""); err != nil || strings.Trim(p, "/ ") == "" {
			return Config{}, fmt.Errorf("core_paths, gate_paths or watched_paths: %q is not a pattern", p)
		}
	}
	return c, nil
}

// ChangeState is where a change is.
type ChangeState string

const (
	Waiting    ChangeState = "waiting"
	InBatch    ChangeState = "in_batch"
	NeedsOwner ChangeState = "needs_owner"
	// The rest are ends.
	Landed    ChangeState = "landed"
	WouldLand ChangeState = "would_land" // practice mode's Landed
	Rejected  ChangeState = "rejected"
	Moved     ChangeState = "moved" // its pull request has another commit now
	Gone      ChangeState = "gone"  // merged or closed elsewhere, or withdrawn
)

// Live reports whether the Lander still has work to do on it.
func (s ChangeState) Live() bool { return s == Waiting || s == InBatch || s == NeedsOwner }

// Why a change was rejected, or needs its owner.
const (
	KindChecks   = "checks"
	KindReview   = "review"
	KindConflict = "conflict"
	KindOwner    = "owner"
	KindUnclear  = "unclear"
	// KindGate: it changes the checks themselves, and not in a routine way
	// (risk.go), so it needs the owner's yes.
	KindGate = "gate"
	// KindUnseen and KindSize: no reviewer can judge it (landverdict.Cannot).
	KindUnseen = landverdict.Unseen
	KindSize   = landverdict.TooLarge
)

// What the owner may decide about a change that needs them.
const (
	DecisionAllow    = "allow"     // land it without the reviewers' approval (checks still decide)
	DecisionAgain    = "again"     // review it, or test it, again
	DecisionTurnDown = "turn_down" // do not land it
	// DecisionAllowGate: yes, it may change the checks. Tests and reviewers
	// still decide the rest.
	DecisionAllowGate = "allow_gate"
)

// Change is one request to land one pull request at one commit.
type Change struct {
	ID      int64
	PR      int
	HeadSHA string
	Title   string
	// AskedBy says who asked, for the owner; AskHost and AskSession are the
	// mirrored session that did ("" for none), told how it ends.
	AskedBy    string
	AskHost    string
	AskSession string
	State      ChangeState
	Kind       string // of a rejection or a question for the owner
	Reason     string // one plain sentence
	CheckName  string // the failing check
	CheckURL   string
	// WaitingOn is why it has no place in a batch yet, in plain words.
	WaitingOn string
	Held      bool
	Core      bool
	// GateFiles are the files it changes that define the gate itself
	// (Config.GatePaths): GateAllowed is its owner's yes to that, for this
	// commit alone.
	GateFiles   []string
	GateAllowed bool
	// GateRule is what the list in risk.go says of it, "" for nothing; nil: it was
	// never asked.
	GateRule *string
	// GateShown is the keys of what reviewers said (Said) that its owner was shown
	// when they were last asked about it.
	GateShown []string
	// GateOpen is the keys of all there was then, those that had no room included.
	GateOpen []string
	// WatchedFiles are the other checks it changes (Config.WatchedPaths).
	WatchedFiles []string
	// UnseenAllowed: its owner looked at what the reviewers cannot be shown,
	// for this commit alone.
	UnseenAllowed bool
	HasTests      bool
	Files         int
	// Blocked: a reviewer blocked it. Round counts from 1.
	Blocked      bool
	Round        int
	OwnerAllowed bool
	Unclear      int
	BatchID      int64
	Pos          int    // its place in the batch, from 1
	Group        string // the half of a red batch it is tested with
	MergeSHA     string // its merge commit in the batch
	RevertsPRs   []int
	RevertsSHAs  []string
	AskedAt      time.Time
	EndedAt      time.Time
	Told         string // the outcome its asker was last told
	// Tokens and Paths are what the work is recognised by (records.go) and
	// Comments what GitHub showed of its comments: set by Prepare, not read back.
	Tokens   []string
	Paths    []string
	Diff     string // the whole diff's key, "" for none
	Content  []byte // the lines it changes (contentOf)
	Comments Comments
	// WaitSince is since when it waits for the same thing, WaitTold what its
	// asker was told of that.
	WaitSince time.Time
	WaitTold  string
}

// Outcome is what the asker is told, "" while there is nothing to say.
func (c Change) Outcome() string {
	switch c.State {
	case Landed:
		return "landed"
	case WouldLand:
		return "would-land"
	case Moved:
		return "moved"
	case Gone:
		return "gone"
	case NeedsOwner:
		return "needs-owner"
	case Rejected:
		return "rejected-" + c.Kind
	}
	return ""
}

// Current reports whether word, told to an asker about the request for commit
// sha ("" for one told before the commit was said), is still so when c is the
// pull request's newest request. A notice waits until its session is idle, and by
// then the session may have pushed and asked again, or the owner decided: what
// calls for something to be done is then out of date. What landed did, and what
// its owner turned down they did, whatever came after.
func (c Change) Current(word, sha string, now time.Time) bool {
	switch word {
	case "landed", "would-land", "rejected-" + KindOwner:
		return true
	}
	if sha != "" && sha != c.HeadSHA {
		return false
	}
	switch word {
	case WaitHeld:
		return c.State.Live() && c.Held
	case WaitsLong:
		return c.State == Waiting && now.Sub(c.WaitSince) >= waitsLong
	}
	return c.Outcome() == word
}

// BatchState is where a batch is.
type BatchState string

const (
	BatchBuilding  BatchState = "building"
	BatchTesting   BatchState = "testing"
	BatchLanding   BatchState = "landing"
	BatchLanded    BatchState = "landed"
	BatchWouldLand BatchState = "would_land"
	BatchRed       BatchState = "red"
	BatchDropped   BatchState = "dropped"
)

// Batch is one to three changes merged onto main and tested together.
type Batch struct {
	ID      int64
	State   BatchState
	Mode    Mode // the mode it was built in
	BaseSHA string
	HeadSHA string
	Size    int // how many changes it was built of
	Group   string
	RunID   int64
	RunURL  string
	RerunAt time.Time
	// RerunAsked: GitHub took the Lander's own request for the one re-run.
	// Without it a second attempt is somebody else's, and decides nothing.
	RerunAsked bool
	Errors     int // passes in a row that ended in an error about it
	// Nonce ends its branches' names. 🔴 NOBODY CAN KNOW THEM BEFORE THEY ARE
	// MADE, so nobody can make one first, or leave something for its tests (a
	// cache is kept by branch name).
	Nonce string
	// Recount: others than Claude and Codex approved it (Config.other). A server
	// from before Config.Reviewers cannot land it (lander_batches_recounted),
	// since it would not count those approvals again.
	Recount  bool
	Suspects []string // the jobs that failed before the re-run
	Flaky    []string // …and passed in it
	Detail   string
	Cleaned  bool // its branches are gone
	// MoveSentAt is when moving main to HeadSHA was first about to be sent:
	// only such a batch can have landed. Its head on main without it was put
	// there by someone else.
	MoveSentAt time.Time
	CreatedAt  time.Time
	TestingAt  time.Time
	EndedAt    time.Time
}

// BuildBranch and BatchBranch are b's branches.
func (b Batch) BuildBranch() string { return fmt.Sprintf("%s%d-%s", BuildPrefix, b.ID, b.Nonce) }
func (b Batch) BatchBranch() string { return fmt.Sprintf("%s%d-%s", BatchPrefix, b.ID, b.Nonce) }

// Event kinds.
const (
	EventDirect  = "direct"  // commits on main the Lander did not land (Count of them)
	EventRule    = "rule"    // the ruleset is not as the owner left it
	EventRefused = "refused" // GitHub refused to move main
	EventMode    = "mode"    // the switch was moved (Detail: the new mode)
	EventReview  = "review"  // a reviewer has not answered for hours
	EventOwner   = "owner"   // a change needs its owner
	EventRerun   = "rerun"   // someone else ran a batch's tests again
	EventHold    = "hold"    // a hold reaches a change, or its comment is gone
	EventLet     = "let"     // something was let through on the owner's page
	EventHealth  = "health"  // something on GitHub cannot be read, or can again
	EventWait    = "wait"    // a change has waited a day for the same thing
)

// Event is something the owner is told once, or the scoreboard counts.
type Event struct {
	ID    int64
	Kind  string
	Key   string // unique: a repeat is not a second event
	Text  string // plain words for the owner
	Count int
	// Reverts are the commits a direct commit says it reverts.
	Reverts []string
	Detail  string
	Tell    bool
	At      time.Time
}

// Change is the change an EventOwner is about, 0 for any other event: its key
// names it (pass.tell).
func (e Event) Change() int64 {
	if e.Kind != EventOwner {
		return 0
	}
	id, _, _ := strings.Cut(strings.TrimPrefix(e.Key, EventOwner+":"), ":")
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}

// State is the Lander's one row.
type State struct {
	// Unread is what cannot be read on GitHub now (health.go).
	Unread     map[string]Spell
	Epoch      int64
	LeaseUntil time.Time
	OwnerMode  Mode   // the owner's choice, "" for none
	MainSHA    string // the last commit of main it accounted for
	WatchedAt  time.Time
	RulePin    string // the rule as the owner confirmed it
	RuleNow    string
	RuleWhy    string    // what is wrong with the rule, "" for nothing
	RuleHidden bool      // GitHub did not show who may pass the rule
	RuleSince  time.Time // when RuleWhy last changed
	RuleReadAt time.Time // the last time it could be read
	FirstOnAt  time.Time
	PageID     int64
	WeekDone   time.Time // the last week the scoreboard was published for
	PublishNow bool
}

// EverOn reports whether the Lander has ever landed for real. From then on its
// owner relies on it, so what goes around it is told whatever its mode is: a
// stop is not a way to change main unseen.
func (s State) EverOn() bool { return !s.FirstOnAt.IsZero() }

var loginRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)

// Owners is OwnerLogins or its default.
func (c Config) Owners() []string {
	if len(c.OwnerLogins) > 0 {
		return c.OwnerLogins
	}
	owner, _, _ := strings.Cut(c.Repo, "/")
	return []string{owner}
}

// Pair is Reviewers or its default.
func (c Config) Pair() []string {
	if len(c.Reviewers) > 0 {
		return c.Reviewers
	}
	return landverdict.Default()
}

// other reports whether the reviewers are not the two that a server from before
// Reviewers requires.
func (c Config) other() bool {
	return !slices.Contains(c.Pair(), VendorClaude) || !slices.Contains(c.Pair(), VendorCodex)
}

// Counted is the reviews of rs that count: those of the configured reviewers.
// Another's, made before the setting was changed, stays in the table and
// decides nothing.
func (c Config) Counted(rs []Review) []Review {
	var out []Review
	for _, r := range rs {
		if slices.Contains(c.Pair(), r.Vendor) {
			out = append(out, r)
		}
	}
	return out
}

// ErrNobody is a repository of an organization without OwnerLogins.
var ErrNobody = errors.New("the repository belongs to an organization, so owner_logins must name the GitHub accounts whose comments are the owner's")

// Mode is what the Lander does: the owner's choice, else the configuration's.
func (s State) Mode(configured Mode) Mode {
	if s.OwnerMode.Valid() {
		return s.OwnerMode
	}
	return configured
}
