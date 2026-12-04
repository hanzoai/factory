// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package models

import (
	"testing"

	activities_model "hanzo.ai/git/models/activities"
	"hanzo.ai/git/models/organization"
	repo_model "hanzo.ai/git/models/repo"
	"hanzo.ai/git/models/unittest"
	user_model "hanzo.ai/git/models/user"

	_ "hanzo.ai/git/models/actions"
	_ "hanzo.ai/git/models/system"

	"github.com/stretchr/testify/assert"
)

// TestFixturesAreConsistent assert that test fixtures are consistent
func TestFixturesAreConsistent(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	unittest.CheckConsistencyFor(t,
		&user_model.User{},
		&repo_model.Repository{},
		&organization.Team{},
		&activities_model.Action{})
}

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
