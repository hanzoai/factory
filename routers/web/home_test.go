// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/hanzoai/builder"
	"github.com/hanzoai/git/models/db"
	repo_model "github.com/hanzoai/git/models/repo"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/services/contexttest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	unittest.MainTest(m)
}

func TestLoadLandingDataReadsRealRecords(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx, _ := contexttest.MockContext(t, "/")
	loadLandingData(ctx)
	require.False(t, ctx.Written())

	repos, ok := ctx.Data["LiveRepos"].(repo_model.RepositoryList)
	require.True(t, ok)
	require.NotEmpty(t, repos)
	assert.LessOrEqual(t, len(repos), liveRepoCount)
	for i, r := range repos {
		// what an anonymous visitor may see on the explore page, and no more
		assert.False(t, r.IsPrivate, r.FullName())
		require.NotNil(t, r.Owner)
		assert.Equal(t, structs.VisibleTypePublic, r.Owner.Visibility, r.FullName())
		if i > 0 {
			assert.GreaterOrEqual(t, int64(repos[i-1].UpdatedUnix), int64(r.UpdatedUnix), "most recently updated first")
		}
	}

	// the totals reflect all hosted forge repos (public + private) and all orgs,
	// while the visible repo list above remains strictly public for anonymous visitors
	wantRepos, err := countAllForgeRepos(ctx)
	require.NoError(t, err)
	assert.Equal(t, wantRepos, ctx.Data["LiveRepoCount"])
	assert.Equal(t, unittest.GetCount(t, new(user_model.User), builder.Eq{"type": user_model.UserTypeOrganization}), int(ctx.Data["LiveOrgCount"].(int64)))
	assert.Equal(t, unittest.GetCount(t, new(user_model.User), builder.Eq{"type": user_model.UserTypeIndividual, "visibility": structs.VisibleTypePublic, "is_active": true}), int(ctx.Data["LiveUserCount"].(int64)))
}

func TestLoadLandingDataSkipsDisabledExplorePages(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer func(users, orgs bool) {
		setting.Service.Explore.DisableUsersPage, setting.Service.Explore.DisableOrganizationsPage = users, orgs
	}(setting.Service.Explore.DisableUsersPage, setting.Service.Explore.DisableOrganizationsPage)
	setting.Service.Explore.DisableUsersPage, setting.Service.Explore.DisableOrganizationsPage = true, true

	ctx, _ := contexttest.MockContext(t, "/")
	loadLandingData(ctx)
	assert.NotContains(t, ctx.Data, "LiveUserCount")
	assert.NotContains(t, ctx.Data, "LiveOrgCount")
	assert.Contains(t, ctx.Data, "LiveRepoCount")
}

func TestLoadLandingDataFeaturedRepos(t *testing.T) {
	unittest.PrepareTestEnv(t)
	defer func(names []string) { featuredRepoNames = names }(featuredRepoNames)
	// repo1 is public; repo2 is private; the third does not exist
	featuredRepoNames = []string{"user2/repo1", "user2/repo2", "nobody/nothing"}

	ctx, _ := contexttest.MockContext(t, "/")
	loadLandingData(ctx)
	featured, ok := ctx.Data["FeaturedRepos"].(map[string]*repo_model.Repository)
	require.True(t, ok)
	require.Len(t, featured, 1)

	repo1 := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 1})
	got := featured["user2/repo1"]
	require.NotNil(t, got)
	assert.Equal(t, repo1.NumStars, got.NumStars)
	assert.Equal(t, repo1.NumForks, got.NumForks)
	assert.Equal(t, repo1.UpdatedUnix, got.UpdatedUnix)
}

func TestFeaturedRepoNamesAreOnTheLanding(t *testing.T) {
	tmpl, err := os.ReadFile("../../templates/home.tmpl")
	require.NoError(t, err)
	for _, name := range featuredRepoNames {
		assert.Contains(t, string(tmpl), name+`"`, "home.tmpl has no card for %s", name)
	}
}

func TestLandingTotalsIncludePrivateAndExcludeFlatCacheCopies(t *testing.T) {
	unittest.PrepareTestEnv(t)
	ctx, _ := contexttest.MockContext(t, "/")

	// Total repositories in fixtures include private repos, exceeding public explore count.
	_, publicExploreTotal, err := repo_model.SearchRepository(ctx, repo_model.SearchRepoOptions{
		ListOptions: db.ListOptions{PageSize: setting.UI.ExplorePagingNum},
		OrderBy:     db.SearchOrderByRecentUpdated,
		AllPublic:   true,
		AllLimited:  true,
	})
	require.NoError(t, err)

	loadLandingData(ctx)
	totalBefore := ctx.Data["LiveRepoCount"].(int64)
	assert.Greater(t, totalBefore, publicExploreTotal, "landing total should include private repos")

	// Inserting an internal flat-prefixed build cache copy under hanzoai must NOT inflate LiveRepoCount.
	_, err = db.GetEngine(ctx).Insert(&repo_model.Repository{
		OwnerID:   1,
		OwnerName: "hanzoai",
		LowerName: "hanzo-inc_cache-dup",
		Name:      "hanzo-inc_cache-dup",
		IsPrivate: true,
		IsMirror:  false,
	})
	require.NoError(t, err)

	totalAfter, err := countAllForgeRepos(ctx)
	require.NoError(t, err)
	assert.Equal(t, totalBefore, totalAfter, "flat-prefixed hanzoai/<org>_<repo> cache copy must not be double-counted")
}

func TestLoadLandingDataUsesIAMUserCount(t *testing.T) {
	unittest.PrepareTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "/v1/iam/stats", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"users":4217,"organizations":138}`))
	}))
	defer srv.Close()

	prevIssuer := setting.IAM.Issuer
	prevClient := iamStatsHTTPClient
	setting.IAM.Issuer = srv.URL
	iamStatsHTTPClient = srv.Client()
	resetIAMStatsCache()
	defer func() {
		setting.IAM.Issuer = prevIssuer
		iamStatsHTTPClient = prevClient
		resetIAMStatsCache()
	}()

	ctx, _ := contexttest.MockContext(t, "/")
	loadLandingData(ctx)
	require.False(t, ctx.Written())
	assert.Equal(t, int64(4217), ctx.Data["LiveUserCount"])
}

func TestLoadLandingDataHidesLocalUsersWhenIAMStatsUnavailable(t *testing.T) {
	unittest.PrepareTestEnv(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	prevIssuer := setting.IAM.Issuer
	prevClient := iamStatsHTTPClient
	setting.IAM.Issuer = srv.URL
	iamStatsHTTPClient = srv.Client()
	resetIAMStatsCache()
	defer func() {
		setting.IAM.Issuer = prevIssuer
		iamStatsHTTPClient = prevClient
		resetIAMStatsCache()
	}()

	ctx, _ := contexttest.MockContext(t, "/")
	loadLandingData(ctx)
	require.False(t, ctx.Written())
	assert.NotContains(t, ctx.Data, "LiveUserCount")
}
