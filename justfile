#!/usr/bin/env -S just --justfile

set shell := ["scripts/in-devenv", "-uc"]
# [script] recipes run through the same script, in bash with the devenv environment loaded.
set script-interpreter := ["scripts/in-devenv", "-euo", "pipefail"]

# List available recipes.
default:
    @just --list

# Run golangci-lint through scripts/lint.sh, which runs it without -trimpath, over the packages named, or over the whole
# module when none is named. ORRERY_LINT_GOCACHE and ORRERY_LINT_CACHE, when set, replace the build cache and the lint
# cache, because the devenv shell that runs a recipe reloads GOCACHE and GOLANGCI_LINT_CACHE from its snapshot.
lint *pkgs:
    GOCACHE="${ORRERY_LINT_GOCACHE:-$GOCACHE}" GOLANGCI_LINT_CACHE="${ORRERY_LINT_CACHE:-$GOLANGCI_LINT_CACHE}" scripts/lint.sh {{pkgs}}

# Lint and vet a fixture module in copies that share the Go build cache and the lint cache, with the repository's
# GOFLAGS, so no copy reads another checkout's cgo output. scripts/lint-cache-test.sh holds the cases.
lint-cache-test:
    scripts/lint-cache-test.sh

# Verify the registry, names in flight and release report against fixture files and a temporary store.
role-parity-test:
    scripts/role-parity-test.sh

# Rehearse delivery decisions, execution, restart and publication against private stores.
[script]
delivery-rehearsal:
    unset TMUX TMUX_PANE
    log=$(mktemp)
    trap 'rm -f "$log"' EXIT
    rehearse() {
        local tests=$1 name
        shift
        go test -count=1 -p=2 -parallel=2 -v -run "^(${tests// /|})$" "$@" | tee "$log"
        # go test returns success for a selector that no longer matches.
        for name in $tests; do
            grep -q "^--- PASS: $name " "$log" || { echo "Missing passing scenario $name" >&2; exit 1; }
        done
    }
    rehearse "TestDeliveryBeginRequiresReviewedPlanAndRejectsPartialRows TestDeliveryQuestionRoutesToOwnerThenDirector \
    TestWriterAndProofsSurviveRecoveredTurn TestProductionEarlyWriterGate TestCleanReviewPlansNothingConcludesWithoutTurn \
    TestFleetWardenStepStartsOnWakeOneAtATime TestProofWorkCounts TestIndependentMemberVerdicts TestProductionFulfillmentProof TestProductionRetainedFulfillment \
    TestProductionFulfillmentInventory TestFulfillmentVerifierWork TestFulfillmentRecipeDiscovery TestFulfillmentWake TestFulfillmentRegistrationWake TestFulfillmentReplacementWake \
    TestFulfillmentBorrowerFirst TestFulfillmentDependencyHold TestDeliveryObservationReads \
    TestMemberWardenBurst TestMemberWardenFullStalePage TestMemberWardenCorrectsInvalidAnswer TestMemberWardenBrokerRejection TestMemberWardenRepeatedRejection TestMemberWardenCorrectionInterrupted \
    TestMemberWardenAlternatingRejections TestMemberWardenRejectedPage TestMemberRejectionCauses \
    TestMemberCommandDemandBatch TestMemberAdmissionDuringProof TestInspectDeliveryBatch \
    TestProofRecoveryApplicability TestStepLoopReturnCheckEndsDoneWithoutHaikuJudge \
    TestJudgeLoopMetEndsDoneWithVerdictStored TestJudgeLoopUnmetThenMetSendsOneContinueAndEndsDone \
    TestOverlappingReleasePushes TestReleaseRereviewsWithTheDelta TestReleaseReviewsInFullWhenTheEpicsChangeMayHaveMoved \
    TestReleaseReviewerUnresolved TestReleaseLaunchReviewRecovery TestReleaseFenceRecovery TestReleaseLaunchWithoutPolicy TestProductionReleaseAuthority \
    TestReleaseReviewerStartsOnceBeforeStepOne TestReleaseReviewerRefusalReplans TestReleaseWorkCounts TestReleaseSourceWork TestProofReleaseBarrier \
    TestReviewUncertainties TestProofSchemaUpgrade TestFixturePackages TestRepositoryFixtureReaders TestStageReaders TestGeneratedReaders TestUncoveredPathBlocksExclusion" ./scripts/proofproject ./internal/planner ./cmd/orreryd ./internal/enginehost ./internal/interpret ./internal/store ./internal/grants
    rehearse "TestBuildSigkillDuringImplementerStartsItOnce TestReviewKillSigkillResumesReviewFromStore \
    TestIntegrateKillDoneGateReadoptedOnce TestReleaseRunsStepsThroughRealOrreryd TestProofTrace TestProofJudgment TestProofExecution" \
        -tags sqlite_preupdate_hook,libsqlite3,proofreplay ./internal/integration

