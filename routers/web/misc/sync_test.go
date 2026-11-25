// Copyright 2026 Hanzo AI, Inc. All rights reserved.
// SPDX-License-Identifier: MIT

package misc

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hanzoai/git/models/db"
	repo_model "github.com/hanzoai/git/models/repo"
	"github.com/hanzoai/git/models/unittest"
	user_model "github.com/hanzoai/git/models/user"
	"github.com/hanzoai/git/modules/gitrepo"
	"github.com/hanzoai/git/modules/setting"
	api "github.com/hanzoai/git/modules/structs"
	"github.com/hanzoai/git/modules/test"
	"github.com/hanzoai/git/services/migrations"
	mirror_service "github.com/hanzoai/git/services/mirror"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const payload = `{"repository":{"full_name":"o/r"}}`

func sign(secret, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(body))
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestValidSignature(t *testing.T) {
	good := sign("s3cr3t", payload)

	assert.True(t, validSignature("s3cr3t", good, []byte(payload)))
	assert.False(t, validSignature("other", good, []byte(payload)), "wrong key")
	assert.False(t, validSignature("s3cr3t", good, []byte(payload+" ")), "tampered body")
	assert.False(t, validSignature("s3cr3t", "", []byte(payload)), "absent header")
	assert.False(t, validSignature("s3cr3t", strings.TrimPrefix(good, "sha256="), []byte(payload)), "unprefixed")
	assert.False(t, validSignature("s3cr3t", "sha256=zz", []byte(payload)), "non-hex")
	assert.False(t, validSignature("", good, []byte(payload)), "empty key never validates")
}

func TestReadVerified(t *testing.T) {
	good := sign("s3cr3t", payload)
	read := func(secret, header, body string) bool {
		_, valid, err := readVerified(secret, header, strings.NewReader(body), 1<<10)
		require.NoError(t, err)
		return valid
	}

	assert.True(t, read("s3cr3t", good, payload))
	assert.False(t, read("other", good, payload), "wrong key")
	assert.False(t, read("s3cr3t", good, payload+" "), "tampered body")
	assert.False(t, read("s3cr3t", "", payload), "absent header")
	assert.False(t, read("s3cr3t", strings.TrimPrefix(good, "sha256="), payload), "unprefixed")
	assert.False(t, read("s3cr3t", "sha256=zz", payload), "non-hex")
	assert.False(t, read("", good, payload), "empty key never validates")
}

// The whole payload is hashed and only the front of it is held.
func TestReadVerifiedKeepsOnlyTheFront(t *testing.T) {
	body := strings.Repeat("0123456789", 1<<19) // 5 MiB
	head, valid, err := readVerified("s3cr3t", sign("s3cr3t", body), strings.NewReader(body), 1<<20)
	require.NoError(t, err)
	assert.True(t, valid)
	assert.Equal(t, body[:1<<20], string(head))

	// A change after what is held still breaks the signature.
	_, valid, err = readVerified("s3cr3t", sign("s3cr3t", body), strings.NewReader(body[:len(body)-1]+"x"), 1<<20)
	require.NoError(t, err)
	assert.False(t, valid)

	// A body shorter than what may be held is held whole.
	head, _, err = readVerified("s3cr3t", sign("s3cr3t", payload), strings.NewReader(payload), 1<<20)
	require.NoError(t, err)
	assert.JSONEq(t, payload, string(head))
}

