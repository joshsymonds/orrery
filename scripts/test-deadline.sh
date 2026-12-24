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
# execs go test. The -exec calls measure only the individual test binaries.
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
    local dir=/dev/shm type block free stats available key value unit group file limit current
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
    available=0
    while read -r key value unit; do
        if [[ $key == MemAvailable: && $value =~ ^[0-9]+$ && $unit == kB ]]; then
            available=$((value * 1024))
            break
        fi
    done 2>/dev/null </proc/meminfo
    (( available / (2 * gib) >= packages )) || return 0

    # tmpfs pages are charged to the process's cgroup. An unlimited
    # child can still be under a tighter slice or container limit.
    reason=cgroup
    local root=/sys/fs/cgroup
    read -r group 2>/dev/null </proc/self/cgroup || return 0
    [[ $group == 0::/* && $group != *../* ]] || return 0
    group="$root${group#0::}"
    group=${group%/}
    while [[ -d $group ]]; do
        for file in memory.max memory.high; do
            [[ -e $group/$file ]] || continue
            reason=$file
            read -r limit 2>/dev/null <"$group/$file" || return 0
            [[ $limit != max ]] || continue
            read -r current 2>/dev/null <"$group/memory.current" || return 0
            [[ $limit =~ ^[0-9]+$ && $current =~ ^[0-9]+$ ]] || return 0
            (( (limit - current) / (2 * gib) >= packages )) || return 0
        done
        reason=cgroup
        if [[ $group == "$root" ]]; then
            reason=tmpfs
            export ORRERY_TEST_PG_TMPDIR="$dir"
            return 0
        fi
        group=${group%/*}
    done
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
            # Hosted runners otherwise serialize hundreds of mostly waiting
            # integration tests in pairs, exhausting the 8m package guard.
            if [[ ${GITHUB_ACTIONS:-} == true ]] && (( parallel < 4 )); then
                parallel=4
            fi
            parallel=$(pgtest_parallelism "$parallel") || exit 1
        fi
        defaults+=("-parallel=$parallel")
    fi
    select_pg_scratch "$packages"
    printf 'go test -p=%q -parallel=%q pg_scratch=%q reason=%s\n' \
        "$packages" "$parallel" "${ORRERY_TEST_PG_TMPDIR:-/tmp}" "$reason" >&2
    exec go test "${defaults[@]}" "$@"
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
