#!/usr/bin/env bash
# Local and hosted tests use identical instrumentation, timeouts, CPU accounting and leak checks.
set -euo pipefail
mode=${1:-all}
instrumentation=(-race -covermode=atomic -coverpkg=./...)

# The integration runner builds both commands, but it never compiles these
# large test packages. Prime their race builds once for the other runners.
if [[ $mode == prime ]]; then
    exec go test "${instrumentation[@]}" -c -o /dev/null \
        ./cmd/vadad ./internal/{enginehost,delivery,server,fleethost}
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

dir=$(mktemp -d /var/tmp/vada-tmux.XXXXXX)
export VADA_TEST_HOLDER_DIR="$dir"
trap 'rm -rf "$dir"' EXIT
# The eight-minute timeout guards against a hung binary. Keep its logs for diagnosis.
artifacts="$PWD/test-artifacts"
rm -rf "$artifacts"
mkdir "$artifacts"
# scripts/test-deadline.sh appends each package's CPU seconds to the record, checked against the baseline below.
record="$artifacts/test-budget.record"
case "$mode" in
    all|resume)
        profile="$PWD/coverage.out"
        executor="$PWD/scripts/coverage-resume.py"
        # A scheduled retry has a new checkout. Keep its previous attempt
        # on this worker and serialize updates to the set of package receipts.
        if [[ ${VADA_WORKSPACE_CACHE_KEY:-} =~ ^[a-f0-9]{64}$ ]]; then
            VADA_COVER_DIR="${XDG_CACHE_HOME:-$HOME/.cache}/vada/coverage/$VADA_WORKSPACE_CACHE_KEY"
            mkdir -p -m 700 "$VADA_COVER_DIR"
            exec {coverage_lock}<"$VADA_COVER_DIR"
            flock -x "$coverage_lock"
            # devenv prepends a different runpath for each checkout. Its
            # shell snapshot is a file, so it cannot supply any libraries.
            # Remove only that entry before linking. Keep hashing every byte.
            if [[ ${NIX_LDFLAGS:-} =~ ^-rpath[[:space:]](/[^[:space:]]+-devenv-shell-env)/lib([[:space:]]|$) &&
                  -f ${BASH_REMATCH[1]} ]]; then
                export NIX_LDFLAGS=${NIX_LDFLAGS#"${BASH_REMATCH[0]}"}
            fi
        else
            VADA_COVER_DIR=$(git rev-parse --path-format=absolute --git-path vada-coverage)
            mkdir -p "$VADA_COVER_DIR"
        fi
        unset VADA_COVER_READ
        if [[ $mode == resume && -f $VADA_COVER_DIR/complete ]]; then
            export VADA_COVER_READ=1
        else
            # Fresh runs never inherit successes from a prior attempt.
            find "$VADA_COVER_DIR" -maxdepth 1 -type f -name '*.gz' -delete
        fi
        rm -f "$VADA_COVER_DIR/complete"
        VADA_COVER_INPUTS=$(scripts/test-budget.sh coverage-inputs)
        VADA_COVER_FIXTURES=$(scripts/test-budget.sh fixture-inputs)
        export VADA_COVER_DIR VADA_COVER_INPUTS VADA_COVER_FIXTURES
        # These tests build another command outside their own Go dependencies.
        go list -test -f '{{.Dir}}|{{join .Deps " "}}' ./... |
            awk -F'|' '$2 ~ /\/internal\/holdertest( |$)/ {print $1}' >"$artifacts/holders"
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
export VADA_COVER_ALL="$inputs"
status=0
env -u TMUX -u TMUX_PANE TMPDIR=/var/tmp TMUX_TMPDIR="$dir" VADA_TEST_CPU_FILE="$record" scripts/test-deadline.sh go test -exec "$executor" -timeout=8m -count=1 "${instrumentation[@]}" -coverprofile="$profile" -artifacts -outputdir "$artifacts" "$@" || status=$?

if [[ $mode == shard ]]; then
    (( status == 0 )) || exit "$status"
    if [[ $(scripts/test-budget.sh inputs) != "$inputs" ]]; then inputs=changed; fi
    echo "$inputs" >"$artifacts/ci/$name.inputs"
fi

# A test that kills its -L server without tmuxtest.Stop leaves the socket file in this directory. -count=1
# above keeps a cached pass from skipping a leaking test on a rerun.
sock_dir="tmux-$(id -u)"
leftover=$(find "$dir" -path "*/$sock_dir/*" -type s)
if [ -n "$leftover" ]; then
    echo "tests left tmux sockets behind (stop each -L server with tmuxtest.Stop):" >&2
    echo "$leftover" >&2
    exit 1
fi
if [[ $mode != shard ]]; then
    after=$(scripts/test-budget.sh inputs)
    if [[ $inputs != "$after" ]]; then
        echo 'coverage: inputs changed during the run, discard this attempt' >&2
        exit 1
    fi
    if [[ -s $artifacts/reused && $status == 0 && ! -f $artifacts/current-map ]]; then
        echo 'coverage: no profile for the current statement map' >&2
        exit 1
    fi
    touch "$VADA_COVER_DIR/complete"
    if [[ -s $artifacts/reused ]]; then
        echo "coverage: reused $(wc -l <"$artifacts/reused") package results including recorded CPU times"
        sort "$artifacts/reused"
    fi
fi
(( status == 0 )) || exit "$status"
if [[ -z $(find "$dir" -name "$sock_dir" -type d -print -quit) && ! -f $artifacts/reused-tmux ]]; then
    if [[ $mode == shard ]]; then exit 0; fi
    echo "tmux socket directory $sock_dir is missing" >&2
    exit 1
fi
echo "tmux socket check: no sockets left in $sock_dir"

if [[ $mode == shard ]]; then
    touch "$artifacts/ci/$name.tmux"
else
    report
    if [[ -s $artifacts/reused ]]; then
        reused=$(wc -l <"$artifacts/reused")
        echo "coverage: packages run=$(($(wc -l <"$record") - reused)) reused=$reused on inputs $inputs" | tee -a "$artifacts/test-budget.lines"
    else
        scripts/test-budget.sh runs "$inputs" "$record" | tee -a "$artifacts/test-budget.lines"
    fi
fi
