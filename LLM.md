# Forge — `github.com/hanzoai/git`

The rebranded **fork** that serves `git.hanzo.ai`: IAM-native code hosting
for the Hanzo / Lux / Zoo orgs, with native GitHub-Actions-compatible CI.

## What it is

- **Base:** upstream **1.26.4** (see the `CHANGELOG.md` top entry).
  Module path forked to `github.com/hanzoai/git`. The daemon is **`gitd`**
  (`/app/git/gitd`, wrapper `/usr/local/bin/gitd`); upstream's CLI subcommands
  are intact under the new name (`gitd admin auth …`, `gitd migrate`).

  **`/usr/local/bin/gitd` is load-bearing, not cosmetic.** It is what
  `setting.AppPath` resolves to, and AppPath is written verbatim into every
  repository's `hooks/<hook>.d/gitd` delegate. The outer `hooks/<hook>` script
  runs EVERY executable in `<hook>.d/` and rejects the push if any exits
  non-zero, so moving that path — or leaving a delegate from an older binary
  name behind — breaks pushes. Both are handled automatically:
  `routers.syncAppConfForGit` re-runs `SyncRepositoryHooks` over every repo when
  AppPath changes, *before* the web listener opens, and `createDelegateHooks`
  deletes `legacyDelegateHookNames`. `gitd admin regenerate hooks` is the manual
  lever. Anything outside this repo that invokes the binary by absolute path —
  notably the `oauth-sync` init container in `hanzoai/universe` — must be
  updated in the SAME change that bumps the image tag.
- **`[actions]` intact:** `services/actions`, `models/actions`,
  `routers/api/actions` — full runner registration + job API. Enabled via
  `GIT__actions__ENABLED=true`.
- **The runner protocol is ours: five typed zip operations at `/v1/runner`** —
  `register`, `declare`, `task`, `state`, `log`, declared once with `zip.Post`
  and answered on two faces: `POST /v1/runner/<name>` for a runner over HTTP, and
  `post_runner_<name>` on ZAP's own call plane at `/.well-known/zip/op/`. Both
  are the same app on the forge's one listener — `routers/init.go` hangs it on
  two chi routes with `adaptor.FiberApp`, registered with `Post` and never
  `Mount`, because Mount strips the prefix and the operations declare absolute
  paths. It is spoken only between this forge and `hanzoai/git-runner`, so it is
  written to suit us: no protobuf, no generated code, no service name in the path.
  Two rules govern every value on it, and a test in `routers/api/actions` holds
  both: no `map`, which the ZAP layout refuses outright, and no `time.Time`,
  which it accepts and then silently blanks because every field of one is
  unexported. Named values cross as `[]Pair`; instants as int64 unix nanoseconds.
  `routers/api/actions/runner.go` holds the handlers; the messages live in
  `modules/actions/runner`, a NESTED MODULE
  (`github.com/hanzoai/git/modules/actions/runner`) with an empty `require`
  block. That nesting is the point: the runner imports the very types the
  handlers declare, so there is one definition of the protocol and it does NOT
  inherit this module's dependency graph. Requiring the whole forge instead
  breaks the runner outright — the forge pins `go.yaml.in/yaml/v4` forward with
  a `replace`, a dependent does not inherit a `replace`, and `actionlint` then
  fails to compile.
- **A runner's job context is a struct, and that is the point.** As a map the
  two sides could disagree in silence, and did: the forge wrote
  `git_runtime_token` while the runner read `gitea_runtime_token` and quietly
  fell back to the task token. `runner.Context` names the twenty-one values the
  forge computes AND the runner reads, so a missing one is a compile error.
  `GenerateGitContext` keeps its map — the forge evaluates workflow expressions
  against it — and `generateTaskContext` is the ONE place the two vocabularies
  meet.
- **The forge and the runner share that wire, so they are deployed together.**
  The forge serves one runner protocol and the runner speaks one; nothing
  negotiates a version and there is no shim, deliberately. So a protocol change
  lands in both repos or in neither, and a rollout goes forge first, runner
  fleet second: in the gap a runner's operations fail, it backs off, jobs queue
  here, and the queue drains once the fleet is rolled. The other order points
  runners at a forge that does not yet answer them.
- **Artifacts are third-party JavaScript and the paths are not ours.**
  `actions/upload-artifact@v3` concatenates `_apis/pipelines/…` onto whatever
  the runner set as `ACTIONS_RUNTIME_URL`, so that base IS ours and it sits at
  `/v1/artifact/`. The v4 protocol is different: `@actions/artifact` v2 reads
  `ACTIONS_RESULTS_URL` and keeps only `new URL(…).origin`, then appends
  `twirp/github.actions.results.api.v1.ArtifactService/…` itself — so
  `ArtifactV4RouteBase` cannot be moved anywhere, and it stays at the root.
  That same library throws `GHESNotSupportedError` for any host that is not
  `github.com`, `*.ghe.com` or `*.localhost`, so on `git.hanzo.ai` every
  `upload-artifact@v4+` / `download-artifact@v4+` step fails before it opens a
  connection: the v4 endpoints answer nobody today.
