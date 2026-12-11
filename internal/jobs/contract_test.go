package jobs

import (
	"context"
	"errors"
	"math/rand"
	"strings"
	"testing"
	"time"
)

// wantContract fails t unless err is a *ContractError with exactly this op,
// kind and name, that also matches ErrContract.
func wantContract(t *testing.T, label string, err error, op, kind, name string) {
	t.Helper()
	var ce *ContractError
	if !errors.As(err, &ce) {
		t.Errorf("%s: got %v, want the %s %s contract error", label, err, kind, name)
		return
	}
	if ce.Op != op || ce.Kind != kind || ce.Name != name {
		t.Errorf("%s: got %s %s on %q, want %s %s on %q", label, ce.Kind, ce.Name, ce.Op, kind, name, op)
	}
	if !errors.Is(err, ErrContract) {
		t.Errorf("%s: errors.Is(err, ErrContract) is false", label)
	}
}

// noDB runs a store call on a store with no pool and turns the panic a call
// that reached the pool would raise into an error, so a missing precondition
// fails the assertion that names it instead of killing the test binary.
func noDB(call func() error) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = errors.New("the call reached the database: no precondition refused it")
		}
	}()
	return call()
}

// validNewJob is a submission every CHECK accepts, with each field distinct
// from the bounds the contracts name.
func validNewJob() NewJob {
	return NewJob{
		AgentID: 7, Agent: "job-worker", Prompt: "review the change", Repo: "acme/widgets",
		SHA: strings.Repeat("a", 40), PR: 12, ResultPath: "out/review.md", TimeoutSeconds: 600,
		IdempotencyKey: "key-1", ConfigRef: strings.Repeat("b", 40), BaseSHA: strings.Repeat("c", 40),
		RequestedBy: "orchestrator",
	}
}

// TestStoreContractsRefuseBeforeTheDatabase: each by-id method's precondition,
// Create's and CreateChosen's, and FinishQueued's failed-only rule fire on a
// store with NO pool — so the refusal happens before a statement is built, and
// a violated contract can never reach Postgres (a nil pool would panic).
func TestStoreContractsRefuseBeforeTheDatabase(t *testing.T) {
	s := &PGStore{}
	ctx := context.Background()
	err := noDB(func() error { _, _, err := s.Start(ctx, 0, "acct", 3); return err })
	wantContract(t, "Start id 0", err, "start", Precondition, "id_positive")
	err = noDB(func() error { _, _, err := s.Start(ctx, 5, "acct", -1); return err })
	wantContract(t, "Start session -1", err, "start", Precondition, "session_id_not_negative")
	err = noDB(func() error { _, _, err := s.Start(ctx, 5, strings.Repeat("a", 129), 3); return err })
	wantContract(t, "Start account 129 bytes", err, "start", Precondition, "cc_account_cap")
	err = noDB(func() error { _, err := s.Requeue(ctx, -2, Failover{From: "a", To: "b"}); return err })
	wantContract(t, "Requeue id -2", err, "requeue", Precondition, "id_positive")
	err = noDB(func() error { _, err := s.Finish(ctx, 0, time.Now(), Failed(ReasonInternal, "x")); return err })
	wantContract(t, "Finish id 0", err, "finish", Precondition, "id_positive")
	err = noDB(func() error { _, err := s.FinishQueued(ctx, 0, Failed(ReasonInternal, "x")); return err })
	wantContract(t, "FinishQueued id 0", err, "finish queued", Precondition, "id_positive")
	err = noDB(func() error {
		_, err := s.FinishQueued(ctx, 5, Outcome{Status: StatusSucceeded, Result: "r"})
		return err
	})
	wantContract(t, "FinishQueued succeeded", err, "finish queued", Precondition, "outcome.failed_only")
	err = noDB(func() error { _, err := s.FinishQueued(ctx, 5, TimedOut("late")); return err })
	wantContract(t, "FinishQueued timed out", err, "finish queued", Precondition, "outcome.failed_only")
	n := validNewJob()
	n.TimeoutSeconds = 0
	err = noDB(func() error { _, _, err := s.Create(ctx, n); return err })
	wantContract(t, "Create timeout 0", err, "create", Precondition, "new_job.timeout_in_range")
	err = noDB(func() error { _, _, err := s.CreateChosen(ctx, validNewJob(), []int64{7}, nil); return err })
	wantContract(t, "CreateChosen no choice", err, "create chosen", Precondition, "candidates_and_choice")
	err = noDB(func() error {
		_, _, err := s.CreateChosen(ctx, validNewJob(), nil, func(map[int64]ActiveCount) (NewJob, error) { return validNewJob(), nil })
		return err
	})
	wantContract(t, "CreateChosen no candidates", err, "create chosen", Precondition, "candidates_and_choice")
}

