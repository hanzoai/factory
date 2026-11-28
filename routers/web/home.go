// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package web

import (
	stdctx "context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hanzoai/builder"
	"github.com/hanzoai/git/models/db"
	repo_model "github.com/hanzoai/git/models/repo"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/optional"
	"github.com/hanzoai/git/modules/setting"
	"github.com/hanzoai/git/modules/sitemap"
	"github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/modules/templates"
	"github.com/hanzoai/git/modules/web/middleware"
	"github.com/hanzoai/git/routers/web/user"
	"github.com/hanzoai/git/services/context"
)

const (
	// tplHome home page template
	tplHome templates.TplName = "home"

	// liveRepoCount is how many recently updated repositories the landing lists.
	liveRepoCount = 6

	iamStatsCacheTTL     = 5 * time.Minute
	iamStatsErrorBackoff = 30 * time.Second
)

var (
	iamStatsHTTPClient = &http.Client{Timeout: 2 * time.Second}

	iamStatsMu        sync.Mutex
	iamStatsIssuer    string
	iamStatsUsers     int64
	iamStatsFetchedAt time.Time
	iamStatsRetryAt   time.Time
)

func resetIAMStatsCache() {
	iamStatsMu.Lock()
	iamStatsIssuer = ""
	iamStatsUsers = 0
	iamStatsFetchedAt = time.Time{}
	iamStatsRetryAt = time.Time{}
	iamStatsMu.Unlock()
}

