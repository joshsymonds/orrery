#!/usr/bin/env bash
#
# Tests scripts/test-deadline.sh with a fake test binary that prints its arguments, so no Go builds: the arguments pass
# through as given, and an ORRERY_TEST_DEADLINE left in the environment adds nothing. With $ORRERY_TEST_CPU_FILE set,
# a copy of the script at the top of a fake checkout appends one line per run, the package directory and CPU seconds,
# and keeps the binary's exit status and output.
#
# Usage: scripts/test-deadline-test.sh   (exits 0 when every case passes)

set -euo pipefail

wrapper="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/test-deadline.sh"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
printf '#!/bin/sh\nprintf "%%s\\n" "$@"\n' >"$root/fake.test"
chmod +x "$root/fake.test"

failures=0
check() {
    if [ "$2" = "$3" ]; then
        echo "ok: $1"
    else
        echo "FAIL: $1: got '$2', want '$3'" >&2
        failures=$((failures + 1))
    fi
}

out=$(env -u ORRERY_TEST_CPU_FILE "$wrapper" "$root/fake.test" -test.timeout=1h0m0s "-test.run=^TestA b$" "y z")
check "the arguments pass as given, as words" "$(tr '\n' '|' <<<"$out")" '-test.timeout=1h0m0s|-test.run=^TestA b$|y z|'

out=$(env -u ORRERY_TEST_CPU_FILE ORRERY_TEST_DEADLINE=1 "$wrapper" "$root/fake.test" -x)
check "a deadline in the environment adds no -test.timeout" "$(tr '\n' '|' <<<"$out")" "-x|"

# The fake checkout: the script under scripts/, a package directory to run in, and a binary that burns CPU in a child
# it waits for, prints its arguments and exits with $FAKE_EXIT.
mkdir -p "$root/tree/scripts" "$root/tree/internal/fake"
cp "$wrapper" "$root/tree/scripts/test-deadline.sh"
cat >"$root/burn.test" <<'EOF'
#!/usr/bin/env bash
bash -c 'i=0; while [ "$i" -lt 300000 ]; do i=$((i + 1)); done'
printf '%s\n' "$@"
exit "${FAKE_EXIT:-0}"
EOF
chmod +x "$root/burn.test"
record="$root/cpu.record"

rc=0
out=$(cd "$root/tree/internal/fake" && FAKE_EXIT=0 ORRERY_TEST_CPU_FILE="$record" \
    "$root/tree/scripts/test-deadline.sh" "$root/burn.test" -x "y z") || rc=$?
check "a recorded run passes the arguments as given" "$rc:$(tr '\n' '|' <<<"$out")" "0:-x|y z|"
line=$(cat "$record")
check "a recorded run appends its package and CPU seconds" "${line%% *}:$(grep -cE '^internal/fake [0-9]+\.[0-9]{3}$' "$record")" \
    "internal/fake:1"