- **Identity = Hanzo IAM only, and the sign-in page is embedded.** `/user/login`
  (`routers/web/auth/login.go`, `templates/user/auth/signin.tmpl`,
  `web_src/js/login.ts`) is hanzo.ai's `/login` flow on this origin: identifier
  first, then what `/v1/iam/auth/methods` offers (password, emailed code, passkey,
  social providers), silent resume of an IAM session once per tab. The forge is a
  confidential OIDC relying party (`services/auth/login.go`): it opens the attempt
  (state, S256 verifier, nonce, kept in the session), IAM mints the code, and
  `/user/oauth2/hanzo/callback` (the redirect URI IAM holds, matched exactly)
  redeems it with the client secret and reads the ID token (issuer keys, `aud`,
  nonce). The account is `services/auth.Account(sub)` — the same resolver the IAM
  bearer uses; a first sign-in registers one with `login_name = sub` when
  `[oauth2_client] ENABLE_AUTO_REGISTRATION`, and never links by name or address.
  - Config: `[iam] ISSUER`, `CLIENT_ID` (`hanzo-git`), `CLIENT_SECRET` or
    `CLIENT_SECRET_URI`, `SIGNUP` (default `https://hanzo.ai/signup`).
  - The page calls IAM on its own origin. Production needs the edge to answer
    `/v1/iam/{login,verification-codes,auth/identifier,webauthn/signin/begin,webauthn/signin/finish}`
    on `git.hanzo.ai` (universe `iam-on-*` routes, as hanzo.ai has); without it the
    page sends nothing typed and hands off to the issuer's page.
  - Not rebuilt from the old goth source: group→team sync, admin from `groups`,
    avatar sync. Admin and teams are set here.
  - Test: `GIT_TEST_E2E_FLAGS='tests/e2e/login.test.ts --project=chromium' make test-e2e`
    (IAM stub and edge: `tests/e2e/iam.ts`).
- **A Hanzo IAM access token IS a git credential.** `iamUser` (`services/auth/iam.go`),
  called from the basic-auth path (`services/auth/basic.go`), takes a hanzo.id access
  token as the git-over-HTTP password so CI and buildkit stop needing a hand-made PAT.
  Sign-in here is external, so a user has no password to give git and a PAT was a
  second credential with a second lifetime for an identity IAM already issues tokens
  for.
  - **Two wire shapes, one credential.** `basic.go` takes the token as the Basic
    PASSWORD, which is what git-over-https sends; `auth.IAM{}` (`iam.go`) takes it as a
    BEARER, which is what the API takes. That Method is registered in the API group and
    is NOT the same feature twice — `3dd8a290b8` added it to close the bearer gap this
    file used to list as owed. An earlier draft of this bullet said the Method "must not
    become one"; it was written before that gap was closed, and the commit supersedes it.
  - **No local credential is asked before it, because none is left.** The OAuth2 access
    token and the personal access token are gone from BOTH readers — `parseAuthBasic`
    and `OAuth2.userFromToken` — since IAM signs the JWT behind every access token and
    API key, and a credential this instance mints for itself is a second authority for
    an identity that already has one. Removing it from one reader only would have left
    the other answering: they are two paths to the same two credentials, which is why
    the change is not complete until both are cut.
  - **What those readers still accept is the Actions task credential**, in both its
    shapes — the JWT a current runner carries and the opaque token an older one sends.
    It is not a user identity and not IAM's to issue: the protocol mints it per job,
    scoped to that job, for the runner already executing it.
  - **Verification is the shared reader**, `hanzoai/authz`'s `edge.Verifier` over the
    issuer's JWKS — algorithm, kid, signature, issuer, expiry. Issuer and keys come from
    THIS instance's own OIDC login source via discovery, so the tokens accepted are the
    ones minted by the provider users already sign in through, and no `[iam]` config
    exists to drift from it. There is no bespoke verifier; building one is the custom
    auth the house rules forbid.
  - **`aud` is deliberately NOT checked.** IAM sets it to the client that ASKED for the
    token, not the server that accepts it, so an allowlist here would mean enumerating
    every client in the estate and 401ing every user of the next one. What bounds the
    credential instead is its SCOPE: `basic.go` sets `ApiTokenScope` to
    `write:repository`, so it clones, fetches and pushes and cannot mint tokens, add
    keys or administer anything.
  - **Whose token it is** comes from the link sign-in already wrote — `sub` against
    `external_login_user` for that source. No claim is trusted to NAME a user; email and
    username are mutable and a match on one would land a renamed identity on somebody
    else's account. An account that may not sign in is refused here too
    (`!IsIndividual || !IsActive || ProhibitLogin`), the same question db, ldap and
    signin each ask — without it one credential would outlive a suspension.
  - **The container routes stay out, deliberately.** `/v2/token` mints a 24h registry
    token of its own, which would outlive the short-lived IAM token and survive its
    revocation, so a longer-lived credential is not issued off a shorter-lived one.
- **Config = env.** `GIT__<section>__<KEY>` (upstream's app.ini API under our
  prefix; `modules/setting.EnvConfigKeyPrefixGit`). `GITEA__*` is NOT accepted —
  there is no fallback, so a stale `GITEA__` var is silently ignored. No
  custom/conf baked, no Helm — the running config lives entirely in the
  deployment's env (see universe).
- **KV, not redis.** The client is `github.com/hanzokv/go` and the vocabulary is
  KV end to end — there is no `redis` spelling left and no alias accepting one.
  Connection URIs are `kv://`, `kvs://`, `kv+socket://`, `kv+sentinel://`,
  `kv+cluster://` (the trailing `s` on `kv` is the one way to ask for TLS, so
  `kvs+sentinel://` / `kvs+cluster://` too). The operator-facing values are
  `[cache] ADAPTER = kv`, `[session] PROVIDER = kv`, `[queue] TYPE = kv`,
  `[global_lock] SERVICE_TYPE = kv`. `modules/nosql.getKVOptions` hand-parses the
  URI, so the scheme family is this repo's to define — it never reaches the
  client's own parser.

## The URL namespace

`routers.NormalRoutes` (`routers/init.go`) allocates the whole top level, and it
is the only place that may: chi matches the most specific mount first, so a
`/v1/…` route declared inside `routers/web` would be swallowed by the `/v1`
mount. Five prefixes:

