package lander

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/scanner"
	"go/token"
	"io"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.yaml.in/yaml/v3"

	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
)

// WHEN A CHANGE TO THE CHECKS NEEDS ITS OWNER'S YES. The whole rule is in this
// file.
//
//  1. A change that touches no file of Config.GatePaths never asks for it.
//  2. One that does asks when a short list says so (alwaysAsks), whatever the
//     reviewers say: what a workflow may do and what starts it, the code that
//     takes the reviewers' answers and the owner's yes, and this rule.
//  3. Else it asks unless EACH of the two reviewers that are configured now, of
//     this commit, called it routine. 🔴 No answer, one nobody can read and one of
//     anybody else are not "routine".
//  4. Once a reviewer called it sensitive, that stands for the work (standing):
//     another push, another number, another branch or a part of it does not get
//     reviewers who may say something else, until its owner said yes to a question
//     that showed them the sentence. Of two requests with the same work the older one is heard first. 🔴 A version
//     that was sent back for a defect counts as well: a harmful change gets both
//     answers at once, and nobody but its author says that the harm is gone.
//
// It is read when a change is about to take its place in a batch (gateSays), again
// right before main is moved (land), and rule 4 once more in the transaction that
// begins that (BeginLanding). Both approvals and the tests are
// needed whatever it says.

// What the owner reads when the list asks.
const (
	sayWorkflow = "It changes what an automatic job on GitHub may do, which secrets it gets, or what starts it."
	sayDoor     = "It changes the code that takes the reviewers' answers or your own yes, or the last look before a change lands."
	sayRule     = "It changes the rule that decides which changes you are asked about."
	sayUnread   = "It changes the checks in a way the Lander cannot read for itself."
	sayTooMany  = "It changes the checks, and is too large for the Lander to look at every part of it."
	sayOld      = "It changes the checks, and was asked for before the Lander could tell a routine change from a sensitive one."
	sayChecks   = "It changes the checks."
	sayOwn      = "A reviewer called it sensitive: "
	sayBefore   = "A reviewer called another version of this work sensitive, and you have not answered that: "
	sayFixed    = "A reviewer called an earlier version of this work sensitive. That one was sent back, and it has been changed since. What was said of it: "
	sayMore     = "More was said, which you are asked about after this."
	sayPast     = "It changes the checks. You let it go on past the reviewers, so nobody has called what it does to the checks routine."
	saySilent   = "It changes the checks, and a reviewer did not say whether that is routine. The program that does the reviews may be older than this server."
)

// maxReason is the longest reason a change keeps (saveChange), in characters.
const maxReason = 1000

// asksOwner is why change c needs its owner's yes to what it does to the checks,
// "" when it does not: everything there is, in one text. shown is the keys of what
// reviewers said that stands in it in full. 🔴 THEIR YES IS TO THAT AND NO MORE: what
// has no room is asked about next.
func asksOwner(reviewers []string, c Change, rs []Review, q Question) (why string, shown []string) {
	if len(c.GateFiles) == 0 {
		return "", nil
	}
	var first, last []string
	said := slices.Clone(q.Said)
	if !c.GateAllowed {
		switch {
		case c.GateRule == nil:
			first = []string{sayOld}
		case *c.GateRule != "":
			first = []string{*c.GateRule}
		}
		routine := 0
		for _, v := range reviewers {
			for _, r := range rs {
				if r.ChangeID != c.ID || r.HeadSHA != c.HeadSHA || r.Vendor != v || !r.Decided() || r.Verdict.Risk == nil {
					continue
				}
				switch risk := r.Verdict.Risk; risk.Answer {
				case landverdict.Routine:
					routine++
				case landverdict.Sensitive:
					routine++ // it is an answer; what it says is among said, or is put there
					if !slices.ContainsFunc(said, func(s Said) bool { return s.Own && s.Why == risk.Why }) {
						said = append(said, Said{Why: risk.Why, Own: true})
					}
				}
			}
		}
		if routine < landverdict.Needed || routine != len(reviewers) {
			last = []string{saySilent}
			if c.OwnerAllowed {
				last = []string{sayPast}
			}
		}
	}
	if len(first)+len(last)+len(said) == 0 {
		return "", nil
	}
	if len(first)+len(last) == 0 && !said[0].Own {
		first = []string{sayChecks}
	}
	in := map[string]bool{} // the sentences that stand in it
	more := false
	for _, x := range said {
		if !in[x.Why] {
			part := sayBefore
			if x.Own {
				part = sayOwn
			} else if x.Back {
				part = sayFixed
			}
			part += "“" + x.Why + "”"
			if len([]rune(strings.Join(slices.Concat(first, []string{part}, last, []string{sayMore}), " "))) > maxReason {
				more = true
				continue
			}
			in[x.Why] = true
			first = append(first, part)
		}
		if x.Key != "" {
			shown = append(shown, x.Key)
		}
	}
	if more {
		last = append(last, sayMore)
	}
	return strings.Join(append(first, last...), " "), shown
}