cpu=${line#* }
cpu_ms=$((10#${cpu//./}))
if [ "$cpu_ms" -ge 100 ]; then
    check "the CPU seconds count the child the binary waited for" ok ok
else
    check "the CPU seconds count the child the binary waited for" "$cpu" "at least 0.100"
fi
check "a recorded run leaves no scratch file" "$(find "$root" -maxdepth 1 -name 'cpu.record.*' | wc -l)" 0

rc=0
out=$(cd "$root/tree/internal/fake" && FAKE_EXIT=3 ORRERY_TEST_CPU_FILE="$record" \
    "$root/tree/scripts/test-deadline.sh" "$root/burn.test" -x) || rc=$?
check "a recorded run exits with the binary's status" "$rc" 3
check "a failed recorded run passes its output on" "$(tr '\n' '|' <<<"$out")" "-x|"
check "a failed run is recorded too, after the first" "$(cut -d' ' -f1 "$record" | tr '\n' '|')" "internal/fake|internal/fake|"

: >"$record"
(cd "$root/tree" && ORRERY_TEST_CPU_FILE="$record" "$root/tree/scripts/test-deadline.sh" "$root/burn.test" >/dev/null 2>"$root/stderr")
check "inner binary has no launcher diagnostic" "$(cat "$root/stderr")" ""
check "a binary at the top of the checkout is package ." "$(cut -d' ' -f1 "$record")" "."

# Run a recorded batch against a synthetic host. Fake only the kernel
# readings and go, so the command sees the wrapper's real flags and root.
mkdir -p "$root/proc/pressure" "$root/tree/testdata"
echo "module example.test/project" >"$root/tree/go.mod"
printf '{"internal/fake": 2.5, "internal/peer": 4.5}\n' >"$root/tree/testdata/test-budget.json"
mkdir -p "$root/bin" "$root/shm" "$root/proc/self" "$root/cg/slice/test"
printf '0::/slice/test\n' >"$root/proc/self/cgroup"
printf 'max\n' >"$root/cg/slice/test/memory.max"
printf 'MemAvailable: 33554432 kB\n' >"$root/proc/meminfo"
sed -e "s|/dev/shm|$root/shm|g" -e "s|/proc/|$root/proc/|g" -e "s|/sys/fs/cgroup|$root/cg|g" \
    "$wrapper" >"$root/tree/scripts/batch"
mkdir -p "$root/tree/internal/store/pgtest"
helper="${wrapper%/scripts/*}/internal/store/pgtest/scratch.sh"
source "$helper"
check "a small package build stays within its core allocation" "$(pgtest_parallelism 4)" 4
check "large package builds stay within the fixture budget" "$(pgtest_parallelism 64)" 16
cat >"$root/bin/go" <<'EOF'
#!/bin/sh
printf '%s | %s\n' "${ORRERY_TEST_PG_TMPDIR-unset}" "$*"
if [ -n "${FAKE_PROC:-}" ]; then
    printf 'some avg10=0 total=12500\n' >"$FAKE_PROC/proc/pressure/cpu"
    printf 'internal/peer 4.000\ninternal/fake 5.000\n' >>"$ORRERY_TEST_CPU_FILE"
    printf 'ok  \texample.test/project/internal/peer\t120.0s\n'
    if [ -z "${ORRERY_TEST_PG_TMPDIR:-}" ]; then
        printf 'panic: test timed out after 8m0s\n\trunning tests:\n\t\tTestLoad (1m0s)\n\t\tTestLoad/a (30s)\n\n'
        printf '%070000d\n' 0
    else
        printf '%s\n' '--- FAIL: TestResult (0.01s)' '    got 0, want 1'
    fi
    printf 'FAIL\texample.test/project/internal/fake\t480.1s\nFAIL\texample.test/project/internal/other [build failed]\nFAIL\n'
fi
exit "${FAKE_EXIT:-0}"
EOF
export REAL_STAT
REAL_STAT=$(command -v stat)
cat >"$root/bin/stat" <<'EOF'
#!/bin/sh
if [ "$1" != -f ]; then exec "$REAL_STAT" "$@"; fi
if [ -d "${STALE:-}" ]; then exit 1; fi
printf '%s 4096 %s\n' "${TYPE:-tmpfs}" "${BLOCKS:-2097152}"
EOF
printf '#!/bin/sh\necho 64\n' >"$root/bin/nproc"
chmod +x "$root/tree/scripts/batch" "$root/bin/"*
launch() {
    local settings=()
    while [[ $1 == *=* && $1 != -* ]]; do
        settings+=("$1")
        shift
    done
    env -u GOMAXPROCS -u ORRERY_TEST_PG_TMPDIR GOFLAGS=-trimpath PATH="$root/bin:$PATH" \
        ORRERY_TEST_CPU_FILE="$record" "${settings[@]}" "$root/tree/scripts/batch" go test "$@" 2>"$root/stderr"
}
batch() {
    launch "$@" -timeout=8m -race ./pkg
}
diagnostic() {
    check "$1" "$(cat "$root/stderr")" "go test -p=$2 -parallel=$3 pg_scratch=$4 reason=$5"
}

# The check-changed fixture copies just the launcher.
check "standalone launcher preserves explicit scratch and sizes the fixture" \
    "$(batch GOMAXPROCS=4 ORRERY_TEST_PG_TMPDIR="$root/fixture")" \
    "$root/fixture | test -p=2 -parallel=2 -timeout=8m -race ./pkg"
cp "$helper" "$root/tree/internal/store/pgtest/"

check "64 CPUs share eight packages by eight tests and eight GiB of scratch" "$(batch)" \
    "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
diagnostic "one choice on stderr" 8 8 "$root/shm" tmpfs
# Everything below lives under the fake host, including the symlink targets.
mark() {
    mkdir -m 700 "$1"
    printf 'orrery-pgtest-v1 %s\n' "${1##*/}" >"$1/.pgtest"
    chmod 600 "$1/.pgtest"
    mkdir "$1/data"
}
for name in dead0000 locked00 alive000 badpid00 badmark0 public00; do
    mark "$root/shm/orrery-test.$name"
done
mkdir -m 700 "$root/shm/orrery-test.unmarked"
mark "$root/orrery-test.symlink0"
ln -s "$root/orrery-test.symlink0" "$root/shm/orrery-test.symlink0"
chmod 755 "$root/shm/orrery-test.public00"
printf 'wrong\n' >"$root/shm/orrery-test.badmark0/.pgtest"
printf 'unknown\n' >"$root/shm/orrery-test.badpid00/data/postmaster.pid"
printf '%s\n' "$$" >"$root/shm/orrery-test.alive000/data/postmaster.pid"
stale="$root/shm/orrery-test.dead0000"
# This child has exited and been waited for.
true &
dead=$!
wait "$dead"
printf '%s\n' "$dead" >"$stale/data/postmaster.pid"
exec 7<"$root/shm/orrery-test.locked00"
flock 7
check "reap before measuring free space" "$(batch STALE="$stale")" \
    "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
check "dead cluster removed" "$([[ ! -e $stale ]] && echo yes)" yes
for name in locked00 alive000 badpid00 badmark0 public00 unmarked symlink0; do
    check "preserve $name" "$([[ -d $root/shm/orrery-test.$name ]] && echo yes)" yes
done
exec 7<&-
mkdir "$root/explicit"
mark "$root/explicit/orrery-test.explicit"
check "explicit scratch and smaller CPU allowance" "$(batch GOMAXPROCS=4 ORRERY_TEST_PG_TMPDIR="$root/explicit")" \
    "$root/explicit | test -p=2 -parallel=2 -timeout=8m -race ./pkg"
diagnostic "explicit choice" 2 2 "$root/explicit" explicit
check "reap explicit scratch" "$([[ ! -e $root/explicit/orrery-test.explicit ]] && echo yes)" yes
check "high core count respects the 400-client cluster" "$(batch GOMAXPROCS=512)" \
    "unset | test -p=23 -parallel=16 -timeout=8m -race ./pkg"
check "explicit Go flags determine scratch demand" "$(batch GOFLAGS='-p=2 -parallel=3' BLOCKS=524288)" \
    "$root/shm | test -timeout=8m -race ./pkg"
diagnostic "flags from environment" 2 3 "$root/shm" tmpfs
check "argv wins over GOFLAGS for scratch" "$(launch GOFLAGS=-p=8 BLOCKS=524288 -p 2 --test.parallel=4 ./pkg)" \
    "$root/shm | test -p 2 --test.parallel=4 ./pkg"
diagnostic "effective argv settings" 2 4 "$root/shm" tmpfs
check "no duplicate default with explicit package count" "$(launch --p=3 ./pkg)" \
    "$root/shm | test -parallel=8 --p=3 ./pkg"
check "last flag wins before test arguments" "$(launch -parallel 5 -p=7 -p=2 ./pkg -args -p=9)" \
    "$root/shm | test -parallel 5 -p=7 -p=2 ./pkg -args -p=9"
diagnostic "ignore binary arguments" 2 5 "$root/shm" tmpfs
check "pass through binary flags" "$(launch ./pkg -- -p=1 -parallel=1)" \
    "$root/shm | test -p=8 -parallel=8 ./pkg -- -p=1 -parallel=1"
check "one package too many for tmpfs" "$(batch GOFLAGS='-p=3 -parallel=3' BLOCKS=524288)" \
    "unset | test -timeout=8m -race ./pkg"
diagnostic "space fallback" 3 3 /tmp space
fallback="unset | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
check "non-tmpfs" "$(batch TYPE=ext4)" "$fallback"
diagnostic "filesystem fallback" 8 8 /tmp filesystem
check "unavailable filesystem" "$(batch BLOCKS=0)" "$fallback"
printf '%s\n' "$((20 << 30))" >"$root/cg/slice/memory.max"
printf '%s\n' "$((5 << 30))" >"$root/cg/slice/memory.current"
check "ancestor cgroup headroom below demand" "$(batch)" "$fallback"
diagnostic "hard limit" 8 8 /tmp memory.max
failed_run() {
    printf 'some avg10=0 total=10000\n' >"$root/proc/pressure/cpu"
    local rc=0
    printf 'internal/other 1.000\n' >"$root/failure.record"
    batch FAKE_PROC="$root" FAKE_EXIT=17 ORRERY_TEST_CPU_FILE="$root/failure.record" >"$root/stdout" || rc=$?
    check "no stale CPU from previous batch" "$(grep -c 'internal/other wall=unknown cpu_s=unknown' "$root/stderr")" 1
    check "other package timing" "$(grep -c 'internal/peer wall=120.0s cpu_s=4.000 baseline_cpu_s=4.5' "$root/stderr")" 1
    check "failed batch exit" "$rc" 17
    check "host pressure during batch" "$(grep -c 'cpu=2500 io=unknown memory=unknown' "$root/stderr")" 1
    check "CPU time against recorded baseline" "$(grep -c 'internal/fake .*cpu_s=5.000 baseline_cpu_s=2.5' "$root/stderr")" 1
}
failed_run
check "constrained memory" "$(grep -c 'MemAvailable_MiB=32768 cgroup_headroom_MiB=15360' "$root/stderr")" 1
check "timeout names survive a long stack dump" "$(grep -c 'TestLoad' "$root/stderr")" 2
check "original stack dump preserved" "$(grep -c '^000000' "$root/stdout")" 1
printf '%s\n' "$((4 << 30))" >"$root/cg/slice/memory.current"
check "sufficient cgroup headroom" "$(batch)" "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
failed_run
check "healthy memory" "$(grep -c 'MemAvailable_MiB=32768 cgroup_headroom_MiB=16384' "$root/stderr")" 1
check "assertion keeps its evidence" "$(grep -c 'got 0, want 1' "$root/stdout")" 1
check "failed test named" "$(grep -c 'FAIL: TestResult' "$root/stderr")" 1
check "no spurious timeout" "$(grep -c 'timed out' "$root/stderr")" 0
printf '%s\n' "$((19 << 30))" >"$root/cg/slice/memory.high"
check "ancestor high below demand" "$(batch)" "$fallback"
diagnostic "throttle limit" 8 8 /tmp memory.high
printf 'invalid\n' >"$root/cg/slice/memory.high"
check "unknown high" "$(batch)" "$fallback"
printf 'max\n' >"$root/cg/slice/memory.high"
check "unlimited high" "$(batch)" "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
printf 'MemAvailable: 2097152 kB\n' >"$root/proc/meminfo"
check "low host memory" "$(batch)" "$fallback"
diagnostic "host fallback" 8 8 /tmp MemAvailable
printf 'unknown\n' >"$root/proc/meminfo"
check "unknown host memory" "$(batch)" "$fallback"
rc=0
batch FAKE_EXIT=17 >/dev/null || rc=$?
check "the batch preserves go test failure" "$rc" 17
check "only test binaries contribute to the CPU record" "$(wc -l <"$record")" 1

if [ "$failures" -ne 0 ]; then
    echo "test-deadline-test: $failures failed" >&2
    exit 1
fi
echo "test-deadline-test: all passed"
