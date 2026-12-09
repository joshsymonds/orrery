#!/usr/bin/env bash
# Reproduces item 624: the lint step must still pass after the worktree that lint-built a cgo package is deleted.
#
#   scripts/in-devenv -c 'bash scripts/check-lint-stale-cgo.sh'
#
# It adds a temporary worktree at HEAD under /tmp and lints ./internal/store/ there with golangci-lint under the devenv
# environment, which carries -trimpath, as the lint step did before it built without -trimpath. Both runs use one private
# build cache and one private lint cache, and the temporary run leaves in that build cache the cgo output that names its
# worktree. The script removes that worktree and says so, then lints ./internal/store/ in this checkout with `just lint`,
# the lint step, on the same caches. It prints `lint after a deleted worktree: passed` and exits 0 when that lint passes;
# otherwise it exits non-zero with the lint output. Every exit removes the temporary worktree and directories.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"
tmp=""
wt=""
worktree_added=no

# remove_worktree removes the temporary worktree once, and says so.
remove_worktree() {
    [ "$worktree_added" = yes ] || return 0
    git -C "$root" worktree remove --force "$wt" || return 1
    worktree_added=no
    echo "check-lint-stale-cgo: removed the temporary worktree $wt"
}

cleanup() {
    local status=$?
    if ! remove_worktree; then
        echo "check-lint-stale-cgo: could not remove the temporary worktree $wt" >&2
        status=1
    fi
    if [ -n "$tmp" ]; then
        rm -rf -- "$tmp"
    fi
    git -C "$root" worktree prune
    exit "$status"
}
trap cleanup EXIT

tmp=$(mktemp -d /tmp/orrery-lint-stale-cgo.XXXXXX)
wt="$tmp/worktree"
export GOCACHE="$tmp/go-build" GOLANGCI_LINT_CACHE="$tmp/golangci-lint"

git -C "$root" worktree add --quiet --detach "$wt" HEAD
worktree_added=yes
echo "check-lint-stale-cgo: linting ./internal/store/ in the temporary worktree $wt, at HEAD"
if ! (cd "$wt" && golangci-lint run ./internal/store/); then
    echo "check-lint-stale-cgo: the lint in the temporary worktree failed before it was deleted" >&2
    exit 1
fi

remove_worktree
echo "check-lint-stale-cgo: linting ./internal/store/ in this checkout, with the same private caches"
# The lint recipe reads its caches from ORRERY_LINT_GOCACHE and ORRERY_LINT_CACHE: the devenv shell that runs a recipe
# reloads GOCACHE and GOLANGCI_LINT_CACHE from the snapshot, so they cannot carry the private caches to it.
if ! ORRERY_LINT_GOCACHE="$GOCACHE" ORRERY_LINT_CACHE="$GOLANGCI_LINT_CACHE" just lint ./internal/store/; then
    echo "lint after a deleted worktree: failed" >&2
    exit 1
fi
echo "lint after a deleted worktree: passed"
