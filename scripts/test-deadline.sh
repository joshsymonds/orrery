#!/usr/bin/env bash
# go test -exec program: runs a test binary with the arguments go test gives it. No test run has a wall-clock deadline;
# the hang guard is go test's own -timeout, which the recipes set.
#
# With $ORRERY_TEST_CPU_FILE set, it also appends one line to that file once the binary ends: the package, as the
# binary's directory relative to the top of this checkout (go test runs each binary in its package's directory), and
# the user+sys CPU seconds the binary and the children it waited for used, "internal/store 158.420".
# scripts/test-budget.sh compares those lines with the baseline. The time is this shell's children's time, so nothing
# before the binary starts a process.
#
# The checks use this script twice. The outer call sizes the batch and
# runs go test. The -exec calls measure only the individual test binaries.
# Usage: scripts/test-deadline.sh go test -exec "$PWD/scripts/test-deadline.sh" ...
set -u
bin="$1"
shift
if [ -z "${ORRERY_TEST_CPU_FILE:-}" ]; then
    exec "$bin" "$@"
fi

# Select scratch once before go test, outside the measured binaries. One
# cluster per package. Budget a GiB each for WAL (256 MiB checkpoint target,
# which can overshoot), templates and ~16 MiB per controller clone. Leave
# at least as much memory for race binaries, backends and builds. This is
# an estimate, not a reservation. On missing readings keep pgtest's /tmp.
select_pg_scratch() {
    local dir=/dev/shm type block free stats
    reason=explicit
    [[ -z ${ORRERY_TEST_PG_TMPDIR:-} ]] || return 0
    reason=filesystem
    [[ -d $dir && -w $dir && -x $dir ]] || return 0
    reason=packages
    [[ $1 =~ ^[1-9][0-9]*$ ]] || return 0
    local packages=$1 gib=$((1 << 30))
    reason=filesystem
    stats=$(stat -f -c '%T %S %a' -- "$dir" 2>/dev/null) || return 0
    read -r type block free <<<"$stats"
    [[ $type == tmpfs && $block =~ ^[0-9]+$ && $free =~ ^[0-9]+$ ]] || return 0
    reason=space
    (( block * free / gib >= packages )) || return 0
    reason=MemAvailable
    [[ $available != unknown ]] || return 0
    (( available / 2048 >= packages )) || return 0
    reason=$constraint
    [[ $headroom != unknown ]] || return 0
    [[ $headroom == unlimited ]] || (( headroom / 2048 >= packages )) || return 0
    reason=tmpfs
    export ORRERY_TEST_PG_TMPDIR="$dir"
}