// fetchIAMUserCount reads the live account total from the configured Hanzo IAM
// issuer's public /v1/iam/stats endpoint. Local forge user rows are created
// lazily on first OIDC sign-in, so they reflect only active forge seats rather
// than total Hanzo accounts. Results are cached for 5 minutes; on error the
// last known count is kept, or 0 is returned so the landing omits the counter
// rather than showing a misleading local seat count.
func fetchIAMUserCount(ctx stdctx.Context) int64 {
	issuer := strings.TrimRight(strings.TrimSpace(setting.IAM.Issuer), "/")
	if issuer == "" {
		return 0
	}

	now := time.Now()
	iamStatsMu.Lock()
	if iamStatsIssuer == issuer {
		if iamStatsUsers > 0 && now.Sub(iamStatsFetchedAt) < iamStatsCacheTTL {
			u := iamStatsUsers
			iamStatsMu.Unlock()
			return u
		}
		if now.Before(iamStatsRetryAt) {
			u := iamStatsUsers
			iamStatsMu.Unlock()
			return u
		}
	}
	iamStatsMu.Unlock()

	reqCtx, cancel := stdctx.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, issuer+"/v1/iam/stats", nil)
	if err != nil {
		log.Warn("fetchIAMUserCount: build request for %s: %v", issuer, err)
		return cachedIAMUsers(issuer, now)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := iamStatsHTTPClient.Do(req)
	if err != nil {
		log.Warn("fetchIAMUserCount: GET %s/v1/iam/stats failed: %v", issuer, err)
		return cachedIAMUsers(issuer, now)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Warn("fetchIAMUserCount: GET %s/v1/iam/stats returned %d", issuer, resp.StatusCode)
		return cachedIAMUsers(issuer, now)
	}

	var payload struct {
		Users int64 `json:"users"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil || payload.Users <= 0 {
		log.Warn("fetchIAMUserCount: decode %s/v1/iam/stats: users=%d err=%v", issuer, payload.Users, err)
		return cachedIAMUsers(issuer, now)
	}

	iamStatsMu.Lock()
	iamStatsIssuer = issuer
	iamStatsUsers = payload.Users
	iamStatsFetchedAt = time.Now()
	iamStatsRetryAt = time.Time{}
	iamStatsMu.Unlock()
	return payload.Users
}

func cachedIAMUsers(issuer string, now time.Time) int64 {
	iamStatsMu.Lock()
	defer iamStatsMu.Unlock()
	if iamStatsIssuer != issuer {
		iamStatsIssuer = issuer
		iamStatsUsers = 0
		iamStatsFetchedAt = time.Time{}
	}
	iamStatsRetryAt = now.Add(iamStatsErrorBackoff)
	return iamStatsUsers
}

// featuredRepoNames are the repositories the landing's Featured Projects cards link to.
// home.tmpl looks each up by this lower-case name in .FeaturedRepos; a test keeps the two in step.
var featuredRepoNames = []string{
	"hanzoai/enso",
	"hanzoai/kai",
	"hanzoai/zen",
	"hanzoai/kata",
	"hanzoai/cloud",
	"hanzoai/iam",
}

// countAllForgeRepos returns the total number of distinct repositories hosted
// on the forge (public + private), excluding internal flat-prefixed
// (`hanzoai/<org>_<repo>`) private non-mirror CI cache copies so landing totals
// never double-count mirrored repositories.
func countAllForgeRepos(ctx stdctx.Context) (int64, error) {
	return db.GetEngine(ctx).
		Where("NOT (owner_name = ? AND is_private = ? AND is_mirror = ? AND lower_name LIKE ? ESCAPE '\\')",
			"hanzoai", true, false, `%\_%`).
		Count(new(repo_model.Repository))
}

// loadLandingData puts the landing's real figures in ctx.Data:
//   - LiveRepos: the most recently updated repositories visible to the visitor;
//   - LiveRepoCount: total distinct repositories hosted on the forge (public + private);
//   - LiveOrgCount: total organizations hosted on the forge (public + limited + private);
//   - LiveUserCount: live Hanzo IAM account total (or local active users when IAM is unset);
//   - FeaturedRepos: the featured cards' repositories visible to the visitor, by lower-case "owner/name".
func loadLandingData(ctx *context.Context) {
	repoOpts := repo_model.SearchRepoOptions{
		Actor:            ctx.Doer,
		Private:          ctx.Doer != nil,
		AllPublic:        true,
		AllLimited:       true,
		OnlyShowRelevant: setting.UI.OnlyShowRelevantRepos,
	}

	listOpts := repoOpts
	listOpts.ListOptions = db.ListOptions{PageSize: liveRepoCount}
	listOpts.OrderBy = db.SearchOrderByRecentUpdated
	repos, _, err := repo_model.SearchRepository(ctx, listOpts)
	if err != nil {
		ctx.ServerError("SearchRepository", err)
		return
	}
	ctx.Data["LiveRepos"] = repos

	totalRepos, err := countAllForgeRepos(ctx)
	if err != nil {
		ctx.ServerError("countAllForgeRepos", err)
		return
	}
	ctx.Data["LiveRepoCount"] = totalRepos

	if !setting.Service.Explore.DisableOrganizationsPage {
		orgCount, err := db.GetEngine(ctx).
			Where(builder.Eq{"type": user_model.UserTypeOrganization}).
			Count(new(user_model.User))
		if err != nil {
			ctx.ServerError("CountOrganizations", err)
			return
		}
		ctx.Data["LiveOrgCount"] = orgCount
	}
	if !setting.Service.Explore.DisableUsersPage {
		if setting.IAM.Issuer != "" {
			if iamUsers := fetchIAMUserCount(ctx); iamUsers > 0 {
				ctx.Data["LiveUserCount"] = iamUsers
			}
		} else {
			_, ctx.Data["LiveUserCount"], err = user_model.SearchUsers(ctx, user_model.SearchUserOptions{
				Actor:       ctx.Doer,
				Types:       []user_model.UserType{user_model.UserTypeIndividual},
				ListOptions: db.ListOptions{PageSize: 1},
				IsActive:    optional.Some(true),
				Visible:     []structs.VisibleType{structs.VisibleTypePublic, structs.VisibleTypeLimited, structs.VisibleTypePrivate},
			})
			if err != nil {
				ctx.ServerError("SearchUsers", err)
				return
			}
		}
	}

	// One query, under the same visibility rules as the list above.
	named := builder.NewCond()
	for _, full := range featuredRepoNames {
		owner, name, _ := strings.Cut(full, "/")
		named = named.Or(builder.Eq{"`repository`.lower_name": name}.And(builder.Expr("LOWER(`repository`.owner_name) = ?", owner)))
	}
	featured, _, err := repo_model.SearchRepositoryByCondition(ctx, repoOpts, repo_model.SearchRepositoryCondition(repoOpts).And(named), true)
	if err != nil {
		ctx.ServerError("SearchRepositoryByCondition", err)
		return
	}
	byName := make(map[string]*repo_model.Repository, len(featured))
	for _, r := range featured {
		byName[strings.ToLower(r.FullName())] = r
	}
	ctx.Data["FeaturedRepos"] = byName
}

// Home render home page
func Home(ctx *context.Context) {
	if ctx.IsSigned {
		if !ctx.Doer.IsActive && setting.Service.RegisterEmailConfirm {
			ctx.Data["Title"] = ctx.Tr("auth.active_your_account")
		} else if !ctx.Doer.IsActive || ctx.Doer.ProhibitLogin {
			log.Info("Failed authentication attempt for %s from %s", ctx.Doer.Name, ctx.RemoteAddr())
			ctx.Data["Title"] = ctx.Tr("auth.prohibit_login")
			ctx.HTML(http.StatusOK, "user/auth/prohibit_login")
		} else if ctx.Doer.MustChangePassword {
			ctx.Data["Title"] = ctx.Tr("auth.must_change_password")
			ctx.Data["ChangePasscodeLink"] = setting.AppSubURL + "/user/change_password"
			middleware.SetRedirectToCookie(ctx.Resp, setting.AppSubURL+ctx.Req.URL.RequestURI())
			ctx.Redirect(setting.AppSubURL + "/user/settings/change_password")
		} else {
			user.Dashboard(ctx)
		}
		return
		// Check non-logged users landing page.
	} else if setting.LandingPageURL != setting.LandingPageHome {
		ctx.Redirect(setting.AppSubURL + string(setting.LandingPageURL))
		return
	}

	// Check auto-login.
	if ctx.GetSiteCookie(setting.CookieRememberName) != "" {
		ctx.Redirect(setting.AppSubURL + "/user/login")
		return
	}

	ctx.Data["PageIsHome"] = true
	ctx.Data["IsRepoIndexerEnabled"] = setting.Indexer.RepoIndexerEnabled
	if loadLandingData(ctx); ctx.Written() {
		return
	}
	ctx.HTML(http.StatusOK, tplHome)
}

// HomeSitemap renders the main sitemap
func HomeSitemap(ctx *context.Context) {
	m := sitemap.NewSitemapIndex()
	if !setting.Service.Explore.DisableUsersPage {
		_, cnt, err := user_model.SearchUsers(ctx, user_model.SearchUserOptions{
			Types:       []user_model.UserType{user_model.UserTypeIndividual},
			ListOptions: db.ListOptions{PageSize: 1},
			IsActive:    optional.Some(true),
			Visible:     []structs.VisibleType{structs.VisibleTypePublic},
		})
		if err != nil {
			ctx.ServerError("SearchUsers", err)
			return
		}
		count := int(cnt)
		idx := 1
		for i := 0; i < count; i += setting.UI.SitemapPagingNum {
			m.Add(sitemap.URL{URL: setting.AppURL + "explore/users/sitemap-" + strconv.Itoa(idx) + ".xml"})
			idx++
		}
	}

	_, cnt, err := repo_model.SearchRepository(ctx, repo_model.SearchRepoOptions{
		ListOptions: db.ListOptions{
			PageSize: 1,
		},
		Actor:     ctx.Doer,
		AllPublic: true,
	})
	if err != nil {
		ctx.ServerError("SearchRepository", err)
		return
	}
	count := int(cnt)
	idx := 1
	for i := 0; i < count; i += setting.UI.SitemapPagingNum {
		m.Add(sitemap.URL{URL: setting.AppURL + "explore/repos/sitemap-" + strconv.Itoa(idx) + ".xml"})
		idx++
	}

	ctx.Resp.Header().Set("Content-Type", "text/xml")
	if _, err := m.WriteTo(ctx.Resp); err != nil {
		log.Error("Failed writing sitemap: %v", err)
	}
}
