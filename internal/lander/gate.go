package lander

import (
	"context"
	"fmt"
	"strings"

	"github.com/ZacxDev/muster/internal/officership"
)

// The gate: what CI said about one exact commit (docs/design/lander.md, "The
// gate").
//
// 🔴 IT DOES NOT READ COMMIT STATUSES OR LOOSE CHECK RUNS, which is why it is
// not officership's checksGreen: a commit status can be written by anyone who
// can push, under any name, and the agents here share the owner's sign-in.
// It reads one workflow run and that run's own jobs.

type gateState int

const (
	gatePending gateState = iota
	gateGreen
	gateRed
	// gateUnclear: finished, and neither yes nor no.
	gateUnclear
)

type gate struct {
	state  gateState
	run    officership.WorkflowRun
	failed []officership.WorkflowJob
	detail string
}

func (g gate) failedNames() []string {
	var out []string
	for _, j := range g.failed {
		out = append(out, j.Name)
	}
	return out
}

// gate reads the configured workflow's newest run for sha, started by event on
// branch. Green is a run that completed with success, holding every required
// job with conclusion success. No run yet is pending; an unreadable answer is
// an error.
func (p *pass) gate(ctx context.Context, sha, event, branch string) (gate, error) {
	if sha == "" || branch == "" {
		return gate{}, fmt.Errorf("no commit or branch to read the tests of")
	}
	runs, err := p.GH.WorkflowRuns(ctx, p.Cfg.Workflow, sha, event)
	if err != nil {
		return gate{}, err
	}
	var g gate
	for _, r := range runs { // newest first
		if r.Branch == branch && r.SHA == sha && r.Event == event && r.Path == p.Cfg.Workflow {
			g.run = r
			break
		}
	}
	if g.run.ID == 0 || g.run.Status != "completed" {
		return g, nil
	}
	jobs, err := p.GH.RunJobs(ctx, g.run.ID)
	if err != nil {
		return gate{}, err
	}
	for _, j := range jobs {
		if j.Conclusion == "failure" || j.Conclusion == "timed_out" {
			g.failed = append(g.failed, j)
		}
	}
	switch g.run.Conclusion {
	case "success":
		if why := missingJobs(p.Cfg.RequiredJobs, jobs); why != "" {
			g.state, g.detail = gateUnclear, why
			return g, nil
		}
		g.state = gateGreen
	case "failure", "timed_out":
		if len(g.failed) == 0 {
			g.state, g.detail = gateUnclear, "its tests failed, but no failed test is listed"
			return g, nil
		}
		g.state = gateRed
	default:
		g.state, g.detail = gateUnclear, "its tests ended as "+clean(g.run.Conclusion, 40)
	}
	return g, nil
}

// missingJobs is which required jobs did not succeed, "" for none.
// 🔴 SKIPPED IS NOT SUCCESS: GitHub calls a run whose required job was skipped
// a success.
func missingJobs(required []string, jobs []officership.WorkflowJob) string {
	var bad []string
	for _, want := range required {
		state := "missing"
		for _, j := range jobs {
			if j.Name != want {
				continue
			}
			if j.Status == "completed" && j.Conclusion == "success" && state != "bad" {
				state = "ok"
			} else {
				state = "bad"
			}
		}
		if state != "ok" {
			bad = append(bad, want)
		}
	}
	if len(bad) == 0 {
		return ""
	}
	return "a required test was skipped or is missing: " + strings.Join(bad, ", ")
}
