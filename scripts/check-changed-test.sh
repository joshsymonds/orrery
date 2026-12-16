#!/usr/bin/env bash
#
# Tests scripts/check-changed.sh without running a check: a scratch git repository holds a small Go module (base; mid,
# which imports base; top, which imports mid; and other, which is unrelated), a commit that changes proto/, a later
# commit that changes internal/base, a copy of check-changed.sh and of lint.sh, a stub of this test and fakes of
# test-budget.sh and test-deadline.sh. The copy runs with fake just, golangci-lint and go first on PATH, and the copy of
# lint.sh runs the fake golangci-lint, so the lint call shows as a line of the run. The fake go passes every command
# but `go test` through to the real go, and prints the `go test` call instead of running it. With -json it prints the
# stream go test writes for a passing test, which the copy's go-test-report.sh turns into the console. Covers the base
# each source selects (argument, ORRERY_GATE_BASE, the merge base with origin/main) and the first line that names it, a
# non-ancestor ORRERY_GATE_BASE failing, the lint call on ./... and on the selected packages, and a change to
# check-changed.sh selecting this test. Also covers a change to each toolchain file selecting every package, and the
# holdertest rule: a scratch cmd/orrery imports engine, and server's test imports a holdertest stub, so a change to engine
# selects server, with cmd/orrery, internal/integration and internal/tmuxconf. And ORRERY_GATE_REPORT: a report written
# with the variable set, and none without it. It also runs go test over a fixture module, with cover's coverage flags,
# plainly and through go-test-report.sh, and checks that the two texts match apart from the durations.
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
    if [[ -n "$trace_tests" ]]; then echo "go test $*"; fi
    if [[ -n "$fail_scan" && "$*" == *TestHostSeam* ]]; then exit 1; fi
    if [ -n "${PRESSURE:-}" ]; then
        # Reproduce Go's former defaults on the same selection for the control.
        export WAVE=3
        args=()
        for arg in "$@"; do
            case "$arg" in
                -p=*|-parallel=*) if [ "$PRESSURE" = before ]; then continue; fi ;;
            esac
            if [[ $arg == -p=* && ${arg#*=} -lt 3 ]]; then WAVE=${arg#*=}; fi
            args+=("$arg")
        done
        exec "$FAKE_REAL_GO" "${args[@]}"
    fi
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
cp "$(dirname "$checked")/go-test-report.sh" scripts/go-test-report.sh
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
        out=$(cd "$repo" && env -u ORRERY_GATE_REPORT ORRERY_GATE_BASE="$gate" PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    else
        out=$(cd "$repo" && env -u ORRERY_GATE_BASE -u ORRERY_GATE_REPORT PATH="$fakes:$PATH" \
            bash scripts/check-changed.sh "$@" 2>&1) || rc=$?
    fi
}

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

# Exercise real package binaries. Hold the first wave at a barrier until all
# its members have entered. One append per event gives a shared ordering.
cp "$(dirname "$checked")/test-deadline.sh" scripts/
printf '#!/usr/bin/env bash\necho 8\n' >"$fakes/nproc"
chmod +x "$fakes/nproc"
for pkg in base mid top; do
    cat >"internal/$pkg/pressure_test.go" <<EOF
package $pkg

import (
    "bytes"
    "flag"
    "os"
    "runtime"
    "strconv"
    "testing"
)

func TestPressure(t *testing.T) {
    path := os.Getenv("EVENTS")
    event := func(action string) {
        f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
        if err != nil { t.Fatal(err) }
        _, err = f.WriteString(action + " $pkg\\n")
        if closeErr := f.Close(); closeErr != nil { t.Fatal(closeErr) }
        if err != nil { t.Fatal(err) }
    }
    event("start")
    defer event("done")
    wave, err := strconv.Atoi(os.Getenv("WAVE"))
    if err != nil { t.Fatal(err) }
    for {
        events, err := os.ReadFile(path)
        if err != nil { t.Fatal(err) }
        if bytes.Count(events, []byte("start ")) >= wave { break }
        runtime.Gosched()
    }
    if flag.Lookup("test.parallel").Value.String() != os.Getenv("SHARE") {
        t.Fatal("wrong parallel share")
    }
    if os.Getenv("FAIL_PACKAGE") == "$pkg" { t.Fatal("pressure failure") }
}
EOF
done
git add scripts/test-deadline.sh internal/*/pressure_test.go
git commit -qm 'pressure fixture'
pressure_base=$(git rev-parse HEAD)
touch internal/base/input
events="$root/events"
for mode in before after report; do
    wave=2 share=2 failing='' destination='' expected=0
    case "$mode" in
        before) wave=3 share=4 ;;
        report) failing=mid destination=$report expected=1 ;;
    esac
    : >"$events"
    status=0
    output=$(env PATH="$fakes:$PATH" GOMAXPROCS=4 PRESSURE="$mode" EVENTS="$events" SHARE="$share" \
        FAIL_PACKAGE="$failing" ORRERY_GATE_REPORT="$destination" bash scripts/check-changed.sh "$pressure_base" 2>&1) || status=$?
    peak=$(awk '$1=="start" {active++; if (active>peak) peak=active} $1=="done" {active--} END {print peak}' "$events")
    completed=$(awk '$1=="done" {print $2}' "$events" | sort | paste -sd, -)
    recorded=$(cut -d' ' -f1 test-artifacts/test-budget.record | sort | paste -sd, -)
    if [[ $status != "$expected" || $peak != "$wave" || $completed != base,mid,top || $recorded != internal/base,internal/mid,internal/top ]]; then
        fail "pressure $mode peak=$peak completed=$completed CPU=$recorded exit=$status" "$output"
    elif [ "$mode" = report ] && { ! contains "$output" "pressure failure" || ! jq -es '
        [ .[] | select(.Test == "TestPressure" and (.Action == "fail" or .Action == "pass"))
          | (.Package | split("/") | last) + ":" + .Action ] | sort == ["base:pass","mid:fail","top:pass"]' "$report" >/dev/null; }; then
        fail "pressure failure missing from console or report" "$output"
    else
        echo "check-changed-test: package pressure $mode peak=$peak completed=$completed CPU=$recorded exit=$status failing=${failing:-none} report=${destination:-none}"
    fi
done

if [ "$failures" -ne 0 ]; then
    echo "check-changed-test: $failures failed" >&2
    exit 1
fi
echo "check-changed-test: all passed"