func TestRepoFromPayload(t *testing.T) {
	owner, repo, urls, ok := repoFromPayload([]byte(payload))
	assert.True(t, ok)
	assert.Equal(t, "o", owner)
	assert.Equal(t, "r", repo)
	assert.Empty(t, urls)

	// The repository is read wherever it falls in the front of the payload, after other fields too.
	owner, repo, _, ok = repoFromPayload([]byte(`{"ref":"refs/heads/main","commits":[{"id":"a"}],"repository":{"id":1,"full_name":"o/r"},"sender":{}}`))
	assert.True(t, ok)
	assert.Equal(t, "o", owner)
	assert.Equal(t, "r", repo)

	// A mirror kept under another name is found by its remote, however the
	// mirror spelled it.
	const renamed = `{"repository":{"full_name":"hanzo-docs/docs","clone_url":"https://github.com/hanzo-docs/docs.git","html_url":"https://github.com/hanzo-docs/docs"}}`
	_, _, urls, ok = repoFromPayload([]byte(renamed))
	assert.True(t, ok)
	assert.Contains(t, urls, "https://github.com/hanzo-docs/docs.git")
	assert.Contains(t, urls, "https://github.com/hanzo-docs/docs")

	for name, body := range map[string]string{
		"ping":          `{"zen":"Design for failure."}`,
		"no slash":      `{"repository":{"full_name":"lonely"}}`,
		"empty owner":   `{"repository":{"full_name":"/r"}}`,
		"empty repo":    `{"repository":{"full_name":"o/"}}`,
		"not an event":  `not json`,
		"cut short":     `{"ref":"refs/heads/main","commits":[{"id":"a"`,
		"not an object": `["repository"]`,
	} {
		_, _, _, ok := repoFromPayload([]byte(body))
		assert.False(t, ok, name)
	}
}

func post(t *testing.T, body, sigHeader string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
	if sigHeader != "" {
		req.Header.Set("X-Hub-Signature-256", sigHeader)
	}
	w := httptest.NewRecorder()
	Sync(w, req)
	return w
}

func TestSyncFailsClosed(t *testing.T) {
	// No secret: refuse everything, including a payload that would verify
	// under some other key.
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "")()
	assert.Equal(t, http.StatusServiceUnavailable, post(t, payload, sign("k", payload)).Code)
}

func TestSyncRejectsUnsigned(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()

	assert.Equal(t, http.StatusUnauthorized, post(t, payload, "").Code, "missing signature")
	assert.Equal(t, http.StatusUnauthorized, post(t, payload, sign("wrong", payload)).Code, "wrong key")
	assert.Equal(t, http.StatusUnauthorized, post(t, payload+" ", sign("s3cr3t", payload)).Code, "tampered body")
}

func TestSyncPingIsBenign(t *testing.T) {
	// A signed event naming no repository must be a 200 no-op, so the hook
	// shows healthy upstream.
	const ping = `{"zen":"Design for failure."}`
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()

	w := post(t, ping, sign("s3cr3t", ping))
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
}

