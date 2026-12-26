#!/usr/bin/env bash
# Local and hosted tests use identical instrumentation, timeouts, CPU accounting and leak checks.
set -euo pipefail
mode=${1:-all}

report() {
    local artifacts="$PWD/test-artifacts"
    local record="$artifacts/test-budget.record"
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
}

if [[ $mode == merge ]]; then
    scripts/ci-shards.py merge "$2"
    report
    exit 0
fi

dir=$(mktemp -d /var/tmp/orrery-tmux.XXXXXX)
export ORRERY_TEST_HOLDER_DIR="$dir"
trap 'rm -rf "$dir"' EXIT
# The run has no wall-clock budget: a slow run on a loaded machine is not a failing one. -timeout=8m is a hang guard
# only: the slowest binary, cmd/orreryd, takes 203.2 s on a 64-core machine (load 39.68 at start) and 234.4 s on a
# 32-core one (load 23.58 at start), both under 240 s, half the guard. A binary still running at it panics and names
# its running tests, and one 10-minute shell call still has room for lint, build and the rest of the check.
# Each test's artifact directory, which holds the logs of the processes it starts, is kept under test-artifacts, so
# a run that fails or times out leaves them on disk.
artifacts="$PWD/test-artifacts"
rm -rf "$artifacts"
mkdir "$artifacts"
# scripts/test-deadline.sh appends each package's CPU seconds to the record, checked against the baseline below.
record="$artifacts/test-budget.record"
case "$mode" in
    all)
        profile="$PWD/coverage.out"
        executor="$PWD/scripts/test-deadline.sh"
        set -- ./...
        ;;
    shard)
        name=$2
        executor=$3
        shift 3
        mkdir "$artifacts/ci"
        profile="$artifacts/ci/$name.out"
        record="$artifacts/ci/$name.record"
        ;;
    *) exit 2 ;;
esac
: >"$record"

env -u TMUX -u TMUX_PANE TMPDIR=/var/tmp TMUX_TMPDIR="$dir" ORRERY_TEST_CPU_FILE="$record" scripts/test-deadline.sh go test -exec "$executor" -timeout=8m -count=1 -race -covermode=atomic -coverpkg=./... -coverprofile="$profile" -artifacts -outputdir "$artifacts" "$@"

# A test that kills its -L server without tmuxtest.Stop leaves the socket file in this directory. -count=1
# above keeps a cached pass from skipping a leaking test on a rerun.
sock_dir="$dir/tmux-$(id -u)"
if [[ $mode == shard && ! -d $sock_dir ]]; then
    exit 0
fi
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

if [[ $mode == shard ]]; then
    touch "$artifacts/ci/$name.tmux"
else
    report
fi
