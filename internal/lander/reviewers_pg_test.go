package lander_test

import (
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/lander"
	"github.com/ZacxDev/muster/internal/landverdict"
)

// WHO THE TWO REVIEWERS ARE IS A SETTING (Config.Reviewers), and it may change
// while changes wait, are being tested, or after the server went back to a
// version that has no such setting.

var twoClaudes = []string{lander.VendorClaude, lander.VendorClaudeB}

// restart is the server started again with other reviewers; nil is the
// default, which is also all that an older version knows.
func (w *world) restart(reviewers []string) {
	w.eng.Cfg.Reviewers = reviewers
}

// land runs passes until everything that may land has.
func (w *world) land() {
	w.t.Helper()
	for range 4 {
		w.tick()
		w.gh.finishCI()
	}
}

// TestTwoClaudesAreTheReviewers when the setting says so: each is asked, both
// must approve, and Codex is neither asked nor heard.
func TestTwoClaudesAreTheReviewers(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.restart(twoClaudes)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	if n := w.review(lander.VendorCodex, approve(), ""); n != 0 {
		t.Fatalf("Codex was asked %d times", n)
	}
	if n := w.review(lander.VendorClaude, approve(), ""); n != 1 {
		t.Fatalf("Claude was asked %d times", n)
	}
	w.land()
	w.want(1, lander.Waiting) // one is not two
	if n := w.review(lander.VendorClaudeB, approve(), ""); n != 1 {
		t.Fatalf("the second Claude was asked %d times", n)
	}
	w.land()
	w.want(1, lander.Landed)
}

// TestAVerdictOfAReviewerNoLongerAskedDoesNotCount: the setting changes while a
// change waits with one approval or with both.
func TestAVerdictOfAReviewerNoLongerAskedDoesNotCount(t *testing.T) {
	for name, claudeFirst := range map[string]bool{"both had approved": true, "only the one who goes had": false} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t, lander.ModeOn)
			w.gh.open(1)
			w.ask(1)
			w.tick()
			if claudeFirst {
				w.review(lander.VendorClaude, approve(), "")
			}
			w.review(lander.VendorCodex, approve(), "")
			w.restart(twoClaudes)
			w.land()
			if c := w.want(1, lander.Waiting); c.WaitingOn != "Two reviewers are reading it." {
				t.Fatalf("waiting on %q", c.WaitingOn)
			}
			w.review(lander.VendorClaude, approve(), "")
			w.land()
			w.want(1, lander.Waiting)
			if w.gh.moves != 0 {
				t.Fatal("it landed on the word of a reviewer that is not asked any more")
			}
			if n := w.review(lander.VendorClaudeB, approve(), ""); n != 1 {
				t.Fatalf("the new reviewer was asked %d times", n)
			}
			w.land()
			w.want(1, lander.Landed)
		})
	}
}

// TestABlockOfAReviewerNoLongerAskedDoesNotCount either.
func TestABlockOfAReviewerNoLongerAskedDoesNotCount(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorCodex, block(), "")
	w.restart(twoClaudes)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.review(lander.VendorClaudeB, approve(), "")
	w.land()
	w.want(1, lander.Landed)
}

// TestAChangeBeingTestedIsJudgedByTheSettingAsItIsNow: its tests may be green
// already; without the approval of a reviewer that is needed now it goes back to
// wait for it.
func TestAChangeBeingTestedIsJudgedByTheSettingAsItIsNow(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.ready(1)
	w.tick()
	w.want(1, lander.InBatch)
	w.gh.finishCI()
	w.restart(twoClaudes)
	w.land()
	w.want(1, lander.Waiting)
	if w.gh.moves != 0 {
		t.Fatal("it landed without the second Claude's approval")
	}
	if n := w.review(lander.VendorClaudeB, approve(), ""); n != 1 {
		t.Fatalf("the new reviewer was asked %d times", n)
	}
	w.land()
	w.want(1, lander.Landed)
}

