#!/usr/bin/env bash
#
# Tests scripts/check-changed.sh without running a check: a scratch git repository holds a small Go module (base; mid,
# which imports base; top, which imports mid; and other, which is unrelated), a commit that changes proto/, a later
# commit that changes internal/base, a copy of check-changed.sh and of lint.sh, a stub of this test and fakes of
# test-budget.sh and test-deadline.sh. The copy runs with fake just, golangci-lint and go first on PATH, and the copy of
# lint.sh runs the fake golangci-lint, so the lint call shows as a line of the run. The fake go passes every command
# but `go test` through to the real go, and prints the `go test` call instead of running it. Covers the base each source
# selects (argument, ORRERY_GATE_BASE, the merge base with origin/main) and the first line that names it, a non-ancestor
# ORRERY_GATE_BASE failing, the lint call on ./... and on the selected packages, and a change to check-changed.sh
# selecting this test. Also covers a change to each toolchain file selecting every package, and the holdertest rule: a
# scratch cmd/orrery imports engine, and server's test imports a holdertest stub, so a change to engine selects server,
# with cmd/orrery, internal/integration and internal/tmuxconf.
#
# Usage: scripts/check-changed-test.sh   (exits 0 when every case passes)

set -euo pipefail

checked="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/check-changed.sh"
lint="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/lint.sh"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT

# A hook's git variables would point the scratch repository at the caller's, and the caller's git configuration would
# change the commits and the merge base.
# shellcheck disable=SC2046 # one word per variable name
unset $(git rev-parse --local-env-vars 2>/dev/null)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid

repo="$root/repo"
fakes="$root/fakes"
mkdir -p "$repo" "$fakes"
FAKE_REAL_GO="$(command -v go)"
export FAKE_REAL_GO

cat >"$fakes/just" <<'EOF'
#!/usr/bin/env bash
echo "just $*"
EOF
cat >"$fakes/golangci-lint" <<'EOF'
#!/usr/bin/env bash
echo "golangci-lint $*"
EOF
cat >"$fakes/go" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = test ]; then
    echo "go test $*"
    exit 0
fi
exec "$FAKE_REAL_GO" "$@"
EOF
chmod +x "$fakes/"*

cd "$repo"
git init -q -b main
mkdir -p internal/base internal/mid internal/top internal/other scripts
printf 'module example.com/scratch\n\ngo 1.21\n' >go.mod
printf 'test-artifacts/\n' >.gitignore
cat >internal/base/base.go <<'EOF'
package base

// Value is the constant the packages above build on.
func Value() int { return 1 }
EOF
cat >internal/mid/mid.go <<'EOF'
package mid

import "example.com/scratch/internal/base"

// Mid adds one to base.Value.
func Mid() int { return base.Value() + 1 }
EOF
cat >internal/top/top.go <<'EOF'
package top

import "example.com/scratch/internal/mid"

// Top adds one to mid.Mid.
func Top() int { return mid.Mid() + 1 }
EOF
cat >internal/other/other.go <<'EOF'
package other

// Other stands alone.
func Other() int { return 2 }
EOF
# The toolchain files: a change to any of them selects every package. Each holds placeholder text.
toolchain=(flake.nix flake.lock devenv.nix devenv-base.nix devenv.yaml devenv.lock .golangci.yml justfile scripts/in-devenv)
for f in "${toolchain[@]}"; do
    printf 'placeholder\n' >"$f"
done
# The holdertest rule: cmd/orrery imports engine; server's test imports the holdertest stub, which stands in for
# internal/holdertest, and server does not import cmd/orrery, so only the rule can select it.
mkdir -p internal/engine internal/holdertest internal/server cmd/orrery
printf 'package engine\n\n// Run is what cmd/orrery starts.\nfunc Run() {}\n' >internal/engine/engine.go
printf 'package main\n\nimport "example.com/scratch/internal/engine"\n\nfunc main() { engine.Run() }\n' >cmd/orrery/main.go
printf 'package holdertest\n\n// Main stands in for holdertest.Main, which go installs cmd/orrery.\nfunc Main() {}\n' \
    >internal/holdertest/holdertest.go
printf 'package server\n\n// Serve is a stand-in for a package whose tests use holdertest.\nfunc Serve() {}\n' >internal/server/server.go
cat >internal/server/server_test.go <<'EOF'
package server

import (
	"testing"

	"example.com/scratch/internal/holdertest"
)