// queued records what Sync queues, and answers for the tests that call it.
func queued(t *testing.T) (pulls, inbound *[]int64) {
	t.Helper()
	pulls, inbound = new([]int64), new([]int64)
	t.Cleanup(test.MockVariableValue(&queuePull, func(id int64) { *pulls = append(*pulls, id) }))
	t.Cleanup(test.MockVariableValue(&queueInbound, func(id int64) { *inbound = append(*inbound, id) }))
	t.Cleanup(test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t"))
	return pulls, inbound
}

// event delivers a signed GitHub event of the given kind about a repository.
func event(t *testing.T, kind, fullName string) *httptest.ResponseRecorder {
	t.Helper()
	body := `{"repository":{"full_name":"` + fullName + `"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", sign("s3cr3t", body))
	req.Header.Set("X-GitHub-Event", kind)
	w := httptest.NewRecorder()
	Sync(w, req)
	return w
}

func TestSyncQueuesInboundForRegularRepo(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, inbound := queued(t)

	// user2/repo1 is a regular repo; the second mirror is the one that points at the event's repository.
	other := &repo_model.PushMirror{RepoID: 1, RemoteName: "elsewhere", RemoteAddress: "https://github.com/user2/unrelated"}
	match := &repo_model.PushMirror{RepoID: 1, RemoteName: "github", RemoteAddress: "https://token@github.com/User2/Repo1.git"}
	require.NoError(t, db.Insert(t.Context(), other))
	require.NoError(t, db.Insert(t.Context(), match))

	w := event(t, "push", "user2/repo1")

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "queued", w.Body.String())
	assert.Equal(t, []int64{match.ID}, *inbound)
	assert.Empty(t, *pulls)
}

func TestSyncIgnoresRegularRepoWithoutMatchingPushMirror(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, inbound := queued(t)

	w := event(t, "push", "user2/repo1")
	assert.Equal(t, "ok", w.Body.String(), "no push mirror")

	// A push mirror to somewhere else, or to another repository, is not the way back in.
	for _, address := range []string{"https://gitlab.com/user2/repo1", "https://github.com/user2/repo2", "https://github.com/org3/repo1"} {
		require.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 1, RemoteName: "r", RemoteAddress: address}))
	}
	w = event(t, "push", "user2/repo1")
	assert.Equal(t, "ok", w.Body.String(), "push mirrors to other repositories")

	w = event(t, "push", "user2/nonesuch")
	assert.Equal(t, "ok", w.Body.String(), "unknown repository")

	assert.Empty(t, *inbound)
	assert.Empty(t, *pulls)
}

func TestSyncQueuesPullForMirrorRepo(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, inbound := queued(t)

	// org3/repo5 has a pull mirror row; a push mirror beside it must not turn the pull into an inbound sync.
	require.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 5, RemoteName: "github", RemoteAddress: "https://github.com/org3/repo5"}))

	w := event(t, "push", "org3/repo5")

	assert.Equal(t, "queued", w.Body.String())
	assert.Equal(t, []int64{5}, *pulls)
	assert.Empty(t, *inbound)
}

func TestSyncQueuesPullByOriginalURL(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, inbound := queued(t)

	// org3/repo5 mirrors an upstream named under a different org/repo on GitHub.
	m := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
	require.NoError(t, mirror_service.UpdateAddress(t.Context(), m, "https://github.com/hanzo-docs/docs.git"))

	w := postEvent(t, "push", `{"repository":{"full_name":"hanzo-docs/docs","clone_url":"https://github.com/hanzo-docs/docs.git","html_url":"https://github.com/hanzo-docs/docs"}}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "queued", w.Body.String())
	assert.Equal(t, []int64{5}, *pulls)
	assert.Empty(t, *inbound)
}

func TestSyncActsOnlyOnEventsThatChangeRefs(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, inbound := queued(t)
	require.NoError(t, db.Insert(t.Context(), &repo_model.PushMirror{RepoID: 1, RemoteName: "github", RemoteAddress: "https://github.com/user2/repo1"}))

	// Anyone can star, fork or comment, so none of those may start a fetch.
	for _, kind := range []string{"star", "watch", "fork", "ping", "issues", "pull_request", "issue_comment", "check_run", "release", ""} {
		w := event(t, kind, "user2/repo1")
		assert.Equal(t, http.StatusOK, w.Code, kind)
		assert.Equal(t, "ok", w.Body.String(), kind)
	}
	assert.Empty(t, *inbound)
	assert.Empty(t, *pulls)

	for _, kind := range []string{"push", "create", "delete"} {
		assert.Equal(t, "queued", event(t, kind, "user2/repo1").Body.String(), kind)
	}
	assert.Len(t, *inbound, 3)
}

