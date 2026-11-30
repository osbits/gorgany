---
name: release
description: Cut and publish a gorgany framework release (vX.Y.Z) — choose the version, run the checks, write the release commit (FrameworkVersion, CHANGELOG, MIGRATION_v2.md section), then publish with ./.github/push.sh. Use when asked to release, tag, publish or bump the framework version.
---

# Releasing the framework

The full procedure, with the reasons behind each step, is
[docs/RELEASING.md](../../../docs/RELEASING.md). Read it before you start. This skill is the
checklist to follow when you run the release yourself.

## Rules

- `./.github/push.sh` rewrites every local ref with `git filter-branch`, force-pushes
  `github/develop` with **all** local tags, and renames the local `develop`. Run it only after
  the user has said, in this conversation, to publish this version. Show them the pre-flight
  results first.
- Never push anything to `origin`. It holds the original, un-rewritten history.
- Never move or delete a pushed tag. Fix a bad release with the next patch version.
- The repository is public: release notes name no private client application.

## Checklist

1. **Version.** Patch for fixes, security fixes included. Minor for new API. Present your
   choice to the user, with the reason.
2. **Prepare.** `develop` is checked out and clean, and `CHANGELOG.md` `[Unreleased]` covers
   every user-visible change, including every changed golden file. If the toolchain moved,
   every pin moved with it (`toolchain_test.go` and the template's `test/arch` check them).
3. **Checks.** Run the block in RELEASING.md §1. The e2e harness runs in the background, as
   the only harness, on a quiet machine. A lone `concurrent_overlapping_batches` failure
   under load is the known flake: compare with the previous tag before blaming the release.
4. **Release commit:**
   - `FrameworkVersion` in `constants.go`;
   - the dated `## [X.Y.Z] - YYYY-MM-DD` heading with an intro paragraph, and a fresh empty
     `[Unreleased]`;
   - when applications must act, `## NN. Upgrading to vX.Y.Z` in `MIGRATION_v2.md` before
     `## Verification`, and the banner pointed at it.

   Run `go test ./...`, then commit with the message
   `Update migration guide for vX.Y.Z and framework version to X.Y.Z`.
5. **Pre-flight.** Run the four checks in RELEASING.md §3:
   - `github/develop` fast-forwards;
   - the non-osbits identity count is `0`;
   - no unpublished local tags;
   - `vX.Y.Z` is free.

   Report them to the user and wait for the go-ahead.
6. **Publish.** Run `./.github/push.sh vX.Y.Z` in the background, logging to the scratchpad,
   and always with the version argument.
7. **Verify.** Run RELEASING.md §4:
   - a clean tree, with `develop`, `github/develop` and the tag at one hash;
   - the remote tag exists;
   - `go list -m github.com/osbits/gorgany/v2@vX.Y.Z` resolves through the proxy.

   Then tell the user about the `develop-*` and `backup/pre-rewrite-*` branches the script
   left behind, which are theirs to delete.
