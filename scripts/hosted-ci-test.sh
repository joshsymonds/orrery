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
cat >"$root/bin/gh" <<'EOF'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_ROOT/calls"
case "$2" in
list)
    cat "$FAKE_ROOT/run"
    # What a later question finds, as after a push.
    if [ -e "$FAKE_ROOT/pushed" ]; then mv "$FAKE_ROOT/pushed" "$FAKE_ROOT/run"; fi
    ;;
watch) exit "$(cat "$FAKE_ROOT/exit")" ;;
view) echo "seen https://ci.example.test/7" ;;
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
check "a revision without a run is not a pass" "$(HOSTED_CI_WAIT=0 run)" 75
echo 7 >pushed
check "a commit pushed later is found" "$(HOSTED_CI_POLL=0 run)" 0
check "a passing run passes" "$(run)" 0
check "it asks about the checked-out revision" "$(grep -c -- "--commit $(git rev-parse HEAD)" calls)" 4
echo 1 >"exit"
check "a failed run fails" "$(run)" 1
check "it names the run" "$(cat out)" "seen https://ci.example.test/7"

[ "$failures" -eq 0 ]
