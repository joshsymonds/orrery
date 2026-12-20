#!/usr/bin/env bash
#
# Tests scripts/check-changed.sh without running a check: a scratch git repository holds a small Go module (base; mid,
# which imports base; top, which imports mid; and other, which is unrelated), a commit that changes proto/, a later
# commit that changes internal/base, copies of check-changed.sh, lint.sh and test-deadline.sh, a stub of this
# test and a fake test-budget.sh. The copy runs with fake just, golangci-lint and go first on PATH, and the copy of
# lint.sh runs the fake golangci-lint, so the lint call shows as a line of the run. The fake go passes every command
# but `go test` through to the real go, and prints the `go test` call instead of running it. With -json it prints the
# stream go test writes for a passing test, which the copy's go-test-report.sh turns into the console. Covers the base
# each source selects (argument, ORRERY_GATE_BASE, the merge base with origin/main) and the first line that names it, a
# non-ancestor ORRERY_GATE_BASE failing, the lint call on ./... and on the selected packages, and a change to
# check-changed.sh selecting this test. Also covers a change to each toolchain file selecting every package, and the
# holdertest rule: a scratch cmd/orrery imports engine, and server's test imports a holdertest stub, so a change to engine
# selects server, with cmd/orrery, internal/integration and internal/tmuxconf. A Go file under internal/base/testdata,
# which base embeds and go list never names, selects base and its importers, and preflight lints base alone. And
# ORRERY_GATE_REPORT: a report written
# with the variable set, and none without it. It also runs go test over a fixture module, with cover's coverage flags,
# plainly and through go-test-report.sh, and checks that the two texts match apart from the durations.
#
# The journeys audience: a selected cmd/orrery or cmd/orreryd (a scratch cmd/orreryd imports daemon) selects
# internal/journeys/suite, whose smoke cases build and run both binaries; a change to scripts/test-journeys, the suite's
# entry point, runs the suite; an unrelated change does not; and a caller's ORRERY_JOURNEY_PROOF never reaches the gate's
# go test, which keeps the gate to the smoke set. A change to the private ordinary controller's files, cmd/orreryd's
# proofrelease files included, runs scripts/test-journeys prove private-delivery-units and never the private-delivery
# pack with its Journeys; another cmd/orreryd file runs neither. A change to justfile or .github/workflows/ci.yml runs this test, which
# covers them: the copied justfile's happy, sad and journeys recipes, run by the real just through a stand-in dev shell,
# call scripts/test-journeys happy, sad, all and case NAME; and the check job of this tree's workflow runs
# scripts/test-journeys remaining once, after the step that runs just check and in its checkout, refusing a checkout the
# check changed. Its check step runs just check with ORRERY_GATE_REPORT="$ORRERY_JOURNEY_SMOKE_REPORT", a path the job
# declares, so the journey step reads the smoke cases the check ran.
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
    # Only the race workload uses the gate scratch and socket directories.
    if [[ " $* " == *" -race "* && ( "$TMPDIR" != /var/tmp || "$TMUX_TMPDIR" != "$TMPDIR"/orrery-tmux.* ) ]]; then
        echo "unexpected test scratch directory or socket location" >&2
        exit 1
    fi
    if [[ " $* " == *" -race "* && ( " $GOFLAGS $* " != *" -p="* || " $GOFLAGS $* " != *" -parallel="* ) ]]; then
        echo "race batch missing concurrency settings" >&2
        exit 1
    fi
    if [[ -n "$trace_tests" ]]; then echo "go test $*"; fi
    if [[ -n "${ORRERY_JOURNEY_PROOF+set}" ]]; then echo "go test saw ORRERY_JOURNEY_PROOF=$ORRERY_JOURNEY_PROOF"; fi
    if [[ -n "$fail_scan" && "$*" == *TestHostSeam* ]]; then exit 1; fi
    json=no
    for arg in "$@"; do
        if [ "$arg" = -json ]; then json=yes; fi
    done
    pkg=example.com/scratch/gotest
    if [ "$json" = no ]; then
        printf 'ok  \t%s\t0.02s\n' "$pkg"
        exit 0
    fi
    # The stream go test -json writes for a package with one passing test: the test's log is not printed, as go test
    # does not print a passing test's output, and the package's own ok line is.
    jq -cn --arg pkg "$pkg" '
        {Action: "start", Package: $pkg},
        {Action: "run", Package: $pkg, Test: "TestFake"},
        {Action: "output", Package: $pkg, Test: "TestFake", Output: "    fake_test.go:1: quiet\n"},
        {Action: "pass", Package: $pkg, Test: "TestFake", Elapsed: 0.01},
        {Action: "output", Package: $pkg, Output: ("ok  \t" + $pkg + "\t0.02s\n")},
        {Action: "pass", Package: $pkg, Elapsed: 0.02}'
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
# base embeds a command under its testdata, as internal/journeys/project embeds testdata/proofreport/main.go. go ignores
# testdata, so go list ./... never names internal/base/testdata/tool.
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
# The journeys rule: cmd/orreryd imports daemon, and nothing imports either binary, so only the rule can select the
# suite. scripts/test-journeys and the workflow are placeholders the cases below change.
mkdir -p internal/daemon cmd/orreryd .github/workflows
printf 'package daemon\n\n// Serve is what cmd/orreryd starts.\nfunc Serve() {}\n' >internal/daemon/daemon.go
printf 'package main\n\nimport "example.com/scratch/internal/daemon"\n\nfunc main() { daemon.Serve() }\n' >cmd/orreryd/main.go
printf '#!/usr/bin/env bash\n# A stand-in for the journeys entry point: it prints its call.\necho "test-journeys $*"\n' \
    >scripts/test-journeys
