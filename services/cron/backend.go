// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

// Scheduling belongs to Hanzo Tasks, and this file is the only place that
// knows it.
//
// What stood here was a second async system: gocron driving thirty jobs in
// process, each wrapped by hand in a global lock, a panic recover, and its own
// bookkeeping. Every one of those is something Tasks already does, and doing it
// twice is how the two versions drift.
//
// The cost of the second system was measured rather than argued. One schedule
// naming a reusable workflow this instance does not host held 108 of the 116
// specs below it overdue across 60 repositories — for eleven days, unnoticed,
// because a ticker loop has no failure surface. Under Tasks that run fails on
// its own, retries under its policy, and lands in
// `tasks_workflow_runs_failed_total` where it pages.
//
// The declaration surface does not move. `RegisterTaskFatal(name, config, fn)`
// still says what a job is and when it runs; the thirty callers are untouched.
// Only the thing that fires them changed.
package cron

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/log"

	"github.com/hanzoai/tasks/pkg/sdk/client"
	"github.com/hanzoai/tasks/pkg/sdk/worker"
	"github.com/hanzoai/tasks/pkg/sdk/workflow"
)

const (
	// One queue for every cron job this server owns. They are the same kind of
	// work — short, periodic, in-process — and splitting them would buy a
	// dimension nobody queries.
	taskQueue = "hanzo-git-cron"

	// One workflow type, dispatched by job name. Thirty registrations would be
	// thirty copies of the same three lines, free to drift; the name is data,
	// so it travels as data.
	workflowType = "GitCronJob"
)

var (
	backendOnce  sync.Once
	tasksBackend *backend
	stopWatch    context.CancelFunc
)

// tasksAddress is where tasksd listens. TASKS_ADDR is the name the Tasks
// contract gives it; HANZO_TASKS_HOSTPORT is the name the forge's deployment
// sets (universe charts/app/values/hanzo/hanzo-git.yaml), and is read when the
// contract's is unset, so the image schedules under either.
//
// Empty is in-process mode by the contract's own definition: a test binary and
// a laptop keep their jobs registered and hand-runnable, and nothing dials out.
func tasksAddress() string {
	if addr := os.Getenv("TASKS_ADDR"); addr != "" {
		return addr
	}
	return os.Getenv("HANZO_TASKS_HOSTPORT")
}

// tasksNamespace is the IAM org, 1:1, which the contract calls non-negotiable.
// This server belongs to `hanzo`; TASKS_NAMESPACE (or the deployment's
// HANZO_TASKS_NAMESPACE) exists for a cluster that runs it under another org
// rather than to make the mapping optional.
func tasksNamespace() string {
	if ns := os.Getenv("TASKS_NAMESPACE"); ns != "" {
		return ns
	}
	if ns := os.Getenv("HANZO_TASKS_NAMESPACE"); ns != "" {
		return ns
	}
	return "hanzo"
}

// GitCronJobWorkflow is what every schedule fires. It carries the job's name
// and nothing else — the work itself is an activity, so a panic inside it is
// caught, counted as an attempt, and retried by the server rather than
// swallowed by a recover() we maintain.
func GitCronJobWorkflow(ctx workflow.Context, name string) error {
	return workflow.ExecuteActivity(ctx, RunCronJobActivity, name).Get(ctx, nil)
}

// RunCronJobActivity executes one registered job in this process.
//
// It calls the job function directly. The lock, the recover and the run
// counter that used to wrap this are gone: a schedule does not overlap itself,
// an activity panic is the server's to catch, and the count lives in the
// visibility store where it can be queried rather than in a mutex-guarded int
// that dies with the pod.
func RunCronJobActivity(ctx context.Context, name string) error {
	task := GetTask(name)
	if task == nil {
		// A schedule naming a job this build does not register. Fail the run
		// rather than the scan — that distinction is the whole reason this
		// file exists.
		return fmt.Errorf("cron: no job registered under %q", name)
	}
	return task.fun(ctx, &user_model.User{ID: -1, Name: "(Cron)"}, task.GetConfig())
}

// probeTimeout bounds one health probe. A connection that does not answer in
// this time is treated as gone: that is how a half-open one is noticed.
const probeTimeout = 10 * time.Second

// backend is this server's one connection to Hanzo Tasks: the client, the
// worker serving taskQueue on it, and the schedules declared through it.
//
// tasksd keeps a worker's subscriptions only while the connection that made
// them lives, and the SDK neither redials a dropped peer nor subscribes again:
// luxfi/zap reports no disconnect for it to act on. Measured: the forge's peer
// dropped once, fourteen hours after boot, and no cron job ran again until the
// pod restarted. So watch asks the server for its health on a period, and when
// no answer comes it builds all three again: a new client, a new worker
// subscribed on it, every schedule declared again (CreateSchedule takes them
// by id). The same loop connects a server that was unreachable at boot.
type backend struct {
	addr  string // for the log
	dial  func() (client.Client, error)
	probe time.Duration // between health probes of a live connection
	retry time.Duration // first wait after a failed connect, doubled to retryCap

	mu     sync.Mutex
	client client.Client
	worker worker.Worker
}

// retryCap is the longest wait between attempts to reach a server that is down.
const retryCap = time.Minute

