package lander

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ZacxDev/muster/internal/connectors"
	"github.com/ZacxDev/muster/internal/landverdict"
	"github.com/ZacxDev/muster/internal/officership"
)

// GitHub is what the engine asks of GitHub, for the one repository
// (*officership.REST, with the Lander App's own token).
type GitHub interface {
	PR(ctx context.Context, n int) (officership.PR, error)
	PRFiles(ctx context.Context, n int) ([]officership.File, error)
	PRComments(ctx context.Context, n int) ([]officership.Comment, error)
	PRCommits(ctx context.Context, n int) ([]officership.CommitDetail, error)
	Compare(ctx context.Context, base, head string) (officership.Compare, error)
	// FileAt is a file at a commit.
	FileAt(ctx context.Context, path, ref string) ([]byte, error)
	Tree(ctx context.Context, sha string) (map[string]string, error)
	CommentTrail(ctx context.Context, n int) (officership.CommentTrail, error)
	// Access is the repository's owner, read as the App.
	Access(ctx context.Context) (officership.RepoOwner, error)
	// Looks reads many pull requests with their comments at once. Every one has
	// an answer.
	Looks(ctx context.Context, ns []int) map[int]officership.Look
	// Allowances is what is left of what GitHub allows in an hour.
	Allowances() []officership.Allowance
	BranchSHA(ctx context.Context, branch string) (string, error)
	CommitDetail(ctx context.Context, sha string) (officership.CommitDetail, error)
	CreateRef(ctx context.Context, ref, sha string) error
	MergeInto(ctx context.Context, base, head, message string) (string, error)
	UpdateBranch(ctx context.Context, branch, before, after string) error
	DeleteBranch(ctx context.Context, branch string) error
	WorkflowRuns(ctx context.Context, path, sha, event string) ([]officership.WorkflowRun, error)
	RunJobs(ctx context.Context, id int64) ([]officership.WorkflowJob, error)
	RerunFailedJobs(ctx context.Context, id int64) error
	CancelRun(ctx context.Context, id int64) error
	Rulesets(ctx context.Context) ([]officership.Ruleset, error)
}

// Teller tells people. Both may be called again for the same thing after a
// crash; neither is ever skipped.
type Teller interface {
	TellOwner(ctx context.Context, e Event) error
	TellAsker(ctx context.Context, c Change) error
	// TellWait tells whoever asked that c waits (WaitHeld, WaitsLong).
	TellWait(ctx context.Context, c Change, what string) error
	// SettleOwner takes back every question to the owner about a change that
	// is not one of needs: it landed, ended, or was decided.
	SettleOwner(ctx context.Context, needs []int64) error
}

// The engine's clocks.
const (
	// LeaseTTL is how long a leader keeps the lead without renewing it.
	LeaseTTL = 5 * time.Minute
	// moveMain bounds the one request that moves main, and landMargin is how
	// much of the lease must be left before it is sent.
	moveMain   = 45 * time.Second
	landMargin = 2 * time.Minute
	// runAppears is how long a batch's CI run may take to exist.
	runAppears = 15 * time.Minute
	// runLimit is how long it may take to finish.
	runLimit = 4 * time.Hour
	// rerunSettles is how long GitHub may still show the old attempt after a
	// re-run was asked for.
	rerunSettles = 5 * time.Minute
	// reviewSilence is how long a change may wait for a reviewer before its
	// owner hears of it.
	reviewSilence = 6 * time.Hour
	// maxErrors is how many passes in a row may end in an error about the one
	// batch there is. 🔴 NO CHANGE STALLS THE QUEUE FOR LONGER, WHATEVER THE
	// ERROR: the batch is dropped then, and its changes are tried one by one.
	maxErrors = 5
	// heldEvery is how often a held change is looked at.
	heldEvery = 10 * time.Minute
	// maxWalk bounds how far back main's history is read in one pass.
	maxWalk = 60
)

// Engine is the queue. One Tick is one pass: it reads GitHub, moves the state
// at most one step per batch, and returns.
type Engine struct {
	Cfg    Config
	GH     GitHub
	Store  Store
	Tell   Teller
	Holder string // this process, unique
	Now    func() time.Time
	Logf   func(format string, args ...any)
	// Publish rewrites the scoreboard page for the week starting at from (to is
	// its end, or now for one still going) and answers the page (nil: none).
	Publish func(ctx context.Context, st State, from, to time.Time) (page int64, err error)

	unbuilt int // batches in a row that could not be built
	pace    pace
	// heldSeen is when each held change was last looked at.
	heldSeen map[int64]time.Time
}

func (e *Engine) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf("lander: "+format, args...)
	}
}

// Tick is one pass. An error means the pass stopped where it could not read
// or write something; the next one starts from what the tables and GitHub say.
func (e *Engine) Tick(ctx context.Context) error {
	st, l, ok, err := e.Store.Lead(ctx, e.Holder, e.Now(), LeaseTTL)
	if err != nil || !ok {
		return err
	}
	p := &pass{Engine: e, st: st, l: l, mode: st.Mode(e.Cfg.Mode)}
	err = p.run(ctx)
	// Told whatever the pass met: what is recorded is owed.
	return errors.Join(err, p.nag(ctx), p.tell(ctx), p.clean(ctx), p.publish(ctx))
}

// pass is one Tick's state.
type pass struct {
	*Engine
	st   State
	l    Lead
	mode Mode
	main string
	// around is how many commits on main this pass found that the Lander did
	// not land, unsettled that it could not tell.
	around    int
	unsettled bool
	// nobody: the repository is an organization's, and OwnerLogins is empty.
	nobody bool
}

// relied reports whether what goes around the Lander is told: while it is on,
// and for ever after it first was, stopped or practising included.
func (p *pass) relied() bool { return p.mode == ModeOn || p.st.EverOn() }

