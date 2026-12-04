// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_22

import "hanzo.ai/git/models/db"

func DropWronglyCreatedTable(x db.EngineMigration) error {
	return x.DropTables("o_auth2_application")
}