// TestTheOwnersWordOutlivesTheSetting: what they let past the reviewers needs
// nobody's approval, whoever the reviewers are.
func TestTheOwnersWordOutlivesTheSetting(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	for range lander.MaxRounds {
		w.ask(1)
		w.tick()
		w.review(lander.VendorClaude, block(), "")
		w.review(lander.VendorCodex, approve(), "")
		w.tick()
		if w.change(1).State == lander.Rejected {
			w.gh.push(1)
		}
	}
	if err := w.pg.Decide(w.ctx, w.want(1, lander.NeedsOwner).ID, lander.DecisionAllow, "", w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	w.want(1, lander.InBatch)
	w.restart(twoClaudes)
	w.gh.finishCI()
	w.land()
	w.want(1, lander.Landed)
}

// TestGoingBackToAVersionWithoutTheSetting: it asks Claude and Codex. A change
// that two Claudes approved waits for Codex there: their second approval is
// under a name of its own, never under Codex's.
func TestGoingBackToAVersionWithoutTheSetting(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.restart(twoClaudes)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.review(lander.VendorClaudeB, approve(), "")
	var names []string
	if err := w.pool.QueryRow(w.ctx, `SELECT array_agg(vendor ORDER BY vendor) FROM lander_reviews WHERE state = 'approve'`).Scan(&names); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"claude", "claude-b"}) {
		t.Fatalf("the approvals are recorded as %v", names)
	}
	w.restart(nil)
	w.land()
	w.want(1, lander.Waiting)
	if w.gh.moves != 0 {
		t.Fatal("it landed without Codex")
	}
	if n := w.review(lander.VendorCodex, approve(), ""); n != 1 {
		t.Fatalf("Codex was asked %d times", n)
	}
	w.land()
	w.want(1, lander.Landed)
}

// TestAnOlderServerCannotLandWhatTwoClaudesApproved: one that finds it being
// tested counts no approval again. It begins a landing with the very statement
// here, and the table refuses that; for what Claude and Codex approved it does
// not. This server lands both.
func TestAnOlderServerCannotLandWhatTwoClaudesApproved(t *testing.T) {
	const older = `UPDATE lander_batches SET state = 'landing', move_sent_at = coalesce(move_sent_at, clock_timestamp())
			WHERE id = $1 AND state = 'testing' AND mode = 'on'`
	for name, pair := range map[string][]string{"two Claudes": twoClaudes, "Claude and Codex": nil} {
		w := newWorld(t, lander.ModeOn)
		w.restart(pair)
		w.gh.open(1)
		w.ask(1)
		w.tick()
		for _, v := range w.eng.Cfg.Pair() {
			w.review(v, approve(), "")
		}
		w.tick()
		w.want(1, lander.InBatch)
		tx, err := w.pool.Begin(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		_, err = tx.Exec(w.ctx, older, w.active().ID)
		if refused := err != nil && strings.Contains(err.Error(), "lander_batches_recounted"); refused != (pair != nil) {
			t.Errorf("%s: an older server's landing: %v", name, err)
		}
		if err := tx.Rollback(w.ctx); err != nil {
			t.Fatal(err)
		}
		// GitHub refuses the move once: tried again, it lands here.
		w.gh.finishCI()
		w.gh.errMove = errors.New("422 refused")
		_ = w.eng.Tick(w.ctx)
		w.gh.errMove = nil
		w.land()
		w.want(1, lander.Landed)
	}
}

// TestFewerThanTwoReviewersApproveNothing, however a configuration that no
// server starts with came to be.
func TestFewerThanTwoReviewersApproveNothing(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.restart([]string{lander.VendorClaude})
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.land()
	w.want(1, lander.Waiting)
	if w.gh.moves != 0 {
		t.Fatal("it landed with one approval")
	}
}

// TestARunOfAReviewerNoLongerAskedIsNotHeard: it had its review when the
// setting changed. Not its verdict, and not that the change cannot be reviewed.
func TestARunOfAReviewerNoLongerAskedIsNotHeard(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorCodex, w.now)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	w.restart(twoClaudes)
	for _, a := range []lander.Answer{{Verdict: approve()}, {Cannot: &lander.Cannot{Kind: landverdict.TooLarge}}, {Why: "x", Trouble: landverdict.SignIn}} {
		if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, a, w.now); !errors.Is(err, lander.ErrStale) {
			t.Errorf("%+v was taken: %v", a, err)
		}
	}
	w.now = w.now.Add(lander.ReviewLease + time.Minute)
	if n := w.review(lander.VendorCodex, approve(), ""); n != 0 {
		t.Errorf("its review was handed out again %d times", n)
	}
	w.tick()
	w.want(1, lander.Waiting)
	if len(w.told.owner) != 0 {
		t.Errorf("the owner was told %+v", w.told.owner)
	}
}