func (p *pass) run(ctx context.Context) error {
	if err := p.Store.NoteMode(ctx, p.l, p.mode, p.Now()); err != nil {
		return err
	}
	// Not knowing the rule stops no landing: every landing is checked on its
	// own. Not knowing main stops everything.
	if err := p.watch(ctx); err != nil {
		return err
	}
	if p.nobody { // whose comments count is not known
		p.mode = ModeOff
	}
	b, err := p.Store.ActiveBatch(ctx)
	if err != nil {
		return err
	}
	if p.mode == ModeOff {
		if b != nil {
			return p.drop(ctx, *b, "the Lander was stopped", nil)
		}
		return nil
	}
	if b != nil {
		if err := p.progress(ctx, *b); err != nil {
			// The others go on: their reviews do not wait for this batch.
			_, rerr := p.refresh(ctx)
			return errors.Join(err, p.stuck(ctx, *b, err), rerr)
		}
	}
	ready, err := p.refresh(ctx)
	if err != nil || b != nil {
		return err // one batch at a time; the next one is the next pass's
	}
	return p.form(ctx, ready)
}

// settleMain accounts for every commit that is new on main since the last
// pass: a batch of ours that got there (recorded as landed, whatever its row
// said: the crash between the move and its record), or a commit the Lander
// did not land.
func (p *pass) settleMain(ctx context.Context) (err error) {
	defer func() { p.unsettled = err != nil }()
	now := p.Now()
	if p.st.MainSHA == p.main {
		return nil
	}
	if p.st.MainSHA == "" {
		// The first look: there is nothing to compare with. A batch cannot
		// exist yet.
		p.st.MainSHA = p.main
		return p.Store.SetMain(ctx, p.l, p.main, now)
	}
	var direct []officership.CommitDetail
	sha, reached := p.main, false
	for range maxWalk {
		if sha == p.st.MainSHA {
			reached = true
			break
		}
		b, err := p.Store.BatchByHead(ctx, sha)
		if err != nil {
			return err
		}
		if b != nil {
			if b.State != BatchLanded {
				if err := p.landed(ctx, *b, sha); err != nil {
					return err
				}
			}
			sha = b.BaseSHA
			continue
		}
		d, err := p.GH.CommitDetail(ctx, sha)
		if err != nil {
			return fmt.Errorf("read main's history: %w", err)
		}
		direct = append(direct, d)
		if len(d.Parents) == 0 {
			break
		}
		sha = d.Parents[0]
	}
	p.around = len(direct)
	if len(direct) > 0 || !reached {
		if err := p.Store.AddEvent(ctx, p.l, p.directEvent(direct, reached)); err != nil {
			return err
		}
	}
	p.st.MainSHA = p.main
	return p.Store.SetMain(ctx, p.l, p.main, now)
}

// directEvent is what the owner is told about commits the Lander did not
// land. Before it was ever on, people change main as they always did, and
// those are only counted; from then on each is told, whatever the mode, and
// one made while the server was down when it is next seen.
func (p *pass) directEvent(direct []officership.CommitDetail, reached bool) Event {
	ev := Event{Kind: EventDirect, Key: EventDirect + ":" + p.main, Count: len(direct), Tell: p.relied(), At: p.Now(), Detail: p.main}
	for _, d := range direct {
		_, shas := Reverts("", "", []string{d.Message})
		ev.Reverts = append(ev.Reverts, shas...)
	}
	switch {
	case !reached:
		ev.Text = "The main version of the code was changed without the Lander, and its earlier history is no longer where it was. " +
			"Someone may have rewritten it. Check who can change it."
	case len(direct) == 1:
		ev.Text = "A change reached the main version of the code without going through the Lander: “" + subject(direct[0].Message) + "”. " +
			"Nothing was undone. If that was not you, check who can change it."
	default:
		ev.Text = fmt.Sprintf("%d changes reached the main version of the code without going through the Lander, the newest “%s”. "+
			"Nothing was undone. If that was not you, check who can change it.", len(direct), subject(direct[0].Message))
	}
	if p.mode != ModeOn {
		ev.Text += " The Lander is not landing changes at the moment."
	}
	return ev
}

func subject(message string) string {
	s, _, _ := strings.Cut(message, "\n")
	return clean(s, 120)
}

// landed records that main contains batch b's tested commit.
func (p *pass) landed(ctx context.Context, b Batch, main string) error {
	members, err := p.Store.Members(ctx, b)
	if err != nil {
		return err
	}
	now := p.Now()
	for i := range members {
		members[i].State, members[i].EndedAt, members[i].WaitingOn, members[i].Group = Landed, now, "", ""
	}
	b.State, b.EndedAt, b.Detail = BatchLanded, now, ""
	if err := p.Store.EndBatch(ctx, p.l, b, members, main); err != nil {
		return err
	}
	p.logf("batch %d landed: %d change(s), main is %s", b.ID, len(members), short(main))
	return nil
}

// drop ends a batch that decided nothing. Its members wait again, in the
// place they had, unless edit says otherwise.
func (p *pass) drop(ctx context.Context, b Batch, why string, edit func(*Change)) error {
	members, err := p.Store.Members(ctx, b)
	if err != nil {
		return err
	}
	for i := range members {
		m := &members[i]
		m.State, m.MergeSHA = Waiting, ""
		if edit != nil {
			edit(m)
		}
	}
	b.State, b.EndedAt, b.Detail = BatchDropped, p.Now(), why
	p.logf("batch %d dropped: %s", b.ID, why)
	return p.Store.EndBatch(ctx, p.l, b, members, "")
}

