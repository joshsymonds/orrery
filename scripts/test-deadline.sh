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
# Recorded gates use this script twice. The outer call sizes the batch and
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
    local dir=/dev/shm type block free stats available key value unit group limit current
    [[ -z ${ORRERY_TEST_PG_TMPDIR:-} && -d $dir && -w $dir && -x $dir ]] || return 0
    [[ $1 =~ ^[1-9][0-9]*$ ]] || return 0
    local packages=$1 gib=$((1 << 30))
    stats=$(stat -f -c '%T %S %a' -- "$dir" 2>/dev/null) || return 0
    read -r type block free <<<"$stats"
    [[ $type == tmpfs ]] && (( block * free / gib >= packages )) || return 0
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
    local root=/sys/fs/cgroup
    read -r group 2>/dev/null </proc/self/cgroup || return 0
    [[ $group == 0::/* && $group != *../* ]] || return 0
    group="$root${group#0::}"
    group=${group%/}
    while [[ -d $group ]]; do
        if [[ -e $group/memory.max ]]; then
            read -r limit <"$group/memory.max" || return 0
            if [[ $limit != max ]]; then
                read -r current <"$group/memory.current" || return 0
                [[ $limit =~ ^[0-9]+$ && $current =~ ^[0-9]+$ ]] || return 0
                (( (limit - current) / (2 * gib) >= packages )) || return 0
            fi
        fi
        if [[ $group == "$root" ]]; then
            export ORRERY_TEST_PG_TMPDIR="$dir"
            return 0
        fi
        group=${group%/*}
    done
}

# Go defaults both package and in-package parallelism to the CPU count.
# Split it across the two dimensions instead of squaring it. Within one
# 400-client server allow two fully open stores (12 connections each)
# and one admin connection per test. Preserve explicit Go settings.
if [[ $bin == go && ${1:-} == test ]]; then
    shift
    cpus=${GOMAXPROCS:-}
    [[ $cpus =~ ^[1-9][0-9]*$ ]] || cpus=$(nproc) || cpus=1
    slots=$(awk -v n="$cpus" 'BEGIN { s=int(sqrt(n)); print s+(s*s<n) }') || exit 1
    parallel=$((400 / (2 * 12 + 1)))
    if (( slots < parallel )); then parallel=$slots; fi
    defaults=()
    packages=$slots
    if [[ " ${GOFLAGS:-} " =~ [[:space:]]--?p=([^[:space:]]+) ]]; then
        packages=${BASH_REMATCH[1]}
    else
        defaults+=("-p=$slots")
    fi
    if [[ ! " ${GOFLAGS:-} " =~ [[:space:]]--?(test\.)?parallel= ]]; then
        defaults+=("-parallel=$parallel")
    fi
    select_pg_scratch "$packages"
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
