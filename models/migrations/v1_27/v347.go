// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_27

import (
	"github.com/hanzoai/git/models/db"
	"github.com/hanzoai/git/modules/timeutil"

	"github.com/hanzoai/xorm"
)

// AddInboundSyncToPushMirror adds inbound GitHub sync tracking columns to push_mirror:
//   - last_inbound_unix: its own clock (NOT NULL DEFAULT 0) because last_update moves with every
//     push out, and a busy repository's inbound sync would never come due on it. Zero means due now.
//   - inbound_status: machine-readable outcome of the last inbound sync ("", "ok", "diverged", "refused", "error", "skipped").
//   - last_inbound_error: explicit failure/divergence/refusal reason from the last inbound sync (nullable text for cross-DB compatibility).
func AddInboundSyncToPushMirror(x db.EngineMigration) error {
	type PushMirror struct {
		LastInboundUnix  timeutil.TimeStamp `xorm:"INDEX NOT NULL DEFAULT 0"`
		InboundStatus    string             `xorm:"VARCHAR(32) NOT NULL DEFAULT ''"`
		LastInboundError string             `xorm:"text"`
	}

	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreDropIndices: true,
		IgnoreConstrains:  true,
	}, new(PushMirror))
	return err
}