// progress moves the active batch one step.
func (p *pass) progress(ctx context.Context, b Batch) error {
	switch b.State {
	case BatchBuilding:
		// Building finishes within one pass, so this one was interrupted.
		return p.drop(ctx, b, "building it was interrupted", nil)
	case BatchLanding:
		// 🔴 THE MOVE WAS SENT, OR WAS ABOUT TO BE, and main does not contain
		// it (settleMain looked). Everything is read again before another try.
		b.State, b.Recount = BatchTesting, p.Cfg.other()
		if err := p.Store.SaveBatch(ctx, p.l, b); err != nil {
			return err
		}
	}
	if b.Mode != p.mode {
		return p.drop(ctx, b, "the Lander's mode changed", nil)
	}
	members, why, err := p.checkMembers(ctx, b)
	if err != nil {
		return err
	}
	if why != "" {
		return p.drop(ctx, b, why, nil)
	}
	// In practice people keep changing main; the batch is still a fair test of
	// what the Lander would have done.
	if p.mode == ModeOn && p.main != b.BaseSHA {
		return p.drop(ctx, b, "main moved", nil)
	}
	g, err := p.gate(ctx, b.HeadSHA, "push", b.BatchBranch())
	if err != nil {
		return err // unreadable: wait
	}
	if b.RunID == 0 && g.run.ID != 0 {
		b.RunID, b.RunURL = g.run.ID, g.run.URL
		if err := p.Store.SaveBatch(ctx, p.l, b); err != nil {
			return err
		}
	}
	now := p.Now()
	// 🔴 ONE ATTEMPT, OR THE ONE RE-RUN THE LANDER ASKED FOR. Tests run again
	// until they pass prove nothing, so an attempt or a run that is somebody
	// else's decides nothing: the batch is tested afresh.
	if g.run.ID != 0 && (g.run.ID != b.RunID || g.run.Attempt > 2 || (g.run.Attempt == 2 && !b.RerunAsked)) {
		return errors.Join(p.Store.AddEvent(ctx, p.l, Event{Kind: EventRerun, Key: fmt.Sprintf("%s:%d", EventRerun, b.ID), Tell: true, At: now, Count: 1, Detail: g.run.URL,
			Text: "The tests of a change were run again, and the Lander has no record of asking for that. The result was not used; the change is tested again from the start."}),
			p.unclear(ctx, b, "its tests were run again by someone else"))
	}
	if g.state != gatePending && g.run.Conclusion != "success" && g.run.Attempt <= 1 {
		return p.rerun(ctx, b, g, now)
	}
	switch g.state {
	case gatePending:
		switch {
		// A run seen before exists: GitHub's list leaves a run out now and then
		// for a moment, so that one waits like any that is still going.
		case b.RunID == 0 && now.Sub(b.TestingAt) > runAppears:
			return p.unclear(ctx, b, "its tests never started")
		case now.Sub(b.TestingAt) > runLimit:
			return p.unclear(ctx, b, "its tests did not finish")
		}
		if b.Errors > 0 { // read well again: the count is of passes in a row
			b.Errors = 0
			return p.Store.SaveBatch(ctx, p.l, b)
		}
		return nil
	case gateUnclear:
		return p.unclear(ctx, b, g.detail)
	case gateRed:
		return p.red(ctx, b, members, g)
	}
	if g.run.Attempt > 1 {
		b.Flaky = b.Suspects
	}
	if p.mode == ModeShadow {
		return p.wouldLand(ctx, b, members)
	}
	return p.land(ctx, b, g)
}

// rerun runs a finished, not green batch's failed jobs again, once: GitHub's
// own attempt number says whether that happened, so a crash cannot make it
// twice. A crash before it is recorded as asked for makes the second attempt
// one the Lander cannot vouch for, and the batch is tested afresh.
func (p *pass) rerun(ctx context.Context, b Batch, g gate, now time.Time) error {
	if !b.RerunAt.IsZero() && now.Sub(b.RerunAt) < rerunSettles {
		return nil // asked; GitHub still shows the first attempt
	}
	if b.RerunAt.IsZero() {
		b.Suspects = g.failedNames()
	}
	b.RerunAt = now
	if err := p.Store.SaveBatch(ctx, p.l, b); err != nil {
		return err
	}
	if now.Sub(b.TestingAt) > runLimit {
		return p.unclear(ctx, b, "its failed tests could not be run again")
	}
	p.logf("batch %d: running its failed jobs again (%s)", b.ID, strings.Join(b.Suspects, ", "))
	if err := p.GH.RerunFailedJobs(ctx, g.run.ID); err != nil {
		return err
	}
	b.RerunAsked = true
	return p.Store.SaveBatch(ctx, p.l, b)
}

// stuck counts a pass that ended in an error about batch b, and drops it at
// the last one: more than one change are tried each alone, one alone goes to
// its owner. What it may have sent to main meanwhile, settleMain finds.
func (p *pass) stuck(ctx context.Context, b Batch, err error) error {
	if errors.Is(err, ErrFenced) {
		return nil
	}
	now, gerr := p.Store.ActiveBatch(ctx)
	if gerr != nil || now == nil || now.ID != b.ID {
		return gerr // it ended in spite of the error
	}
	b = *now
	b.Detail = clean(err.Error(), 300)
	if b.Errors++; b.Errors < maxErrors {
		return p.Store.SaveBatch(ctx, p.l, b)
	}
	n := 0
	return p.drop(ctx, b, "it could not be moved on: "+clean(err.Error(), 300), func(c *Change) {
		if n++; b.Size > 1 {
			c.Group = fmt.Sprintf("%d.%d", b.ID, n)
			return
		}
		c.State, c.Kind, c.Group = NeedsOwner, KindUnclear, ""
		c.Reason = fmt.Sprintf("The Lander met an error with it %d times in a row, so it was set aside for the others to go on.", maxErrors)
	})
}

// unclear drops a batch whose tests said neither yes nor no. More than one
// change are tried each alone, so one that hangs the tests costs the others
// nothing more; one alone goes to its owner the third time.
func (p *pass) unclear(ctx context.Context, b Batch, why string) error {
	n := 0
	return p.drop(ctx, b, why, func(c *Change) {
		if n++; b.Size > 1 {
			c.Group = fmt.Sprintf("%d.%d", b.ID, n)
			return
		}
		if c.Unclear++; c.Unclear >= MaxUnclear {
			c.State, c.Kind, c.Group = NeedsOwner, KindUnclear, ""
			c.Reason = fmt.Sprintf("Its tests gave no clear answer %d times in a row.", c.Unclear)
		}
	})
}

