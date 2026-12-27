#!/usr/bin/env bash
#
# Tests scripts/test-budget.sh with synthetic records and baselines, so no Go runs: which packages are reported and how
# the line reads, the 15% and 5 cpu-s allowances, past twice the baseline reported with exit 0, a package with no
# baseline, malformed input, --lines writing the printed lines to a file, `update` keeping each package's lowest run, and
# `inputs` and `runs` attributing test runs to the tree they tested. The last cases run `just test-budget-update` itself,
# from this repository's justfile, in a scratch project whose go is a stub: the baseline it writes, what it reports, a
# failing run that leaves the baseline alone, and the inputs of the commit that takes the new baseline.
#
# Usage: scripts/test-budget-test.sh   (exits 0 when every case passes)

set -euo pipefail

budget="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/test-budget.sh"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT

failures=0
check() {
    if [ "$2" = "$3" ]; then
        echo "ok: $1"
    else
        printf 'FAIL: %s:\n got: %s\nwant: %s\n' "$1" "$2" "$3" >&2
        failures=$((failures + 1))
    fi
}

# run NAME RECORD-LINES: checks RECORD-LINES against $root/base.json, setting out (stdout and stderr) and rc.
run() {
    printf '%s' "$2" >"$root/$1.record"
    rc=0
    out=$("$budget" check "$root/$1.record" "$root/base.json" 2>&1) || rc=$?
}

cat >"$root/base.json" <<'EOF'
{
  "internal/store": 160,
  "internal/server": 100,
  "internal/small": 10,
  "internal/tiny": 1,
  "internal/zero": 0,
  "cmd/orreryd": 20.5
}
EOF

run within $'internal/store 170.2\ninternal/server 110\ncmd/orreryd 25.4\n'
check "a run within every budget exits 0" "$rc" 0
check "a run within every budget reports only the count" "$out" "test-budget: cost cmd/orreryd 25.4
test-budget: cost internal/server 110.0
test-budget: cost internal/store 170.2
test-budget: 3 packages checked, none over twice its baseline"

run over $'internal/store 212.3\ninternal/server 99\n'
check "a package over budget does not fail the check" "$rc" 0
check "a package over budget gets one line, baseline and growth rounded" "$out" "test-budget: cost internal/server 99.0
test-budget: cost internal/store 212.3
test-budget: internal/store 212 cpu-s > 160 (+33%)
test-budget: 2 packages checked, none over twice its baseline"

run percent $'internal/server 114.9\ninternal/small 14.9\n'
check "within 15% of a large baseline, or 5 cpu-s of a small one, is within budget" "$out" \
    "test-budget: cost internal/server 114.9
test-budget: cost internal/small 14.9
test-budget: 2 packages checked, none over twice its baseline"

run edges $'internal/server 115.1\ninternal/small 15.1\n'
check "past 15% of a large baseline and past 5 cpu-s of a small one is over budget" "$out" "test-budget: cost internal/server 115.1
test-budget: cost internal/small 15.1
test-budget: internal/server 115 cpu-s > 100 (+15%)
test-budget: internal/small 15 cpu-s > 10 (+51%)
test-budget: 2 packages checked, none over twice its baseline"

run tiny $'internal/tiny 5.9\n'
check "over twice a tiny baseline but within its 5 cpu-s passes unreported" "$rc:$out" \
    "0:test-budget: cost internal/tiny 5.9
test-budget: 1 packages checked, none over twice its baseline"

run double $'internal/store 330\ninternal/server 120\ninternal/zero 6\n'
check "a package over twice its baseline does not fail the check" "$rc" 0
check "each package over twice its baseline is named so" "$out" "test-budget: cost internal/server 120.0
test-budget: cost internal/store 330.0
test-budget: cost internal/zero 6.0
test-budget: internal/server 120 cpu-s > 100 (+20%)
test-budget: internal/store 330 cpu-s > 160 (+106%), over twice its baseline
test-budget: internal/zero 6 cpu-s > 0 (from 0), over twice its baseline
test-budget: 2 of 3 packages over twice their baseline"

run exactly $'internal/store 320\n'
check "exactly twice the baseline does not fail" "$rc:$out" "0:test-budget: cost internal/store 320.0
test-budget: internal/store 320 cpu-s > 160 (+100%)
test-budget: 1 packages checked, none over twice its baseline"

