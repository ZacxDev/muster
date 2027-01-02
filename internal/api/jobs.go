package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/ZacxDev/muster/internal/agentgateway"
	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/ccpool"
	"github.com/ZacxDev/muster/internal/jobs"
	"github.com/ZacxDev/muster/internal/repeatlog"
)

// THE MACHINE JOB API (internal/jobs, migration 0037): an external orchestrator
// submits a one-shot job — "run this prompt on this agent, optionally at this
// commit, and give me the result" — and polls for its outcome.
//
//	POST /api/jobs       {agent | worker_pool, prompt, repo?, sha?, pr?, config_ref?, base_sha?, model?, result_path?, timeout_s?, idempotency_key?}
//	                     → 202 {job_id, status: "queued", …}  (200 + deduplicated:true on a repeated key;
//	                       409 when that key's job has a different model, config_ref or base_sha)
//	GET  /api/jobs/{id}  → {job_id, status, result?, reason?, error?, started_at, finished_at, agent, cc_account, …}
//
// 🔴 ASYNCHRONOUS OVER THE EXISTING SYNCHRONOUS TURN, NOT NEW ccd PLUMBING. A
// claude-code agent's turn is already one blocking request to ccd's
// /v1/responses that returns when the CLI's turn ends — with the final reply
// text, or a typed failure (rate_limited, auth_failed, turn_timeout, …). That
// request IS "the job is done when the agent's turn completes", so the runner
// below is that call (Gateway.Chat, the call `chief ask` makes) in a goroutine
// whose outcome is written to the row. Nothing in ccd changes.
//
// 🔴 THE SERVICE TIER, requireServiceToken: MUSTER_SERVICE_TOKEN plus an
// X-Muster-Actor naming the orchestrator, recorded on the row as requested_by.
// It is FAIL-CLOSED (503 while the token is unset) — the same reasoning
// requireArmedHookToken gives for POST /api/agents/{name}/messages applies with
// more force here, since a job is arbitrary work inside an agent instance. The
// tier acts as user 1, so a job can name only user 1's agents (row-level
// security hides every other owner's).
//
// 🔴 A sha JOB RUNS IN A WORKTREE OF ITS OWN, NOT IN THE AGENT'S CHECKOUT. Its
// turn is a fresh Claude Code session (jobSession) whose CLI ccd starts in a
// git worktree of the commit that this runner creates first, with the agent
// configuration the commit carries (`.claude/` at any depth, the root
// CLAUDE.md and AGENTS.md, and .mcp.json) replaced by the default
// branch's (agentprovision.PrepareJobWorktree) — so the commit under review
// cannot configure, hook or add MCP servers to its own reviewer — and removes
// it after the job, whatever the outcome (removeJobWorktree). The agent's own
// checkout is never moved.
//
// 🔴 ON A POOL WORKER IT RUNS WITHOUT A WRITE CREDENTIAL. The commit is fetched
// anonymously as pull request `pr`'s head from the repository's public URL,
// around any proxy routing the pod has, and the job runs only at that head or
// an ancestor; a POOL worker holds no approved grant reaching github.com
// (jobs_grants.go). A NAMED agent is not checked: one with an approved grant
// runs the job with that grant in its pod.
//
// ⚠ WHAT A JOB DOES NOT HAVE, STATED SO IT IS NOT INFERRED:
//   - isolation from the commit's code. The turn runs in the worker's pod, with
//     the worker's Claude account, network and volume; any other file in the
//     commit (a build script, a test) is the commit's, and the turn may run it.
//     So it is for commits by trusted members only (docs/jobs.md).
//   - survival of a RUNNING job across a restart. The turn runs in this
//     process and nothing waits for it on shutdown. A graceful shutdown fails
//     the jobs THIS process holds (FailOwnJobs), never another's. After a
//     crash, the reaper (RunJobReaper → jobs.Store.ReapOverdue, at boot and
//     every JobReapInterval) fails a running job only once it is past its own
//     deadline, timeout_s + jobs.ReapSlack after it started — and a job the
//     OTHER pod of a rolling update is still running is left alone. A QUEUED
//     job does survive a crash: the queue is the table (jobs_queue.go), and the
//     same pass runs it, after the running job ahead of it ends or is reaped.
//   - more than jobs.MaxActivePerAgent jobs queued or running on one agent: a
//     submission past that is refused 429.
//   - cancellation of the agent's turn on timeout. The job's deadline aborts
//     muster's request to ccd and the job ends timed_out, but ccd's turn may run
//     on; a later job on the same agent can then be refused `busy` by ccd.
//   - more than one job per agent at a time. Jobs on one agent run one after
//     another, oldest first, from the agent's queue (jobs_queue.go, jobLanes). Each has its own worktree and its own
//     CLI, so nothing on disk is shared any more; but one worker's turns share
//     its Claude account and its pod's memory (ccd runs at most
//     CCD_MAX_SESSIONS CLIs), and parallel job turns on one worker have not
//     been exercised.

// registerJobRoutes wires the job API.
//
// 🔴 NO EARLY RETURN ON A nil DEPENDENCY — see the package doc in server.go.
// Each handler answers its own "nothing to serve from" case.
func (s *Server) registerJobRoutes(mux Mux) {
	// The gateway check sits inside the service gate, as on the agent message
	// write: an unauthenticated caller learns nothing about what is wired.
	mux.HandleFunc("POST /api/jobs", s.requireServiceToken(s.requireGatewayProvisioner(s.handleJobCreate)))
	mux.HandleFunc("GET /api/jobs/{id}", s.requireServiceToken(s.handleJobGet))
}

// jobRequest is POST /api/jobs's body. Unknown fields are refused: a misspelt
// `result_path` silently ignored would return the reply instead of the file.
type jobRequest struct {
	Agent          string `json:"agent"`
	WorkerPool     string `json:"worker_pool"`
	Prompt         string `json:"prompt"`
	Repo           string `json:"repo"`
	SHA            string `json:"sha"`
	PR             *int   `json:"pr"`
	ResultPath     string `json:"result_path"`
	TimeoutS       *int   `json:"timeout_s"`
	IdempotencyKey string `json:"idempotency_key"`
	// Model is the Claude model the job's own session runs on (absent: the
	// CLI's default), held to the pattern a Claude Code chat session's model is
	// (agents.ValidateSessionRuntime).
	Model string `json:"model"`
	// ConfigRef is the commit, reachable from the default branch, that a sha
	// job's worktree takes its agent configuration from (absent: the default
	// branch's tip, origin/HEAD).
	ConfigRef string `json:"config_ref"`
	// BaseSHA is a full commit id a sha job's worktree fetches (with the head's
	// credential path) into refs/muster-jobs/<job id>-base, so the turn can
	// diff against it with no credential of its own.
	BaseSHA string `json:"base_sha"`
}

// jobBodyLimit bounds the request body: the prompt's cap plus room for the rest.
const jobBodyLimit = jobs.MaxPromptBytes + 16<<10

// jobsUnwired is the 503 both routes answer with no job store.
func (s *Server) jobsUnwired(w http.ResponseWriter) bool {
	if s.ext.Jobs != nil {
		return false
	}
	s.writeJSON(w, http.StatusServiceUnavailable, map[string]any{
		"error": "this deployment has no job store (the job API needs the database)",
	})
	return true
}