// gateSays moves change c on, its approvals and tests being there, as far as this
// rule goes: to its owner, to waiting, or (true) to its turn.
func (p *pass) gateSays(ctx context.Context, c *Change, rs []Review) (bool, error) {
	if len(c.GateFiles) == 0 {
		return true, nil
	}
	q, err := p.Store.Standing(ctx, *c, p.Cfg.Pair())
	if err != nil {
		return false, err
	}
	if why, shown := asksOwner(p.Cfg.Pair(), *c, rs, q); why != "" {
		c.State, c.Kind, c.WaitingOn, c.Reason, c.GateShown, c.GateOpen = NeedsOwner, KindGate, "", why, shown, nil
		for _, x := range q.Said {
			c.GateOpen = append(c.GateOpen, x.Key)
		}
		return false, nil
	}
	if q.Wait {
		c.WaitingOn = "The same work was asked for before this, and its reviewers have not finished. It goes on after them, or when that one is closed."
		return false, nil
	}
	return true, nil
}

// Shown names the question its owner reads about c, as its button sends it back:
// Decide takes a yes to that one and to no other. It is never "", which is what a
// page from before this sends.
func (c Change) Shown() string {
	if len(c.GateShown) == 0 {
		return "none"
	}
	return strings.Join(c.GateShown, ",")
}

// Said is one sentence with which a reviewer called a change sensitive.
type Said struct {
	// Key names it for good: the request it was said of, and which one it is there.
	Key string
	Why string
	Own bool // it was said of this very request
	// Back: the one it was said of was sent back, and is not the same any more.
	Back bool
}

// Question is rule 4 about one change.
type Question struct {
	// Said is what reviewers said of the work and its owner has not said yes to, of
	// this request first.
	Said []Said
	// Wait: an older request with the same work may still be called sensitive.
	Wait bool
}

// kin is a request as rule 4 sees it.
type kin struct {
	id      int64
	pr      int
	landed  bool
	back    bool // it was sent back by its reviewers
	tokens  []string
	diff    string
	gate    []string
	said    []string // what reviewers called it sensitive with
	open    []string // the keys of all that was open when its owner was asked about it, shown or not
	yes     []string // and of what they said yes to
	pending bool     // it waits for its reviewers
	asked   time.Time
	content []byte
}

// key names the nth sentence said of k.
func (k kin) key(n int) string { return fmt.Sprintf("%d:%d", k.id, n) }

// askedFor reports whether its owner was asked about k because of q.
func (k kin) askedFor(q kin) bool {
	return slices.ContainsFunc(slices.Concat(k.open, k.yes), func(s string) bool { return strings.HasPrefix(s, fmt.Sprintf("%d:", q.id)) })
}

// alikeFor is how long a question is looked for by likeness, and not only by what
// the work is known by. Some unrelated changes are alike by chance
// (content.go), and a question may stay unanswered for ever.
const alikeFor = 30 * 24 * time.Hour