run new $'internal/new 12.4\ninternal/store 150\n'
check "a package with no baseline is reported and does not fail" "$rc:$out" "0:test-budget: cost internal/new 12.4
test-budget: cost internal/store 150.0
test-budget: internal/new 12 cpu-s, no baseline
test-budget: 2 packages checked, none over twice its baseline"

run summed $'internal/store 100\ninternal/store 100\n'
check "a package's lines in one run add up" "$out" "test-budget: cost internal/store 200.0
test-budget: internal/store 200 cpu-s > 160 (+25%)
test-budget: 1 packages checked, none over twice its baseline"

run cost $'internal/store 100.2\ninternal/kinds 3.2\ninternal/store 90.1\n'
check "cost lines" "$out" "test-budget: cost internal/kinds 3.2
test-budget: cost internal/store 190.3
test-budget: internal/kinds 3 cpu-s, no baseline
test-budget: internal/store 190 cpu-s > 160 (+19%)
test-budget: 2 packages checked, none over twice its baseline"

run malformed $'internal/store 100\ninternal/server\ninternal/x 1e3\n'
check "a malformed record exits 1, naming each bad line" "$rc:$out" "1:test-budget: $root/malformed.record:2: not \"<package> <cpu seconds>\": internal/server
test-budget: $root/malformed.record:3: not \"<package> <cpu seconds>\": internal/x 1e3"

printf 'internal/store 100\n' >"$root/ok.record"
for bad in '[1, 2]' '{"internal/store": "160"}' '{"internal/store": -1}' 'not json'; do
    printf '%s\n' "$bad" >"$root/bad.json"
    rc=0
    out=$("$budget" check "$root/ok.record" "$root/bad.json" 2>&1) || rc=$?
    check "a malformed baseline ($bad) exits 1" "$rc:$(tail -n 1 <<<"$out")" \
        "1:test-budget: $root/bad.json is not an object of package to cpu seconds"
done

rc=0
"$budget" check >/dev/null 2>&1 || rc=$?
check "no record is a usage error" "$rc" 1
rc=0
"$budget" check --lines "$root/x.lines" >/dev/null 2>&1 || rc=$?
check "--lines with no record is a usage error" "$rc" 1

# lines NAME RECORD-LINES: checks RECORD-LINES against $root/base.json with --lines, setting out (stdout only), rc and
# written (the lines file).
lines() {
    printf '%s' "$2" >"$root/$1.record"
    printf 'stale\n' >"$root/$1.lines"
    rc=0
    out=$("$budget" check --lines "$root/$1.lines" "$root/$1.record" "$root/base.json" 2>/dev/null) || rc=$?
    written=$(cat "$root/$1.lines")
}

lines lines-pass $'internal/store 212.3\ninternal/new 3\n'
check "--lines prints what check prints and exits 0" "$rc:$out" "0:test-budget: cost internal/new 3.0
test-budget: cost internal/store 212.3
test-budget: internal/new 3 cpu-s, no baseline
test-budget: internal/store 212 cpu-s > 160 (+33%)
test-budget: 2 packages checked, none over twice its baseline"
check "--lines writes the lines printed, replacing the file" "$written" "$out"

lines lines-fail $'internal/store 330\n'
check "--lines exits 0 for a package over twice its baseline" "$rc" 0
check "--lines writes the lines of a failing check" "$written" "test-budget: cost internal/store 330.0
test-budget: internal/store 330 cpu-s > 160 (+106%), over twice its baseline
test-budget: 1 of 1 packages over twice their baseline"

lines lines-malformed $'internal/store\n'
check "--lines keeps exit 1 for a malformed record and writes no line" "$rc:$written" "1:"

printf 'internal/store 150.04\ninternal/server 90\ncmd/orreryd 3\n' >"$root/run1"
printf 'internal/store 140.26\ninternal/server 95\ninternal/server 1\ninternal/new 7.77\n' >"$root/run2"
out=$("$budget" update "$root/updated.json" "$root/run1" "$root/run2")
check "update says what it wrote" "$out" "test-budget: wrote 4 packages to $root/updated.json"
check "update keeps each package's lowest run, to one decimal, sorted" "$(cat "$root/updated.json")" '{
  "cmd/orreryd": 3.0,
  "internal/new": 7.8,
  "internal/server": 90.0,
  "internal/store": 140.3
}'
printf 'internal/store 141\n' >"$root/roundtrip.record"
rc=0
out=$("$budget" check "$root/roundtrip.record" "$root/updated.json" 2>&1) || rc=$?
check "the baseline update writes is one check reads" "$rc:$out" \
    "0:test-budget: cost internal/store 141.0