- **`/` — the browser.** Every page a person sees (`routers/web`), plus
  `/-/fetch-redirect`, the delegate that lets a `fetch` response redirect to a
  URL carrying a hash.
- **`/v1` — every machine surface.** The REST API is mounted here whole
  (`routers/api/v1`). Beside that mount, not inside it, sit the endpoints that
  arrive with their own credential and so must not meet the session and
  API-token middleware: `/v1/internal` (the daemon calling itself from a git
  hook or the SSH command, holding the internal token), `/v1/sync` (HMAC-SHA256
  over the payload), `/v1/healthz` (no auth and no database, so a probe stays a
  probe), `/v1/packages`, `/v1/runner` and `/v1/artifact`.
- **`/.well-known/zip/op/` — ZAP's call plane**, the second face of the same five
  runner operations. It is a top-level path because that is where zip addresses
  an operation by name, and it rides the forge's existing listener.
- **`/v2` — the OCI distribution spec.** The registry API fixes this at the root
  of the host, so a sub-path deploy has to map it there in the proxy. Not ours to
  place.
- **`/twirp/github.actions.results.api.v1.ArtifactService`** — the v4 artifact
  protocol, also not ours to place, and answering nobody. See artifacts above.

**Nothing lives under `/api`.** The only thing that ever did was the runner
control plane, which is now `/v1/runner`. The host is `api.*` where an API
surface deserves its own name; the path carries `/v1/` and never a second
`/api/` segment as well.

## Upstream naming: what stays, and why

The rendered UI, locale strings, CLI help, log/error text, outbound User-Agents
and our own `X-*` headers are Forge. Prose, comments, docs, test data and
example hostnames no longer name the upstream project either. What is left is
left on purpose: it is either a legal record or an addressing value whose reader
lives outside this repo, so a rename points at a resource that does not exist —
usually in silence. Do NOT sed these.

**Legal record.** `LICENSE`, `NOTICE`, `modules/lfs/LICENSE`, and the license
texts and module coordinates in the generated `assets/go-licenses.json`.

**Dependency coordinates.** `gitea.dev/sdk` in `go.mod`/`go.sum` and its import
in `services/migrations/gitea_downloader.go`; `gitea.com/xorm/sqlfiddle` in
`go.sum`; goth's `providers/gitea`; the `gitea/test-openldap` CI image.

**A foreign server we talk to.** `structs.GiteaService` and the `"gitea"`
migration-service value (`services/convert/utils.go`, `modules/structs/repo.go`,
`cmd/dump_repo.go`, `templates/repo/migrate/gitea.tmpl`), the whole Gitea
downloader and its recorded fixtures under `_mock_data/`, the `"gitea"` OAuth2
provider (`services/auth/source/oauth2/providers_custom.go`, persisted in
`login_source`), and the "upgrade to Gitea 1.6.4 first" instruction in
`models/migrations/migrations.go`. These must keep naming the real product.

**On the wire.** Renaming one side breaks a consumer we cannot enumerate:

- `X-GITEA-OTP` — `services/auth/basic.go`, the CORS allow-list, and both
  generated swagger specs. A Go-only edit turns `make swagger-check` red.
- `X-Gitea-{Delivery,Event,Event-Type,Signature,Hook-Installation-Target-Type}`
  (`services/webhook/deliver.go`) — deliberate vendor-compat aliases beside
  `X-Git-*`, `X-Gogs-*` and `X-GitHub-*`; `X-Git-*` is the one we own.
- `X-Gitea-*` notification-mail headers (`services/mailer/`), `X-Gitea-Warning`
  and `X-Gitea-Object-Type` API response headers,
  `X-Gitea-Actions-Capabilities` (read by act_runner).
- `io.gitea.commits` — Matrix payload key (`services/webhook/matrix.go` and the
  v233 migration that rewrites stored payloads).
- `gitea_default_actions_url` in the Actions task context (the runner reads it;
  `git_default_actions_url` carries the same value beside it), and the `gitea`
  expression context (`${{ gitea.event_name }}`) the runner exposes to workflows.