// standing is rule 4 about the lander_changes row id, whose reviewers are to be
// waited for by name. It is worked out from what there is at the moment it is asked,
// so what is said later counts as well.
//
// 🔴 WHAT WAS SAID IS KEPT FOR GOOD (gate_said, which only FinishReview writes and
// nothing takes away: not a new review, not "land it anyway", not a close), and ONE
// THING ENDS IT: its owner's yes to a question it stood in (gate_shown, which a yes
// copies to gate_yes).
func standing(ctx context.Context, tx querier, id int64, pair []string) (Question, error) {
	rows, err := tx.Query(ctx, `SELECT c.id, c.pr, c.state = 'landed', c.state = 'rejected' AND c.kind = 'review', c.tokens, c.diff, c.gate_files, c.gate_said, c.gate_open, c.gate_yes, c.asked_at,
			c.state = 'waiting' AND c.gate_files <> '{}' AND NOT c.gate_allowed AND NOT c.owner_allowed AND NOT `+blockedSQL("c")+`
				AND (SELECT count(*) FROM lander_reviews v WHERE v.owner_id = c.owner_id AND v.change_id = c.id AND v.state IN ('approve', 'block') AND v.vendor = ANY($1)) < cardinality($1::text[])
		FROM lander_changes c ORDER BY c.id`, append([]string{}, pair...))
	if err != nil {
		return Question{}, err
	}
	all, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (kin, error) {
		var k kin
		return k, row.Scan(&k.id, &k.pr, &k.landed, &k.back, &k.tokens, &k.diff, &k.gate, &k.said, &k.open, &k.yes, &k.asked, &k.pending)
	})
	if err != nil {
		return Question{}, err
	}
	i := slices.IndexFunc(all, func(k kin) bool { return k.id == id })
	if i < 0 {
		return Question{}, ErrNotFound
	}
	me := all[i]
	// open is the keys of what was said of q and not ended, as far as me goes. A yes
	// to another version is none to the very one that was called so.
	open := func(q kin) (out []int) {
		for n := range q.said {
			if !slices.ContainsFunc(all, func(k kin) bool {
				return slices.Contains(k.yes, q.key(n)) && (me.diff == "" || me.diff != q.diff || k.diff == me.diff)
			}) {
				out = append(out, n)
			}
		}
		return out
	}
	var raised []kin
	for _, k := range all {
		if (!k.landed && len(open(k)) > 0) || (k.pending && k.id < me.id) {
			raised = append(raised, k)
		}
	}
	if len(raised) == 0 {
		return Question{}, nil
	}
	var ids []int64
	for _, k := range all {
		if len(k.gate) > 0 && !k.landed {
			ids = append(ids, k.id)
		}
	}
	if rows, err = tx.Query(ctx, `SELECT id, content FROM lander_changes WHERE id = ANY($1)`, ids); err != nil {
		return Question{}, err
	}
	type print struct {
		ID      int64
		Content []byte
	}
	prints, err := pgx.CollectRows(rows, pgx.RowToStructByPos[print])
	if err != nil {
		return Question{}, err
	}
	for _, p := range prints {
		all[slices.IndexFunc(all, func(k kin) bool { return k.id == p.ID })].content = p.Content
	}
	var out Question
	for _, q := range raised {
		if !slices.Contains(workOf(all, q.id), me.id) {
			continue
		}
		left := open(q)
		if len(left) == 0 {
			out.Wait = true
		}
		for _, n := range left {
			x := Said{Key: q.key(n), Why: q.said[n], Own: q.id == me.id, Back: q.back && (q.diff == "" || q.diff != me.diff)}
			if x.Own {
				out.Said = slices.Insert(out.Said, 0, x)
			} else {
				out.Said = append(out.Said, x)
			}
		}
	}
	return out, nil
}

