#!/usr/bin/env bash
# GitHub release helper. Run it through the host wrapper: `./.github/push.sh vX.Y.Z`.
# The procedure, pre-flight checks and recovery steps are in docs/RELEASING.md.
#
# With a version (the only supported use), in order:
#   - set constants.go FrameworkVersion to X.Y.Z, committing only if it changed;
#   - rewrite author/committer to osbits on EVERY local ref (filter-branch -- --all);
#   - replace the private upstream's module path (OLD_BASE) in tracked files, committing
#     if anything changed;
#   - create the annotated tag vX.Y.Z on the result;
#   - force-push (with lease) the result to github/develop together with ALL local tags.
# The version argument does not skip the rewrite: both paths below run.
#
# Without a version the rewrite runs and the script then fails at the tag step
# (VERSION_TAG is unset under `set -u`), leaving the checkout on a build-* branch.

set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=index-lock.sh
source "${SCRIPT_DIR}/index-lock.sh"

AUTHOR_NAME="osbits"
AUTHOR_EMAIL="foundation@osbits.io"
COMMITTER_NAME="osbits"
COMMITTER_EMAIL="foundation@osbits.io"

# Replacement from old host to new host
OLD_BASE="git.qix.sx/gorgany/"
NEW_BASE="github.com/osbits/"

# Flow configuration (as confirmed):
BASE_BRANCH="develop"
REMOTE_NAME="github"
TEMP_BRANCH_BASE="build"

AUTO_STASH="${AUTO_STASH:-0}"
BYPASS_DIRTY="${BYPASS_DIRTY:-0}"

# Ensure we're inside a git repository
if ! git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
  echo "This script must be run inside a Git repository." >&2
  exit 1
fi

# Configure identity for commits inside containerized runs (no global config required)
# Set repo-local identity to avoid "Author identity unknown" during the replacement commit.
# Also export env vars as a safeguard so any child git process sees correct identity.
{
  git config user.name "${AUTHOR_NAME}" || true
  git config user.email "${AUTHOR_EMAIL}" || true
  # Some environments require explicit committer identity
  git config committer.name "${COMMITTER_NAME}" || true
  git config committer.email "${COMMITTER_EMAIL}" || true
  # Prefer repo config only
  git config user.useConfigOnly true || true
  # In root-in-container scenarios, mark this directory as safe to avoid ownership warnings
  git config --global --add safe.directory "$(pwd)" 2>/dev/null || true

  export GIT_AUTHOR_NAME="${AUTHOR_NAME}"
  export GIT_AUTHOR_EMAIL="${AUTHOR_EMAIL}"
  export GIT_COMMITTER_NAME="${COMMITTER_NAME}"
  export GIT_COMMITTER_EMAIL="${COMMITTER_EMAIL}"
} >/dev/null 2>&1 || true

# Common helpers
maybe_stash() {
  if ! git diff --quiet || ! git diff --cached --quiet; then
    if [ "$BYPASS_DIRTY" = "1" ]; then
      echo "Working tree is dirty but BYPASS_DIRTY=1 set; continuing without stashing."
    elif [ "$AUTO_STASH" = "1" ]; then
      echo "Working tree is dirty; AUTO_STASH=1 set. Stashing changes..."
      git stash push -u -k -m "auto-stash-$(date +%Y%m%d%H%M%S)" || true
      AUTO_STASH_STATE=1
    else
      echo "Your working tree has uncommitted changes. Please commit or stash them before running this script." >&2
      echo "Alternatively, set AUTO_STASH=1 to stash automatically, or BYPASS_DIRTY=1 to proceed at your own risk." >&2
      exit 1
    fi
  fi
}