// TestCheckNewJob: every field one past its column's CHECK is refused by name,
// and each field AT its bound is accepted, so the contract is no stricter than
// the database.
func TestCheckNewJob(t *testing.T) {
	if err := checkNewJob("create", validNewJob()); err != nil {
		t.Fatalf("a valid submission: %v", err)
	}
	atBounds := validNewJob()
	atBounds.Agent = strings.Repeat("é", 128) // 128 characters, 256 bytes: the CHECK counts characters
	atBounds.Prompt = strings.Repeat("p", MaxPromptBytes)
	atBounds.Repo = strings.Repeat("r", 256)
	atBounds.ResultPath = strings.Repeat("f", 512)
	atBounds.TimeoutSeconds = MaxTimeoutSeconds
	atBounds.IdempotencyKey = strings.Repeat("k", MaxIdempotencyKeyBytes)
	atBounds.RequestedBy = strings.Repeat("q", 128)
	atBounds.PR = 0
	if err := checkNewJob("create", atBounds); err != nil {
		t.Fatalf("a submission at every bound: %v", err)
	}
	noSHA := validNewJob()
	noSHA.SHA, noSHA.ConfigRef, noSHA.BaseSHA, noSHA.PR, noSHA.AgentID = "", "", "", 0, 0
	if err := checkNewJob("create", noSHA); err != nil {
		t.Fatalf("a submission with no sha and no agent id yet: %v", err)
	}
	for _, tc := range []struct {
		name   string
		change func(*NewJob)
	}{
		{"new_job.agent_id_not_negative", func(n *NewJob) { n.AgentID = -1 }},
		{"new_job.agent_name_cap", func(n *NewJob) { n.Agent = "" }},
		{"new_job.agent_name_cap", func(n *NewJob) { n.Agent = strings.Repeat("é", 129) }},
		{"new_job.prompt_cap", func(n *NewJob) { n.Prompt = "" }},
		{"new_job.prompt_cap", func(n *NewJob) { n.Prompt = strings.Repeat("p", MaxPromptBytes+1) }},
		{"new_job.repo_cap", func(n *NewJob) { n.Repo = strings.Repeat("r", 257) }},
		{"new_job.sha_full", func(n *NewJob) { n.SHA = "abc1234" }},
		{"new_job.sha_full", func(n *NewJob) { n.SHA = strings.Repeat("A", 40) }},
		{"new_job.pr_not_negative", func(n *NewJob) { n.PR = -3 }},
		{"new_job.result_path_cap", func(n *NewJob) { n.ResultPath = strings.Repeat("f", 513) }},
		{"new_job.timeout_in_range", func(n *NewJob) { n.TimeoutSeconds = 0 }},
		{"new_job.timeout_in_range", func(n *NewJob) { n.TimeoutSeconds = MaxTimeoutSeconds + 1 }},
		{"new_job.idempotency_key_cap", func(n *NewJob) { n.IdempotencyKey = strings.Repeat("k", MaxIdempotencyKeyBytes+1) }},
		{"new_job.requested_by_cap", func(n *NewJob) { n.RequestedBy = strings.Repeat("q", 129) }},
		{"new_job.config_ref_needs_sha", func(n *NewJob) { n.ConfigRef = "main" }},
		{"new_job.config_ref_needs_sha", func(n *NewJob) { n.SHA, n.BaseSHA = "", "" }},
		{"new_job.base_sha_needs_sha", func(n *NewJob) { n.BaseSHA = "HEAD~1" }},
		{"new_job.base_sha_needs_sha", func(n *NewJob) { n.SHA, n.ConfigRef = "", "" }},
	} {
		n := validNewJob()
		tc.change(&n)
		wantContract(t, tc.name, checkNewJob("create", n), "create", Precondition, tc.name)
	}
}

