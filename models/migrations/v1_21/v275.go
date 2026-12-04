// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_21

import "hanzo.ai/git/models/db"

func AddScheduleIDForActionRun(x db.EngineMigration) error {
	type ActionRun struct {
		ScheduleID int64
	}
	return x.Sync(new(ActionRun))
}
