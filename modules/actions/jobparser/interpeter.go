// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package jobparser

import (
	"github.com/hanzoai/act/exprparser"
	"github.com/hanzoai/act/model"
	"go.yaml.in/yaml/v4"
)

// NewInterpeter returns an interpeter used in the server,
// need github, needs, strategy, matrix, inputs context only,
// see https://docs.github.com/en/actions/learn-github-actions/contexts#context-availability
func NewInterpeter(
	jobID string,
	job *model.Job,
	matrix map[string]any,
	gitCtx *model.GithubContext,
	results map[string]*JobResult,
	vars map[string]string,
	inputs map[string]any,
) exprparser.Interpreter {
	strategy := make(map[string]any)
	if job.Strategy != nil {
		strategy["fail-fast"] = job.Strategy.FailFast
		strategy["max-parallel"] = job.Strategy.MaxParallel
	}

	run := &model.Run{
		Workflow: &model.Workflow{
			Jobs: map[string]*model.Job{},
		},
		JobID: jobID,
	}
	for id, result := range results {
		need := yaml.Node{}
		_ = need.Encode(result.Needs)
		run.Workflow.Jobs[id] = &model.Job{
			RawNeeds: need,
			Result:   result.Result,
			Outputs:  result.Outputs,
		}
	}

	jobs := run.Workflow.Jobs
	closeNeeds(jobs, jobID)
	jobNeeds := run.Job().Needs()

	using := map[string]exprparser.Needs{}
	for _, need := range jobNeeds {
		if v, ok := jobs[need]; ok {
			using[need] = exprparser.Needs{
				Outputs: v.Outputs,
				Result:  v.Result,
			}
		}
	}

	ee := &exprparser.EvaluationEnvironment{
		Github:   gitCtx,
		Env:      nil, // no need
		Job:      &model.JobContext{Status: needsStatus(jobs, jobNeeds)},
		Steps:    nil, // no need
		Runner:   nil, // no need
		Secrets:  nil, // no need
		Strategy: strategy,
		Matrix:   matrix,
		Needs:    using,
		Inputs:   inputs,
		Vars:     vars,
	}

	config := exprparser.Config{
		Run:        run,
		WorkingDir: "", // WorkingDir is used for  the function hashFiles, but it's not needed in the server
		Context:    "job",
	}

	return exprparser.NewInterpeter(ee, config)
}

// needsStatus is the job status a job-level `if:` sees: what its needs finished
// as, since the job itself has not run. cancelled() reads it, and a cancelled
// need outranks a failed one.
func needsStatus(jobs map[string]*model.Job, needs []string) string {
	status := "success"
	for _, need := range needs {
		switch jobs[need].Result {
		case "cancelled":
			return "cancelled"
		case "failure":
			status = "failure"
		}
	}
	return status
}

// closeNeeds gives every job reachable through `needs` from jobID an entry in
// jobs. success() and failure() walk that graph, and a need with no result
// behind it counts as neither succeeded nor failed.
func closeNeeds(jobs map[string]*model.Job, jobID string) {
	seen := map[string]bool{}
	next := []string{jobID}
	for len(next) > 0 {
		id := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if jobs[id] == nil {
			jobs[id] = &model.Job{}
		}
		next = append(next, jobs[id].Needs()...)
	}
}

// JobResult is the minimum requirement of job results for Interpeter
type JobResult struct {
	Needs   []string
	Result  string
	Outputs map[string]string
}
