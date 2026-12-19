#!/usr/bin/env bash
#
# Tests scripts/test-journeys without running a journey: a scratch git repository holds a copy of the script and a stub
# scripts/check-changed-test.sh that logs its run and exits with FAKE_CCT_RC. The copy runs with a fake go first on PATH
# and the real jq. The fake go test passes the tests FAKE_TESTS names in ./internal/journeys/suite (one TestFake in any
# other package; with the private delivery tag and switch, the tagged tests of its focused packages, FAKE_STORE_TEST and
# FAKE_ORRERYD_TESTS replacing those of ./internal/store and ./cmd/orreryd), filtered by -run as go filters them, and
# prints go's plain, -v or -json text. Like go, it exits 0 when -run matches nothing. It logs each go test call's
# ORRERY_JOURNEY_PROOF, tag and -run, in order. When TestJourneys runs, the fake writes the reports the suite writes:
# selected, the case's report (for case-NAME, NAME's) and, for the selections that run the controls, controls.json. Each
# names the revision the suite names (HEAD, marked -dirty when the tree has uncommitted changes) or FAKE_REVISION.
# FAKE_DROP names one report it leaves out, and FAKE_FAIL_CASE names a
# case whose report fails.
#
# Covers: prove runtime passing on a clean and on a dirty tree whose reports mark the revision correctly, and failing on
# a report marked for the other state; prove runtime failing when a required named focused test did not run although go
# test exits 0; each missing report failing; and prove timing running scripts/check-changed-test.sh once and failing
# when it fails. prove private-delivery-units running only the tagged focused tests, the controller's release review
# and Orrery's test parsimony review among them, and failing, naming it, when either did not run. prove private-delivery
# running those tests first, then the private comparison in one suite invocation, and failing before
# any Journey when a focused test is missing, and on a failing, missing or unselected Journey report.
#
# Usage: scripts/test-journeys-test.sh   (exits 0 when every case passes)

set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/test-journeys"
command -v jq >/dev/null || { echo "test-journeys-test: jq is not on PATH" >&2; exit 1; }
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT

# A hook's git variables would point the scratch repository at the caller's, and the caller's git configuration would
# change the commits.
# shellcheck disable=SC2046 # one word per variable name
unset $(git rev-parse --local-env-vars 2>/dev/null)
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid

repo="$root/repo"
fakes="$root/fakes"
mkdir -p "$repo/scripts" "$fakes" "$root/tmp"
FAKE_REAL_GO="$(command -v go || true)"
FAKE_CCT_LOG="$root/check-changed-test.log"
FAKE_GO_LOG="$root/go-test.log"
# The tagged ./cmd/orreryd tests the fake passes, unless a case names others.
FAKE_ORRERYD_TESTS="TestOrdinaryFulfillmentAsksTheDirector TestCollectionWithoutDirectorDeskStaysSerial"
FAKE_ORRERYD_TESTS+=" TestReleaseReviewRejectsUnobservedMergeGate TestReleaseReviewOnlyInThePrivateController TestReleaseReviewRefusesOtherAuthority"
FAKE_ORRERYD_TESTS+=" TestIntegratedReviewKeepsOrreryTestParsimony TestDeskWithdrawalWinsOverAReplacedDirectorsReply TestReleaseBriefGivesTheIntegratorMergeItsOwnGateOutput"
orreryd_tests=$FAKE_ORRERYD_TESTS
export FAKE_REAL_GO FAKE_CCT_LOG FAKE_GO_LOG FAKE_ORRERYD_TESTS

cat >"$fakes/go" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
if [[ $1 == run && $2 == ./cmd/journey-eval ]]; then
    [[ $# == 9 && $3 == "$(git rev-parse HEAD)" && $4 == "$ORRERY_JOURNEY_OUTPUT/ordinary-delivery.json" &&
        $5 == "$ORRERY_JOURNEY_OUTPUT/ordinary-parsimony.json" && $6 == "$ORRERY_JOURNEY_OUTPUT/ordinary-move.json" &&
        $7 == "$ORRERY_JOURNEY_OUTPUT/ordinary-move-failure.json" &&
        $8 == "$ORRERY_JOURNEY_OUTPUT/ordinary-move-again.json" && $9 == "$ORRERY_JOURNEY_OUTPUT/ordinary-restart.json" ]] || exit 2
    [[ ${FAKE_AMBIGUITY-} != yes ]] || exit 1
    echo '{"verdict":"pass"}'
    exit 0
