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
(cd "$root/tree" && ORRERY_TEST_CPU_FILE="$record" "$root/tree/scripts/test-deadline.sh" "$root/burn.test" >/dev/null)
check "a binary at the top of the checkout is package ." "$(cut -d' ' -f1 "$record")" "."

# Run a recorded batch against a synthetic host. Fake only the kernel
# readings and go, so the command sees the wrapper's real flags and root.
mkdir -p "$root/bin" "$root/shm" "$root/proc/self" "$root/cg/slice/test"
printf '0::/slice/test\n' >"$root/proc/self/cgroup"
printf 'max\n' >"$root/cg/slice/test/memory.max"
printf 'MemAvailable: 33554432 kB\n' >"$root/proc/meminfo"
sed -e "s|/dev/shm|$root/shm|g" -e "s|/proc/|$root/proc/|g" -e "s|/sys/fs/cgroup|$root/cg|g" \
    "$wrapper" >"$root/batch"
cat >"$root/bin/go" <<'EOF'
#!/bin/sh
printf '%s | %s\n' "${ORRERY_TEST_PG_TMPDIR-unset}" "$*"
exit "${FAKE_EXIT:-0}"
EOF
cat >"$root/bin/stat" <<'EOF'
#!/bin/sh
printf '%s 4096 %s\n' "${TYPE:-tmpfs}" "${BLOCKS:-2097152}"
EOF
printf '#!/bin/sh\necho 64\n' >"$root/bin/nproc"
chmod +x "$root/batch" "$root/bin/"*
batch() {
    env -u GOMAXPROCS -u ORRERY_TEST_PG_TMPDIR GOFLAGS=-trimpath PATH="$root/bin:$PATH" \
        ORRERY_TEST_CPU_FILE="$record" "$@" "$root/batch" go test -timeout=8m -race ./pkg
}

check "64 CPUs share eight packages by eight tests and eight GiB of scratch" "$(batch)" \
    "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
check "explicit scratch and smaller CPU allowance" "$(batch GOMAXPROCS=4 ORRERY_TEST_PG_TMPDIR="$root/explicit")" \
    "$root/explicit | test -p=2 -parallel=2 -timeout=8m -race ./pkg"
check "high core count respects the 400-client cluster" "$(batch GOMAXPROCS=512)" \
    "unset | test -p=23 -parallel=16 -timeout=8m -race ./pkg"
check "explicit Go flags determine scratch demand" "$(batch GOFLAGS='-p=2 -parallel=3' BLOCKS=524288)" \
    "$root/shm | test -timeout=8m -race ./pkg"
check "one package too many for tmpfs" "$(batch GOFLAGS='-p=3 -parallel=3' BLOCKS=524288)" \
    "unset | test -timeout=8m -race ./pkg"
fallback="unset | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
check "non-tmpfs" "$(batch TYPE=ext4)" "$fallback"
check "unavailable filesystem" "$(batch BLOCKS=0)" "$fallback"
printf '%s\n' "$((20 << 30))" >"$root/cg/slice/memory.max"
printf '%s\n' "$((5 << 30))" >"$root/cg/slice/memory.current"
check "ancestor cgroup headroom below demand" "$(batch)" "$fallback"
printf '%s\n' "$((4 << 30))" >"$root/cg/slice/memory.current"
check "sufficient cgroup headroom" "$(batch)" "$root/shm | test -p=8 -parallel=8 -timeout=8m -race ./pkg"
printf 'MemAvailable: 2097152 kB\n' >"$root/proc/meminfo"
check "low host memory" "$(batch)" "$fallback"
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
