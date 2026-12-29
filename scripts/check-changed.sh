#!/usr/bin/env bash
# Run only the checks that the changes since BASE can affect. This is the fast check for work in progress.
#
#   scripts/check-changed.sh [--preflight] [BASE]
#
# check-changed diffs from its argument, else the merge base with origin/main. An empty argument counts as none. Changes
# are the files that differ between that base and the working tree (committed and uncommitted, tracked and untracked).
#
# The run has no wall-clock budget of its own: each check runs to its end. Its elapsed seconds are on its OK line.
#
# Selection:
#   - Go: the package of each changed file, plus every package that imports one of them, directly or not, through its
#     own code or its tests'. A changed file's package is the nearest directory, its own or one above it, that holds a
#     .go file, so a file a package embeds or its tests read, such as a testdata fixture, selects the
#     package it sits under. go ignores testdata, so a .go file under one selects the package above the testdata, which
#     is also the package --preflight lints for it. A selected cmd/orrery or cmd/orreryd also selects the tests that
#     build and run those binaries, internal/integration and, for cmd/orrery, internal/tmuxconf. A selected
#     cmd/orrery also selects every package whose test variant depends on internal/holdertest, since holdertest.Main
#     builds cmd/orrery for its tests; that dependency is read from the same go list output, so a new test that uses
#     holdertest is picked up without an edit. Lint and `go test -race` run on those. A change to go.mod, go.sum,
#     store schema, sqlc.yaml, protocol tooling, or the toolchain (flake.nix, flake.lock, devenv.nix, devenv-base.nix,
#     devenv.yaml, devenv.lock, .golangci.yml, justfile or scripts/in-devenv), selects every package.
#     Each tested package's CPU seconds are checked against its baseline (scripts/test-budget.sh), advisorily, and those
#     budget lines are printed again, before the OK line, as the run's last output.
#   - The repo-wide scans, when what they read changed and their package is not selected: the Go tests that read the
#     sources of other packages, such as the host seam's scan, or the docs, the README or another package's fixtures,
#     which the import graph does not lead to. The scans table below lists each with the changed paths that run
#     it. Only the scan's own tests run, with -race.
#   - The journeys, in the same way: tests that run a program of this project's rollouts, which is not Go. They take
#     minutes, so --preflight leaves them out.
#   - doc-cites when docs/ changed, or when a Go file did, since a rename can leave a doc's cite behind.
#   - sqlc-diff when internal/store SQL or sqlc.yaml changed.
#   - proto-lint, proto-breaking and gen-diff when proto/ changed.
#   - web-check and web-page when web/ changed (outside web/build).
#   - alert-check when observability/ changed.
#   - android-test when android/ changed. A proto/ change that reaches the Android client regenerates its code under
#     android/ (gen-diff keeps it committed), so it selects android-test too; one that does not reach it selects nothing.
#   - lint-test when scripts/lint.sh or its test changed.
#   - lint-cache-test when scripts/lint-cache-test.sh or devenv-base.nix changed.
#   - test-deadline-test when scripts/test-deadline.sh or its test changed.
#   - test-budget-test when scripts/test-budget.sh or its test changed.
#   - hosted-ci-test when scripts/hosted-ci.sh or its test changed.
#   - web-proof-test when a script that builds the web page or its stories changed.
#   - check-changed-test when scripts/check-changed.sh, its test or scripts/test-deadline.sh changed.
#   - lint-moved-checkout-test when scripts/lint.sh or its test changed.
#   - pin-check always (it is fast).
set -euo pipefail

start=$(date +%s)
preflight=no
if [[ ${1:-} == --preflight ]]; then
    preflight=yes
    shift
fi
if [ -n "${1:-}" ]; then
    base=$1
    base_from=argument
else
    base=$(git merge-base HEAD origin/main)
    base_from="merge base"
fi
short_base=$(git rev-parse --verify --short --end-of-options "$base^{commit}")
echo "check-changed: base $short_base from $base_from"
changed=$( { git diff --name-only "$base" -- . && git ls-files --others --exclude-standard; } | sort -u )

if [ -z "$changed" ]; then
    echo "check-changed: nothing changed since $base"
    exit 0
fi

echo "check-changed: $(printf '%s\n' "$changed" | wc -l) changed files"

# These greps read every line rather than stop at the first match with -q: on a long list that ends printf with SIGPIPE,
# and pipefail then reports the match as a miss, which skips the check.
has() { printf '%s\n' "$changed" | grep -E "$1" >/dev/null; }