// connect builds a client and a worker serving the one workflow on it, then
// declares every registered job. It recovers a panic from the SDK: a scheduler
// that cannot start is a degraded git server, one that panics is no server.
func (b *backend) connect() (err error) {
	var cli client.Client
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
			if cli != nil {
				cli.Close()
			}
		}
	}()

	cli, err = b.dial()
	if err != nil {
		return err
	}
	wk := worker.New(cli, taskQueue, worker.Options{})
	wk.RegisterWorkflowWithOptions(GitCronJobWorkflow, worker.RegisterWorkflowOptions{Name: workflowType})
	wk.RegisterActivity(RunCronJobActivity)
	if err := wk.Start(); err != nil {
		cli.Close()
		return fmt.Errorf("start worker: %w", err)
	}

	b.mu.Lock()
	b.client, b.worker = cli, wk
	b.mu.Unlock()
	b.declareAll()
	return nil
}

// current is the live client, or nil.
func (b *backend) current() client.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.client
}

// alive reports whether the server answers a health probe on the connection.
func (b *backend) alive(ctx context.Context) bool {
	cli := b.current()
	if cli == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	_, err := cli.CheckHealth(ctx, nil)
	return err == nil
}

// watch keeps the connection: a probe every period while it answers, and a
// rebuild when it does not, retried with a doubling wait until one holds.
func (b *backend) watch(ctx context.Context) {
	failed := 0
	if b.current() == nil {
		failed = 1 // the connect at boot did not hold
	}
	for {
		wait := b.probe
		if failed > 0 {
			wait = min(b.retry<<min(failed-1, 8), retryCap)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}

		if b.alive(ctx) {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		if failed == 0 {
			log.Warn("cron: Hanzo Tasks at %s stopped answering; reconnecting", b.addr)
		}
		b.stop(false)
		if err := b.connect(); err != nil {
			failed++
			log.Error("cron: cannot reach Hanzo Tasks at %s: %v", b.addr, err)
			continue
		}
		if ctx.Err() != nil {
			b.stop(false) // shut down while connecting
			return
		}
		failed = 0
		log.Info("cron: serving %s on queue %s at %s again", workflowType, taskQueue, b.addr)
	}
}

// stop takes the connection down. The client closes first, so the worker's
// unsubscribe fails at once instead of waiting on a connection that answers
// nothing; tasksd drops a subscription it can no longer deliver to. Stop then
// waits for a job in flight, which a reconnect must not wait for.
func (b *backend) stop(wait bool) {
	b.mu.Lock()
	cli, wk := b.client, b.worker
	b.client, b.worker = nil, nil
	b.mu.Unlock()

	if cli != nil {
		cli.Close()
	}
	if wk == nil {
		return
	}
	if wait {
		wk.Stop()
	} else {
		go wk.Stop()
	}
}

// declare tells Tasks when one job runs: as the job registers, and again for
// every job after each connect.
func (b *backend) declare(t *Task) {
	spec := t.config.GetSchedule()
	cli := b.current()
	if spec == "" || cli == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := cli.CreateSchedule(ctx, scheduleOptionsFor(t)); err != nil {
		log.Error("cron: cannot schedule %q (%s): %v", t.Name, spec, err)
	}
}

// declareAll declares every enabled job, read under the registry lock so a job
// registering meanwhile is declared either here or by its own registration.
func (b *backend) declareAll() {
	lock.Lock()
	enabled := make([]*Task, 0, len(tasks))
	for _, t := range tasks {
		if t.IsEnabled() {
			enabled = append(enabled, t)
		}
	}
	lock.Unlock()
	for _, t := range enabled {
		b.declare(t)
	}
}

// startBackend connects to Tasks and keeps the connection. Idempotent, and a
// failure to reach Tasks is logged rather than fatal: a git server that cannot
// schedule is still a git server, and refusing to boot over it would turn a
// degraded cron into an outage. The watch goroutine connects it later.
func startBackend() {
	backendOnce.Do(func() {
		addr := tasksAddress()
		if addr == "" {
			log.Info("cron: TASKS_ADDR and HANZO_TASKS_HOSTPORT are unset — jobs are registered but nothing will fire them")
			return
		}
		ns := tasksNamespace()
		b := &backend{
			addr: addr,
			dial: func() (client.Client, error) {
				return client.Dial(client.Options{HostPort: addr, Namespace: ns})
			},
			probe: 30 * time.Second,
			retry: time.Second,
		}
		if err := b.connect(); err != nil {
			log.Error("cron: cannot reach Hanzo Tasks at %s: %v; retrying", addr, err)
		} else {
			log.Info("cron: serving %s on queue %s in namespace %s", workflowType, taskQueue, ns)
		}
		ctx, cancel := context.WithCancel(context.Background())
		tasksBackend, stopWatch = b, cancel
		go b.watch(ctx)
	})
}

// scheduleTask declares one job's cadence to Tasks. Called once per registered
// job; a job registered while Tasks is unreachable is declared on connect.
func scheduleTask(t *Task) {
	if tasksBackend != nil {
		tasksBackend.declare(t)
	}
}

// scheduleOptionsFor says what a job's schedule IS, separately from declaring
// it. Deciding and sending are different jobs: this one is pure, so the shape
// that reaches Tasks can be asserted without a server to send it to.
//
// The job's name is the schedule id. One job, one schedule, and a re-register
// after a restart addresses the same row rather than growing a second one.
func scheduleOptionsFor(t *Task) client.CreateScheduleOptions {
	return client.CreateScheduleOptions{
		ID:              "git-cron-" + t.Name,
		CronExpressions: []string{t.config.GetSchedule()},
		WorkflowType:    workflowType,
		TaskQueue:       taskQueue,
		Input:           []any{t.Name},
	}
}

// stopBackend releases the connection at shutdown.
func stopBackend() {
	if stopWatch != nil {
		stopWatch()
		stopWatch = nil
	}
	if tasksBackend != nil {
		tasksBackend.stop(true)
		tasksBackend = nil
	}
}