// TestCheckChoice: a pool's choice must be one of the locked candidates and
// keep the submission's idempotency key.
func TestCheckChoice(t *testing.T) {
	n := validNewJob()
	chosen := n
	chosen.AgentID = 9
	if err := checkChoice([]int64{3, 9}, n, chosen); err != nil {
		t.Fatalf("a candidate with the same key: %v", err)
	}
	wantContract(t, "not a candidate", checkChoice([]int64{3, 4}, n, chosen), "create chosen", Precondition, "choice.agent_is_candidate")
	rekeyed := chosen
	rekeyed.IdempotencyKey = "key-2"
	wantContract(t, "changed key", checkChoice([]int64{3, 9}, n, rekeyed), "create chosen", Precondition, "choice.keeps_idempotency_key")
}

// TestCheckCreated: the row Create answers is the job it was asked to record —
// queued, on that agent, with that key — or, for a repeated key, that key's.
func TestCheckCreated(t *testing.T) {
	n := validNewJob()
	good := Job{ID: 41, AgentID: 7, IdempotencyKey: "key-1", Status: StatusQueued}
	if err := checkCreated("create", n, good, true); err != nil {
		t.Fatalf("a recorded job: %v", err)
	}
	replay := Job{ID: 40, AgentID: 8, IdempotencyKey: "key-1", Status: StatusSucceeded}
	if err := checkCreated("create", n, replay, false); err != nil {
		t.Fatalf("a repeated key's earlier job, on another agent and finished: %v", err)
	}
	for _, tc := range []struct {
		name    string
		j       Job
		created bool
	}{
		{"created.same_idempotency_key", Job{ID: 40, AgentID: 7, IdempotencyKey: "key-9", Status: StatusQueued}, false},
		{"created.same_idempotency_key", Job{ID: 41, AgentID: 7, IdempotencyKey: "", Status: StatusQueued}, true},
		{"created.has_id", Job{ID: 0, AgentID: 7, IdempotencyKey: "key-1", Status: StatusQueued}, true},
		{"created.queued", Job{ID: 41, AgentID: 7, IdempotencyKey: "key-1", Status: StatusRunning}, true},
		{"created.same_agent", Job{ID: 41, AgentID: 8, IdempotencyKey: "key-1", Status: StatusQueued}, true},
	} {
		wantContract(t, tc.name, checkCreated("create", n, tc.j, tc.created), "create", Postcondition, tc.name)
	}
}

// TestCheckOneRow: an UPDATE by primary key changes one job or none.
func TestCheckOneRow(t *testing.T) {
	for affected, want := range map[int64]bool{0: false, 1: true} {
		got, err := checkOneRow("finish", 5, affected)
		if err != nil || got != want {
			t.Errorf("%d rows: got %v, %v; want %v, nil", affected, got, err, want)
		}
	}
	for _, affected := range []int64{2, -1} {
		ok, err := checkOneRow("finish", 5, affected)
		if ok {
			t.Errorf("%d rows reported a change", affected)
		}
		wantContract(t, "rows", err, "finish", Postcondition, "one_row")
	}
}

// TestCheckOutcomeRefusesEachUnstorableShape: the postcondition names each
// CHECK a finished row would break.
func TestCheckOutcomeRefusesEachUnstorableShape(t *testing.T) {
	for _, o := range []Outcome{
		{Status: StatusSucceeded, Result: "r"},
		{Status: StatusSucceeded, Result: "", Error: "could not delete"},
		{Status: StatusFailed, Reason: "busy", Error: "a turn is already running"},
		{Status: StatusTimedOut, Reason: ReasonTimeout},
	} {
		if err := checkOutcome("finish", o); err != nil {
			t.Errorf("%#v: %v", o, err)
		}
	}
	for _, tc := range []struct {
		name string
		o    Outcome
	}{
		{"outcome.terminal", Outcome{Status: StatusRunning}},
		{"outcome.terminal", Outcome{Status: ""}},
		{"outcome.no_reason_on_success", Outcome{Status: StatusSucceeded, Result: "r", Reason: "busy"}},
		{"outcome.result_storable", Outcome{Status: StatusSucceeded, Result: strings.Repeat("x", MaxResultBytes+1)}},
		{"outcome.result_storable", Outcome{Status: StatusSucceeded, Result: "a\x00b"}},
		{"outcome.result_storable", Outcome{Status: StatusSucceeded, Result: "a\xffb"}},
		{"outcome.reason_storable", Outcome{Status: StatusFailed}},
		{"outcome.reason_storable", Outcome{Status: StatusFailed, Reason: strings.Repeat("r", 65)}},
		{"outcome.reason_storable", Outcome{Status: StatusTimedOut, Reason: strings.Repeat("r", 63) + "\xc3"}},
		{"outcome.no_result_unless_success", Outcome{Status: StatusFailed, Reason: "busy", Result: "r"}},
		{"outcome.error_storable", Outcome{Status: StatusFailed, Reason: "busy", Error: strings.Repeat("e", MaxErrorBytes+1)}},
		{"outcome.error_storable", Outcome{Status: StatusSucceeded, Result: "r", Error: "nul\x00"}},
	} {
		wantContract(t, tc.name, checkOutcome("finish", tc.o), "finish", Postcondition, tc.name)
	}
}

