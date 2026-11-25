// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package misc

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	stdjson "encoding/json" //nolint:depguard // modules/json has no token stream, which is how the repository is found without reading the whole payload
	"errors"
	"io"
	"net/http"
	"strings"

	repo_model "github.com/hanzoai/git/models/repo"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/graceful"
	"github.com/hanzoai/git/modules/json"
	"github.com/hanzoai/git/modules/log"
	"github.com/hanzoai/git/modules/setting"
	api "github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/modules/util"
	"github.com/hanzoai/git/services/migrations"
	mirror_service "github.com/hanzoai/git/services/mirror"
	notify_service "github.com/hanzoai/git/services/notify"
	repo_service "github.com/hanzoai/git/services/repository"
)

const (
	// maxSyncBody bounds the read: GitHub caps a webhook payload at 25 MiB, and an
	// unbounded read ahead of authentication is a memory DoS.
	maxSyncBody = 25 << 20
	// keepSyncBody is how much of the payload is held to read the repository from.
	// The rest is only hashed, so the memory a delivery takes does not grow with it.
	keepSyncBody = 1 << 20
)

// Sync is the one entry point for "this repo changed upstream, take it now".
// It exists because an org-level webhook is a single static URL that cannot
// carry a token header; authenticated callers already have the software's
// per-repo mirror-sync APIs, so this adds no second door for them.
//
// Direction is a property of the repo, not of this route — a pull mirror
// fetches, and that fetch propagates to its push mirrors (services/mirror), so
// one upstream push reaches every platform we mirror to in one hop. A regular
// repo pushes to its platform through a push mirror; when that platform is the
// one speaking, the event brings what it gained in from the push mirror's remote
// as pushes by the sync user, so a push to either side reaches the other.
//
// Mounted ahead of the session middleware because the credential is the payload
// itself: HMAC-SHA256 over the exact bytes in X-Hub-Signature-256, keyed by
// [mirror] SYNC_SECRET. Fail-closed — an unset secret refuses everything.
//
// Only push, create, and delete change refs, so only those fetch; a repository
// event follows the repository's life (syncRepository); every other verified
// event is answered and ignored.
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

	head, valid, err := readVerified(secret, req.Header.Get("X-Hub-Signature-256"), http.MaxBytesReader(w, req.Body, maxSyncBody), keepSyncBody)
	if err != nil {
		if _, tooBig := errors.AsType[*http.MaxBytesError](err); tooBig {
			http.Error(w, "payload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "unreadable body", http.StatusBadRequest)
		return
	}
	if !valid {
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	switch req.Header.Get("X-GitHub-Event") {
	case "push", "create", "delete":
		syncRefs(req.Context(), w, head)
	case "repository":
		syncRepository(req.Context(), w, head)
	default:
		_, _ = w.Write([]byte("ok"))
	}
}

// The queue entry points, held in variables so a test can see what was queued
// without running a sync.
var (
	queuePull    = mirror_service.AddPullMirrorToEventQueue
	queueInbound = mirror_service.AddInboundMirrorToEventQueue
)

// syncRefs queues a pull of every pull mirror of the repository named in head,
// and for a regular repository with a matching GitHub push mirror queues an
// inbound sync on the event queue.
func syncRefs(ctx context.Context, w http.ResponseWriter, head []byte) {
	ownerName, repoName, urls, ok := repoFromPayload(head)
	if !ok {
		// An event naming no repository: a ping, or one we do not act on.
		_, _ = w.Write([]byte("ok"))
		return
	}

	// Pull mirrors of this upstream: by the name the event gives it, and by its
	// remote, since a mirror may be kept under another owner or name than its
	// upstream's. Every match is queued once.
	queuedPulls := map[int64]string{}
	var inboundMirror *repo_model.PushMirror
	var inboundRepoName string

	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, ownerName, repoName)
	switch {
	case err == nil:
		_, mErr := repo_model.GetMirrorByRepoID(ctx, repo.ID)
		switch {
		case mErr == nil:
			queuedPulls[repo.ID] = repo.FullName()
		case errors.Is(mErr, repo_model.ErrMirrorNotExist):
			// Regular repository: check for a push mirror to the same GitHub repository.
			if m := mirror_service.GitHubPushMirror(ctx, repo); m != nil {
				inboundMirror = m
				inboundRepoName = repo.FullName()
			}
		default:
			// Not "no mirror": say so, so GitHub shows the delivery red and can redeliver it.
			log.Error("sync: unable to read the mirror of %s: %v", repo.FullName(), mErr)
			http.Error(w, "try again", http.StatusInternalServerError)
			return
		}
	case repo_model.IsErrRepoNotExist(err):
		// Not found by owner/name; still check mirrors mapped by original_url below.
	default:
		log.Error("sync: lookup %s/%s: %v", ownerName, repoName, err)
		http.Error(w, "try again", http.StatusInternalServerError)
		return
	}

	if len(urls) > 0 {
		repos, err := repo_model.GetMirrorReposByOriginalURL(ctx, urls...)
		if err != nil {
			// A lookup that failed is not "no such mirror": the sender is told to try
			// again rather than that nothing needed pulling.
			log.Error("sync: mirrors of %s: %v", strings.Join(urls, " "), err)
			http.Error(w, "mirror lookup failed", http.StatusServiceUnavailable)
			return
		}
		for _, r := range repos {
			queuedPulls[r.ID] = r.FullName()
		}
	}

	if len(queuedPulls) == 0 && inboundMirror == nil {
		_, _ = w.Write([]byte("ok"))
		return
	}
	for id, name := range queuedPulls {
		queuePull(id)
		log.Trace("sync: queued pull for %s", name)
	}
	if inboundMirror != nil {
		queueInbound(inboundMirror.ID)
		log.Trace("sync: queued inbound for %s", inboundRepoName)
	}
	_, _ = w.Write([]byte("queued"))
}

// repositoryEvent is what this route reads of GitHub's repository event.
type repositoryEvent struct {
	Action     string `json:"action"`
	Repository struct {
		FullName    string `json:"full_name"`
		Private     bool   `json:"private"`
		Fork        bool   `json:"fork"`
		Description string `json:"description"`
	} `json:"repository"`
	Changes struct {
		Repository struct {
			Name struct {
				From string `json:"from"`
			} `json:"name"`
		} `json:"repository"`
	} `json:"changes"`
}

// syncRepository follows a GitHub repository's life on its mirror here: one
// that appears in an organization this forge holds gets a mirror, a rename
// renames the mirror, a change of visibility changes the mirror's. A deletion
// deletes nothing. Every change lands only on a repository this route owns, a
// pull mirror of exactly that GitHub repository (githubMirror), so a same-named
// repository kept here for any other reason is never touched.
func syncRepository(ctx context.Context, w http.ResponseWriter, body []byte) {
	var ev repositoryEvent
	if err := json.Unmarshal(body, &ev); err != nil {
		_, _ = w.Write([]byte("ok"))
		return
	}
	ownerName, repoName, ok := strings.Cut(ev.Repository.FullName, "/")
	if !ok || ownerName == "" || repoName == "" {
		_, _ = w.Write([]byte("ok"))
		return
	}

	var (
		answer = "ok"
		err    error
	)
	switch ev.Action {
	case "created", "unarchived", "transferred":
		answer, err = mirrorRepository(ctx, ownerName, repoName, ev)
	case "renamed":
		answer, err = renameMirror(ctx, ownerName, ev.Changes.Repository.Name.From, repoName)
	case "publicized", "privatized":
		answer, err = setMirrorPrivate(ctx, ownerName, repoName, ev.Action == "privatized")
	case "deleted":
		log.Info("sync: github.com/%s was deleted; its mirror here, if any, is kept", ev.Repository.FullName)
	}
	if err != nil {
		// Red, so the delivery can be sent again once the forge can act on it.
		log.Error("sync: %s github.com/%s: %v", ev.Action, ev.Repository.FullName, err)
		http.Error(w, ev.Action+" failed", http.StatusServiceUnavailable)
		return
	}
	if answer == "migrating" {
		w.WriteHeader(http.StatusAccepted)
	}
	_, _ = w.Write([]byte(answer))
}

// mirrorRepository makes <owner>/<name> here a pull mirror of the GitHub
// repository, the way the estate's mirrors are made through the migrate API:
// plain git, no credential in the remote (the forge's github.com credential
// helper supplies one at fetch time), no LFS, a daily interval, and GitHub's
// visibility. Only an organization this forge holds gets one, and only under a
// name that is free here. A fork gets none: the payload cannot say whether it
// is ahead of its parent, so the daily sweep decides forks.
//
// The row is made here and the first fetch runs past the request, so GitHub's
// delivery is answered at once with 202.
func mirrorRepository(ctx context.Context, ownerName, repoName string, ev repositoryEvent) (string, error) {
	if ev.Repository.Fork {
		return "ok", nil
	}
	if !setting.Mirror.Enabled || setting.Mirror.DisableNewPull || setting.Repository.DisableMigrations {
		log.Info("sync: new pull mirrors are disabled; github.com/%s/%s is not mirrored", ownerName, repoName)
		return "ok", nil
	}
	owner, err := user_model.GetUserByName(ctx, ownerName)
	if errors.Is(err, util.ErrNotExist) {
		return "ok", nil
	} else if err != nil {
		return "", err
	}
	if !owner.IsOrganization() {
		return "ok", nil
	}
	if taken, err := repo_model.IsRepositoryModelExist(ctx, owner, repoName); err != nil {
		return "", err
	} else if taken {
		return "ok", nil
	}

	// The forge acts on its own behalf, as the dump restore does: through its
	// first administrator.
	doer, err := user_model.GetAdminUser(ctx)
	if err != nil {
		return "", err
	}
	remote := githubURL(ownerName, repoName)
	opts := migrations.MigrateOptions{
		OriginalURL:    remote,
		CloneAddr:      remote,
		RepoName:       repoName,
		Description:    ev.Repository.Description,
		Private:        ev.Repository.Private || setting.Repository.ForcePrivate,
		Mirror:         true,
		GitServiceType: api.PlainGitService,
		MirrorInterval: "24h",
	}
	repo, err := repo_service.CreateRepositoryDirectly(ctx, doer, owner, repo_service.CreateRepoOptions{
		Name:           repoName,
		Description:    opts.Description,
		OriginalURL:    remote,
		GitServiceType: opts.GitServiceType,
		IsPrivate:      opts.Private,
		IsMirror:       true,
		Status:         repo_model.RepositoryBeingMigrated,
	}, false)
	if errors.Is(err, util.ErrAlreadyExist) {
		return "ok", nil // another delivery made it first
	} else if err != nil {
		return "", err
	}
	opts.MigrateToRepoID = repo.ID
	go migrate(doer, owner, opts)
	return "migrating", nil
}

// migrate is a new mirror's first fetch. It runs on the server's own context
// rather than the request's, so GitHub hanging up does not cut it short. A
// variable so a test sees it called without reaching github.com.
var migrate = func(doer, owner *user_model.User, opts migrations.MigrateOptions) {
	ctx := graceful.GetManager().HammerContext()
	// The row was made for this fetch and holds nothing else; without it the
	// next event, or the daily sweep, can try again.
	discard := func(cause any) {
		log.Error("sync: mirror %s/%s from %s: %v", owner.Name, opts.RepoName, opts.OriginalURL, cause)
		if err := repo_service.DeleteRepositoryDirectly(context.WithoutCancel(ctx), opts.MigrateToRepoID); err != nil {
			log.Error("sync: remove the unfinished mirror %s/%s: %v", owner.Name, opts.RepoName, err)
		}
	}
	defer func() {
		if r := recover(); r != nil {
			discard(r)
		}
	}()
	repo, err := migrations.MigrateRepository(ctx, doer, owner.Name, opts, nil)
	if err != nil {
		discard(err)
		return
	}
	notify_service.MigrateRepository(ctx, doer, owner, repo)
}

// renameMirror follows a rename on GitHub: the mirror of <owner>/<from> takes
// the new name, keeping a redirect from the old one, and fetches from the new
// address. A name already taken here leaves everything as it is.
func renameMirror(ctx context.Context, ownerName, from, to string) (string, error) {
	if from == "" || strings.EqualFold(from, to) {
		return "ok", nil
	}
	m, err := githubMirror(ctx, ownerName, from)
	if errors.Is(err, util.ErrNotExist) {
		return "ok", nil
	} else if err != nil {
		return "", err
	}
	doer, err := user_model.GetAdminUser(ctx)
	if err != nil {
		return "", err
	}
	repo := m.Repo
	if err := repo_service.ChangeRepositoryName(ctx, doer, repo, to); errors.Is(err, util.ErrAlreadyExist) {
		return "ok", nil
	} else if err != nil {
		return "", err
	}
	if err := repo_service.UpdateRepository(ctx, repo, false); err != nil {
		return "", err
	}
	if err := mirror_service.UpdateAddress(ctx, m, githubURL(ownerName, to)); err != nil {
		return "", err
	}
	return "renamed", nil
}

// setMirrorPrivate gives the mirror the visibility its GitHub repository took.
func setMirrorPrivate(ctx context.Context, ownerName, repoName string, private bool) (string, error) {
	m, err := githubMirror(ctx, ownerName, repoName)
	if errors.Is(err, util.ErrNotExist) {
		return "ok", nil
	} else if err != nil {
		return "", err
	}
	if m.Repo.IsPrivate == private {
		return "ok", nil
	}
	if err := repo_service.MakeRepoPrivate(ctx, m.Repo, private); err != nil {
		return "", err
	}
	return "updated", nil
}

// githubMirror is the pull mirror here of github.com/<owner>/<name>, under that
// same owner and name. Any other repository of that name, a mirror of
// something else included, is reported as not existing: this route does not
// touch it.
func githubMirror(ctx context.Context, ownerName, repoName string) (*repo_model.Mirror, error) {
	repo, err := repo_model.GetRepositoryByOwnerAndName(ctx, ownerName, repoName)
	if err != nil {
		return nil, err
	}
	if !repo.IsMirror || !isGitHubRemote(repo.OriginalURL, ownerName, repoName) {
		return nil, util.NewNotExistErrorf("%s is not the mirror of github.com/%s/%s", repo.FullName(), ownerName, repoName)
	}
	m, err := repo_model.GetMirrorByRepoID(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	m.Repo = repo
	return m, nil
}

// githubURL is the remote an estate mirror fetches from.
func githubURL(ownerName, repoName string) string {
	return "https://github.com/" + ownerName + "/" + repoName + ".git"
}

// isGitHubRemote reports whether remote is github.com/<owner>/<name>, with or
// without .git, in any case.
func isGitHubRemote(remote, ownerName, repoName string) bool {
	u := githubURL(ownerName, repoName)
	return strings.EqualFold(remote, u) || strings.EqualFold(remote, strings.TrimSuffix(u, ".git"))
}

// repoFromPayload reads the repository an event names: its owner and name, and
// the remotes a mirror of it may have been made from (clone_url and html_url).
// It reads from the start of the payload and stops at the repository, so a
// payload cut short after it is still read: GitHub puts the repository ahead of
// the commits.
func repoFromPayload(head []byte) (ownerName, repoName string, urls []string, ok bool) {
	dec := stdjson.NewDecoder(bytes.NewReader(head))
	if tok, err := dec.Token(); err != nil || tok != stdjson.Delim('{') {
		return "", "", nil, false
	}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return "", "", nil, false
		}
		if key != "repository" {
			var skip stdjson.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return "", "", nil, false
			}
			continue
		}
		var repository struct {
			FullName string `json:"full_name"`
			CloneURL string `json:"clone_url"`
			HTMLURL  string `json:"html_url"`
		}
		if err := dec.Decode(&repository); err != nil {
			return "", "", nil, false
		}
		ownerName, repoName, ok = strings.Cut(repository.FullName, "/")
		if !ok || ownerName == "" || repoName == "" {
			return "", "", nil, false
		}
		for _, u := range []string{repository.CloneURL, repository.HTMLURL} {
			if strings.HasPrefix(u, "https://") {
				urls = append(urls, u, strings.TrimSuffix(u, ".git"), strings.TrimSuffix(u, ".git")+".git")
			}
		}
		return ownerName, repoName, urls, true
	}
	return "", "", nil, false
}