# The directory of a changed file's package: the nearest directory, the file's own or one above it, that still exists
# and holds a .go file, else ".". go ignores testdata, so a file under one, even a .go file, belongs to the package above.
pkg_dir() {
    local d
    d="/$(dirname "$1")/"
    d=${d%%/testdata/*}
    d=${d#/}
    d=${d%/}
    d=${d:-.}
    while [ "$d" != "." ] && ! { [ -d "$d" ] && compgen -G "$d/*.go" > /dev/null; }; do
        d=$(dirname "$d")
    done
    echo "$d"
}

# The repo-wide scans: Go tests that read files the import graph does not lead them to, so the selection above does not
# pick them for a change to what they read. Each line is a package, the -run pattern of its tests that read those
# files, and an extended regex of the changed paths that run them. A scan runs when such a path changed and its package
# is not selected, since a selected package runs every test it has.
scans='
./internal/server ^TestPaneWorkSourceHoldsNoAgentCalls$ ^internal/node/[^/]+\.go$
./internal/hostexec ^TestHostSeam$ \.go$
./internal/engine ^TestEngineHoldsNoPrivateDetail$ ^internal/engine/
./internal/help ^TestReadmeDailyUseMatchesCard$ ^README\.md$
./internal/store ^TestReaderPoolRestoreOrderIsStated$ ^docs/architecture\.md$
./cmd/orreryd ^TestMetrics ^observability/
./internal/holder . ^internal/enginehost/testdata/
./internal/engine/session . ^internal/engine/capture/testdata/
'

# The journeys, in the same form.
journeys='
./internal/integration ^TestDeliverySource ^\.orrery/helpers/source/
./internal/integration ^TestRelease ^\.orrery/helpers/source/
./internal/integration ^TestProbe ^scripts/delivery/probes/
./internal/integration ^TestDeliveryFleet ^(\.orrery/helpers|scripts/delivery)/fleet/
./internal/integration ^TestRollout ^(\.orrery/helpers/fleet|scripts/delivery/(fleet|probes))/
'

# Fast feedback only. Check directly edited Go packages without expanding to their importers.
# Run each independent check even after a failure. Never touch the full run's artifacts.
if [[ $preflight == yes ]]; then
    failed=0
    just pin-check || failed=1
    files=()
    declare -A dirs=()
    while IFS= read -r file; do
        [[ $file == *.go ]] || continue
        if [[ -f $file ]]; then files+=("./$file"); fi
        dir=$(pkg_dir "$file")
        if compgen -G "$dir/*.go" >/dev/null; then dir=./$dir; dirs["${dir%/.}"]=1; fi
    done <<< "$changed"
    if (( ${#files[@]} )); then
        golangci-lint fmt --diff "${files[@]}" || failed=1
    fi
    while read -r pkg pattern paths; do
        if [[ -n $pkg ]] && has "$paths"; then
            go test -count=1 -run "$pattern" "$pkg" || failed=1
        fi
    done <<< "$scans"
    if has '^docs/' || has '\.go$'; then just doc-cites || failed=1; fi
    # Report the faster independent checks before running package analysis.
    if (( ${#dirs[@]} )); then
        scripts/lint.sh "${!dirs[@]}" || failed=1
    fi
    exit "$failed"
fi

# The test-budget lines of the Go tests, once they ran; budget_lines prints them again.
lines_file=""
budget_lines() {
    if [ -n "$lines_file" ]; then
        cat "$lines_file"
    fi
}

# The toolchain (the Nix and devenv files, the lint config, justfile and scripts/in-devenv) decides what every package is
# built and linted with, so a change to it selects every package as a change to go.mod does.
all_go=no
# Generated Go edits seed their own importer graph. Keep schema and generator
# configuration changes global. The consistency checks below still run in both cases.
if has '^(go\.mod|go\.sum|sqlc\.yaml)$' \
    || printf '%s\n' "$changed" | grep -E '^(proto/|internal/store/.*\.sql$)' | grep -Ev '^(proto/orrery/.+\.proto|internal/store/queries(/.+)?\.sql)$' >/dev/null \
    || has '^(flake\.nix|flake\.lock|devenv\.nix|devenv-base\.nix|devenv\.yaml|devenv\.lock|\.golangci\.yml|justfile|scripts/in-devenv)$'; then
    all_go=yes
fi

just pin-check

module=$(go list -m)

pkgs=""
listing=""
if [ "$all_go" = yes ]; then
    pkgs="./..."
else
    # The package of each changed file, as an import path (pkg_dir). A file under no package directory, such as one under
    # web/ or docs/, seeds nothing.
    seeds=""
    tests_only=""
    while IFS= read -r file; do
        d=$(pkg_dir "$file")
        if [ "$d" != "." ]; then
            # A test file does not enter the library. Keep embedded fixtures
            # and cross-package source scans in their normal selection paths.
            if [[ $file == *_test.go && $file != */testdata/* && $(dirname "$file") == "$d" ]]; then
                tests_only="$tests_only ./$d"
            else
                seeds="$seeds $module/$d"
            fi
        fi
    done <<< "$changed"
    seeds=${seeds# }
    if [ -n "$seeds" ]; then
        # Every package whose own path or dependency list holds a seed, its tests' dependencies included. go list -test
        # lists each package's test variants as well, "<path> [<path>.test]", "<path>_test [<path>.test]" and
        # "<path>.test", whose dependencies are the tests'; each is read as the package it tests.
        listing=$(go list -test -f '{{.ImportPath}}|{{join .Deps " "}}' ./...)
        pkgs=$(printf '%s\n' "$listing" | awk -F'|' -v seeds="$seeds" '
            BEGIN { n = split(seeds, s, " "); for (i = 1; i <= n; i++) want[s[i]] = 1 }
            {
                name = $1; sub(/ \[.*$/, "", name); sub(/\.test$/, "", name); sub(/_test$/, "", name)
                if (name in want) { print name; next }
                m = split($2, deps, " "); for (i = 1; i <= m; i++) if (deps[i] in want) { print name; next }
            }')
        pkgs=$(printf '%s\n' "$pkgs" | sed "s#^$module#.#" | sort -u | tr '\n' ' ')
    fi
    # The tests that run cmd/orrery through internal/holdertest.Main, which go installs it, read the binary's sources,
    # which no import names, so a selected cmd/orrery selects every package whose test variant depends on holdertest.
    # A test variant is "<path> [<path>.test]", "<path>_test [<path>.test]" or "<path>.test" in the listing. holdertest
    # itself is the package under test, not a user of the binary, so it is left out.
    case " $pkgs " in *" ./cmd/orrery "*)
        holders=$(printf '%s\n' "$listing" | awk -F'|' -v holder="$module/internal/holdertest" '
            $1 ~ / \[|\.test$/ {
                name = $1; sub(/ \[.*$/, "", name); sub(/\.test$/, "", name); sub(/_test$/, "", name)
                if (name == holder) next
                m = split($2, deps, " "); for (i = 1; i <= m; i++) if (deps[i] == holder) { print name; next }
            }')
        pkgs="$pkgs $(printf '%s\n' "$holders" | sed "s#^$module#.#" | tr '\n' ' ')"
        ;;
    esac
    # The tests that build cmd/orrery and cmd/orreryd and run them read every package the binaries are built from, which
    # no import names, so a selected binary selects them.
    case " $pkgs " in
        *" ./cmd/orrery "* | *" ./cmd/orreryd "*) pkgs="$pkgs ./internal/integration " ;;
    esac
    case " $pkgs " in *" ./cmd/orrery "*) pkgs="$pkgs ./internal/tmuxconf " ;; esac
    # shellcheck disable=SC2086 # word splitting is the package list
    pkgs=$(printf '%s\n' $pkgs $tests_only | sort -u | tr '\n' ' ')
    pkgs=${pkgs% }
fi

scan_runs=""
if [ "$all_go" = no ]; then
    # The patterns of the rows that name one package are joined into one -run, so the package's TestMain (a build of both
    # binaries, a database template and the relay controller) is set up once for all of them.
    declare -A scan_patterns=()
    scan_order=""
    while read -r scan_pkg scan_pattern scan_paths; do
        if [ -n "$scan_pkg" ] && has "$scan_paths" && [[ " $pkgs " != *" $scan_pkg "* ]]; then
            if [ -n "${scan_patterns[$scan_pkg]+set}" ]; then
                scan_patterns[$scan_pkg]="${scan_patterns[$scan_pkg]}|$scan_pattern"
            else
                scan_patterns[$scan_pkg]="$scan_pattern"
                scan_order="$scan_order $scan_pkg"
            fi
        fi
    done <<< "$scans$journeys"
    for scan_pkg in $scan_order; do
        scan_runs="$scan_runs $scan_pkg|${scan_patterns[$scan_pkg]}"
    done
fi

if [ -n "$pkgs" ] || [ -n "$scan_runs" ]; then
    if [ "$pkgs" = "./..." ]; then
        echo "check-changed: Go packages: $pkgs"
        scripts/lint.sh
    elif [ -n "$pkgs" ]; then
        echo "check-changed: Go packages: $pkgs"
        # shellcheck disable=SC2086 # word splitting is the package list
        scripts/lint.sh $pkgs
    fi
    dir=$(mktemp -d /var/tmp/orrery-tmux.XXXXXX)
    export ORRERY_TEST_HOLDER_DIR="$dir"
    trap 'rm -rf "$dir"' EXIT
    # Each test's artifact directory, which holds the logs of the processes it starts, is kept under test-artifacts,
    # so a run that fails or times out leaves them on disk.
    artifacts="$PWD/test-artifacts"
    rm -rf "$artifacts" && mkdir "$artifacts"
    # Each test binary runs through scripts/test-deadline.sh, which appends the package's CPU seconds to the record of its
    # go test call, one record per call, so the budget check below sees one record and runs counts the calls. -timeout=8m
    # is cover's hang guard, which no passing binary reaches (the slowest takes 234.4 s on the 32-core fallback machine)
    # and which ends a hang with its running tests named while one 10-minute shell call still has room for lint, build
    # and the other checks.
    record="$artifacts/test-budget.record"
    inputs=$(scripts/test-budget.sh inputs)
    calls=0
    go_test() {
        calls=$((calls + 1))
        local call_record="$artifacts/test-budget.call$calls.record"
        : >"$call_record"
        env -u TMUX -u TMUX_PANE TMPDIR=/var/tmp TMUX_TMPDIR="$dir" ORRERY_TEST_CPU_FILE="$call_record" \
            scripts/test-deadline.sh go test -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -artifacts \
            -outputdir "$artifacts" "$@"
    }
    # Fail on independent architecture scans before spending time on the importer suite.
    for scan in $scan_runs; do
        echo "check-changed: repo-wide scan ${scan#*|} in ${scan%%|*}"
        go_test -run "${scan#*|}" "${scan%%|*}"
    done
    if [ -n "$pkgs" ]; then
        # shellcheck disable=SC2086
        go_test $pkgs
    fi
    sock_dir="$dir/tmux-$(id -u)"
    if [ -d "$sock_dir" ]; then
        leftover=$(find "$sock_dir" -mindepth 1 -maxdepth 1 -type s)
        if [ -n "$leftover" ]; then
            echo "tests left tmux sockets behind (stop each -L server with tmuxtest.Stop):" >&2
            echo "$leftover" >&2
            exit 1
        fi
    fi
    # One line per package over its CPU budget. The check is advisory and exits 0 whatever the lines say. The records of
    # the calls are joined for the check, and runs gets them one per call.
    cat "$artifacts"/test-budget.call*.record >"$record"
    call_records=("$artifacts"/test-budget.call*.record)
    scripts/test-budget.sh check --lines "$artifacts/test-budget.lines" "$record"
    scripts/test-budget.sh runs "$inputs" "${call_records[@]}" | tee -a "$artifacts/test-budget.lines"
    lines_file="$artifacts/test-budget.lines"
else
    echo "check-changed: no Go package affected"
fi

if has '^docs/' || has '\.go$'; then just doc-cites; fi
if has '^internal/store/.*\.sql$' || has '^sqlc\.yaml$'; then just sqlc-diff; fi
if has '^(internal/store/|devenv-base\.nix$|flake\.nix$|sqlc\.yaml$)'; then just postgres-test; fi
if has '^proto/'; then just proto-lint proto-breaking gen-diff; fi
if printf '%s\n' "$changed" | grep -E '^(scripts/(build-web|ensure-web-modules|gen-stories)\.sh$|web/|android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/)' | grep -vE '^web/build/' >/dev/null; then just web-check web-page; fi
if has '^observability/'; then just alert-check; fi
if has '^scripts/lint(-test)?\.sh$'; then just lint-test; fi
if has '^(scripts/lint-cache-test\.sh|devenv-base\.nix)$'; then just lint-cache-test; fi
if has '^scripts/(build-web|ensure-web-modules|gen-stories|web-proof-test)\.sh$'; then scripts/web-proof-test.sh; fi
if has '^(scripts/test-deadline(-test)?|internal/store/pgtest/scratch)\.sh$'; then just test-deadline-test; fi
if has '^scripts/test-budget(-test)?\.sh$'; then just test-budget-test; fi
if has '^scripts/(coverage(-resume(-test)?)?\.(sh|py)|test-(deadline|budget)\.sh)$'; then just coverage-resume-test; fi
if has '^scripts/delivery/review_report(_test)?\.py$'; then python3 -B -m unittest discover -s scripts/delivery -p 'review_report_test.py'; fi
if has '^scripts/hosted-ci(-test)?\.sh$'; then just hosted-ci-test; fi
if has '^(scripts/(check-changed(-test)?|test-deadline)\.sh|internal/store/pgtest/scratch\.sh)$'; then
    bash scripts/check-changed-test.sh
fi
if has '^scripts/lint(-moved-checkout-test)?\.sh$'; then just lint-moved-checkout-test; fi
if has '^android/'; then
    just android-test
else
    echo "check-changed: Android untouched; android-test skipped"
fi

budget_lines
echo "check-changed: OK after $(($(date +%s) - start))s"
