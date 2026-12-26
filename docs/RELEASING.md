# Releasing the framework

How a maintainer cuts a gorgany release: choosing the version, the checks, the release
commit, publishing with `.github/push.sh`, and what to verify afterwards. An application
releasing its own service follows [DEPLOYMENT.md](DEPLOYMENT.md) instead.

## Versions, branches and remotes

The module is `github.com/osbits/gorgany/v2`, versioned with
[Semantic Versioning](https://semver.org/spec/v2.0.0.html). A release is an annotated tag
`vX.Y.Z` ("Release vX.Y.Z") on a commit of `develop`, and `FrameworkVersion` in
[`constants.go`](../constants.go) carries the same number (`cli version` prints it).

| Bump | When | Examples |
|------|------|----------|
| Patch `X.Y.Z+1` | Fixes only, including security fixes that change behaviour that was a bug. Patch releases reach applications through `go get -u=patch` and patch-only dependency bots, so a security fix belongs in one. | 2.3.1, 2.4.3, 2.6.1 |
| Minor `X.Y+1.0` | New API, or a new feature, compatible with existing callers | 2.6.0 (`ORM.WithContext`) |
| Major | An incompatible change; Go makes it a new module path (`/v3`) | 2.0.0 |

There are two remotes, and they do not share history:

- `github` is public and is what the Go module proxy serves. Its history is rewritten so every
  commit is attributed to `osbits <foundation@osbits.io>`.
- `origin` is the private upstream. It keeps the original history, so its commits have
  different hashes. **Never push the rewritten `develop` to `origin`.** The release script
  does not touch it.

A published tag is permanent: the module proxy and `sum.golang.org` record `vX.Y.Z` and its
checksum the first time anyone fetches it. Never move or delete a pushed tag; fix a bad
release with the next patch version.

## 1. Prepare `develop`

Everything that ships is committed on `develop` and the working tree is clean.

`CHANGELOG.md` has every user-visible change under `[Unreleased]`, in the existing sections
(`Security`, `Added`, `Fixed`, `Upgrade notes`). A changed golden file is changed SQL and
needs an entry.

If the Go toolchain moves, it moves everywhere it is pinned. Two tests enforce this:
[`toolchain_test.go`](../toolchain_test.go) checks `go.mod` against `e2e/Dockerfile`, and the
app template's `test/arch` checks its own pins. The pins are:

- `go.mod` (`go get toolchain@goX.Y.Z`);
- `e2e/Dockerfile`;
- in `docs/app-template`: `go.mod`, `Dockerfile`, `.gitlab-ci.yml` and
  `test/e2e/runner.Dockerfile`;
- the sample in [DEPLOYMENT.md](DEPLOYMENT.md).

A new major version of Go also needs a golangci-lint that can read its packages. It is pinned in
`.github/workflows/ci.yml` and in the `Makefile` of `docs/app-template`, and no test compares the two.

The `go` line of `go.mod` is something else: the oldest Go an application may use. Raising it makes
every application move, so it is not part of a toolchain update. The job `minimum-go` of `ci.yml` tests
that version, and `toolchain_test.go` keeps the two equal.

Then run the checks:

```bash
go build ./... && go vet ./... && go test ./... -count=1
go vet -tags=livedb ./e2e/tests ./testsupport
go vet -tags=azuresql ./db/sql/driver/sqlserver/azuread
golangci-lint run ./...   # the version in .github/workflows/ci.yml
govulncheck ./...
(cd docs/app-template && go test ./... && govulncheck ./...)
E2E_REQUIRE_LIVE=1 E2E_REQUIRE_SQLSERVER=1 sh e2e/run.sh
```

Run the e2e harness on a quiet machine, and as the only harness running. SQL Server runs
emulated on Apple Silicon and is slow there. If a SQL Server case fails, check `uptime`, then run
the same harness on the previous tag (in a `git worktree`) before blaming the release.

What does not come from `go.mod` is pinned too: the actions in `.github/workflows` to a commit
(`workflow_test.go`), `govulncheck` to a version, and the release image in `.github/Dockerfile` to a
digest, with the host keys of GitHub in `.github/known_hosts`. Dependabot opens a pull request on
GitHub for a newer action or image, and for a dependency with a security fix. Do not merge it there,
since the next release force-pushes `develop`: make the change on `develop` here, and close it.

## 2. The release commit

One commit carries the version and the documents that go with it:

1. In `constants.go`, set `const FrameworkVersion = "X.Y.Z"`.
2. In `CHANGELOG.md`, rename `## [Unreleased]` to `## [X.Y.Z] - YYYY-MM-DD`, open it with a
   short paragraph saying what the release is and whether applications must act, and put a
   new, empty `## [Unreleased]` above it.
3. If applications have anything to do (a toolchain to rebuild with, a behaviour change to
   check, a migration to run), add `## NN. Upgrading to vX.Y.Z` to
   [`MIGRATION_v2.md`](../MIGRATION_v2.md), just before `## Verification`. Follow the shape
   of the sections before it: build requirements, then one subsection per change with how
   to detect it, then the upgrade checks. Point the banner at the top of the guide at the new
   section. Its anchor is `#NN-upgrading-to-vXYZ` (for example `#51-upgrading-to-v261`), and
   the CHANGELOG paragraph links to it.

The convention for the commit message is `Update migration guide for vX.Y.Z and framework
version to X.Y.Z`, with a bullet list of what changed. Run `go test ./...` once more before
committing.

If you skip step 1, the script sets the version itself in a separate commit,
`bump: FrameworkVersion X.Y.Z (tag vX.Y.Z)`. Bumping the version in the release commit keeps
it next to the documents that describe it.

## 3. Publish with `.github/push.sh vX.Y.Z`

**Always pass the version.** Without one, the script rewrites history and then stops at
the tag step, because `VERSION_TAG` is unset, leaving you on a `build-*` branch.

### Prerequisites

- Docker is running. The script builds a small image from `.github/Dockerfile` and runs
  git inside it.
- The `github` deploy key is at `./id_osbits`, or at the path in `ID_OSBITS_KEY_PATH`. It is
  git-ignored and excluded from Docker build contexts; never commit it.
- `develop` is checked out and clean. `AUTO_STASH=1` stashes local changes and
  `BYPASS_DIRTY=1` ignores them, but a release should not need either.

### Pre-flight checks

The script rewrites every local ref and then force-pushes `develop` together with
**all local tags**. Check first that this publishes only what you intend:

```bash
# over HTTPS, which needs no key on the host
git fetch --no-tags https://github.com/osbits/gorgany +refs/heads/develop:refs/remotes/github/develop

# develop fast-forwards github/develop: nothing published is replaced
git merge-base --is-ancestor github/develop develop && echo fast-forward

# every commit on develop and on every tag is already attributed to osbits: must print 0
git log develop --tags --format='%ae|%ce' | grep -vc 'foundation@osbits.io|foundation@osbits.io'

# local tags github does not have, which --tags would publish: should print nothing
comm -23 <(git tag | sort) \
  <(git ls-remote --tags https://github.com/osbits/gorgany | awk '{print $2}' | sed 's#refs/tags/##; s#\^{}##' | sort -u)

# the new tag does not exist yet; the script reuses an existing local tag as it is
git rev-parse -q --verify refs/tags/vX.Y.Z || echo "vX.Y.Z is free"
```

If the second check prints anything but `0`, the rewrite gives commits on `develop` new
hashes, and the force-push replaces published history on GitHub. Stop and resolve that
deliberately before running the script.

### Run it

```bash
./.github/push.sh vX.Y.Z
```

`push.sh` builds the image, mounts the repository and the key, and runs
`.github/github.sh vX.Y.Z` inside the container. In order, that:

1. Writes a repo-local git identity, `osbits <foundation@osbits.io>`, to `.git/config`, so
   the identity persists on the host.
2. Sets `FrameworkVersion` in `constants.go`, committing only if it changed.
3. Creates a temporary branch `build-<timestamp>` and a safety branch
   `backup/pre-rewrite-<timestamp>`, both from `develop`.
4. Runs `git filter-branch -f --tag-name-filter cat -- --all`, which sets the author and
   committer of every commit on every local ref to osbits. Every local ref includes the
   `origin/*` remote-tracking refs and the `.claude` worktree branches. The pre-rewrite refs
   are kept under `refs/original/`. Commits that are already osbits keep their hashes.
5. Replaces the private upstream's module path (`OLD_BASE` in `github.sh`) with
   `github.com/osbits/` in tracked files outside dot-directories, and commits if anything
   changed.
6. Creates the annotated tag `vX.Y.Z` ("Release vX.Y.Z") on the temporary branch's head.
7. Runs `git push --force-with-lease github build-<timestamp>:develop --tags`, checks out
   `develop` again, and deletes the temporary branch.

Back on the host, `push.sh` then:

- fetches the published `develop` over HTTPS, which needs no key on the host;
- renames your local `develop` to `develop-YYMMDDHHMM`, and recreates `develop` tracking `github/develop`;
- removes the image.

## 4. After publishing

Verify the release:

```bash
git status --short                  # clean
git rev-parse develop github/develop 'vX.Y.Z^{commit}'   # three equal hashes
git ls-remote --tags https://github.com/osbits/gorgany 'vX.Y.Z*'
(cd "$(mktemp -d)" && GOFLAGS=-mod=mod go list -m github.com/osbits/gorgany/v2@vX.Y.Z)
```

The last command also makes the module proxy fetch and cache the new version.

Then:

- Delete `develop-YYMMDDHHMM` and `backup/pre-rewrite-<timestamp>` once you are satisfied.
  Both point at the released history. `rm -rf .git/refs/original/` drops filter-branch's
  backups.
- `git fetch origin` restores the `origin/*` remote-tracking refs that the rewrite changed
  locally.
- Move the app template's `github.com/osbits/gorgany/v2` requirement to the new version, in a
  commit of its own, when the template should use the release.

## Troubleshooting

| Symptom | Cause and fix |
|---------|---------------|
| `Checking out develop failed because …/index.lock is still present`, after the push succeeded | Docker Desktop's file mount keeps an empty `index.lock` open after git exits. The script removes stale empty locks itself (`.github/index-lock.sh`). If one survives and no git process is running, remove it, then run `git checkout develop` and `git branch -D build-<timestamp>`. The release itself is published. |
| `Local branch develop-YYMMDDHHMM already exists; refusing to rename develop.` | Two runs within the same minute. Rename or delete the archive branch, then run `git fetch --no-tags https://github.com/osbits/gorgany +refs/heads/develop:refs/remotes/github/develop` and `git checkout -B develop --track github/develop`. The release itself is published. |
| `The release is published, but develop could not be fetched from github.` | The push succeeded, and the host could not reach GitHub. Local `develop` was not renamed. Run the `git fetch` that the message names, rename `develop` to `develop-YYMMDDHHMM`, then run `git checkout -b develop --track github/develop`. |
| `VERSION_TAG: unbound variable` | The script was run without a version. Run `git checkout develop`, delete the `build-*` branch it left, and run it again with the version. |
| `Tag vX.Y.Z already exists locally.` | The script reuses a local tag as it is. If the tag has not been pushed and points at the wrong commit, delete it locally (`git tag -d vX.Y.Z`) and rerun. If it has been pushed, release the next patch version instead. |
| `SSH private key not found` | Put the deploy key at `./id_osbits`, or set `ID_OSBITS_KEY_PATH`. |
