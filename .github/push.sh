#!/usr/bin/env bash
# Build and run a Docker container that publishes a release to GitHub using the id_osbits key.
# Canonical entrypoint: `./.github/push.sh vX.Y.Z`; do not run github.sh directly on the host.
# It rewrites local history, force-pushes github/develop with all local tags, and renames the
# local develop afterwards. Read docs/RELEASING.md (pre-flight checks) before running it.

set -euo pipefail

IMAGE_NAME="gorgany/github-push:latest"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=index-lock.sh
source "${SCRIPT_DIR}/index-lock.sh"
REPO_DIR="$SCRIPT_DIR/.."
KEY_FILE_DEFAULT="$REPO_DIR/id_osbits"

# Allow overriding the key path
KEY_FILE="${ID_OSBITS_KEY_PATH:-$KEY_FILE_DEFAULT}"

# Cleanup built image on exit unless KEEP_IMAGE=1
cleanup() {
  if [ "${KEEP_IMAGE:-0}" != "1" ]; then
    echo "Cleaning up Docker image: $IMAGE_NAME"
    docker rmi -f "$IMAGE_NAME" >/dev/null 2>&1 || true
    if [ "${PRUNE_DANGLING:-0}" = "1" ]; then
      docker image prune -f >/dev/null 2>&1 || true
    fi
  else
    echo "KEEP_IMAGE=1 set; skipping image removal."
  fi
}
trap cleanup EXIT

if [ ! -f "$KEY_FILE" ]; then
  echo "SSH private key not found at: $KEY_FILE" >&2
  echo "Place your key at $KEY_FILE or set ID_OSBITS_KEY_PATH=/path/to/id_osbits" >&2
  exit 1
fi

# Try to detect owner/repo from the 'github' remote
GITHUB_REPO_ENV="${GITHUB_REPO:-}"
if [ -z "$GITHUB_REPO_ENV" ]; then
  if git -C "$REPO_DIR" remote get-url github >/dev/null 2>&1; then
    url=$(git -C "$REPO_DIR" remote get-url github)
    if [[ "$url" =~ github\.com[:/]+([^/]+/[^/.]+) ]]; then
      GITHUB_REPO_ENV="${BASH_REMATCH[1]}"
    fi
  fi
fi

# Build the Docker image (always rebuild to ensure latest entrypoint/script)
echo "Building Docker image: $IMAGE_NAME"
docker build -f "$SCRIPT_DIR/Dockerfile" -t "$IMAGE_NAME" "$SCRIPT_DIR"

# On macOS, Docker Desktop shares volumes; ensure absolute paths
WORKDIR_MNT="$REPO_DIR"
KEY_MNT="$KEY_FILE"

# Prepare docker run arguments
RUN_ARGS=(
  --rm
  -v "$WORKDIR_MNT:/workspace"
  -v "$KEY_MNT:/ssh/id_osbits:ro"
  -e VERIFY_SSH="${VERIFY_SSH:-1}"
  -e AUTO_STASH="${AUTO_STASH:-}"
  -e BYPASS_DIRTY="${BYPASS_DIRTY:-}"
)

if [ -n "$GITHUB_REPO_ENV" ]; then
  RUN_ARGS+=( -e "GITHUB_REPO=$GITHUB_REPO_ENV" )
fi

# Default command to run inside the container: explicitly run the internal workflow
# Always invoke the internal script and pass through any arguments (e.g., version tag)
if [ "$#" -gt 0 ]; then
  CMD=(./.github/github.sh "$@")
else
  CMD=(./.github/github.sh)
fi

echo "Running container to perform GitHub push via Docker..."
docker run "${RUN_ARGS[@]}" "$IMAGE_NAME" "${CMD[@]}"

# The push publishes rewritten history to github/develop. Archive the local
# develop that was pushed from, then check out that published branch.
ARCHIVE_BRANCH="develop-$(date +%y%m%d%H%M)"
if ! git -C "$REPO_DIR" show-ref --verify --quiet refs/heads/develop; then
  echo "Local branch develop not found; cannot archive it." >&2
  exit 1
fi
if git -C "$REPO_DIR" show-ref --verify --quiet "refs/heads/${ARCHIVE_BRANCH}"; then
  echo "Local branch ${ARCHIVE_BRANCH} already exists; refusing to rename develop." >&2
  exit 1
fi

# branch -m does not need the index; the checkout below does. Clear a stale
# empty index.lock first so a leftover from the container does not rename
# develop and then fail.
if ! (cd "$REPO_DIR" && await_index_lock); then
  echo "Cannot update local branches: ${REPO_DIR}/.git/index.lock is still held." >&2
  exit 1
fi

# Before the rename, so that develop is still there if this fails. Over HTTPS, because the key that
# pushed is only in the container, and the repository is public.
echo "Fetching fresh develop from github"
if [ -n "$GITHUB_REPO_ENV" ]; then
  FETCH=(fetch --no-tags "https://github.com/${GITHUB_REPO_ENV}.git" "+refs/heads/develop:refs/remotes/github/develop")
else
  FETCH=(fetch github)
fi
if ! GIT_TERMINAL_PROMPT=0 git -C "$REPO_DIR" "${FETCH[@]}"; then
  echo "The release is published, but develop could not be fetched from github. Local develop is as it was." >&2
  echo "Fetch it later: git ${FETCH[*]}" >&2
  exit 1
fi

echo "Renaming local branch develop to ${ARCHIVE_BRANCH}"
git -C "$REPO_DIR" branch -m develop "${ARCHIVE_BRANCH}"
(
  cd "$REPO_DIR"
  git_locked checkout -b develop --track github/develop
)

echo "Done. Local develop now tracks github/develop; previous develop is ${ARCHIVE_BRANCH}."