- `WWW-Authenticate: Basic realm="Gitea"` (`routers/web/repo/githttp.go`) — Git
  Credential Manager matches this literal to offer built-in OAuth2
  (git-ecosystem/git-credential-manager#1442). The OAuth2-disabled branch beside
  it is ours, because its job is to NOT match that probe.

**Persisted or matched.** Renaming loses data or stops matching:

- webhook type `gitea` — DB column, API enum, the `/settings/hooks/gitea/*`
  route, `templates/repo/settings/webhook/gitea.tmpl` and the locale keys keyed
  off it (`repo.settings.web_hook_name_gitea`, `repo.migrate.gitea.description`,
  `admin.auths.tip.gitea`).
- `ONLY_ALLOW_PUSH_IF_GITEA_ENVIRONMENT_SET` — an app.ini that set it `false`
  would silently revert to the `true` default, which rejects pushes.
- `ssh/gitea.{rsa,ecdsa,ed25519}` and `"gitea."+keyType` — host key filenames.
  A rename gives every client REMOTE HOST IDENTIFICATION HAS CHANGED.
- `# gitea public key` — the marker in on-disk `authorized_keys`.
- `gitea-perm-ext-key-id` — SSH certificate extension key id.
- `legacyDelegateHookNames = ["gitea"]` and the `hooks/*.d/gitea` fixtures — the
  delegate name written by the pre-rename binary, kept so those repos still work.
- `gitea:globallock:` KV prefix, `gitea_versioned_migration` lock key.
- indexer names `gitea_issues` / `gitea_codes`, bleve analyzer `gitea/path`.
- `[storage]` S3 bucket / Azure container default `gitea`.
- `email_notification.gitea_actions` user-setting key.
- `yaml:"gitea"` markdown front-matter, read from users' own documents.
- the `gitea-*` → `hanzo-*` theme map in `models/migrations/v1_27/v343.go` and
  the older theme migrations that write `gitea-light` / `gitea-dark`.
- `gitea-actions` in the reserved-username list, so nobody squats the old bot.
- `.gitea/` folder-icon rules in `options/fileicon/` — keys are folder names in
  users' repositories, values are ids in the shipped icon set.
- `^GIT(EA|HUB)_` in `services/secrets/validation.go` — the control that stops a
  user shadowing runner env vars.

**On disk in every deployment.** `/data/gitea`, `/var/lib/gitea`, `/etc/gitea`,
`gitea.db`, `gitea-repositories`, `gitea-trusted-user-ca-keys.pem`. A rename is
a live volume migration, not a branding change. `/app/git/gitd` and
`/usr/local/bin/gitd` (the binary) are already ours.

## Sync with GitHub, both ways

An estate repo lives at the same `<org>/<name>` here and on GitHub, and a push to
either side reaches the other. There is no mode to set.

- **Out (forge to GitHub):** a push mirror with `sync_on_commit`. It pushes
  `refs/heads/*` and `refs/tags/*` without `+`, so a diverged GitHub ref is
  refused, never overwritten (`services/mirror/mirror_push.go`). It takes no lock.
  Where the inbound sync is on, a successful push out also records the tips it
  put there under `refs/upstream`, so a branch pushed out and then deleted here
  is not brought back and the resulting GitHub webhook echo is a no-op.
- **Webhook loop prevention:** when `SyncInboundMirror` pushes commits locally as
  `[mirror] SYNC_USER`, `mirrorNotifier.PushCommits` skips re-queueing the
  originating `github.com/<owner>/<name>` push mirror while still fanning out to
  any secondary push mirrors. Conversely, outbound pushes record pushed tips under
  `refs/upstream` so the webhook echo back from GitHub produces zero local pushes.
- **In, pull mirror:** the GitHub org webhook reaches `/v1/sync`
  (`routers/web/misc/sync.go`, HMAC under `[mirror] SYNC_SECRET`) and queues a
  pull on `mirror_event`. Only `X-GitHub-Event: push`, `create`, `delete` queue
  ref syncs (and `repository` manages pull-mirror lifecycle below); any other
  event is answered `ok` and ignored. The whole payload (up to 25 MiB) goes
  through the HMAC as it is read, and only the first MiB is held to read the
  repository from.
- **In, regular repo:** with no pull mirror row, the same event finds the push
  mirror whose address is `github.com/<owner>/<name>` (`IsGitHubRepo`: `https://`
  or ssh (`git@github.com:` / `ssh://`) only, any credentials, `.git`, case; no
  `http://`, `git://`, port, query, fragment or odd path) and
  queues `InboundMirrorType`. `SyncInboundMirror` (`services/mirror/mirror_inbound.go`):
  - takes the pull lock (`repo_pull_mirror_<id>`) and re-checks that the repo is not
    archived (before each ref, too), has no pull mirror, and still mirrors to the
    GitHub repository of its own name (a forge rename turns it off, with a warning),
    and that `[mirror] SYNC_USER` is set and can write; otherwise it does nothing;
  - hides `refs/upstream` (`uploadpack.hideRefs`, `receive.hideRefs`; pre-receive
    refuses any push there, `GetRefsFiltered` never lists it, and the dumb HTTP
    protocol, which lists every ref and serves any object, is refused whole:
    `info/refs` without a service, `HEAD`, `objects/...`). Only the sync's own pushes
    are told of `refs/upstream/staging`, by
    `git push --receive-pack='git -c receive.hideRefs=!refs/upstream/staging receive-pack'`.
    `uploadpack.allowAnySHA1InWant` is set false on the repo. It fetches into
    `refs/upstream/staging/{heads,tags}/` with forced refspecs and `--prune`, and
    acts only on names whose staged tip is not recorded in `refs/upstream/{heads,tags}/`.
  - enters through the normal push path: one non-force `git push` per ref, from
    the repo to itself, under `PushingEnvironment` of the sync user. The source of
    each refspec is `<id>^{object}` (`git.ObjectName(id)`). Pre-receive refuses to
    make a branch or tag named like a full object id, or `refs/<id>`, or anything
    under `refs/remotes/` (deleting one is allowed). Where no hook runs, the service
    refuses the name itself (`ErrInvalidTagName`, `ErrBranchNameLikeObject`, 422 on
    the API and flash on the UI).
  - creates an absent ref, and fast-forwards a branch the forge holds an ancestor
    of. A branch the forge is ahead of is left. A diverged branch, a tag that
    differs (tags are create-only), and a ref the push refuses each raise a
    repository notice (deduplicated per `(repo, ref, reason)` for 7 days) and
    record `push_mirror.inbound_status` (`ok`, `diverged`, `refused`, `error`,
    `skipped`) and `push_mirror.last_inbound_error`, also exposed via `GET /v1/repos/{o}/{r}/push_mirrors`.
  - on the first sync of a repo that has content, only records upstream's branches
    (tags the forge lacks are still created). `hanzo.inboundprimed` marks completion.
  - on an empty repo, sets the default branch to GitHub's (`ls-remote --symref`,
    else `main`, `master`, the first), pushes it alone, then the other branches in
    one push, then tags in one push without hooks (applying protected tag rules in
    Go first via `IsUserAllowedToControlTag`, then `SyncReleasesWithTags`).
  - never brings in bot branches (`dependabot/`, `renovate/`, `gh-readonly-queue/`,
    `copilot/`, `release-please--`, `changeset-release/`) by negative refspec and
    cleanup. `deps/` is not a bot prefix.
  - Not carried in: LFS objects and wikis.