// workOf is the requests that are the same work as request id:
//   - what shares a pull request, a commit, a whole diff or a branch with one that is,
//     and so on from there. What landed is part of it and leads no further, since a
//     branch may be used again;
//   - what its owner was asked about because of it;
//   - what is mostly the text of request id, or of one they were so asked about, for
//     alikeFor. 🔴 NOT of what is only alike itself: by chance some are, and from like
//     to like everything would be one work.
func workOf(all []kin, id int64) []int64 {
	q := all[slices.IndexFunc(all, func(k kin) bool { return k.id == id })]
	out := []kin{q}
	in := map[int64]bool{id: true}
	for i := 0; i < len(out); i++ {
		x := out[i]
		textual := !x.landed && (x.id == id || x.askedFor(q))
		for _, k := range all {
			if in[k.id] {
				continue
			}
			if (!x.landed && (k.pr == x.pr || slices.ContainsFunc(k.tokens, func(t string) bool { return slices.Contains(x.tokens, t) }))) || k.askedFor(q) ||
				(textual && len(k.gate) > 0 && !k.landed && k.asked.Sub(q.asked).Abs() < alikeFor && sameText(k, x, id)) {
				in[k.id] = true
				out = append(out, k)
			}
		}
	}
	ids := []int64{}
	for _, k := range out {
		ids = append(ids, k.id)
	}
	return ids
}

// sameText reports whether k is mostly the text of x, which is request q or was
// asked about for it. Where k or q itself is too short to say, it is when both change
// the same of the checks.
func sameText(k, x kin, q int64) bool {
	if len(k.content) == 0 || (len(x.content) == 0 && x.id == q) {
		return slices.Equal(k.gate, x.gate)
	}
	return alike(k.content, x.content)
}

// RoutineGate reports whether c changed the checks and went on without its
// owner's yes, which takes both reviewers' "routine".
func (c Change) RoutineGate() bool {
	return len(c.GateFiles) > 0 && !c.GateAllowed && (c.State == Landed || c.State == WouldLand)
}

// guarded is the code of rule 2. names are the functions, constants and
// variables that count, a method as Type.Name; nil is the whole file.
// 🔴 EACH IS COMPARED WHOLE, before and after: one that is renamed, moved or
// removed is changed.
//
// 🔴 NOTHING GUARDED IS A VARIABLE, this list included: other code in the package could
// give it another value, and no guarded line would change.
func guarded() []guard {
	return []guard{
		{"internal/lander/risk.go", nil, sayRule},
		{"internal/landverdict/*.go", nil, sayDoor},
		// What the list says, from asking to landing.
		{"internal/lander/ask.go", []string{"Prepare", "diffKey"}, sayDoor},
		{"internal/lander/content.go", []string{"contentOf", "mix", "alike"}, sayDoor},
		{"internal/lander/lander.go", []string{"ParseConfig", "Config.Pair", "Config.Counted", "DecisionAllowGate"}, sayDoor},
		{"internal/lander/reviews.go", []string{"judge", "Review.Decided", "ReviewApprove", "ReviewBlock", "ParseVerdict"}, sayDoor},
		{"internal/lander/gate.go", []string{"pass.gate", "missingJobs"}, sayDoor},
		{"internal/lander/engine.go", []string{"pass.land", "pass.unapproved", "pass.verifyChain"}, sayDoor},
		{"internal/lander/pgstore.go", []string{"PG.tx", "PG.led", "PG.locked", "changeCols", "scanChange", "changes", "one", "saveChange", "reviewCols", "scanReview", "PG.Reviews", "PG.EnsureReviews",
			"PG.Members", "PG.Standing", "PG.Ask", "PG.ClaimReview", "PG.FinishReview", "hashLease", "PG.Decide", "Decisions", "PG.BeginLanding", "PG.ConfirmRule"}, sayDoor},
		{"internal/lander/records.go", []string{"blockedSQL", "stopsSQL", "tokensOf", "PG.Release", "PG.End"}, sayDoor},
		{"internal/officers/sensitive_match.go", nil, sayRule},
		{"internal/officership/sensitive_files.go", nil, sayRule},
		{"internal/cmd/server/lander.go", []string{"parseLander", "enableLander"}, sayDoor},
		// An answer, from the reviewer's program to the server.
		{"internal/landreview/risk.go", nil, sayRule},
		{"internal/landreview/landreview.go", []string{"Prompt", "Reviewer.Review", "Reviewer.command", "claudeAnswer"}, sayDoor},
		{"internal/landreview/codex.go", []string{"codexTurn.Write", "codexTurn.end"}, sayDoor},
		{"internal/landreview/model.go", []string{"notAsked"}, sayDoor},
		{"internal/landreview/pair.go", []string{"Together"}, sayDoor},
		{"internal/landreview/prepare.go", []string{"Git.Prepare"}, sayDoor},
		{"internal/landreview/worker.go", []string{"Run", "one"}, sayDoor},
		{"cmd/muster/lander.go", []string{"landerQueue.claim", "landerQueue.Claim", "landerQueue.Finish", "landerQueue.Reviewers"}, sayDoor},
		{"internal/api/lander.go", []string{"Server.EnableLander", "Server.askLander", "Server.landerReviewKey", "Server.handleLanderVerdict", "Server.handleLanderClaim", "Server.requireLander", "Server.registerLanderRoutes"}, sayDoor},
		{"internal/api/lander_page.go", []string{"landerAllows", "landerAllowGate", "Server.handleLanderAllow", "Server.handleLanderDo", "Server.landerPress"}, sayDoor},
		{"internal/api/lander_live.go", []string{"landerDoors.HandleFunc"}, sayDoor},
	}
}

