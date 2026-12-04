// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_21

import (
	"hanzo.ai/git/models/db"
	"hanzo.ai/git/modules/timeutil"
)

func AddArchivedUnixColumInLabelTable(x db.EngineMigration) error {
	type Label struct {
		ArchivedUnix timeutil.TimeStamp `xorm:"DEFAULT NULL"`
	}
	return x.Sync(new(Label))
}
