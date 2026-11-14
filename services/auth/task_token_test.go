// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package auth

import (
	"net/http/httptest"
	"testing"

	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/reqctx"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A workflow's own token is its credential on the REST API in the header forms a
// workflow sends it in (`token`, `Bearer`), not only as a git password. Without
// this the run was anonymous on its own repository, and a private repository
// answered its tag claim 404.
func TestATaskTokenInTheHeaderIsTheRun(t *testing.T) {
	require.NoError(t, unittest.PrepareTestDatabase())
	issuedBy(t, "")
	// action_task 47 is running, and this is its token (models/fixtures/action_task.yml).
	const token = "8061e833a55f6fc0157c98b883e91fcfeeb1a71a"
	for _, scheme := range []string{"token", "Bearer"} {
		req := httptest.NewRequest("POST", "/v1/repos/o/r/tags", nil)
		req.Header.Set("Authorization", scheme+" "+token)
		store := reqctx.ContextData{}
		u, err := (&IAM{}).Verify(req, nil, store, nil)
		require.NoError(t, err)
		require.NotNil(t, u, "%s: the task token authenticated nobody", scheme)
		id, ok := user_model.GetActionsUserTaskID(u)
		assert.True(t, ok, scheme)
		assert.EqualValues(t, 47, id, scheme)
		assert.Equal(t, ActionTokenMethodName, store["LoginMethod"], scheme)
	}

	// A token no running task holds is not a task's, and falls through to IAM.
	req := httptest.NewRequest("GET", "/v1/repos/o/r", nil)
	req.Header.Set("Authorization", "token 0000000000000000000000000000000000000000")
	u, err := (&IAM{}).Verify(req, nil, reqctx.ContextData{}, nil)
	require.NoError(t, err)
	assert.Nil(t, u)
}