type guard struct {
	path  string
	names []string
	say   string
}

// gateList is the function whose entries decide which changes this rule is
// about: one that is taken out asks, one that is added does not.
const (
	gateListFile = "internal/lander/lander.go"
	gateList     = "DefaultGatePaths"
)

// gateRule is rule 2 about a pull request's commit: what its owner reads, "" when
// nothing of the list is touched. It reads the files themselves, at the commit
// and where it left main, never the lines of a diff: those do not say which
// function or which part of a workflow they are in.
func gateRule(ctx context.Context, cfg Config, gh GitHub, head string) (string, error) {
	cmp, err := gh.Compare(ctx, cfg.Base, head)
	if err != nil {
		return "", err
	}
	if !fullSHA.MatchString(cmp.MergeBase) {
		return "", errors.New("GitHub did not say where it left the main version")
	}
	read := func(p, sha string) ([]byte, error) {
		b, err := gh.FileAt(ctx, p, sha)
		if err == nil && b == nil {
			b = []byte{} // it is there, and empty
		}
		return b, err
	}
	for _, f := range cmp.Files {
		old := f.Path
		if f.Previous != "" && f.Status == "renamed" {
			old = f.Previous
		}
		for _, p := range slices.Compact([]string{old, f.Path}) {
			if len(officership.SensitiveFiles(cfg.GatePaths, []officership.File{{Path: p}})) == 0 || !ruled(p) {
				continue
			}
			var was, is []byte
			if p == old && f.Status != "added" && f.Status != "copied" {
				if was, err = read(p, cmp.MergeBase); err != nil {
					return "", err
				}
			}
			if p == f.Path && f.Status != "removed" {
				if is, err = read(p, head); err != nil {
					return "", err
				}
			}
			if say := alwaysAsks(p, was, is); say != "" {
				return say, nil
			}
		}
	}
	return "", nil
}

func isWorkflow(p string) bool {
	return strings.HasPrefix(p, ".github/workflows/") && (strings.HasSuffix(p, ".yml") || strings.HasSuffix(p, ".yaml"))
}

// ruled reports whether the list has anything to say about file p.
func ruled(p string) bool {
	if isWorkflow(p) || p == gateListFile {
		return true
	}
	for _, g := range guarded() {
		if ok, _ := path.Match(g.path, p); ok && !strings.HasSuffix(p, "_test.go") {
			return true
		}
	}
	return false
}

// alwaysAsks is rule 2 about one file, before and after; nil is a file that is
// not there.
func alwaysAsks(p string, was, is []byte) string {
	if isWorkflow(p) {
		a, err := workflowOf(was)
		b, err2 := workflowOf(is)
		switch {
		case err2 != nil, err != nil:
			return sayUnread
		case !a.allows(b):
			return sayWorkflow
		}
		return ""
	}
	for _, g := range guarded() {
		if ok, _ := path.Match(g.path, p); !ok || strings.HasSuffix(p, "_test.go") {
			continue
		}
		a, err := codeOf(was, g.names)
		b, err2 := codeOf(is, g.names)
		if err != nil || err2 != nil {
			return sayUnread
		}
		if a != b {
			return g.say
		}
	}
	if p == gateListFile {
		a, err := listOf(was)
		b, err2 := listOf(is)
		if err != nil || err2 != nil {
			return sayUnread
		}
		for _, entry := range a {
			if !slices.Contains(b, entry) {
				return sayRule
			}
		}
	}
	return ""
}