// validSignature reports whether sigHeader is the "sha256=<hex>" HMAC of body
// under secret. Constant-time; a malformed header is simply invalid.
func validSignature(secret, sigHeader string, body []byte) bool {
	if secret == "" {
		return false
	}
	_, valid, err := readVerified(secret, sigHeader, bytes.NewReader(body), 0)
	return err == nil && valid
}

// readVerified reads all of body through the HMAC under secret, and reports
// whether sigHeader, "sha256=<hex>", is the signature of every byte of it. It
// returns the first keep bytes of the body, no more, whatever its size. A
// malformed header is invalid without reading anything.
func readVerified(secret, sigHeader string, body io.Reader, keep int) (head []byte, valid bool, err error) {
	if secret == "" {
		return nil, false, nil
	}
	hexDigest, ok := strings.CutPrefix(sigHeader, "sha256=")
	if !ok {
		return nil, false, nil
	}
	sent, err := hex.DecodeString(hexDigest)
	if err != nil {
		return nil, false, nil
	}

	mac := hmac.New(sha256.New, []byte(secret))
	var kept bytes.Buffer
	if _, err := io.Copy(io.MultiWriter(mac, &limitedWriter{buf: &kept, left: keep}), body); err != nil {
		return nil, false, err
	}
	return kept.Bytes(), hmac.Equal(sent, mac.Sum(nil)), nil
}

// limitedWriter keeps the first left bytes written to it and drops the rest, without failing.
type limitedWriter struct {
	buf  *bytes.Buffer
	left int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if w.left > 0 {
		n := min(len(p), w.left)
		w.buf.Write(p[:n])
		w.left -= n
	}
	return len(p), nil
}
