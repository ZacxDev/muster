package jobs

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ErrContract is what every [ContractError] matches with errors.Is: a caller
// broke a store method's precondition, or the store broke its own
// postcondition. Either is a bug in muster, never a refusal of a user's input —
// internal/api validates a submission before it reaches this package (its
// jobs.go parseJobRequest) and answers a bad one with a 400.
var ErrContract = errors.New("jobs: contract violated")

// Contract kinds.
const (
	Precondition  = "precondition"
	Postcondition = "postcondition"
)

// ContractError names the contract that failed, where, and the safe facts that
// show how: ids, lengths, statuses. Never a prompt, a result or an error text —
// those are a user's data, and the first is where a secret would be.
//
// 🔴 A CONTRACT HERE ONLY EVER REFUSES WHAT THE DATABASE WOULD ALSO REFUSE, OR
// WHAT NO CALLER IN THIS TREE PASSES. Every precondition on a write mirrors a
// CHECK of migration 0037 and its successors, so the statement it stops would
// have failed anyway — the contract changes the error from Postgres's "violates
// check constraint" three layers down into one that names the field, before a
// transaction is opened. It is not a second validator with its own opinion.
type ContractError struct {
	// Op is the store method: "create", "start", "finish", …
	Op string
	// Kind is Precondition or Postcondition.
	Kind string
	// Name is the contract's stable identifier, e.g. "new_job.timeout_in_range".
	Name string
	// Detail is what was observed, safe to log.
	Detail string
}

func (e *ContractError) Error() string {
	return fmt.Sprintf("jobs: %s: %s %s violated: %s", e.Op, e.Kind, e.Name, e.Detail)
}

// Is makes errors.Is(err, ErrContract) true for every ContractError.
func (e *ContractError) Is(target error) bool { return target == ErrContract }

func pre(op, name, format string, args ...any) error {
	return &ContractError{Op: op, Kind: Precondition, Name: name, Detail: fmt.Sprintf(format, args...)}
}

func post(op, name, format string, args ...any) error {
	return &ContractError{Op: op, Kind: Postcondition, Name: name, Detail: fmt.Sprintf(format, args...)}
}

// requireID is every by-id method's precondition: a job id is an identity
// column, so 0 or a negative id is a caller's zero value, not a job.
func requireID(op string, id int64) error {
	if id <= 0 {
		return pre(op, "id_positive", "job id %d", id)
	}
	return nil
}

// checkNewJob is Create's precondition on what it inserts: each field within
// the CHECK that bounds its column (migration 0037, 0041, 0044, 0063). Model's
// CHECK is internal/agents' (ValidateSessionRuntime) and is not restated here.
func checkNewJob(op string, n NewJob) error {
	switch {
	case n.AgentID < 0:
		return pre(op, "new_job.agent_id_not_negative", "agent id %d", n.AgentID)
	case n.Agent == "" || utf8.RuneCountInString(n.Agent) > 128:
		return pre(op, "new_job.agent_name_cap", "agent name of %d characters, want 1-128", utf8.RuneCountInString(n.Agent))
	case len(n.Prompt) == 0 || len(n.Prompt) > MaxPromptBytes:
		return pre(op, "new_job.prompt_cap", "prompt of %d bytes, want 1-%d", len(n.Prompt), MaxPromptBytes)
	case len(n.Repo) > 256:
		return pre(op, "new_job.repo_cap", "repo of %d bytes, want at most 256", len(n.Repo))
	case n.SHA != "" && !ValidSHA(n.SHA):
		return pre(op, "new_job.sha_full", "sha of %d bytes is not a full lowercase object id", len(n.SHA))
	case n.PR < 0:
		return pre(op, "new_job.pr_not_negative", "pr %d", n.PR)
	case len(n.ResultPath) > 512:
		return pre(op, "new_job.result_path_cap", "result_path of %d bytes, want at most 512", len(n.ResultPath))
	case n.TimeoutSeconds < 1 || n.TimeoutSeconds > MaxTimeoutSeconds:
		return pre(op, "new_job.timeout_in_range", "timeout_s %d, want 1-%d", n.TimeoutSeconds, MaxTimeoutSeconds)
	case len(n.IdempotencyKey) > MaxIdempotencyKeyBytes:
		return pre(op, "new_job.idempotency_key_cap", "idempotency key of %d bytes, want at most %d", len(n.IdempotencyKey), MaxIdempotencyKeyBytes)
	case len(n.RequestedBy) > 128:
		return pre(op, "new_job.requested_by_cap", "requested_by of %d bytes, want at most 128", len(n.RequestedBy))
	case n.ConfigRef != "" && (n.SHA == "" || !ValidSHA(n.ConfigRef)):
		return pre(op, "new_job.config_ref_needs_sha", "config_ref of %d bytes on a job with sha %v", len(n.ConfigRef), n.SHA != "")
	case n.BaseSHA != "" && (n.SHA == "" || !ValidSHA(n.BaseSHA)):
		return pre(op, "new_job.base_sha_needs_sha", "base_sha of %d bytes on a job with sha %v", len(n.BaseSHA), n.SHA != "")
	}
	return nil
}

