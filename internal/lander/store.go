package lander

import (
	"context"
	"errors"
	"time"
)

var (
	// ErrFenced: another server leads now, so this write was not made.
	ErrFenced = errors.New("lander: another server is the leader")
	// ErrNotFound: no such change or review.
	ErrNotFound = errors.New("lander: not found")
	// ErrTooLate: the change is being landed at this moment.
	ErrTooLate = errors.New("lander: too late, it is being landed now")
	// ErrStale: a verdict for a review this run no longer holds.
	ErrStale = errors.New("lander: this review is no longer yours")
	// ErrDecision: the decision does not fit what the change needs.
	ErrDecision = errors.New("lander: that is not a choice for this change")
	// ErrQuestion: the yes was to another question than the one there is.
	ErrQuestion = errors.New("lander: the question has changed")
)

// Lead is a held lease: every engine write carries it and is refused
// (ErrFenced) once another server took over.
type Lead struct {
	Holder string
	Epoch  int64
	Until  time.Time
}

// Store is the Lander's tables as the engine uses them. Every call acts as
// the owner in ctx.
//
// 🔴 EVERY WRITE THAT TAKES A Lead CHECKS IT under the state row's lock, in the
// same transaction.
type Store interface {
	// Lead takes or renews the lease until now+ttl; ok is false while another
	// holder's is still running.
	Lead(ctx context.Context, holder string, now time.Time, ttl time.Duration) (State, Lead, bool, error)
	// Changes is every live change, oldest first.
	Changes(ctx context.Context) ([]Change, error)
	// Untold is every change whose asker has not been told its outcome.
	Untold(ctx context.Context) ([]Change, error)
	// SaveChange writes c's engine-owned fields if it is still in state from;
	// false when it is not (its owner or asker acted first).
	SaveChange(ctx context.Context, l Lead, from ChangeState, c Change, now time.Time) (bool, error)
	SetTold(ctx context.Context, l Lead, id int64, outcome string) error
	// SetWaitTold records what change id's asker was told of its waiting.
	SetWaitTold(ctx context.Context, l Lead, id int64, what string) error
	// SetUnread records what cannot be read on GitHub.
	SetUnread(ctx context.Context, l Lead, unread map[string]Spell) error

	// ActiveBatch is the one batch not ended, nil for none.
	ActiveBatch(ctx context.Context) (*Batch, error)
	// BatchByHead is the batch whose tested commit is sha and which was sent to
	// main (MoveSentAt), nil for none.
	BatchByHead(ctx context.Context, sha string) (*Batch, error)
	NewBatch(ctx context.Context, l Lead, b Batch) (Batch, error)
	SaveBatch(ctx context.Context, l Lead, b Batch) error
	// NoteComments writes down c's comments on GitHub and answers whether c is
	// blocked (records.go).
	NoteComments(ctx context.Context, l Lead, c Change, cs Comments, now time.Time) (blocked bool, err error)
	// BeginTesting moves b from building to testing and gives it members (in
	// order, each with its merge commit); false, and nothing changes, unless
	// every one is still waiting and not held.
	BeginTesting(ctx context.Context, l Lead, b Batch, members []Change) (bool, error)
	// Members is b's changes still in it, in order.
	Members(ctx context.Context, b Batch) ([]Change, error)
	// BeginLanding moves b from testing to landing; false, and nothing
	// changes, unless the mode is on, all b.Size members are still in it and
	// none is held. It sets MoveSentAt.
	BeginLanding(ctx context.Context, l Lead, b Batch, configured Mode) (bool, error)
	// EndBatch ends b, and in the same transaction writes its members as given
	// (each only if it is still in the batch) and, for a landed one, main.
	EndBatch(ctx context.Context, l Lead, b Batch, members []Change, main string) error
	// Uncleaned is ended batches whose branches may still exist.
	Uncleaned(ctx context.Context) ([]Batch, error)

	// Reviews is the reviews of these changes, of whichever reviewers;
	// EnsureReviews first makes the missing ones of reviewers.
	Reviews(ctx context.Context, changes []int64) ([]Review, error)
	EnsureReviews(ctx context.Context, l Lead, c Change, reviewers []string, now time.Time) error

	// Standing is what was said of the work of c and its owner has not answered
	// (risk.go), reviewers being those to wait for.
	Standing(ctx context.Context, c Change, reviewers []string) (Question, error)

	SetMain(ctx context.Context, l Lead, sha string, now time.Time) error
	// SetRule records how the rule was found.
	SetRule(ctx context.Context, l Lead, r RuleSeen) error
	// AddEvent records e unless its key is already there.
	AddEvent(ctx context.Context, l Lead, e Event) error
	UntoldEvents(ctx context.Context) ([]Event, error)
	SetEventTold(ctx context.Context, l Lead, id int64, now time.Time) error
	// NoteMode records the mode the engine runs in when it changed.
	NoteMode(ctx context.Context, l Lead, m Mode, now time.Time) error
	SetPublished(ctx context.Context, l Lead, page int64, week time.Time) error
}

// RuleSeen is one reading of the ruleset.
type RuleSeen struct {
	Fingerprint string
	Why         string    // what is wrong with it, "" for nothing
	Hidden      bool      // GitHub did not show who may pass it
	Since       time.Time // when Why last changed
	ReadAt      time.Time // zero: it could not be read
}
