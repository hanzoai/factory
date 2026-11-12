// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_27

import "github.com/hanzoai/git/models/db"

// A login source was how a deployment named an external identity provider: a
// row of type, name and a type-specific config. Identity is Hanzo IAM's and is
// read from [iam], so no code registers a config for any source type, and a row
// can no longer be read: xorm has nothing to scan its config into
// ("convert.AssignValue: unsupported Scan, storing driver.Value type string into
// type <nil>"), which fails every query over the table.
//
// A database that ran a release with the OAuth2 source holds one such row.
// Delete the rows, and detach the accounts that pointed at them: login_type
// stays, it says the account came from outside, but a source id that names no
// row would fail the admin page of each of those accounts. The link that
// matters, external_login_user, is not touched; it is how a subject finds its
// account.
func DropLoginSources(x db.EngineMigration) error {
	sess := x.NewSession()
	defer sess.Close()
	if err := sess.Begin(); err != nil {
		return err
	}

	if _, err := sess.Exec("UPDATE `user` SET `login_source` = 0 WHERE `login_source` > 0"); err != nil {
		return err
	}
	if _, err := sess.Exec("DELETE FROM `login_source`"); err != nil {
		return err
	}

	return sess.Commit()
}