# Measure, on demand and never in check, how soon a restart over a large store serves sessions.sock, against the
# contract's restart bound (DL11). Run it on an idle machine: the time counts real store writes, which load inflates.
measure-restart-cost:
    env -u TMUX -u TMUX_PANE go test -count=1 -tags measure -run '^TestMeasureRestartCost$' -v ./internal/integration/

# Run a test run's sandbox, and a holder's scope, under this machine's own systemd-run, on demand and never in check: it
# needs the user's systemd manager, which CI and a sandboxed test run do not have. The tags repeat GOFLAGS', which -tags
# replaces.
sandbox-test:
    go test -count=1 -tags sqlite_preupdate_hook,libsqlite3,systemd -run '^TestTestRunSandboxHidesTheMachine$' -v ./internal/enginehost/
    go test -count=1 -tags sqlite_preupdate_hook,libsqlite3,systemd -run '^TestScopeKeepsItsCommandLiteral$' -v ./internal/holder/

# Replay the orrery alert rules against their promtool unit tests.
alert-check:
    promtool test rules observability/orrery-rules.test.yml

# Run tests with race and coverage, and enforce at least 80% total coverage
# excluding cmd/ entry points and the generated code in internal/gen.
# -coverpkg=./... attributes coverage across package boundaries.
[script]
cover:
    dir=$(mktemp -d /var/tmp/orrery-tmux.XXXXXX)
    export ORRERY_TEST_HOLDER_DIR="$dir"
    trap 'rm -rf "$dir"' EXIT
    rc=0
    # The run has no wall-clock budget: a slow run on a loaded machine is not a failing one. -timeout=8m is a hang guard
    # only: the slowest binary, cmd/orreryd, takes 203.2 s on the gate box orrery-gate-erv (64 cores, load 39.68 at
    # start) and 234.4 s on the 32-core fallback machine vermissian (load 23.58 at start), both under 240 s, half the
    # guard. A binary still running at it panics and names its running tests, which leaves a gate with a hang inside one
    # 10-minute shell call room for lint, build and the rest of the gate.
    # Each test's artifact directory, which holds the logs of the processes it starts, is kept under test-artifacts, so
    # a run that fails or times out leaves them on disk.
    artifacts="$PWD/test-artifacts"
    rm -rf "$artifacts" && mkdir "$artifacts"
    # scripts/test-deadline.sh appends each package's CPU seconds to the record, checked against the baseline below.
    record="$artifacts/test-budget.record"
    : >"$record"
    # With ORRERY_GATE_REPORT set, the report is created and emptied here, after the reset, and the run's go test -json
    # stream is appended to it; the console prints the text that stream gives (scripts/go-test-report.sh). Without it,
    # the run is go test's own. A caller's ORRERY_JOURNEY_PROOF would replace the journeys suite's smoke cases with
    # another selection, so go test never sees it and the check always runs the smoke set.
    if [ -n "${ORRERY_GATE_REPORT:-}" ]; then
        mkdir -p -- "$(dirname -- "$ORRERY_GATE_REPORT")"
        : >"$ORRERY_GATE_REPORT"
        env -u TMUX -u TMUX_PANE -u ORRERY_JOURNEY_PROOF TMPDIR=/var/tmp TMUX_TMPDIR="$dir" ORRERY_TEST_CPU_FILE="$record" scripts/test-deadline.sh go test -json -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -covermode=atomic -coverpkg=./... -coverprofile="$PWD/coverage.out" -artifacts -outputdir "$artifacts" ./... | scripts/go-test-report.sh "$ORRERY_GATE_REPORT" || rc=$?
    else
        env -u TMUX -u TMUX_PANE -u ORRERY_JOURNEY_PROOF TMPDIR=/var/tmp TMUX_TMPDIR="$dir" ORRERY_TEST_CPU_FILE="$record" scripts/test-deadline.sh go test -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -covermode=atomic -coverpkg=./... -coverprofile="$PWD/coverage.out" -artifacts -outputdir "$artifacts" ./... || rc=$?
    fi
    if [ "$rc" -ne 0 ]; then
        exit "$rc"
    fi

    # A test that kills its -L server without tmuxtest.Stop leaves the socket file in this directory. -count=1
    # above keeps a cached pass from skipping a leaking test on a rerun.
    sock_dir="$dir/tmux-$(id -u)"
    if [ ! -d "$sock_dir" ]; then
        echo "tmux socket directory $sock_dir is missing" >&2
        exit 1
    fi
    leftover=$(find "$sock_dir" -mindepth 1 -maxdepth 1 -type s)
    if [ -n "$leftover" ]; then
        echo "tests left tmux sockets behind (stop each -L server with tmuxtest.Stop):" >&2
        echo "$leftover" >&2
        exit 1
    fi
    echo "tmux socket check: no sockets left in $sock_dir"

    # cmd/ holds entry-point glue and internal/gen holds generated code; neither is unit-tested code we author.
    grep -vE '/cmd/|/internal/gen/' coverage.out > coverage.cov.out

    pct=$(go tool cover -func=coverage.cov.out | awk '/^total:/{gsub(/%/, "", $NF); print $NF}')
    ok=$(awk -v p="$pct" 'BEGIN { print (p+0 >= 80.0) ? "yes" : "no" }')
    if [ "$ok" = "no" ]; then
        echo "coverage ${pct}% is below 80% threshold" >&2
        exit 1
    fi
    echo "coverage: ${pct}% (>= 80% OK)"

    # One line per package over its CPU budget. The check is advisory and exits 0 whatever the lines say. The lines go
    # to test-artifacts/test-budget.lines too, which check prints again as its last output.
    scripts/test-budget.sh check --lines "$artifacts/test-budget.lines" "$record"