func (s *Server) handleJobCreate(w http.ResponseWriter, r *http.Request) {
	if s.jobsUnwired(w) {
		return
	}
	ctx := r.Context()
	var req jobRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, jobBodyLimit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid job body: " + err.Error()})
		return
	}
	n, status, msg := validateJobRequest(req)
	if status != 0 {
		s.writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	// A key already used answers its job before anything is chosen: a retry of
	// an accepted pool job must not be refused because its worker is now busy,
	// or because the agent it named has gone since. Create answers it too
	// (atomically, for a race between two first submissions); this read is
	// what lets the answer come before the choice.
	if n.IdempotencyKey != "" {
		j, err := s.ext.Jobs.ByIdempotencyKey(ctx, n.IdempotencyKey)
		if err == nil {
			s.writeJobReplay(w, j, n)
			return
		}
		if !errors.Is(err, jobs.ErrNotFound) {
			s.logger.Printf("jobs: read idempotency key: %v", err)
			s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not read the job store"})
			return
		}
	}
	if (n.SHA != "" || n.ResultPath != "") && s.ext.JobWorkspace == nil {
		s.writeJSON(w, http.StatusNotImplemented, map[string]any{
			"error": "this deployment cannot reach inside an agent's instance (no provisioner wired), " +
				"so it cannot honour sha or result_path",
		})
		return
	}
	n.WorkerPool = strings.TrimSpace(req.WorkerPool)
	if status, msg := s.configRefRefusal(n, agents.Agent{WorkerPool: n.WorkerPool}); status != 0 {
		s.writeJSON(w, status, map[string]any{"error": msg})
		return
	}
	n.RequestedBy, _ = serviceActorFromContext(ctx)
	var j jobs.Job
	var created bool
	var err error
	// target names the agent, or the pool, in a log line.
	target := "agent " + strconv.Quote(strings.TrimSpace(req.Agent))
	if n.WorkerPool != "" {
		target = "pool " + strconv.Quote(n.WorkerPool)
		j, created, err = s.createPoolJob(ctx, n)
	} else {
		a, status, msg := s.namedJobAgent(ctx, strings.TrimSpace(req.Agent))
		if status != 0 {
			s.writeJSON(w, status, map[string]any{"error": msg})
			return
		}
		if n, status, msg = jobOnAgent(n, a); status != 0 {
			s.writeJSON(w, status, map[string]any{"error": msg})
			return
		}
		if status, msg := s.configRefRefusal(n, a); status != 0 {
			s.writeJSON(w, status, map[string]any{"error": msg})
			return
		}
		j, created, err = s.ext.Jobs.Create(ctx, n)
	}
	var refused *jobRefusal
	if errors.As(err, &refused) {
		s.writeJSON(w, refused.status, map[string]any{"error": refused.msg})
		return
	}
	if errors.Is(err, jobs.ErrAgentAtCapacity) {
		// A pool job's choice already skips a worker at its cap, so this is the
		// named agent's refusal; a pool's would be the store's backstop, and the
		// chosen worker's name stayed inside the store.
		msg := fmt.Sprintf("agent %q already has %d jobs queued or running (the limit); submit again once one finishes",
			n.Agent, jobs.MaxActivePerAgent)
		if n.WorkerPool != "" {
			msg = fmt.Sprintf("the worker chosen in pool %q already has %d jobs queued or running (the limit); submit again once one finishes",
				n.WorkerPool, jobs.MaxActivePerAgent)
		}
		s.writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": msg})
		return
	}
	if err != nil {
		s.logger.Printf("jobs: create for %s: %v", target, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not record the job"})
		return
	}
	if !created {
		s.writeJobReplay(w, j, n)
		return
	}
	// The run outlives the request: detached from its cancellation, keeping its
	// principal (every store call below acts as the caller under row-level
	// security).
	runCtx := context.WithoutCancel(ctx)
	// Registered BEFORE it is dispatched, so a shutdown that begins right
	// after this response cannot miss it (FailOwnJobs).
	s.ownJobs.add(j.ID, runCtx)
	// To its agent's queue runner (jobs_queue.go), which runs the agent's jobs
	// oldest first — this one after any a dead process left queued.
	s.kickJobs(j.AgentID)
	s.writeJSON(w, http.StatusAccepted, jobView(j))
}

// writeJobReplay answers a submission whose idempotency key already names job
// j: that job, with 200 and deduplicated:true — unless the submission asks for
// a different model, config_ref or base_sha (replayMismatch), which is a 409
// naming the fields, recording and running nothing.
//
// 🔴 ONLY THOSE THREE FIELDS ARE COMPARED. Before they existed the key was
// compared with nothing (docs/jobs.md, "Idempotency"), and a caller may rely on
// that for the rest of the body; but a caller that changes the model or the
// configuration a review runs with and gets the OLD job back would record a
// result produced by a model or prompt it did not ask for.
func (s *Server) writeJobReplay(w http.ResponseWriter, j jobs.Job, n jobs.NewJob) {
	if why := replayMismatch(j, n); why != "" {
		v := jobView(j)
		v["error"] = "idempotency_key " + strconv.Quote(n.IdempotencyKey) + " already names job " +
			strconv.FormatInt(j.ID, 10) + ", which " + why + "; use a new key for a different job"
		v["idempotency_mismatch"] = true
		s.writeJSON(w, http.StatusConflict, v)
		return
	}
	v := jobView(j)
	v["deduplicated"] = true
	s.writeJSON(w, http.StatusOK, v)
}

// replayMismatch is "" when submission n may be answered with job j (its
// idempotency key's), else how they differ: the model, the config_ref and the
// base_sha, each as recorded (absent and "" are the same).
func replayMismatch(j jobs.Job, n jobs.NewJob) string {
	var diffs []string
	if j.Model != n.Model {
		diffs = append(diffs, fmt.Sprintf("has model %q, not %q", j.Model, n.Model))
	}
	if j.ConfigRef != n.ConfigRef {
		diffs = append(diffs, fmt.Sprintf("has config_ref %q, not %q", j.ConfigRef, n.ConfigRef))
	}
	if j.BaseSHA != n.BaseSHA {
		diffs = append(diffs, fmt.Sprintf("has base_sha %q, not %q", j.BaseSHA, n.BaseSHA))
	}
	return strings.Join(diffs, " and ")
}

// validateJobRequest checks the request's own fields — everything that needs no
// lookup — and returns the job to record, or an HTTP status and a reason.
func validateJobRequest(req jobRequest) (jobs.NewJob, int, string) {
	n := jobs.NewJob{
		Prompt:         req.Prompt,
		Repo:           strings.TrimSpace(req.Repo),
		SHA:            strings.TrimSpace(req.SHA),
		ResultPath:     strings.TrimSpace(req.ResultPath),
		TimeoutSeconds: jobs.DefaultTimeoutSeconds,
		IdempotencyKey: req.IdempotencyKey,
		ConfigRef:      strings.TrimSpace(req.ConfigRef),
		BaseSHA:        strings.TrimSpace(req.BaseSHA),
	}
	agent, pool := strings.TrimSpace(req.Agent), strings.TrimSpace(req.WorkerPool)
	switch {
	case agent != "" && pool != "":
		return n, http.StatusBadRequest, "agent and worker_pool are mutually exclusive: name an agent, or a pool to choose one from"
	case agent == "" && pool == "":
		return n, http.StatusBadRequest, "agent or worker_pool is required"
	case pool != "" && !agents.ValidWorkerPool(pool):
		return n, http.StatusBadRequest, "worker_pool must be 1-63 of [a-z0-9-], not starting with '-'"
	case pool != "" && n.SHA != "" && n.Repo == "":
		return n, http.StatusBadRequest, "a worker_pool job with a sha must name its repo: the pool's workers may work on different repositories"
	case strings.TrimSpace(req.Prompt) == "":
		return n, http.StatusBadRequest, "prompt is required"
	case len(req.Prompt) > jobs.MaxPromptBytes:
		return n, http.StatusBadRequest, fmt.Sprintf("prompt is over %d bytes", jobs.MaxPromptBytes)
	case strings.ContainsRune(req.Prompt, 0):
		return n, http.StatusBadRequest, "prompt contains a NUL byte"
	case len(n.Repo) > 256:
		return n, http.StatusBadRequest, "repo is over 256 bytes"
	case n.SHA != "" && !jobs.ValidSHA(n.SHA):
		return n, http.StatusBadRequest, "sha must be a full commit id: 40 lowercase hex characters (an abbreviated sha cannot be fetched)"
	case n.SHA != "" && req.PR == nil:
		return n, http.StatusBadRequest, "a job with a sha must name its pull request (pr): the commit is fetched as that pull request's head"
	case n.SHA == "" && req.PR != nil:
		return n, http.StatusBadRequest, "pr is only for a job with a sha"
	case req.PR != nil && (*req.PR < 1 || *req.PR > jobs.MaxPR):
		return n, http.StatusBadRequest, "pr must be a positive pull request number"
	case n.Repo != "" && !jobs.ValidRepo(n.Repo):
		return n, http.StatusBadRequest, "repo must be owner/name"
	case n.ResultPath != "" && !jobs.ValidResultPath(n.ResultPath):
		return n, http.StatusBadRequest, "result_path must be a clean relative path inside the agent's working directory " +
			"(no leading /, no ., .. or .git elements, at most 512 bytes)"
	case len(req.IdempotencyKey) > jobs.MaxIdempotencyKeyBytes:
		return n, http.StatusBadRequest, fmt.Sprintf("idempotency_key is over %d bytes", jobs.MaxIdempotencyKeyBytes)
	case req.IdempotencyKey != "" && strings.TrimSpace(req.IdempotencyKey) != req.IdempotencyKey:
		return n, http.StatusBadRequest, "idempotency_key has leading or trailing whitespace"
	case n.ConfigRef != "" && !jobs.ValidSHA(n.ConfigRef):
		return n, http.StatusBadRequest, "config_ref must be a full commit id: 40 lowercase hex characters"
	case n.ConfigRef != "" && n.SHA == "":
		return n, http.StatusBadRequest, "config_ref is only for a job with a sha: only a sha job's worktree " +
			"takes its agent configuration from the default branch"
	case n.BaseSHA != "" && !jobs.ValidSHA(n.BaseSHA):
		return n, http.StatusBadRequest, "base_sha must be a full commit id: 40 lowercase hex characters"
	case n.BaseSHA != "" && n.SHA == "":
		return n, http.StatusBadRequest, "base_sha is only for a job with a sha: it is fetched into the job's worktree, " +
			"which only a sha job has"
	}
	// The same check a Claude Code chat session's model gets: it becomes the
	// CLI's --model argument.
	model, err := agents.ValidateSessionRuntime(agents.SessionRuntimeClaudeCode, req.Model)
	if err != nil {
		return n, http.StatusBadRequest, "model: " + err.Error()
	}
	n.Model = model
	if req.PR != nil {
		n.PR = *req.PR
	}
	if req.TimeoutS != nil {
		if *req.TimeoutS < 1 || *req.TimeoutS > jobs.MaxTimeoutSeconds {
			return n, http.StatusBadRequest, fmt.Sprintf("timeout_s must be between 1 and %d", jobs.MaxTimeoutSeconds)
		}
		n.TimeoutSeconds = *req.TimeoutS
	}
	return n, 0, ""
}

// jobRefusal is a submission refused with an HTTP status and a reason, from
// inside the job store's transaction (createPoolJob's choice).
type jobRefusal struct {
	status int
	msg    string
}

func (e *jobRefusal) Error() string { return fmt.Sprintf("refused %d: %s", e.status, e.msg) }

// jobOnAgent is n placed on agent a, or the status and reason a cannot take it:
// a sha job needs a repository to check out, and a job naming a repository
// must name a's.
func jobOnAgent(n jobs.NewJob, a agents.Agent) (jobs.NewJob, int, string) {
	if n.SHA != "" && strings.TrimSpace(a.Repo) == "" {
		return n, http.StatusConflict, fmt.Sprintf("agent %q has no repository, so there is no checkout to move to %s", a.Name, n.SHA)
	}
	if n.Repo != "" && !strings.EqualFold(n.Repo, strings.TrimSpace(a.Repo)) {
		return n, http.StatusConflict, fmt.Sprintf("agent %q works on repository %q, not %q", a.Name, a.Repo, n.Repo)
	}
	n.AgentID, n.Agent = a.ID, a.Name
	// A sha job's commit is fetched from its repository's public URL, so the
	// job records the repository it ran on, the agent's when it named none.
	if n.SHA != "" && n.Repo == "" {
		n.Repo = strings.TrimSpace(a.Repo)
	}
	return n, 0, ""
}

// configRefRefusal is the 409 for a job with a config_ref on agent a — or, for
// a pool job (a carries only the pool's name), on any worker of a's pool —
// whose jobs get none of the repository's agent configuration
// (JobWorkspace.StripsRepoConfig: a pool with a deploy key). A config_ref
// names a configuration to overlay, and such a job has none, so it is refused
// rather than silently run without it. 0 when the job may proceed.
func (s *Server) configRefRefusal(n jobs.NewJob, a agents.Agent) (int, string) {
	if n.ConfigRef == "" || s.ext.JobWorkspace == nil || a.WorkerPool == "" || !s.ext.JobWorkspace.StripsRepoConfig(a) {
		return 0, ""
	}
	return http.StatusConflict, fmt.Sprintf("config_ref cannot be honoured: worker pool %q never gives a job the "+
		"repository's agent configuration (it has a deploy key), so there is no configuration to overlay; "+
		"submit the job without config_ref", a.WorkerPool)
}

// namedJobAgent loads the agent a job names; jobs run on claude-code agents only.
func (s *Server) namedJobAgent(ctx context.Context, name string) (agents.Agent, int, string) {
	a, err := s.ext.Agents.GetByName(ctx, name)
	if errors.Is(err, pgx.ErrNoRows) {
		return agents.Agent{}, http.StatusNotFound, "no agent by that name"
	}
	if err != nil {
		s.logger.Printf("jobs: load agent %q: %v", name, err)
		return agents.Agent{}, http.StatusInternalServerError, "could not load that agent"
	}
	// Jobs run on claude-code agents only: the result, its typed failures
	// (rate_limited, auth_failed) and the workspace a result_path is read from
	// are all ccd's.
	if agents.ResolveKind(a.Kind) != agents.KindClaudeCode {
		return agents.Agent{}, http.StatusConflict, fmt.Sprintf("agent %q is kind %s; jobs run on %s agents only",
			a.Name, agents.ResolveKind(a.Kind), agents.KindClaudeCode)
	}
	return a, 0, ""
}

// createPoolJob records n on the member of its worker pool chosen for it
// (chooseWorker), reading the members, their Claude accounts' marks and their
// grants first, and their queues — and those of every other agent on their
// accounts, for the per-account cap — inside the store's transaction. Refusals
// are a *jobRefusal: 404, no agent is a member of the pool; 429, every member
// that could otherwise take the job is at its cap, on an account cooling down
// after a rate limit, or on an account at its job cap; 503, none could take it
// for any other reason, or this deployment cannot read the account marks the
// choice needs.
//
// 🔴 THE QUEUES ARE READ, AND THE CHOICE MADE, UNDER THE MEMBERS' LOCKS
// (jobs.Store.CreateChosen), NOT BEFORE. Read before, every submission arriving
// at once sees the same queues and chooses the same worker; its cap then
// refuses the overflow with a 429 although another worker is idle. Measured: six
// submitted at once to two idle workers with four places each — four went to
// one, and two were refused. chooseWorker stays the one place that decides; it
// is only called where its input cannot go stale.
//
// 🔴 A POOL REFUSED ONLY FOR ITS WORKERS' ACCOUNTS IS NOT REFUSED WHILE ANOTHER
// ACCOUNT IS USABLE. When no worker is eligible and some idle worker was
// skipped only because its Claude account is cooling down or failed
// authentication, one such worker is failed over (failoverBlockedWorker: the
// account failover's own move, to a usable account — a pool worker's PIN does
// not stop it: ccfailover.Service.AccountFailedForPool) and the choice is made
// again — so the job runs on it instead of being refused until the account
// resets. A failover moves only the agent whose own turn failed, and a pool
// that refuses upfront runs no turn on its workers, so without this it stayed
// refused (2026-11-07). With no usable account nothing moves and the refusal
// stands: the 429 naming each worker's reset.
//
// 🔴 ONE FAILOVER AT A TIME PER (owner, pool), AND THE CHOICE IS MADE AGAIN
// UNDER IT. Refused submissions arriving together would otherwise each move a
// worker (a burst of N moves N workers, restarting N pods for one job's worth
// of need), and one arriving while another holds the worker it is moving would
// read that worker as busy and answer the stale 429 although the move was about
// to free it. So a refused submission takes the pool's failover lock, CHOOSES
// AGAIN (a submission that waited finds the worker the one before it moved, and
// takes it without moving another), and only if that is still refused moves a
// worker itself.
func (s *Server) createPoolJob(ctx context.Context, n jobs.NewJob) (jobs.Job, bool, error) {
	// One live read for the whole submission, however many times it chooses
	// (poolReadiness).
	ready := &poolReadiness{}
	j, created, blocked, err := s.createPoolJobOnce(ctx, n, ready)
	var refused *jobRefusal
	if !errors.As(err, &refused) || len(blocked) == 0 || s.ext.AccountFailover == nil {
		return j, created, err
	}
	unlock := s.poolFailovers.lock(strconv.FormatInt(callerID(ctx), 10) + "/" + n.WorkerPool)
	j, created, blocked, err = s.createPoolJobOnce(ctx, n, ready)
	if !errors.As(err, &refused) || len(blocked) == 0 {
		unlock()
		return j, created, err
	}
	moved := s.failoverBlockedWorker(ctx, n.WorkerPool, blocked)
	unlock()
	if !moved {
		return j, created, err
	}
	j, created, _, err = s.createPoolJobOnce(ctx, n, ready)
	return j, created, err
}

// keyedLocks is one mutex per key, made on first use.
type keyedLocks struct {
	mu sync.Mutex
	m  map[string]*sync.Mutex
}

// lock blocks until key's mutex is free and returns its release.
func (k *keyedLocks) lock(key string) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = make(map[string]*sync.Mutex)
	}
	l, ok := k.m[key]
	if !ok {
		l = &sync.Mutex{}
		k.m[key] = l
	}
	k.mu.Unlock()
	l.Lock()
	return l.Unlock
}