- **Converting a pull mirror (no mode, no recreate).** In place, per repo (preserving
  ownership, stars, watches, forks, issues, PRs, releases, teams, and protections):
  `DELETE /v1/repos/{o}/{r}/pull-mirror`; `POST /v1/repos/{o}/{r}/push_mirrors`
  with `{"remote_address": "https://github.com/{o}/{r}.git", "sync_on_commit": true, "interval": "0"}`
  and no credentials; then `POST /v1/repos/{o}/{r}/mirror-sync`, which queues the
  inbound sync and primes where GitHub stands.
- **Recovery:** the scheduled sweep (`Update`) queues an inbound sync for each push
  mirror of a regular repo that mirrors to GitHub when none has run for
  `[mirror] DEFAULT_INTERVAL`, when `SYNC_USER` is set, on its own clock
  `push_mirror.last_inbound_unix`.
- **Queues:** `mirror` carries the scheduled sweep; `mirror_event` carries
  event-driven syncs (`/v1/sync`, `POST mirror-sync`, push out on commit). Tune in
  `[queue.mirror]` and `[queue.mirror_event]`.
- **Rolling back.** Migration 347 adds `push_mirror.last_inbound_unix` (`NOT NULL DEFAULT 0`),
  `push_mirror.inbound_status` (`VARCHAR(32) NOT NULL DEFAULT ''`), and
  `push_mirror.last_inbound_error` (`TEXT`) and moves the `version` row to 348. A
  binary whose last migration is 346 (DB version 347) refuses to start on 348, so
  rolling back past it needs `UPDATE version SET version = 347 WHERE id = 1;` first.
  The added columns all have safe defaults or allow NULL, so the older binary inserts
  push mirrors without mentioning them and leaves them untouched.

## Image / release lane

- Published as **`ghcr.io/hanzoai/git`** — v1-only, semver-pinned, never `:latest`.
  First release **`1.26.5`** (next patch over the upstream base 1.26.4).
- **The git tag IS the version.** `.github/workflows/cicd.yml` runs on GitHub and
  calls `hanzoai/ci/.github/workflows/build.yml@v2`, which reads `hanzo.yml` and, on
  a `v*` ref, tags the image from the ref itself — `ghcr.io/hanzoai/git:v1.26.65`
  plus the v-stripped `1.26.65`. The Makefile derives `main.Version` from the same
  tag (`git describe` over the checkout), so the tag, the image tag and
  `gitd --version` are one fact. `oci.hanzo.ai/hanzoai/git` is a pull-through cache
  of GHCR: the same digest under the name universe pins.
- **Cut a release: tag on GitHub, `git push origin refs/tags/v1.26.N`.** The push
  runs `cicd.yml` with `mode: delegate`: the job POSTs the image to the build door
  (`/v1/build`) and ends green once it is QUEUED (`{"buildJobId":…,"status":
  "queued"}`), not once it is published. So a green tag run is not a release: check
  GHCR (`/v2/hanzoai/git/manifests/1.26.N`, anonymous token) before pinning.
- **When the door does not publish** (v1.26.64, `bld_wnzzGgVM11zjGRG5bGfrSg`, queued
  2026-11-19, never landed): build on the runner. buildx builds natively or refuses,
  so the release commit says `platforms: [linux/amd64]` in `hanzo.yml` (all hanzo-git
  runs on; universe pins `kubernetes.io/arch: amd64`) on a `release/v1.26.N` branch
  off main, tagged there, then
  `gh workflow run cicd.yml --repo hanzoai/git --ref v1.26.N -f mode=buildx`.
  main keeps both platforms for the door. v1.26.65 was released this way.
- **Then pin it** in universe `charts/app/values/hanzo/hanzo-git.yaml`: `image.tag`,
  `image.digest`, and the `reap` sidecar's image, kept in step.
- Do **not** `crane copy` a `sha-` image onto a semver name. `v1.26.19` and
  `v1.26.20` were made that way while the tag lane was red, and both carry a
  binary that reports its commit instead of its version.

## Where it runs

Operator-managed in `hanzoai/universe` (DOKS `hanzo-k8s`, namespace `hanzo`):

- `infra/k8s/operator/crs/git.yaml` — the `hanzo-git` App (this image), SQLite on
  the RWO `gitea-data` PVC, OIDC via the `oauth-sync` init container. Synced by
  Hanzo CD (ArgoCD; the App-only successor to the operator GitSource).
- `infra/k8s/git/` — the App's non-App supporting resources (Hanzo CD's project is
  `hanzo.ai/App`-only): `gitea-data` PVC, `hanzo-git-oauth` ConfigMap, the
  `git.hanzo.ai` Ingress, and `git-secrets-kms.yaml` (gitea-secrets from KMS).
- `infra/k8s/git-runner/` — the DinD pool that runs Actions jobs
  (`statefulset.yaml`, image `oci.hanzo.ai/hanzoai/git-runner`); maps
  `hanzo-build-linux-amd64`. It rolls in the same change as this image, one
  after the other, because both speak the runner protocol above.
- Push-to-deploy: a push webhook → cloud `/v1/git/webhook` → cloud's own
  `/v1/runner` build core — which is a different service on a different host that
  happens to share the path, not the runner surface described above.
  Architecture: `universe/docs/architecture/paas-in-cloud.md` §9.

