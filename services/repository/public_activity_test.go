// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package repository

import (
	repo_model "github.com/hanzoai/git/models/repo"
	api "github.com/hanzoai/git/modules/structs"
	"testing"
	"time"
)

func TestActivityOwner(t *testing.T) {
	for _, owner := range []string{"hanzoai", "Hanzo-Go", "hanzos3", "hanzo-community", "zenlm", "zap-proto"} {
		if !activityOwner(owner, "hanzo") {
			t.Errorf("Hanzo scope omitted %s", owner)
		}
	}
	for _, owner := range []string{"luxfi", "zooai", "osagepeople", "torusfhe"} {
		if activityOwner(owner, "hanzo") {
			t.Errorf("Hanzo scope counted other brand %s", owner)
		}
		if !activityOwner(owner, "ecosystem") {
			t.Errorf("ecosystem omitted %s", owner)
		}
	}
	if activityOwner("some-unrelated-org", "ecosystem") {
		t.Fatal("unrelated owner counted")
	}
}

func TestPublicHistoryDatesAndSharedCommits(t *testing.T) {
	to := time.Date(2026, 10, 27, 0, 0, 0, 0, time.UTC)
	from := to.AddDate(0, 0, -364)
	out := &api.PublicActivity{Daily: map[string]int{}, Active: map[string]int{}}
	seen := map[string]bool{}
	rows := "shared\t2026-10-26T23:00:00-07:00\tlatest\nbranch\t2026-10-01T12:00:00Z\tother ref\nold\t2025-01-01T00:00:00Z\toutside window\nfuture\t2026-10-28T00:00:00Z\tfuture\nbad\tinvalid\tinvalid"
	for _, name := range []string{"first", "second"} {
		foldHistory(out, activityRepo{repo: &repo_model.Repository{OwnerName: "hanzoai", Name: name}, text: rows}, seen, from, to)
	}
	if out.Daily["2026-10-27"] != 1 || out.Daily["2026-10-01"] != 1 || len(out.Daily) != 2 {
		t.Fatalf("commits must be UTC, windowed and deduplicated: %#v", out.Daily)
	}
	if out.Active30 != 2 || out.Active["2026-10-27"] != 2 {
		t.Fatalf("both repositories were active: %#v", out)
	}
	if len(out.Latest) != 2 || out.Latest[0].Message != "latest" || out.Latest[0].Repo != "hanzoai/first" {
		t.Fatalf("latest links must retain their repository: %#v", out.Latest)
	}
}