// --- a workflow -----------------------------------------------------------------

// workflow is what of a workflow file decides its power.
type workflow struct {
	on string // what starts it, whole
	// grants are what a job may do or is given: one more asks, one less does not.
	grants map[string]bool
	jobs   map[string]power
}

// power is what a job may do on GitHub.
type power struct {
	// usual: it names no permissions, so it has the repository's own default.
	usual bool
	// writes: it names one to write. Then the condition it runs under counts.
	writes bool
	// publishes: and one to more than issues and pull requests. Then the jobs it
	// waits for count too: they are what keeps something untested in.
	publishes bool
	cond      string
	needs     []string
}

// allows reports whether b may do nothing that a may not.
func (a workflow) allows(b workflow) bool {
	if b.on != "" && a.on != b.on { // one that is gone starts nothing
		return false
	}
	for g := range b.grants {
		if !a.grants[g] {
			return false
		}
	}
	usual := false
	for _, was := range a.jobs {
		usual = usual || was.usual
	}
	for name, now := range b.jobs {
		was, there := a.jobs[name]
		// The default is nobody's gain where a job beside it has it already; to one
		// that had less, or where none had it, it is.
		if now.usual && (!usual || (there && !was.usual)) {
			return false
		}
		if !now.writes || !there {
			continue // a new one that writes is a new grant
		}
		if was.cond != now.cond {
			return false
		}
		// 🔴 ONE THAT IS GONE COUNTS: what it waits for instead may be weaker.
		for _, n := range was.needs {
			if now.publishes && !slices.Contains(now.needs, n) {
				return false
			}
		}
	}
	return true
}

// secretsIn is the secrets a text names, "*" for a way that does not say which.
// GITHUB_TOKEN is none: what that one may do is the permissions' to say. It
// looks at everything after the first ${{, since where an expression ends is not
// for a pattern to say.
func secretsIn(s string) (out []string) {
	_, s, there := strings.Cut(s, "${{")
	if !there {
		return nil
	}
	for _, m := range regexp.MustCompile(`(?i)\bsecrets\b(\s*\.\s*[a-z0-9_-]+)?`).FindAllStringSubmatch(s, -1) {
		name := strings.ToUpper(strings.Trim(m[1], ". \t\n"))
		if name == "" {
			name = "*"
		}
		if name != "GITHUB_TOKEN" {
			out = append(out, name)
		}
	}
	return out
}

// secretsOf is secretsIn of every text in v.
func secretsOf(v any) (out []string) {
	switch v := v.(type) {
	case string:
		return secretsIn(v)
	case []any:
		for _, x := range v {
			out = append(out, secretsOf(x)...)
		}
	case map[string]any:
		for _, x := range v {
			out = append(out, secretsOf(x)...)
		}
	}
	return out
}