- **Templates in the image can be shadowed.** Universe's
  `charts/app/values/hanzo/hanzo-git.yaml` mounts ConfigMap `hanzo-git-templates`
  (`charts/app/files/hanzo/git/{home,head_navbar,footer_content}.tmpl`) and its
  `oauth-sync` init copies them into `$GIT_CUSTOM/templates`, which wins over the
  image. While that stands, a change to those three templates here does not reach
  git.hanzo.ai; the pin bump that ships one has to drop the copies (or carry the new
  files) in the same change. The same file sets `GIT__DEFAULT__APP_NAME` and
  `GIT__ui.meta__*`, which beat this repo's defaults (`Hanzo Forge`).
- **The navbar** (`templates/base/head_navbar.tmpl`, `web_src/css/modules/navbar.css`,
  `initHeadNavbarContentToggle` in `web_src/js/features/common-page.ts`) stays in the
  page flow at every width; below 768px its two lists fold into one stack of 44px rows
  that pushes the page down and closes on a followed link, Escape, or a press outside.
  Never give `#navbar` a fixed height: the open menu then paints over the page, which
  is the bug `tests/e2e/navbar.test.ts` holds closed. The landing shows the wordmark
  (`templates/base/wordmark.tmpl`), every other page the mark (`img/logo.svg`).

The migration (fork becomes THE git server, replacing the raw upstream-image deploy
and the cloud embedded git seam as the host) is STAGED — the coordinator flips it.

## GitHub mirrors follow GitHub: `/v1/sync`

Every estate repository on GitHub has a pull mirror here under the same
owner/name, made the way the migrate API makes one: plain git from
`https://github.com/<owner>/<name>.git`, `mirror_interval` 24h, no LFS,
GitHub's visibility, and no credential in the remote (the forge's github.com
credential helper supplies one at fetch time). GitHub org webhooks keep them
current by posting to `/v1/sync` (`routers/web/misc/sync.go`), HMAC-SHA256 in
`X-Hub-Signature-256` keyed by `[mirror] SYNC_SECRET`, refused while that is
unset. The hooks must subscribe to Pushes AND Repositories.

- **push** (or a sender naming no `X-GitHub-Event`): queue a pull of every
  mirror of that repository, by name and by remote.
- **repository**, `created` / `unarchived` / `transferred`: if the owner is an
  organization here and the name is free, create the mirror (the row now,
  `CreateRepositoryDirectly`; the first fetch in the background,
  `migrations.MigrateRepository`) and answer 202 `migrating`. A failed first
  fetch removes the empty row so the next event or the daily sweep tries
  again. A fork is never created here: the payload cannot say whether it is
  ahead of its parent, so the daily sweep decides forks.
- `renamed`: the mirror of `<owner>/<from>` is renamed (redirect kept) and its
  remote and `original_url` move to the new address; a taken name is left alone.
- `publicized` / `privatized`: the mirror's private flag follows.
- `deleted`: nothing is deleted, ever; it is logged.
- Any other event: 200 `ok`, nothing done.

Every change lands only on a repository this route owns: a pull mirror whose
`original_url` is `https://github.com/<owner>/<name>(.git)`, case-insensitive.
A same-named repository that is not a mirror, or mirrors something else, is
never touched. An event about an org or repository the forge does not hold is
200 `ok`, never 404. The forge acts as its first administrator
(`GetAdminUser`), as the dump restore does.

## Cron runs on Hanzo Tasks, and the forge keeps that connection

Every periodic job (`RegisterTaskFatal` in `services/cron`: mirror sync, the
runner reapers, cleanups) is a schedule in Hanzo Tasks, `git-cron-<name>`, firing
workflow `GitCronJob` on queue `hanzo-git-cron`, which this server's worker
serves (`services/cron/backend.go`). The address is `TASKS_ADDR` (the Tasks
contract's name) or, when that is unset, `HANZO_TASKS_HOSTPORT` (the name the
deployment sets in universe `hanzo-git.yaml`); the namespace `TASKS_NAMESPACE`,
then `HANZO_TASKS_NAMESPACE`, then `hanzo`. Neither address set: jobs register
and nothing fires them.

