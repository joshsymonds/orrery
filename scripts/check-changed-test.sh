#!/usr/bin/env bash
#
# Tests scripts/check-changed.sh without running a check: a scratch git repository holds a small Go module (base; mid,
# which imports base; top, which imports mid; and other, which is unrelated), a commit that changes proto/, a later
# commit that changes internal/base, copies of check-changed.sh, lint.sh, test-deadline.sh and test-budget.sh, and a stub
# of this test. The copy runs with fake just, golangci-lint and go first on PATH, and the copy of lint.sh runs the fake
# golangci-lint, so the lint call shows as a line of the run. The fake go passes every command but `go test` through to
# the real go, and prints the `go test` call instead of running it; for each package a `go test` names it writes 2 CPU
# seconds to the budget record, so the budget lines the copy of test-budget.sh reports show what check-changed reports
# for a run. Covers the base each source
# selects (argument, the merge base with origin/main) and the first line that names it, the lint call on ./... and on
# the selected packages, and a change to check-changed.sh selecting this test. Also covers a change to each toolchain
# file selecting every package, and the holdertest rule: a scratch cmd/orrery imports engine, and server's test imports a
# holdertest stub, so a change to engine selects server, with cmd/orrery, internal/integration and internal/tmuxconf. A
# Go file under internal/base/testdata, which base embeds and go list never names, selects base and its importers, and
# preflight lints base alone. A selected cmd/orreryd (a scratch one imports daemon) selects internal/integration.
# A list of changed files longer than a pipe holds still runs every check it selects.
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
if [[ -n "$fail_fast_checks" ]]; then exit 1; fi
EOF
cat >"$fakes/go" <<'EOF'
#!/usr/bin/env bash
if [ "$1" = test ]; then
    # Only the race workload uses the run scratch and socket directories.
    if [[ " $* " == *" -race "* && ( "$TMPDIR" != /var/tmp || "$TMUX_TMPDIR" != "$TMPDIR"/orrery-tmux.* ) ]]; then
        echo "unexpected test scratch directory or socket location" >&2
        exit 1
    fi
    if [[ " $* " == *" -race "* && ( " $GOFLAGS $* " != *" -p="* || " $GOFLAGS $* " != *" -parallel="* ) ]]; then
        echo "race batch missing concurrency settings" >&2
        exit 1
    fi
    if [[ -n "$trace_tests" ]]; then echo "go test $*"; fi
    if [[ -n "$fail_scan" && "$*" == *TestHostSeam* ]]; then exit 1; fi
    if [[ -n "${ORRERY_TEST_CPU_FILE:-}" ]]; then
        # Each package argument stands for one test binary, which the budget record charges 2 CPU seconds.
        for arg in "$@"; do
            if [[ $arg == ./* ]]; then printf '%s 2.000\n' "${arg#./}" >>"$ORRERY_TEST_CPU_FILE"; fi
        done
    fi
    printf 'ok  \texample.com/scratch/gotest\t0.02s\n'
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
# base embeds a command under its testdata, as a fixture's helper program is embedded. go ignores testdata, so go list ./... never names internal/base/testdata/tool.
mkdir -p internal/base/testdata/tool
cat >internal/base/tool.go <<'EOF'
package base

import _ "embed"

// Tool is the source of the command base's fixture runs.
//
//go:embed testdata/tool/main.go
var Tool string
EOF
cat >internal/base/testdata/tool/main.go <<'EOF'
// Command tool is the fixture internal/base embeds.
package main

func main() {}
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
# The binary rule: cmd/orreryd imports daemon, and nothing imports either binary, so only the rule can select
# internal/integration.
mkdir -p internal/daemon cmd/orreryd
printf 'package daemon\n\n// Serve is what cmd/orreryd starts.\nfunc Serve() {}\n' >internal/daemon/daemon.go
printf 'package main\n\nimport "example.com/scratch/internal/daemon"\n\nfunc main() { daemon.Serve() }\n' >cmd/orreryd/main.go
cp "$checked" scripts/check-changed.sh
cp "$lint" scripts/lint.sh
cat >scripts/check-changed-test.sh <<'EOF'
#!/usr/bin/env bash
# A stand-in for the self-test in this tree: the copied check-changed.sh runs it, and it prints that it ran.
echo "check-changed-test: stub ran"
EOF
cp "$(dirname "$checked")/test-budget.sh" scripts/test-budget.sh
cp "$(dirname "$checked")/test-deadline.sh" scripts/test-deadline.sh
# The baseline the budget check reads. The base-change run costs 2 CPU seconds for each of internal/base, internal/mid and
# internal/top: internal/base and internal/mid are within their allowances, and internal/top has no baseline.
mkdir testdata
printf '{"internal/base": 1, "internal/mid": 2.5}\n' >testdata/test-budget.json
printf '#!/usr/bin/env bash\n' | tee scripts/hosted-ci.sh >scripts/hosted-ci-test.sh
mkdir -p internal/store/pgtest
cp "$(dirname "$checked")/../internal/store/pgtest/scratch.sh" internal/store/pgtest/scratch.sh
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

c0s=$(git rev-parse --short "$c0")
c1s=$(git rev-parse --short "$c1")

# run_check [ARGUMENTS]: runs the copied script in the scratch repository, with the fakes first on PATH. Sets out to its
# output, both streams, and rc to its exit status.
run_check() {
    rc=0
    out=$(cd "$repo" && env PATH="$fakes:$PATH" bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
}

run_check --preflight invalid-revision
rc_invalid=$rc
trace_tests=yes fail_scan=yes run_check "$c1"
out_scan=$out rc_scan=$rc
trace_tests=yes run_check --preflight "$c1"
out_fast=$out rc_fast=$rc
trace_tests=yes fail_fast_checks=yes fail_scan=yes run_check --preflight "$c1"
out_errors=$out rc_errors=$rc

run_check "$c1"
out_arg=$out rc_arg=$rc
run_check
out_merge=$out rc_merge=$rc
run_check ""
out_empty=$out rc_empty=$rc
run_check "$c0"
out_whole=$out rc_whole=$rc
printf '\n# edited for the self-test case\n' >>"$repo/scripts/check-changed.sh"
run_check "$c1"
out_self=$out rc_self=$rc
git checkout -q -- scripts/check-changed.sh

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

if [ "$rc_invalid" -eq 0 ]; then
    fail "preflight treated an invalid base as no changes"
fi
if [ "$rc_scan" -ne 0 ] && contains "$out_scan" "TestHostSeam" && ! contains "$out_scan" "ok  "; then
    pass "a failing architectural scan stops the run before broad tests"
else
    fail "the package suite ran before a failing scan" "$out_scan"
fi
if [ "$rc_fast" -eq 0 ] && contains_line "$out_fast" "golangci-lint run ./internal/base" \
    && contains "$out_fast" "golangci-lint fmt --diff" && contains "$out_fast" "TestHostSeam" \
    && contains "$out_fast" "just doc-cites" && ! contains "$out_fast" "./internal/mid" \
    && ! contains "$out_fast" "-race" && ! contains "$out_fast" "test-budget"; then
    pass "preflight checks direct edits and triggered scans without the importer suite"
else
    fail "preflight scope" "$out_fast"
fi
if [[ $out_fast == *TestHostSeam*"just doc-cites"*"golangci-lint run"* ]]; then
    pass "preflight reports scans and doc checks before package lint"
else
    fail "preflight puts fast checks behind lint" "$out_fast"
fi
if [ "$rc_errors" -ne 0 ] && contains "$out_errors" "golangci-lint fmt" \
    && contains "$out_errors" "golangci-lint run" && contains "$out_errors" "TestHostSeam" \
    && contains "$out_errors" "just doc-cites"; then
    pass "preflight reports independent failures together"
else
    fail "preflight missed diagnostics or reported success" "$out_errors"
fi

if contains_line "$out_arg" "check-changed: Go packages: ./internal/base ./internal/mid ./internal/top" \
    && [ "$rc_arg" -eq 0 ] && ! contains "$out_arg" "./..."; then
    pass "a BASE argument at the later commit's parent selects its package and importers, not ./..."
else
    fail "a BASE argument at the parent does not select its package and importers" "$out_arg"
fi

# The budget report of that run: one cost line per package it tested, the packages with no baseline, the count, and the
# go test runs it made, with the inputs the run tested. The base change also selects the TestHostSeam scan of
# internal/hostexec, so the run is two go test calls: the scan, then the selected packages.
budget_runs="test-budget: 2 test runs, 4 package binaries, on inputs $(cd "$repo" && scripts/test-budget.sh inputs)"
budget_expected=(
    "test-budget: cost internal/base 2.0"
    "test-budget: cost internal/hostexec 2.0"
    "test-budget: cost internal/mid 2.0"
    "test-budget: cost internal/top 2.0"
    "test-budget: internal/hostexec 2 cpu-s, no baseline"
    "test-budget: internal/top 2 cpu-s, no baseline"
    "test-budget: 4 packages checked, none over twice its baseline"
    "$budget_runs"
)
budget_missing=""
for line in "${budget_expected[@]}"; do
    contains_line "$out_arg" "$line" || budget_missing+="$line"$'\n'
done
if [ -z "$budget_missing" ] && [ "$rc_arg" -eq 0 ]; then
    pass "the budget report of a run names each package's CPU seconds, the packages with no baseline and the inputs it tested"
else
    fail "the budget report of a run is not what the run tested" "$out_arg
missing:
$budget_missing"
fi

if contains_line "$out_merge" "check-changed: Go packages: ./..." && [ "$rc_merge" -eq 0 ]; then
    pass "no argument diffs from the merge base with origin/main and selects ./..."
else
    fail "no argument does not select ./... from the merge base" "$out_merge"
fi

if contains_line "$out_merge" "golangci-lint run"; then
    pass "the whole-tree case runs the lint call, with no package argument, through scripts/lint.sh"
else
    fail "the whole-tree case does not run the lint call through scripts/lint.sh" "$out_merge"
fi

if contains_line "$out_arg" "golangci-lint run ./internal/base ./internal/mid ./internal/top"; then
    pass "the per-package case lints the selected packages through scripts/lint.sh"
else
    fail "the per-package case does not lint the selected packages through scripts/lint.sh" "$out_arg"
fi

if contains_line "$out_empty" "check-changed: Go packages: ./..." && [ "$rc_empty" -eq 0 ]; then
    pass "an empty argument counts as no argument"
else
    fail "an empty argument does not fall through to the merge base" "$out_empty"
fi

if contains_line "$out_whole" "check-changed: Go packages: ./..." && [ "$rc_whole" -eq 0 ]; then
    pass "a BASE argument before the proto change selects ./..."
else
    fail "a BASE argument before the proto change does not select ./..." "$out_whole"
fi

first_arg=${out_arg%%$'\n'*}
first_merge=${out_merge%%$'\n'*}
if [ "$first_arg" = "check-changed: base $c1s from argument" ] \
    && [ "$first_merge" = "check-changed: base $c0s from merge base" ]; then
    pass "the first line names the base and its source: argument or merge base"
else
    fail "the first line does not name the base and its source" "$first_arg / $first_merge"
fi

if contains "$out_self" "check-changed-test: stub ran" && [ "$rc_self" -eq 0 ] \
    && ! contains "$out_arg" "stub ran"; then
    pass "a change to scripts/check-changed.sh selects check-changed-test, and a Go-only change does not"
else
    fail "a change to scripts/check-changed.sh does not select check-changed-test" "$out_self"
fi

# Each case below changes one file in the working tree, against HEAD, and restores it.
base_head=$(git rev-parse HEAD)
printf 'package base\n' >internal/base/extra_test.go
trace_tests=yes run_check "$base_head"
rm internal/base/extra_test.go
if [[ $rc == 0 ]] && contains_line "$out" "check-changed: Go packages: ./internal/base" && contains "$out" "TestHostSeam"; then
    pass "test-only edit selects its package and source scans"
else
    fail "test-only edit selected production importers or lost a scan" "$out"
fi

mkdir -p internal/node
echo 'package node' >internal/node/extra_test.go
trace_tests=yes run_check "$base_head"
rm internal/node/extra_test.go
if [[ $rc == 0 ]] && contains "$out" 'TestPaneWorkSourceHoldsNoAgentCalls' && contains_line "$out" "check-changed: Go packages: ./internal/node"; then
    pass "node test edits run the server source scan"
else
    fail "node test edits skipped the server source scan" "$out"
fi

# An interface correction affects its generated consumers. Keep all contract checks.
mkdir -p proto/orrery/fixture internal/gen/fixture internal/store/queries
echo 'syntax = "proto3";' >proto/orrery/fixture/api.proto
echo 'package fixture' >internal/gen/fixture/api.pb.go
echo 'package store' >internal/store/store.go
echo 'SELECT 1;' >internal/store/queries/example.sql
echo 'SELECT 2;' >internal/store/queries.sql
printf 'package base\nimport _ "example.com/scratch/internal/gen/fixture"\n' >internal/base/api.go
run_check "$base_head"
rm proto/orrery/fixture/api.proto internal/gen/fixture/api.pb.go internal/store/{store.go,queries.sql,queries/example.sql} internal/base/api.go
if [[ $rc == 0 ]] && contains_line "$out" "check-changed: Go packages: ./internal/base ./internal/gen/fixture ./internal/mid ./internal/store ./internal/top" \
    && contains "$out" 'just proto-lint proto-breaking gen-diff' && contains "$out" 'just sqlc-diff' && contains "$out" 'just postgres-test'; then
    pass "schema changes follow generated importers while retaining protocol and SQL checks"
else
    fail "schema change selection" "$out"
fi

for launcher in scripts/test-deadline.sh internal/store/pgtest/scratch.sh; do
    printf '# edit\n' >>"$repo/$launcher"
    run_check "$base_head"
    git checkout -q -- "$launcher"
    if [ "$rc" -eq 0 ] && contains "$out" "check-changed-test: stub ran" && contains "$out" "just test-deadline-test"; then
        pass "$launcher selects both script readers"
    else
        fail "missing launcher reader for $launcher" "$out"
    fi
done

for f in scripts/hosted-ci.sh scripts/hosted-ci-test.sh; do
    printf '# edit\n' >>"$repo/$f"
    run_check "$base_head"
    printf '#!/usr/bin/env bash\n' >"$repo/$f"
    if [ "$rc" -eq 0 ] && contains "$out" "just hosted-ci-test"; then
        pass "a change to $f selects hosted-ci-test"
    else
        fail "a change to $f does not select hosted-ci-test" "$out"
    fi
done

for f in "${toolchain[@]}"; do
    printf 'changed\n' >>"$repo/$f"
    run_check "$base_head"
    git checkout -q -- "$f"
    if [ "$rc" -eq 0 ] && contains_line "$out" "check-changed: Go packages: ./..."; then
        pass "a change to $f selects every package (./...)"
    else
        fail "a change to $f does not select every package (./...)" "$out"
    fi
done

printf 'changed\n' >>"$repo/internal/engine/engine.go"
run_check "$base_head"
git checkout -q -- internal/engine/engine.go
holder_line="check-changed: Go packages: ./cmd/orrery ./internal/engine ./internal/integration ./internal/server ./internal/tmuxconf"
if [ "$rc" -eq 0 ] && contains_line "$out" "$holder_line"; then
    pass "a package whose test imports holdertest (./internal/server), ./internal/integration and ./internal/tmuxconf are selected with ./cmd/orrery when a package cmd/orrery imports (./internal/engine) changed"
else
    fail "a holdertest-importing package, ./internal/integration or ./internal/tmuxconf is not selected with ./cmd/orrery" "$out"
fi

printf 'changed\n' >>"$repo/internal/other/other.go"
trace_tests=yes run_check "$base_head"
git checkout -q -- internal/other/other.go
if [ "$rc" -eq 0 ] && contains_line "$out" "check-changed: Go packages: ./internal/other"; then
    pass "a change cmd/orrery does not reach (./internal/other) selects none of ./cmd/orrery, ./internal/server, ./internal/integration or ./internal/tmuxconf"
else
    fail "a change cmd/orrery does not reach selects one of the holdertest or binary packages" "$out"
fi

# A program that this project's rollouts run is tested by journeys that no import leads to. They take minutes, so
# preflight leaves them out.
for case in "scripts/delivery/probes/orrery-probe ^TestProbe" ".orrery/helpers/source/orrery-source ^TestDeliverySource" \
    ".orrery/helpers/source/orrery-release ^TestRelease" "scripts/delivery/probes/orrery-probe ^TestRollout" \
    ".orrery/helpers/fleet/orrery-rollout ^TestRollout" ".orrery/helpers/fleet/fleet.json ^TestDeliveryFleet" "scripts/delivery/fleet/testdata/sim.sh ^TestDeliveryFleet"; do
    read -r f pattern <<<"$case"
    mkdir -p "$repo/$(dirname "$f")"
    printf '#!/usr/bin/env python3\n' >"$repo/$f"
    trace_tests=yes run_check "$base_head"
    out_full=$out rc_full=$rc
    trace_tests=yes run_check --preflight "$base_head"
    rm "$repo/$f"
    # The rows a path matches share one launch, whose -run joins their patterns with |; the pattern is one of the alternatives.
    launches=$(grep -c "^go test .* ./internal/integration\$" <<<"$out_full" || true)
    if [ "$rc_full" -eq 0 ] && [ "$launches" -eq 1 ] && grep -qE "^go test .* -race .*-run ([^ ]*\\|)?${pattern/^/\\^}(\\|[^ ]+)? \./internal/integration\$" <<<"$out_full"; then
        pass "a change to $f runs its journeys"
    else
        fail "a change to $f does not run its journeys" "$out_full"
    fi
    if [ "$rc" -eq 0 ] && ! contains "$out" "./internal/integration"; then
        pass "preflight leaves the journeys of $f out"
    else
        fail "preflight runs the journeys of $f" "$out"
    fi
done

# A Go file under a package's testdata belongs to no package go list names. Like any other fixture, it selects the
# package the testdata sits under and that package's importers, and preflight lints that package alone.
printf '\n// changed\n' >>"$repo/internal/base/testdata/tool/main.go"
trace_tests=yes run_check "$base_head"
out_tool=$out rc_tool=$rc
trace_tests=yes run_check --preflight "$base_head"
out_tool_pre=$out rc_tool_pre=$rc
git checkout -q -- internal/base/testdata/tool/main.go
if [ "$rc_tool" -eq 0 ] \
    && contains_line "$out_tool" "check-changed: Go packages: ./internal/base ./internal/mid ./internal/top" \
    && contains_line "$out_tool" "golangci-lint run ./internal/base ./internal/mid ./internal/top" \
    && grep -qE '^go test .* \./internal/base \./internal/mid \./internal/top$' <<<"$out_tool" \
    && ! contains "$out_tool" "testdata"; then
    pass "a change to a Go file under internal/base/testdata selects ./internal/base and its importers"
else
    fail "a change to a Go file under internal/base/testdata does not select ./internal/base and its importers" "$out_tool"
fi
if [ "$rc_tool_pre" -eq 0 ] && contains_line "$out_tool_pre" "golangci-lint run ./internal/base" \
    && ! grep -qE '^golangci-lint run .*testdata' <<<"$out_tool_pre" && ! contains "$out_tool_pre" "./internal/mid"; then
    pass "preflight lints ./internal/base, not its testdata or importers, for a change to a Go file under its testdata"
else
    fail "preflight does not lint ./internal/base alone for a change to a Go file under its testdata" "$out_tool_pre"
fi

# internal/integration builds and runs cmd/orreryd, so a change to a package the binary is built from selects it.
printf 'changed\n' >>"$repo/internal/daemon/daemon.go"
run_check "$base_head"
git checkout -q -- internal/daemon/daemon.go
daemon_line="check-changed: Go packages: ./cmd/orreryd ./internal/daemon ./internal/integration"
if [ "$rc" -eq 0 ] && contains_line "$out" "$daemon_line"; then
    pass "./internal/integration, not ./internal/tmuxconf, is selected with ./cmd/orreryd when a package cmd/orreryd imports (./internal/daemon) changed"
else
    fail "a change cmd/orreryd is built from does not select exactly ./internal/integration with it" "$out"
fi

# A changed list far longer than a pipe holds, whose docs/ and Go files come first, still runs every check they select.
# Long directory names make the list long with few files.
segment=$(printf 'd%.0s' {1..200})
bulk="web/$segment/$segment/$segment/$segment"
mkdir -p "$repo/docs" "$repo/$bulk"
printf 'changed\n' >"$repo/docs/first.md"
printf 'package base\n' >"$repo/internal/base/added.go"
for i in {1..400}; do : >"$repo/$bulk/$i.ts"; done
trace_tests=yes run_check "$base_head"
out_bulk=$out rc_bulk=$rc
trace_tests=yes run_check --preflight "$base_head"
out_bulk_pre=$out rc_bulk_pre=$rc
rm -rf -- "$repo/docs" "$repo/web" "$repo/internal/base/added.go"
if [ "$rc_bulk" -eq 0 ] && contains "$out_bulk" "TestHostSeam" && contains_line "$out_bulk" "just doc-cites" \
    && contains_line "$out_bulk" "just web-check web-page"; then
    pass "a long list of changed files runs the scan, doc-cites and the web checks"
else
    fail "a long list of changed files skips a check it selects" "$out_bulk"
fi
if [ "$rc_bulk_pre" -eq 0 ] && contains "$out_bulk_pre" "TestHostSeam" \
    && contains_line "$out_bulk_pre" "just doc-cites"; then
    pass "preflight runs the scan and doc-cites for a long list of changed files"
else
    fail "preflight skips a check for a long list of changed files" "$out_bulk_pre"
fi

if [ "$failures" -ne 0 ]; then
    echo "check-changed-test: $failures failed" >&2
    exit 1
fi
echo "check-changed-test: all passed"