// GitHub sends payloads of up to 25 MiB; one past a megabyte must still verify.
func TestSyncReadsALargePayload(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, _ := queued(t)

	body := `{"repository":{"full_name":"org3/repo5"},"padding":"` + strings.Repeat("x", 20<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", sign("s3cr3t", body))
	req.Header.Set("X-GitHub-Event", "push")
	w := httptest.NewRecorder()
	Sync(w, req)

	assert.Equal(t, "queued", w.Body.String())
	assert.Equal(t, []int64{5}, *pulls)
}

func TestSyncRefusesWhatIsTooLargeOrUnsigned(t *testing.T) {
	unittest.PrepareTestEnv(t)
	pulls, _ := queued(t)
	deliver := func(body, signature string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
		req.Header.Set("X-Hub-Signature-256", signature)
		req.Header.Set("X-GitHub-Event", "push")
		w := httptest.NewRecorder()
		Sync(w, req)
		return w
	}

	big := `{"repository":{"full_name":"org3/repo5"},"padding":"` + strings.Repeat("x", 26<<20) + `"}`
	assert.Equal(t, http.StatusRequestEntityTooLarge, deliver(big, sign("s3cr3t", big)).Code)

	// Signed over all of it, not just the front the repository is read from.
	body := `{"repository":{"full_name":"org3/repo5"},"padding":"` + strings.Repeat("x", 3<<20) + `"}`
	signature := sign("s3cr3t", body)
	assert.Equal(t, http.StatusUnauthorized, deliver(body+" ", signature).Code)

	assert.Empty(t, *pulls)
}

func postEvent(t *testing.T, event, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", event)
	req.Header.Set("X-Hub-Signature-256", sign("s3cr3t", body))
	w := httptest.NewRecorder()
	Sync(w, req)
	return w
}

// githubMirrorOf points the fixture mirror org3/repo5 at github.com/org3/repo5,
// making it a mirror this route owns.
func githubMirrorOf(t *testing.T) *repo_model.Mirror {
	t.Helper()
	m := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
	require.NoError(t, mirror_service.UpdateAddress(t.Context(), m, "https://github.com/org3/repo5.git"))
	return m
}

// recordMigrations stands in for the first fetch, which would reach github.com.
func recordMigrations(t *testing.T) chan migrations.MigrateOptions {
	t.Helper()
	calls := make(chan migrations.MigrateOptions, 4)
	t.Cleanup(test.MockVariableValue(&migrate, func(_, _ *user_model.User, opts migrations.MigrateOptions) {
		calls <- opts
	}))
	return calls
}

func TestSyncRepositoryEventRejectsUnsigned(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	calls := recordMigrations(t)

	const body = `{"action":"created","repository":{"full_name":"org3/estate"}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/sync", strings.NewReader(body))
	req.Header.Set("X-GitHub-Event", "repository")
	req.Header.Set("X-Hub-Signature-256", sign("wrong", body))
	w := httptest.NewRecorder()
	Sync(w, req)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
	unittest.AssertNotExistsBean(t, &repo_model.Repository{OwnerID: 3, LowerName: "estate"})
	assert.Empty(t, calls)
}

func TestSyncRepositoryCreatedMakesMirror(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	calls := recordMigrations(t)

	w := postEvent(t, "repository", `{"action":"created","repository":{"full_name":"org3/Estate","private":true,"fork":false,"description":"the estate"}}`)
	assert.Equal(t, http.StatusAccepted, w.Code)
	assert.Equal(t, "migrating", w.Body.String())

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{OwnerID: 3, LowerName: "estate"})
	assert.Equal(t, "Estate", repo.Name)
	assert.True(t, repo.IsMirror)
	assert.True(t, repo.IsPrivate)
	assert.Equal(t, "the estate", repo.Description)
	assert.Equal(t, "https://github.com/org3/Estate.git", repo.OriginalURL)
	assert.Equal(t, api.PlainGitService, repo.OriginalServiceType)
	assert.Equal(t, repo_model.RepositoryBeingMigrated, repo.Status)

	select {
	case opts := <-calls:
		assert.Equal(t, repo.ID, opts.MigrateToRepoID)
		assert.Equal(t, "https://github.com/org3/Estate.git", opts.CloneAddr)
		assert.Equal(t, opts.CloneAddr, opts.OriginalURL)
		assert.Equal(t, "Estate", opts.RepoName)
		assert.True(t, opts.Mirror)
		assert.True(t, opts.Private)
		assert.False(t, opts.LFS)
		assert.Equal(t, "24h", opts.MirrorInterval)
		assert.Equal(t, api.PlainGitService, opts.GitServiceType)
		assert.Empty(t, opts.AuthUsername+opts.AuthPassword+opts.AuthToken, "no credential in the remote")
	case <-time.After(5 * time.Second):
		t.Fatal("the first fetch was never started")
	}

	// GitHub sends unarchived and transferred for a repository that may
	// already be here; a name that is taken is left as it is.
	for _, action := range []string{"created", "unarchived", "transferred"} {
		w = postEvent(t, "repository", `{"action":"`+action+`","repository":{"full_name":"org3/estate"}}`)
		assert.Equal(t, http.StatusOK, w.Code, action)
		assert.Equal(t, "ok", w.Body.String(), action)
	}
	assert.Empty(t, calls)
}

func TestSyncRepositoryCreatedSkips(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	calls := recordMigrations(t)

	for name, tc := range map[string]struct{ body, owner, repo string }{
		"fork":            {`{"action":"created","repository":{"full_name":"org3/forked","fork":true}}`, "org3", "forked"},
		"user, not org":   {`{"action":"created","repository":{"full_name":"user2/estate"}}`, "user2", "estate"},
		"org not here":    {`{"action":"created","repository":{"full_name":"nobody-here/estate"}}`, "nobody-here", "estate"},
		"transferred out": {`{"action":"transferred","repository":{"full_name":"nobody-here/repo5"}}`, "nobody-here", "repo5"},
	} {
		w := postEvent(t, "repository", tc.body)
		assert.Equal(t, http.StatusOK, w.Code, name)
		assert.Equal(t, "ok", w.Body.String(), name)
		_, err := repo_model.GetRepositoryByOwnerAndName(t.Context(), tc.owner, tc.repo)
		assert.True(t, repo_model.IsErrRepoNotExist(err), name)
	}
	assert.Empty(t, calls)
}

func TestSyncRepositoryRenamedFollowsGitHub(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	m := githubMirrorOf(t)

	w := postEvent(t, "repository", `{"action":"renamed","repository":{"full_name":"org3/repo5-next"},"changes":{"repository":{"name":{"from":"repo5"}}}}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "renamed", w.Body.String())

	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	assert.Equal(t, "repo5-next", repo.Name)
	assert.Equal(t, "repo5-next", repo.LowerName)
	assert.Equal(t, "https://github.com/org3/repo5-next.git", repo.OriginalURL)

	redirect, err := repo_model.LookupRedirect(t.Context(), 3, "repo5")
	require.NoError(t, err)
	assert.Equal(t, int64(5), redirect, "the old name still reaches the mirror")

	exists, err := gitrepo.IsRepositoryExist(t.Context(), repo)
	require.NoError(t, err)
	assert.True(t, exists, "the repository moved on disk with its name")
	remote, err := gitrepo.GitRemoteGetURL(t.Context(), repo, m.GetRemoteName())
	require.NoError(t, err)
	assert.Equal(t, "https://github.com/org3/repo5-next.git", remote.String())
}