chmod +x scripts/test-journeys
printf 'name: placeholder\n' >.github/workflows/ci.yml
cp "$checked" scripts/check-changed.sh
cp "$(dirname "$checked")/go-test-report.sh" scripts/go-test-report.sh
cp "$lint" scripts/lint.sh
echo 'echo "test-journeys-test: stub ran"' >scripts/test-journeys-test.sh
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
cp "$(dirname "$checked")/test-deadline.sh" scripts/test-deadline.sh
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
        out=$(cd "$repo" && env -u ORRERY_GATE_REPORT ORRERY_GATE_BASE="$gate" PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    else
        out=$(cd "$repo" && env -u ORRERY_GATE_BASE -u ORRERY_GATE_REPORT PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    fi
}

mkdir .orrery
touch .orrery/project.toml
trace_tests=yes run_check HEAD --preflight
out_project=$out rc_project=$rc
rm .orrery/project.toml
mkdir .orrery/reviewers
touch .orrery/reviewers/test_parsimony.md
trace_tests=yes run_check HEAD --preflight
out_parsimony=$out rc_parsimony=$rc
rm .orrery/reviewers/test_parsimony.md
rmdir .orrery/reviewers .orrery

run_check "$c1" --preflight invalid-revision
rc_invalid=$rc
trace_tests=yes fail_scan=yes run_check "$c1"
out_scan=$out rc_scan=$rc
trace_tests=yes run_check "$c1" --preflight
out_fast=$out rc_fast=$rc
trace_tests=yes fail_fast_checks=yes fail_scan=yes run_check "$c1" --preflight
out_errors=$out rc_errors=$rc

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

# With ORRERY_GATE_REPORT set, the run writes its -json streams to the report, in a directory the run makes, and prints
# the console it prints without it. Then a run without the variable writes no report.
report="test-artifacts/nested/report.json"
rc_report=0
out_report=$(cd "$repo" && env ORRERY_GATE_BASE="$c1" ORRERY_GATE_REPORT="$report" PATH="$fakes:$PATH" \
    bash scripts/check-changed.sh 2>&1) || rc_report=$?
report_written=no
jq_report='all(.[]; has("Action")) and any(.[]; .Action == "pass" and .Test == "TestFake")'
if [ -s "$repo/$report" ] && jq -e -s "$jq_report" "$repo/$report" >/dev/null; then
    report_written=yes
fi
run_check "$c1"
out_plain=$out rc_plain=$rc
report_after_plain=no
if [ -e "$repo/$report" ]; then
    report_after_plain=yes
fi

# The go-test-report case: a fixture module with a package of passing tests, a package with no test files and a package
# with a failing test, run with cover's coverage flags. Plain go test and go test -json through go-test-report.sh print
# the same text apart from the durations, and the report holds the stream.
gofix="$root/gofix"
gofix_report="$root/gofix-report/report.json"
mkdir -p "$gofix/internal/passing" "$gofix/internal/empty" "$gofix/internal/failing" "$(dirname "$gofix_report")"
printf 'module example.com/gofix\n\ngo 1.21\n' >"$gofix/go.mod"
cat >"$gofix/internal/passing/passing.go" <<'EOF'
package passing

// Value is the constant the passing package's test checks.
func Value() int { return 1 }
EOF
cat >"$gofix/internal/passing/passing_test.go" <<'EOF'
package passing

import "testing"

func TestPassing(t *testing.T) {
	if Value() != 1 {
		t.Fatal("Value() != 1")
	}
}
EOF
cat >"$gofix/internal/empty/empty.go" <<'EOF'
package empty

// Empty has no test file beside it.
func Empty() int { return 0 }
EOF
cat >"$gofix/internal/failing/failing.go" <<'EOF'
package failing

// Value is the constant the failing package's test checks.
func Value() int { return 1 }
EOF
cat >"$gofix/internal/failing/failing_test.go" <<'EOF'
package failing

import "testing"

func TestFailing(t *testing.T) {
	if Value() != 2 {
		t.Errorf("Value() = %d, want 2", Value())
	}
}
EOF
report_filter="$(dirname "$checked")/go-test-report.sh"
plain_rc=0
plain_text=$(cd "$gofix" && go test -count=1 -cover -covermode=atomic -coverpkg=./... ./... 2>&1) || plain_rc=$?
json_rc=0
json_text=$(cd "$gofix" && go test -json -count=1 -cover -covermode=atomic -coverpkg=./... ./... 2>&1 \
    | "$report_filter" "$gofix_report") || json_rc=$?
plain_norm=$(sed -E 's/[0-9]+\.[0-9]+s/Ns/g' <<<"$plain_text")
json_norm=$(sed -E 's/[0-9]+\.[0-9]+s/Ns/g' <<<"$json_text")
gofix_stream=no
if [ -s "$gofix_report" ] && jq -e -s 'any(.[]; .Action == "pass" and .Test == "TestPassing") and any(.[]; .Action == "fail" and .Test == "TestFailing")' "$gofix_report" >/dev/null; then
    gofix_stream=yes
fi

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

if [ "$rc_project" -eq 0 ] && contains "$out_project" "TestOrreryReleaseStepsProjectFileAccepted"; then
    pass "project changes select the reviewed release-step check"
else
    fail "project change misses the release-step check" "$out_project"
fi
if contains "$out_project" "TestParsimonyProjectInputs" && contains "$out_parsimony" "TestParsimonyProjectInputs"; then
    pass "both project inputs select the Journeys reviewer fixture"
else
    fail "the Journeys reviewer fixture missed an input" "$out_project $out_parsimony"
fi
if [ "$rc_parsimony" -eq 0 ] && contains "$out_project" "TestIntegratedReviewKeepsOrreryTestParsimony" && contains "$out_parsimony" "TestIntegratedReviewKeepsOrreryTestParsimony"; then
    pass "the project and reviewer file select the private review policy check"
else
    fail "the private review policy check missed an input" "$out_project $out_parsimony"
fi
if [ "$rc_invalid" -eq 0 ]; then
    fail "preflight treated an invalid base as no changes"
fi
if [ "$rc_scan" -ne 0 ] && contains "$out_scan" "TestHostSeam" && ! contains "$out_scan" "ok  "; then
    pass "a failing architectural scan stops the gate before broad tests"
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

# Each case below changes one file in the working tree, against HEAD, and restores it.
base_head=$(git rev-parse HEAD)
for launcher in scripts/test-deadline.sh internal/store/pgtest/scratch.sh; do
    printf '# edit\n' >>"$repo/$launcher"
    run_check "" "$base_head"
    git checkout -q -- "$launcher"
    if [ "$rc" -eq 0 ] && contains "$out" "check-changed-test: stub ran" && contains "$out" "just test-deadline-test"; then
        pass "$launcher selects both script readers"
    else
        fail "missing launcher reader for $launcher" "$out"
    fi
done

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

printf 'changed\n' >>"$repo/internal/engine/engine.go"
run_check "" "$base_head"
git checkout -q -- internal/engine/engine.go
holder_line="check-changed: Go packages: ./cmd/orrery ./internal/engine ./internal/integration ./internal/journeys/suite ./internal/server ./internal/tmuxconf"
if [ "$rc" -eq 0 ] && contains_line "$out" "$holder_line"; then
    pass "a package whose test imports holdertest (./internal/server), ./internal/integration, ./internal/journeys/suite and ./internal/tmuxconf are selected with ./cmd/orrery when a package cmd/orrery imports (./internal/engine) changed"
else
    fail "a holdertest-importing package, ./internal/integration, ./internal/journeys/suite or ./internal/tmuxconf is not selected with ./cmd/orrery" "$out"
fi

printf 'changed\n' >>"$repo/internal/other/other.go"
trace_tests=yes run_check "" "$base_head"
git checkout -q -- internal/other/other.go
if [ "$rc" -eq 0 ] && contains_line "$out" "check-changed: Go packages: ./internal/other" \
    && ! contains "$out" "internal/journeys"; then
    pass "a change cmd/orrery does not reach (./internal/other) selects none of ./cmd/orrery, ./internal/server, ./internal/integration, ./internal/journeys/suite or ./internal/tmuxconf"
else
    fail "a change cmd/orrery does not reach selects one of the holdertest, binary or journeys packages" "$out"
fi

# A Go file under a package's testdata belongs to no package go list names. Like any other fixture, it selects the
# package the testdata sits under and that package's importers, and preflight lints that package alone.
printf '\n// changed\n' >>"$repo/internal/base/testdata/tool/main.go"
trace_tests=yes run_check "" "$base_head"
out_tool=$out rc_tool=$rc
trace_tests=yes run_check "" --preflight "$base_head"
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

# The journeys suite builds cmd/orrery and cmd/orreryd and runs them, so a change to a package either binary is built
# from selects it. A caller's ORRERY_JOURNEY_PROOF would widen the suite past its smoke set, so the gate's go test must not see it.
printf 'changed\n' >>"$repo/internal/daemon/daemon.go"
ORRERY_JOURNEY_PROOF=all trace_tests=yes run_check "" "$base_head"
git checkout -q -- internal/daemon/daemon.go
daemon_line="check-changed: Go packages: ./cmd/orreryd ./internal/daemon ./internal/integration ./internal/journeys/suite"
if [ "$rc" -eq 0 ] && contains_line "$out" "$daemon_line"; then
    pass "./internal/journeys/suite and ./internal/integration, not ./internal/tmuxconf, are selected with ./cmd/orreryd when a package cmd/orreryd imports (./internal/daemon) changed"
else
    fail "a change cmd/orreryd is built from does not select exactly ./internal/integration and ./internal/journeys/suite with it" "$out"
fi
if [ "$rc" -eq 0 ] && grep -qE '^go test .*\./internal/journeys/suite( |$)' <<<"$out" \
    && ! contains "$out" "go test saw ORRERY_JOURNEY_PROOF"; then
    pass "the gate tests ./internal/journeys/suite without the caller's ORRERY_JOURNEY_PROOF, so only its smoke set runs"
else
    fail "the gate's go test of ./internal/journeys/suite is missing or sees the caller's ORRERY_JOURNEY_PROOF" "$out"
fi

# scripts/test-journeys is the suite's entry point, which no import or package directory leads to.
printf '# changed\n' >>"$repo/scripts/test-journeys"
trace_tests=yes run_check "" "$base_head"
git checkout -q -- scripts/test-journeys
if contains_line "$out" "test-journeys-test: stub ran"; then
    pass "a change to scripts/test-journeys tests the selector and report checks"
else
    fail "the scripts/test-journeys wrapper was not tested" "$out"
fi
if [ "$rc" -eq 0 ] && grep -qE '^go test .*\./internal/journeys/suite( |$)' <<<"$out" \
    && ! contains "$out" "Go packages: ./..."; then
    pass "a change to scripts/test-journeys runs ./internal/journeys/suite, not every package"
else
    fail "a change to scripts/test-journeys does not run ./internal/journeys/suite alone" "$out"
fi

# The private ordinary controller's files, the integrated release review's in cmd/orreryd among them, run the focused
# unit proof and never the explicit pack, whose isolated Journeys are too heavy for the changed gate. Each new
# file is valid Go in its package and is removed after its run.
for f in cmd/orreryd/proofrelease.go cmd/orreryd/proofrelease_policy_test.go cmd/orreryd/deliverypolicy.go internal/enginehost/deliveryservice.go \
    internal/store/ordinarymerge.go internal/store/deliverywake.go internal/interpret/release_ordinary_gate.go \
    internal/store/ordinaryevidence.go internal/store/queries/delivery_attention.sql \
    internal/build/start.go internal/enginehost/ordinarypolicy.go internal/enginehost/epicservice.go \
    internal/enginehost/proofstage.go internal/enginehost/proofmodel.go internal/planner/runner.go \
    internal/planner/readopt.go internal/interpret/runner.go internal/interpret/verify.go \
    internal/interpret/decide.go internal/enginehost/nodecheck.go internal/kinds/verify.go; do
    mkdir -p "$(dirname "$repo/$f")"
    printf 'package %s\n' "$(basename "$(dirname "$f")" | sed 's/^orreryd$/main/')" >"$repo/$f"
    run_check "" "$base_head"
    rm -- "$repo/$f"
    if [ "$rc" -eq 0 ] && contains_line "$out" "test-journeys prove private-delivery-units" \
        && ! contains_line "$out" "test-journeys prove private-delivery"; then
        pass "a change to $f runs the private delivery's focused unit proof, not its Journeys pack"
    else
        fail "a change to $f does not run the private delivery's focused unit proof alone" "$out"
    fi
done
printf '\n// changed\n' >>"$repo/cmd/orreryd/main.go"
run_check "" "$base_head"
git checkout -q -- cmd/orreryd/main.go
if [ "$rc" -eq 0 ] && contains_line "$out" "test-journeys prove private-delivery-units"; then
    pass "the session host selects the private delivery proof"
else
    fail "the session host missed the private delivery proof" "$out"
fi

# This test covers the journeys recipes and the CI journeys step below, so a change to either file runs it.
printf 'changed\n' >>"$repo/justfile"
run_check "" "$base_head"
git checkout -q -- justfile
if [ "$rc" -eq 0 ] && contains "$out" "check-changed-test: stub ran"; then
    pass "a change to justfile selects check-changed-test"
else
    fail "a change to justfile does not select check-changed-test" "$out"
fi
printf 'changed: yes\n' >>"$repo/.github/workflows/ci.yml"
run_check "" "$base_head"
git checkout -q -- .github/workflows/ci.yml
if [ "$rc" -eq 0 ] && contains "$out" "check-changed-test: stub ran" \
    && contains_line "$out" "check-changed: no Go package affected"; then
    pass "a change to .github/workflows/ci.yml selects check-changed-test and no Go package"
else
    fail "a change to .github/workflows/ci.yml does not select check-changed-test alone" "$out"
fi

# The journeys recipes: this tree's justfile, run by the real just in a scratch directory whose scripts/in-devenv
# marks the environment it loads and runs bash, and whose scripts/test-journeys prints its call and exits with
# FAKE_JOURNEYS_RC.
real_just=$(command -v just) || { echo "check-changed-test: just is not on PATH" >&2; exit 1; }
recipes="$root/recipes"
mkdir -p "$recipes/scripts"
cp "$(dirname "$checked")/../justfile" "$recipes/justfile"
cat >"$recipes/scripts/in-devenv" <<'EOF'
#!/usr/bin/env bash
# A stand-in for the dev shell: it marks the environment it loads and runs bash with the arguments.
export FAKE_DEVENV=loaded
exec bash "$@"
EOF
cat >"$recipes/scripts/test-journeys" <<'EOF'
#!/usr/bin/env bash
# A stand-in for the journeys entry point: it prints the environment it ran in and its call.
echo "test-journeys ${FAKE_DEVENV:-outside} $*"
exit "${FAKE_JOURNEYS_RC:-0}"
EOF
chmod +x "$recipes/scripts/"*
# run_recipe ARGS...: runs just with ARGS in the scratch directory. Sets out to its output, both streams, and rc.
run_recipe() {
    rc=0
    out=$(cd "$recipes" && "$real_just" "$@" 2>&1) || rc=$?
}
for call in "happy|happy" "sad|sad" "journeys|all" "journeys conversation-happy|case conversation-happy"; do
    recipe=${call%%|*} want=${call#*|}
    # shellcheck disable=SC2086 # the recipe and its argument are separate words
    run_recipe $recipe
    if [ "$rc" -eq 0 ] && contains_line "$out" "test-journeys loaded $want"; then
        pass "just $recipe runs scripts/test-journeys $want in the dev shell"
    else
        fail "just $recipe does not run scripts/test-journeys $want in the dev shell" "$out"
    fi
done
run_recipe journeys conversation-happy runtime-codex
if (cd "$recipes" && "$real_just" --show journeys >/dev/null 2>&1) \
    && [ "$rc" -ne 0 ] && ! contains "$out" "test-journeys loaded"; then
    pass "just journeys takes a single case and refuses two"
else
    fail "just journeys is missing or ran with two case names" "$out"
fi
for recipe in happy sad journeys; do
    FAKE_JOURNEYS_RC=3 run_recipe "$recipe"
    if [ "$rc" -ne 0 ] && contains "$out" "test-journeys loaded"; then
        pass "just $recipe fails when scripts/test-journeys fails"
    else
        fail "just $recipe succeeded over a failing scripts/test-journeys" "$out"
    fi
done

# The CI journeys step, read from this tree's workflow. ci_steps JOB prints each line of JOB's steps as
# "<step number><TAB><line>", numbering the steps from 1; ci_run JOB N prints step N's run script, inline or a block.
ci_file="$(cd "$(dirname "$checked")/.." && pwd)/.github/workflows/ci.yml"
ci_steps() {
    awk -v want="$1" '
        /^[^ ]/ { job = ""; next }
        /^  [A-Za-z0-9_-]+:$/ { job = $1; sub(/:$/, "", job); n = 0; next }
        job == want && /^      - / { n++ }
        job == want && n > 0 { print n "\t" $0 }' "$ci_file"
}
ci_run() {
    ci_steps "$1" | awk -F'\t' -v n="$2" '$1 == n { print $2 }' | awk '
        /^      [- ] run: \|$/ { block = 1; next }
        /^      [- ] run: / { sub(/^      [- ] run: /, ""); print; exit }
        block && /^          / { sub(/^          /, ""); print; next }
        block { exit }'
}
check_lines=$(ci_steps check)
step_count=$(cut -f1 <<<"$check_lines" | sort -n | tail -n 1)
check_step="" journey_steps=() checkout_steps=() journey_run="" journey_guarded=no check_guarded=no
for ((i = 1; i <= ${step_count:-0}; i++)); do
    run=$(ci_run check "$i")
    lines=$(awk -F'\t' -v n="$i" '$1 == n { print $2 }' <<<"$check_lines")
    if grep -qE '(^|[^-])just check($|[^-])' <<<"$run"; then
        check_step=$i
        if grep -qE '^      [- ] continue-on-error:' <<<"$lines"; then check_guarded=yes; fi
    fi
    if contains "$run" "test-journeys"; then
        journey_steps+=("$i")
        journey_run=$run
        if grep -qE '^      [- ] (if|continue-on-error):' <<<"$lines"; then journey_guarded=yes; fi
    fi
    if contains "$lines" "uses: actions/checkout"; then checkout_steps+=("$i"); fi
done
workflow_mentions=$(grep -vE '^[[:space:]]*#' "$ci_file" | grep -c 'test-journeys' || true)
if [ -n "$check_step" ] && [ "${#journey_steps[@]}" -eq 1 ] && [ "${journey_steps[0]}" -gt "$check_step" ] \
    && [ "$workflow_mentions" -eq 1 ] && [ "$journey_guarded" = no ] && [ "$check_guarded" = no ] \
    && [ "${#checkout_steps[@]}" -eq 1 ] && [ "${checkout_steps[0]}" -lt "$check_step" ]; then
    pass "the CI check job runs the journeys once, unconditionally after a passing just check, in the check's only checkout"
else
    fail "the CI check job does not run the journeys once after just check in the same checkout" \
        "check step ${check_step:-none}, journey steps ${journey_steps[*]:-none}, mentions $workflow_mentions, journey step guarded $journey_guarded, check step guarded $check_guarded, checkout steps ${checkout_steps[*]:-none}"
fi

# The journey step's run, executed as GitHub runs a step's bash, in a scratch checkout whose scripts/test-journeys logs
# its call to FAKE_JOURNEY_LOG. The check's ignored output (test-artifacts/ in the tree) leaves the checkout as reviewed.
ci="$root/ci"
mkdir -p "$ci/scripts"
cp "$recipes/scripts/in-devenv" "$ci/scripts/in-devenv"
cat >"$ci/scripts/test-journeys" <<'EOF'
#!/usr/bin/env bash
# A stand-in for the journeys entry point: it logs its call and exits with FAKE_JOURNEYS_RC.
printf '%s\n' "$*" >>"$FAKE_JOURNEY_LOG"
exit "${FAKE_JOURNEYS_RC:-0}"
EOF
chmod +x "$ci/scripts/"*
printf 'reviewed\n' >"$ci/tracked"
printf 'test-artifacts/\n' >"$ci/.gitignore"
(cd "$ci" && git init -q -b main && git add -A && git commit -q -m reviewed)
mkdir -p "$ci/test-artifacts"
printf 'check output\n' >"$ci/test-artifacts/out"
ci_log="$root/ci-journeys.log"
# run_ci_step: runs the journey step's script in the scratch checkout. Sets rc and ci_calls, the logged calls.
run_ci_step() {
    : >"$ci_log"
    rc=0
    out=$(cd "$ci" && env FAKE_JOURNEY_LOG="$ci_log" PATH="$fakes:$PATH" \
        bash --noprofile --norc -eo pipefail -c "$journey_run" 2>&1) || rc=$?
    ci_calls=$(cat "$ci_log")
}
run_ci_step
if [ -n "$journey_run" ] && [ "$rc" -eq 0 ] && [ "$ci_calls" = remaining ]; then
    pass "the CI journey step runs scripts/test-journeys remaining once"
else
    fail "the CI journey step does not run scripts/test-journeys remaining once" "calls: $ci_calls / $out"
fi
FAKE_JOURNEYS_RC=4 run_ci_step
if [ "$rc" -ne 0 ]; then
    pass "the CI journey step fails when scripts/test-journeys fails"
else
    fail "the CI journey step succeeded over a failing scripts/test-journeys" "$out"
fi
printf 'changed by the check\n' >>"$ci/tracked"
run_ci_step
(cd "$ci" && git checkout -q -- tracked)
if [ "$rc" -ne 0 ] && [ -z "$ci_calls" ]; then
    pass "the CI journey step refuses a checkout whose tracked files the check changed"
else
    fail "the CI journey step ran on a checkout the check changed" "calls: $ci_calls / $out"
fi
printf 'left by the check\n' >"$ci/untracked"
run_ci_step
rm -- "$ci/untracked"
if [ "$rc" -ne 0 ] && [ -z "$ci_calls" ]; then
    pass "the CI journey step refuses a checkout the check left an unignored file in"
else
    fail "the CI journey step ran on a checkout with a file the check left" "calls: $ci_calls / $out"
fi

# The check step writes its report to the job's ORRERY_JOURNEY_SMOKE_REPORT, which the journey step reads, so the
# remaining journeys skip the smoke cases just check ran. The check step's run executes with a just that prints the
# report it was given; the job, not one step, declares the path, so both steps see the same one.
ci_job_env() {
    awk -v want="$1" -v name="$2" '
        /^[^ ]/ { job = ""; next }
        /^  [A-Za-z0-9_-]+:$/ { job = $1; sub(/:$/, "", job); in_env = 0; next }
        job == want && /^    [A-Za-z0-9_-]+:/ { in_env = ($0 ~ /^    env:$/); next }
        job == want && in_env && $1 == name ":" { sub(/^ *[A-Za-z0-9_]+: */, ""); print; exit }' "$ci_file"
}
smoke_env=$(ci_job_env check ORRERY_JOURNEY_SMOKE_REPORT)
cijust="$root/ci-just"
mkdir -p "$cijust"
cat >"$cijust/just" <<'EOF'
#!/usr/bin/env bash
# A stand-in for just: it prints its call and the report the check would write.
echo "just $* report=${ORRERY_GATE_REPORT-unset}"
EOF
chmod +x "$cijust/just"
smoke_report="$root/smoke/check-report.json"
check_run=""
if [ -n "$check_step" ]; then check_run=$(ci_run check "$check_step"); fi
rc=0
out=$(cd "$ci" && env -u ORRERY_GATE_REPORT ORRERY_JOURNEY_SMOKE_REPORT="$smoke_report" PATH="$cijust:$PATH" \
    bash --noprofile --norc -eo pipefail -c "$check_run" 2>&1) || rc=$?
if [ -n "$smoke_env" ] && [ -n "$check_run" ] && [ "$rc" -eq 0 ] \
    && contains_line "$out" "just check report=$smoke_report"; then
    pass "the CI check step runs just check with ORRERY_GATE_REPORT=\"\$ORRERY_JOURNEY_SMOKE_REPORT\", which the job declares"
else
    fail "the CI check step does not pass ORRERY_GATE_REPORT=\"\$ORRERY_JOURNEY_SMOKE_REPORT\" to just check, or the job does not declare it" \
        "job ORRERY_JOURNEY_SMOKE_REPORT: ${smoke_env:-none} / run: ${check_run:-none} / $out"
fi

# norm drops the elapsed seconds of the OK line, which differ from run to run.
norm() {
    sed -E 's/OK after [0-9]+s$/OK after Ns/' <<<"$1"
}

if [ "$rc_report" -eq 0 ] && [ "$report_written" = yes ] \
    && [ "$(norm "$out_report")" = "$(norm "$out_plain")" ]; then
    pass "ORRERY_GATE_REPORT writes the -json streams to a report under a new directory, and the console is unchanged"
else
    fail "ORRERY_GATE_REPORT does not write its report, or changes the console" "$out_report"
fi

if [ "$rc_plain" -eq 0 ] && [ "$report_after_plain" = no ]; then
    pass "a run without ORRERY_GATE_REPORT writes no report"
else
    fail "a run without ORRERY_GATE_REPORT left a report" "$out_plain"
fi

if [ "$plain_norm" != "$json_norm" ]; then
    fail "go-test-report.sh prints other text than go test, on the fixture module" \
        "$(diff -u <(printf '%s\n' "$plain_norm") <(printf '%s\n' "$json_norm") || true)"
elif [ "$plain_rc" -ne "$json_rc" ] || [ "$gofix_stream" != yes ]; then
    fail "go-test-report.sh does not keep go test's exit status or leaves no stream in its report" \
        "plain exit $plain_rc, json exit $json_rc, stream in report: $gofix_stream"
else
    echo "check-changed-test: ok go-test-report matches go test's text, a package without test files included"
fi

if [ "$failures" -ne 0 ]; then
    echo "check-changed-test: $failures failed" >&2
    exit 1
fi
echo "check-changed-test: all passed"
