// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package misc

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	repo_model "github.com/hanzoai/git/models/repo"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/setting"
	mirror_service "github.com/hanzoai/git/services/mirror"
)

// maxSyncBody bounds the read: a push payload is a few KiB, and an unbounded
// read ahead of authentication is a memory DoS.
const maxSyncBody = 1 << 20

// Sync is the one entry point for "this repo changed upstream, take it now".
// It exists because an org-level webhook is a single static URL that cannot
// carry a token header; authenticated callers already have the software's
// per-repo mirror-sync APIs, so this adds no second door for them.
//
// Direction is a property of the repo, not of this route — a pull mirror
// fetches, and that fetch propagates to its push mirrors (services/mirror), so
// one upstream push reaches every platform we mirror to in one hop.
//
// Mounted ahead of the session middleware because the credential is the payload
// itself: HMAC-SHA256 over the exact bytes in X-Hub-Signature-256, keyed by
// [mirror] SYNC_SECRET. Fail-closed — an unset secret refuses everything.
//
// A verified event naming a repo we do not mirror is 200, not 404: a delivery
// log is not a repository-existence oracle, and red deliveries for repos we
// deliberately skip would train the reader to ignore red.
func Sync(w http.ResponseWriter, req *http.Request) {
	secret := setting.Mirror.SyncSecret
	if secret == "" {
		http.Error(w, "sync is not configured", http.StatusServiceUnavailable)
		return
	}

	body, err := io.ReadAll(io.LimitReader(req.Body, maxSyncBody))
	if err != nil {
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}

	if !validSignature(secret, req.Header.Get("X-Hub-Signature-256"), body) {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	ownerName, repoName, urls, ok := repoFromPayload(body)
	if !ok {
		_, _ = w.Write([]byte("ok"))
		return
	}

	// The mirror of this upstream: by the name the event gives it, and by its
	// remote, since a mirror may be kept under another owner or name than its
	// upstream's. Every match is queued once.
	queued := map[int64]string{}
	if repo, err := repo_model.GetRepositoryByOwnerAndName(req.Context(), ownerName, repoName); err == nil {
		if _, err := repo_model.GetMirrorByRepoID(req.Context(), repo.ID); err == nil {
			queued[repo.ID] = repo.FullName()
		}
	}
	repos, err := repo_model.GetMirrorReposByOriginalURL(req.Context(), urls...)
	if err != nil {
		// A lookup that failed is not "no such mirror": the sender is told to try
		// again rather than that nothing needed pulling.
		log.Error("sync: mirrors of %s: %v", strings.Join(urls, " "), err)
		http.Error(w, "mirror lookup failed", http.StatusServiceUnavailable)
		return
	}
	for _, repo := range repos {
		queued[repo.ID] = repo.FullName()
	}
	if len(queued) == 0 {
		_, _ = w.Write([]byte("ok"))
		return
	}
	for id, name := range queued {
		mirror_service.AddPullMirrorToQueue(id)
		log.Trace("sync: queued pull for %s", name)
	}
	_, _ = w.Write([]byte("queued"))
}

// repoFromPayload reads the repository an event names: its owner and name, and
// the remotes a mirror of it may have been made from (clone_url and html_url).
func repoFromPayload(body []byte) (ownerName, repoName string, urls []string, ok bool) {
	var payload struct {
		Repository struct {
			FullName string `json:"full_name"`
			CloneURL string `json:"clone_url"`
			HTMLURL  string `json:"html_url"`
		} `json:"repository"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", "", nil, false
	}
	ownerName, repoName, ok = strings.Cut(payload.Repository.FullName, "/")
	if !ok || ownerName == "" || repoName == "" {
		return "", "", nil, false
	}
	for _, u := range []string{payload.Repository.CloneURL, payload.Repository.HTMLURL} {
		if strings.HasPrefix(u, "https://") {
			urls = append(urls, u, strings.TrimSuffix(u, ".git"), strings.TrimSuffix(u, ".git")+".git")
		}
	}
	return ownerName, repoName, urls, true
}

// validSignature reports whether sigHeader is the "sha256=<hex>" HMAC of body
// under secret. Constant-time; a malformed header is simply invalid.
func validSignature(secret, sigHeader string, body []byte) bool {
	hexDigest, ok := strings.CutPrefix(sigHeader, "sha256=")
	if !ok {
		return false
	}
	sent, err := hex.DecodeString(hexDigest)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(sent, mac.Sum(nil))
}
