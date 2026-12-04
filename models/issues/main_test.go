// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package issues_test

import (
	"testing"

	issues_model "hanzo.ai/git/models/issues"
	"hanzo.ai/git/models/unittest"

	_ "hanzo.ai/git/models"
	_ "hanzo.ai/git/models/actions"
	_ "hanzo.ai/git/models/activities"
	_ "hanzo.ai/git/models/repo"
	_ "hanzo.ai/git/models/user"

	"github.com/stretchr/testify/assert"
)

func TestFixturesAreConsistent(t *testing.T) {
	assert.NoError(t, unittest.PrepareTestDatabase())
	unittest.CheckConsistencyFor(t,
		&issues_model.Issue{},
		&issues_model.PullRequest{},
		&issues_model.Milestone{},
		&issues_model.Label{},
	)
}

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}