test-budget: 1 packages checked, none over twice its baseline"
printf 'internal/store 1\n' >"$root/run4"
"$budget" update "$root/one.json" "$root/run4" >/dev/null
check "a baseline of one package is valid JSON" "$(jq -c 'map_values(. + 0)' "$root/one.json" 2>&1)" '{"internal/store":1}'

printf 'oops\n' >"$root/run3"
cp "$root/updated.json" "$root/kept.json"
rc=0
"$budget" update "$root/updated.json" "$root/run1" "$root/run3" >/dev/null 2>&1 || rc=$?
check "update from a malformed record exits 1 and leaves the baseline as it was" \
    "$rc:$(cmp -s "$root/kept.json" "$root/updated.json" && echo same)" "1:same"

# A budget refresh is `just test-budget-update`: it runs the whole suite twice and keeps each package's lower run. The test
# runs that recipe, from this repository's justfile, in a scratch project whose go is a stub on PATH. The stub appends
# the CPU lines each run is set up with, so the baseline, the report and the inputs it names are exact. A run that
# fails stops the refresh and leaves the baseline as it was.
here=$(dirname "$budget")
project="$root/project"
state="$root/state"
mkdir -p "$project/scripts" "$project/testdata" "$project/pkg/sub" "$root/bin" "$state"
cp "$budget" "$here/test-deadline.sh" "$here/coverage.sh" "$project/scripts/"
cp "$here/../justfile" "$project/justfile"
printf '#!/usr/bin/env bash\nexec bash "$@"\n' >"$project/scripts/in-devenv"
chmod +x "$project/scripts/in-devenv"
cat >"$root/bin/go" <<'EOF'
#!/usr/bin/env bash
# A stub go for the budget refresh. `go run` (the reapers) does nothing. Each `go test` counts itself, records its
# arguments, appends the CPU lines its run was set up with to the record test-deadline.sh names, and exits with the
# status it was set up with.
set -u
state=$STUB_STATE
case "${1:-}" in
run) exit 0 ;;
list)
    echo example/internal/integration
    if [[ $2 == ./... ]]; then echo example/pkg; fi ;;
tool) echo 'total: (statements) 90.0%' ;;
test)
    for arg in "$@"; do
        if [[ $arg == -coverprofile=* ]]; then
            printf 'mode: atomic\nexample/pkg/pkg.go:1.1,2.1 1 1\n' >"${arg#*=}"
            mkdir -p "$TMUX_TMPDIR/tmux-$(id -u)"
        fi
    done
    n=$(( $(cat "$state/tests" 2>/dev/null || echo 0) + 1 ))
    echo "$n" >"$state/tests"
    echo "$*" >>"$state/args"
    cat "$state/cpu$n" >>"$ORRERY_TEST_CPU_FILE"
    exit "$(cat "$state/exit$n" 2>/dev/null || echo 0)"
    ;;
*) echo "stub go: unexpected $*" >&2; exit 2 ;;
esac
EOF
chmod +x "$root/bin/go"
printf 'pkg 2.000\npkg/sub 3.000\n' >"$state/cpu1"
printf 'pkg 1.500\npkg/sub 4.000\n' >"$state/cpu2"
printf 'package pkg\n' >"$project/pkg/pkg.go"
printf 'package sub\n' >"$project/pkg/sub/sub.go"
printf '{"pkg": 1}\n' >"$project/testdata/test-budget.json"
printf 'ignored\n' >"$project/.gitignore"
tracked() { git -C "$project" -c user.name=Test -c user.email=test@example.test -c commit.gpgsign=false "$@"; }
tracked init -q
tracked add -A
tracked commit -qm Initial

# The runs test the working tree, so an edit that is not committed is part of their inputs.
printf 'package pkg // edited, not committed\n' >"$project/pkg/pkg.go"
inputs=$("$project/scripts/test-budget.sh" inputs)
recipe() { (cd "$project" && env PATH="$root/bin:$PATH" STUB_STATE="$state" just "$@"); }
rc=0
recipe test-budget-update >"$root/refresh.out" 2>"$root/refresh.err" || rc=$?
check "the refresh recipe exits 0" "$rc" 0
check "the refresh recipe runs go test twice, each over ./... with -race" \
    "$(cat "$state/tests"):$(grep -c -- '-race.*\./\.\.\.$' "$state/args")" "2:2"