// noAnswer has a reviewer end its run with no verdict, for one kind of reason.
func (w *world) noAnswer(vendor, trouble, why string) {
	w.t.Helper()
	c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), vendor, w.now)
	if err != nil || !ok {
		w.t.Fatalf("no review for %s: %v", vendor, err)
	}
	if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Why: why, Trouble: trouble}, w.now); err != nil {
		w.t.Fatal(err)
	}
}

// TestWhyAReviewerDidNotAnswerIsSaid: three kinds, in three sentences, and a
// kind this server does not know is the third.
func TestWhyAReviewerDidNotAnswerIsSaid(t *testing.T) {
	for trouble, want := range map[string]string{
		landverdict.SignIn:    "A reviewer could not answer: its sign-in was refused. Only the Lander's owner can sign it in again, on the computer that does the reviews.",
		landverdict.Allowance: "A reviewer could not answer: its subscription's allowance is used up for now. It will be asked again.",
		"":                    "A reviewer could not answer: its last run ended without an answer. It will be asked again.",
		"a_new_word":          "A reviewer could not answer: its last run ended without an answer. It will be asked again.",
	} {
		w := newWorld(t, lander.ModeOn)
		w.gh.open(1)
		w.ask(1)
		w.tick()
		w.noAnswer(lander.VendorClaude, trouble, "its words")
		w.tick()
		if c := w.want(1, lander.Waiting); c.WaitingOn != want {
			t.Errorf("%q: waiting on %q", trouble, c.WaitingOn)
		}
		// It answers after all: nothing of that is left.
		w.now = w.now.Add(time.Hour)
		w.review(lander.VendorClaude, approve(), "")
		w.tick()
		if c := w.want(1, lander.Waiting); c.WaitingOn != "Two reviewers are reading it." {
			t.Errorf("%q: after its verdict it waits on %q", trouble, c.WaitingOn)
		}
	}
}