// failoverBlockedWorker tries blocked in order (name order) and moves the first
// that is idle (holdIdleAgent: its job lane is held across the move, so no job
// of this process starts on it meanwhile) and that the account failover moves
// to a usable account (AccountFailedForPool: a pool worker's pin does not stop
// it). A worker on an account for which the failover found no usable target is
// not tried again for the rest of blocked: every worker on that account would
// get the same answer. It reports whether a worker is now off its account —
// moved by this call, or found already moved by another server. When none
// moves it logs ONE line naming why each worker tried was not — once per
// (owner, pool) until that line changes, a worker of the pool is moved, or
// repeatlog.Every passes: with every account cooling, every submission lands
// here and the line flooded the log for days (2026-12-03).
func (s *Server) failoverBlockedWorker(ctx context.Context, pool string, blocked []blockedWorker) bool {
	scope := strconv.FormatInt(callerID(ctx), 10) + "/" + pool
	noTarget := map[string]bool{}
	var why []string
	for _, b := range blocked {
		if noTarget[b.a.CCAccount] {
			continue
		}
		release, idle, busy := s.holdIdleAgent(ctx, b.a)
		if !idle {
			why = append(why, b.a.Name+" ("+busy+")")
			continue
		}
		res := s.ext.AccountFailover.AccountFailedForPool(ctx, b.a.ID, b.a.CCAccount, b.failure,
			"a submission to worker pool "+strconv.Quote(pool)+" found every worker's Claude account unusable")
		release()
		if res.Moved {
			s.poolNoFailoverLog.Reset(scope)
			s.logger.Printf("jobs: pool %q: worker %s failed over from %s to %s (its account %s) so the job is not refused",
				pool, b.a.Name, b.a.CCAccount, res.To, b.failure)
			return true
		}
		if res.NoTarget {
			noTarget[b.a.CCAccount] = true
		}
		why = append(why, b.a.Name+" ("+res.Why+")")
	}
	if len(why) > 0 {
		line := fmt.Sprintf("jobs: pool %q: no worker failed over: %s", pool, strings.Join(why, "; "))
		if ok, n := s.poolNoFailoverLog.Allow(scope, line, s.jobClock()); ok {
			s.logger.Print(line + repeatlog.Note(n))
		}
	}
	return false
}

// holdIdleAgent is the pool submission failover's idle check: a is
// idle when no job holds its lane in this process and the job store counts
// none queued or running on it, in any process. When idle, a's lane is held
// until release, so no job of this process starts a turn on it while its pod
// is restarted; a job that arrives meanwhile waits, then re-reads the agent
// and waits for its replacement pod (runJob). Not idle: release is nil.
func (s *Server) holdIdleAgent(ctx context.Context, a agents.Agent) (func(), bool, string) {
	release, ok := s.jobLanes.tryLock(a.ID)
	if !ok {
		return nil, false, "a job is running on it"
	}
	if s.ext.Jobs == nil {
		return release, true, ""
	}
	counter, ok := s.ext.Jobs.(jobs.ActiveCounter)
	if !ok {
		release()
		return nil, false, "the job store cannot count its jobs"
	}
	counts, err := counter.ActiveCounts(ctx, []int64{a.ID})
	if err != nil {
		release()
		return nil, false, "its jobs could not be counted: " + err.Error()
	}
	if c := counts[a.ID]; c.Active() > 0 {
		release()
		return nil, false, fmt.Sprintf("%d job(s) queued or running", c.Active())
	}
	return release, true, ""
}

