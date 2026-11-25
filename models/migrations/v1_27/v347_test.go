// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_27

import (
	"testing"
	"time"

	"github.com/hanzoai/git/models/migrations/migrationtest"
	"github.com/hanzoai/git/modules/timeutil"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A push mirror as it was before migration 347.
type pushMirrorBeforeInbound struct {
	ID            int64 `xorm:"pk autoincr"`
	RepoID        int64 `xorm:"INDEX"`
	RemoteName    string
	RemoteAddress string `xorm:"VARCHAR(2048)"`

	SyncOnCommit   bool `xorm:"NOT NULL DEFAULT true"`
	Interval       time.Duration
	CreatedUnix    timeutil.TimeStamp `xorm:"created"`
	LastUpdateUnix timeutil.TimeStamp `xorm:"INDEX NOT NULL DEFAULT 0 last_update"`
	LastError      string             `xorm:"text"`
}

func (pushMirrorBeforeInbound) TableName() string {
	return "push_mirror"
}

type pushMirrorAfterInbound struct {
	ID               int64 `xorm:"pk autoincr"`
	RepoID           int64 `xorm:"INDEX"`
	RemoteName       string
	RemoteAddress    string `xorm:"VARCHAR(2048)"`
	SyncOnCommit     bool   `xorm:"NOT NULL DEFAULT true"`
	Interval         time.Duration
	CreatedUnix      timeutil.TimeStamp `xorm:"created"`
	LastUpdateUnix   timeutil.TimeStamp `xorm:"INDEX NOT NULL DEFAULT 0 last_update"`
	LastError        string             `xorm:"text"`
	LastInboundUnix  timeutil.TimeStamp `xorm:"INDEX NOT NULL DEFAULT 0"`
	InboundStatus    string             `xorm:"VARCHAR(32) NOT NULL DEFAULT ''"`
	LastInboundError string             `xorm:"text"`
}

func (pushMirrorAfterInbound) TableName() string {
	return "push_mirror"
}

func Test_AddInboundSyncToPushMirror(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(pushMirrorBeforeInbound))
	defer deferrable()

	_, err := x.Insert(&pushMirrorBeforeInbound{RepoID: 1, RemoteName: "existing", RemoteAddress: "https://github.com/org/repo"})
	require.NoError(t, err)

	require.NoError(t, AddInboundSyncToPushMirror(x))
	require.NoError(t, AddInboundSyncToPushMirror(x)) // idempotent

	// The mirror that predates the columns has never had an inbound sync: due now, empty status/error.
	due, err := x.Table("push_mirror").Where("`last_inbound_unix` = 0 AND `inbound_status` = ''").Count()
	require.NoError(t, err)
	require.EqualValues(t, 1, due)

	// NOT NULL constraints are enforced on last_inbound_unix and inbound_status.
	_, err = x.Exec("UPDATE `push_mirror` SET `last_inbound_unix` = NULL")
	require.Error(t, err)
	_, err = x.Exec("UPDATE `push_mirror` SET `inbound_status` = NULL")
	require.Error(t, err)

	// Rollback compatibility: an older binary (pre-347) that omits the new columns
	// can still insert rows cleanly after version rollback, picking up safe defaults.
	_, err = x.Insert(&pushMirrorBeforeInbound{RepoID: 2, RemoteName: "after-rollback", RemoteAddress: "https://github.com/org/other"})
	require.NoError(t, err)

	var rows []pushMirrorAfterInbound
	require.NoError(t, x.OrderBy("id ASC").Find(&rows))
	require.Len(t, rows, 2)
	for _, row := range rows {
		assert.EqualValues(t, 0, row.LastInboundUnix)
		assert.Empty(t, row.InboundStatus)
		assert.Empty(t, row.LastInboundError)
	}
}