fi
if [ "$1" != test ]; then exec "${FAKE_REAL_GO:?go is not on PATH}" "$@"; fi
shift
run='' mode=plain timeout='' tag='' pkgs=()
while [ "$#" -gt 0 ]; do
    case $1 in
        -tags=*) tag=${1#-tags=} ;;
        -timeout=*) timeout=${1#-timeout=} ;;
        -run) run=$2; shift ;;
        -run=*) run=${1#-run=} ;;
        -v) [ "$mode" = json ] || mode=v ;;
        -json) mode=json ;;
        ./*) pkgs+=("$1") ;;
    esac
    shift
done
printf '%s|%s|%s\n' "${ORRERY_JOURNEY_PROOF-}" "${tag:-untagged}" "$run" >>"$FAKE_GO_LOG"
# say TEXT [TEST]: prints a line of go test's text, or the -json output event that carries it.
say() {
    if [ "$mode" = json ]; then
        jq -cn --arg p "$pkg" --arg t "${2-}" --arg o "$1" \
            '{Action: "output", Package: $p, Output: ($o + "\n")} + (if $t == "" then {} else {Test: $t} end)'
    else
        printf '%s\n' "$1"
    fi
}
event() {
    jq -cn --arg a "$1" --arg p "$pkg" --arg t "${2-}" \
        '{Action: $a, Package: $p} + (if $t == "" then {} else {Test: $t} end)'
}
# reports: what TestJourneys writes to ORRERY_JOURNEY_OUTPUT for the ORRERY_JOURNEY_PROOF selection.
reports() {
    local out=$ORRERY_JOURNEY_OUTPUT proof=$ORRERY_JOURNEY_PROOF rev drop=${FAKE_DROP:-} name passed=true
    rev=$(git rev-parse HEAD)
    if [ -n "$(git status --porcelain --untracked-files=normal)" ]; then rev+=-dirty; fi
    rev=${FAKE_REVISION:-$rev}
    local names=("$proof-one")
    case $proof in
        case-*) names=("${proof#case-}") ;;
        private-delivery) names=(ordinary-delivery ordinary-parsimony ordinary-move ordinary-move-failure ordinary-move-again ordinary-restart) ;;
    esac
    for name in "${names[@]}"; do
        [[ ${FAKE_OMIT-} != "$name" ]] || continue
        passed=true
        [[ ${FAKE_FAIL_CASE-} != "$name" ]] || passed=false
        [[ $drop == selected ]] || echo "$name" >>"$out/selected"
        [[ $drop == case || $drop == "$name" ]] || jq -cn --arg n "$name" --arg r "$rev" --argjson p "$passed" \
            '{Version: 1, Name: $n, Revision: $r, Passed: $p}' >"$out/$name.json"
    done
    case $proof in runtime | all | sad | remaining) ;; *) return 0 ;; esac
    [ "$drop" = controls ] || jq -cn --arg r "$rev" '{Version: 1, Revision: $r, Passed: true,
        Checks: (["overlap", "decoys-planted", "environ-clean", "network-private", "lost-child-report",
            "guard-report", "traps-untouched", "traps-working"] | map({Name: ., Pass: true}))}' >"$out/controls.json"
}
suite_tests="TestJourneys TestRuntimeSelection TestRemainingNeedsTheReviewedSmokeReport TestControlsDecoysProve TestControlsEnvironScan"
for p in "${pkgs[@]}"; do
    pkg=github.com/joshsymonds/orrery/${p#./}
    tests=(TestFake)
    if [[ $tag == orrery_private_delivery && ${ORRERY_PRIVATE_DELIVERY-} == ordinary-v1 ]]; then
        case $p in
            ./internal/interpret) tests=("${FAKE_MERGE_TEST-TestOrdinaryMergeWaitsForAdmittedGate}" TestOrdinaryMergeAssignsGateOnlyToEngine TestOrdinaryMergeRecoveryChecksAuthorityAndSelection TestOrdinaryMergeRejectsChangedController TestOrdinaryMergeRemoteOnlyBeforeGrant) ;;
            ./cmd/journey-eval) tests=(TestOfflineWork TestReportIdentityAndVerdict TestMisattributedWork) ;;
            ./internal/enginehost) tests=(TestOrdinaryReservationDiscovery TestOrdinaryPolicy TestAssessmentEntryCarriesRequestAndCitationsOnce) ;;
            ./internal/build) tests=(TestOrdinaryCheckID TestDecideOrdinary) ;;
            ./internal/kinds) tests=(TestOrdinaryWitness TestOrdinaryIntegrate) ;;
            ./internal/ordinary) tests=(TestEnabledTagged) ;;
            ./internal/store) tests=("${FAKE_STORE_TEST-TestOrdinaryDeliveryHoldsCombinedWake}" "${FAKE_CLOSURE-TestOrdinaryDeliverySharedDirectorNeedsIndependentClosure}") ;;
            ./internal/planner) tests=(TestOrdinaryDeliveryShippedChange) ;;
            ./cmd/orreryd)
                read -ra tests <<<"${FAKE_ORRERYD_TESTS:?}"
                ;;
        esac
    fi
    if [ "$p" = ./internal/journeys/suite ]; then read -ra tests <<<"${FAKE_TESTS-$suite_tests}"; fi
    ran=0
    [ "$mode" != json ] || event start
    for t in "${tests[@]}"; do
        if [ -n "$run" ] && ! [[ $t =~ $run ]]; then continue; fi
        ran=$((ran + 1))
        [ "$mode" != json ] || event run "$t"
        [ "$mode" = plain ] || say "=== RUN   $t" "$t"
        if [ "$t" = TestJourneys ]; then
            [[ $timeout == 20m ]] || { echo "missing outer journey timeout" >&2; exit 1; }
            reports
        fi
        [ "$mode" = plain ] || say "--- PASS: $t (0.00s)" "$t"
        [ "$mode" != json ] || event pass "$t"
    done
    line=$'ok  \t'"$pkg"$'\t0.01s'
    if [ "$ran" -eq 0 ]; then
        line+=' [no tests to run]'
        [ "$mode" = plain ] || say 'testing: warning: no tests to run'
    fi
    [ "$mode" = plain ] || say PASS
    say "$line"
    [ "$mode" != json ] || event pass
done
EOF
cp "$script" "$repo/scripts/test-journeys"
cat >"$repo/scripts/check-changed-test.sh" <<'EOF'
#!/usr/bin/env bash
# A stand-in for the gate selection self-test: it logs its run and exits with FAKE_CCT_RC.
echo ran >>"$FAKE_CCT_LOG"
exit "${FAKE_CCT_RC:-0}"
EOF
printf 'reviewed\n' >"$repo/tracked"
chmod +x "$fakes/go" "$repo/scripts/"*
(cd "$repo" && git init -q -b main && git add -A && git commit -q -m scratch)
head=$(git -C "$repo" rev-parse HEAD)

# run_journeys ARGS...: runs the copy in the scratch repository with the fake go first on PATH and reports under the
# scratch TMPDIR. Sets out to its output, both streams, rc to its exit status, cct_runs to the stub self-test's runs
# and go_calls to the "PROOF|TAG|RUN" line of each go test call, in order.
run_journeys() {
    rc=0
    : >"$FAKE_CCT_LOG"
    : >"$FAKE_GO_LOG"
    out=$(cd "$repo" && env -u ORRERY_JOURNEY_PROOF -u ORRERY_JOURNEY_OUTPUT -u ORRERY_PRIVATE_DELIVERY \
        TMPDIR="$root/tmp" PATH="$fakes:$PATH" bash scripts/test-journeys "$@" 2>&1) || rc=$?
    cct_runs=$(grep -c . "$FAKE_CCT_LOG" || true)
    go_calls=$(cat "$FAKE_GO_LOG")
}
# order: the PROOF|TAG of each go test call in go_calls, on one line.
order() {
    cut -d'|' -f1,2 <<<"$go_calls" | paste -sd' ' -
}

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

# The revision mark: a report passes only for the state of the tree it names.
run_journeys prove runtime
if [ "$rc" -eq 0 ] && contains "$out" "Controls passed"; then
    pass "prove runtime passes a clean tree whose reports name HEAD"
else
    fail "prove runtime refused a clean tree whose reports name HEAD" "$out"
fi
FAKE_REVISION="$head-dirty" run_journeys prove runtime
if [ "$rc" -ne 0 ]; then
    pass "prove runtime refuses a clean tree whose reports are marked dirty"
else
    fail "prove runtime accepted a clean tree whose reports are marked dirty" "$out"
fi
printf 'edited\n' >>"$repo/tracked"
run_journeys prove runtime
out_dirty=$out rc_dirty=$rc
FAKE_REVISION="$head" run_journeys prove runtime
printf 'reviewed\n' >"$repo/tracked"
if [ "$rc_dirty" -eq 0 ] && contains "$out_dirty" "Controls passed"; then
    pass "prove runtime passes a dirty development tree whose reports mark HEAD dirty"
else
    fail "prove runtime refused a dirty development tree whose reports mark HEAD dirty" "$out_dirty"
fi
if [ "$rc" -ne 0 ]; then
    pass "prove runtime refuses a dirty tree whose reports name the bare HEAD"
else
    fail "prove runtime accepted a dirty tree whose reports name the bare HEAD" "$out"
fi

run_journeys prove private-delivery
if [[ $rc == 0 ]] && contains "$out" "TestOrdinaryDeliveryHoldsCombinedWake" \
    && contains "$out" TestOrdinaryReservationDiscovery && contains "$out" TestOrdinaryCheckID \
    && contains "$out" TestOrdinaryWitness && contains "$out" TestAssessmentEntryCarriesRequestAndCitationsOnce; then
    pass "private delivery selects the tagged controller tests"
else
    fail "private delivery missed the tagged tests" "$out"
fi
FAKE_STORE_TEST=TestFake run_journeys prove private-delivery
if [[ $rc != 0 ]] && contains "$out" "TestOrdinaryDeliveryHoldsCombinedWake"; then
    pass "private delivery rejects an omitted tagged store test"
else
    fail "private delivery accepted a missing tagged store test" "$out"
fi

# The focused unit proof, which check-changed runs: the tagged tests alone, with the release review and Orrery's own
# test parsimony review, and no Journey.
run_journeys prove private-delivery-units
if [[ $rc == 0 ]] && contains "$out" "TestReleaseReviewOnlyInThePrivateController" \
    && contains "$out" "TestIntegratedReviewKeepsOrreryTestParsimony" \
    && [[ $(order) == "private-delivery-units|orrery_private_delivery private-delivery-units|orrery_private_delivery" ]]; then
    pass "private-delivery-units runs the tagged tests, release review and test parsimony included, and no Journey"
else
    fail "private-delivery-units missed a tagged test or ran more than the tagged tests: $(order)" "$out"
fi
for missing in TestDesk TestReleaseBrief TestReleaseReview TestReleaseReviewRejectsUnobservedMergeGate TestIntegratedReviewKeepsOrreryTestParsimony; do
    kept=$(tr ' ' '\n' <<<"$orreryd_tests" | grep -v -- "^$missing" | paste -sd' ' -)
    FAKE_ORRERYD_TESTS=$kept run_journeys prove private-delivery-units
    if [[ $rc != 0 ]] && contains "$out" "No passing $missing test"; then
        pass "private-delivery-units fails, naming it, when no $missing test passed"
    else
        fail "private-delivery-units passed or did not name $missing when it did not run" "$out"
    fi
    FAKE_ORRERYD_TESTS=$kept run_journeys prove private-delivery
    if [[ $rc != 0 ]] && contains "$out" "No passing $missing test" && ! contains "$go_calls" TestJourneys; then
        pass "private-delivery stops before any Journey when no $missing test passed"
    else
        fail "private-delivery passed or ran a Journey without a passing $missing test" "$out"
    fi
done

FAKE_CLOSURE=TestOrdinaryDeliverySharedDirectorNeedsIndependentClosureExtra run_journeys prove private-delivery-units
if [[ $rc != 0 ]] && contains "$out" "No passing TestOrdinaryDeliverySharedDirectorNeedsIndependentClosure test"; then
    pass "a longer delivery test cannot stand in for the closure control"
else
    fail "private units missed the exact closure test" "$out"
fi
FAKE_ORRERYD_TESTS=${orreryd_tests/OnlyInThePrivateController/OnlyInThePrivateControllerExtra} run_journeys prove private-delivery-units
if [[ $rc != 0 ]] && contains "$out" "No passing TestReleaseReviewOnlyInThePrivateController test"; then
    pass "a longer release test cannot stand in for the private control"
else
    fail "private units missed the exact release control" "$out"
fi
FAKE_MERGE_TEST=TestFake run_journeys prove private-delivery
if [[ $rc != 0 ]] && contains "$out" "No passing TestOrdinaryMergeWaitsForAdmittedGate test" && ! contains "$go_calls" TestJourneys; then
    pass "missing merge gate regression stops the private pack"
else
    fail "did not require the admitted merge gate test" "$out"
fi

FAKE_AMBIGUITY=yes run_journeys prove private-delivery
if [[ $rc != 0 ]] && contains "$out" 'Private delivery comparison failed'; then
    pass "private-delivery rejects passing reports whose work cannot be attributed"
else
    fail "private-delivery accepted ambiguous work or never checked it" "$out"
fi

# The six isolated worlds share the runner's compiled binaries.
run_journeys prove private-delivery
want_order="private-delivery|orrery_private_delivery private-delivery|orrery_private_delivery private-delivery|untagged"
if [[ $rc == 0 ]] && [[ $(order) == "$want_order" ]] && contains "$out" "TestReportIdentityAndVerdict" &&
    contains "$out" "TestMisattributedWork" && contains "$out" "TestOrdinaryMergeRecoveryChecksAuthorityAndSelection" && contains "$out" "TestOrdinaryMergeWaitsForAdmittedGate"; then
    pass "private-delivery runs the tagged units then one comparison"
else
    fail "unexpected private-delivery coverage or order: $(order)" "$out"
fi
for name in ordinary-delivery ordinary-parsimony ordinary-move ordinary-move-failure ordinary-move-again ordinary-restart; do
    FAKE_FAIL_CASE=$name run_journeys prove private-delivery
    if [[ $rc != 0 ]] && contains "$out" "Report for $name failed"; then
        pass "private-delivery rejects a failing $name report"
    else
        fail "private-delivery accepted a failing $name report" "$out"
    fi
    FAKE_OMIT=$name run_journeys prove private-delivery
    if [[ $rc != 0 ]] && contains "$out" "Journey $name was not selected"; then
        pass "private-delivery detects an omitted $name"
    else
        fail "private-delivery accepted incomplete selection without $name" "$out"
    fi
done
for drop in selected ordinary-move ordinary-move-failure ordinary-parsimony ordinary-delivery ordinary-move-again ordinary-restart; do
    FAKE_DROP=$drop run_journeys prove private-delivery
    if [[ $rc != 0 ]]; then
        pass "private-delivery rejects missing $drop"
    else
        fail "private-delivery accepted missing $drop" "$out"
    fi
done

# A required named focused test that did not run fails the proof, though go test exits 0 and every report is complete.
FAKE_TESTS="TestJourneys TestControlsDecoysProve TestControlsEnvironScan" run_journeys prove runtime
if [ "$rc" -ne 0 ] && contains "$out" "TestRuntimeSelection"; then
    pass "prove runtime fails, naming it, when TestRuntimeSelection did not run"
else
    fail "prove runtime passed or did not name TestRuntimeSelection when it did not run" "$out"
fi
FAKE_TESTS="TestJourneys TestRuntimeSelection" run_journeys prove runtime
if [ "$rc" -ne 0 ]; then
    pass "prove runtime fails when no TestControls test ran"
else
    fail "prove runtime passed with no TestControls test run" "$out"
fi

for drop in selected case controls; do
    FAKE_DROP=$drop run_journeys prove runtime
    if [ "$rc" -ne 0 ]; then
        pass "prove runtime fails without the $drop report"
    else
        fail "prove runtime passed without the $drop report" "$out"
    fi
done

# prove timing runs the gate selection self-test, which checks full and changed selection without a recursive gate.
run_journeys prove timing
if [ "$rc" -eq 0 ] && [ "$cct_runs" -eq 1 ]; then
    pass "prove timing runs scripts/check-changed-test.sh once"
else
    fail "prove timing failed or did not run scripts/check-changed-test.sh once ($cct_runs runs)" "$out"
fi
FAKE_CCT_RC=1 run_journeys prove timing
if [ "$rc" -ne 0 ] && [ "$cct_runs" -eq 1 ]; then
    pass "prove timing fails when scripts/check-changed-test.sh fails"
else
    fail "prove timing passed over a failing or unrun scripts/check-changed-test.sh ($cct_runs runs)" "$out"
fi

if [ "$failures" -ne 0 ]; then
    echo "test-journeys-test: $failures failed" >&2
    exit 1
fi
echo "test-journeys-test: all passed"