// red ends a batch whose tests failed twice: a change alone is rejected, more
// are split in halves that are tested on their own before anything else.
func (p *pass) red(ctx context.Context, b Batch, members []Change, g gate) error {
	b.State, b.EndedAt, b.Detail = BatchRed, p.Now(), strings.Join(g.failedNames(), ", ")
	if len(members) == 1 {
		c := &members[0]
		c.State, c.Kind, c.EndedAt, c.Group = Rejected, KindChecks, b.EndedAt, ""
		c.Reason = "A test failed, twice in a row, with this change on top of the main version."
		if len(g.failed) > 0 {
			c.CheckName, c.CheckURL = g.failed[0].Name, g.failed[0].URL
		}
		return p.Store.EndBatch(ctx, p.l, b, members, "")
	}
	half := (len(members) + 1) / 2
	for i := range members {
		n := 1
		if i >= half {
			n = 2
		}
		members[i].State, members[i].MergeSHA, members[i].Group = Waiting, "", fmt.Sprintf("%d.%d", b.ID, n)
	}
	p.logf("batch %d is red (%s): testing its halves", b.ID, b.Detail)
	return p.Store.EndBatch(ctx, p.l, b, members, "")
}

// wouldLand is practice mode's landing: everything but the move.
func (p *pass) wouldLand(ctx context.Context, b Batch, members []Change) error {
	b.State, b.EndedAt = BatchWouldLand, p.Now()
	for i := range members {
		members[i].State, members[i].EndedAt, members[i].Group = WouldLand, b.EndedAt, ""
	}
	p.logf("practice: batch %d would have landed (%d change(s))", b.ID, len(members))
	return p.Store.EndBatch(ctx, p.l, b, members, "")
}

// land moves main to exactly the commit that was tested. 🔴 THE LAST DOOR: what
// must be true of whatever lands is looked at here once more, whoever called it.
func (p *pass) land(ctx context.Context, b Batch, g gate) error {
	if g.state != gateGreen || g.run.SHA != b.HeadSHA {
		return errors.New("its tests are not green on the commit that would land")
	}
	members, err := p.Store.Members(ctx, b) // as they are now
	if err != nil {
		return err
	}
	if len(members) == 0 || len(members) != b.Size {
		return p.drop(ctx, b, "a change left it", nil)
	}
	if why, err := p.unapproved(ctx, members); err != nil {
		return err
	} else if why != "" {
		return p.drop(ctx, b, why, nil)
	}
	if why, err := p.verifyChain(ctx, b, members); err != nil {
		return err
	} else if why != "" {
		return p.drop(ctx, b, why, nil)
	}
	if err := p.Store.SaveBatch(ctx, p.l, b); err != nil { // its flaky jobs
		return err
	}
	// Enough of the lease must be left for the request to finish inside it.
	if p.l.Until.Sub(p.Now()) < landMargin {
		return nil
	}
	ok, err := p.Store.BeginLanding(ctx, p.l, b, p.Cfg.Mode)
	if err != nil {
		return err
	}
	if !ok {
		return nil // held or stopped this moment: the next pass drops it
	}
	mctx, cancel := context.WithTimeout(ctx, moveMain)
	defer cancel()
	moveErr := p.GH.UpdateBranch(mctx, p.Cfg.Base, b.BaseSHA, b.HeadSHA)
	// 🔴 MAIN SAYS WHETHER IT LANDED, not the answer to the request.
	main, err := p.GH.BranchSHA(ctx, p.Cfg.Base)
	if err != nil {
		return fmt.Errorf("read %s after moving it: %w", p.Cfg.Base, err)
	}
	if main == b.HeadSHA {
		return p.landed(ctx, b, main)
	}
	if moveErr == nil {
		return nil // moved again already, or not visible yet: settleMain sees it
	}
	b.State, b.Detail = BatchTesting, "GitHub refused to move main: "+clean(moveErr.Error(), 300)
	p.logf("batch %d: %s", b.ID, b.Detail)
	return errors.Join(p.stuck(ctx, b, moveErr), p.Store.AddEvent(ctx, p.l, Event{Kind: EventRefused,
		Key: fmt.Sprintf("%s:%d", EventRefused, b.ID), Tell: true, At: p.Now(), Count: 1, Detail: b.Detail,
		Text: "A tested change is ready, but GitHub did not let the Lander land it. It tries a few times more. The rule that protects the main version may not name the Lander."}))
}

// verifyChain reads the tested commit back: its members' merges, in order,
// straight on the base, and nothing else. "" when it is.
func (p *pass) verifyChain(ctx context.Context, b Batch, members []Change) (string, error) {
	sha := b.HeadSHA
	for i := len(members) - 1; i >= 0; i-- {
		d, err := p.GH.CommitDetail(ctx, sha)
		if err != nil {
			return "", err
		}
		if len(d.Parents) != 2 || d.Parents[1] != members[i].HeadSHA {
			return "the tested commit is not the one that was built", nil
		}
		sha = d.Parents[0]
	}
	if sha != b.BaseSHA {
		return "the tested commit does not sit on main", nil
	}
	return "", nil
}

// checkMembers reads b's members fresh: each still in it, not held here or on
// GitHub, open, at the same commit. why is the first that is not.
func (p *pass) checkMembers(ctx context.Context, b Batch) (members []Change, why string, err error) {
	members, err = p.Store.Members(ctx, b)
	if err != nil {
		return nil, "", err
	}
	if len(members) == 0 || len(members) != b.Size {
		return members, "a change left it", nil
	}
	// Read now, not with the rest: this is the last look before it may land.
	var ns []int
	for _, c := range members {
		ns = append(ns, c.PR)
	}
	looks := p.GH.Looks(ctx, ns)
	// 🔴 WHO MUST APPROVE MAY HAVE CHANGED SINCE IT WAS PUT IN: its approvals
	// are counted again, by the setting as it is now.
	if why, err := p.unapproved(ctx, members); err != nil || why != "" {
		return members, why, err
	}
	for _, c := range members {
		s, err := p.look(c, looks[c.PR])
		if err != nil {
			return nil, "", err
		}
		if s.comments != nil {
			if c.Held, err = p.Store.NoteComments(ctx, p.l, c, *s.comments, p.Now()); err != nil {
				return nil, "", err
			}
		}
		if c.Held {
			return members, "a change in it is on hold", nil
		}
		if s.end != "" || s.wait != "" {
			return members, "a change in it is no longer ready", nil
		}
	}
	return members, "", nil
}