// checkChoice is CreateChosen's precondition on what its choose returned: an
// agent among the candidates it locked, and the submission's own idempotency
// key (a choice that changed the key would answer, or record, a different
// job).
func checkChoice(candidates []int64, n, chosen NewJob) error {
	locked := false
	for _, id := range candidates {
		if id == chosen.AgentID {
			locked = true
			break
		}
	}
	if !locked {
		return pre("create chosen", "choice.agent_is_candidate", "agent %d is not one of the %d candidates locked for it", chosen.AgentID, len(candidates))
	}
	if chosen.IdempotencyKey != n.IdempotencyKey {
		return pre("create chosen", "choice.keeps_idempotency_key", "the choice changed the idempotency key")
	}
	return nil
}

// checkCreated is Create's postcondition on the row it answers. A job it
// recorded is queued, on the agent and with the key it was asked for; a job it
// answered for a repeated key carries that key.
func checkCreated(op string, n NewJob, j Job, created bool) error {
	if j.IdempotencyKey != n.IdempotencyKey {
		return post(op, "created.same_idempotency_key", "job %d answered a different idempotency key", j.ID)
	}
	if !created {
		return nil
	}
	switch {
	case j.ID <= 0:
		return post(op, "created.has_id", "job id %d", j.ID)
	case j.Status != StatusQueued:
		return post(op, "created.queued", "job %d recorded as %q", j.ID, j.Status)
	case j.AgentID != n.AgentID:
		return post(op, "created.same_agent", "job %d recorded on agent %d, asked for %d", j.ID, j.AgentID, n.AgentID)
	}
	return nil
}

// checkOneRow is every conditional UPDATE's postcondition: it names one job by
// its primary key, so it changes that job or nothing. (Start reads its one row
// back with RETURNING instead, so it has no count to check.)
func checkOneRow(op string, id, affected int64) (bool, error) {
	if affected < 0 || affected > 1 {
		return false, post(op, "one_row", "job %d: %d rows changed", id, affected)
	}
	return affected == 1, nil
}

// storableText reports whether Postgres can store s as text: valid UTF-8 with
// no NUL (a text value refuses both, whatever the CHECKs say).
func storableText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

// checkOutcome is normalize's postcondition: o is a terminal outcome every
// CHECK on a finished row accepts (jobs_status_check, jobs_result_cap,
// jobs_reason_cap, jobs_error_cap, jobs_result_only_on_success,
// jobs_reason_iff_unsuccessful), in text Postgres can store. Finish and
// FinishQueued check it before writing: a normalize that let a bad outcome
// through would leave the job running until the reaper, with a database error
// as the only trace.
func checkOutcome(op string, o Outcome) error {
	switch o.Status {
	case StatusSucceeded:
		if o.Reason != "" {
			return post(op, "outcome.no_reason_on_success", "a succeeded outcome carries a reason of %d bytes", len(o.Reason))
		}
		if len(o.Result) > MaxResultBytes || !storableText(o.Result) {
			return post(op, "outcome.result_storable", "a result of %d bytes (storable text: %v)", len(o.Result), storableText(o.Result))
		}
	case StatusFailed, StatusTimedOut:
		if o.Reason == "" || len(o.Reason) > 64 || !storableText(o.Reason) {
			return post(op, "outcome.reason_storable", "a %s outcome with a reason of %d bytes (storable text: %v)", o.Status, len(o.Reason), storableText(o.Reason))
		}
		if o.Result != "" {
			return post(op, "outcome.no_result_unless_success", "a %s outcome carries a result", o.Status)
		}
	default:
		return post(op, "outcome.terminal", "status %q", o.Status)
	}
	if len(o.Error) > MaxErrorBytes || !storableText(o.Error) {
		return post(op, "outcome.error_storable", "an error of %d bytes (storable text: %v)", len(o.Error), storableText(o.Error))
	}
	return nil
}
