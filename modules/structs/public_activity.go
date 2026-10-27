// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT
package structs

// PublicCommit is one reachable commit in a public, non-fork repository.
type PublicCommit struct {
	Repo    string `json:"repo"`
	SHA     string `json:"sha"`
	At      string `json:"at"`
	Message string `json:"message"`
	URL     string `json:"url"`
}

// PublicActivity is historical Git activity, not a count of push notifications.
type PublicActivity struct {
	Read          string         `json:"read"`
	Source        string         `json:"source"`
	Scope         string         `json:"scope"`
	From          string         `json:"from"`
	To            string         `json:"to"`
	Complete      bool           `json:"complete"`
	Repositories  int            `json:"repos"`
	Organizations int            `json:"orgs"`
	Active30      int            `json:"active30"`
	Stars         int            `json:"stars"`
	Commits       map[string]int `json:"commits"`
	Daily         map[string]int `json:"daily"`
	Active        map[string]int `json:"active"`
	Latest        []PublicCommit `json:"latest"`
	Failed        int            `json:"failed"`
}