// unapproved is why members may not go on for want of an approval, "" when each
// has both, or its owner's word instead, and their yes where risk.go wants it.
func (p *pass) unapproved(ctx context.Context, members []Change) (string, error) {
	var ids []int64
	for _, c := range members {
		ids = append(ids, c.ID)
	}
	rs, err := p.Store.Reviews(ctx, ids)
	if err != nil {
		return "", err
	}
	for _, c := range members {
		if !c.OwnerAllowed && judge(p.Cfg.Pair(), c, rs) != reviewsApproved {
			return "a change in it lacks the approval of a reviewer that is needed now", nil
		}
		if len(c.GateFiles) == 0 {
			continue
		}
		q, err := p.Store.Standing(ctx, c, p.Cfg.Pair())
		if err != nil {
			return "", err
		}
		if why, _ := asksOwner(p.Cfg.Pair(), c, rs, q); why != "" {
			return "a change in it needs its owner's yes", nil
		}
	}
	return "", nil
}

// sight is what GitHub says of one change now.
type sight struct {
	end    ChangeState // it ended: Moved or Gone
	wait   string      // it cannot go on yet, in plain words
	branch string
	// conflict: GitHub says it does not merge into main, and so runs no tests
	// for it: waiting for them would never end.
	conflict bool
	comments *Comments // what GitHub shows of its comments, nil for not read
}

// look judges what GitHub shows of a change's pull request. An error is
// "unknown": the caller waits.
func (p *pass) look(c Change, l officership.Look) (sight, error) {
	pr := l.PR
	if l.Err != nil {
		return sight{}, l.Err
	}
	if pr.Number != c.PR {
		return sight{}, fmt.Errorf("GitHub gave no answer about #%d", c.PR)
	}
	switch {
	case pr.HeadSHA != c.HeadSHA && !pr.Merged:
		return sight{end: Moved}, nil
	case pr.Merged || pr.State != "open" || pr.BaseRef != p.Cfg.Base || !connectors.SameRepo(pr.HeadRepo, p.Cfg.Repo):
		return sight{end: Gone}, nil
	case pr.Draft:
		return sight{wait: "It is still a draft.", branch: pr.HeadRef}, nil
	}
	cs := commentsOf(l.Comments, l.Trail)
	return sight{branch: pr.HeadRef, conflict: pr.Mergeable != nil && !*pr.Mergeable, comments: &cs}, nil
}

// heldWords is what a held change waits for. (Which holds, and whose, is
// Record.Why's to say.)
const heldWords = "It waits until you let it go on."

// unreadWords is what a change waits for that could not be read: for nothing
// new, so the time it has waited goes on (saveChange).
const unreadWords = "GitHub could not be read. It will be tried again."

// refresh reads every waiting change and answers the ones ready for a batch,
// oldest first.
func (p *pass) refresh(ctx context.Context) ([]Change, error) {
	was := p.GH.Allowances()
	if !p.pace.may(p.Now(), was) {
		return nil, nil
	}
	defer func() {
		if d := p.pace.spent(p.Now(), was, p.GH.Allowances()); d > 0 {
			p.logf("looking at the waiting changes again in %s: GitHub's limit is to last until it is renewed", d.Round(time.Second))
		}
	}()
	all, err := p.Store.Changes(ctx)
	if err != nil {
		return nil, err
	}
	var ns []int
	if p.heldSeen == nil {
		p.heldSeen = map[int64]time.Time{}
	}
	later := map[int64]bool{}
	for _, c := range all {
		// One that waits for its owner changes seldom and lands never.
		if c.Held && c.WaitingOn == heldWords && p.Now().Sub(p.heldSeen[c.ID]) < heldEvery {
			later[c.ID] = true
		} else if c.State != InBatch {
			ns = append(ns, c.PR)
		}
	}
	looks := map[int]officership.Look{}
	if len(ns) > 0 {
		looks = p.GH.Looks(ctx, ns)
	}
	var ready []Change
	for _, c := range all {
		if c.State == InBatch || later[c.ID] {
			continue // progress reads those, and the others' turn comes
		}
		if c.Held {
			p.heldSeen[c.ID] = p.Now()
		} else {
			delete(p.heldSeen, c.ID)
		}
		was := c
		ok, err := p.consider(ctx, &c, looks[c.PR])
		if err != nil {
			// 🔴 One change that cannot be read waits; the rest go on.
			p.logf("change %d (#%d): %v", c.ID, c.PR, err)
			c = was
			if c.State == Waiting {
				c.WaitingOn = unreadWords
			}
			ok = false
		}
		if changed(was, c) {
			saved, err := p.Store.SaveChange(ctx, p.l, was.State, c, p.Now())
			if errors.Is(err, ErrFenced) {
				return nil, err
			}
			if err != nil {
				p.logf("change %d (#%d): %v", c.ID, c.PR, err)
			}
			ok = ok && saved
		}
		if ok {
			ready = append(ready, c)
		}
	}
	return ready, nil
}

func changed(a, b Change) bool {
	return a.State != b.State || a.WaitingOn != b.WaitingOn || a.Kind != b.Kind || a.Reason != b.Reason || a.Blocked != b.Blocked
}

