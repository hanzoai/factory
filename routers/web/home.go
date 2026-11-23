// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package web

import (
	"net/http"
	"strconv"
	"strings"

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
)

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

// loadLandingData puts the landing's real figures in ctx.Data, read the way the explore pages read them
// (same visibility, same relevance setting), so the landing and explore always agree:
//   - LiveRepos: the most recently updated repositories; LiveRepoCount: how many there are in all;
//   - LiveOrgCount, LiveUserCount: set unless the matching explore page is disabled;
//   - FeaturedRepos: the featured cards' repositories that exist here, by lower-case "owner/name".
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
	repos, total, err := repo_model.SearchRepository(ctx, listOpts)
	if err != nil {
		ctx.ServerError("SearchRepository", err)
		return
	}
	ctx.Data["LiveRepos"] = repos
	ctx.Data["LiveRepoCount"] = total

	if !setting.Service.Explore.DisableOrganizationsPage {
		visible := []structs.VisibleType{structs.VisibleTypePublic}
		if ctx.Doer != nil {
			visible = append(visible, structs.VisibleTypeLimited, structs.VisibleTypePrivate)
		}
		_, ctx.Data["LiveOrgCount"], err = user_model.SearchUsers(ctx, user_model.SearchUserOptions{
			Actor:       ctx.Doer,
			Types:       []user_model.UserType{user_model.UserTypeOrganization},
			ListOptions: db.ListOptions{PageSize: 1},
			Visible:     visible,
		})
		if err != nil {
			ctx.ServerError("SearchUsers", err)
			return
		}
	}
	if !setting.Service.Explore.DisableUsersPage {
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
