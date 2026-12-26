#!/usr/bin/env bash
#
# Tests scripts/hosted-ci.sh with a fake gh that answers from files, so nothing reaches GitHub.
#
# Usage: scripts/hosted-ci-test.sh   (exits 0 when every case passes)

set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/hosted-ci.sh"
root="$(mktemp -d)"
trap 'rm -rf -- "$root"' EXIT
mkdir "$root/bin"
# Each *_fail file holds how many of the next calls of that kind fail before they succeed.
cat >"$root/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_ROOT/calls"
fails() {
    local n
    [ -s "$FAKE_ROOT/$1" ] || return 1
    n=$(cat "$FAKE_ROOT/$1")
    [ "$n" -gt 0 ] || return 1
    echo $((n - 1)) >"$FAKE_ROOT/$1"
}
case "$2" in
list)
    if fails list_fail; then echo "error connecting to api.github.com" >&2; exit 1; fi
    cat "$FAKE_ROOT/run"
    # What a later question finds, as after a push.
    if [ -e "$FAKE_ROOT/pushed" ]; then mv "$FAKE_ROOT/pushed" "$FAKE_ROOT/run"; fi
    ;;
watch)
    # A run that finishes during the watch. The watch may still exit 1 because its connection dropped.
    if [ -e "$FAKE_ROOT/finish_on_watch" ]; then echo completed >"$FAKE_ROOT/status"; fi
    exit "$(cat "$FAKE_ROOT/exit")"
    ;;
view)
    case "$*" in
    *"--json status "*)
        if fails status_fail; then echo "error connecting to api.github.com" >&2; exit 1; fi
        cat "$FAKE_ROOT/status"
        ;;
    *)
        if fails report_fail; then echo "error connecting to api.github.com" >&2; exit 1; fi
        echo "$(cat "$FAKE_ROOT/conclusion") https://ci.example.test/7"
        ;;
    esac
    ;;
esac
EOF
chmod +x "$root/bin/gh"
export FAKE_ROOT="$root" PATH="$root/bin:$PATH"
git -C "$root" init -q
git -C "$root" -c user.name=Example -c user.email=author@example.test commit -q --allow-empty -m revision
cd "$root"

failures=0
check() {
    if [ "$2" = "$3" ]; then
        echo "ok: $1"
    else
        echo "FAIL: $1: got '$2', want '$3'" >&2
        failures=$((failures + 1))
    fi
}
run() {
    local code=0
    "$script" >"$root/out" 2>&1 || code=$?
    echo "$code"
}

: >run
echo 0 >"exit"
echo completed >status
echo success >conclusion
check "a revision without a run is not a pass" "$(HOSTED_CI_WAIT=0 run)" 75
echo 7 >pushed
check "a commit pushed later is found" "$(HOSTED_CI_POLL=0 run)" 0
check "a passing run passes" "$(run)" 0
check "it asks about the checked-out revision" "$(grep -c -- "--commit $(git rev-parse HEAD)" calls)" 4
echo failure >conclusion
echo 1 >"exit"
check "a failed run fails" "$(run)" 1
check "it names the run" "$(cat out)" "failure https://ci.example.test/7"

# A watch that exits 1 for a read error does not fail a run that passed.
echo success >conclusion
check "a watch that exits 1 does not fail a passing run" "$(run)" 0

# A failed read of the run list is retried; a list that cannot be read by the deadline is no result.
echo 2 >list_fail
check "failed reads of the run list are retried" "$(HOSTED_CI_POLL=0 run)" 0
echo 1 >list_fail
check "a run list unreadable at the deadline is no result" "$(HOSTED_CI_WAIT=0 run)" 75

# A failed read of the status is retried, and so is a failed read of the conclusion.
echo 2 >status_fail
check "failed reads of the run status are retried" "$(HOSTED_CI_POLL=0 run)" 0
echo 2 >report_fail
check "failed reads of the conclusion are retried" "$(HOSTED_CI_POLL=0 run)" 0

# GitHub that never answers about the run for the whole wait is no result, not a failed run.
echo 1 >status_fail
check "a run status unreadable for the wait is no result" "$(HOSTED_CI_WAIT=0 run)" 75
echo 1 >report_fail
check "a conclusion unreadable for the wait is no result" "$(HOSTED_CI_WAIT=0 HOSTED_CI_POLL=0 run)" 75
echo 0 >status_fail
echo 0 >report_fail

# A run still going is followed to its end, even when the watch drops or the wait has passed.
touch finish_on_watch
echo in_progress >status
echo 1 >"exit"
echo success >conclusion
check "a watch that drops while the run goes on is followed to the end" "$(HOSTED_CI_POLL=0 run)" 0
echo in_progress >status
check "a run that outlasts the wait is still followed" "$(HOSTED_CI_WAIT=0 HOSTED_CI_POLL=0 run)" 0
rm -f finish_on_watch
echo completed >status

[ "$failures" -eq 0 ]
