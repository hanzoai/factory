// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package cron

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/hanzoai/git/modules/json"
	"github.com/hanzoai/git/modules/test"

	"github.com/hanzoai/tasks/pkg/sdk/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The two opcodes the client keeps unexported (pkg/sdk/client/client.go).
const (
	opCreateSchedule uint16 = 0x0070
	opHealth         uint16 = 0x0090
)

// tasksd is a Hanzo Tasks server in memory, reached through the SDK's own
// Transport seam. It answers what this package asks, records it per
// connection, and can drop every connection, as a tasksd restart does.
type tasksd struct {
	mu     sync.Mutex
	refuse bool // dialling fails, as with nothing listening
	conns  []*tasksConn
}

type tasksConn struct {
	d         *tasksd
	dead      bool
	closed    bool
	calls     map[uint16]int
	schedules []string
}

func (d *tasksd) dial() (client.Client, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.refuse {
		return nil, errors.New("connection refused")
	}
	c := &tasksConn{d: d, calls: map[uint16]int{}}
	d.conns = append(d.conns, c)
	return client.Dial(client.Options{Transport: c, Namespace: "hanzo"})
}

func (d *tasksd) drop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		c.dead = true
	}
}

func (d *tasksd) setRefuse(refuse bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refuse = refuse
}

// live is the one connection that is neither dropped nor closed, if any.
func (d *tasksd) live() (conn *tasksConn, n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, c := range d.conns {
		if !c.dead && !c.closed {
			conn, n = c, n+1
		}
	}
	return conn, n
}

func (d *tasksd) dials() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.conns)
}

// serving reports whether c has the worker subscribed for both kinds of task
// and every one of ids declared.
func (c *tasksConn) serving(ids ...string) bool {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	if c.calls[client.OpcodeSubscribeWorkflowTasks] != 1 || c.calls[client.OpcodeSubscribeActivityTasks] != 1 {
		return false
	}
	for _, id := range ids {
		if !slices.Contains(c.schedules, id) {
			return false
		}
	}
	return true
}

func (c *tasksConn) isClosed() bool {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	return c.closed
}

func (c *tasksConn) Call(_ context.Context, opcode uint16, body []byte) ([]byte, error) {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	if c.dead || c.closed {
		return nil, errors.New("peer not found")
	}
	c.calls[opcode]++
	reply := `{}`
	switch opcode {
	case client.OpcodeSubscribeWorkflowTasks, client.OpcodeSubscribeActivityTasks:
		reply = `{"subscription_id":"sub"}`
	case opCreateSchedule:
		var req struct {
			ScheduleID string `json:"schedule_id"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		c.schedules = append(c.schedules, req.ScheduleID)
	case opHealth:
		reply = `{"service":"tasks","status":"ok"}`
	}
	return client.FrameBody(opcode, []byte(reply))
}

func (c *tasksConn) Handle(uint16, func(string, []byte)) {}

func (c *tasksConn) Close() error {
	c.d.mu.Lock()
	defer c.d.mu.Unlock()
	c.closed = true
	return nil
}

// oneJob registers a single enabled job for the length of the test.
func oneJob(t *testing.T) string {
	t.Helper()
	t.Cleanup(test.MockVariableValue(&tasks, []*Task{
		{Name: "update_mirrors", config: &BaseConfig{Enabled: true, Schedule: "@every 10m"}},
	}))
	return "git-cron-update_mirrors"
}

// watched is a backend on d with a probe and a retry short enough for a test.
func watched(d *tasksd) *backend {
	return &backend{addr: "tasksd", dial: d.dial, probe: 10 * time.Millisecond, retry: 5 * time.Millisecond}
}

// run watches b until the test ends.
func run(t *testing.T, b *backend) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		b.watch(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		b.stop(true)
	})
}

// The incident: tasksd's peer for the forge dropped and nothing redialled, so
// no cron job ran again. After a drop the backend must be serving the queue
// and have its schedules declared on a new connection, by itself.
func TestBackendServesAgainAfterTheConnectionDrops(t *testing.T) {
	schedule := oneJob(t)
	d := &tasksd{}
	b := watched(d)
	require.NoError(t, b.connect())
	first, n := d.live()
	require.Equal(t, 1, n)
	require.True(t, first.serving(schedule))
	run(t, b)

	d.drop()

	require.Eventually(t, func() bool {
		c, n := d.live()
		return n == 1 && c != first && c.serving(schedule)
	}, 5*time.Second, 5*time.Millisecond, "the worker never subscribed again")
	assert.True(t, first.isClosed(), "the dead connection's client was closed")

	// And it settles on the new connection rather than redialling forever.
	dials := d.dials()
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, dials, d.dials())
}

// tasksd down when the forge boots: the jobs are declared once it comes up.
func TestBackendConnectsWhenTasksComesUp(t *testing.T) {
	schedule := oneJob(t)
	d := &tasksd{refuse: true}
	b := watched(d)
	require.Error(t, b.connect())
	run(t, b)

	time.Sleep(50 * time.Millisecond)
	assert.Zero(t, d.dials())

	d.setRefuse(false)
	require.Eventually(t, func() bool {
		c, n := d.live()
		return n == 1 && c.serving(schedule)
	}, 5*time.Second, 5*time.Millisecond, "never connected once tasksd came up")
}

// A connection that answers is kept: probing is not reconnecting.
func TestBackendKeepsALiveConnection(t *testing.T) {
	oneJob(t)
	d := &tasksd{}
	b := watched(d)
	require.NoError(t, b.connect())
	first, _ := d.live()
	run(t, b)

	require.Eventually(t, func() bool {
		first.d.mu.Lock()
		defer first.d.mu.Unlock()
		return first.calls[opHealth] >= 5
	}, 5*time.Second, 5*time.Millisecond)
	assert.Equal(t, 1, d.dials())
	assert.False(t, first.isClosed())
}

func TestTasksAddressAndNamespace(t *testing.T) {
	t.Setenv("TASKS_ADDR", "")
	t.Setenv("HANZO_TASKS_HOSTPORT", "")
	t.Setenv("TASKS_NAMESPACE", "")
	t.Setenv("HANZO_TASKS_NAMESPACE", "")
	assert.Empty(t, tasksAddress())
	assert.Equal(t, "hanzo", tasksNamespace())

	// What the deployment sets today.
	t.Setenv("HANZO_TASKS_HOSTPORT", "tasksd.hanzo.svc:9999")
	t.Setenv("HANZO_TASKS_NAMESPACE", "zoo")
	assert.Equal(t, "tasksd.hanzo.svc:9999", tasksAddress())
	assert.Equal(t, "zoo", tasksNamespace())

	// The contract's names win.
	t.Setenv("TASKS_ADDR", "/run/tasks.sock")
	t.Setenv("TASKS_NAMESPACE", "lux")
	assert.Equal(t, "/run/tasks.sock", tasksAddress())
	assert.Equal(t, "lux", tasksNamespace())
}