# Lint the protobuf contract in proto/.
proto-lint:
    cd proto && buf lint

# Fail when proto/ breaks wire compatibility with the newest tag in HEAD's history that does not point at HEAD. CI
# fetches tags, and a checkout with no such tag fails here rather than skipping the check.
[script]
proto-breaking:
    head=$(git rev-parse HEAD)
    previous=""
    for tag in $(git tag --list --merged HEAD --sort=-v:refname); do
        if [ "$(git rev-list -n 1 "$tag")" != "$head" ]; then
            previous="$tag"
            break
        fi
    done
    if [ -z "$previous" ]; then
        echo "proto-breaking: no tag other than HEAD's exists to compare against; fetch tags (CI needs fetch-tags)" >&2
        exit 1
    fi

    # buf reads the previous tag's module from a directory, so the check does not depend on a .git path, which is a
    # file in a linked worktree.
    dir=$(mktemp -d /tmp/orrery-breaking.XXXXXX)
    trap 'rm -rf "$dir"' EXIT
    git archive "$previous" proto | tar -x -C "$dir"
    cd proto && buf breaking --against "$dir/proto"

# Regenerate the store's typed queries (internal/store/sqlcgen) and its fresh schema (internal/store/schema.sql, from the
# migrations), the typed API (internal/gen), and the app's typed client (android/app/src/main/java, orrery.v1 only) from
# proto/.
generate:
    sqlc generate
    ORRERY_WRITE_FRESH_SCHEMA=1 go test -count=1 -run '^TestStoreFreshSchemaMatchesMigrations$' ./internal/store/
    cd proto && buf generate
    rm -rf android/app/src/main/java/io/github/joshsymonds/orrery/gen
    cd proto && buf generate --template buf.gen.android.yaml --path orrery/v1
    rm -rf web/src/gen
    cd proto && buf generate --template buf.gen.web.yaml --path orrery/v1

# Fail when the generated store code drifts from its SQL.
sqlc-diff:
    sqlc diff

# Fail when the generated API code drifts from proto/ (regenerates, then diffs).
gen-diff: generate
    git diff --exit-code -- internal/gen internal/store/schema.sql
    git diff --exit-code HEAD -- android/app/src/main/java
    untracked=$(git ls-files --others --exclude-standard -- android/app/src/main/java); [ -z "$untracked" ] || { echo "generated app files not committed:" >&2; echo "$untracked" >&2; exit 1; }
    git diff --exit-code HEAD -- web/src/gen
    untracked=$(git ls-files --others --exclude-standard -- web/src/gen); [ -z "$untracked" ] || { echo "generated web files not committed:" >&2; echo "$untracked" >&2; exit 1; }

# Regenerate the devenv environment snapshot now, even when it is fresh.
[script("scripts/in-devenv", "--refresh")]
refresh-env:
    echo "regenerated .devenv-shell-env.sh"

# Fail when devenv.lock and flake.lock resolve nixpkgs to different revs.
pin-check:
    scripts/check-nix-pin.sh

# Fail when docs/ cites code by file:line instead of by symbol.
doc-cites:
    scripts/check-doc-cites.sh