// consider moves one waiting change on, and answers whether it is ready.
func (p *pass) consider(ctx context.Context, c *Change, l officership.Look) (bool, error) {
	s, err := p.look(*c, l)
	if err != nil {
		return false, err
	}
	now := p.Now()
	if s.end != "" {
		c.State, c.EndedAt, c.WaitingOn = s.end, now, ""
		return false, nil
	}
	if s.comments != nil {
		if c.Held, err = p.Store.NoteComments(ctx, p.l, *c, *s.comments, now); err != nil {
			return false, err
		}
	}
	if c.State != Waiting {
		return false, nil // the owner's turn
	}
	if c.Held {
		c.WaitingOn = heldWords // nothing is spent on it meanwhile
		return false, nil
	}
	if s.wait != "" {
		c.WaitingOn = s.wait
		return false, nil
	}
	if s.conflict {
		conflicts(c, now)
		return false, nil
	}
	g, err := p.gate(ctx, c.HeadSHA, "pull_request", s.branch)
	if err != nil {
		return false, err
	}
	tests := "" // what it waits for of its own tests, "" when they are green
	switch g.state {
	case gateRed:
		c.State, c.Kind, c.EndedAt, c.WaitingOn = Rejected, KindChecks, now, ""
		c.Reason, c.CheckName, c.CheckURL = "Its own tests failed.", g.failed[0].Name, g.failed[0].URL
		return false, nil
	case gateUnclear:
		tests = "Its own tests have not given a full answer. Running them again may help."
	case gatePending:
		tests = "Its own tests have not finished yet."
	}
	if !c.OwnerAllowed {
		// 🔴 ASKED BESIDE ITS OWN TESTS, NOT INSTEAD OF THEM: whatever the
		// reviewers say, it is not ready before those are green (below). Nobody
		// is asked before the tests have begun (GitHub begins none for a change
		// that conflicts), or when they ended without an answer.
		if g.state == gateGreen || (g.state == gatePending && g.run.ID != 0) {
			if err := p.Store.EnsureReviews(ctx, p.l, *c, p.Cfg.Pair(), now); err != nil {
				return false, err
			}
		}
	}
	rs, err := p.Store.Reviews(ctx, []int64{c.ID})
	if err != nil {
		return false, err
	}
	rs = p.Cfg.Counted(rs)
	if !c.OwnerAllowed {
		switch judge(p.Cfg.Pair(), *c, rs) {
		case reviewsBlocked:
			c.Blocked, c.WaitingOn, c.Kind = true, "", KindReview
			if c.Round >= MaxRounds {
				c.State, c.Reason = NeedsOwner, fmt.Sprintf("Reviewers found a problem in it %d times. Each time before, it was sent back to be fixed.", c.Round)
				return false, nil
			}
			c.State, c.EndedAt, c.Reason = Rejected, now, "A reviewer found a problem."
			return false, nil
		case reviewsPending:
			c.WaitingOn = tests
			if len(rs) > 0 {
				c.WaitingOn = strings.TrimSpace(tests + " " + waitingWords(rs))
			}
			return false, p.silentReviewer(ctx, rs, now)
		}
	}
	if g.state != gateGreen {
		c.WaitingOn = tests
		return false, nil
	}
	if ok, err := p.gateSays(ctx, c, rs); !ok || err != nil {
		return false, err
	}
	c.WaitingOn = "It is ready, and waits for its turn."
	return true, nil
}

// conflicts sends c back because it does not merge into main.
func conflicts(c *Change, now time.Time) {
	c.State, c.Kind, c.EndedAt, c.WaitingOn, c.Group = Rejected, KindConflict, now, "", ""
	c.Reason = "It conflicts with the main version. Merge that into it, and ask again."
}

// waitingWords is why a change's reviews are not finished: a refused sign-in
// first, since that one waits for its owner.
func waitingWords(rs []Review) string {
	why := ""
	for _, r := range rs {
		if w := r.NoAnswer(); w != "" && (why == "" || r.Trouble == landverdict.SignIn) {
			why = w
		}
	}
	if why != "" {
		return "A reviewer could not answer: " + why
	}
	return "Two reviewers are reading it."
}

// silentReviewer tells the owner, once a day per reviewer, that changes wait
// for one. Of a refused sign-in they were told already (signInRefused).
func (p *pass) silentReviewer(ctx context.Context, rs []Review, now time.Time) error {
	for _, r := range rs {
		if r.Decided() || now.Sub(r.QueuedAt) < reviewSilence || r.Trouble == landverdict.SignIn {
			continue
		}
		why := "It has not answered yet."
		switch {
		case r.Trouble == landverdict.Allowance:
			why = "Its subscription's allowance is used up for now."
		case r.Attempts > 0:
			why = "Its runs end without an answer. The change's details on the Lander's page say how."
		}
		if err := p.Store.AddEvent(ctx, p.l, Event{Kind: EventReview, Key: EventReview + ":" + r.Vendor + ":" + now.UTC().Format("2006-01-02"),
			Tell: true, At: now, Count: 1, Detail: r.Error,
			Text: "A change has waited more than " + fmt.Sprint(int(reviewSilence.Hours())) + " hours for the " + landverdict.Name(r.Vendor) + " reviewer. " +
				"Nothing lands without it. " + why}); err != nil {
			return err
		}
	}
	return nil
}

// form picks the next batch and builds it. 🔴 A CHANGE THAT CANNOT BE BUILT IN
// COSTS THE OTHERS NOTHING: it is charged with that and left out, and the rest
// are built at once.
func (p *pass) form(ctx context.Context, ready []Change) error {
	var errs []error
	for {
		pick, group := Pick(ready)
		if len(pick) == 0 {
			return errors.Join(errs...)
		}
		b, err := p.Store.NewBatch(ctx, p.l, Batch{State: BatchBuilding, Mode: p.mode, BaseSHA: p.main, Group: group, CreatedAt: p.Now()})
		if err != nil {
			return errors.Join(append(errs, err)...)
		}
		err = p.build(ctx, b, pick)
		if err == nil {
			p.unbuilt = 0
			return errors.Join(errs...)
		}
		errs = append(errs, fmt.Errorf("build batch %d: %w", b.ID, err))
		var u *unmerged
		if !errors.As(err, &u) {
			// The next pass finds it building and drops it.
			return errors.Join(append(errs, p.notBuilt(ctx, pick, b.ID, err))...)
		}
		if err := errors.Join(p.drop(ctx, b, "a change could not be built in", nil), p.charge(ctx, u)); err != nil {
			return errors.Join(append(errs, err)...)
		}
		ready = slices.DeleteFunc(ready, func(c Change) bool { return c.ID == u.c.ID })
	}
}

// unmerged is one change that could not be built into a batch, for a reason
// that is not a conflict (a permission the App lacks, say).
type unmerged struct {
	c   Change
	err error
	// wrong: GitHub's merge is not what was asked for, or cannot be checked.
	// Trying again gives the same.
	wrong string
}

func (u *unmerged) Error() string { return fmt.Sprintf("merge #%d: %v", u.c.PR, u.err) }
func (u *unmerged) Unwrap() error { return u.err }