**The connection is supervised here, not in the SDK, and that is a choice.**
tasksd keeps a worker's subscriptions only while the connection that made them
lives, and the SDK (hanzoai/tasks v1.52, also current main) neither redials a
dropped peer nor subscribes again. Measured: the forge's peer connected at pod
boot, dropped fourteen hours later, never came back, and no cron job ran until
the pod restarted. The cause is that luxfi/zap reports no disconnect (tasks'
own dispatcher says so in `pkg/tasks/dispatch.go`), so an SDK fix could only
poll the node's peer table, which still lists a half-open connection; and the
forge needed a retry anyway for a tasksd that is down at boot, which an SDK
redial would not cover. So `backend.watch` probes `CheckHealth` every 30s (10s
deadline); when it fails, it closes the client, stops the worker in the
background, dials again, starts a new worker (which subscribes), and declares
every enabled job again (`CreateSchedule` is idempotent by id), retrying from 1s,
doubling to a minute. The clean fix for every SDK user is a disconnect hook in
luxfi/zap and a redial plus re-subscribe in the SDK on it; until then each
long-lived consumer needs this loop. Test: `go test ./services/cron -run
TestBackend` (an in-memory tasksd behind the SDK's `Options.Transport`).

## Credentials over https: the token a user already holds

Sign-in here is Hanzo IAM's (see Identity above), so a user has no password to
hand git over https and the only credential left used to be a personal access token they
had to go and make. `services/auth/iam.go` reads the one they already have: a
Hanzo IAM access token is accepted as the basic-auth password, so

```
git clone https://x:$(hanzo auth token)@git.hanzo.ai/<org>/<repo>.git
```

works from anywhere the CLI is signed in — a laptop, a CI job, a leased sandbox
(cloud's `apps/sandbox/cred.go` points a credential helper at it, which is what
makes git work in a shell with no browser).

- **Read once, by the platform's own verifier.** `hanzoai/authz` over the issuer's
  JWKS: algorithm, key id, signature, issuer, expiry. Issuer and keys come from
  THIS instance's OIDC login source, so what is accepted is what the provider
  users sign in through mints, and changing that provider changes this with it.
- **Resolved only through the link sign-in already wrote** — the token's `sub`
  against `external_login_user`. No claim NAMES a user; email and username are
  mutable and a match on one would land a renamed identity on another account. A
  subject that never signed in here resolves to nobody, and nothing is created
  from a credential: registration stays the web flow's, which is the only place
  that applies the whole policy (auto-registration, account linking, group and
  team mapping).
- **Scope is `write:repository`.** Clone, fetch, push. A credential that exists so
  a checkout works does not mint tokens, add keys, or administer anything.
- **Asked LAST**, after the OAuth2 token, the personal access token and the task
  token have each declined, and only for a credential shaped like a JWT — so a
  token this instance issued itself is never sent to a verifier that would reject
  it, and a PAT costs no network call.
- The AUDIENCE is not checked, matching `authz`'s documented position: IAM sets
  `aud` to the client that ASKED for the token, not to the server that may accept
  it.

## Cloud-native, multi-tenant: the house pattern, not Postgres

Measured 2026-07-26 against the running deploy. An earlier draft of this section
recommended SQLite -> Postgres. **That was wrong for this stack** and is removed:
Postgres buys HA for one shared schema, which is the opposite of what we want.
The house answer is SQLite per tenant, S3 as the source of truth, stateless
nodes.

### What is already true

Blobs are on S3 (`GIT__storage__STORAGE_TYPE=s3` -> `s3.hanzo.svc:9000`, bucket
`git`): attachments, LFS, avatars, archives, packages, Actions artifacts. Done.

What pins the server to one node is the 250Gi RWO PVC, 166G used:

| Path | Size | What it is |
|---|---|---|
| `/data/gitea/data` | 145G | bare repositories |
| `/data/gitea/indexers` | 18.4G | bleve index (derived, rebuildable) |
| `/data/gitea/gitea.db` | 2.3G | ONE SQLite for the whole instance |

That is why it is `replicas: 1` + `Recreate`, and why an image bump took
git.hanzo.ai down ~10 min on 2026-07-26 (new pod hit Multi-Attach while
terminated pods still held the volume; the ReplicaSet wedged at zero).

### The house stack this should use

- **`hanzoai/replicate`** — SQLite WAL replication to S3. One import, zero
  config files, zero sidecars; set `REPLICATE_S3_ENDPOINT` and it runs. Already
  wrapped as a Base plugin (`base/plugins/replicate`). luxfi/kms does the same
  shape with the ZapDB Replicator.
- **DB per tenant** — `hanzoai/commerce` already does this: `db.Manager` holds
  `userDBs map[string]*SQLiteDB` and `orgDBs map[string]*SQLiteDB`, opened on
  demand.

So the target for git is one SQLite per org/project, replicated to S3, with
local disk as a *cache* rather than the source of truth. Nodes become stateless:
any node can serve any tenant by materialising that tenant's DB from S3.

### Two gaps to close first — and they are shared, not git-specific

1. **No eviction.** commerce's `userDBs`/`orgDBs` maps are unbounded; handles are
   only closed by `Manager.Close()`. Open-per-tenant without eviction is a file
   descriptor and memory leak that grows with tenant count — exactly what makes a
   node stop being lightweight. Needs an LRU (or idle TTL) that closes cold
   handles and lets the local file be re-fetched on next use.
2. **Per-tenant DBs are not replicated.** commerce does NOT import
   `hanzoai/replicate` — its tenant DBs are local-only. So per-tenant SQLite
   exists and S3-backed SQLite exists, but nothing yet does both.

Close those two once, in the shared layer, and both commerce and git get it.

### Then: git embeds into cloud

`hanzoai/cloud` already owns the git control plane, smart-HTTP and SSH surface
(`clients/git/git.go` — `/v1/git/repos`, `/usage`, and root `/:org/:repo/*`
smart-HTTP for the git host). Today it *fronts* a separate stateful hanzo-git
Deployment; `cloud/go.mod` does not import `hanzoai/git`.

Embedding it natively is the actual "cloud-native" step, and it is the right one
because cloud is already horizontally scalable and stateless. Order matters:

1. eviction + replication in the shared tenant-DB layer (above),
2. git's schema split from one instance DB to per-org/project DBs,
3. cloud imports the fork as a module and serves git in-process,
4. the standalone hanzo-git Deployment and its RWO PVC go away.

Only step 4 removes the single-replica constraint, and it cannot come first.

### Repositories are still the hard part, and S3 is not the answer

git wants POSIX rename-into-place, locking and mmap'd packfiles; an object store
provides none of them, so "repos on S3" is a storage engine, not a config flag.
With per-tenant DBs the honest option is **shard by tenant** — a node owns a
tenant's repos while it owns that tenant's DB, which is the same sharding key,
and DO block volumes attach per node. Keep a KV in front for hot reads. An RWX
filesystem also works and needs no code change, but it means running a
filesystem service and it does not give tenancy — only HA.

### Do not "fix" this

Hooks re-exec the binary per push. That is node-local to whoever holds the repo,
so it blocks neither HA nor tenancy. The hook scripts embed `setting.AppPath`
(the runtime path), not a hardcoded name — which is why the gitea->gitd rename
regenerated every repo's hooks by itself. Turning that into a constant would
break the next rename.

## Working here

Merged from AGENTS.md, which held these and nothing else. Two files meant two
places for a rule to live, and a rule that exists twice drifts.

- Use `make help` to find available development targets
- Run `make fmt` to format `.go` files, and run `make lint-go` to lint them
- Run `make lint-js` to lint `.ts` files
- Run `make tidy` after any `go.mod` changes
- Run single go tests with `go test -run '^TestName$' ./modulepath/`
- Run single js test files with `pnpm exec vitest <path-filter>`
- Run single playwright e2e test files with `GIT_TEST_E2E_FLAGS='<filepath>' make test-e2e`
- Add the current year into the copyright header of new `.go` files
- Ensure no trailing whitespace in edited files
- Use Conventional Commits for commit messages and PR titles, e.g. `type(scope): subject`; `!` before the colon if breaking. Use `test` type for test-only changes.
- Never force-push, amend, or squash unless asked. Use new commits and normal push for pull request updates
- Preserve existing code comments, do not remove or rewrite comments that are still relevant
- Keep comments short, prefer same-line, explain why, never narrate code
- Prefer unit tests over integration tests when logic is testable in isolation
- Aim for sub-2s local runtime for integration and e2e tests
- In TypeScript, use `!` (non-null assertion) instead of `?.`/`??` when a value is known to always exist
- For CSS layout, prefer `flex-*` helpers over per-child `tw-ml-*` / `tw-mr-*` margins; fall back to `tw-*` utilities when specificity requires `!important`
- Include authorship attribution in issue and pull request comments
- Always add `Assisted-By` trailers to commit messages in format `Assisted-by: AGENT_NAME:MODEL_VERSION`
- Never add `Co-Authored-By` `Signed-off-by` trailer to commit messages. Sign off must be done by a human.
- Work that must happen only if a transaction commits (a task-version bump) goes through `db.AfterCommit`, never inside the transaction: a row it locks stays locked until the whole transaction ends.
- A tasks version bump follows the commit it announces, once per scope, and a failure is logged and never returned. The `wake_runners` cron (every minute) repairs it: it bumps the repo, owner and global versions of every job that has waited over a minute unclaimed.

## Native machine credential cutover

`[iam] MACHINE_SUBJECT` explicitly names the immutable IAM subject of the deployment's confidential machine client. Only a verified credential for that exact subject, resolving to an active local administrator, receives the API scope needed for the control plane. Ordinary credentials remain repository-scoped, including human administrators. The configured subject is never derived from email or username. `GET /v1/identity-authority` advertises native machine readiness without exposing account bindings; cloud uses it for the staged KMS credential cutover. No local API token authority is restored.

## IAM token scope: token ∩ role ∩ resource (services/auth/iamscope.go)

IAM puts the grant in the access token's `scope` claim: one space-separated list
(RFC 9068) holding OIDC scopes and this forge's own (`read:<area>`, `write:<area>`,
`public-only`, `all`). IAM has already trimmed a request to what its application
may be granted (hanzoai/iam `forgeScoped`); the forge trims again to the role.
Effective authority = token scopes ∩ role ceiling ∩ the holder's permission on the
resource; scope only narrows, and `write:organization` / `write:admin` never make
anyone an org or site admin (handlers still check the resource permission).

