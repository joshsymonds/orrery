#!/usr/bin/env bash
#
# Tests scripts/lint.sh against a scratch cgo module of its own, not the repository's packages. The module has one cgo
# package whose doc comment godot flags, and its own .golangci.yml, which enables godot alone. The runs have the
# devenv's GOFLAGS, -trimpath included, and one temporary GOCACHE, which both checkouts share as the devenv shares its
# cache across worktrees. Each checkout has its own golangci-lint cache, as the devenv gives each checkout one. The
# module is linted in checkout A through scripts/lint.sh, checkout A is removed, and a copy of the module is linted in
# checkout B through scripts/lint.sh with the same GOCACHE. A run that prints "parse input file" fails the test. A case
# passes only when its checkout's godot finding is reported at that checkout's own absolute path (--path-mode=abs
# prints it in full).
#
# Usage: scripts/lint-test.sh   (exits 0 when every case passes)

set -euo pipefail

lint="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lint.sh"
root="$(cd "$(mktemp -d)" && pwd -P)"
trap 'rm -rf -- "$root"' EXIT

# The devenv's build flags (devenv-base.nix), set here rather than inherited, so the test runs the same whatever shell
# runs it.
export GOFLAGS="-trimpath -tags=sqlite_preupdate_hook,libsqlite3"
export GOCACHE="$root/gocache"

src="$root/module"
mkdir -p "$src/cgoscratch"
printf 'module example.com/lintscratch\n\ngo 1.21\n' >"$src/go.mod"
# allow-parallel-runners skips golangci-lint's machine-wide lock, so the test waits on no other lint run.
cat >"$src/.golangci.yml" <<'EOF'
version: "2"
run:
  allow-parallel-runners: true
linters:
  default: none
  enable:
    - godot
EOF
cat >"$src/cgoscratch/cgo.go" <<'EOF'
package cgoscratch

/*
static int twice(int x) { return 2 * x; }
*/
import "C"

// Twice doubles x through C
func Twice(x int) int {
	return int(C.twice(C.int(x)))
}
EOF

failures=0
fail() {
    echo "FAIL: $1" >&2
    [ -z "${2:-}" ] || printf '%s\n' "$2" >&2
    failures=$((failures + 1))
}

# lint_in <checkout>: runs scripts/lint.sh in the checkout, with that checkout's golangci-lint cache. Sets out to its
# output, both streams, and rc to its exit status.
lint_in() {
    rc=0
    out=$(cd "$1" && GOLANGCI_LINT_CACHE="$1/.golangci-cache" "$lint" --path-mode=abs 2>&1) || rc=$?
}

# check_case <name> <checkout>: lints the checkout. The case passes when the run prints no parse error and reports the
# godot finding at the checkout's own path, with the exit 1 golangci-lint gives for findings.
check_case() {
    local name=$1 dir=$2 finding
    finding="$dir/cgoscratch/cgo.go:8:1: Comment should end in a period (godot)"
    lint_in "$dir"
    if grep -qF "parse input file" <<<"$out"; then
        fail "$name: a run read a cgo file at a path that is gone" "$out"
    elif [ "$rc" -eq 1 ] && grep -qxF -- "$finding" <<<"$out"; then
        # The run's own output goes first, so the finding and its path are on the page with the PASS line.
        printf '%s\n' "$out"
        echo "lint-test: PASS $name"
    else
        fail "$name: the godot finding is not reported at $dir (exit $rc)" "$out"
    fi
}

a="$root/checkout-a"
cp -R "$src" "$a"
check_case "first checkout reports godot at its own path" "$a"

# The first checkout goes away. The second is a copy of the module at another path, linted with the same GOCACHE.
rm -rf -- "$a"
b="$root/checkout-b"
cp -R "$src" "$b"
check_case "second checkout, after the first was removed, reports godot at its own path" "$b"

if [ "$failures" -ne 0 ]; then
    echo "lint-test: $failures failed" >&2
    exit 1
fi