// createPoolJobOnce is one choice and record of createPoolJob. blocked is, when
// it refused, the members skipped only for their Claude account (idle or not:
// failoverBlockedWorker checks that when it moves one).
func (s *Server) createPoolJobOnce(ctx context.Context, n jobs.NewJob, ready *poolReadiness) (jobs.Job, bool, []blockedWorker, error) {
	pool, repo := n.WorkerPool, n.Repo
	refuse := func(status int, msg string) (jobs.Job, bool, []blockedWorker, error) {
		return jobs.Job{}, false, nil, &jobRefusal{status: status, msg: msg}
	}
	list, err := s.ext.Agents.List(ctx)
	if err != nil {
		s.logger.Printf("jobs: list agents for pool %q: %v", pool, err)
		return refuse(http.StatusInternalServerError, "could not read the agents")
	}
	var members []agents.Agent
	for _, a := range list {
		if a.WorkerPool == pool {
			members = append(members, a)
		}
	}
	if len(members) == 0 {
		return refuse(http.StatusNotFound, fmt.Sprintf("no worker pool %q: no agent is a member of it", pool))
	}
	if !ready.read {
		ready.notReady, ready.read = s.poolMembersNotReady(ctx, members, repo), true
	}
	notReady := ready.notReady
	// peers is every claude-code agent on a member's Claude account, in this
	// pool or not: the per-account cap counts the account's jobs wherever they
	// run, so their queues are read (and locked) with the members'.
	memberAccounts := map[string]bool{}
	for _, m := range members {
		if m.CCAccount != "" {
			memberAccounts[m.CCAccount] = true
		}
	}
	peers := append([]agents.Agent(nil), members...)
	for _, a := range list {
		if a.WorkerPool != pool && memberAccounts[a.CCAccount] && agents.ResolveKind(a.Kind) == agents.KindClaudeCode {
			peers = append(peers, a)
		}
	}
	ids := make([]int64, 0, len(peers))
	for _, a := range peers {
		ids = append(ids, a.ID)
	}
	// No kinds configured: no Claude account, so every member is skipped as
	// "not configured" below.
	states := map[string]ccpool.AccountState{}
	if s.ext.Kinds != nil {
		states, err = s.ext.Kinds.ClaudeAccountStates(ctx, callerID(ctx))
		if err != nil {
			s.logger.Printf("jobs: read Claude account marks for pool %q: %v", pool, err)
			return refuse(http.StatusServiceUnavailable, "could not read the Claude accounts' marks, so no worker was chosen")
		}
	}
	github, err := s.gitHubGrants(ctx, ids)
	if err != nil {
		s.logger.Printf("jobs: read connector grants for pool %q: %v", pool, err)
		return refuse(http.StatusInternalServerError, "could not read the workers' connector grants")
	}
	var blocked []blockedWorker
	j, created, err := s.ext.Jobs.CreateChosen(ctx, n, ids, func(active map[int64]jobs.ActiveCount) (jobs.NewJob, error) {
		c := chooseWorkerDetail(pool, members, peers, repo, states, active, github, notReady)
		if c.why != "" {
			blocked = c.accountBlocked
			status := http.StatusServiceUnavailable
			if c.full {
				status = http.StatusTooManyRequests
			}
			return jobs.NewJob{}, &jobRefusal{status: status, msg: c.why}
		}
		placed, status, msg := jobOnAgent(n, c.chosen)
		if status != 0 {
			return jobs.NewJob{}, &jobRefusal{status: status, msg: msg}
		}
		return placed, nil
	})
	return j, created, blocked, err
}

// poolReadiness is one submission's poolMembersNotReady answer, read on its
// first choice and reused by the others (createPoolJob chooses up to three
// times, the second under the pool's failover lock): the read costs several
// apiserver requests per member, and a second read under the lock would hold
// every other submission to the pool behind it. A worker the submission fails
// over between choices was read before its move, so the reused answer does
// not skip it for the restart the move began.
type poolReadiness struct {
	read     bool
	notReady map[int64]string
}

// poolLiveReadWithin bounds poolMembersNotReady's instance read. A read still
// running then is "not observed": every member keeps its stored status.
const poolLiveReadWithin = 10 * time.Second

// poolMembersNotReady is, of members stored as running, those whose live
// instance has no ready pod — worker id → why: it has no instance, or the
// status its instance computes to (liveStatusIndexed: stopped for a deployment
// scaled to zero, provisioning for a pod not yet ready, error for a failing
// one). chooseWorkerDetail skips them.
//
// 🔴 THE STORED STATUS DOES NOT SEE A WORKER SCALED DOWN UNDER IT. Nothing
// demotes a stored `running` (internal/agentstatus only promotes
// provisioning → running), so a worker whose deployment something other than
// muster scaled to zero (a node migration) kept reading running, kept being
// chosen, and every job on it failed at exec with "has no running pod to exec
// into" — while the pool answered 202 instead of the 503 a caller treats as
// "no worker can take it, retry". Measured: two of three members of a review
// pool pod-less for hours, and hundreds of jobs failing that way on them.
//
// ⚠ IT FAILS OPEN, AS liveStatusIndexed DOES. With no provisioner, or a read
// that fails or outlasts poolLiveReadWithin, nothing is marked: the stored
// status decides, as before. Refusing every job on a provisioner blip would
// turn a brief blindness into an outage of the whole pool.
//
// ⚠ A WORKER THIS PROCESS MOVED TO ANOTHER ACCOUNT WHOSE POD IS COMING UP IS
// NOT MARKED. Its pod restarts BECAUSE a failover moved it (for this pool's
// submissions, so a job could run on it), and runJob waits for the replacement
// pod (AwaitRebound); skipping it would refuse the jobs the move was made for.
// Only while its instance reads provisioning: a moved worker whose deployment
// is then scaled to zero, or gone, is skipped like any other — the move's
// record (ccfailover.Service.Rebinding) outlives the restart by minutes.
//
// Only members a cheaper check has not already ruled out are read (claude-code,
// stored running, on repo when the job names one): each costs the instance
// read's apiserver requests.
func (s *Server) poolMembersNotReady(ctx context.Context, members []agents.Agent, repo string) map[int64]string {
	var running []agents.Agent
	for _, m := range members {
		if m.Status != agents.StatusRunning || agents.ResolveKind(m.Kind) != agents.KindClaudeCode ||
			(repo != "" && !strings.EqualFold(repo, strings.TrimSpace(m.Repo))) {
			continue
		}
		running = append(running, m)
	}
	if len(running) == 0 {
		return nil
	}
	idx := s.instancesOfWithin(ctx, running, poolLiveReadWithin)
	if idx == nil {
		return nil
	}
	out := map[int64]string{}
	for _, m := range running {
		// No instance at all is checked first: liveStatusIndexed answers a
		// row's stored status for it when the row was never kicked off and has
		// no group, and a worker with no instance has no pod whatever its row.
		if idx[m.Name] == nil {
			out[m.ID] = "it has no instance"
			continue
		}
		live := liveStatusIndexed(m, idx)
		if live == agents.StatusRunning || (live == agents.StatusProvisioning && s.movedTo(m)) {
			continue
		}
		out[m.ID] = "its instance reads " + live
	}
	return out
}

// movedTo reports whether this process recently moved a to its current Claude
// account (ccfailover.Service.Rebinding) — runJob's test for a job that must
// wait for the replacement pod.
func (s *Server) movedTo(a agents.Agent) bool {
	if s.ext.AccountFailover == nil {
		return false
	}
	r, ok := s.ext.AccountFailover.Rebinding(a.ID)
	return ok && r.To == a.CCAccount
}

// maxWorkerSkipsNamed bounds how many skipped workers a refusal names.
const maxWorkerSkipsNamed = 10

// chooseWorker is the worker-pool selection, pure. Of pool's members, a worker
// is ELIGIBLE when it is a claude-code agent whose stored status is running
// (and, in createPoolJob, whose live instance has a ready pod:
// poolMembersNotReady), works on repo (when the job names one), holds no approved grant reaching GitHub
// (github: worker id → that grant's connector; jobs_grants.go), runs on a
// Claude account that is configured, whose current token is not marked
// auth_failed and which is not cooling down after a rate limit
// (ccpool.AccountState.CoolingUntil), has fewer than jobs.MaxActivePerAgent
// jobs queued or running, and would not take its account past the account's
// cap (ccpool.AccountState.MaxConcurrentJobs).
//
// THE CAP COUNTS BUSY WORKERS. Jobs on one worker run one after another
// (jobLanes), so the jobs an account runs at once are the workers on it with a
// job queued or running — counted over peers, every claude-code agent on a
// member's account, in this pool or not (active must hold their counts). A
// job placed on a worker that is already busy queues behind it and adds
// nothing to the account's concurrency, so only an IDLE worker can be refused
// for the cap.
//
// Of the eligible, it prefers, in order:
//
//  1. a worker with no job queued or running;
//  2. then the fewest jobs queued;
//  3. then the account least recently rate_limited (never before any time,
//     then the oldest);
//  4. then the agent's name, so the answer is deterministic.
//
// With none eligible it returns a non-empty reason naming why each member was
// skipped (at most maxWorkerSkipsNamed of them), and full: whether a member
// was skipped for capacity alone — its account's cooldown, its own cap or its
// account's cap, every check before those passed — so that every worker
// eligible but for capacity is out of it (a 429, where a pool with no such
// worker is a 503).
func chooseWorker(pool string, members, peers []agents.Agent, repo string, accounts map[string]ccpool.AccountState,
	active map[int64]jobs.ActiveCount, github map[int64]string) (chosen agents.Agent, why string, full bool) {
	c := chooseWorkerDetail(pool, members, peers, repo, accounts, active, github, nil)
	return c.chosen, c.why, c.full
}

// blockedWorker is a pool member skipped ONLY for its Claude account, and the
// account failure that stands for: auth_failed, or rate_limited for a
// cooldown.
type blockedWorker struct {
	a       agents.Agent
	failure string
}

// workerChoice is chooseWorkerDetail's answer: chooseWorker's three values,
// and accountBlocked — the members skipped only because their Claude account
// failed authentication or is cooling down (every check before those passed),
// in name order. When none is eligible these are what an account failover can
// return to the pool (createPoolJob), each only if it is idle when it is moved
// (holdIdleAgent, the one idle rule — not the counts read here, which are
// stale by the time the move runs).
type workerChoice struct {
	chosen         agents.Agent
	why            string
	full           bool
	accountBlocked []blockedWorker
}

