// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package v1_27

import (
	"testing"

	"github.com/hanzoai/git/models/migrations/migrationtest"

	"github.com/stretchr/testify/require"
)

type loginSourceRow struct {
	ID       int64 `xorm:"pk autoincr"`
	Type     int
	Name     string `xorm:"UNIQUE"`
	IsActive bool   `xorm:"NOT NULL DEFAULT false"`
	Cfg      string `xorm:"TEXT"`
}

func (loginSourceRow) TableName() string { return "login_source" }

type userRow struct {
	ID          int64 `xorm:"pk autoincr"`
	Name        string
	LoginType   int
	LoginSource int64 `xorm:"NOT NULL DEFAULT 0"`
}

func (userRow) TableName() string { return "user" }

func Test_DropLoginSources(t *testing.T) {
	x, deferrable := migrationtest.PrepareTestEnv(t, 0, new(loginSourceRow), new(userRow))
	defer deferrable()

	_, err := x.Insert(&loginSourceRow{Type: 6, Name: "hanzo", IsActive: true, Cfg: `{"Provider":"openidConnect"}`})
	require.NoError(t, err)
	_, err = x.Insert(
		&userRow{Name: "linked", LoginType: 6, LoginSource: 1},
		&userRow{Name: "local"},
		&userRow{Name: "system", LoginSource: -1},
	)
	require.NoError(t, err)

	require.NoError(t, DropLoginSources(x))
	require.NoError(t, DropLoginSources(x)) // idempotent

	sources, err := x.Table("login_source").Count()
	require.NoError(t, err)
	require.EqualValues(t, 0, sources)

	var users []userRow
	require.NoError(t, x.Table("user").OrderBy("id").Find(&users))
	require.Len(t, users, 3)
	require.EqualValues(t, 6, users[0].LoginType) // still an outside account
	require.EqualValues(t, 0, users[0].LoginSource)
	require.EqualValues(t, 0, users[1].LoginSource)
	require.EqualValues(t, -1, users[2].LoginSource) // the system accounts keep theirs
}
