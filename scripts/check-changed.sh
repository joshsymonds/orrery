#!/usr/bin/env bash
# Run only the checks that the changes since BASE can affect. This is the fast gate for a task in progress. Integration
# and release run the Done gates a verification choice picks for each candidate, every Done gate when the choice falls
# back, and a gate declared always on every run (see Batch integration in docs/contract.md); an epic whose Done gates
# are the full `just check` and `just android-test` runs them when its choice says so.
#
#   scripts/check-changed.sh [--preflight] [BASE]
#
# check-changed diffs from its argument, else ORRERY_GATE_BASE (which orreryd sets to a step's start commit for a step's
# gate), else the merge base with origin/main. An empty argument counts as none. An ORRERY_GATE_BASE that is not an
# ancestor of HEAD fails the run before anything is selected. Changes are the files that differ between that base and
# the working tree (committed and uncommitted, tracked and untracked).
#
# The run has no wall-clock budget of its own: each check runs to its end, and the gate that runs this script is what
# ends a hang. The run's elapsed seconds are on its OK line.
#
# With ORRERY_GATE_REPORT set, its Go test runs also write their go test -json streams to that report, as CONTRIBUTING.md
# describes.
#
# Selection:
#   - Go: the package of each changed file, plus every package that imports one of them, directly or not, through its
#     own code or its tests'. A changed file's package is the nearest directory, its own or one above it, that holds a
#     .go file, so a file a package embeds or its tests read, such as a role text or a testdata fixture, selects the
#     package it sits under. go ignores testdata, so a .go file under one selects the package above the testdata, which
#     is also the package --preflight lints for it. A selected cmd/orrery or cmd/orreryd also selects the tests that build and run those
#     binaries, internal/integration, internal/journeys/suite and, for cmd/orrery, internal/tmuxconf. A selected
#     cmd/orrery also selects every package whose test variant depends on internal/holdertest, since holdertest.Main
#     builds cmd/orrery for its tests; that dependency is read from the same go list output, so a new test that uses
#     holdertest is picked up without an edit. Lint and `go test -race` run on those. A change to go.mod, go.sum,
#     internal/store SQL, sqlc.yaml or proto/, or to the toolchain (flake.nix, flake.lock, devenv.nix, devenv-base.nix,
#     devenv.yaml, devenv.lock, .golangci.yml, justfile or scripts/in-devenv), selects every package; that includes the
#     journeys' tools and store closure, which devenv-base.nix gives the suite. The gate's go test never sees a caller's
#     ORRERY_JOURNEY_PROOF, so a selected internal/journeys/suite runs its registered smoke cases, as just check does.
#     Each tested package's CPU seconds are checked against its baseline (scripts/test-budget.sh), advisorily, and those
#     budget lines are printed again, before the OK line, as the run's last output: a gate keeps only the tail of its
#     output, and the checks after the Go tests can print more than it keeps.
#   - The repo-wide scans, when what they read changed and their package is not selected: the Go tests that read the
#     sources of other packages, such as the host seam's scan, or the web and Android trees, the docs, the README, the
#     project file or another package's fixtures, which the import graph does not lead to, and the journeys suite when
#     its entry point, scripts/test-journeys, changed. The scans table below lists each with the changed paths that run
#     it. Only the scan's own tests run, with -race.
#   - doc-cites when docs/ changed, or when a Go file did, since a rename can leave a doc's cite behind.
#   - sqlc-diff when internal/store SQL or sqlc.yaml changed.
#   - proto-lint, proto-breaking and gen-diff when proto/ changed.
#   - web-check and web-page when web/ changed (outside web/build).
#   - alert-check when observability/ changed.
#   - android-test when android/ changed. A proto/ change that reaches the Android client regenerates its code under
#     android/ (gen-diff keeps it committed), so it selects android-test too; one that does not reach it selects nothing.
#   - gate-remote-test when scripts/gate-remote.sh or its test changed.
#   - lint-test when scripts/lint.sh or its test changed.
#   - role-parity-test when the parity script, its test or the fixture schema changed.
#   - box-cache-test when scripts/box-cache.sh or its test changed.
#   - lint-cache-test when scripts/lint-cache-test.sh, devenv-base.nix, scripts/box-cache.sh or internal/store/sqlitestats.go
#     changed.
#   - test-deadline-test when scripts/test-deadline.sh or its test changed.
#   - test-budget-test when scripts/test-budget.sh or its test changed.
#   - scripts/test-journeys prove private-delivery-units, focused delivery tests,
#     when its files changed (its store, planner and enginehost files, and cmd/orreryd's fulfillment
#     and proofrelease files). The explicit private-delivery pack adds isolated Journeys, which this gate leaves out.
#   - check-changed-test when scripts/check-changed.sh, its test, go-test-report.sh, test-deadline.sh, justfile or
#     .github/workflows/ci.yml changed: it also covers the journeys recipes and the CI journeys step.
#   - gate-tail-test when scripts/verify/gate-tail.sh or its test changed.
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
elif [ -n "${ORRERY_GATE_BASE:-}" ]; then
    base=$ORRERY_GATE_BASE
    base_from=ORRERY_GATE_BASE
    if ! git merge-base --is-ancestor "$base" HEAD 2>/dev/null; then
        echo "check-changed: ORRERY_GATE_BASE $base is not an ancestor of HEAD" >&2
        exit 1
    fi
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