func TestServer(t *testing.T) { holdertest.Main() }
EOF
cp "$checked" scripts/check-changed.sh
cp "$lint" scripts/lint.sh
cat >scripts/check-changed-test.sh <<'EOF'
#!/usr/bin/env bash
# A stand-in for the self-test in this tree: the copied check-changed.sh runs it, and it prints that it ran.
echo "check-changed-test: stub ran"
EOF
cat >scripts/test-budget.sh <<'EOF'
#!/usr/bin/env bash
# A stand-in for test-budget.sh: it prints its call and writes the --lines file that the check reads.
echo "test-budget $*"
while [ "$#" -gt 0 ]; do
    case "$1" in
        --lines) printf 'test-budget: fake\n' >"$2"; shift 2 ;;
        *) shift ;;
    esac
done
EOF
cat >scripts/test-deadline.sh <<'EOF'
#!/usr/bin/env bash
# A stand-in for test-deadline.sh: it prints its call.
echo "test-deadline $*"
EOF
chmod +x scripts/*.sh
git add -A
git commit -q -m "scratch base"
c0=$(git rev-parse HEAD)
git update-ref refs/remotes/origin/main "$c0"

mkdir proto
printf 'syntax = "proto3";\n' >proto/scratch.proto
git add -A
git commit -q -m "proto change"
c1=$(git rev-parse HEAD)

cat >internal/base/base.go <<'EOF'
package base

// Value is the constant the packages above build on.
func Value() int { return 2 }
EOF
git add -A
git commit -q -m "base change"

# A commit that no branch of HEAD reaches: the non-ancestor case.
side=$(git commit-tree "$(git rev-parse "$c0^{tree}")" -p "$c0" -m side)
c0s=$(git rev-parse --short "$c0")
c1s=$(git rev-parse --short "$c1")

# run_check <ORRERY_GATE_BASE, or empty to unset it> [BASE argument]: runs the copied script in the scratch repository,
# with the fakes first on PATH. Sets out to its output, both streams, and rc to its exit status.
run_check() {
    local gate=$1
    shift
    rc=0
    if [ -n "$gate" ]; then
        out=$(cd "$repo" && env ORRERY_GATE_BASE="$gate" PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    else
        out=$(cd "$repo" && env -u ORRERY_GATE_BASE PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    fi
}

run_check "$c1"
out_gate=$out rc_gate=$rc
run_check ""
out_merge=$out rc_merge=$rc
run_check "" ""
out_empty=$out rc_empty=$rc
run_check "$c1" "$c0"
out_arg=$out rc_arg=$rc
run_check "$side"
out_side=$out rc_side=$rc
printf '\n# edited for the self-test case\n' >>"$repo/scripts/check-changed.sh"
run_check "$c1"
out_self=$out rc_self=$rc
git checkout -q -- scripts/check-changed.sh
run_check "$c1" --weight
out_weight_light=$out rc_weight_light=$rc
run_check "" --weight "$c0"
out_weight_full=$out rc_weight_full=$rc
run_check "" --weight HEAD
out_weight_none=$out rc_weight_none=$rc

failures=0
pass() {
    echo "ok: $*"
}
fail() {
    echo "FAIL: $1" >&2
    [ -z "${2:-}" ] || printf '%s\n' "$2" >&2
    failures=$((failures + 1))
}
contains() {
    grep -qF -- "$2" <<<"$1"
}
contains_line() {
    grep -qxF -- "$2" <<<"$1"
}

if contains_line "$out_gate" "check-changed: Go packages: ./internal/base ./internal/mid ./internal/top" \
    && [ "$rc_gate" -eq 0 ] && ! contains "$out_gate" "./..."; then
    pass "ORRERY_GATE_BASE at the later commit's parent selects its package and importers, not ./..."
else
    fail "ORRERY_GATE_BASE at the parent does not select its package and importers" "$out_gate"
fi

if contains_line "$out_merge" "check-changed: Go packages: ./..." && [ "$rc_merge" -eq 0 ]; then
    pass "no argument and no ORRERY_GATE_BASE diff from the merge base with origin/main and select ./..."
else
    fail "no argument and no ORRERY_GATE_BASE does not select ./... from the merge base" "$out_merge"
fi

if contains_line "$out_merge" "golangci-lint run"; then
    pass "the whole-tree case runs the lint call, with no package argument, through scripts/lint.sh"
else
    fail "the whole-tree case does not run the lint call through scripts/lint.sh" "$out_merge"
fi

if contains_line "$out_gate" "golangci-lint run ./internal/base ./internal/mid ./internal/top"; then
    pass "the per-package case lints the selected packages through scripts/lint.sh"
else
    fail "the per-package case does not lint the selected packages through scripts/lint.sh" "$out_gate"
fi

if contains_line "$out_empty" "check-changed: Go packages: ./..." && [ "$rc_empty" -eq 0 ]; then
    pass "an empty argument counts as no argument"
else
    fail "an empty argument does not fall through to the merge base" "$out_empty"
fi

if contains_line "$out_arg" "check-changed: Go packages: ./..." && [ "$rc_arg" -eq 0 ]; then
    pass "a BASE argument wins over ORRERY_GATE_BASE"
else
    fail "a BASE argument does not win over ORRERY_GATE_BASE" "$out_arg"
fi

if [ "$rc_side" -ne 0 ] && contains "$out_side" "$side" \
    && contains "$out_side" "is not an ancestor of HEAD" && ! contains "$out_side" "Go packages"; then
    pass "an ORRERY_GATE_BASE that is not an ancestor of HEAD fails, naming it, before selecting anything"
else
    fail "an ORRERY_GATE_BASE that is not an ancestor of HEAD does not fail naming it" "$out_side"
fi

first_gate=${out_gate%%$'\n'*}
first_arg=${out_arg%%$'\n'*}
first_merge=${out_merge%%$'\n'*}
if [ "$first_gate" = "check-changed: base $c1s from ORRERY_GATE_BASE" ] \
    && [ "$first_arg" = "check-changed: base $c0s from argument" ] \
    && [ "$first_merge" = "check-changed: base $c0s from merge base" ]; then
    pass "the first line names the base and its source: argument, ORRERY_GATE_BASE or merge base"
else
    fail "the first line does not name the base and its source" "$first_gate / $first_arg / $first_merge"
fi

if contains "$out_self" "check-changed-test: stub ran" && [ "$rc_self" -eq 0 ] \
    && ! contains "$out_gate" "stub ran"; then
    pass "a change to scripts/check-changed.sh selects check-changed-test, and a Go-only change does not"
else
    fail "a change to scripts/check-changed.sh does not select check-changed-test" "$out_self"
fi

if [ "$out_weight_light" = light ] && [ "$rc_weight_light" -eq 0 ]; then
    pass "--weight prints only light for a change whose selection is some packages"
else
    fail "--weight does not print only light for a narrow change" "$out_weight_light"
fi

if [ "$out_weight_full" = full ] && [ "$rc_weight_full" -eq 0 ]; then
    pass "--weight prints only full for a change to proto/, whose selection is every package"
else
    fail "--weight does not print only full for a change to proto/" "$out_weight_full"
fi

if [ "$out_weight_none" = light ] && [ "$rc_weight_none" -eq 0 ]; then
    pass "--weight prints only light when nothing changed"
else
    fail "--weight does not print only light when nothing changed" "$out_weight_none"
fi

# Each case below changes one file in the working tree, against HEAD, and restores it.
base_head=$(git rev-parse HEAD)
for f in "${toolchain[@]}"; do
    printf 'changed\n' >>"$repo/$f"
    run_check "" "$base_head"
    git checkout -q -- "$f"
    if [ "$rc" -eq 0 ] && contains_line "$out" "check-changed: Go packages: ./..."; then
        pass "a change to $f selects every package (./...)"
    else
        fail "a change to $f does not select every package (./...)" "$out"
    fi
done

printf 'changed\n' >>"$repo/flake.nix"
run_check "" --weight "$base_head"
git checkout -q -- flake.nix
if [ "$out" = full ] && [ "$rc" -eq 0 ]; then
    pass "--weight prints only full for a change to flake.nix, a toolchain file"
else
    fail "--weight does not print only full for a change to flake.nix" "$out"
fi

printf 'changed\n' >>"$repo/internal/engine/engine.go"
run_check "" "$base_head"
git checkout -q -- internal/engine/engine.go
holder_line="check-changed: Go packages: ./cmd/orrery ./internal/engine ./internal/integration ./internal/server ./internal/tmuxconf"
if [ "$rc" -eq 0 ] && contains_line "$out" "$holder_line"; then
    pass "a package whose test imports holdertest (./internal/server), ./internal/integration and ./internal/tmuxconf are selected with ./cmd/orrery when a package cmd/orrery imports (./internal/engine) changed"
else
    fail "a holdertest-importing package, ./internal/integration or ./internal/tmuxconf is not selected with ./cmd/orrery" "$out"
fi

printf 'changed\n' >>"$repo/internal/other/other.go"
run_check "" "$base_head"
git checkout -q -- internal/other/other.go
if [ "$rc" -eq 0 ] && contains_line "$out" "check-changed: Go packages: ./internal/other"; then
    pass "a change cmd/orrery does not reach (./internal/other) selects none of ./cmd/orrery, ./internal/server, ./internal/integration or ./internal/tmuxconf"
else
    fail "a change cmd/orrery does not reach selects one of the holdertest or binary packages" "$out"
fi

if [ "$failures" -ne 0 ]; then
    echo "check-changed-test: $failures failed" >&2
    exit 1
fi
echo "check-changed-test: all passed"