// chooseWorkerDetail is chooseWorker with the account-blocked members, and
// notReady (poolMembersNotReady: worker id → why it has no ready pod): a member stored
// as running whose instance has no ready pod is skipped like a stopped one —
// not for capacity, so a pool with no ready member is a 503.
func chooseWorkerDetail(pool string, members, peers []agents.Agent, repo string, accounts map[string]ccpool.AccountState,
	active map[int64]jobs.ActiveCount, github map[int64]string, notReady map[int64]string) (out workerChoice) {
	type cand struct {
		a  agents.Agent
		c  jobs.ActiveCount
		rl time.Time
	}
	sorted := append([]agents.Agent(nil), members...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	// busy is, per Claude account, how many of its workers have a job queued
	// or running: the jobs it runs at once. A peer listed twice counts once.
	busy := map[string]int{}
	counted := map[int64]bool{}
	for _, p := range peers {
		if p.CCAccount != "" && !counted[p.ID] && active[p.ID].Active() > 0 {
			counted[p.ID] = true
			busy[p.CCAccount]++
		}
	}
	var cands []cand
	var skipped []string
	for _, m := range sorted {
		st, configured := accounts[m.CCAccount]
		c := active[m.ID]
		var skip string
		switch {
		case agents.ResolveKind(m.Kind) != agents.KindClaudeCode:
			skip = "kind " + agents.ResolveKind(m.Kind)
		case m.Status != agents.StatusRunning:
			skip = "status " + m.Status
		case notReady[m.ID] != "":
			skip = "no ready pod: " + notReady[m.ID]
		case repo != "" && !strings.EqualFold(repo, strings.TrimSpace(m.Repo)):
			skip = fmt.Sprintf("works on repository %q", m.Repo)
		case github[m.ID] != "":
			skip = fmt.Sprintf("holds a grant on connector %q, which reaches github.com: a pool worker holds no GitHub credential", github[m.ID])
		case !configured:
			skip = fmt.Sprintf("its Claude account %q is not configured", m.CCAccount)
		case st.AuthFailed:
			skip = fmt.Sprintf("its Claude account %q failed authentication", m.CCAccount)
			out.accountBlocked = append(out.accountBlocked, blockedWorker{a: m, failure: ccpool.FailureAuthFailed})
		case !st.CoolingUntil.IsZero():
			skip = fmt.Sprintf("its Claude account %q is cooling down after a rate limit until %s",
				m.CCAccount, st.CoolingUntil.UTC().Format(time.RFC3339))
			out.full = true
			out.accountBlocked = append(out.accountBlocked, blockedWorker{a: m, failure: ccpool.FailureRateLimited})
		case c.Active() >= jobs.MaxActivePerAgent:
			skip = fmt.Sprintf("already has %d jobs queued or running (the limit)", c.Active())
			out.full = true
		case c.Active() == 0 && st.MaxConcurrentJobs > 0 && busy[m.CCAccount] >= st.MaxConcurrentJobs:
			skip = fmt.Sprintf("its Claude account %q is already running %d job(s) at once, its limit",
				m.CCAccount, busy[m.CCAccount])
			out.full = true
		}
		if skip != "" {
			skipped = append(skipped, m.Name+" ("+skip+")")
			continue
		}
		cands = append(cands, cand{a: m, c: c, rl: st.RateLimitedAt})
	}
	if len(cands) == 0 {
		named := skipped
		more := ""
		if len(named) > maxWorkerSkipsNamed {
			named, more = named[:maxWorkerSkipsNamed], fmt.Sprintf("; and %d more", len(skipped)-maxWorkerSkipsNamed)
		}
		out.why = fmt.Sprintf("no worker in pool %q can take the job: %s%s", pool, strings.Join(named, "; "), more)
		return out
	}
	sort.SliceStable(cands, func(i, j int) bool {
		a, b := cands[i], cands[j]
		if (a.c.Active() == 0) != (b.c.Active() == 0) {
			return a.c.Active() == 0
		}
		if a.c.Queued != b.c.Queued {
			return a.c.Queued < b.c.Queued
		}
		if !a.rl.Equal(b.rl) {
			if a.rl.IsZero() || b.rl.IsZero() {
				return a.rl.IsZero()
			}
			return a.rl.Before(b.rl)
		}
		return a.a.Name < b.a.Name
	})
	return workerChoice{chosen: cands[0].a}
}

func (s *Server) handleJobGet(w http.ResponseWriter, r *http.Request) {
	if s.jobsUnwired(w) {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		s.writeJSON(w, http.StatusBadRequest, map[string]any{"error": "a job id is a positive integer"})
		return
	}
	j, err := s.ext.Jobs.Get(r.Context(), id)
	if errors.Is(err, jobs.ErrNotFound) {
		s.writeJSON(w, http.StatusNotFound, map[string]any{"error": "no job by that id"})
		return
	}
	if err != nil {
		s.logger.Printf("jobs: get %d: %v", id, err)
		s.writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "could not load the job"})
		return
	}
	s.writeJSON(w, http.StatusOK, jobView(j))
}

// jobView is a job as the API answers it. `result` is present only on a
// succeeded job and `reason` only on an unsuccessful one, so a caller can
// branch on presence; `error` is on every unsuccessful job and on a succeeded
// one only as a note. The timestamps are RFC 3339 or null.
func jobView(j jobs.Job) map[string]any {
	v := map[string]any{
		"job_id":      j.ID,
		"status":      j.Status,
		"agent":       j.Agent,
		"worker_pool": j.WorkerPool,
		"cc_account":  j.CCAccount,
		"repo":        j.Repo,
		"sha":         j.SHA,
		"pr":          j.PR,
		"result_path": j.ResultPath,
		"timeout_s":   j.TimeoutSeconds,
		"model":       j.Model,
		"config_ref":  j.ConfigRef,
		"created_at":  jobTime(j.CreatedAt),
		"started_at":  jobTime(j.StartedAt),
		"finished_at": jobTime(j.FinishedAt),
	}
	v["base_sha"] = j.BaseSHA
	if j.IdempotencyKey != "" {
		v["idempotency_key"] = j.IdempotencyKey
	}
	if j.SessionID != 0 {
		v["session_id"] = j.SessionID
	}
	// The account failovers the job was re-queued for (failoverJob), oldest
	// first: present only on a job that had one.
	if len(j.Failovers) > 0 {
		v["account_failovers"] = j.Failovers
	}
	if j.HasResult {
		v["result"] = j.Result
	}
	if j.Reason != "" {
		v["reason"] = j.Reason
	}
	// error is on every unsuccessful job, and on a succeeded one only as a note
	// (its result file could not be deleted).
	if j.Reason != "" || j.Error != "" {
		v["error"] = j.Error
	}
	return v
}

func jobTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// ownJobs is the set of jobs THIS process accepted, or took from the queue to
// run (jobs_queue.go), and has not finished, so a graceful shutdown can fail
// them (FailOwnJobs).
type ownJobs struct {
	mu sync.Mutex
	m  map[int64]*ownJob
}

type ownJob struct {
	// ctx is the submitter's principal, detached from the request: every store
	// call on a job runs under it (row-level security).
	ctx     context.Context
	started bool
	// hold is the started_at this process's last Start of the job returned
	// (markHeld): what its Finish names. Zero until a Start has returned.
	hold time.Time
	// adopted: taken from the queue, not accepted by this process (adopt).
	adopted bool
}

func (o *ownJobs) add(id int64, ctx context.Context) { o.put(id, &ownJob{ctx: ctx}) }

// adopt registers a job this process took from the queue without having
// accepted it.
func (o *ownJobs) adopt(id int64, ctx context.Context) { o.put(id, &ownJob{ctx: ctx, adopted: true}) }

func (o *ownJobs) put(id int64, j *ownJob) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.m == nil {
		o.m = make(map[int64]*ownJob)
	}
	o.m[id] = j
}

// accepted reports whether this process accepted job id (rather than took it
// from the queue).
func (o *ownJobs) accepted(id int64) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	j, ok := o.m[id]
	return ok && !j.adopted
}

// dropUnstarted is drop, unless the job has started here since it was read.
func (o *ownJobs) dropUnstarted(id int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if j, ok := o.m[id]; ok && !j.started {
		delete(o.m, id)
	}
}

// ctxOf is the context job id was registered under, while it is this
// process's.
func (o *ownJobs) ctxOf(id int64) (context.Context, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if j, ok := o.m[id]; ok {
		return j.ctx, true
	}
	return nil, false
}

func (o *ownJobs) markStarted(id int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if j, ok := o.m[id]; ok {
		j.started = true
	}
}

// markHeld records the started_at a Start of job id by this process returned.
func (o *ownJobs) markHeld(id int64, startedAt time.Time) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if j, ok := o.m[id]; ok {
		j.hold = startedAt
	}
}

func (o *ownJobs) drop(id int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	delete(o.m, id)
}

// JobShutdownTimeout bounds FailOwnJobs at shutdown.
const JobShutdownTimeout = 5 * time.Second

// FailOwnJobs fails, with reason interrupted, every job this process accepted
// and has not finished — queued ones (never sent to the agent) and running
// ones (whose turn this process is about to abandon) — and returns how many it
// failed. Called by internal/cmd/server on a graceful shutdown, AFTER the HTTP
// drain, so no submission can arrive behind it; bounded by timeout overall.
//
// 🔴 ONLY THIS PROCESS'S OWN JOBS, NEVER A SWEEP. During a rolling update the
// other pod is running ITS jobs; this touches none of them. Each write is the
// store's conditional Finish, so a job whose runner records its real outcome
// first keeps it. A crash skips this entirely, and the deadline reaper
// (RunJobReaper) remains the backstop.
func (s *Server) FailOwnJobs(timeout time.Duration) int {
	if s.ext.Jobs == nil {
		return 0
	}
	type pending struct {
		id      int64
		ctx     context.Context
		started bool
		hold    time.Time
	}
	s.ownJobs.mu.Lock()
	var list []pending
	for id, j := range s.ownJobs.m {
		// 🔴 A JOB TAKEN FROM THE QUEUE AND NOT STARTED HERE IS LEFT QUEUED for
		// another server, as runJob's stopping check leaves it: it was not
		// accepted here, and it may be one an account failover re-queued after
		// its turn ran elsewhere, which ShutdownQueuedError ("nothing was sent")
		// would misdescribe.
		if j.adopted && !j.started {
			continue
		}
		list = append(list, pending{id, j.ctx, j.started, j.hold})
	}
	s.ownJobs.mu.Unlock()
	deadline := time.Now().Add(timeout)
	failed := 0
	for _, p := range list {
		msg := jobs.ShutdownQueuedError
		if p.started {
			msg = jobs.ShutdownRunningError
		}
		ctx, cancel := context.WithDeadline(context.WithoutCancel(p.ctx), deadline)
		var ok bool
		var err error
		if p.hold.IsZero() {
			// 🔴 A JOB THIS PROCESS HOLDS NO START OF IS FAILED ONLY WHILE IT IS
			// STILL QUEUED: the queue is the table (jobs_queue.go), so another
			// process may have started it since, and its run is not ours to end.
			// That includes a job whose Start is still in flight (started, no
			// hold yet): if that Start wins, the deadline reaper ends the job.
			ok, err = s.ext.Jobs.FinishQueued(ctx, p.id, jobs.Failed(jobs.ReasonInterrupted, msg))
		} else {
			// Fenced on this process's own start (jobs.Store.Finish), so a job
			// another server has started again since is left to that server.
			ok, err = s.ext.Jobs.Finish(ctx, p.id, p.hold, jobs.Failed(jobs.ReasonInterrupted, msg))
		}
		cancel()
		switch {
		case err != nil:
			s.logger.Printf("jobs: %d: fail on shutdown: %v (the deadline reaper will fail it)", p.id, err)
		case ok:
			failed++
		}
	}
	if failed > 0 {
		s.logger.Printf("jobs: failed %d job(s) this process held at shutdown (reason %q)", failed, jobs.ReasonInterrupted)
	}
	return failed
}