has() { printf '%s\n' "$changed" | grep -qE "$1"; }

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
# is not selected, since a selected package runs every test it has. scripts/test-journeys is the journeys suite's entry
# point, which no import or package directory leads to, so a change to it runs the suite's default selection, its smoke
# cases.
scans='
./internal/integration ^TestProofTraceGuide$ ^CONTRIBUTING\.md$
./internal/hostexec ^TestHostSeam$ \.go$
./internal/engine ^TestEngineHoldsNoPrivateDetail$ ^internal/engine/
./internal/guard ^TestKotlinTestsReadAndroidSuite$ ^android/app/src/test/
./internal/guard ^TestNodeTestsReadWebSuite$ ^web/src/
./internal/server ^TestRetireNoGambitRecordsClientsCarryNoRecordFields$ ^(web/src/|android/app/src/(main|test)/kotlin/)
./internal/help ^TestReadmeDailyUseMatchesCard$ ^README\.md$
./internal/store ^TestReaderPoolRestoreOrderIsStated$ ^docs/architecture\.md$
./internal/enginehost ^(TestOrreryReleaseStepsProjectFileAccepted|TestProjectMigrations_RepoDeclaresTheStoreMigrations|TestProjectRunner_RepoProjectFileParses|TestProjectReport_RepoDeclaresBothGates)$ ^\.orrery/project\.toml$
./cmd/orreryd ^TestIntegratedReviewKeepsOrreryTestParsimony$ ^\.orrery/(project\.toml|reviewers/test_parsimony\.md)$
./internal/journeys/suite ^TestParsimonyProjectInputs$ ^\.orrery/(project\.toml|reviewers/test_parsimony\.md)$
./cmd/orreryd ^TestMetrics ^observability/
./internal/holder . ^internal/enginehost/testdata/
./internal/engine/session . ^internal/engine/capture/testdata/
./internal/journeys/suite . ^scripts/test-journeys$
'

# Writer diagnostics only. Check directly edited Go packages without expanding to their importers.
# Run each independent check even after a failure. Never touch the gate's artifacts or report.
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
            env -u ORRERY_JOURNEY_PROOF go test -count=1 -run "$pattern" "$pkg" || failed=1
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
if has '^(go\.mod|go\.sum|sqlc\.yaml|proto/)' || has '^internal/store/.*\.sql$' \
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
    while IFS= read -r file; do
        d=$(pkg_dir "$file")
        if [ "$d" != "." ]; then
            seeds="$seeds $module/$d"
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
    # no import names, so a selected binary selects them. The journeys suite builds both binaries side by side and runs
    # its smoke cases through them, so either one selects it; the suite's own packages and fixtures reach it by import.
    case " $pkgs " in
        *" ./cmd/orrery "* | *" ./cmd/orreryd "*) pkgs="$pkgs ./internal/integration ./internal/journeys/suite " ;;
    esac
    case " $pkgs " in *" ./cmd/orrery "*) pkgs="$pkgs ./internal/tmuxconf " ;; esac
    # shellcheck disable=SC2086 # word splitting is the package list
    pkgs=$(printf '%s\n' $pkgs | sort -u | tr '\n' ' ')
    pkgs=${pkgs% }
fi

