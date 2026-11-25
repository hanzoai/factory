// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package repo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hanzoai/git/models/db"
	repo_model "github.com/hanzoai/git/models/repo"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/json"
	"github.com/hanzoai/git/modules/setting"
	api "github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/modules/test"
	"github.com/hanzoai/git/modules/timeutil"
	"github.com/hanzoai/git/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPushMirrorSync verifies the endpoint attempts every push mirror instead
// of aborting on the first failure, reporting all failed remotes with a 422.
// Each remote name is not a configured git remote, so SyncPushMirror fails fast
// without any network access.
func TestPushMirrorSync(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	for _, remoteName := range []string{"broken_remote_1", "broken_remote_2"} {
		assert.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 1, RemoteName: remoteName}))
	}

	ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")
	contexttest.LoadRepo(t, ctx, 1)

	PushMirrorSync(ctx)

	assert.Equal(t, http.StatusUnprocessableEntity, ctx.Resp.WrittenStatus())
	assert.Contains(t, resp.Body.String(), "broken_remote_1")
	assert.Contains(t, resp.Body.String(), "broken_remote_2")
}

// org3/repo5 is a pull mirror. A caller without write access gets a 403 and queues nothing.
func TestMirrorSyncQueuesOnlyForWriter(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()
	var queued []int64
	defer test.MockVariableValue(&queuePull, func(repoID int64) { queued = append(queued, repoID) })()

	// An anonymous caller can read this public repo, not write it.
	ctx, resp := contexttest.MockAPIContext(t, "org3/repo5")
	contexttest.LoadRepo(t, ctx, 5)
	MirrorSync(ctx)
	assert.Equal(t, http.StatusForbidden, ctx.Resp.WrittenStatus())
	assert.Equal(t, 1, strings.Count(resp.Body.String(), "Must have write access"), "one answer, not a 403 and then another")
	assert.Empty(t, queued)

	// An owner of the organization can.
	ctx, _ = contexttest.MockAPIContext(t, "org3/repo5")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 5)
	MirrorSync(ctx)
	assert.Equal(t, http.StatusOK, ctx.Resp.WrittenStatus())
	assert.Equal(t, []int64{5}, queued)
}

// A regular repository with a push mirror to its own GitHub repository takes in what
// GitHub gained when asked to, which is also how a converted repository is primed.
func TestMirrorSyncQueuesInboundForARegularRepository(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()
	var pulls, inbound []int64
	defer test.MockVariableValue(&queuePull, func(id int64) { pulls = append(pulls, id) })()
	defer test.MockVariableValue(&queueInbound, func(id int64) { inbound = append(inbound, id) })()

	request := func() *httptest.ResponseRecorder {
		ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")
		contexttest.LoadUser(t, ctx, 2)
		contexttest.LoadRepo(t, ctx, 1)
		MirrorSync(ctx)
		return resp
	}

	// Nothing to take in from.
	assert.Equal(t, http.StatusBadRequest, request().Code)
	assert.Empty(t, inbound)

	// A push mirror somewhere else is no way in.
	assert.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 1, RemoteName: "elsewhere", RemoteAddress: "https://example.com/user2/repo1"}))
	assert.Equal(t, http.StatusBadRequest, request().Code)

	m := &repo_model.PushMirror{RepoID: 1, RemoteName: "github", RemoteAddress: "https://github.com/user2/repo1"}
	assert.NoError(t, db.Insert(t.Context(), m))
	assert.Equal(t, http.StatusOK, request().Code)
	assert.Equal(t, []int64{m.ID}, inbound)
	assert.Empty(t, pulls)
}

func TestPushMirrorAPIExposesInboundStatusAndError(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	now := timeutil.TimeStampNow()
	m := &repo_model.PushMirror{
		RepoID:           1,
		RemoteName:       "github",
		RemoteAddress:    "https://github.com/user2/repo1",
		SyncOnCommit:     true,
		LastInboundUnix:  now,
		InboundStatus:    "diverged",
		LastInboundError: "refs/heads/main: diverged (forge aaaaaaa, upstream bbbbbbb)",
	}
	require.NoError(t, db.Insert(t.Context(), m))

	ctx, resp := contexttest.MockAPIContext(t, "user2/repo1")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 1)
	ListPushMirrors(ctx)
	require.Equal(t, http.StatusOK, resp.Code)

	var listed []*api.PushMirror
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &listed))
	require.Len(t, listed, 1)
	assert.Equal(t, "diverged", listed[0].InboundStatus)
	assert.Equal(t, m.LastInboundError, listed[0].LastInboundError)
	require.NotNil(t, listed[0].LastInboundUnix)
	assert.Equal(t, now.AsTime().Unix(), listed[0].LastInboundUnix.Unix())

	ctx, resp = contexttest.MockAPIContext(t, "user2/repo1")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 1)
	ctx.SetPathParam("name", "github")
	GetPushMirrorByName(ctx)
	require.Equal(t, http.StatusOK, resp.Code)

	var single api.PushMirror
	require.NoError(t, json.Unmarshal(resp.Body.Bytes(), &single))
	assert.Equal(t, "diverged", single.InboundStatus)
	assert.Equal(t, m.LastInboundError, single.LastInboundError)
	require.NotNil(t, single.LastInboundUnix)
}

// Converting a pull mirror to a regular repository happens in place, preserving
// ownership, stars, watches, and forks while allowing inbound sync to be primed.
func TestConvertPullMirrorPreservesStarsWatchesOwnership(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer test.MockVariableValue(&setting.Mirror.Enabled, true)()

	var inbound []int64
	defer test.MockVariableValue(&queueInbound, func(id int64) { inbound = append(inbound, id) })()

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	require.True(t, repo.IsMirror)
	origOwnerID := repo.OwnerID

	// Record stars and watches on the mirror before conversion.
	user := unittest.AssertExistsAndLoadBean(t, &user_model.User{ID: 2})
	require.NoError(t, repo_model.StarRepo(t.Context(), user, repo, true))
	require.NoError(t, repo_model.WatchRepo(t.Context(), user, repo, true))

	ctx, resp := contexttest.MockAPIContext(t, "org3/repo5")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 5)
	ConvertPullMirror(ctx)
	require.Equal(t, http.StatusNoContent, resp.Code)

	after := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	assert.False(t, after.IsMirror)
	assert.Equal(t, origOwnerID, after.OwnerID, "ownership is preserved")
	assert.True(t, repo_model.IsStaring(t.Context(), 2, repo.ID), "stars are preserved")
	assert.True(t, repo_model.IsWatching(t.Context(), 2, repo.ID), "watches are preserved")
	unittest.AssertNotExistsBean(t, &repo_model.Mirror{RepoID: 5})

	// Adding a GitHub push mirror and calling mirror-sync primes inbound sync.
	pm := &repo_model.PushMirror{RepoID: 5, RemoteName: "github", RemoteAddress: "https://github.com/org3/repo5.git", SyncOnCommit: true}
	require.NoError(t, db.Insert(t.Context(), pm))

	ctx, resp = contexttest.MockAPIContext(t, "org3/repo5")
	contexttest.LoadUser(t, ctx, 2)
	contexttest.LoadRepo(t, ctx, 5)
	MirrorSync(ctx)
	assert.Equal(t, http.StatusOK, resp.Code)
	assert.Equal(t, []int64{pm.ID}, inbound)
}