// charge has one change answer for a batch it could not be built into: its
// owner is asked at once when trying again is no use, else the third time.
func (p *pass) charge(ctx context.Context, u *unmerged) error {
	c := u.c
	reason := u.wrong
	if reason == "" {
		if c.Unclear++; c.Unclear >= MaxUnclear {
			reason = fmt.Sprintf("GitHub refused %d times to put it together with the main version. The Lander may lack a permission.", c.Unclear)
		}
	} else if s, err := p.look(c, p.GH.Looks(ctx, []int{c.PR})[c.PR]); err != nil || s.end != "" {
		reason = "" // it is another commit by now: the next look says so
	}
	if reason != "" {
		c.State, c.Kind, c.Reason, c.WaitingOn, c.Group = NeedsOwner, KindUnclear, reason, "", ""
	}
	_, err := p.Store.SaveChange(ctx, p.l, Waiting, c, p.Now())
	return err
}

// maxUnbuilt is how many batches in a row may fail to be built before the
// owner is told.
const maxUnbuilt = 5

// notBuilt is about a failure of no one change in sight: the changes are tried
// each alone from here, so one that is behind it is found, and the owner is
// told when it goes on.
func (p *pass) notBuilt(ctx context.Context, pick []Change, batch int64, err error) error {
	var errs []error
	if len(pick) > 1 {
		for i, c := range pick {
			c.Group = fmt.Sprintf("%d.%d", batch, i+1)
			_, serr := p.Store.SaveChange(ctx, p.l, Waiting, c, p.Now())
			errs = append(errs, serr)
		}
	}
	if p.unbuilt++; p.unbuilt >= maxUnbuilt {
		now := p.Now()
		errs = append(errs, p.Store.AddEvent(ctx, p.l, Event{Kind: EventRefused, Key: EventRefused + ":build:" + now.UTC().Format("2006-01-02"), Tell: true, At: now, Count: 1,
			Detail: clean(err.Error(), 300), Text: "The Lander has changes that are ready, and could not put them together for testing. Nothing was landed, and it keeps trying. It may lack a permission, or someone changed its work on GitHub."}))
	}
	return errors.Join(errs...)
}

// Pick is the next batch among the ready changes, oldest first: the halves of
// a red batch before anything new, a core change alone, else up to MaxBatch
// others.
func Pick(ready []Change) (batch []Change, group string) {
	for _, c := range ready {
		if c.Group != "" {
			group = c.Group
			break
		}
	}
	if group != "" {
		for _, c := range ready {
			if c.Group == group {
				batch = append(batch, c)
			}
		}
		return batch, group
	}
	for _, c := range ready {
		if c.Core {
			if len(batch) == 0 {
				return []Change{c}, ""
			}
			continue // its turn comes when it is the oldest
		}
		if batch = append(batch, c); len(batch) == MaxBatch {
			break
		}
	}
	return batch, ""
}

// build makes b's tree: one merge commit per change on top of main, read back
// one by one, then the branch CI runs on, in one push.
func (p *pass) build(ctx context.Context, b Batch, pick []Change) error {
	if err := p.GH.CreateRef(ctx, "refs/heads/"+b.BuildBranch(), b.BaseSHA); err != nil {
		return err
	}
	tip := b.BaseSHA
	var in []Change
	var files map[string]string // tip's, once read
	for _, c := range pick {
		// "<title> (#N)" is what the squash merges before it read like, and
		// what the release notes look for.
		msg := fmt.Sprintf("%s (#%d)\n\nLanded by the Lander: tested on top of %s.", clean(strings.ReplaceAll(c.Title, "\n", " "), 200), c.PR, short(b.BaseSHA))
		sha, err := p.GH.MergeInto(ctx, b.BuildBranch(), c.HeadSHA, msg)
		if errors.Is(err, officership.ErrMergeConflict) {
			if len(in) > 0 {
				continue // it conflicts with a change before it: its turn is next
			}
			conflicts(&c, p.Now())
			if _, err := p.Store.SaveChange(ctx, p.l, Waiting, c, p.Now()); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return &unmerged{c: c, err: err}
		}
		d, err := p.GH.CommitDetail(ctx, sha)
		if err != nil {
			return &unmerged{c: c, err: err}
		}
		if !slices.Equal(d.Parents, []string{tip, c.HeadSHA}) {
			return &unmerged{c, fmt.Errorf("GitHub's merge of #%d is not of the two commits asked for", c.PR),
				"When it was put together with the main version, the result was not what the Lander asked for. Someone may have changed its work on GitHub."}
		}
		if files, err = p.onlyItsFiles(ctx, c, tip, sha, files); err != nil {
			u := &unmerged{c: c, err: err}
			if w := (*wrongTree)(nil); errors.As(err, &w) {
				u.wrong = "Putting it together with the main version changed files it does not touch, or more than the Lander can check. Merge the main version into it, and ask again."
			}
			return u
		}
		tip, c.MergeSHA, c.Pos = sha, sha, len(in)+1
		in = append(in, c)
	}
	if len(in) == 0 {
		return p.drop(ctx, b, "no change could be merged", nil)
	}
	if err := p.GH.CreateRef(ctx, "refs/heads/"+b.BatchBranch(), tip); err != nil {
		if len(in) == 1 { // GitHub may refuse the branch for what is in it
			return &unmerged{c: in[0], err: err}
		}
		return err
	}
	b.State, b.HeadSHA, b.Size, b.TestingAt, b.Recount = BatchTesting, tip, len(in), p.Now(), p.Cfg.other()
	ok, err := p.Store.BeginTesting(ctx, p.l, b, in)
	if err != nil {
		return err
	}
	if !ok {
		return p.drop(ctx, b, "a change left it while it was built", nil)
	}
	p.logf("batch %d: testing %d change(s) on %s", b.ID, len(in), short(b.BaseSHA))
	return nil
}

// wrongTree is a merge that changes what its pull request does not.
type wrongTree struct{ why string }

func (w *wrongTree) Error() string { return w.why }