check "the refresh recipe says what it wrote and what its two runs tested" "$(cat "$root/refresh.out")" \
    "test-budget: wrote 2 packages to testdata/test-budget.json
test-budget: 2 test runs, 4 package binaries, on inputs $inputs"
check "the baseline is the lower of the two runs, per package" \
    "$(jq -c 'map_values(. + 0)' "$project/testdata/test-budget.json")" '{"pkg":1.5,"pkg/sub":3}'
before="$(git -C "$project" status --porcelain):$(git -C "$project" count-objects)"
"$project/scripts/test-budget.sh" inputs >/dev/null
check "naming the inputs changes neither the index nor the repository" \
    "$(git -C "$project" status --porcelain):$(git -C "$project" count-objects)" "$before"
printf 'noise\n' >"$project/ignored"
tracked add -A
tracked commit -qm "Refresh the baseline"
check "the commit that takes the new baseline has the inputs that were tested" \
    "$("$project/scripts/test-budget.sh" inputs HEAD)" "$inputs"
earlier=$("$project/scripts/test-budget.sh" inputs HEAD~1)
check "the commit before it has others" "$([ -n "$earlier" ] && [ "$earlier" != "$inputs" ] && echo others)" others

# A run that fails stops the refresh before the baseline is written.
cp "$project/testdata/test-budget.json" "$root/kept.json"
rm -f "$state/tests" "$state/args"
echo 1 >"$state/exit2"
rc=0
recipe test-budget-update >/dev/null 2>"$root/fail.err" || rc=$?
check "a run that fails exits with its status and leaves the baseline as it was" \
    "$rc:$(cmp -s "$root/kept.json" "$project/testdata/test-budget.json" && echo same)" "1:same"
check "a run that fails is named, and the baseline is said to be unchanged" \
    "$(grep -c -F 'test-budget-update: run 2 failed (exit 1); testdata/test-budget.json is unchanged' "$root/fail.err")" 1
rm -f "$state/exit2"

# An edit during the runs leaves them attributed to no inputs.
printf 'a new file\n' >"$project/pkg/fixture"
check "an edit during the runs leaves them attributed to no inputs" \
    "$("$project/scripts/test-budget.sh" runs "$inputs" "$state/cpu1")" \
    "test-budget: 1 test run, 2 package binaries, on inputs that changed meanwhile"

# Local coverage is a single invocation. Hosted jobs run separate shards and combine their records.
printf 'coverage*.out\ntest-artifacts/\n' >>"$project/.gitignore"
rm -f "$state/tests" "$state/args"
inputs=$("$project/scripts/test-budget.sh" inputs)
recipe cover >"$root/cover.out"
summary="test-budget: 1 test run, 2 package binaries, on inputs $inputs"
check "cover reports the run and its inputs on screen and in the final report" \
    "$(grep -Fxc "$summary" "$root/cover.out"):$(grep -Fxc "$summary" "$project/test-artifacts/test-budget.lines")" "1:1"

# Each shard uses a separate checkout. Preserve its input and CPU files as the artifact upload does.
mkdir "$root/shards"
printf 'pkg 2.000\n' >"$state/cpu3"
printf 'pkg 3.000\n' >"$state/cpu4"
cp "$state/cpu1" "$state/cpu5"
for i in 1 2 3 4; do
    (cd "$project" && env PATH="$root/bin:$PATH" STUB_STATE="$state" scripts/coverage.sh shard "part-$i" fake ./pkg)
    cp "$project/test-artifacts/ci/part-$i".* "$root/shards/"
done
check "each shard identifies the inputs it tested" "$(cat "$root/shards"/*.inputs | sort | uniq -c | xargs)" "4 $inputs"
check "the hosted calls retain separate CPU records" \
    "$("$project/scripts/test-budget.sh" runs "$inputs" "$root/shards"/*.record)" \
    "test-budget: 4 test runs, 6 package binaries, on inputs $inputs"

if [ "$failures" -ne 0 ]; then
    echo "test-budget-test: $failures failed" >&2
    exit 1
fi
echo "test-budget-test: all passed"
