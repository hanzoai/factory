// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_22

import (
	"hanzo.ai/git/models/db"

	"github.com/hanzoai/xorm"
)

func AddIgnoreStaleApprovalsColumnToProtectedBranchTable(x db.EngineMigration) error {
	type ProtectedBranch struct {
		IgnoreStaleApprovals bool `xorm:"NOT NULL DEFAULT false"`
	}
	_, err := x.SyncWithOptions(xorm.SyncOptions{
		IgnoreIndices:    true,
		IgnoreConstrains: true,
	}, new(ProtectedBranch))
	return err
}