// jobLanes serialises jobs per agent within this process.
type jobLanes struct {
	mu sync.Mutex
	m  map[int64]*sync.Mutex
}

// lock blocks until no other job of agentID holds its lane, and returns the
// release.
func (l *jobLanes) lock(agentID int64) func() {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[int64]*sync.Mutex)
	}
	lane, ok := l.m[agentID]
	if !ok {
		lane = &sync.Mutex{}
		l.m[agentID] = lane
	}
	l.mu.Unlock()
	lane.Lock()
	return lane.Unlock
}

// tryLock is lock without waiting: ok false when a job of agentID holds its
// lane now.
func (l *jobLanes) tryLock(agentID int64) (release func(), ok bool) {
	l.mu.Lock()
	if l.m == nil {
		l.m = make(map[int64]*sync.Mutex)
	}
	lane, found := l.m[agentID]
	if !found {
		lane = &sync.Mutex{}
		l.m[agentID] = lane
	}
	l.mu.Unlock()
	if !lane.TryLock() {
		return nil, false
	}
	return lane.Unlock, true
}

// Recording a job's outcome: each attempt is bounded by jobFinishTimeout, on a
// context detached from the job's own (which has usually just expired when a
// job times out), and the write is attempted up to jobFinishAttempts times,
// jobFinishRetryPause apart. The worst case (about 32s) is far inside
// jobs.ReapSlack, so the reaper never races a runner that is still retrying;
// when every attempt fails, the reaper is what ends the job.
const (
	jobFinishTimeout    = 10 * time.Second
	jobFinishAttempts   = 3
	jobFinishRetryPause = time.Second
)

// JobReapInterval is how often RunJobReaper runs after its first pass at boot.
// A job is reaped at most this long after its deadline (jobs.ReapOverdue).
const JobReapInterval = time.Minute

// RunJobReaper fails abandoned jobs — each past its own deadline
// (jobs.Store.ReapOverdue) — and dispatches every agent's queued jobs
// (dispatchQueuedJobs), once immediately, then every interval until ctx ends.
// It does nothing with no job store. Started by internal/cmd/server.
//
// 🔴 THE PASS AT BOOT IS WHAT RUNS A JOB A CRASH LEFT QUEUED. Its goroutine
// died with the process; the row is the only thing left of it.
//
// 🔴 IT REPLACES A BOOT SWEEP THAT FAILED EVERY UNFINISHED JOB, which was wrong
// under a rolling update: the new pod boots while the old one still runs jobs,
// so the sweep failed live jobs (whose real result the old pod's conditional
// Finish then dropped), and a job the old pod accepted after the sweep was never
// failed by anything. A deadline is a fact about the job, not about which
// process is alive, so this pass is right from any pod at any time, and running
// it on every replica is duplicated work, not duplicated effect.
func (s *Server) RunJobReaper(ctx context.Context, interval time.Duration) {
	if s.ext.Jobs == nil {
		return
	}
	if interval <= 0 {
		interval = JobReapInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		s.reapJobsOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// reapJobsOnce is one reaper pass at the reaper's clock: it fails what is past
// its deadline, THEN dispatches what is queued (dispatchQueuedJobs) — in that
// order, so a job past its queue wait is failed rather than run, and an agent
// a dead process's running job held is free for its next job in the same pass.
func (s *Server) reapJobsOnce(ctx context.Context) {
	n, err := s.ext.Jobs.ReapOverdue(ctx, s.jobClock())
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Printf("jobs: reap overdue jobs: %v", err)
		}
	} else if n > 0 {
		s.logger.Printf("jobs: failed %d job(s) past their deadline with nothing running them (reason %q)", n, jobs.ReasonInterrupted)
	}
	s.pruneOwnJobs()
	s.dispatchQueuedJobs(ctx)
}

// jobTimeout is a job's timeout_s as a duration. jobSecond is a test seam (zero
// is a real second), so a timeout test does not have to sleep for one.
func (s *Server) jobTimeout(j jobs.Job) time.Duration {
	unit := s.jobSecond
	if unit <= 0 {
		unit = time.Second
	}
	return time.Duration(j.TimeoutSeconds) * unit
}

// runJob runs one job to its end and records the outcome. ctx carries the
// submitter's principal (or, for a job taken from the queue that no request of
// this process holds, its owner's: jobPrincipal) and no deadline. Its one
// caller is the agent's queue runner (drainJobsOnce).
func (s *Server) runJob(ctx context.Context, j jobs.Job) {
	// Deferred first, so it runs last: the job is this process's until its
	// outcome is recorded — or, on a stop before it started (below), until
	// FailOwnJobs fails it, when this process accepted it.
	keep := false
	defer func() {
		if !keep {
			s.ownJobs.drop(j.ID)
		}
	}()
	release := s.jobLanes.lock(j.AgentID)
	defer release()
	// hold: the started_at of this runner's last Start of the job (zero until
	// one succeeded). The runner holds the job from then until its outcome is
	// recorded, an account failover's re-queue included.
	//
	// 🔴 UNTIL THEN THE JOB IS THE TABLE'S, NOT THIS RUNNER'S: another server
	// may have started it since this one read it. Every outcome written before
	// Start is therefore FinishQueued, which changes nothing once the job has
	// started anywhere; an unconditional Finish there would end the winner's
	// running job and drop its real result. After Start, Finish names the hold,
	// so a job another server has started again since is not ours to end either.
	var hold time.Time
	finish := func(o jobs.Outcome) {
		pause := s.jobFinishBackoff
		if pause <= 0 {
			pause = jobFinishRetryPause
		}
		for attempt := 1; ; attempt++ {
			fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobFinishTimeout)
			var ok bool
			var err error
			if !hold.IsZero() {
				ok, err = s.ext.Jobs.Finish(fctx, j.ID, hold, o)
			} else {
				ok, err = s.ext.Jobs.FinishQueued(fctx, j.ID, o)
			}
			cancel()
			if err == nil {
				if !ok && !hold.IsZero() {
					// 🔴 THIS RUNNER'S OUTCOME IS LOST, and says so: the job ended
					// already (the reaper, a shutdown) or another server started it
					// again. Status and reason only, never the outcome's text.
					s.logger.Printf("jobs: %d: outcome %s/%s not recorded: this runner no longer holds the job "+
						"(another server started it again, or it already ended)", j.ID, o.Status, o.Reason)
				}
				return
			}
			if attempt >= jobFinishAttempts {
				s.logger.Printf("jobs: %d: could not record outcome %s/%s after %d attempts, the reaper will fail it "+
					"once it is past its deadline: %v", j.ID, o.Status, o.Reason, attempt, err)
				return
			}
			s.logger.Printf("jobs: %d: record outcome %s/%s (attempt %d of %d): %v", j.ID, o.Status, o.Reason,
				attempt, jobFinishAttempts, err)
			time.Sleep(pause)
		}
	}
	// A panic below would otherwise leave the row queued or running until the
	// reaper's deadline: record it as a failure now, then let it propagate to
	// safeGo, which logs it with the stack.
	defer func() {
		if rec := recover(); rec != nil {
			finish(jobs.Failed(jobs.ReasonInternal, "muster failed while running the job (a recovered panic)"))
			panic(rec)
		}
	}()
	// Re-read the agent: it may have been deleted, or moved to another Claude
	// account, while the job waited for its lane.
	a, err := s.ext.Agents.Get(ctx, j.AgentID)
	if err != nil {
		finish(jobs.Failed(jobs.ReasonAgentUnavailable, fmt.Sprintf("agent %q could not be loaded: %v", j.Agent, err)))
		return
	}
	// 🔴 A WORKER THIS PROCESS JUST MOVED TO ANOTHER ACCOUNT IS RESTARTING ITS
	// POD (a pool submission's failover, or another job's): its row reads
	// running at once, so a job placed on it must wait for the replacement pod
	// rather than send its turn into the restart, which would fail it with an
	// error that is not an account failure, and so is never re-queued.
	if s.ext.AccountFailover != nil {
		if r, ok := s.ext.AccountFailover.Rebinding(a.ID); ok && r.To == a.CCAccount {
			if err := s.ext.AccountFailover.AwaitRebound(ctx, r); err != nil {
				s.logger.Printf("jobs: %d: %v", j.ID, err)
				finish(jobs.Failed(jobs.ReasonAgentUnavailable, fmt.Sprintf("agent %q was moved to Claude account %q and its "+
					"restarted instance was not ready in time", a.Name, a.CCAccount)))
				return
			}
		}
	}
	sess, err := s.jobSession(ctx, a, j.Model)
	if err != nil {
		s.logger.Printf("jobs: %d: open a chat session on %q: %v", j.ID, a.Name, err)
		finish(jobs.Failed(jobs.ReasonInternal, "could not open a chat session on the agent"))
		return
	}
	// A stopping server starts nothing (StopJobs). A job it accepted stays
	// registered, for FailOwnJobs to fail as before; one it took from the
	// queue is left queued for another server.
	if s.jobsStopping.Load() {
		keep = s.ownJobs.accepted(j.ID)
		return
	}
	// Marked BEFORE the row moves, so a shutdown racing the move reports the
	// cautious "the agent may have done the work", never "nothing was sent".
	s.ownJobs.markStarted(j.ID)
	startedAt, started, err := s.ext.Jobs.Start(ctx, j.ID, a.CCAccount, sess.ID)
	if err != nil {
		s.logger.Printf("jobs: %d: start: %v", j.ID, err)
		finish(jobs.Failed(jobs.ReasonInternal, "could not mark the job running"))
		return
	}
	if !started {
		// Not queued any more: something else already finished it.
		return
	}
	hold = startedAt
	s.ownJobs.markHeld(j.ID, hold)
	for {
		jctx, cancel := context.WithTimeout(ctx, s.jobTimeout(j))
		o := s.runJobTurn(jctx, a, sess, j)
		cancel()
		// 🔴 AN ACCOUNT FAILOVER RE-QUEUES THE JOB ON THE SAME WORKER (failoverJob):
		// the worker was moved to another Claude account and its pod restarted,
		// so the job runs again there, with a fresh timeout, instead of failing
		// rate_limited. At most once per account the job failed on.
		next, again := s.failoverJob(ctx, j, a, o)
		if !again {
			finish(o)
			return
		}
		a = next
		startedAt, started, err := s.ext.Jobs.Start(ctx, j.ID, a.CCAccount, sess.ID)
		if err != nil {
			s.logger.Printf("jobs: %d: start again after an account failover: %v", j.ID, err)
			finish(jobs.Failed(jobs.ReasonInternal, "could not mark the job running again after its agent's account failover"))
			return
		}
		if !started {
			return
		}
		hold = startedAt
		s.ownJobs.markHeld(j.ID, hold)
	}
}