// TestARefusedSignInIsToldOnce: not for each change, each try or each day, and
// again only when it had worked in between.
func TestARefusedSignInIsToldOnce(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.restart(twoClaudes)
	w.gh.open(1)
	w.gh.open(2)
	w.ask(1)
	w.ask(2)
	w.tick()
	for range 60 { // more than a day of tries
		w.noAnswer(lander.VendorClaudeB, landverdict.SignIn, "OAuth token revoked")
		w.tick()
		w.now = w.now.Add(25 * time.Minute)
	}
	review := func() (es []lander.Event) {
		for _, e := range w.told.owner {
			if e.Kind == lander.EventReview && strings.Contains(e.Text, "Claude B") {
				es = append(es, e)
			}
		}
		return es
	}
	if c := w.want(2, lander.Waiting); !strings.Contains(c.WaitingOn, "sign-in was refused") {
		t.Fatalf("the change that was not tried waits on %q", c.WaitingOn)
	}
	es := review()
	if len(es) != 1 || !strings.Contains(es[0].Text, "sign-in was refused") || es[0].Detail != landverdict.SignIn {
		t.Fatalf("the owner was told %d times: %+v", len(es), es)
	}
	w.noAnswer(lander.VendorClaudeB, landverdict.SignIn, "OAuth token revoked")
	w.now = w.now.Add(9 * time.Minute)
	w.noAnswer(lander.VendorClaudeB, landverdict.SignIn, "OAuth token revoked") // the other one
	w.now = w.now.Add(2 * time.Minute)
	if n := w.review(lander.VendorClaudeB, approve(), ""); n != 2 { // one is due, and then the other at once
		t.Fatalf("signed in again it was asked %d times", n)
	}
	w.gh.open(3)
	w.ask(3)
	w.tick()
	w.noAnswer(lander.VendorClaudeB, landverdict.SignIn, "OAuth token revoked")
	w.tick()
	if es := review(); len(es) != 2 {
		t.Fatalf("refused anew, the owner was told %d times in all", len(es))
	}
}

// TestAReviewGivenBackIsDueAtOnce, and counts as no try: the run was stopped,
// which says nothing about the reviewer.
func TestAReviewGivenBackIsDueAtOnce(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	c, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Why: "stopped", Stopped: true}, w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if c := w.want(1, lander.Waiting); c.WaitingOn != "Two reviewers are reading it." {
		t.Fatalf("waiting on %q", c.WaitingOn)
	}
	again, ok, err := w.pg.ClaimReview(w.ctx, w.eng.Cfg.Pair(), lander.VendorClaude, w.now)
	if err != nil || !ok || again.ID != c.ID {
		t.Fatalf("it is not due at once: %+v, %v, %v", again, ok, err)
	}
	if err := w.pg.FinishReview(w.ctx, w.eng.Cfg.Pair(), c.ID, c.Lease, lander.Answer{Verdict: approve()}, w.now); !errors.Is(err, lander.ErrStale) {
		t.Fatalf("the run that gave it back can still answer it: %v", err)
	}
}

// TestARefusalThatIsOverIsToldAnew: a run that ended in another way says that the
// sign-in was taken, so nothing is said of it any more, at the other changes
// either, and the next refusal is news.
func TestARefusalThatIsOverIsToldAnew(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	for n := range 2 {
		w.gh.open(n + 1)
		w.ask(n + 1)
	}
	w.tick()
	told := func() (n int) {
		for _, e := range w.told.owner {
			if e.Detail == landverdict.SignIn {
				n++
			}
		}
		return n
	}
	w.noAnswer(lander.VendorCodex, landverdict.SignIn, "revoked")
	w.tick()
	if c := w.want(2, lander.Waiting); !strings.Contains(c.WaitingOn, "sign-in was refused") || told() != 1 {
		t.Fatalf("waiting on %q, told %d times", c.WaitingOn, told())
	}
	w.noAnswer(lander.VendorCodex, landverdict.Allowance, "its limit") // of the second change
	w.tick()
	for n, want := range map[int]string{1: "A reviewer could not answer: its last run ended", 2: "A reviewer could not answer: its subscription's allowance"} {
		if c := w.want(n, lander.Waiting); !strings.HasPrefix(c.WaitingOn, want) {
			t.Errorf("#%d waits on %q", n, c.WaitingOn)
		}
	}
	w.noAnswer(lander.VendorCodex, landverdict.SignIn, "revoked") // the first one is due at once
	w.tick()
	if told() != 2 {
		t.Errorf("refused anew, the owner was told %d times in all", told())
	}
	// Taken out of the setting and put back a week later, still refused.
	w.now = w.now.Add(7 * 24 * time.Hour)
	w.noAnswer(lander.VendorCodex, landverdict.SignIn, "revoked")
	w.tick()
	if told() != 3 {
		t.Errorf("a week later the owner was told %d times in all", told())
	}
}

