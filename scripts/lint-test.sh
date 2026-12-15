#!/usr/bin/env bash
#
# Tests scripts/lint.sh against the failure a shared build cache causes. devenv shares one Go build cache between every
# checkout, and its GOFLAGS carry -trimpath, so a cgo package's processed source is cached under a key that names no
# checkout, while its //line directives name the checkout that first built it. This case builds two checkouts of one
# small module with a cgo file, both sharing one temporary GOCACHE under the GOFLAGS devenv sets. It lints the first
# through scripts/lint.sh and deletes it, then lints the second through scripts/lint.sh. The second lint must exit 0 and
# name no path of the deleted checkout.
#
# Usage: scripts/lint-test.sh   (run under scripts/in-devenv, which sets GOFLAGS; exits 0 when the case passes)

set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
lint="$root/scripts/lint.sh"
tmp="$(mktemp -d)"
trap 'rm -rf -- "$tmp"' EXIT

# The case reproduces the failure only with devenv's -trimpath in GOFLAGS, so it fails when that flag is missing rather
# than passing without reproducing anything.
case " ${GOFLAGS:-} " in
*" -trimpath "*) ;;
*)
    echo "FAIL: GOFLAGS has no -trimpath, so the case does not reproduce the shared cache key" \
        "(run it under scripts/in-devenv): GOFLAGS=${GOFLAGS:-unset}" >&2
    exit 1
    ;;
esac

# One build cache for both checkouts, as devenv gives every checkout. golangci-lint's lock lives in TMPDIR, which is
# private to this case, so the case does not queue behind the host's other lint runs.
export GOCACHE="$tmp/gocache"
export TMPDIR="$tmp/tmp"
mkdir -p "$TMPDIR"

# make_checkout DIR writes a small module with a cgo file, and the golangci-lint config that enables godot, the linter
# that reads a file's comments from disk.
make_checkout() {
    mkdir -p "$1/internal/store"
    printf 'module example.com/lintcase\n\ngo 1.21\n' >"$1/go.mod"
    cat >"$1/internal/store/sqlitestats.go" <<'EOF'
package store

/*
static int add(int a, int b) { return a + b; }
// add returns the sum of a and b.
*/
import "C"

// Add returns a plus b through C.
func Add(a, b int) int { return int(C.add(C.int(a), C.int(b))) }
EOF
    printf 'version: "2"\nlinters:\n  default: none\n  enable:\n    - godot\n' >"$1/.golangci.yml"
}

# lint_in DIR runs scripts/lint.sh over DIR's packages, with the golangci-lint cache devenv gives each checkout.
lint_in() {
    (cd "$1" && GOLANGCI_LINT_CACHE="$1/.golangci-cache" "$lint" ./...)
}

# lint_held DIR runs lint_in over DIR with TMPDIR set to held_tmp, where the test holds golangci-lint.lock. The local
# and export are scoped to this function, so the caller's TMPDIR is unchanged. Call it with FD 9 closed, so lint does
# not inherit the lock descriptor.
lint_held() {
    local TMPDIR="$held_tmp"
    export TMPDIR
    lint_in "$1"
}

first="$(mktemp -d "$tmp/checkout.XXXXXX")"
second="$(mktemp -d "$tmp/checkout.XXXXXX")"
make_checkout "$first"
make_checkout "$second"

rc1=0
out1=$(lint_in "$first" 2>&1) || rc1=$?
if [ "$rc1" -ne 0 ]; then
    echo "FAIL: the first checkout's lint exited $rc1, before anything was deleted" >&2
    printf '%s\n' "$out1" >&2
    exit 1
fi
rm -rf -- "$first"

rc2=0
out2=$(lint_in "$second" 2>&1) || rc2=$?
if grep -qF -- "$first" <<<"$out2"; then
    echo "FAIL: the second checkout's lint names the deleted checkout $first" >&2
    printf '%s\n' "$out2" >&2
    exit 1
fi
if [ "$rc2" -ne 0 ]; then
    echo "FAIL: the second checkout's lint exited $rc2" >&2
    printf '%s\n' "$out2" >&2
    exit 1
fi
echo "PASS: a cgo package linted through scripts/lint.sh from a second checkout that shares the build cache" \
    "exits 0 after the first checkout is deleted"

# Exercise the repository's actual lint settings. Make the shared lock path unusable
# inside this test's private TMPDIR so a serial runner fails without a timing race.
mkdir "$TMPDIR/golangci-lint.lock"
cp "$root/.golangci.yml" "$second/"
mkdir "$second/parallel"
cat >"$second/parallel/double.go" <<'EOF'
// Package parallel exercises lint.
package parallel

// Double adds n to itself.
func Double(n int) int { return n + n }
EOF
(cd "$second" && GOLANGCI_LINT_CACHE="$second/.golangci-cache" "$lint" ./parallel)
echo "PASS: repository lint runs without acquiring the shared runner lock"

# Use the full project config in a separate module. Serial mode would wait forever on our own lock. The held-lock
# controls run with their own TMPDIR, so the lock they hold is not the unusable path above.
fixture="$tmp/contender"
mkdir "$fixture"
cp "$root/.golangci.yml" "$fixture/"
if grep -Eq '^[[:space:]]*allow-serial-runners:[[:space:]]*true' "$fixture/.golangci.yml"; then
    echo "FAIL: serial lint would wait indefinitely for the competing lock" >&2
    exit 1
fi
printf 'module example.com/contender\n\ngo 1.22\n' >"$fixture/go.mod"
printf '// Package contender exercises concurrent lint.\npackage contender\n' >"$fixture/fixture.go"

held_tmp="$tmp/held-tmp"
mkdir "$held_tmp"
lock="$held_tmp/golangci-lint.lock"
exec 9>"$lock"
flock -n 9
lint_held "$fixture" 9>&-
# A separate open must still conflict with the holder, even if lint replaced the lock file.
probe=0
flock -n -E 42 "$lock" true || probe=$?
if [ "$probe" -ne 42 ]; then
    echo "FAIL: expected lock contention after lint, probe exited $probe" >&2
    exit 1
fi
echo "PASS: project lint exited 0 while a competing golangci-lint.lock remained held (probe exited $probe)"

printf '\nfunc unusedFixture() {}\n' >>"$fixture/fixture.go"
rc=0
out=$(lint_held "$fixture" 9>&- 2>&1) || rc=$?
exec 9>&-
if [ "$rc" -ne 1 ] || ! grep -E 'fixture.go:.*unusedFixture.*\(unused\)' <<<"$out"; then
    echo "FAIL: expected an unused function diagnostic, lint exited $rc" >&2
    printf '%s\n' "$out" >&2
    exit 1
fi
echo "PASS: project lint rejected the invalid fixture under contention (exit $rc)"