// jobSession opens the chat session a job's turn runs in: a new one per job, on
// the claude-code runtime where the store supports explicit runtimes, so ccd
// runs it in a Claude Code session of its own rather than the agent's primary
// conversation. The prompt and reply are stored in it like any other turn, so
// the job is readable on the agent's page.
//
// model ("" = the CLI's default) is the session's, so the turn's route carries
// it as agents.HeaderCCModel (withSessionRoute) and ccd starts THIS session's
// CLI with --model; no other session of the agent is touched.
func (s *Server) jobSession(ctx context.Context, a agents.Agent, model string) (agents.ChatSession, error) {
	if st, ok := s.sessionRuntimeStore(); ok {
		return st.CreateSessionOn(ctx, a.ID, a.Name, agents.SessionRuntimeClaudeCode, model)
	}
	return s.ext.Agents.CreateSession(ctx, a.ID, a.Name)
}

// runJobTurn is the job's work under its deadline: the worktree, the turn, the
// result read-back — and, for a sha job, the worktree's removal after all of
// them, whatever the outcome (a panic included: the deferred removal runs as
// it unwinds).
func (s *Server) runJobTurn(ctx context.Context, a agents.Agent, sess agents.ChatSession, j jobs.Job) (o jobs.Outcome) {
	expired := func() bool { return errors.Is(ctx.Err(), context.DeadlineExceeded) }
	turnCtx := withSessionRoute(ctx, a, sess)
	// worktree is the job whose worktree the result is read from: 0 for a job
	// without a sha, which runs in the agent's working directory.
	var worktree int64
	// echo is the working directory ccd says the turn's CLI used
	// (agents.HeaderCCWorkdirUsed), for a sha job.
	var echo workdirEcho
	// 🔴 A model JOB MUST BE ANSWERED FROM A SESSION CLI OF ITS OWN. ccd sends
	// agents.HeaderCCWorkdirUsed only from such a CLI (a "lane", started with
	// the job's --model); a ccd from before lanes ignores the session and model
	// headers and answers from the agent's primary CLI, on that CLI's model,
	// without it. So the echo is recorded for every model job, and its absence
	// fails the job below (model_unconfirmed).
	if j.Model != "" {
		turnCtx = withTurnEcho(turnCtx, &echo)
	}
	// 🔴 A sha JOB OR A model JOB ONLY IN A SESSION OF ITS OWN. A turn with no
	// explicit Claude Code session goes to the agent's primary CLI, which works
	// in the agent's checkout — exactly where a commit's own configuration must
	// not run — and which a job's model must never reach (the model travels as
	// the job session's, jobSession). A job with neither still runs there, as
	// it always has.
	if (j.SHA != "" || j.Model != "") && sess.Runtime != agents.SessionRuntimeClaudeCode {
		return jobs.Failed(jobs.ReasonInternal, JobNoOwnSessionError)
	}
	if j.SHA != "" {
		// Registered BEFORE the worktree is made, so a half-made one goes too.
		defer func() { o = s.removeJobWorktree(ctx, a, j, o) }()
		dir, err := s.ext.JobWorkspace.PrepareJobWorktree(ctx, a, j.ID, j.Repo, j.PR, j.SHA, j.ConfigRef, j.BaseSHA)
		if err != nil {
			if expired() {
				return jobs.TimedOut("the job's timeout elapsed while creating its worktree at " + j.SHA + ": " + err.Error())
			}
			return jobs.Failed(jobs.ReasonCheckoutFailed, err.Error())
		}
		worktree = j.ID
		turnCtx = withJobWorkdir(turnCtx, dir, &echo)
	}
	// The transcript writes outlive the deadline: a timed-out job's prompt
	// still belongs in the session it was sent to.
	store := context.WithoutCancel(ctx)
	_, _ = s.ext.Agents.AddChatMessage(store, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "user", Content: j.Prompt})
	// Held open for the outcome watchdog while it runs (a long job is working,
	// not silent), and judged as nothing: a job's reply is its result.
	var reply string
	sentAt := time.Now()
	for retry := 0; ; retry++ {
		var err error
		began := s.now()
		reply, err = func() (string, error) {
			defer s.OutcomeHold(a)()
			return s.ext.Gateway.Chat(turnCtx, a, sess.SessionKey, j.Prompt, nil)
		}()
		// A job is a chief turn that never passes the chief turn recorder:
		// its answer is the chief's recovery all the same (chiefTurnAnswered).
		if err == nil {
			s.jobChiefAnswered(store, a, began, reply)
		}
		if reply != "" {
			_, _ = s.ext.Agents.AddChatMessage(store, agents.ChatMessage{AgentID: a.ID, SessionID: sess.ID, Role: "assistant", Content: reply})
		}
		o = jobs.Classify(reply, err, expired())
		if agentgateway.Unsent(err) == agentgateway.UnsentNotReady && time.Since(sentAt) < orDuration(s.jobNotReadyWait, JobNotReadyWait) &&
			waitOut(ctx, orDuration(s.jobNotReadyPoll, JobNotReadyPoll)) {
			s.logger.Printf("jobs: %d: %s's session was not ready and nothing was typed; sending the job's turn again: %s", j.ID, a.Name, o.Error)
			retry-- // not one of the rate limit's retries
			continue
		}
		if !transientRateLimit(o) || retry >= JobRateLimitRetries || !s.waitJobRateLimit(ctx, retry) {
			break
		}
		s.logger.Printf("jobs: %d: a transient rate limit on %s (account %s), sent again on the same account (retry %d of %d): %s",
			j.ID, a.Name, a.CCAccount, retry+1, JobRateLimitRetries, o.Error)
	}
	if o.Status != jobs.StatusSucceeded {
		return o
	}
	// 🔴 A RESULT FROM ANOTHER TREE IS NOT THE JOB'S RESULT. A ccd from before
	// job worktrees ignores the workdir header and runs the turn in the agent's
	// own checkout, answering as if nothing were wrong; only its echo (absent
	// there) tells the two apart.
	if worktree != 0 {
		if used, ok := echo.get(); !ok || used != echo.want {
			got := "no " + agents.HeaderCCWorkdirUsed
			if ok {
				got = fmt.Sprintf("%s %q", agents.HeaderCCWorkdirUsed, used)
			}
			return jobs.Failed(jobs.ReasonWorkdirUnconfirmed, fmt.Sprintf("the agent's runtime did not confirm it ran the "+
				"turn in the job's worktree %s (it answered with %s): its image is too old for sha jobs, so the turn's "+
				"output was discarded; update the agent's image", echo.want, got))
		}
	}
	if j.Model != "" {
		if _, ok := echo.get(); !ok {
			return jobs.Failed(jobs.ReasonModelUnconfirmed, JobModelUnconfirmedError)
		}
	}
	if j.ResultPath != "" {
		o = s.readJobResult(ctx, a, worktree, j)
		if worktree != 0 {
			// The file goes with the worktree (removeJobWorktree, deferred).
			return o
		}
		return s.removeJobResultFile(ctx, a, j, o)
	}
	if strings.TrimSpace(reply) == "" {
		return jobs.Failed(jobs.ReasonEmptyReply, "the agent's turn ended with no reply text and the job named no result_path")
	}
	return o
}

// A job's turn refused `not_ready` is sent again: the refusal is ccd's typed
// one, given BEFORE it types anything (agentgateway.Unsent), so the job cannot
// run twice. A session that is starting, or whose CLI ccd is restarting because
// it never connected to muster's tools (cmd/ccd toolgate.go), is ready within
// seconds. Every JobNotReadyPoll until JobNotReadyWait after the first send, or
// the job's own timeout; then the job fails not_ready.
const (
	JobNotReadyWait = 3 * time.Minute
	JobNotReadyPoll = 5 * time.Second
)

