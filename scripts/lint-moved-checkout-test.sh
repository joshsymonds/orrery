#!/usr/bin/env bash
#
# Tests that lint still runs in a checkout after an earlier checkout of the same sources, which the Go build cache was
# filled from, has been deleted. Two sequences run on mktemp directories. Each exports the HEAD tree (git archive) into
# checkout A, lints in A, deletes A, exports checkout B the same way and lints in B, with one private Go build cache shared
# by A and B and a fresh golangci-lint cache for every run. The control lints with golangci-lint as devenv sets it, which
# keeps -trimpath, and must fail in B on the deleted A's internal/store file. The fix lints with scripts/lint.sh in fresh
# checkouts, which must pass in B.
#
# Each exported checkout has the `#cgo CFLAGS: -I${SRCDIR}` line removed from its internal/store/sqlitestats.go. That line
# puts the package directory into the cgo compile key, so the shared cache keeps internal/store's cgo output per checkout
# and the control could not reproduce the stale path. The repository's own file keeps the line.
#
# Usage: scripts/lint-moved-checkout-test.sh   (run inside scripts/in-devenv; exits 0 when the control and the fix hold)

set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"
repo="$(cd "$here/.." && pwd -P)"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
root="$(cd "$root" && pwd -P)"

# The control reproduces only with the devenv's -trimpath, so refuse to run without it rather than pass for the wrong reason.
case " ${GOFLAGS:-} " in
*" -trimpath "*) ;;
*)
    echo "lint-moved-checkout: GOFLAGS has no -trimpath, so the control cannot reproduce; run this under scripts/in-devenv" >&2
    exit 1
    ;;
esac

failures=0
fail() {
    echo "lint-moved-checkout: FAIL: $1" >&2
    if [ -n "${2:-}" ]; then
        printf '%s\n' "$2" >&2
    fi
    failures=$((failures + 1))
}

# export_head DIR extracts the tree at HEAD of this repository into DIR.
export_head() {
    mkdir -p "$1"
    git -C "$repo" archive --format=tar HEAD | tar -x -C "$1"
}

# drop_cgo_cflags DIR deletes the `#cgo CFLAGS: -I${SRCDIR}` line from the exported checkout DIR's internal/store/sqlitestats.go.
drop_cgo_cflags() {
    sed -i '/^#cgo CFLAGS: -I\${SRCDIR}$/d' "$1/internal/store/sqlitestats.go"
}

# run_in DIR GOCACHE OUT COMMAND... runs COMMAND in the checkout DIR with the Go build cache GOCACHE and a fresh
# golangci-lint cache, writes its output to OUT and returns its status.
run_in() {
    local dir=$1 gocache=$2 out=$3
    shift 3
    local lintcache
    lintcache=$(mktemp -d "$root/golangci-cache.XXXXXX")
    (cd "$dir" && env GOCACHE="$gocache" GOLANGCI_LINT_CACHE="$lintcache" "$@") >"$out" 2>&1
}

# moved_checkout NAME COMMAND... exports checkout NAME-a and runs COMMAND in it, deletes NAME-a, exports NAME-b and runs
# COMMAND in it. Both runs share one Go build cache, made for this sequence. Sets first_rc and second_rc to the statuses
# of the two runs, and first_out and second_out to the files holding their output.
moved_checkout() {
    local name=$1 gocache a b
    shift
    gocache=$(mktemp -d "$root/$name-gocache.XXXXXX")
    a="$root/$name-a"
    b="$root/$name-b"

    export_head "$a"
    drop_cgo_cflags "$a"
    first_out="$root/$name-a.out"
    first_rc=0
    run_in "$a" "$gocache" "$first_out" "$@" || first_rc=$?
    rm -rf -- "$a"

    export_head "$b"
    drop_cgo_cflags "$b"
    second_out="$root/$name-b.out"
    second_rc=0
    run_in "$b" "$gocache" "$second_out" "$@" || second_rc=$?
}

moved_checkout control golangci-lint run ./internal/store/
if [ "$first_rc" -ne 0 ]; then
    fail "golangci-lint run in the first checkout exits $first_rc before it is deleted" "$(cat "$first_out")"
elif [ "$second_rc" -eq 0 ]; then
    fail "the control passes: golangci-lint run in the second checkout exits 0 after the first is deleted"
else
    named=$(grep -F -- "$root/control-a/" "$second_out" || :)
    if grep -qF 'no such file or directory' <<<"$named"; then
        echo "lint-moved-checkout: control reproduces the stale cgo path"
        echo "lint-moved-checkout: control output: $named"
    else
        fail "the control fails, but not on the deleted first checkout's file" "$(cat "$second_out")"
    fi
fi

moved_checkout fix scripts/lint.sh ./internal/store/
if [ "$first_rc" -ne 0 ]; then
    fail "scripts/lint.sh exits $first_rc in the first checkout before it is deleted" "$(cat "$first_out")"
elif [ "$second_rc" -ne 0 ]; then
    fail "scripts/lint.sh exits $second_rc in the second checkout after the first is deleted" "$(cat "$second_out")"
else
    echo "lint-moved-checkout: PASS lint after the first checkout is deleted"
fi

if [ "$failures" -ne 0 ]; then
    echo "lint-moved-checkout: $failures failed" >&2
    exit 1
fi
