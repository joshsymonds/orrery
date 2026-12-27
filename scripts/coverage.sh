#!/usr/bin/env bash
# Local and hosted tests use identical instrumentation, timeouts, CPU accounting and leak checks.
set -euo pipefail
mode=${1:-all}
instrumentation=(-race -covermode=atomic -coverpkg=./...)

# The integration runner builds both commands, but it never compiles these
# large test packages. Prime their race builds once for the other runners.
if [[ $mode == prime ]]; then
    exec go test "${instrumentation[@]}" -c -o /dev/null \
        ./cmd/orreryd ./internal/{enginehost,delivery,server,fleethost}
fi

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
    inputs=$(scripts/test-budget.sh inputs)
    records=("$2"/*.record)
    for record in "${records[@]}"; do
        if [[ $(cat "${record%.record}.inputs") != "$inputs" ]]; then inputs=changed; fi
    done
    scripts/test-budget.sh runs "$inputs" "${records[@]}" | tee -a test-artifacts/test-budget.lines
    exit 0
fi

dir=$(mktemp -d /var/tmp/orrery-tmux.XXXXXX)
export ORRERY_TEST_HOLDER_DIR="$dir"
trap 'rm -rf "$dir"' EXIT
# The eight-minute timeout guards against a hung binary. Keep its logs for diagnosis.
artifacts="$PWD/test-artifacts"
rm -rf "$artifacts"
mkdir "$artifacts"
# scripts/test-deadline.sh appends each package's CPU seconds to the record, checked against the baseline below.
record="$artifacts/test-budget.record"
case "$mode" in
    all)
        profile="$PWD/coverage.out"
        executor="$PWD/scripts/test-deadline.sh"
        # Go deduplicates overlapping patterns. Start the long packages
        # first so the rest of the suite can run alongside them.
        set -- ./internal/integration ./internal/delivery ./internal/enginehost ./...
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
inputs=$(scripts/test-budget.sh inputs)
: >"$record"

env -u TMUX -u TMUX_PANE TMPDIR=/var/tmp TMUX_TMPDIR="$dir" ORRERY_TEST_CPU_FILE="$record" scripts/test-deadline.sh go test -exec "$executor" -timeout=8m -count=1 "${instrumentation[@]}" -coverprofile="$profile" -artifacts -outputdir "$artifacts" "$@"

if [[ $mode == shard ]]; then
    if [[ $(scripts/test-budget.sh inputs) != "$inputs" ]]; then inputs=changed; fi
    echo "$inputs" >"$artifacts/ci/$name.inputs"
fi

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
    scripts/test-budget.sh runs "$inputs" "$record" | tee -a "$artifacts/test-budget.lines"
fi