func TestSyncRepositoryRenamedLeavesOthers(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()

	t.Run("mirror of something else", func(t *testing.T) {
		unittest.PrepareTestEnv(t)
		m := unittest.AssertExistsAndLoadBean(t, &repo_model.Mirror{RepoID: 5})
		require.NoError(t, mirror_service.UpdateAddress(t.Context(), m, "https://github.com/elsewhere/repo5.git"))

		w := postEvent(t, "repository", `{"action":"renamed","repository":{"full_name":"org3/repo5-next"},"changes":{"repository":{"name":{"from":"repo5"}}}}`)
		assert.Equal(t, "ok", w.Body.String())
		assert.Equal(t, "repo5", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).Name)
	})

	t.Run("new name taken", func(t *testing.T) {
		unittest.PrepareTestEnv(t)
		githubMirrorOf(t)

		w := postEvent(t, "repository", `{"action":"renamed","repository":{"full_name":"org3/repo3"},"changes":{"repository":{"name":{"from":"repo5"}}}}`)
		assert.Equal(t, "ok", w.Body.String())
		repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
		assert.Equal(t, "repo5", repo.Name)
		assert.Equal(t, "https://github.com/org3/repo5.git", repo.OriginalURL)
		assert.Equal(t, "repo3", unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3}).Name)
	})
}