// tree reads a YAML node into plain values: a string, a list or a map. It
// refuses what GitHub refuses (a key said twice), what it does not know (a merge
// key) and what never ends.
func tree(n *yaml.Node, left *int) (any, error) {
	if *left--; *left < 0 {
		return nil, errors.New("too much of it")
	}
	switch n.Kind {
	case yaml.AliasNode:
		return tree(n.Alias, left)
	case yaml.ScalarNode:
		return n.Value, nil
	case yaml.SequenceNode:
		out := []any{}
		for _, c := range n.Content {
			v, err := tree(c, left)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case yaml.MappingNode:
		out := map[string]any{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			if k.Kind != yaml.ScalarNode || k.Tag == "!!merge" {
				return nil, errors.New("a key that is not a word")
			}
			if _, twice := out[k.Value]; twice {
				return nil, errors.New("a key said twice")
			}
			v, err := tree(n.Content[i+1], left)
			if err != nil {
				return nil, err
			}
			out[k.Value] = v
		}
		return out, nil
	}
	return nil, errors.New("not YAML")
}

func workflowOf(src []byte) (workflow, error) {
	w := workflow{grants: map[string]bool{}, jobs: map[string]power{}}
	if src == nil {
		return w, nil
	}
	dec := yaml.NewDecoder(bytes.NewReader(src))
	var doc, more yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return w, err
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return w, errors.New("more than one document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 {
		return w, errors.New("not one document")
	}
	left := 200_000
	v, err := tree(doc.Content[0], &left)
	if err != nil {
		return w, err
	}
	top, ok := v.(map[string]any)
	jobs, ok2 := top["jobs"].(map[string]any)
	if !ok || !ok2 || top["on"] == nil {
		return w, errors.New("not a workflow")
	}
	w.on = fmt.Sprintf("%q", top["on"]) // maps print in the order of their keys
	gives := func(job string, v any) {
		var walk func(at string, v any)
		walk = func(at string, v any) {
			switch v := v.(type) {
			case string:
				for _, s := range secretsIn(v) {
					w.grants["secret "+s+" in "+job+" for "+at] = true
				}
			case []any:
				for _, x := range v {
					walk(at, x)
				}
			case map[string]any:
				// Of a step, whose code it is given to.
				if u, ok := v["uses"].(string); ok {
					at = u // with its version: another one is other code
				} else if _, ok := v["run"]; ok {
					at = "a command"
				}
				for _, x := range v {
					walk(at, x)
				}
			}
		}
		walk("the job", v)
	}
	for k, v := range top {
		if k != "jobs" {
			gives("every job", v)
		}
	}
	for name, v := range jobs {
		job, ok := v.(map[string]any)
		if !ok {
			return w, errors.New("a job that is none")
		}
		gives(name, job)
		// A secret of the whole job, or of every job, is given to each action in it.
		var all []string
		for k, v := range top {
			if k != "jobs" {
				all = append(all, secretsOf(v)...)
			}
		}
		for k, v := range job {
			if k != "steps" {
				all = append(all, secretsOf(v)...)
			}
		}
		steps, _ := job["steps"].([]any)
		for _, step := range steps {
			if st, ok := step.(map[string]any); ok && st["uses"] != nil {
				for _, s := range all {
					w.grants[fmt.Sprintf("secret %s in %s for %v", s, name, st["uses"])] = true
				}
			}
		}
		if s, ok := job["secrets"]; ok {
			w.grants[fmt.Sprintf("%s hands on %q to %q", name, s, job["uses"])] = true
		}
		if e, ok := job["environment"]; ok {
			w.grants[fmt.Sprintf("%s is in %q", name, e)] = true
		}
		perms, said := job["permissions"]
		if !said {
			perms, said = top["permissions"]
		}
		can := []string{}
		switch p := perms.(type) {
		case map[string]any:
			for what, level := range p {
				if level != "read" && level != "none" {
					can = append(can, what)
				}
			}
		case string:
			if p != "read-all" {
				can = append(can, "everything")
			}
		default:
			can = append(can, "everything")
		}
		x := power{usual: !said, writes: said && len(can) > 0}
		for _, c := range can {
			if said {
				w.grants[name+" may write "+c] = true
				x.publishes = x.publishes || (c != "issues" && c != "pull-requests")
			}
		}
		if c, ok := job["if"]; ok {
			x.cond = fmt.Sprintf("%q", c)
		}
		switch n := job["needs"].(type) {
		case string:
			x.needs = []string{n}
		case []any:
			for _, s := range n {
				x.needs = append(x.needs, fmt.Sprint(s))
			}
		}
		w.jobs[name] = x
	}
	return w, nil
}

// --- Go -------------------------------------------------------------------------

// listOf is the entries of gateList in a Go file. Only a function that
// does nothing but answer a plain list of strings is read: anything else is an error, since what it comes to is not known.
func listOf(src []byte) ([]string, error) {
	if src == nil {
		return nil, nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	plain := errors.New("the list is not there, or not a plain one")
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != gateList || fn.Recv != nil {
			continue
		}
		if fn.Body == nil || len(fn.Body.List) != 1 || fn.Type.TypeParams != nil || len(fn.Type.Params.List) != 0 {
			return nil, plain
		}
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			return nil, plain
		}
		l, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok {
			return nil, plain
		}
		if t, ok := l.Type.(*ast.ArrayType); !ok || t.Len != nil || fmt.Sprint(t.Elt) != "string" {
			return nil, plain
		}
		var out []string
		for _, x := range l.Elts {
			lit, ok := x.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return nil, plain
			}
			entry, err := strconv.Unquote(lit.Value)
			if err != nil {
				return nil, err
			}
			out = append(out, entry)
		}
		return out, nil
	}
	return nil, plain
}