scan_runs=""
if [ "$all_go" = no ]; then
    while read -r scan_pkg scan_pattern scan_paths; do
        if [ -n "$scan_pkg" ] && has "$scan_paths" && [[ " $pkgs " != *" $scan_pkg "* ]]; then
            scan_runs="$scan_runs $scan_pkg|$scan_pattern"
        fi
    done <<< "$scans"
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
    # Each test binary runs through scripts/test-deadline.sh, which appends the package's CPU seconds to the record for
    # the budget check below. -timeout=8m is cover's hang guard, which no passing binary reaches (the slowest takes 234.4 s
    # on the 32-core fallback machine) and which ends a hang with its running tests named while one 10-minute shell call
    # still has room for lint, build and the other checks.
    record="$artifacts/test-budget.record"
    : >"$record"
    # With ORRERY_GATE_REPORT set, the report is created and emptied here, after the reset, and every go test run
    # appends its -json stream to it. The console then prints the text that stream gives (scripts/go-test-report.sh),
    # which is the text go test prints without -json. Without it, each run is go test's own.
    if [ -n "${ORRERY_GATE_REPORT:-}" ]; then
        mkdir -p -- "$(dirname -- "$ORRERY_GATE_REPORT")"
        : >"$ORRERY_GATE_REPORT"
    fi
    # A caller's ORRERY_JOURNEY_PROOF would widen the journeys suite past its smoke cases, so go test never sees it.
    go_test() {
        if [ -n "${ORRERY_GATE_REPORT:-}" ]; then
            env -u TMUX -u TMUX_PANE -u ORRERY_JOURNEY_PROOF TMPDIR=/var/tmp TMUX_TMPDIR="$dir" \
                ORRERY_TEST_CPU_FILE="$record" \
                scripts/test-deadline.sh go test -json -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -artifacts \
                -outputdir "$artifacts" "$@" | scripts/go-test-report.sh "$ORRERY_GATE_REPORT"
        else
            env -u TMUX -u TMUX_PANE -u ORRERY_JOURNEY_PROOF TMPDIR=/var/tmp TMUX_TMPDIR="$dir" \
                ORRERY_TEST_CPU_FILE="$record" \
                scripts/test-deadline.sh go test -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -artifacts \
                -outputdir "$artifacts" "$@"
        fi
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
    # One line per package over its CPU budget. The check is advisory and exits 0 whatever the lines say.
    scripts/test-budget.sh check --lines "$artifacts/test-budget.lines" "$record"
    lines_file="$artifacts/test-budget.lines"
else
    echo "check-changed: no Go package affected"
fi

if has '^docs/' || has '\.go$'; then just doc-cites; fi
if has '^internal/store/.*\.sql$' || has '^sqlc\.yaml$'; then just sqlc-diff; fi
if has '^(internal/store/|devenv-base\.nix$|flake\.nix$|sqlc\.yaml$)'; then just postgres-test; fi
if has '^proto/'; then just proto-lint proto-breaking gen-diff; fi
if printf '%s\n' "$changed" | grep -E '^(scripts/(build-web|ensure-web-modules|gen-stories)\.sh$|web/|android/app/src/main/kotlin/io/github/joshsymonds/orrery/ui/)' | grep -vqE '^web/build/'; then just web-check web-page; fi
if has '^observability/'; then just alert-check; fi
if has '^scripts/gate-remote(-test)?\.sh$'; then just gate-remote-test; fi
if has '^scripts/lint(-test)?\.sh$'; then just lint-test; fi
if has '^(scripts/role-parity(-test)?\.sh|internal/store/schema\.sql)$'; then just role-parity-test; fi
if has '^scripts/box-cache(-test)?\.sh$'; then just box-cache-test; fi
if has '^(scripts/lint-cache-test\.sh|devenv-base\.nix|scripts/box-cache\.sh|internal/store/sqlitestats\.go)$'; then just lint-cache-test; fi
if has '^scripts/(build-web|ensure-web-modules|gen-stories|web-proof-test)\.sh$'; then scripts/web-proof-test.sh; fi
if has '^(scripts/test-deadline(-test)?|internal/store/pgtest/scratch)\.sh$'; then just test-deadline-test; fi
if has '^scripts/test-budget(-test)?\.sh$'; then just test-budget-test; fi
if has '^(internal/(build/|store/(ordinary|deliveryordinary|deliverywake|queries/delivery_attention\.sql$|queries\.sql$)|kinds/|interpret/(decide|release|proofrelease|reviewers|reviewwork|runner|verify)|planner/(ordinary|deliveryevents|prompt|role\.md|runner|readopt)|enginehost/(ordinary|deliveryservice|epicservice|proofstage|proofmodel|proofrelease|proofrecipe|proofrun|deliveryassess|releasesteps|gate|nodecheck))|cmd/(journey-eval/|orreryd/(main|deliverypolicy|prooffulfillment|fulfillmentdesk|proofrelease|proofstages)))'; then
    scripts/test-journeys prove private-delivery-units
fi
if has '^scripts/test-journeys(-test\.sh)?$'; then bash scripts/test-journeys-test.sh; fi
if has '^(scripts/(check-changed(-test)?|go-test-report|test-deadline)\.sh|internal/store/pgtest/scratch\.sh|justfile|\.github/workflows/ci\.yml)$'; then
    bash scripts/check-changed-test.sh
fi
if has '^scripts/verify/gate-tail(-test)?\.sh$'; then just gate-tail-test; fi
if has '^scripts/lint(-moved-checkout-test)?\.sh$'; then just lint-moved-checkout-test; fi
if has '^android/'; then
    just android-test
else
    echo "check-changed: Android untouched; android-test skipped"
fi

budget_lines
echo "check-changed: OK after $(($(date +%s) - start))s"