# Move the shared nixpkgs pin. Rewrites the rev literal in BOTH devenv.yaml and
# flake.nix, refreshes both locks with their own tools, regenerates the env
# snapshot, then runs the pin check. This is the ONLY sanctioned way to move
# the pin: never hand-edit the locks.
# REF is a 40-char rev used verbatim, or a branch name resolved via git
# ls-remote against github.com/NixOS/nixpkgs.
[script]
bump-nix $ref="nixpkgs-unstable":
    if [[ "$ref" =~ ^[0-9a-f]{40}$ ]]; then
        rev="$ref"
    else
        rev="$(git ls-remote https://github.com/NixOS/nixpkgs "refs/heads/$ref" | cut -f1)"
        if [ -z "$rev" ]; then
            echo "bump-nix: refs/heads/$ref did not resolve on github.com/NixOS/nixpkgs" >&2
            exit 1
        fi
    fi
    echo "Bumping nixpkgs pin to $rev..."

    # Rewrite each pin file's single URL literal. Refuse unless the anchored
    # pattern matches exactly once — zero or several means the file's shape
    # changed and the sed would silently do the wrong thing.
    rewrite() {
        local file="$1" pattern="$2" replacement="$3" count
        count="$(grep -cE "$pattern" "$file" || true)"
        if [ "$count" -ne 1 ]; then
            echo "bump-nix: expected exactly 1 line matching $pattern in $file, found $count" >&2
            exit 1
        fi
        sed -i -E "s|$pattern|$replacement|" "$file"
    }
    rewrite devenv.yaml \
        '^    url: github:NixOS/nixpkgs/[^ ]+$' \
        "    url: github:NixOS/nixpkgs/$rev"
    rewrite flake.nix \
        '^  inputs\.nixpkgs\.url = "github:NixOS/nixpkgs/[^"]+";$' \
        "  inputs.nixpkgs.url = \"github:NixOS/nixpkgs/$rev\";"

    devenv update nixpkgs
    nix flake update nixpkgs
    just refresh-env

    scripts/check-nix-pin.sh

# Typecheck the web client, then compile its tests with esbuild and run them with node --test. Offline: the
# dependencies come from the web/node_modules the devenv shell links from nix.
[script]
web-check:
    scripts/gen-stories.sh
    tsc --noEmit -p web
    rm -rf web/build
    tests=$(find web/src \( -name '*.test.ts' -o -name '*.test.tsx' \) | sort)
    if [ -z "$tests" ]; then
        echo "web-check: no tests under web/src" >&2
        exit 1
    fi
    esbuild $tests --bundle --platform=node --format=esm --outbase=web/src --outdir=web/build --out-extension:.js=.mjs --log-level=warning
    # A test still running after 120 s fails, named, rather than holding its file until the gate's own limit ends it
    # with no test named. Most tests here take milliseconds and the slowest a few hundred, so 120 s bounds a hang and
    # never a test slowed by a loaded machine. The run as a whole has no budget: the gate that runs it ends a hang
    # outside any test.
    node --test --test-timeout=120000 $(find web/build -name '*.test.mjs' | sort)

# Write the design tokens from tokens.json: tokens.css, web/src/tokens.css, web/src/tokens/rules.ts and OrreryTokens.kt.
tokens:
    node web/visual/system/gen-tokens.mjs

# Bundle the web page into web/build/page, the directory the flake package embeds. scripts/build-web.sh holds the
# bundle command, which the flake calls too.
web-page:
    scripts/build-web.sh web/build/page