// codeOf is the named declarations of a Go file as their words, one per line,
// with the imports they use; names nil is the whole file. Comments are left out,
// but for those the compiler obeys. Of a name that is not there it says so.
func codeOf(src []byte, names []string) (string, error) {
	if src == nil {
		return "", nil
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "x.go", src, parser.SkipObjectResolution)
	if err != nil {
		return "", err
	}
	file := fset.File(f.FileStart)
	words, orders := wordsOf(src)
	if names == nil {
		return strings.Join(slices.Concat(orders, words), "\n"), nil
	}
	found := map[string][]string{}
	add := func(name string, n ast.Node) {
		if slices.Contains(names, name) {
			w, _ := wordsOf(src[file.Offset(n.Pos()):file.Offset(n.End())])
			found[name] = append(found[name], w...)
		}
	}
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			name := d.Name.Name
			if d.Recv != nil && len(d.Recv.List) == 1 {
				t := d.Recv.List[0].Type
				if s, ok := t.(*ast.StarExpr); ok {
					t = s.X
				}
				if id, ok := t.(*ast.Ident); ok {
					name = id.Name + "." + name
				}
			}
			add(name, d)
		case *ast.GenDecl:
			for _, s := range d.Specs {
				if v, ok := s.(*ast.ValueSpec); ok {
					for _, n := range v.Names {
						add(n.Name, v)
					}
				}
			}
		}
	}
	out := orders
	used := map[string]bool{}
	for _, name := range names {
		if found[name] == nil {
			found[name] = []string{"missing"}
		}
		out = append(append(out, "= "+name), found[name]...)
		for _, w := range found[name] {
			used[w] = true
		}
	}
	// An import says what a word means.
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		name := path.Base(p)
		if major(name) {
			name = path.Base(path.Dir(p))
		}
		if im.Name != nil {
			name = im.Name.Name
		}
		if used[name] || name == "." {
			out = append(out, "import "+name+" "+p)
		}
	}
	return strings.Join(out, "\n"), nil
}

// major reports whether the last part of an import's path is a version, and not a
// name.
func major(s string) bool {
	return len(s) > 1 && s[0] == 'v' && strings.Trim(s[1:], "0123456789") == ""
}

// wordsOf is the tokens of a piece of Go, and the comments the compiler obeys.
func wordsOf(src []byte) (words, orders []string) {
	fset := token.NewFileSet()
	var s scanner.Scanner
	s.Init(fset.AddFile("", fset.Base(), len(src)), src, nil, scanner.ScanComments)
	for {
		_, t, lit := s.Scan()
		switch {
		case t == token.EOF:
			return words, orders
		case t == token.COMMENT:
			if strings.HasPrefix(lit, "//go:") || strings.HasPrefix(lit, "// +build") || strings.HasPrefix(lit, "//+build") {
				orders = append(orders, lit)
			}
		case t == token.SEMICOLON && lit == "\n": // the end of a line
			words = append(words, ";")
		case t == token.STRING:
			words = append(words, strconv.Quote(lit)) // one line, whatever it holds
		case lit != "":
			words = append(words, lit)
		default:
			words = append(words, t.String())
		}
	}
}