restore_stash() {
  if [ "${AUTO_STASH_STATE:-0}" = "1" ]; then
    echo "Restoring working tree from auto-stash..."
    # Try pop first; if it fails (conflicts), attempt apply then drop
    if git stash pop -q >/dev/null 2>&1; then
      echo "Auto-stash restored."
    else
      echo "Auto-stash pop had issues; attempting apply..." >&2
      git stash apply -q || true
      git stash drop -q || true
    fi
  fi
}
trap restore_stash EXIT

normalize_version() {
  local v="$1"
  [[ "$v" =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || return 1
  printf '%s' "$v"
}

update_framework_version() {
  local vtag="$1"      # e.g., v1.2.3
  local v_no_v="${vtag#v}"
  local file="constants.go"
  if [ ! -f "$file" ]; then
    echo "constants.go not found at $file" >&2
    exit 1
  fi
  perl -0777 -pi -e "s/const[[:space:]]+FrameworkVersion[[:space:]]*=\s*\"[^\"]*\"/const FrameworkVersion = \"${v_no_v}\"/" "$file"
  await_index_lock
  if ! git diff --quiet -- "$file"; then
    git_locked add "$file"
    git_locked commit -m "bump: FrameworkVersion ${v_no_v} (tag ${vtag})"
  else
    echo "FrameworkVersion already set to ${v_no_v}; no commit created."
  fi
}

VERSION_INPUT="${1:-}"
if [ -n "$VERSION_INPUT" ]; then
  # Version given: set FrameworkVersion, then fall through to the rewrite and publish below.
  if ! VERSION_TAG=$(normalize_version "$VERSION_INPUT"); then
    echo "Invalid version format: '$VERSION_INPUT'. Expected like v1.2.3" >&2
    exit 1
  fi

  # Ensure on a branch, not detached
  CURRENT_BRANCH=$(git rev-parse --abbrev-ref HEAD)
  if [ "$CURRENT_BRANCH" = "HEAD" ]; then
    echo "Detached HEAD detected. Please checkout a branch before pushing." >&2
    exit 1
  fi

  maybe_stash
  update_framework_version "$VERSION_TAG"

  echo "Done (version mode)."
fi

# Rewrite and publish (always runs; needs VERSION_TAG from the version argument)
original_branch=$(git rev-parse --abbrev-ref HEAD)

# Ensure base branch exists locally
if ! git show-ref --verify --quiet "refs/heads/${BASE_BRANCH}"; then
  echo "Base branch '${BASE_BRANCH}' not found locally. Attempting to fetch from ${REMOTE_NAME}..."
  git fetch "${REMOTE_NAME}" "${BASE_BRANCH}:${BASE_BRANCH}"
fi

# Switch to base branch if not already on it
if [ "${original_branch}" != "${BASE_BRANCH}" ]; then
  echo "Checking out base branch '${BASE_BRANCH}'"
  git_locked checkout "${BASE_BRANCH}"
fi

# Create a unique temp branch name to avoid collisions
suffix=$(date +%Y%m%d%H%M%S)
TEMP_BRANCH="${TEMP_BRANCH_BASE}-${suffix}"

echo "Creating and switching to temporary branch: ${TEMP_BRANCH} (from ${BASE_BRANCH})"
git_locked checkout -b "${TEMP_BRANCH}" "${BASE_BRANCH}"

# Safety backup branch (optional)
backup_branch="backup/pre-rewrite-${suffix}"
echo "Creating safety backup branch: ${backup_branch} (from ${TEMP_BRANCH})"
git branch "${backup_branch}"

# Rewrite authors/committers across the entire repo (branches + tags) as requested
# shellcheck disable=SC2016
set +e
git filter-branch -f \
  --tag-name-filter cat \
  --commit-filter '
        GIT_AUTHOR_NAME="osbits";
        GIT_AUTHOR_EMAIL="foundation@osbits.io";
        GIT_COMMITTER_NAME="osbits";
        GIT_COMMITTER_EMAIL="foundation@osbits.io";
        git commit-tree "$@";
    ' \
  -- --all
status=$?
set -e
if [ $status -ne 0 ]; then
  echo "git filter-branch failed. Aborting." >&2
  git_locked checkout "${BASE_BRANCH}" || true
  exit 1
fi

echo "Done rewriting commit metadata and tags. Now replacing occurrences in tracked files:"
echo "  ${OLD_BASE} -> ${NEW_BASE}"

# filter-branch's final index update can leave an empty index.lock on the
# Docker Desktop mount. diff still exits 0, and tag and push never look at the
# lock, so the failure shows up only on the checkout after the publish.
if ! await_index_lock; then
  echo "Warning: index.lock is still held after rewriting history. The publish will continue." >&2
fi

# Replace only in tracked files, avoid touching .git
if [ -z "$(git ls-files)" ]; then
  echo "No tracked files found to update."
else
  # Use Perl for portable in-place replacement across platforms (macOS/Linux)
  # Run on all tracked files safely, handling special characters via NUL separation
  # Exclude any files that are inside directories whose names start with a dot (e.g., .git, .github, .cache) at any depth.
  # Keep dotfiles themselves (like .env) eligible for replacement.
  git ls-files -z -- ':(glob)**' ':(glob,exclude).*/**' ':(glob,exclude)**/.*/**' \
    | xargs -0 perl -0777 -pi -e 's/git\.qix\.sx\/gorgany\//github\.com\/osbits\//g'

  git ls-files -z -- ':(glob)**' ':(glob,exclude).*/**' ':(glob,exclude)**/.*/**' \
    | xargs -0 perl -0777 -pi -e 's/github\.com\/osbits\/gorgany\.git/github\.com\/osbits\/gorgany/g'

  if ! git diff --quiet; then
    git_locked add -A
    git_locked commit -m "Replace ${OLD_BASE} with ${NEW_BASE} across repository"
    echo "Committed replacement changes."
  else
    echo "No replacements were necessary."
  fi
fi

# Create annotated tag if missing
if git rev-parse -q --verify "refs/tags/${VERSION_TAG}" >/dev/null; then
  echo "Tag ${VERSION_TAG} already exists locally."
else
  echo "Creating tag ${VERSION_TAG}"
  git tag -a "$VERSION_TAG" -m "Release ${VERSION_TAG}"
fi

# Push temp branch to remote develop, rewriting history and tags
echo "Force-pushing rewritten history to ${REMOTE_NAME}/develop (from ${TEMP_BRANCH}) with tags..."
git push --force-with-lease "${REMOTE_NAME}" "${TEMP_BRANCH}:develop" --tags

echo "Switching back to base branch '${BASE_BRANCH}'"
if ! git_locked checkout "${BASE_BRANCH}"; then
  lock="$(git rev-parse --absolute-git-dir)/index.lock"
  if [ -e "$lock" ]; then
    cat >&2 <<EOF
The push to ${REMOTE_NAME}/develop already succeeded, including tag ${VERSION_TAG}.
Checking out ${BASE_BRANCH} failed because ${lock} is still present.
If that file is empty and no git process is running, remove it and run:
  git checkout ${BASE_BRANCH}
  git branch -D ${TEMP_BRANCH}
EOF
  else
    echo "The push to ${REMOTE_NAME}/develop already succeeded, including tag ${VERSION_TAG}, but checking out ${BASE_BRANCH} failed." >&2
  fi
  exit 1
fi

echo "Deleting temporary branch '${TEMP_BRANCH}' locally"
git branch -D "${TEMP_BRANCH}"

cat <<EOF
All done.
- Remote updated: ${REMOTE_NAME}/develop (force-with-lease) + tags
- Local branch restored: ${BASE_BRANCH}
- Temporary branch deleted: ${TEMP_BRANCH}
- Safety backup kept: ${backup_branch}

Optional cleanup of filter-branch backups:
  rm -rf .git/refs/original/
  git reflog expire --expire=now --all
  git gc --prune=now --aggressive
EOF