// onlyItsFiles refuses a merge that changes a file its pull request does not:
// right parents do not say what is in the tree. (What is IN those files is what
// CI tests, and main gets that very tree.) before is tip's files when known;
// it answers the merge's.
//
// A file that main, or a change before it in the batch, moved since the pull
// request was made is followed: git puts the pull request's edit where the file
// is now. That is taken only when the file the pull request edits is gone, and
// the merge makes exactly its edit there.
func (p *pass) onlyItsFiles(ctx context.Context, c Change, tip, merge string, before map[string]string) (map[string]string, error) {
	files, err := p.GH.PRFiles(ctx, c.PR)
	if err != nil {
		return nil, err
	}
	if before == nil {
		if before, err = p.GH.Tree(ctx, tip); err != nil {
			return nil, err
		}
	}
	after, err := p.GH.Tree(ctx, merge)
	if err != nil {
		return nil, err
	}
	its := map[string]bool{}
	for _, f := range files {
		its[f.Path], its[f.Previous] = true, true
	}
	var other []string
	for f, now := range after {
		if before[f] != now && !its[f] {
			other = append(other, f)
		}
	}
	for f := range before {
		if _, there := after[f]; !there && !its[f] {
			other = append(other, f)
		}
	}
	if len(other) == 0 {
		return after, nil
	}
	slices.Sort(other)
	cmp, err := p.GH.Compare(ctx, tip, merge)
	if err != nil {
		return nil, errors.Join(&wrongTree{fmt.Sprintf("the merge changes %s, and what it does there cannot be read", clean(other[0], 200))}, err)
	}
	files = slices.Clone(files) // each is taken out once followed
	did := map[string]string{}
	for _, f := range cmp.Files {
		if f.Status == "modified" {
			did[f.Path] = edits(f.Patch)
		}
	}
	for _, o := range other {
		i := slices.IndexFunc(files, func(f officership.File) bool {
			_, was := before[f.Path]
			_, is := after[f.Path]
			return f.Status == "modified" && !was && !is && did[o] != "" && edits(f.Patch) == did[o]
		})
		if i < 0 {
			return nil, &wrongTree{fmt.Sprintf("the merge changes %s, which the pull request does not", clean(o, 200))}
		}
		files = slices.Delete(files, i, i+1) // one edit, one place
	}
	return after, nil
}

// edits is the lines a patch adds and removes, without where.
func edits(patch string) string {
	var b strings.Builder
	for l := range strings.SplitSeq(patch, "\n") {
		if strings.HasPrefix(l, "+") || strings.HasPrefix(l, "-") {
			b.WriteString(l + "\n")
		}
	}
	return b.String()
}

// clean deletes ended batches' branches and stops their runs. Best effort,
// again every pass until GitHub says they are gone.
func (p *pass) clean(ctx context.Context) error {
	bs, err := p.Store.Uncleaned(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, b := range bs {
		if b.State == BatchDropped && b.HeadSHA != "" {
			// Its result is not wanted any more.
			runs, err := p.GH.WorkflowRuns(ctx, p.Cfg.Workflow, b.HeadSHA, "push")
			if err == nil {
				for _, r := range runs {
					if r.Branch == b.BatchBranch() && r.Status != "completed" {
						err = errors.Join(err, p.GH.CancelRun(ctx, r.ID))
					}
				}
			}
			if err != nil {
				p.logf("batch %d: stop its run: %v", b.ID, err)
			}
		}
		gone := true
		for _, br := range []string{b.BuildBranch(), b.BatchBranch()} {
			if derr := p.GH.DeleteBranch(ctx, br); derr != nil {
				if _, err := p.GH.BranchSHA(ctx, br); !errors.Is(err, officership.ErrRefMissing) {
					gone = false
					p.logf("batch %d: delete %s: %v", b.ID, br, derr)
				}
			}
		}
		if gone {
			b.Cleaned = true
			errs = append(errs, p.Store.SaveBatch(ctx, p.l, b))
		}
	}
	return errors.Join(errs...)
}

// tell passes on what is owed: outcomes to whoever asked, events to the owner.
func (p *pass) tell(ctx context.Context) error {
	if p.Tell == nil {
		return nil
	}
	var errs []error
	cs, err := p.Store.Untold(ctx)
	errs = append(errs, err)
	for _, c := range cs {
		out := c.Outcome()
		if out == "" || out == c.Told {
			continue
		}
		if c.State == NeedsOwner {
			if err := p.Store.AddEvent(ctx, p.l, Event{Kind: EventOwner, Key: fmt.Sprintf("%s:%d:%d", EventOwner, c.ID, p.Now().Unix()), Tell: true,
				At: p.Now(), Count: 1, Text: "“" + clean(c.Title, 120) + "” needs you before it can land. " + c.Reason}); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if err := p.Tell.TellAsker(ctx, c); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, p.Store.SetTold(ctx, p.l, c.ID, out))
	}
	evs, err := p.Store.UntoldEvents(ctx)
	errs = append(errs, err)
	for _, ev := range evs {
		if err := p.Tell.TellOwner(ctx, ev); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, p.Store.SetEventTold(ctx, p.l, ev.ID, p.Now()))
	}
	// Read last, so a question filed just now about a change decided meanwhile
	// goes too. 🔴 A FAILED READ TAKES NOTHING BACK.
	live, err := p.Store.Changes(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	var needs []int64
	for _, c := range live {
		if c.State == NeedsOwner {
			needs = append(needs, c.ID)
		}
	}
	return errors.Join(append(errs, p.Tell.SettleOwner(ctx, needs))...)
}

// publish rewrites the scoreboard once per finished week, and when the owner
// asks (then for the week so far).
func (p *pass) publish(ctx context.Context) error {
	if p.Publish == nil || p.st.WatchedAt.IsZero() {
		return nil
	}
	now := p.Now()
	this := WeekStart(now)
	from, to := this.AddDate(0, 0, -7), this
	switch {
	case p.st.PublishNow:
		from, to = this, now
	case !p.st.WeekDone.Before(from) || !p.st.WatchedAt.Before(to):
		// Published already, or there was no Lander in that week.
		return nil
	}
	page, err := p.Publish(ctx, p.st, from, to)
	if err != nil {
		return fmt.Errorf("publish the scoreboard: %w", err)
	}
	done := p.st.WeekDone
	if to.Equal(this) {
		done = from
	}
	return p.Store.SetPublished(ctx, p.l, page, done)
}

// WeekStart is the Monday 00:00 UTC of t's week.
func WeekStart(t time.Time) time.Time {
	t = t.UTC()
	d := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return d.AddDate(0, 0, -(int(d.Weekday())+6)%7)
}

func short(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	return sha
}