# Report memory even when an override or the filesystem decides scratch.
# tmpfs is charged to the cgroup. Find the tightest visible ancestor limit.
memory_headroom() {
    local key value unit group file limit current remaining minimum='' tightest=''
    available=unknown
    while read -r key value unit; do
        if [[ $key == MemAvailable: && $value =~ ^[0-9]+$ && $unit == kB ]]; then
            available=$((value / 1024))
            break
        fi
    done 2>/dev/null </proc/meminfo

    headroom=unknown
    constraint=cgroup
    local root=/sys/fs/cgroup
    read -r group 2>/dev/null </proc/self/cgroup || return 0
    [[ $group == 0::/* && $group != *../* ]] || return 0
    group="$root${group#0::}"
    group=${group%/}
    while [[ -d $group ]]; do
        for file in memory.max memory.high; do
            [[ -e $group/$file ]] || continue
            constraint=$file
            read -r limit 2>/dev/null <"$group/$file" || return 0
            [[ $limit != max ]] || continue
            read -r current 2>/dev/null <"$group/memory.current" || return 0
            [[ $limit =~ ^[0-9]+$ && $current =~ ^[0-9]+$ ]] || return 0
            remaining=$(((limit - current) / 1048576))
            if [[ -z $minimum ]] || (( remaining < minimum )); then
                minimum=$remaining
                tightest=$file
            fi
        done
        constraint=cgroup
        if [[ $group == "$root" ]]; then
            headroom=${minimum:-unlimited}
            constraint=${tightest:-cgroup}
            return 0
        fi
        group=${group%/*}
    done
}

# Linux PSI "some" totals count microseconds with at least one stalled task.
pressure() {
    local resource kind values
    for resource in cpu io memory; do
        if read -r kind values 2>/dev/null <"/proc/pressure/$resource" &&
            [[ $kind == some && $values =~ total=([0-9]+)$ ]]; then
            totals[$resource]=${BASH_REMATCH[1]}
        else
            totals[$resource]=unknown
        fi
    done
}

# Repeat Go's failure headers after large stack dumps, where a bounded
# receipt still has room. The original report stays on stdout.
report_tests() {
    local root="${BASH_SOURCE[0]%/*}/.." module budget
    module=$(awk '$1 == "module" {print $2; exit}' "$root/go.mod" 2>/dev/null)
    budget=$(jq -r 'to_entries[] | "\(.key) \(.value)"' "$root/testdata/test-budget.json" 2>/dev/null)
    LC_ALL=C awk -v module="$module/" -v budget="$budget" -v prior="$prior" '
        function timing(label, name, wall, p) {
            p = index(name, module) == 1 ? substr(name, length(module)+1) : name
            printf "%s %s wall=%s cpu_s=%s baseline_cpu_s=%s\n", label, p, wall,
                (p in cpu ? cpu[p] : "unknown"), (p in base ? base[p] : "unknown") > "/dev/stderr"
        }
        { print; fflush() }
        /^panic: test timed out after / || /^[[:space:]]*--- FAIL: / { detail = detail $0 "\n" }
        /^[[:space:]]*running tests:$/ { running = 1; detail = detail $0 "\n"; next }
        running && /^\t/ { detail = detail $0 "\n"; next }
        { running = 0 }
        /^ok[[:space:]]+/ && $3 ~ /^[0-9.]+s$/ && $3 + 0 > elapsed + 0 { peer = $2; elapsed = $3 }
        /^FAIL\t/ {
            failed[$2] = $3 ~ /^[0-9.]+s$/ ? $3 : "unknown"
            headers[$2] = detail
            detail = ""
        }
        END {
            if (!length(failed)) exit
            split(budget, lines, "\n")
            for (i in lines) if (split(lines[i], f) == 2) base[f[1]] = f[2]
            while ((getline < ENVIRON["ORRERY_TEST_CPU_FILE"]) > 0)
                if (++row > prior) cpu[$1] = $2
            if (peer) timing("slowest pass", peer, elapsed)
            for (p in failed) {
                timing("FAIL", p, failed[p])
                printf "%s", headers[p] > "/dev/stderr"
            }
        }'
}

# Apply GOFLAGS first, then argv. Keep the original words for go test.
read_parallelism() {
    local arg value
    while (( $# )); do
        arg=$1
        shift
        case $arg in
            -args|--args|--) break ;;
            -p|--p|-parallel|--parallel|-test.parallel|--test.parallel)
                value=${1:-}
                if (( $# )); then shift; fi ;;
            -p=*|--p=*|-parallel=*|--parallel=*|-test.parallel=*|--test.parallel=*)
                value=${arg#*=} ;;
            *) continue ;;
        esac
        case ${arg%%=*} in
            -p|--p) packages=$value ;;
            *) parallel=$value ;;
        esac
    done
}

# Split CPUs across package and in-package parallelism. Share the
# per-cluster connection budget with the Nix package checks.
if [[ $bin == go && ${1:-} == test ]]; then
    shift
    # Avoid a one-second exit delay for each race-instrumented binary and helper.
    export GORACE="${GORACE-atexit_sleep_ms=0}"
    cpus=${GOMAXPROCS:-}
    [[ $cpus =~ ^[1-9][0-9]*$ ]] || cpus=$(nproc) || cpus=1
    slots=$(awk -v n="$cpus" 'BEGIN { s=int(sqrt(n)); print s+(s*s<n) }') || exit 1
    # Standalone copies in projects without pgtest have no clusters to size or reap.
    helper="${BASH_SOURCE[0]%/*}/../internal/store/pgtest/scratch.sh"
    if [[ -f $helper ]]; then
        source "$helper"
        reap_pg_scratch "${ORRERY_TEST_PG_TMPDIR:-/dev/shm}"
    fi
    unset packages parallel
    read -r -a flags <<<"${GOFLAGS:-}"
    read_parallelism "${flags[@]}" "$@"
    defaults=()
    if [[ ! -v packages ]]; then
        packages=$slots
        defaults+=("-p=$packages")
    fi
    if [[ ! -v parallel ]]; then
        parallel=$slots
        if [[ -f $helper ]]; then
            parallel=$(pgtest_parallelism "$slots") || exit 1
        fi
        defaults+=("-parallel=$parallel")
    fi
    memory_headroom
    select_pg_scratch "$packages"
    printf -v settings 'go test -p=%q -parallel=%q pg_scratch=%q reason=%s' \
        "$packages" "$parallel" "${ORRERY_TEST_PG_TMPDIR:-/tmp}" "$reason"
    printf '%s\n' "$settings" >&2
    # Several batches can append to the same CPU record.
    prior=$(wc -l 2>/dev/null <"$ORRERY_TEST_CPU_FILE") || prior=0
    declare -A totals start
    started=${EPOCHREALTIME//[!0-9]/}
    pressure
    for resource in cpu io memory; do start[$resource]=${totals[$resource]}; done
    go test "${defaults[@]}" "$@" | report_tests
    status=("${PIPESTATUS[@]}")
    if (( status[0] != 0 )); then
        pressure
        printf '%s MemAvailable_MiB=%s cgroup_headroom_MiB=%s\n' "$settings" "$available" "$headroom" >&2
        printf 'host PSI some_us over %dms' "$(((${EPOCHREALTIME//[!0-9]/} - started) / 1000))" >&2
        for resource in cpu io memory; do
            delta=unknown
            if [[ ${start[$resource]} != unknown && ${totals[$resource]} != unknown ]]; then
                delta=$((totals[$resource] - start[$resource]))
            fi
            printf ' %s=%s' "$resource" "$delta" >&2
        done
        echo >&2
        exit "${status[0]}"
    fi
    exit "${status[1]}"
fi

# The binary runs in the foreground, a child of this shell, so it keeps the signal dispositions go test gave it (a
# background command would ignore SIGINT, and pass that on to the processes its tests start) and gets what is sent to
# go test's process group, an interrupt or timeout's TERM, itself.
rc=0
"$bin" "$@" || rc=$?

# times prints the shell's own user and sys time, then its children's, each as <minutes>m<seconds>.<millis>s; the
# decimal point follows the locale, so only digits are kept.
scratch="$ORRERY_TEST_CPU_FILE.$$"
times >"$scratch"
{
    read -r _
    read -r user sys
} <"$scratch"
rm -f "$scratch"
millis() {
    local minutes="${1%%m*}" rest="${1#*m}"
    rest="${rest%s}"
    echo $((10#$minutes * 60000 + 10#${rest//[!0-9]/}))
}
cpu=$(($(millis "$user") + $(millis "$sys")))
root="${0%/scripts/*}"
pkg="${PWD#"$root"/}"
[ "$PWD" != "$root" ] || pkg="."
printf '%s %d.%03d\n' "$pkg" $((cpu / 1000)) $((cpu % 1000)) >>"$ORRERY_TEST_CPU_FILE"
exit "$rc"
