// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package repository

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hanzoai/git/models/db"
	repo_model "github.com/hanzoai/git/models/repo"
	"github.com/hanzoai/git/modules/git/gitcmd"
	"github.com/hanzoai/git/modules/optional"
	api "github.com/hanzoai/git/modules/structs"
)

type activityCache struct {
	value   *api.PublicActivity
	read    time.Time
	running bool
}

var publicActivity = struct {
	sync.Mutex
	scopes map[string]*activityCache
}{scopes: map[string]*activityCache{}}

// PublicHistory schedules one bounded background scan; visitors never run Git synchronously.
func PublicHistory(scope string) *api.PublicActivity {
	publicActivity.Lock()
	defer publicActivity.Unlock()
	cached := publicActivity.scopes[scope]
	if cached == nil {
		cached = &activityCache{}
		publicActivity.scopes[scope] = cached
	}
	if !cached.running && time.Since(cached.read) > time.Minute {
		cached.running = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			next, err := scanPublicHistory(ctx, scope, time.Now().UTC())
			publicActivity.Lock()
			defer publicActivity.Unlock()
			cached.running = false
			cached.read = time.Now()
			// A partial scan never replaces a complete public record.
			if err == nil && (next.Complete || cached.value == nil) {
				cached.value = next
			}
		}()
	}
	return cached.value
}

func activityOwner(owner, scope string) bool {
	owner = strings.ToLower(owner)
	if strings.HasPrefix(owner, "hanzo") || owner == "zenlm" || owner == "zap-proto" {
		return true
	}
	if scope == "ecosystem" {
		for _, prefix := range []string{"lux", "zoo", "pars", "osage", "torus"} {
			if strings.HasPrefix(owner, prefix) {
				return true
			}
		}
	}
	return false
}

type activityRepo struct {
	repo *repo_model.Repository
	text string
	err  error
}

func scanPublicHistory(ctx context.Context, scope string, now time.Time) (*api.PublicActivity, error) {
	to := now.Truncate(24 * time.Hour)
	from := to.AddDate(0, 0, -364)
	out := &api.PublicActivity{Read: now.Format(time.RFC3339), Source: "forge", Scope: scope, From: from.Format("2006-01-02"), To: to.Format("2006-01-02"), Complete: true, Daily: map[string]int{}, Active: map[string]int{}, Commits: map[string]int{}, Latest: []api.PublicCommit{}}
	var repos []*repo_model.Repository
	owners := map[string]bool{}
	for page := 1; ; page++ {
		rows, _, err := repo_model.SearchRepository(ctx, repo_model.SearchRepoOptions{ListOptions: db.ListOptions{Page: page, PageSize: 100}, AllPublic: true, IsPrivate: optional.Some(false), OrderBy: db.SearchOrderByID})
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			if !activityOwner(r.OwnerName, scope) {
				continue
			}
			owners[r.OwnerName] = true
			out.Repositories++
			out.Stars += r.NumStars
			if !r.IsEmpty && !r.IsFork {
				repos = append(repos, r)
			}
		}
		if len(rows) < 100 {
			break
		}
	}
	out.Organizations = len(owners)
	// Each repository is read independently, with at most four Git processes.
	jobs := make(chan *repo_model.Repository)
	results := make(chan activityRepo)
	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for r := range jobs {
				text, _, err := gitcmd.NewCommand("log", "--all", "--format=%H%x09%cI%x09%s").AddOptionValues("--since-as-filter", from.Format(time.RFC3339)).WithDir(r.RepoPath()).RunStdString(ctx)
				results <- activityRepo{repo: r, text: text, err: err}
			}
		}()
	}
	go func() {
		defer close(jobs)
		for _, r := range repos {
			jobs <- r
		}
	}()
	go func() { workers.Wait(); close(results) }()
	seen := map[string]bool{}
	for result := range results {
		if result.err != nil {
			out.Complete = false
			out.Failed++
			continue
		}
		foldHistory(out, result, seen, from, to)
	}
	for day, n := range out.Daily {
		out.Commits["year"] += n
		if day >= to.AddDate(0, 0, -6).Format("2006-01-02") {
			out.Commits["week"] += n
		}
		if day >= to.AddDate(0, 0, -29).Format("2006-01-02") {
			out.Commits["month"] += n
		}
	}
	sort.Slice(out.Latest, func(i, j int) bool {
		if out.Latest[i].At == out.Latest[j].At {
			return out.Latest[i].SHA < out.Latest[j].SHA
		}
		return out.Latest[i].At > out.Latest[j].At
	})
	if len(out.Latest) > 12 {
		out.Latest = out.Latest[:12]
	}
	if ctx.Err() != nil {
		return nil, fmt.Errorf("public history: %w", ctx.Err())
	}
	return out, nil
}

// foldHistory folds all reachable refs and counts a shared SHA once across repositories.
func foldHistory(out *api.PublicActivity, result activityRepo, seen map[string]bool, from, to time.Time) {
	repoActive := false
	days := map[string]bool{}
	for _, row := range strings.Split(result.text, "\n") {
		fields := strings.SplitN(row, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		at, err := time.Parse(time.RFC3339, fields[1])
		if err != nil || at.Before(from) || !at.Before(to.AddDate(0, 0, 1)) {
			continue
		}
		day := at.UTC().Format("2006-01-02")
		days[day] = true
		if !at.Before(to.AddDate(0, 0, -29)) {
			repoActive = true
		}
		if seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		out.Daily[day]++
		out.Latest = append(out.Latest, api.PublicCommit{Repo: result.repo.FullName(), SHA: fields[0], At: at.UTC().Format(time.RFC3339), Message: fields[2], URL: result.repo.HTMLURL() + "/commit/" + fields[0]})
		if len(out.Latest) > 64 {
			sort.Slice(out.Latest, func(i, j int) bool { return out.Latest[i].At > out.Latest[j].At })
			out.Latest = out.Latest[:12]
		}
	}
	if repoActive {
		out.Active30++
	}
	for day := range days {
		out.Active[day]++
	}
}

// InvalidatePublicHistory makes the next read refresh after a push or mirror update.
func InvalidatePublicHistory() {
	publicActivity.Lock()
	defer publicActivity.Unlock()
	for _, cached := range publicActivity.scopes {
		cached.read = time.Time{}
	}
}
