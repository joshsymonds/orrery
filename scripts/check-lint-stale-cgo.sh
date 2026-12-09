#!/usr/bin/env bash
# Reproduces item 624: the lint step must still pass after the worktree that lint-built a cgo package is deleted.
#
#   scripts/in-devenv -c 'bash scripts/check-lint-stale-cgo.sh'
#
# Both lint runs use `just lint`, the lint step that check-changed also runs, and one private Go build cache, so the
# cgo output the first run compiles stays in the cache for the second. The first run lints ./internal/store/ in a
# temporary worktree at HEAD under /tmp, and that output's //line paths name the worktree. The script removes the
# worktree and says so, then lints ./internal/store/ in this checkout. Each run has its own empty golangci-lint cache,
# so the second run cannot replay the first run's analysis from a lint cache. It must read the build cache. The script
# prints the lint cache each run uses. It prints `lint after a deleted worktree: passed` and exits 0 when the second lint
# passes; otherwise it exits non-zero with the lint output. Every exit removes the temporary worktree and directories.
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
gocache="$tmp/go-build"
first_cache="$tmp/golangci-lint-first"
second_cache="$tmp/golangci-lint-second"
mkdir "$first_cache" "$second_cache"

# The lint recipe reads its caches from ORRERY_LINT_GOCACHE and ORRERY_LINT_CACHE: the devenv shell that runs a recipe
# reloads GOCACHE and GOLANGCI_LINT_CACHE from the snapshot, so they cannot carry the private caches to it.
git -C "$root" worktree add --quiet --detach "$wt" HEAD
worktree_added=yes
echo "check-lint-stale-cgo: linting ./internal/store/ in the temporary worktree $wt, at HEAD"
echo "check-lint-stale-cgo: GOLANGCI_LINT_CACHE=$first_cache for the lint in the temporary worktree"
if ! (cd "$wt" && ORRERY_LINT_GOCACHE="$gocache" ORRERY_LINT_CACHE="$first_cache" just lint ./internal/store/); then
    echo "check-lint-stale-cgo: the lint in the temporary worktree failed before it was deleted" >&2
    exit 1
fi

remove_worktree
echo "check-lint-stale-cgo: linting ./internal/store/ in this checkout, with the shared build cache and a fresh lint cache"
echo "check-lint-stale-cgo: GOLANGCI_LINT_CACHE=$second_cache for the lint in this checkout"
if ! ORRERY_LINT_GOCACHE="$gocache" ORRERY_LINT_CACHE="$second_cache" just lint ./internal/store/; then
    echo "lint after a deleted worktree: failed" >&2
    exit 1
fi
echo "lint after a deleted worktree: passed"