func TestSyncRepositoryVisibilityFollowsGitHub(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	githubMirrorOf(t)
	require.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsPrivate)

	w := postEvent(t, "repository", `{"action":"publicized","repository":{"full_name":"org3/repo5","private":false}}`)
	assert.Equal(t, "updated", w.Body.String())
	assert.False(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsPrivate)

	w = postEvent(t, "repository", `{"action":"privatized","repository":{"full_name":"org3/repo5","private":true}}`)
	assert.Equal(t, "updated", w.Body.String())
	assert.True(t, unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5}).IsPrivate)

	w = postEvent(t, "repository", `{"action":"privatized","repository":{"full_name":"org3/repo5","private":true}}`)
	assert.Equal(t, "ok", w.Body.String(), "already private")
}

// A repository here under the same name that is not a mirror is someone's
// own work, whatever its original_url says, and no event touches it.
func TestSyncRepositoryLeavesNonMirror(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	require.False(t, repo.IsMirror)
	repo.OriginalURL = "https://github.com/org3/repo3.git"
	require.NoError(t, repo_model.UpdateRepositoryColsNoAutoTime(t.Context(), repo, "original_url"))

	for _, body := range []string{
		`{"action":"publicized","repository":{"full_name":"org3/repo3"}}`,
		`{"action":"privatized","repository":{"full_name":"org3/repo3"}}`,
		`{"action":"renamed","repository":{"full_name":"org3/repo3-next"},"changes":{"repository":{"name":{"from":"repo3"}}}}`,
		`{"action":"deleted","repository":{"full_name":"org3/repo3"}}`,
	} {
		w := postEvent(t, "repository", body)
		assert.Equal(t, http.StatusOK, w.Code, body)
		assert.Equal(t, "ok", w.Body.String(), body)
	}
	after := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 3})
	assert.Equal(t, repo.Name, after.Name)
	assert.Equal(t, repo.IsPrivate, after.IsPrivate)
}

func TestSyncRepositoryDeletedKeepsMirror(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	githubMirrorOf(t)

	w := postEvent(t, "repository", `{"action":"deleted","repository":{"full_name":"org3/repo5"}}`)
	assert.Equal(t, http.StatusOK, w.Code)
	assert.Equal(t, "ok", w.Body.String())
	repo := unittest.AssertExistsAndLoadBean(t, &repo_model.Repository{ID: 5})
	exists, err := gitrepo.IsRepositoryExist(t.Context(), repo)
	require.NoError(t, err)
	assert.True(t, exists)
}

// Only push/create/delete queue a ref sync; any other event GitHub delivers is
// answered and left alone, even when it names a mirror.
func TestSyncIgnoresOtherEvents(t *testing.T) {
	defer test.MockVariableValue(&setting.Mirror.SyncSecret, "s3cr3t")()
	unittest.PrepareTestEnv(t)
	githubMirrorOf(t)

	for _, event := range []string{"ping", "issues", "star"} {
		w := postEvent(t, event, `{"action":"created","repository":{"full_name":"org3/repo5","clone_url":"https://github.com/org3/repo5.git"}}`)
		assert.Equal(t, http.StatusOK, w.Code, event)
		assert.Equal(t, "ok", w.Body.String(), event)
	}
}