// TestNormalizeMakesOnlyStorableOutcomes is a REGRESSION test. normalize's
// promise is a row the database accepts, and it cut a reason by byte index
// (splitting a rune at byte 64), kept a reason's NUL, and kept invalid UTF-8 in
// an error or a result — each text Postgres refuses, so the write failed and
// the job stayed running until the reaper. Literal expectations first, then a
// seeded sweep of hostile outcomes that must all satisfy checkOutcome.
func TestNormalizeMakesOnlyStorableOutcomes(t *testing.T) {
	for _, tc := range []struct {
		name string
		in   Outcome
		want Outcome
	}{
		{"a rune across byte 64 of the reason is dropped whole",
			Outcome{Status: StatusFailed, Reason: strings.Repeat("x", 63) + "é", Error: "e"},
			Outcome{Status: StatusFailed, Reason: strings.Repeat("x", 63), Error: "e"}},
		{"a NUL in the reason is dropped",
			Outcome{Status: StatusFailed, Reason: "rate\x00limited"},
			Outcome{Status: StatusFailed, Reason: "ratelimited"}},
		{"a reason of only NULs becomes internal",
			Outcome{Status: StatusTimedOut, Reason: "\x00\x00"},
			Outcome{Status: StatusTimedOut, Reason: ReasonInternal}},
		{"invalid UTF-8 in an error is replaced",
			Outcome{Status: StatusFailed, Reason: "turn_failed", Error: "bad \xff byte"},
			Outcome{Status: StatusFailed, Reason: "turn_failed", Error: "bad \uFFFD byte"}},
		{"invalid UTF-8 in a succeeded outcome's note is replaced",
			Outcome{Status: StatusSucceeded, Result: "r", Error: "\xfe"},
			Outcome{Status: StatusSucceeded, Result: "r", Error: "\uFFFD"}},
		{"a result that is not UTF-8 fails the job",
			Outcome{Status: StatusSucceeded, Result: "ok \xff"},
			Failed(ReasonInternal, "the result is not valid UTF-8, which cannot be stored as text")},
	} {
		got := normalize(tc.in)
		if got != tc.want {
			t.Errorf("%s:\n got %#v\nwant %#v", tc.name, got, tc.want)
		}
		if err := checkOutcome("finish", got); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}

	const seed = 41
	rng := rand.New(rand.NewSource(seed))
	pieces := []string{"", "a", "é", "日本", "\x00", "\xff", "\xc3", "rate_limited", " ", "\n", "🙂"}
	text := func(maxPieces int) string {
		var b strings.Builder
		for i := rng.Intn(maxPieces + 1); i > 0; i-- {
			p := pieces[rng.Intn(len(pieces))]
			for r := rng.Intn(3); r >= 0; r-- {
				b.WriteString(p)
			}
		}
		return b.String()
	}
	statuses := []string{StatusSucceeded, StatusFailed, StatusTimedOut, StatusQueued, StatusRunning, "", "SUCCEEDED"}
	for i := 0; i < 2000; i++ {
		in := Outcome{Status: statuses[rng.Intn(len(statuses))], Result: text(8), Reason: text(40), Error: text(8)}
		if rng.Intn(20) == 0 {
			in.Error = strings.Repeat("é", MaxErrorBytes) + text(3)
		}
		if err := checkOutcome("finish", normalize(in)); err != nil {
			t.Fatalf("seed %d, case %d: normalize(%q/%q/%q/%q): %v", seed, i, in.Status, in.Result, in.Reason, in.Error, err)
		}
	}
}
