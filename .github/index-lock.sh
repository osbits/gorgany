# Shared by github.sh (inside the Docker VM) and push.sh (on the host).
#
# Git takes the index by creating an empty .git/index.lock with O_EXCL, writing
# the new index into it, and renaming it over .git/index. checkout needs that
# file; tag and push do not. On a Docker Desktop virtiofs mount the Apple VM
# keeps the empty lock open after the git command that created it has exited,
# so the file is still there for the checkout that follows a successful push.
# An empty lock older than a couple of seconds is not a writer: a live git
# fills the file immediately. A non-empty lock is an index write in progress
# and is left alone.
#
# release_stale_index_lock returns 0 when no lock is present, 10 when a stale
# empty lock was removed, and 11 when a lock is still present. Callers must
# use `||`; 10 is success and would trip `set -e` on its own.

release_stale_index_lock() {
  local lock now mtime age
  lock="$(git rev-parse --absolute-git-dir)/index.lock"
  if [ ! -f "$lock" ]; then
    return 0
  fi
  if [ -s "$lock" ]; then
    return 11
  fi
  now="$(date +%s)"
  # Alpine stat in the push container, BSD stat on the host.
  mtime="$(stat -c %Y "$lock" 2>/dev/null || stat -f %m "$lock" 2>/dev/null || true)"
  if [ -z "$mtime" ]; then
    echo "Could not read the mtime of ${lock}" >&2
    return 11
  fi
  age="$((now - mtime))"
  # A negative age is clock skew between the VM and the host. Waiting would
  # never make it two seconds old, and an empty lock is still not a writer.
  if [ "$age" -ge 0 ] && [ "$age" -lt 2 ]; then
    return 11
  fi
  echo "Removing stale empty index lock: ${lock}" >&2
  rm -f -- "$lock" || true
  if [ -f "$lock" ]; then
    echo "Could not remove ${lock}" >&2
    return 11
  fi
  return 10
}

await_index_lock() {
  local attempt status
  attempt=1
  while [ "$attempt" -le 5 ]; do
    status=0
    release_stale_index_lock || status=$?
    if [ "$status" -eq 0 ] || [ "$status" -eq 10 ]; then
      return 0
    fi
    echo "Waiting for index.lock to clear (${attempt}/5)..." >&2
    sleep 1
    attempt="$((attempt + 1))"
  done
  echo "index.lock is still present: $(git rev-parse --absolute-git-dir)/index.lock" >&2
  return 1
}

# Run git once the index lock is free. Explicit status checks, so the function
# still reports failure when the caller invoked it from `if` (set -e is off there).
git_locked() {
  local attempt
  attempt=1
  while [ "$attempt" -le 5 ]; do
    if ! await_index_lock; then
      return 1
    fi
    if git "$@"; then
      return 0
    fi
    if [ ! -e "$(git rev-parse --absolute-git-dir)/index.lock" ]; then
      return 1
    fi
    echo "git $* failed while index.lock exists; retrying (${attempt}/5)." >&2
    attempt="$((attempt + 1))"
  done
  return 1
}