// TestABlockDoesNotWaitForARefusedSignIn that was met at another change: the
// author gets the one list there is.
func TestABlockDoesNotWaitForARefusedSignIn(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	for n := range 2 {
		w.gh.open(n + 1)
		w.ask(n + 1)
	}
	w.tick()
	w.noAnswer(lander.VendorCodex, landverdict.SignIn, "revoked") // at the first change
	w.review(lander.VendorClaude, block(), "")
	w.tick()
	w.want(2, lander.Rejected)
}

// TestALandingTriedAgainIsMarkedAgain: GitHub refused the move, and the next pass
// ended before the next try. An older server that finds it then may not land it.
func TestALandingTriedAgainIsMarkedAgain(t *testing.T) {
	w := newWorld(t, lander.ModeOn)
	w.restart(twoClaudes)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.review(lander.VendorClaudeB, approve(), "")
	w.tick()
	w.gh.finishCI()
	w.gh.errMove = errors.New("422 refused")
	_ = w.eng.Tick(w.ctx)
	if b := w.active(); b.State != lander.BatchLanding || b.Recount {
		t.Fatalf("after a refused move %+v", b)
	}
	w.gh.errMove, w.gh.errRuns = nil, errors.New("502")
	_ = w.eng.Tick(w.ctx)
	if b := w.active(); b.State != lander.BatchTesting || !b.Recount {
		t.Fatalf("waiting for its next try %+v", b)
	}
	w.gh.errRuns = nil
	w.land()
	w.want(1, lander.Landed)
}

// TestTheReverseRefusesWhileAChangeIsBeingTested: taking migration 0275 back
// takes the mark away that stops an older server. It is run here as its header
// says it.
func TestTheReverseRefusesWhileAChangeIsBeingTested(t *testing.T) {
	b, err := os.ReadFile("../db/migrations/0275_lander_reviewers.sql")
	if err != nil {
		t.Fatal(err)
	}
	head, _, _ := strings.Cut(string(b), "SET LOCAL lock_timeout")
	_, reverse, ok := strings.Cut(strings.ReplaceAll(head, "--   ", ""), "BEGIN;\n")
	reverse, _, ok2 := strings.Cut(reverse, "COMMIT;")
	if !ok || !ok2 || !strings.Contains(head, "PRESS STOP") {
		t.Fatalf("its header holds no reverse: %s", head)
	}
	w := newWorld(t, lander.ModeOn)
	w.restart(twoClaudes)
	w.gh.open(1)
	w.ask(1)
	w.tick()
	w.review(lander.VendorClaude, approve(), "")
	w.review(lander.VendorClaudeB, approve(), "")
	w.tick()
	w.want(1, lander.InBatch)
	// All of it in a transaction that is taken back. Other tests' rows are not
	// this one's business.
	run := func() error {
		tx, err := w.pool.Begin(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = tx.Rollback(w.ctx) }()
		// As the tables' owner, who takes a migration back.
		if _, err := tx.Exec(w.ctx, `SET LOCAL ROLE NONE; SET LOCAL muster.scope = 'all'`, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(w.ctx, `UPDATE lander_batches SET state = 'dropped', ended_at = now(), recount = false WHERE ended_at IS NULL AND owner_id <> nullif(current_setting('muster.uid', true), '')::bigint`); err != nil {
			t.Fatal(err)
		}
		_, err = tx.Conn().PgConn().Exec(w.ctx, reverse).ReadAll()
		return err
	}
	if err := run(); err == nil || !strings.Contains(err.Error(), "press Stop") {
		t.Fatalf("with a change being tested: %v", err)
	}
	if err := w.pg.SetMode(w.ctx, lander.ModeOff, lander.ModeOn, "by the test", w.now); err != nil {
		t.Fatal(err)
	}
	w.tick()
	if err := run(); err != nil {
		t.Fatalf("after a stop: %v", err)
	}
}