// orDuration is d, or def when d is not set.
func orDuration(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

// waitOut waits d out; false when ctx ended first.
func waitOut(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// A job's turn that fails with a TRANSIENT rate limit — rate_limited that is
// not the account's usage limit (jobs.Outcome.AccountFailure empty: no
// usage_limit mark, not the limit menu's 409) — is sent again on the SAME
// account up to JobRateLimitRetries times, waiting JobRateLimitBackoff before
// the first retry and twice as long before each next one (30s, then 60s:
// the officer chat runner's base, chatBackoffBase). It never marks the account
// and never fails the worker over (the gateway marks nothing for it, and
// failoverJob keys on AccountFailure). After the last retry, or when the job's
// timeout ends a wait, the job fails rate_limited as before.
//
// A usage limit is not retried here: failoverJob moves the worker instead.
const (
	JobRateLimitRetries = 2
	JobRateLimitBackoff = 30 * time.Second
)

// transientRateLimit reports whether o is a failed turn's transient rate
// limit (see JobRateLimitRetries): ccpool.AccountFailure, through
// o.AccountFailure, already decided it is not the account's usage limit.
func transientRateLimit(o jobs.Outcome) bool {
	return o.Status == jobs.StatusFailed && o.Reason == ccpool.FailureRateLimited && o.AccountFailure == ""
}

// waitJobRateLimit waits out the backoff before retry+1 of a job's turn after a
// transient rate limit, and reports false when ctx (the job's timeout) ended
// first.
func (s *Server) waitJobRateLimit(ctx context.Context, retry int) bool {
	return waitOut(ctx, orDuration(s.jobRateLimitBackoff, JobRateLimitBackoff)<<retry)
}

// JobModelUnconfirmedError is a model job's error when its turn's answer did
// not come from a session CLI of the job's own (no agents.HeaderCCWorkdirUsed).
const JobModelUnconfirmedError = "the agent's runtime did not confirm it ran the turn in a Claude Code session of " +
	"the job's own (no " + agents.HeaderCCWorkdirUsed + "), so it may have run in the agent's own session on that " +
	"session's model; the turn's output was discarded; update the agent's image"

// JobNoOwnSessionError is a sha or model job's error when the chat store
// cannot open a Claude Code session of the job's own
// (agents.SessionRuntimeStore).
const JobNoOwnSessionError = "this deployment's chat store cannot open a Claude Code session of the job's own, " +
	"so the turn could not be kept out of the agent's checkout and session; nothing was run"

// workdirEcho records the working directory ccd answered with for a turn.
type workdirEcho struct {
	want string
	mu   sync.Mutex
	used string
	seen bool
}

func (e *workdirEcho) record(h http.Header) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if v := h.Values(agents.HeaderCCWorkdirUsed); len(v) == 1 {
		e.used, e.seen = v[0], true
	}
}

func (e *workdirEcho) get() (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.used, e.seen
}

// withJobWorkdir is ctx with the turn's route also naming dir as the working
// directory of the session's CLI (agents.HeaderCCWorkdir), and recording into
// echo the directory ccd answers it used (agents.HeaderCCWorkdirUsed).
func withJobWorkdir(ctx context.Context, dir string, echo *workdirEcho) context.Context {
	r, _ := agents.TurnRouteFrom(ctx)
	h := r.Header.Clone()
	if h == nil {
		h = http.Header{}
	}
	h.Set(agents.HeaderCCWorkdir, dir)
	r.Header = h
	echo.want = dir
	r.OnResponse = echo.record
	return agents.WithTurnRoute(ctx, r)
}

// withTurnEcho is ctx with the turn's route recording into echo the directory
// ccd answers its session CLI used (agents.HeaderCCWorkdirUsed), naming none.
func withTurnEcho(ctx context.Context, echo *workdirEcho) context.Context {
	r, _ := agents.TurnRouteFrom(ctx)
	r.OnResponse = echo.record
	return agents.WithTurnRoute(ctx, r)
}

// jobWorktreeRemoveTimeout bounds the removal of a job's worktree, on a context
// detached from the job's own (which has expired when the job timed out).
const jobWorktreeRemoveTimeout = 30 * time.Second

// removeJobWorktree removes job j's worktree and returns o, noting in its error
// a worktree that could not be removed, without changing its status.
func (s *Server) removeJobWorktree(ctx context.Context, a agents.Agent, j jobs.Job, o jobs.Outcome) jobs.Outcome {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobWorktreeRemoveTimeout)
	defer cancel()
	if err := s.ext.JobWorkspace.RemoveJobWorktree(rctx, a, j.ID); err != nil {
		s.logger.Printf("jobs: %d: remove the job's worktree: %v", j.ID, err)
		note := JobWorktreeRemoveFailedPrefix + err.Error()
		if o.Error != "" {
			o.Error += "; " + note
		} else {
			o.Error = note
		}
	}
	s.sweepJobWorktrees(ctx, a, j)
	return o
}

// sweepJobWorktrees removes the worktrees and refs earlier jobs of a left
// behind (JobWorktreeSweeper.SweepJobWorktrees), logging what went.
//
// 🔴 WHY HERE: a job's own removal is a deferred call in the server running
// it, so a server that stops or crashes mid-turn leaves that job's worktree
// and refs for ever. This runs while j still reads `running`, and the job store
// starts no other job of a on any server until it is finished (Heads), so every
// other worktree is an orphan. (A turn the reaper failed may still be running
// in ccd in its worktree; its output is discarded either way.) It does not
// change j's outcome.
//
// 🔴 AND ONLY WHILE THAT HOLDS, SO IT IS CHECKED, NOT ASSUMED. Two ways j stops
// reading running while this runner is still alive, each letting another
// server start the agent's NEXT job, whose worktree and refs a sweep would
// then delete under it:
//   - a graceful shutdown: StopJobs, then FailOwnJobs fails j while its turn
//     unwinds — so a stopping server never sweeps;
//   - the reaper failing j past its deadline — so j is re-read, and swept for
//     only while it still reads running. (Between that read and the sweep is a
//     window of one store round trip; a server ending j inside it is the
//     shutdown case, already excluded.)
func (s *Server) sweepJobWorktrees(ctx context.Context, a agents.Agent, j jobs.Job) {
	h, ok := s.ext.JobWorkspace.(JobWorktreeSweeper)
	if !ok || s.jobsStopping.Load() || s.ext.Jobs == nil {
		return
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobWorktreeSweepTimeout)
	defer cancel()
	if cur, err := s.ext.Jobs.Get(rctx, j.ID); err != nil || cur.Status != jobs.StatusRunning {
		if err != nil {
			s.logger.Printf("jobs: %d: not sweeping the job worktrees of %q: the job could not be re-read: %v", j.ID, a.Name, err)
		}
		return
	}
	gone, err := h.SweepJobWorktrees(rctx, a)
	if len(gone) > 0 {
		s.logger.Printf("jobs: %d: swept what earlier jobs of %q left: %s", j.ID, a.Name, strings.Join(gone, "; "))
	}
	if err != nil {
		s.logger.Printf("jobs: %d: sweep the job worktrees of %q: %v", j.ID, a.Name, err)
	}
}

// jobWorktreeSweepTimeout bounds the sweep: removing a few left-behind
// worktrees of a large checkout takes longer than one job's removal.
const jobWorktreeSweepTimeout = 2 * time.Minute

// JobWorktreeRemoveFailedPrefix opens the note a job's error carries when its
// worktree could not be removed.
const JobWorktreeRemoveFailedPrefix = "could not remove the job's worktree: "

// readJobResult is the outcome of reading a job's result_path back, from job
// worktree's worktree (0: the agent's working directory).
func (s *Server) readJobResult(ctx context.Context, a agents.Agent, worktree int64, j jobs.Job) jobs.Outcome {
	data, err := s.ext.JobWorkspace.ReadWorkspaceFile(ctx, a, worktree, j.ResultPath, jobs.MaxResultBytes)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return jobs.TimedOut("the job's timeout elapsed while reading " + j.ResultPath + ": " + err.Error())
		}
		return jobs.Failed(jobs.ReasonResultReadFailed, err.Error())
	}
	if !utf8.Valid(data) {
		return jobs.Failed(jobs.ReasonResultReadFailed, j.ResultPath+" is not UTF-8 text, so it cannot be returned verbatim")
	}
	return jobs.Outcome{Status: jobs.StatusSucceeded, Result: string(data)}
}

// jobResultRemoveTimeout bounds the delete of a job's result file, on a context
// detached from the job's own, so the delete does not depend on how much of the
// job's deadline the read left.
const jobResultRemoveTimeout = 10 * time.Second

// removeJobResultFile deletes the result_path file of a job WITHOUT a sha (its
// turn ran in the agent's own working directory) when — and only when — it was
// read successfully (o succeeded) and the repository does not track it, and
// returns o, noting in its error a file left behind, without changing its
// status. A sha job's file goes with its worktree (removeJobWorktree).
//
// 🔴 WHY THE FILE IS DELETED: left in the agent's working directory, it would
// be there for the next job naming the same result_path, and a turn of that
// job that wrote none would return THIS job's output as its own. After a
// successful read its content is in the job's result, byte for byte, so
// removing it hides nothing.
//
// 🔴 AND WHY ONLY THEN: after a failed read (over the limit, not UTF-8, gone)
// the file is the only copy of the agent's output, so it stays. A TRACKED file
// (result_path naming e.g. CHANGELOG.md) is part of the repository: deleting it
// would itself dirty the tree, so it stays too, with a note.
func (s *Server) removeJobResultFile(ctx context.Context, a agents.Agent, j jobs.Job, o jobs.Outcome) jobs.Outcome {
	if o.Status != jobs.StatusSucceeded {
		return o
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobResultRemoveTimeout)
	defer cancel()
	removed, err := s.ext.JobWorkspace.RemoveUntrackedWorkspaceFile(rctx, a, j.ResultPath)
	var note string
	switch {
	case err != nil:
		s.logger.Printf("jobs: %d: remove result file %s: %v", j.ID, j.ResultPath, err)
		note = JobResultRemoveFailedPrefix + j.ResultPath + " (a later job on this agent naming the same result_path " +
			"could return it if its own turn writes none): " + err.Error()
	case !removed:
		note = JobResultTrackedNotePrefix + j.ResultPath + " is tracked by the repository, so it was left in place, " +
			"as the turn left it, in the agent's checkout"
	default:
		return o
	}
	if o.Error != "" {
		o.Error += "; " + note
	} else {
		o.Error = note
	}
	return o
}

// JobResultRemoveFailedPrefix opens the note a job's error carries when its
// result file could not be deleted.
const JobResultRemoveFailedPrefix = "could not delete the result file "

// JobResultTrackedNotePrefix opens the note a job's error carries when its
// result file is tracked by the repository and so was not deleted.
const JobResultTrackedNotePrefix = "the result file "
