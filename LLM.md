# Forge — `github.com/hanzoai/git`

The rebranded **fork** that serves `git.hanzo.ai`: IAM-native code hosting
for the Hanzo / Lux / Zoo orgs, with native GitHub-Actions-compatible CI.

## What it is

- **Base:** upstream **1.26.4** (see the `CHANGELOG.md` top entry).
  Module path forked to `github.com/hanzoai/git`; the Actions proto is
  `github.com/hanzo-git/actions-proto-go`. The daemon is **`gitd`**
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
  `routers/api/actions/runner` — full act_runner registration + job API. Enabled
  via `GIT__actions__ENABLED=true`.
- **Identity = hanzo.id OIDC only.** No fork-baked issuer; binding is a standard
  a standard OAuth2 auth source (goth `openidConnect`) pointed at
  `https://hanzo.id/.well-known/openid-configuration`. Org membership is driven by
  the IAM `owner` claim (`--group-claim-name owner --group-team-map …
  --group-team-map-removal`), reconciled declaratively by the deploy's `oauth-sync`
  init container. hanzo.id IAM app: `hanzo-gitea`.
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

## Image / release lane

- Published as **`ghcr.io/hanzoai/git`** — v1-only, semver-pinned, never `:latest`.
  First release **`1.26.5`** (next patch over the upstream base 1.26.4).
- **The git tag IS the version.** `.hanzo/workflows/cicd.yml` (native CI, on the
  self-hosted `hanzo-build-linux-amd64` pool) delegates to
  `hanzoai/ci/.github/workflows/build.yml@v1`, which reads `hanzo.yml` and, on a
  `v*` ref, tags the image from the ref itself — `ghcr.io/hanzoai/git:v1.26.22`
  plus the v-stripped `1.26.22`. A branch push gets only `sha-<sha7>-amd64`. The
  Makefile derives `main.Version` from the same tag (`git describe` over the
  checkout), so the tag, the image tag and `gitd --version` are one fact.
- **Cut a release: `git tag -a v1.26.22 && git push canonical v1.26.22`.**
  `canonical` is `git.hanzo.ai/hanzoai/git`. Pushing a tag to the GitHub mirror
  builds NOTHING: `sync-from-github.yml` fast-forwards `main` and nothing else,
  by design — releases are declared where CI runs.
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
- `infra/k8s/git-runner/` — the act_runner DinD pool (upstream
  `gitea/act_runner:0.6.1-dind`) that runs Actions jobs; maps `hanzo-build-linux-amd64`.
- Push-to-deploy: a push webhook → cloud `/v1/git/webhook` → the `/v1/runner`
  build core. Architecture: `universe/docs/architecture/paas-in-cloud.md` §9.

The migration (fork becomes THE git server, replacing the raw upstream-image deploy
and the cloud embedded git seam as the host) is STAGED — the coordinator flips it.

## Credentials over https: the token a user already holds

Sign-in here is EXTERNAL (`ENABLE_PASSWORD_SIGNIN_FORM=false`,
`ALLOW_ONLY_EXTERNAL_REGISTRATION=true`), so a user has no password to hand git
over https and the only credential left used to be a personal access token they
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