# Build the story catalog into web/build/catalog: the registry of every *.stories.tsx, the index page, and the bundle of
# the catalog's main.tsx with the stylesheet. scripts/gen-stories.sh writes the registry first. The catalog recipes run
# this one first.
[script]
_catalog-build:
    scripts/gen-stories.sh
    rm -rf web/build/catalog
    mkdir -p web/build/catalog
    cp web/src/catalog/index.html web/build/catalog/index.html
    cp web/diagram/* "$ORRERY_MERMAID"/* web/build/catalog/
    esbuild web/src/catalog/main.tsx web/src/style.css --bundle --format=esm --outdir=web/build/catalog "--entry-names=[name]" "--loader:.ttf=file" "--asset-names=[name]" --log-level=warning

# Serve the story catalog at HOST:PORT and rebuild it on each edit. The index lists every story and frames the one the hash
# names at 1600, 1000 and 412 wide. A story's own address, ?story=<name>, draws it alone. Open the address it serves.
catalog HOST="127.0.0.1" PORT="8123": _catalog-build
    esbuild web/src/catalog/main.tsx web/src/style.css --bundle --format=esm --outdir=web/build/catalog "--entry-names=[name]" "--loader:.ttf=file" "--asset-names=[name]" --log-level=warning --watch --serve={{HOST}}:{{PORT}} --servedir=web/build/catalog

# Write a screenshot of each named story of the catalog at each --width, into web/build/shots/<component>/<state>-<width>.png,
# with motion frozen. A NAME is component/state, or a bare component for all its states; without --width the width is
# 1600. An unknown name, or no name, fails with exit 1. It runs under the visual devenv profile, which carries the Chromium
# that playwright-core drives. The driver is web/src/shoot/shoot.ts.
[positional-arguments]
[script("devenv", "--profile", "visual", "shell", "--", "bash", "-euo", "pipefail")]
shoot *ARGS: _catalog-build
    esbuild web/src/shoot/shoot.ts --bundle --platform=node --format=esm --external:playwright-core --outfile=web/build/shoot-tool/shoot.mjs --log-level=warning
    node web/build/shoot-tool/shoot.mjs web/build/catalog "$@"

# Write round 6's names to web/src/catalog/round6.json: each catalogue cell's Component/State, with the states of each
# component, and each scenario's id with the frames that draw it. They are read from the wireframe in
# web/visual/wireframe/round6 in Chromium, under the visual devenv profile, which carries the Chromium that
# playwright-core drives. The driver is web/src/round6names/round6names.ts.
[script("devenv", "--profile", "visual", "shell", "--", "bash", "-euo", "pipefail")]
round6-names:
    esbuild web/src/round6names/round6names.ts --bundle --platform=node --format=esm --external:playwright-core --outfile=web/build/round6names-tool/round6names.mjs --log-level=warning
    node web/build/round6names-tool/round6names.mjs web/visual/wireframe/round6 web/src/catalog/round6.json

# Regenerate the Magnum fixtures in testdata/magnum from the round 11 wireframe: the protojson in json/, converted by
# scripts/magnum-fixtures.mjs with manifest.json naming each file's message, then the protobuf binary of each orrery.v1
# fixture beside it in binpb/, which TestMagnumFixturesBinary writes under ORRERY_WRITE_MAGNUM_BINPB=1.
[script]
magnum-fixtures:
    mkdir -p testdata/magnum/json
    node scripts/magnum-fixtures.mjs testdata/magnum/json
    ORRERY_WRITE_MAGNUM_BINPB=1 go test -count=1 -run '^TestMagnumFixturesBinary$' ./internal/magnumfixtures/

# Disposable clusters only. No existing server or credentials are used.
postgres-test:
    python3 -B -m unittest discover -s internal/store/postgres -p '*_test.py'

# Run the registered happy-path journeys: the real orrery and orreryd against private fixtures, with scripted model
# peers and no live provider. scripts/test-journeys selects and reports them.
happy:
    scripts/test-journeys happy

# Run the registered sad-path journeys through scripts/test-journeys.
sad:
    scripts/test-journeys sad

# Run every registered journey through scripts/test-journeys, or with NAME only that case. An unknown NAME fails.
journeys NAME="":
    scripts/test-journeys {{ if NAME == "" { "all" } else { "case " + quote(NAME) } }}

# Lint, coverage, typed-client, and generated-code gates. The pin check runs first. cover's test-budget lines are
# printed again last: a gate keeps only the tail of its output, and the checks after cover print far more than it keeps.
check: reap-test-tmux reap-test-holders pin-check doc-cites lint lint-cache-test proto-lint proto-breaking cover sqlc-diff gen-diff web-check web-page alert-check gate-remote-test lint-test role-parity-test box-cache-test test-deadline-test test-budget-test gate-tail-test postgres-test
    cat test-artifacts/test-budget.lines

# Stop the tmux servers tests started and outlived: a test binary that is killed, times out or panics runs no cleanup,
# and its -L server runs on as a daemon. Only a server named orrery-<word>(-<word>)*-<pid>-<hex>, as tests name theirs,
# whose test binary <pid> is gone is stopped, with SIGTERM and then SIGKILL (internal/tmuxtest.Reaper). check and
# check-changed run it first.
reap-test-tmux:
    go run ./internal/tmuxtest/cmd/tmuxreap

# Kill the orrery holders tests started and outlived: a test binary that is killed, times out or panics runs neither
# its cleanup nor holdertest.Main's leak check, and a holder detaches and runs on until its idle timeout. Only a holder
# run from orrery in a test scratch directory orrery-holder-bin-<pid>-<digits> whose test binary <pid> is gone is killed
# (internal/holdertest.Reaper). check and check-changed run it first.
reap-test-holders:
    go run ./internal/holdertest/cmd/holderreap

# Writer feedback only. Check changed Go files, their packages and relevant repository scans.
preflight BASE="":
    scripts/check-changed.sh --preflight {{quote(BASE)}}

# The fast gate for a task in progress: run only the checks the changes since BASE can affect (BASE defaults to the
# merge base of HEAD and origin/main), and the repo-wide scans when what they read changed. Integration and release run
# the Done gates a verification choice picks, every Done gate when it falls back, and a gate declared always on every
# run.
check-changed BASE="": reap-test-tmux reap-test-holders
    scripts/check-changed.sh {{BASE}}

# Test scripts/gate-remote.sh against a fake box: a directory and a fake ssh, no AWS and no network.
gate-remote-test:
    scripts/gate-remote-test.sh

# Test scripts/lint.sh: a cgo package linted from a second checkout that shares the build cache, after the first is
# deleted, must not read the first checkout's files.
lint-test:
    scripts/lint-test.sh

# Test scripts/box-cache.sh, the gate box's content-keyed caches, against a fixture checkout and stub tools.
box-cache-test:
    scripts/box-cache-test.sh

# Test scripts/test-deadline.sh, the go test -exec program that, with ORRERY_TEST_CPU_FILE set, records each test
# binary's CPU seconds.
test-deadline-test:
    scripts/test-deadline-test.sh

# Test scripts/test-budget.sh, the per-package CPU budget check, against synthetic records and baselines.
test-budget-test:
    scripts/test-budget-test.sh

# Test scripts/verify/gate-tail.sh against a stub orrery and systemctl and a fixture repository.
gate-tail-test:
    scripts/verify/gate-tail-test.sh

# Test scripts/lint.sh after the checkout its Go build cache came from is deleted: with -trimpath, lint opens the deleted
# checkout's cgo file, and scripts/lint.sh, which runs without -trimpath, passes. Lints two checkouts of the tree, so it
# is not part of check.
lint-moved-checkout-test:
    scripts/lint-moved-checkout-test.sh

# Two runs of cover's `go test -race -coverpkg=./... ./...`, the gate's full test run, each package keeping the lower of
# its two CPU seconds. A failing or timed-out run writes nothing. Run it on an idle machine, as load inflates CPU.
# Re-measure every package's test CPU seconds and rewrite the baseline, testdata/test-budget.json.
[script]
test-budget-update: reap-test-tmux reap-test-holders
    dir=$(mktemp -d /var/tmp/orrery-budget.XXXXXX)
    trap 'rm -rf "$dir"' EXIT
    for run in 1 2; do
        mkdir "$dir/tmux$run"
        : >"$dir/run$run"
        rc=0
        env -u TMUX -u TMUX_PANE -u ORRERY_JOURNEY_PROOF TMPDIR=/var/tmp TMUX_TMPDIR="$dir/tmux$run" ORRERY_TEST_HOLDER_DIR="$dir/tmux$run" ORRERY_TEST_CPU_FILE="$dir/run$run" scripts/test-deadline.sh go test -exec "$PWD/scripts/test-deadline.sh" -timeout=8m -count=1 -race -covermode=atomic -coverpkg=./... -coverprofile="$dir/cover$run.out" ./... || rc=$?
        if [ "$rc" -ne 0 ]; then
            echo "test-budget-update: run $run failed (exit $rc); testdata/test-budget.json is unchanged" >&2
            exit "$rc"
        fi
    done
    mkdir -p testdata
    scripts/test-budget.sh update testdata/test-budget.json "$dir/run1" "$dir/run2" >&2
    # The baseline goes to stdout too, which is how remote-test-budget-update brings it back from the box.
    cat testdata/test-budget.json

# A run that fails writes nothing. It runs wherever orreryd places it, through `orrery command run --limit 3600 -- just
# test-budget-update`, and writes the baseline that run prints here.
[script]
remote-test-budget-update:
    out=$(mktemp)
    trap 'rm -f "$out" "$out.json"' EXIT
    orrery command run --limit 3600 -- just test-budget-update >"$out"
    # The baseline is the last block from a line "{" to a line "}" on the run's stdout.
    awk '/^\{$/ { block = ""; on = 1 } on { block = block $0 "\n" } /^\}$/ { on = 0; last = block } END { printf "%s", last }' "$out" >"$out.json"
    if ! jq -e 'type == "object" and length > 0' "$out.json" >/dev/null 2>&1; then
        echo "remote-test-budget-update: the run printed no baseline; testdata/test-budget.json is unchanged" >&2
        exit 1
    fi
    mkdir -p testdata
    cp "$out.json" testdata/test-budget.json
    echo "remote-test-budget-update: wrote $(jq length testdata/test-budget.json) packages to testdata/test-budget.json"

# Assemble the debug APK, then run the Android lint and JVM unit tests.
# On a gate box (ORRERY_BOX_CACHE set by scripts/box-cache.sh run), it runs under scripts/box-cache.sh android, which
# restores and saves Gradle's caches and the android shell's Nix store paths.
android-test:
    ${ORRERY_BOX_CACHE:+scripts/box-cache.sh android "$ORRERY_BOX_CACHE"} nix develop .#android -c gradle -p android assembleDebug lintDebug test

# Build the debug APK and install it on the connected device. A fresh install
# starts with $ORRERY_DEFAULT_SERVER as its server address (an install that
# saved one in settings keeps it); unset, the app asks for the server. The
# build names itself by the newest tag, which Settings shows as the version.
android-install:
    nix develop .#android -c bash -ceu '\
        gradle -p android assembleDebug -Porrery.defaultServer="${ORRERY_DEFAULT_SERVER:-}" -Porrery.version="$(git describe --tags --abbrev=0)"; \
        adb install -r android/app/build/outputs/apk/debug/app-debug.apk'

# Regenerate the Orrery Mono subsets (Regular, Bold, Italic) of Maple Mono NF from the flake's pinned nixpkgs, renamed
# because the OFL reserves the name, and the Inter faces (inter_regular, inter_bold, inter_italic) from nixpkgs' Inter:
# its variable faces instanced at wght 400 and 700 upright and 400 italic, every other axis pinned to its default.
# Both are subset to the same unicodes.
[script]
android-font:
    src=$(nix build --no-link --print-out-paths --inputs-from . nixpkgs#maple-mono.NF-CN-unhinted)
    inter=$(nix build --no-link --print-out-paths --inputs-from . nixpkgs#inter)
    tmp=$(mktemp -d)
    trap 'rm -rf "$tmp"' EXIT
    nix shell --inputs-from . nixpkgs#python3Packages.fonttools -c bash -euo pipefail -s "$src" "$tmp" "$PWD/android/app/src/main/res" "$inter" <<'SCRIPT'
    src=$1 tmp=$2 res=$3 inter=$4
    unicodes='U+0020-007E,U+00A0-024F,U+2000-206F,U+2190-21FF,U+2200-22FF,U+2300-23FF,U+2500-259F,U+25A0-25FF,U+2600-27BF,U+2800-28FF,U+2B00-2BFF,U+E000-F8FF,U+F0000-F1FFF'
    mkdir -p "$res/font"
    for style in Regular Bold Italic; do
        lower=$(printf '%s' "$style" | tr '[:upper:]' '[:lower:]')
        pyftsubset "$src/share/fonts/truetype/MapleMono-NF-CN-$style.ttf" \
            --output-file="$tmp/$lower.ttf" --unicodes="$unicodes" --layout-features='*' --name-IDs='*'
        ttx -q -t name -f -o "$tmp/$lower.name.ttx" "$tmp/$lower.ttf"
        sed -i -e 's/Maple Mono NF CN/Orrery Mono/g' -e 's/MapleMono-NF-CN-/OrreryMono-/g' "$tmp/$lower.name.ttx"
        ttx -q --no-recalc-timestamp -m "$tmp/$lower.ttf" -o "$res/font/orrery_mono_$lower.ttf" "$tmp/$lower.name.ttx"
    done
    inter_src="$inter/share/fonts/truetype"
    fonttools varLib.instancer --static --no-recalc-timestamp "$inter_src/InterVariable.ttf" wght=400 -o "$tmp/inter-regular.ttf"
    fonttools varLib.instancer --static --no-recalc-timestamp "$inter_src/InterVariable.ttf" wght=700 -o "$tmp/inter-bold.ttf"
    fonttools varLib.instancer --static --no-recalc-timestamp "$inter_src/InterVariable-Italic.ttf" wght=400 -o "$tmp/inter-italic.ttf"
    for face in regular bold italic; do
        pyftsubset "$tmp/inter-$face.ttf" --output-file="$res/font/inter_$face.ttf" --unicodes="$unicodes" --layout-features='*' --name-IDs='*'
    done
    SCRIPT

# Rerun the Claude Code protocol probes live against the claude on PATH (spends Haiku turns on your sign-in; not part of check).
engine-accept *args:
    go run ./internal/engine/capture/cmd/enginecapture accept {{args}}

# Regenerate docs/img/tree.png: the real `orrery tree`, built from this tree,
# full-frame in VHS's terminal (Catppuccin Mocha, Maple Mono NF) against the
# private tmux server that docs/tui/fixture.sh start builds. Runs under the
# tui-shots devenv profile, so vhs, ttyd and chromium stay out of the default
# shell. docs/img/tree.png is replaced only after the frame's text shows every
# project and pane label of the fixture. Exit stops the fixture server and
# removes the temporary directory; VHS stops its own ttyd and browser when it
# exits normally, but a crashed VHS can leave them running.
[script("devenv", "--profile", "tui-shots", "shell", "--", "bash", "-euo", "pipefail")]
tui-shots:
    tmp="$(mktemp -d)"
    trap 'bash "$PWD/docs/tui/fixture.sh" stop; rm -rf "$tmp"' EXIT

    # Register only Maple Mono NF with fontconfig, in the temporary directory,
    # and refuse to render unless fc-match resolves it.
    cat > "$tmp/fonts.conf" <<EOF
    <?xml version="1.0"?>
    <!DOCTYPE fontconfig SYSTEM "fonts.dtd">
    <fontconfig>
      <dir>$ORRERY_TUI_FONT_DIR</dir>
      <cachedir>$tmp/fontcache</cachedir>
      <selectfont>
        <acceptfont>
          <pattern>
            <patelt name="family"><string>Maple Mono NF</string></patelt>
          </pattern>
        </acceptfont>
      </selectfont>
    </fontconfig>
    EOF
    export FONTCONFIG_FILE="$tmp/fonts.conf"
    family="$(fc-match -f '%{family}' 'Maple Mono NF')"
    case "$family" in
        "Maple Mono NF" | "Maple Mono NF,"*) ;;
        *) echo "tui-shots: fc-match resolves 'Maple Mono NF' to '$family'; ORRERY_TUI_FONT_DIR must hold Maple Mono NF" >&2; exit 1 ;;
    esac

    # ttyd (VHS's terminal) needs its libwebsockets plugin directory on the library path.
    lwsdir="$(dirname "$(ldd "$(command -v ttyd)" | awk '/libwebsockets/{print $3}')")"
    export LD_LIBRARY_PATH="$lwsdir${LD_LIBRARY_PATH:+:$LD_LIBRARY_PATH}"

    # The tape's shell and VHS's browser keep their temporary files in $tmp.
    export TMPDIR="$tmp" COLORTERM=truecolor XDG_STATE_HOME=/tmp/orrery-tui-shots/state
    unset TMUX TMUX_PANE

    mkdir "$tmp/bin"
    go build -o "$tmp/bin/orrery" ./cmd/orrery
    export PATH="$tmp/bin:$PATH"

    bash docs/tui/fixture.sh start

    # Read the expected rows from the private server before VHS runs, so the
    # fixture and this check cannot drift apart.
    tmux -S /tmp/orrery-tui-shots/tmux.sock list-panes -a -F '#{pane_current_path}' | sort -u > "$tmp/projects.txt"
    tmux -S /tmp/orrery-tui-shots/tmux.sock list-panes -a -F '#{@orrery_label}' | sort -u > "$tmp/labels.txt"
    if [ ! -s "$tmp/projects.txt" ] || [ ! -s "$tmp/labels.txt" ]; then
        echo "tui-shots: the fixture server reports no panes; docs/img/tree.png is unchanged" >&2
        exit 1
    fi

    # VHS writes a gif and the frame's text into $tmp; ffmpeg takes the settled
    # last frame as the PNG, also in $tmp.
    tape="$PWD/docs/tui/tree.tape"
    (cd "$tmp" && vhs "$tape")

    # tree.txt holds one block per frame, each closed by a rule of ─. The last
    # block is the settled frame the PNG is taken from, so the tree rendered
    # only if that block holds every expected row.
    awk '/^(─)+$/ { last = block; block = ""; next } { block = block $0 "\n" } END { printf "%s", last }' \
        "$tmp/tree.txt" > "$tmp/frame.txt"
    missing=()
    while IFS= read -r row; do
        grep -qF -- "$row" "$tmp/frame.txt" || missing+=("$row")
    done < <(cat "$tmp/projects.txt" "$tmp/labels.txt")
    if [ "${#missing[@]}" -gt 0 ]; then
        echo "tui-shots: the rendered frame lacks: ${missing[*]}; docs/img/tree.png is unchanged" >&2
        exit 1
    fi

    ffmpeg -y -loglevel error -sseof -0.3 -i "$tmp/tree.gif" -update 1 -frames:v 1 "$tmp/tree.png"
    mkdir -p docs/img
    mv -f "$tmp/tree.png" docs/img/tree.png
    echo "tui-shots: wrote docs/img/tree.png"