Ceilings (`iamRole`): machine (configured subject AND a site-admin account) = all;
reader (`READER_SUBJECT`, by subject alone, whatever its account) = read:repository +
read:package, always; ordinary user = write on repository, issue, organization,
package, user, notification, misc, activitypub, never admin (a site administrator's
account adds write:admin only). `public-only` rides through every role.

No forge scope in the claim (absent, empty, OIDC-only, or garbage that is none of
ours) = no claim = the role's compatibility default (write:repository / all / reader's
read pair): the safer reading, because every token IAM issued before scopes has that
shape. A claim naming forge scopes is honoured as written minus what is unknown or
above the ceiling; nothing left = the empty scope, which every scoped route refuses.
A `scope` of the wrong JSON type fails verification and the token is refused.

Sunset of the compatibility default: unscoped tokens are counted
(`hanzo_git_iam_tokens_total{role,scoped}`) and logged once per subject per hour.
The default is removed (an unscoped token gets `public-only` only) at the first forge
release cut on or after 2027-03-01, once the `scoped="false"` counter has read zero
for a release. Callers to migrate: cloud's machine identity (admin/cloud forge
credential) and the hanzo-build forge-reader workload (needs `read:repository`, plus
`read:package` if builds pull packages). Follow-up, not done: restrict the reader to
named repositories.

Where a token is read: the API group, the packages registry (`CommonRoutes`, after Basic)
and every web route that allows tokens (`webAuth.AllowOAuth2`, which had been left
empty when the forge's own OAuth2 method was deleted, so a Bearer on raw, archive,
media, attachment and feed routes was read as anonymous and the scope checks there
never ran). The packages `Auth` method declines a bearer it cannot parse instead of
401-ing it ahead of the IAM method.

Known, not fixed here: `/v1/packages` is mounted twice (the registry's `CommonRoutes`
and the API's package-by-version routes, which upstream keeps apart at `/api/packages`
and `/api/v1/packages`), so `GET|DELETE /v1/packages/{owner}/{type}/{name}/{version}`
answers 404 from the registry router. TestAPIDeniesPermissionBasedOnTokenScope's two
package cases and the second half of TestPackageGenericPublicOnlyTokenLimitedOwner
fail on that, not on scope.
