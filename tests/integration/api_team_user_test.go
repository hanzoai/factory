// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package integration

import (
	"net/http"
	"testing"
	"time"

	auth_model "hanzo.ai/git/models/auth"
	"hanzo.ai/git/models/unittest"
	user_model "hanzo.ai/git/models/user"
	api "hanzo.ai/git/modules/structs"
	"hanzo.ai/git/services/convert"
	"hanzo.ai/git/tests"

	"github.com/stretchr/testify/assert"
)

func TestAPITeamUser(t *testing.T) {
	defer tests.PrepareTestEnv(t)()
	user2Session := loginUser(t, "user2")
	user2Token := getTokenForLoggedInUser(t, user2Session, auth_model.AccessTokenScopeWriteOrganization)

	t.Run("User2ReadUser1", func(t *testing.T) {
		req := NewRequest(t, "GET", "/v1/teams/1/members/user1").AddTokenAuth(user2Token)
		MakeRequest(t, req, http.StatusNotFound)
	})

	t.Run("User2ReadSelf", func(t *testing.T) {
		// read self user
		req := NewRequest(t, "GET", "/v1/teams/1/members/user2").AddTokenAuth(user2Token)
		resp := MakeRequest(t, req, http.StatusOK)
		user2 := DecodeJSON(t, resp, &api.User{})
		user2.Created = user2.Created.In(time.Local)
		user := unittest.AssertExistsAndLoadBean(t, &user_model.User{Name: "user2"})

		expectedUser := convert.ToUser(t.Context(), user, user)

		// test time via unix timestamp
		assert.Equal(t, expectedUser.LastLogin.Unix(), user2.LastLogin.Unix())
		assert.Equal(t, expectedUser.Created.Unix(), user2.Created.Unix())
		expectedUser.LastLogin = user2.LastLogin
		expectedUser.Created = user2.Created

		assert.Equal(t, expectedUser, user2)
	})
}
