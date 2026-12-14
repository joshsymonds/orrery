#!/usr/bin/env bash
#
# Tests scripts/gate-remote.sh without AWS or a network: the "box" is a directory standing in for the orrery user's home,
# reached through a fake ssh that runs each remote command there. A fixture repository carries a copy of the script and
# a scripts/in-devenv that runs bash directly. Covers the push, the sync, the run, exit codes, a set destination that does
# not answer, cannot be prepared or cannot set up its checkout, a run with no destination being refused, the box cache
# wrapping a run, a box lost mid-run, connections that drop mid-run while the box stays up (the run's status and its whole
# output, once, after one drop or many), a run that cannot be collected or never records its exit, and stopping the script
# and killing it outright, and the pulse samples: a waiting sample before the command starts, the box's samples while the
# command runs with the script's own samplers left out, samples that go on after a dropped connection, the byte totals in
# the samples (a reaped child's bytes counted once or kept when its parent is outside the scope, and a process whose io
# file cannot be read counted as unreadable).
#
# Usage: scripts/gate-remote-test.sh   (exits 0 when every case passes)

set -euo pipefail

script="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/gate-remote.sh"
root="$(mktemp -d)"
# Every run a case starts leads a session of its own (spawn below) and is recorded here, so the cleanup can end it with
# everything it started before the fixture goes.
runs=()
# Ends each run's process group (TERM, then KILL once its processes have ended or 10 s pass) and waits for the group to
# empty, ends what the scope
# cases left running on purpose, and only then removes the fixture. A process still naming the fixture after that has
# outlived its run: it is listed and killed, and the test fails.
cleanup() {
    local status=$? p f group leaked
    if [ -n "$guard" ]; then
        pkill -P "$guard" 2>/dev/null || true
        kill "$guard" 2>/dev/null || true
    fi
    for p in "${runs[@]}"; do
        kill -TERM -- "-$p" 2>/dev/null || true
    done
    for p in "${runs[@]}"; do
        wait "$p" 2>/dev/null || true
        group="$(pgrep -g "$p" || true)"
        # shellcheck disable=SC2086 # one word per pid
        [ -z "$group" ] || waitpid -e -t 10 $group 2>/dev/null || true
        kill -KILL -- "-$p" 2>/dev/null || true
    done
    for f in "$root"/orphan*; do
        [ ! -s "$f" ] || kill "$(cat "$f")" 2>/dev/null || true
    done
    leaked="$(pgrep -af -- "$root/" || true)"
    if [ -n "$leaked" ]; then
        echo "FAIL: processes outlived the test:" >&2
        while read -r p f; do
            echo "    $p $f" >&2
            kill -KILL "$p" 2>/dev/null || true
        done <<<"$leaked"
        status=1
    fi
    rm -rf -- "$root" || true
    exit "$status"
}
trap cleanup EXIT
trap 'exit 143' TERM
# The hang guard: a case that waits on a run or a state that never comes (no wait in this test has a bound of its own,
# so a loaded host only slows a passing run) fails the whole test after guard_secs, through the TERM trap and the
# cleanup, instead of hanging it. A passing run, even on a host at load 300, ends long before; the bound stays under the
# 1800 s a gate gives `just check`.
guard_secs=1500
guard=""
(sleep "$guard_secs" && echo "FAIL: the test still runs after ${guard_secs}s: the case after the last ok above hangs" >&2 \
    && kill -TERM $$) &
guard=$!
trap 'exit 130' INT
trap 'exit 129' HUP

failures=0
fail() {
    echo "FAIL: $*" >&2
    failures=$((failures + 1))
}
pass() {
    echo "ok: $*"
}

mkdir -p "$root/bin" "$root/boxbin" "$root/box" "$root/run"

# The fake ssh drops options, then runs the command in the box directory with HOME set to it. A connection that streams
# the run's output relays it as ssh does: the box's side runs in a session of its own, and when the connection ends
# (ssh is killed, or a switch below drops it) that side ends with it, while the run itself goes on. Switches:
#   $root/box-down    every connection fails with 255, as ssh does when the box is gone;
#   $root/down-<dest> connections to that destination fail with 255;
#   $root/drop-run    every connection that streams the run's output fails with 255 before it carries anything; with
#                     "box-gone" in the file the box is gone afterwards too, otherwise it still answers;
#   $root/cut-stream  lines of "<out|err|pulse> <bytes> [box-gone]": the next connection that streams that log passes on its
#                     first line and then that many bytes, then drops (255), using up the line; with "box-gone" the box
#                     is gone afterwards too;
#   $root/no-push     git's connection fails; with "and-down" in the file its destination is gone afterwards too, and
#                     the switch is used up.
cat >"$root/bin/ssh" <<'EOF'
#!/usr/bin/env bash
while [ "$#" -gt 0 ]; do
    case "$1" in
        -o | -i | -p | -l) shift 2 ;;
        -*) shift ;;
        *) break ;;
    esac
done
host="$1"
shift
cmd="$*"
echo "$host $cmd" >>"$FAKE_ROOT/ssh.log"
[ ! -e "$FAKE_ROOT/box-down" ] || exit 255
[ ! -e "$FAKE_ROOT/down-$host" ] || exit 255
if [ -e "$FAKE_ROOT/no-push" ] && [[ $cmd == *git-receive-pack* ]]; then
    if grep -q and-down "$FAKE_ROOT/no-push"; then
        touch "$FAKE_ROOT/down-$host"
        rm -f "$FAKE_ROOT/no-push"
    fi
    exit 128
fi
if [ -e "$FAKE_ROOT/drop-run" ] && [[ $cmd == *orrery-gate-stream* ]]; then
    if grep -q box-gone "$FAKE_ROOT/drop-run"; then
        touch "$FAKE_ROOT/box-down"
    fi
    exit 255
fi
unset $(git rev-parse --local-env-vars)
# Only what gate-remote.sh passes on reaches the box, so an ORRERY_GATE_BASE or ORRERY_GATE_REPORT the test itself exports
# does not.
unset ORRERY_GATE_BASE ORRERY_GATE_REPORT
# ssh closes every descriptor above stderr when it starts, so the box never inherits one of the caller's.
for fd in /proc/$$/fd/*; do
    fd="${fd##*/}"
    if [ "$fd" -gt 2 ]; then
        eval "exec $fd>&-" 2>/dev/null || true
    fi
done
if [[ $cmd != *orrery-gate-stream* ]]; then
    cd "$FAKE_ROOT/box" && HOME="$FAKE_ROOT/box" PATH="$FAKE_ROOT/boxbin:$PATH" exec bash -c "$cmd"
fi
cut="" gone=""
if [ -s "$FAKE_ROOT/cut-stream" ] && [[ $cmd =~ \ (out|err|pulse)\ [0-9]+$ ]]; then
    read -r log bytes then <"$FAKE_ROOT/cut-stream"
    if [ "$log" = "${BASH_REMATCH[1]}" ]; then
        cut="$bytes"
        gone="$then"
        sed -i 1d "$FAKE_ROOT/cut-stream"
    fi
fi
relay="$(mktemp -u "$FAKE_ROOT/relay.XXXXXX")"
mkfifo "$relay"
# The connection ends: the box's side of it ends too. That side is its own session once it has opened the relay, and
# until then a process of this one blocked in the open, with this connection's stdout, so both are ended: left blocked,
# it would hold the caller's end open and the caller would wait on it forever. The trap is set before that side starts,
# so no end of the connection can come between its start and the trap.
far=""
hangup() {
    local side="${far:-$!}"
    if [ -n "$side" ]; then
        kill -TERM -- "-$side" "$side" 2>/dev/null
    fi
    rm -f "$relay"
    [ "$gone" != box-gone ] || touch "$FAKE_ROOT/box-down"
    exit 255
}
trap hangup TERM
(cd "$FAKE_ROOT/box" && HOME="$FAKE_ROOT/box" PATH="$FAKE_ROOT/boxbin:$PATH" exec setsid bash -c "$cmd") >"$relay" &
far=$!
if [ -n "$cut" ]; then
    { IFS= read -r line && printf '%s\n' "$line" && head -c "$cut"; } <"$relay"
    hangup
fi
cat <"$relay" &
wait "$!"
status=0
wait "$far" || status=$?
rm -f "$relay"
exit "$status"
EOF
# The box's fake systemd: a scope is a process group. systemd-run --scope records "<unit> <pid>" in $root/scopes and
# runs the command as the leader of a new session; systemctl --user stop [--no-block] <unit>.scope records the unit in
# $root/stops and kills that group. systemctl --user show-environment fails while $root/no-user-manager exists.
cat >"$root/boxbin/systemd-run" <<'EOF'
#!/usr/bin/env bash
unit=""
expand=yes
while [ "$#" -gt 0 ]; do
    case "$1" in
        --unit=*) unit="${1#--unit=}"; shift ;;
        --expand-environment=no) expand=no; shift ;;
        -p) shift 2 ;;
        --) shift; break ;;
        *) shift ;;
    esac
done
# Unless it is given --expand-environment=no, as systemd's is, this expands the arguments after --: each ${NAME} whose NAME
# is a valid variable name becomes that variable's value (nothing when it is unset), every other ${...} becomes nothing,
# and $$ becomes $. expand_env sets expanded to the expansion of its argument.
expand_env() {
    local s="$1" name
    expanded=""
    while [ -n "$s" ]; do
        if [[ $s == '$$'* ]]; then
            expanded+='$'
            s="${s:2}"
        elif [[ $s == '${'*'}'* ]]; then
            name="${s:2}"
            name="${name%%\}*}"
            s="${s:$((${#name} + 3))}"
            if [[ $name =~ ^[A-Za-z_][A-Za-z0-9_]*$ ]]; then
                expanded+="${!name-}"
            fi
        else
            expanded+="${s:0:1}"
            s="${s:1}"
        fi
    done
}
if [ "$expand" = yes ]; then
    words=()
    for a in "$@"; do
        expand_env "$a"
        words+=("$expanded")
    done
    set -- "${words[@]}"
fi
# The command leads a group of its own, which the scope's stop ends. It is a job of this shell under job control, so it keeps
# the default signal dispositions. A QUIT to the group this systemd-run is in is passed on to the command's group, as a
# machine where the command shares the run's group passes it on, so the command gets the QUIT of a run's stop.
set -m
"$@" &
command=$!
echo "$unit $command" >>"$FAKE_ROOT/scopes"
trap 'kill -QUIT -- "-$command" 2>/dev/null' QUIT
# The two signal fixtures rendezvous with this manager before publishing their pid.
if [ -p "$FAKE_ROOT/forward-ready" ]; then
    printf '%s %s %s\n' "$unit" "$command" "$(trap -p QUIT)" >"$FAKE_ROOT/forward-ready" || exit 1
fi
waited=0
while :; do
    waited=0
    wait "$command" || waited=$?
    if [ "$waited" -le 128 ] || ! kill -0 "$command" 2>/dev/null; then break; fi
done
exit "$waited"
EOF
cat >"$root/boxbin/systemctl" <<'EOF'
#!/usr/bin/env bash
case "$*" in
    "--user show-environment") [ ! -e "$FAKE_ROOT/no-user-manager" ] ;;
    "--user stop "*.scope | "--user stop --no-block "*.scope)
        unit="${*: -1}"
        unit="${unit%.scope}"
        echo "$unit" >>"$FAKE_ROOT/stops"
        pid="$(awk -v u="$unit" '$1 == u { print $2 }' "$FAKE_ROOT/scopes")"
        if [ -n "$pid" ] && kill -TERM -- "-$pid" 2>/dev/null; then
            echo "$unit $pid" >>"$FAKE_ROOT/signalled" || exit 1
        fi
        exit 0
        ;;
    *) exit 1 ;;
esac
EOF
chmod +x "$root/boxbin/"*

# The fake clock the runs' reconnects read and wait on (ORRERY_GATE_CLOCK): its time is the number in $root/clock, and
# only a wait moves it, at once, by the seconds waited. However slowly the host runs a reconnect, no time passes on it,
# so a run gives up after the same reconnects on every run of the test, and a run meant to be collected never gives up.
cat >"$root/bin/clock" <<'EOF'
#!/bin/sh
case "$1" in
    now) cat "$FAKE_ROOT/clock" ;;
    wait)
        flock "$FAKE_ROOT/clock.lock" sh -c 'echo $(($(cat "$1") + $2)) >"$1.new" && mv "$1.new" "$1"' _ \
            "$FAKE_ROOT/clock" "$2"
        ;;
    *) exit 2 ;;
esac
EOF
echo 1000000 >"$root/clock"
# hold-clock stops the fake clock: it holds the lock every wait on the clock takes, says so in $root/clock-held, and
# lets go once the test writes to $root/clock-release.
cat >"$root/bin/hold-clock" <<'EOF'
#!/bin/sh
exec flock "$FAKE_ROOT/clock.lock" sh -c ': >"$FAKE_ROOT/clock-held" && exec cat "$FAKE_ROOT/clock-release" >/dev/null'
EOF
mkfifo "$root/clock-release"
chmod +x "$root/bin/"*

export FAKE_ROOT="$root"
export GIT_CONFIG_GLOBAL=/dev/null GIT_CONFIG_NOSYSTEM=1
export GIT_AUTHOR_NAME=test GIT_AUTHOR_EMAIL=test@example.invalid
export GIT_COMMITTER_NAME=test GIT_COMMITTER_EMAIL=test@example.invalid
export XDG_RUNTIME_DIR="$root/run"
export ORRERY_GATE_SSH="$root/bin/ssh"
export ORRERY_GATE_CLOCK="$root/bin/clock"
# A stop waits for the fake box without a bound of its own, so a slow host cannot leave a run unstopped; the guard
# bounds it.
export ORRERY_GATE_STOP_SECS=0
# A run gives up collecting once its failed reconnects have waited 2 s on the fake clock, on its third try, so the cases
# that lose the box end at once. The cases whose connections drop and are meant to reconnect and collect the run get
# recover_secs, more than all their reconnects wait on the fake clock between them.
export ORRERY_GATE_COLLECT_SECS=2
# A box looks for its nvidia-smi through this seam, and it names no command here, so a box has no GPU whatever the test
# host's PATH holds: a host may have a real nvidia-smi. The cases that have a box with nvidia-smi name an invented one.
export ORRERY_GATE_NVIDIA_SMI="$root/no-nvidia-smi"
recover_secs=30
# Every case runs on the fake box unless it sets another destination: the script refuses a run with none, and the refusal
# case unsets it.
export ORRERY_GATE_DEST=orrery@fake-box
unset ORRERY_GATE_PROBE
# The gate that runs this test names its own run-info file; a fixture run that wrote to it would record this test's fake
# box as the machine the outer gate ran on. The cases that test run info set their own.
unset ORRERY_RUN_INFO

work="$root/work"
mkdir -p "$work/scripts"
cp "$script" "$work/scripts/gate-remote.sh"
printf '#!/bin/sh\nexec bash "$@"\n' >"$work/scripts/in-devenv"
chmod +x "$work/scripts/in-devenv"
printf 'ignored.txt\n/build/\n' >"$work/.gitignore"
echo a1 >"$work/a.txt"
echo b1 >"$work/b.txt"
git -C "$work" init -q
git -C "$work" add -A
git -C "$work" commit -q -m one
git -C "$work" tag v0.0.1
git -C "$work" update-ref refs/remotes/origin/main HEAD
echo c1 >"$work/c.txt"
git -C "$work" add c.txt
git -C "$work" commit -q -m two
head="$(git -C "$work" rev-parse HEAD)"
main="$(git -C "$work" rev-parse refs/remotes/origin/main)"
sub="work-$(printf '%s' "$work" | sha256sum | cut -c1-8)"

# spawn <stdout> <stderr> <dir> <command...>: starts the command from dir in the background as the leader of a session
# of its own, so the cleanup can end it with everything it starts; its pid goes in $spawned and in runs.
spawned=""
spawn() {
    local out="$1" err="$2" dir="$3"
    shift 3
    (cd "$dir" && exec setsid "$@") >"$out" 2>"$err" &
    spawned=$!
    runs+=("$spawned")
}

# gate <stdout> <stderr> <args...>: runs the script in the fixture and waits for it, leaving its status in $rc.
gate() {
    local out="$1" err="$2"
    shift 2
    rc=0
    spawn "$out" "$err" "$work" scripts/gate-remote.sh "$@"
    wait "$spawned" || rc=$?
}

# await <dir>... -- <command...>: true once the command succeeds. The command is tried once inotify watches every dir,
# and again after each change inotify reports in one (a file made, written, opened, moved or removed), so the wait
# follows what the fixture does, never a clock, and only the guard bounds it. It fails when the watch ends, as it does
# when a watched dir is removed.
await() {
    local dirs=() line
    while [ "$1" != -- ]; do
        dirs+=("$1")
        shift
    done
    shift
    coproc AWAIT { exec inotifywait -m -e create,modify,close_write,open,moved_to,moved_from,delete,attrib "${dirs[@]}" 2>&1; }
    local events="${AWAIT[0]}" watcher="$AWAIT_PID"
    while IFS= read -r line <&"$events"; do
        [ "$line" != "Watches established." ] || break
    done
    local held=0
    until "$@"; do
        if ! IFS= read -r line <&"$events"; then
            held=1
            break
        fi
    done
    kill "$watcher" 2>/dev/null || true
    wait "$watcher" 2>/dev/null || true
    return "$held"
}
# holds <file> [pattern]: the file exists, and holds a line matching the pattern when one is given.
holds() {
    [ -e "$1" ] && { [ -z "${2:-}" ] || grep -qE -- "$2" "$1"; }
}
# appears <file> [pattern]: true once the file exists (and holds a line matching the pattern); what writes it runs in
# the background, so wait on its directory's events.
appears() {
    await "$(dirname -- "$1")" -- holds "$1" "${2:-}"
}
# ends <pid>: once the run, a child of this shell, has ended, its status is in $rc; a run that never ends is the guard's.
ends() {
    rc=0
    wait "$1" || rc=$?
}
expect_status() {
    if [ "$rc" -eq "$1" ]; then pass "$2: exit $1"; else fail "$2: exit $rc, want $1"; fi
}
expect() {
    local what="$1"
    shift
    if "$@"; then pass "$what"; else fail "$what"; fi
}
# expect_no_line <file> <pattern> <what>: no line of the file matches the pattern.
expect_no_line() {
    if grep -qE -- "$2" "$1"; then fail "$3: a line matches '$2' in:"; sed 's/^/    /' "$1" >&2; else pass "$3"; fi
}
expect_line() {
    if grep -qE -- "$2" "$1"; then pass "$3"; else fail "$3: no line matching '$2' in:"; sed 's/^/    /' "$1" >&2; fi
}

# A run with no destination (ORRERY_GATE_DEST unset, or empty) is refused before anything else: it exits 2 with a line that
# names `orrery command run`, and it runs nothing and reaches no box, so no ssh is run and nothing is printed on stdout.
refused() {
    local what="$1"
    shift
    rm -f "$root/ssh.log" "$root/out" "$root/err"
    spawn "$root/out" "$root/err" "$work" env "$@" scripts/gate-remote.sh bash -c 'echo ran'
    ends "$spawned"
    expect_status 2 "a run with $what is refused"
    expect_line "$root/err" '^gate-remote\.sh: no machine from orreryd \(ORRERY_GATE_DEST is not set\); run it with orrery command run --limit S -- COMMAND ARGS\.\.\.$' \
        "a run with $what names orrery command run"
    expect "a run with $what runs nothing" test ! -s "$root/out"
    expect "a run with $what reaches no box" test ! -e "$root/ssh.log"
}
refused "no ORRERY_GATE_DEST" -u ORRERY_GATE_DEST
refused "an empty ORRERY_GATE_DEST" ORRERY_GATE_DEST=

# A remote run sees this work tree as it is: an uncommitted edit, a staged edit, an untracked file, HEAD, origin/main
# and the tags, and no git-ignored file. Arguments arrive as words; the command's status comes back.
echo a2 >"$work/a.txt"
echo b2 >"$work/b.txt"
git -C "$work" add b.txt
echo u1 >"$work/untracked.txt"
echo secret >"$work/ignored.txt"
look=$(cat <<'EOF'
    cat a.txt untracked.txt
    echo "head $(git rev-parse HEAD)"
    echo "main $(git rev-parse origin/main)"
    echo "tags $(git tag --merged HEAD)"
    echo "staged $(git diff --cached --name-only)"
    echo "unstaged $(git diff --name-only)"
    [ -e ignored.txt ] || echo "no ignored"
    echo "args $#:$1"
    exit 3
EOF
)
gate "$root/out" "$root/err" bash -c "$look" _ "two words"
expect_status 3 "remote run returns the command's status"
expect_line "$root/err" '^gate-remote: bash .*exited 3 after [0-9]+s on orrery@fake-box$' "remote run reports its exit and time"
expect_line "$root/err" '^gate-remote: running bash .* on orrery@fake-box \(load [0-9.]+ [0-9.]+ [0-9.]+, nproc [0-9]+\)$' "remote run names the box with its load and nproc"
expect_line "$root/out" '^a2$' "uncommitted edit is synced"
expect_line "$root/out" '^u1$' "untracked file is synced"
expect_line "$root/out" "^head $head\$" "box checkout HEAD is this HEAD"
expect_line "$root/out" "^main $main\$" "box checkout origin/main is this origin/main"
expect_line "$root/out" '^tags v0.0.1$' "tags reach the box checkout"
expect_line "$root/out" '^staged b.txt$' "staged changes reach the box index"
expect_line "$root/out" '^unstaged a.txt$' "unstaged edits stay unstaged on the box"
expect_line "$root/out" '^no ignored$' "git-ignored files never reach the box"
expect_line "$root/out" '^args 1:two words$' "arguments arrive as words"
if [ -d "$root/box/gate/objects.git" ] && git -C "$root/box/gate/objects.git" cat-file -e "$head^{commit}" \
    && grep -qxF "$root/box/gate/objects.git/objects" "$root/box/gate/$sub/.git/objects/info/alternates" \
    && [ ! -e "$root/box/gate/$sub/.git/objects/${head:0:2}/${head:2}" ]; then
    pass "commits land in the one object store, which the checkout borrows"
else
    fail "commits land in the one object store, which the checkout borrows"
fi

# A second run: a file removed here is removed on the box, while the box's own ignored build output stays.
rm "$work/untracked.txt"
mkdir -p "$root/box/gate/$sub/build"
echo out >"$root/box/gate/$sub/build/out"
gate "$root/out" "$root/err" bash -c '[ ! -e untracked.txt ] && [ -e build/out ]'
expect_status 0 "sync removes deleted files and keeps the box's ignored output"

# A box short of room after the stale-checkout prune trims Go build cache entries unused for an hour and keeps the
# ones a run used since.
mkdir -p "$root/box/.cache/orrery/build/ab"
echo old >"$root/box/.cache/orrery/build/ab/old-a"
echo new >"$root/box/.cache/orrery/build/ab/new-a"
touch -d '3 hours ago' "$root/box/.cache/orrery/build/ab/old-a"
printf '#!/usr/bin/env bash\nprintf "Avail\\n0\\n"\n' >"$root/boxbin/df"
chmod +x "$root/boxbin/df"
gate "$root/out" "$root/err" true
rm -f "$root/boxbin/df"
expect_status 0 "a box short of room still runs the command"
expect "a box short of room trims a Go cache entry unused for an hour" test ! -e "$root/box/.cache/orrery/build/ab/old-a"
expect "a box short of room keeps a Go cache entry used within the hour" test -e "$root/box/.cache/orrery/build/ab/new-a"
expect_line "$root/err" 'trimming the Go build cache on .*under 30 GiB free' "a cache trim says so"

# A box with room leaves the Go build cache alone. Its df reports 1 TiB free, so the case does not read the free space
# of the machine the test runs on.
touch -d '3 hours ago' "$root/box/.cache/orrery/build/ab/new-a"
printf '#!/usr/bin/env bash\nprintf "Avail\\n1073741824\\n"\n' >"$root/boxbin/df"
chmod +x "$root/boxbin/df"
gate "$root/out" "$root/err" true
rm -f "$root/boxbin/df"
expect_status 0 "a box with room runs the command"
expect "a box with room keeps an old Go cache entry" test -e "$root/box/.cache/orrery/build/ab/new-a"
expect_no_line "$root/err" 'trimming the Go build cache' "a box with room trims nothing"

# A remote command that exits 255 itself is the command's result, not a lost box.
gate "$root/out" "$root/err" bash -c 'exit 255'
expect_status 255 "a command's own 255 comes back as 255"

# A brace expansion in the command is bash's to expand on the box: systemd-run, given --expand-environment=no, leaves the
# wrap and the command's arguments as they are, so the command prints what its own shell makes of ${x%c}.
gate "$root/out" "$root/err" bash -c 'x=abc; echo "[${x%c}]"'
expect_status 0 "a command with a brace expansion returns its status"
expect_line "$root/out" '^\[ab\]$' "the wrap and the command reach the box's shell as systemd-run was given them"

# A box that mounts no fleet cache runs the command as it is; one with a cache root runs it under
# scripts/box-cache.sh run with that root, and the command's output and status come back through it.
cat >"$work/scripts/box-cache.sh" <<'EOF'
#!/usr/bin/env bash
echo "$1 $2" >>"$FAKE_ROOT/box-cache.calls"
shift 2
exec "$@"
EOF
chmod +x "$work/scripts/box-cache.sh"
rm -f "$root/box-cache.calls"
gate "$root/out" "$root/err" true
expect_status 0 "a box with no fleet cache runs the command"
expect "a box with no fleet cache runs no box cache" test ! -e "$root/box-cache.calls"
export ORRERY_BOX_CACHE_ROOT="$root/fleet"
gate "$root/out" "$root/err" bash -c 'echo cached-ran; exit 6'
unset ORRERY_BOX_CACHE_ROOT
expect_status 6 "a cached run returns the command's status"
expect_line "$root/out" '^cached-ran$' "a cached run's output comes back"
expect_line "$root/box-cache.calls" "^run $root/fleet\$" "a box with a cache root runs the command under box-cache.sh run"
rm "$work/scripts/box-cache.sh"

# ORRERY_GATE_BASE: when it is set here, the command on the box sees the same value; when it is unset here, the command
# sees none. expect_base <value>: the command's stdout is that value, as one line and nothing else.
expect_base() {
    printf '%s\n' "$1" >"$root/base.want"
    cmp -s "$root/base.want" "$root/out"
}
base_print="$(cat <<'EOF'
printf '%s\n' "${ORRERY_GATE_BASE-unset}"
EOF
)"
export ORRERY_GATE_BASE="$head"
gate "$root/out" "$root/err" bash -c "$base_print"
unset ORRERY_GATE_BASE
expect_status 0 "a run with a commit-like ORRERY_GATE_BASE"
expect "a commit-like ORRERY_GATE_BASE reaches the command on the box unchanged" expect_base "$head"
gate "$root/out" "$root/err" bash -c "$base_print"
expect_status 0 "a run with an unset ORRERY_GATE_BASE"
expect "an unset ORRERY_GATE_BASE reaches the command on the box as none" expect_base unset
# A value of spaces, quotes, a $(...) substitution and a glob reaches the box as one exact word: the substitution's
# marker file is never made, here or on the box.
subst="$root/subst-ran"
base_value="two  words \"q\" 'r' \$(touch $subst) *"
export ORRERY_GATE_BASE="$base_value"
gate "$root/out" "$root/err" bash -c "$base_print"
unset ORRERY_GATE_BASE
expect_status 0 "a run with an ORRERY_GATE_BASE of spaces, quotes, a substitution and a glob"
expect "an ORRERY_GATE_BASE with spaces, quotes, a substitution and a glob arrives on the box as one exact word" \
    expect_base "$base_value"
expect "an ORRERY_GATE_BASE substitution never runs" test ! -e "$subst"

# ORRERY_GATE_REPORT: a box run brings the declared report back to the same path in the work tree once the command has
# ended, and returns the command's own status; a report the box does not have copies nothing and is not an error.
rm -f "$root/box/gate/$sub/build/report.txt" "$work/build/report.txt"
ORRERY_GATE_REPORT=build/report.txt gate "$root/out" "$root/err" bash -c 'mkdir -p build && echo report-ok >build/report.txt && exit 2'
expect_status 2 "a run with a declared report returns the command's status"
expect "a declared report is brought back to the same path in the work tree" grep -qx report-ok "$work/build/report.txt"
rm -f "$root/box/gate/$sub/build/report.txt" "$work/build/report.txt"
ORRERY_GATE_REPORT=build/report.txt gate "$root/out" "$root/err" bash -c 'exit 3'
expect_status 3 "a run whose declared report is missing returns the command's status"
expect "a missing report copies nothing" test ! -e "$work/build/report.txt"
expect_no_line "$root/err" 'could not bring' "a missing report is not an error"
# ORRERY_GATE_REPORT reaches the command on the box as ORRERY_GATE_BASE does: whether it is set and its value, each one
# word. expect_report <value>: the command's stdout is that value, as one line and nothing else.
expect_report() {
    printf '%s\n' "$1" >"$root/report.want"
    cmp -s "$root/report.want" "$root/out"
}
report_print="$(cat <<'EOF'
printf '%s\n' "${ORRERY_GATE_REPORT-unset}"
EOF
)"
ORRERY_GATE_REPORT=test-artifacts/check-changed.json gate "$root/out" "$root/err" bash -c "$report_print"
expect_status 0 "a run with a set ORRERY_GATE_REPORT"
expect 'a set ORRERY_GATE_REPORT reaches the command on the box unchanged' expect_report test-artifacts/check-changed.json
unset ORRERY_GATE_REPORT
gate "$root/out" "$root/err" bash -c "$report_print"
expect_status 0 "a run with an unset ORRERY_GATE_REPORT"
expect 'an unset ORRERY_GATE_REPORT reaches the command on the box as none' expect_report unset
# The command writes its report to whatever ORRERY_GATE_REPORT names on the box, not to a path of its own, and the file
# comes back to the same path in the work tree.
rm -f "$root/box/gate/$sub/build/written-report.json" "$work/build/written-report.json"
ORRERY_GATE_REPORT=build/written-report.json gate "$root/out" "$root/err" bash -c \
    'mkdir -p -- "$(dirname -- "$ORRERY_GATE_REPORT")" && echo report-ok >"$ORRERY_GATE_REPORT"'
expect_status 0 "a run whose command writes its report to ORRERY_GATE_REPORT"
expect 'a report the box command writes to $ORRERY_GATE_REPORT is brought back to the same path in the work tree' \
    grep -qx report-ok "$work/build/written-report.json"

# ORRERY_RUN_INFO: a run writes its machine, instance and load before its command starts, and appends its load when the
# command ends. The command copies the file as it starts, then waits on a FIFO the test opens only after it has read the
# file, so the file is read while the command still runs.
info_release="$root/info-release"
mkfifo "$info_release"
info_cmd=$(cat <<'EOF'
cat "$FAKE_ROOT/run-info" >"$FAKE_ROOT/run-info-start"
cat "$FAKE_ROOT/info-release" >/dev/null
EOF
)
rm -f "$root/run-info" "$root/run-info-start"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_INFO="$root/run-info" scripts/gate-remote.sh bash -c "$info_cmd"
info_pid=$spawned
appears "$root/run-info-start" '^load_start=' || fail "a box run never started its command with its run info written"
expect "a box run's run info names the orrery-gate kind and the box's CPU count while the command runs" \
    grep -qxF "machine=orrery-gate/$(nproc)" "$root/run-info"
expect "a box run's run info names the box as its instance while the command runs" grep -qxF "instance=fake-box" "$root/run-info"
expect "a box run's run info holds its load at the start while the command runs" \
    grep -qE '^load_start=[0-9]+\.[0-9]+$' "$root/run-info"
expect_no_line "$root/run-info" '^load_end=' "a box run's run info has no load at the end while the command runs"
expect "a box run's run info is written before its command starts" cmp -s "$root/run-info" "$root/run-info-start"
echo go >"$info_release"
ends "$info_pid"
expect_status 0 "a box run with ORRERY_RUN_INFO returns the command's status"
expect "a box run's run info gets its load when the command ends" grep -qE '^load_end=[0-9]+\.[0-9]+$' "$root/run-info"

# A run on a set destination writes the destination's host name, CPUs and memory to its run info before its command
# starts. The memory is the test host's MemTotal, which the box's fake reads from the same /proc/meminfo.
rm -f "$root/run-info" "$root/run-info-start"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_DEST=orrery@fake-box scripts/gate-remote.sh bash -c "$info_cmd"
info_pid=$spawned
appears "$root/run-info-start" '^load_start=' || fail "a set destination run never started its command with its run info written"
expect "a set destination's run info names the destination's host before the command starts" \
    grep -qxF "instance=fake-box" "$root/run-info-start"
expect "a set destination's run info names its CPU count before the command starts" \
    grep -qxF "cpus=$(nproc)" "$root/run-info-start"
expect "a set destination's run info names its memory before the command starts" \
    grep -qxF "mem_bytes=$(awk '/^MemTotal:/ { print $2 * 1024 }' /proc/meminfo)" "$root/run-info-start"
echo go >"$info_release"
ends "$info_pid"
expect_status 0 "a set destination run with ORRERY_RUN_INFO returns the command's status"

# A box with nvidia-smi writes its GPUs to the run info before its command starts: their count, their total memory in
# bytes, their utilization in GPUs and the memory they use in bytes. Its command's GPU use is sampled while it runs, and
# the run info gets the sampled totals when the command ends. The invented nvidia-smi answers the GPU query from
# $root/gpus.csv, the compute apps report from $root/apps.csv and the pmon report from $root/pmon.txt, and it touches
# $root/sampled whenever the compute apps are read. The run's own pids are the cgroup.procs of ORRERY_GATE_CGROUP, which
# lists two invented pids; the reports list those two and a third pid that is not in the scope, with more memory and sm.
# The test waits for the marker before it releases the command, so the sample taken for the command is read by then.
cat >"$root/nvidia-smi-invented" <<'EOF'
#!/bin/sh
case "$*" in
    "--query-gpu=memory.total,memory.used,utilization.gpu --format=csv,noheader,nounits") cat "$FAKE_ROOT/gpus.csv" ;;
    "--query-compute-apps=pid,used_memory --format=csv,noheader,nounits")
        touch "$FAKE_ROOT/sampled"
        cat "$FAKE_ROOT/apps.csv"
        ;;
    "pmon -s um -c 1") cat "$FAKE_ROOT/pmon.txt" ;;
    *) exit 1 ;;
esac
EOF
chmod +x "$root/nvidia-smi-invented"
printf '81920, 1024, 40\n40960, 2048, 60\n' >"$root/gpus.csv"
printf '4001, 1000\n4002, 2000\n9999, 90000\n' >"$root/apps.csv"
cat >"$root/pmon.txt" <<'EOF'
# gpu        pid  type    sm   mem   enc   dec   jpg   ofa    fb  ccpm   command
# Idx          #   C/G     %     %     %     %     %     %    MB    MB   name
    0       4001     C     0     0     0     0     -     -  1000     0   own
    0       4002     C     0     0     0     0     -     -  2000     0   own
    0       9999     C   100     0     0     0     -     -  90000    0   other
EOF
mkdir -p "$root/cgroup-gpu"
printf '4001\n4002\n' >"$root/cgroup-gpu/cgroup.procs"
rm -f "$root/run-info" "$root/run-info-start" "$root/sampled"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_DEST=orrery@fake-box \
    ORRERY_GATE_NVIDIA_SMI="$root/nvidia-smi-invented" ORRERY_GATE_CGROUP="$root/cgroup-gpu" scripts/gate-remote.sh bash -c "$info_cmd"
info_pid=$spawned
appears "$root/run-info-start" '^load_start=' || fail "a box with nvidia-smi never started its command with its run info written"
expect "a box with nvidia-smi's run info names its GPU count before the command starts" \
    grep -qxF "gpus=2" "$root/run-info-start"
expect "a box with nvidia-smi's run info names its GPUs' total memory before the command starts" \
    grep -qxF "vram_bytes=$(( (81920 + 40960) * 1048576 ))" "$root/run-info-start"
expect "a box with nvidia-smi's run info names its GPUs' utilization in GPUs before the command starts" \
    grep -qxF "gpu_busy=1.00" "$root/run-info-start"
expect "a box with nvidia-smi's run info names the GPUs' memory in use before the command starts" \
    grep -qxF "vram_used=$(( (1024 + 2048) * 1048576 ))" "$root/run-info-start"
appears "$root/sampled" || fail "a box with nvidia-smi never sampled its command's GPU use"
echo go >"$info_release"
ends "$info_pid"
expect_status 0 "a box with nvidia-smi returns the command's status"
expect_line "$root/run-info" '^gpu_usec=0$' \
    "a box with nvidia-smi's run info gives the command's GPU time from its own pids only, here 0 for their sm 0"
expect_line "$root/run-info" "^peak_vram_bytes=$(( (1000 + 2000) * 1048576 ))\$" \
    "a box with nvidia-smi's run info gives the command's memory peak from its own pids only"

# A box without nvidia-smi writes none of the GPU keys, neither before its command starts nor when it ends, and says
# nothing of its GPUs.
rm -f "$root/run-info" "$root/run-info-start"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_DEST=orrery@fake-box scripts/gate-remote.sh bash -c "$info_cmd"
info_pid=$spawned
appears "$root/run-info-start" '^load_start=' || fail "a box without nvidia-smi never started its command with its run info written"
expect_no_line "$root/run-info-start" '^(gpus|vram_bytes|gpu_busy|vram_used)=' "a box without nvidia-smi writes none of its GPU keys before the command starts"
expect_no_line "$root/err" 'GPUs' "a box without nvidia-smi says nothing of its GPUs"
echo go >"$info_release"
ends "$info_pid"
expect_status 0 "a box without nvidia-smi returns the command's status"
expect_no_line "$root/run-info" '^(gpus|vram_bytes|gpu_busy|vram_used|gpu_usec|peak_vram_bytes)=' \
    "a box without nvidia-smi writes none of its six GPU keys when the command ends"

# A box whose nvidia-smi cannot read its GPUs says so and writes none of the GPU keys it reads at its start; its command
# runs all the same.
printf '[Not Supported], 1024, 40\n' >"$root/gpus.csv"
rm -f "$root/run-info" "$root/run-info-start" "$root/sampled"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_DEST=orrery@fake-box \
    ORRERY_GATE_NVIDIA_SMI="$root/nvidia-smi-invented" ORRERY_GATE_CGROUP="$root/cgroup-gpu" scripts/gate-remote.sh bash -c "$info_cmd"
info_pid=$spawned
appears "$root/run-info-start" '^load_start=' || fail "a box whose nvidia-smi cannot read its GPUs never started its command with its run info written"
expect_line "$root/err" '^gate-remote: cannot read the GPUs of .* with nvidia-smi; the run info gets none of gpus, vram_bytes, gpu_busy or vram_used$' \
    "a box whose nvidia-smi cannot read its GPUs says so"
expect_no_line "$root/run-info-start" '^(gpus|vram_bytes|gpu_busy|vram_used)=' "a box whose nvidia-smi cannot read its GPUs writes none of its GPU keys"
appears "$root/sampled" || fail "a box whose nvidia-smi cannot read its GPUs never sampled its command's GPU use"
echo go >"$info_release"
ends "$info_pid"
expect_status 0 "a box whose nvidia-smi cannot read its GPUs returns the command's status"

# A run info file that cannot be written is said so, and the command's status is still its own.
ORRERY_RUN_INFO="$root/no-such-dir/run-info" gate "$root/out" "$root/err" bash -c 'exit 4'
expect_status 4 "a run whose run info cannot be written returns the command's status"
expect_line "$root/err" '^gate-remote: cannot write the run info to ' "a run whose run info cannot be written says so"

# has_measures <file>: the file holds each of a box run's measures, once, as an integer.
has_measures() {
    local key
    for key in run_usec cpu_usec peak_bytes cpus mem_bytes; do
        grep -qxE "$key=[0-9]+" "$1" || return 1
    done
}
# A box run's measures: the scope's CPU usage and memory peak are read from ORRERY_GATE_CGROUP, which the test makes a
# cgroup directory with those two files; the wall-clock time, CPU count and MemTotal are the box's own.
mkdir -p "$root/cgroup"
printf 'usage_usec 4321\nuser_usec 4000\nsystem_usec 321\n' >"$root/cgroup/cpu.stat"
echo 123456789 >"$root/cgroup/memory.peak"
printf 'some avg10=0.00 avg60=0.00 avg300=0.00 total=1111\n' >"$root/cgroup/cpu.pressure"
printf 'full avg10=0.00 avg60=0.00 avg300=0.00 total=2468\n' >>"$root/cgroup/cpu.pressure"
rm -f "$root/run-info"
ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_CGROUP="$root/cgroup" gate "$root/out" "$root/err" bash -c 'exit 6'
expect_status 6 "a box run whose measures are read returns the command's status"
expect "a box run's run info gains run_usec, cpu_usec, peak_bytes, cpus and mem_bytes with integer values once its command ends" \
    has_measures "$root/run-info"
expect_line "$root/run-info" '^cpu_usec=4321$' "a box run's run info takes cpu_usec from the scope's CPU usage"
expect_line "$root/run-info" '^peak_bytes=123456789$' "a box run's run info takes peak_bytes from the scope's memory peak"
expect_line "$root/run-info" '^held_usec=2468$' "the destination scope's held time is in the run info as held_usec"
expect_line "$root/run-info" "^cpus=$(nproc)\$" "a box run's run info takes cpus from the box's CPU count"
expect_line "$root/run-info" '^load_end=' "a box run's run info is finished when its command ends"

# A measure the box cannot read is left out with a line on stderr; the command's status is still its own.
mkdir -p "$root/cgroup-partial"
printf 'usage_usec 77\n' >"$root/cgroup-partial/cpu.stat"
rm -f "$root/run-info"
ORRERY_RUN_INFO="$root/run-info" ORRERY_GATE_CGROUP="$root/cgroup-partial" gate "$root/out" "$root/err" bash -c 'exit 5'
expect_status 5 "a box run whose peak cannot be read returns the command's status"
expect_line "$root/err" '^gate-remote: cannot read peak_bytes for the run info ' "a box run says which measure it cannot read"
expect_line "$root/run-info" '^cpu_usec=77$' "a box run still writes the measures it can read"
expect_no_line "$root/run-info" '^peak_bytes=' "a box run leaves out the measure it cannot read"

# gone <pid>: true once the process has ended; the scope's stop signals it, so wait for its exit with waitpid, which
# watches the process itself, bounded only by the guard. waitpid returns at the exit, before the parent reaps it, so a
# zombie (exited, awaiting its reap) counts as ended: it is not running, and the reap comes a moment later.
gone() {
    waitpid -e "$1" 2>/dev/null || true
    local state
    state="$(sed -n 's/^.*) \(.\).*/\1/p' "/proc/$1/stat" 2>/dev/null)" || true
    [ -z "$state" ] || [ "$state" = Z ]
}

# The command runs in its own scope, which is stopped when the run ends: a child the command left behind ends with it,
# and the checkout's lock is free once the run is over.
rm -f "$root/scopes" "$root/stops"
leave=$(cat <<'EOF'
sleep infinity </dev/null >/dev/null 2>&1 &
echo "$!" >"$FAKE_ROOT/orphan-left"
exit 9
EOF
)
gate "$root/out" "$root/err" bash -c "$leave"
expect_status 9 "a run in a scope returns the command's status"
unit="$(awk 'NR == 1 { print $1 }' "$root/scopes" 2>/dev/null)"
expect "the run gets its own orrery-gate scope" test -n "$unit" -a "${unit#orrery-gate-}" != "$unit"
expect "the run's scope is stopped when it ends" grep -qxF "$unit" "$root/stops"
expect "a child the command left behind ends with the run" gone "$(cat "$root/orphan-left")"
expect "the checkout's lock is free after the run" flock -n "$root/box/gate/$sub.lock" true

# flock -o: only flock holds the lock, so a process that escapes the scope (here, into its own session) does not hold
# it, and the next run in the checkout starts.
escape=$(cat <<'EOF'
setsid sleep infinity </dev/null >/dev/null 2>&1 &
echo "$!" >"$FAKE_ROOT/orphan-escaped"
EOF
)
gate "$root/out" "$root/err" bash -c "$escape"
expect_status 0 "a run that leaves an escaped process"
expect "the escaped process outlives the fake scope" kill -0 "$(cat "$root/orphan-escaped")"
expect "an escaped process does not hold the checkout's lock" flock -n "$root/box/gate/$sub.lock" true
# holds_no <pid> <path>: the process has no descriptor open on the path.
holds_no() {
    local fd
    for fd in /proc/"$1"/fd/*; do
        [ "$(readlink "$fd" 2>/dev/null)" != "$2" ] || return 1
    done
}
expect "the escaped process holds no descriptor of the lock" \
    holds_no "$(cat "$root/orphan-escaped")" "$root/box/gate/$sub.lock"
if flock -n "$root/box/gate/$sub.lock" true; then
    gate "$root/out" "$root/err" true
    expect_status 0 "the next run in the checkout starts"
else
    fail "the next run in the checkout would wait on the lock the escaped process holds"
fi
kill "$(cat "$root/orphan-escaped")"

# An ORRERY_GATE_DEST that does not answer ends the run with the environment exit.
touch "$root/down-orrery@fake-down"
ORRERY_GATE_DEST=orrery@fake-down gate "$root/out" "$root/err" true
expect_status 75 "a set destination that does not answer ends with exit 75"
expect_line "$root/err" '^gate-remote: ORRERY_GATE_DEST orrery@fake-down did not answer; environment result, not a test failure \(exit 75\)$' "a set destination that does not answer says so, with its cause"

# A set destination that cannot be prepared, or cannot set up its checkout, ends the run with 75 and a line naming it and
# the cause.
touch "$root/no-push"
ORRERY_GATE_DEST=orrery@fake-box gate "$root/out" "$root/err" bash -c 'exit 5'
rm -f "$root/no-push"
expect_status 75 "a set destination that cannot be prepared ends with exit 75"
expect_line "$root/err" '^gate-remote: orrery@fake-box could not be prepared; environment result, not a test failure \(exit 75\)$' "a set destination that cannot be prepared says so, with its cause"

touch "$root/box/gate/$sub/.git/index.lock"
ORRERY_GATE_DEST=orrery@fake-box gate "$root/out" "$root/err" bash -c 'exit 6'
rm -f "$root/box/gate/$sub/.git/index.lock"
expect_status 75 "a set destination that cannot set up its checkout ends with exit 75"
expect_line "$root/err" '^gate-remote: orrery@fake-box could not set up its checkout; environment result, not a test failure \(exit 75\)$' "a set destination that cannot set up its checkout says so, with its cause"

# A set destination that stops answering while it is prepared is not replaced: its push fails, it stops answering, and the
# run ends with 75 and a line naming it.
echo and-down >"$root/no-push"
ORRERY_GATE_DEST=orrery@fake-box gate "$root/out" "$root/err" bash -c 'exit 5'
rm -f "$root/no-push" "$root/down-orrery@fake-box"
expect_status 75 "a set destination lost while it is prepared ends with exit 75"
expect_line "$root/err" 'orrery@fake-box stopped answering while it was prepared' "a set destination lost while it is prepared says so"
expect_line "$root/err" '^gate-remote: ORRERY_GATE_DEST orrery@fake-box did not answer; environment result, not a test failure \(exit 75\)$' "a set destination lost while it is prepared says so, with its cause"

touch "$root/no-user-manager"
ORRERY_GATE_DEST=orrery@fake-box gate "$root/out" "$root/err" bash -c 'exit 8'
rm -f "$root/no-user-manager"
expect_status 75 "a set destination with no user manager for the scope ends with exit 75"
expect_line "$root/err" "^gate-remote: orrery@fake-box has no user manager for the run's scope; environment result, not a test failure \(exit 75\)\$" "a set destination with no user manager for the scope says so, with its cause"

# A set destination that goes away mid-run ends the run with 75 and a line naming it.
echo box-gone >"$root/drop-run"
ORRERY_GATE_DEST=orrery@fake-box gate "$root/out" "$root/err" bash -c 'exit 1'
rm -f "$root/drop-run" "$root/box-down"
expect_status 75 "a set destination that goes away mid-run ends with exit 75"
expect_line "$root/err" 'orrery@fake-box went away after the command started.*environment result, not a test failure \(exit 75\)' "a set destination that goes away mid-run says so, with its cause"

# The connection drops but the box still answers: also 75, without this run's exit record.
echo keep >"$root/drop-run"
gate "$root/out" "$root/err" bash -c 'exit 1'
expect_status 75 "a dropped connection is an environment result"
expect_line "$root/err" 'lost the connection to orrery@fake-box after .*environment result' "a dropped connection says so"
rm "$root/drop-run"

# The run lives apart from its connections. talk writes 20 numbered lines to stdout and to stderr, holds until the test
# writes to $root/talk-hold, writes 20 more, then exits with its argument. Every cut below falls within the first 20
# lines, so the connection drops while the run goes on, and the lines after the hold come only over the connections
# made after the drop.
talk=$(cat <<'EOF'
for i in $(seq 1 40); do
    echo "out line $i"
    echo "err line $i" >&2
    [ "$i" -ne 20 ] || cat "$FAKE_ROOT/talk-hold" >/dev/null
done
exit "$1"
EOF
)
mkfifo "$root/talk-hold"
printf 'out line %d\n' $(seq 1 40) >"$root/want-out"
printf 'err line %d\n' $(seq 1 40) >"$root/want-err"
dropped_line="gate-remote: the connection to orrery@fake-box dropped; reconnecting for up to ${recover_secs}s to collect the run"
reconnected_line="gate-remote: reconnected to orrery@fake-box; the run's output goes on from where it stopped"

# collected_once <what>: the run's stdout is the command's, byte for byte, and its stderr, without the lines saying the
# connection dropped and came back (which a drop in the middle of a line puts inside it), holds the command's lines
# once each and in order.
collected_once() {
    local err
    if cmp -s "$root/want-out" "$root/out"; then
        pass "$1: stdout arrives whole and once"
    else
        fail "$1: stdout differs from the command's:"
        diff "$root/want-out" "$root/out" | sed "s/^/    /" >&2 || true
    fi
    err="$(cat "$root/err")"
    err="${err//"$dropped_line"$'\n'/}"
    err="${err//"$reconnected_line"$'\n'/}"
    if grep '^err line' <<<"$err" | cmp -s "$root/want-err" -; then
        pass "$1: stderr arrives whole and once"
    else
        fail "$1: stderr differs from the command's:"
        sed 's/^/    /' "$root/err" >&2
    fi
}

# box_procs: what still runs on the fake box, a process whose working directory is in it, one "<pid> <command>" a line.
box_procs() {
    local p cwd
    for p in $(pgrep -u "$(id -u)" .); do
        cwd="$(readlink "/proc/$p/cwd" 2>/dev/null)" || continue
        [[ $cwd == "$root/box"* ]] || continue
        echo "$p $(tr '\0' ' ' <"/proc/$p/cmdline" 2>/dev/null | cut -c1-120)"
    done
}
# box_idle: true once nothing runs on the fake box: it waits with waitpid for what runs there to end, and looks again
# for what started meanwhile. What still runs when the guard ends the test is listed by the cleanup.
box_idle() {
    local pids
    while pids="$(box_procs | awk '{ print $1 }')"; [ -n "$pids" ]; do
        # shellcheck disable=SC2086 # one word per pid
        waitpid -e $pids 2>/dev/null || true
    done
}

# talk_dropped <status>: runs talk through the script with recover_secs to reconnect in, waits until the script says
# its connection dropped (by then the connections that dropped have ended; a drop in the middle of a line puts the
# saying inside it, so only its end is anchored), lets talk go on, and waits for the run, its status in $rc.
talk_dropped() {
    spawn "$root/out" "$root/err" "$work" env ORRERY_GATE_COLLECT_SECS="$recover_secs" scripts/gate-remote.sh \
        bash -c "$talk" _ "$1"
    appears "$root/err" "$dropped_line\$" || fail "the run never said its connection dropped"
    echo go >"$root/talk-hold"
    ends "$spawned"
}

# The connection carrying stdout drops in the middle of a line while the box stays up: the run goes on, the script
# reconnects and resumes at the byte after the last one shown, and a passing run passes.
echo "out 37" >"$root/cut-stream"
talk_dropped 0
expect_status 0 "a passing run whose connection dropped returns its status"
collected_once "a passing run whose connection dropped"
expect "the drop happened" test ! -s "$root/cut-stream"
expect_line "$root/err" "^$dropped_line\$" "a dropped connection says it reconnects"
expect_line "$root/err" "^$reconnected_line\$" "a dropped connection says it reconnected"
# before_line <file> <first> <second>: the first line that is <first> comes before the one that is <second>.
before_line() {
    local a b
    a="$(grep -nxF -- "$2" "$1" | head -n 1 | cut -d: -f1)"
    b="$(grep -nxF -- "$3" "$1" | head -n 1 | cut -d: -f1)"
    [ -n "$a" ] && [ -n "$b" ] && [ "$a" -lt "$b" ]
}
expect "a reconnect is said as the output comes back, before the rest of it" \
    before_line "$root/err" "$reconnected_line" "err line 40"
expect_line "$root/err" '^gate-remote: bash .*exited 0 after [0-9]+s on orrery@fake-box$' "a run collected after a drop reports its exit"
expect_no_line "$root/err" 'environment result' "a run collected after a drop is no environment result"
expect "nothing of a collected run is left on the box" box_idle

# The connection carrying stderr drops in the middle of a line: a failing run fails with its own status.
echo "err 45" >"$root/cut-stream"
talk_dropped 3
expect_status 3 "a failing run whose connection dropped returns its status"
collected_once "a failing run whose connection dropped"
expect "the stderr drop happened" test ! -s "$root/cut-stream"
expect_no_line "$root/err" 'environment result' "a failing run collected after a drop is no environment result"

# The connections drop again and again, each time somewhere else.
printf 'out 37\nerr 45\nout 100\nerr 1\nout 0\n' >"$root/cut-stream"
talk_dropped 5
expect_status 5 "a run whose connections dropped again and again returns its status"
collected_once "a run whose connections dropped again and again"
expect "every drop happened" test ! -s "$root/cut-stream"
expect "nothing of a run collected after many drops is left on the box" box_idle

# The box goes away while the run goes on (a spot interruption): 75 once the reconnects give up.
echo "out 37 box-gone" >"$root/cut-stream"
gate "$root/out" "$root/err" bash -c "$talk" _ 0
expect_status 75 "a box gone after a drop is an environment result"
expect_line "$root/err" 'went away after the command started.*spot interruption.*environment result, not a test failure \(exit 75\)' "a box gone after a drop says so"
rm -f "$root/box-down"
# The script gave up with talk still held on the box; let it go on to its end.
echo go >"$root/talk-hold"
expect "the run on a box that went away ends on its own" box_idle

# Read the manager's installed trap and check that its registered scope owns this child.
# Only then can the command announce readiness to the test.
await_forwarding=$(cat <<'EOF'
read -r unit group handler <"$FAKE_ROOT/forward-ready" || exit 1
[[ $handler == *'kill -QUIT'* ]] || exit 1
[[ $group == "$(awk '{print $5}' /proc/$$/stat)" ]] || exit 1
grep -Fx "$unit $group" "$FAKE_ROOT/scopes" >"$FAKE_ROOT/child-scope" || exit 1
EOF
)

# long: a command that says it started, records its pid, and runs until it is stopped.
long=$(cat <<'EOF'
echo "$$" >"$FAKE_ROOT/long-pid"
exec sleep infinity
EOF
)
# long_run: starts long from the work tree in the background and waits until it runs on the box.
long_run() {
    rm -f "$root/long-pid"
    spawn "$root/out" "$root/err" "$work" scripts/gate-remote.sh bash -c "$long"
    appears "$root/long-pid" '^[0-9]+$'
}
# hold_clock: stops the fake clock until release_clock, so a run's reconnects wait, neither giving up nor going on, while
# the test waits for the run to start on the box. hold-clock runs as a process of its own, so no run inherits its lock.
hold_clock() {
    rm -f "$root/clock-held"
    "$root/bin/hold-clock" &
    clock_holder=$!
    appears "$root/clock-held" || fail "the fake clock was never held"
}
release_clock() {
    echo go >"$root/clock-release"
    wait "$clock_holder" || true
}

# runner_pid: the box-side runner of the work tree's run.
runner_pid() {
    local p
    for p in $(pgrep -f orrery-gate-runner); do
        if [ "$(readlink "/proc/$p/cwd" 2>/dev/null)" = "$root/box/gate/$sub" ] \
            && awk -v RS='\0' 'NR == 4 && $0 == "orrery-gate-runner" { found = 1 } END { exit !found }' "/proc/$p/cmdline"; then
            echo "$p"
        fi
    done
}

# Every connection that streams the run fails while the box answers and the run goes on: 75 once the reconnects give
# up, and the run that could not be collected is stopped. The clock is held until the run has started on the box, since
# the reconnects would otherwise give up, and stop the run, before it starts.
echo keep >"$root/drop-run"
rm -f "$root/stops"
hold_clock
mkfifo "$root/forward-ready"
long="$await_forwarding"$'\n'"$long" long_run
uncollected=$(<"$root/long-pid")
read -r unit group <"$root/child-scope"
rm "$root/forward-ready" "$root/child-scope"
release_clock
rc=""
ends "$spawned"
rm "$root/drop-run"
expect "a run that could not be collected ends with 75" test "${rc:-none}" = 75
expect_line "$root/err" '^gate-remote: lost the connection to orrery@fake-box after the command started and could not collect the run within 2s; environment result, not a test failure \(exit 75\)$' "a run that could not be collected says so"
expect "the scope of a run that could not be collected is stopped" grep -Fxq "$unit" "$root/stops"
# A no-block stop returns before the group has exited. Observe successful delivery to this
# scope, then both exits, before checking the child's process state.
appears "$root/signalled" "^$unit $group$"
waitpid -e "$group" "$uncollected"
pass "failed collection: scoped TERM and exit of leader and child before gone check"
expect "a run that could not be collected is stopped on the box" gone "$uncollected"
expect "nothing of a run that could not be collected is left on the box" box_idle

# The run's runner is killed on the box, so the run never records an exit: 75, saying so, and what is left of the run
# is stopped.
long_run
runner="$(runner_pid)"
expect "the run's runner is found" test -n "$runner"
[ -z "$runner" ] || kill -KILL "$runner"
rc=""
ends "$spawned"
expect "a run that recorded no exit ends with 75" test "${rc:-none}" = 75
expect_line "$root/err" '^gate-remote: the run on orrery@fake-box ended without recording its exit \(it was killed there\); environment result, not a test failure \(exit 75\)$' "a run that recorded no exit says so"
expect "what is left of a run that recorded no exit is stopped" gone "$(cat "$root/long-pid")"
expect "nothing of a run that recorded no exit is left on the box" box_idle

# The script itself is stopped (TERM to it alone) while the run goes on: the run on the box is stopped too.
long_run
kill -TERM "$spawned"
rc=""
ends "$spawned"
expect "a stopped run ends with 143" test "${rc:-none}" = 143
expect "stopping the script stops the run on the box" gone "$(cat "$root/long-pid")"
expect "nothing of a stopped run is left on the box" box_idle

# stop_signals_since <line>: the signals of the run's stops the fake ssh logged after its first <line> lines, in order.
stop_signals_since() {
    { tail -n +"$(($1 + 1))" "$root/ssh.log" | grep -oE 'orrery-gate-stop .* (QUIT|TERM)$' | awk '{ print $NF }'; } \
        | paste -sd, - || true
}

# The holder's stop comes as QUIT to the script's group: the box's run gets the QUIT, the command writes its dump there,
# and the script goes on collecting, so the dump comes back and the run's status with it.
dumping=$(cat <<'EOF'
sleep 1000 >/dev/null 2>&1 &
s=$!
trap 'echo dumped; kill $s; exit 3' QUIT
echo "$$" >"$FAKE_ROOT/long-pid"
while :; do wait $s; done
EOF
)
rm -f "$root/long-pid"
# The script starts with QUIT at its default, as the holder starts it: a job of this shell would begin with QUIT ignored,
# and the script could not trap it.
mkfifo "$root/forward-ready"
spawn "$root/out" "$root/err" "$work" env --default-signal=QUIT scripts/gate-remote.sh bash -c "$await_forwarding"$'\n'"$dumping"
appears "$root/long-pid" '^[0-9]+$'
expect "QUIT: scope registered and forwarding trap ready before child announced readiness" test -s "$root/child-scope"
rm "$root/forward-ready" "$root/child-scope"
kill -QUIT -- "-$spawned"
rc=""
ends "$spawned"
expect_status 3 "a QUIT to the script ends the run with the command's status"
expect_line "$root/out" '^dumped$' "a QUIT to the script brings the command's dump back"
expect "nothing of a run stopped by QUIT is left on the box" box_idle

# A TERM to the script stops the run with TERM alone: the box gets no QUIT for it.
long_run
before="$(wc -l <"$root/ssh.log")"
kill -TERM "$spawned"
rc=""
ends "$spawned"
expect "a TERM to the script sends the box TERM alone" test "$(stop_signals_since "$before")" = TERM

# The script's own stop (here, a run whose runner is killed, so it records no exit) sends the box QUIT, then TERM.
long_run
runner="$(runner_pid)"
expect "the runner of a run the script stops itself is found" test -n "$runner"
before="$(wc -l <"$root/ssh.log")"
[ -z "$runner" ] || kill -KILL "$runner"
rc=""
ends "$spawned"
expect "the script's own stop sends QUIT, then TERM" test "$(stop_signals_since "$before")" = QUIT,TERM
expect "nothing of a run the script stopped itself is left on the box" box_idle

# The script is killed outright (SIGKILL, no cleanup) while the run goes on: the next run from the work tree stops the
# one left running before it syncs, then runs.
long_run
kill -KILL -- "-$spawned"
wait "$spawned" 2>/dev/null || true
left="$(cat "$root/long-pid")"
expect "a run whose script was killed goes on on the box" kill -0 "$left"
gate "$root/out" "$root/err" bash -c 'exit 4'
expect_status 4 "the run after a killed one returns its status"
expect_line "$root/err" '^gate-remote: stopping run [0-9-]+ on .*, left running by a run that is gone$' "the run after a killed one says it stops the one left running"
expect "the run left running is stopped" gone "$left"
expect "nothing of a run left running is left on the box" box_idle

# work2: a second work tree of the fixture, which the cases below run from beside work.
git -C "$work" worktree add -q "$root/work2"

# Box-side runs. The box's fake just runs $root/just-<recipe>; the fake `just check` says it started, then holds its run
# until the test writes to the work tree's release FIFO, so a run it holds is still running. Only the guard bounds that
# hold, and stopping the run's scope ends it.
cat >"$root/boxbin/just" <<'EOF'
#!/usr/bin/env bash
recipe="$1"
shift
exec "$FAKE_ROOT/just-$recipe" "$@"
EOF
cat >"$root/just-check" <<'EOF'
#!/usr/bin/env bash
tree="${PWD##*/}"
tree="${tree%-*}"
touch "$FAKE_ROOT/started-$tree"
cat "$FAKE_ROOT/release-$tree" >/dev/null
EOF
chmod +x "$root/boxbin/just" "$root/just-check"
mkfifo "$root/release-work" "$root/release-work2"

# check_in <tree>: starts `just check` from the work tree in the background, its output in $root/<tree>.out and .err.
check_in() {
    rm -f "$root/started-$1"
    spawn "$root/$1.out" "$root/$1.err" "$root/$1" scripts/gate-remote.sh just check
}

# Two `just check` runs start on the box at once: neither says it is queued, and both are still running while both are
# held, each until the test writes its release FIFO.
check_in work
pid_a=$spawned
check_in work2
pid_b=$spawned
expect "the first just check starts on the box" appears "$root/started-work"
expect "the second just check starts on the box while the first is held" appears "$root/started-work2"
expect "both just checks are still running" kill -0 "$pid_a" "$pid_b"
expect_line "$root/work.err" '^gate-remote: running just check on orrery@fake-box \(load ' "the first just check says it runs on the box"
expect_line "$root/work2.err" '^gate-remote: running just check on orrery@fake-box \(load ' "the second just check says it runs on the box"
expect_no_line "$root/work.err" 'queued' "the first just check does not say it is queued"
expect_no_line "$root/work2.err" 'queued' "the second just check does not say it is queued"
echo released >"$root/release-work"
echo released >"$root/release-work2"
ends "$pid_a"
expect_status 0 "the first just check ends with its status"
ends "$pid_b"
expect_status 0 "the second just check ends with its status"

# Two runs prepare one fresh box at once. The box's object store is made anew with a pre-receive hook that holds the
# first push to reach it after receive-pack has read its ref updates and before it writes them, the point where two
# pushes at once refused each other's new refs ("reference already exists"). Once the other run's push has either
# finished (its refs are in the store) or is waiting for the box's push lock, the held push goes on, and both runs
# must prepare the box and run there.
store="$root/box/gate/objects.git"
rm -rf -- "$store" "$root/push-held" "$root/push-holding"
git init -q --bare "$store"
cat >"$store/hooks/pre-receive" <<'EOF'
#!/usr/bin/env bash
cat >/dev/null
if mkdir "$FAKE_ROOT/push-held" 2>/dev/null; then
    touch "$FAKE_ROOT/push-holding"
    cat "$FAKE_ROOT/push-release" >/dev/null
fi
EOF
chmod +x "$store/hooks/pre-receive"
mkfifo "$root/push-release"
# push_settled: the push that is not held has finished (a tag is in the store) or waits for the push lock (a second
# flock on it runs).
push_settled() {
    git -C "$store" rev-parse -q --verify refs/tags/v0.0.1 >/dev/null \
        || [ "$(pgrep -fc 'flock -o gate/objects.lock git-receive-pack' || true)" -ge 2 ]
}
# other_push_settled: true once push_settled holds. The tag lands in the store's refs/tags and the flock opens the push
# lock in gate, so the wait follows those two directories' events.
other_push_settled() {
    await "$store/refs/tags" "$root/box/gate" -- push_settled
}
pair=()
for tree in work work2; do
    spawn "$root/$tree.out" "$root/$tree.err" "$root/$tree" scripts/gate-remote.sh bash -c 'exit 0'
    pair+=("$spawned")
done
expect "one prepare's push is held in the box's store" appears "$root/push-holding"
expect "the other prepare's push finished or waits for the box's push lock" other_push_settled
echo released >"$root/push-release"
for i in 0 1; do
    tree=work
    [ "$i" -eq 0 ] || tree=work2
    rc=0
    wait "${pair[$i]}" || rc=$?
    expect "a run that prepared the fresh box alongside another ends with its status ($tree)" test "$rc" -eq 0
    expect_line "$root/$tree.err" '^gate-remote: running bash .* on orrery@fake-box \(' "a run that prepared the fresh box alongside another runs there ($tree)"
    expect_no_line "$root/$tree.err" 'could not be prepared| here \(' "a run that prepared the fresh box alongside another never runs here ($tree)"
done

# Pulse samples (ORRERY_RUN_PULSE). The cgroup the samples read is the test's own: its memory.current says 4096 bytes, and its
# cgroup.procs is what the command writes. The command writes its pid to $root/pulse-pid, then holds until the test writes
# $root/pulse-release. pulse_n: the count of the pulse file's sample; pulse_past <n>: the file's sample counts past n.
cgroup_pulse="$root/cgroup-pulse"
mkdir -p "$cgroup_pulse"
echo 4096 >"$cgroup_pulse/memory.current"
mkfifo "$root/pulse-release" "$root/lock-release"
pulse_n() {
    local n
    n="$(sed -n 's/^n=//p' "$root/pulse" 2>/dev/null | head -n 1 || true)"
    echo "${n:-0}"
}
pulse_past() {
    [ "$(pulse_n)" -gt "$1" ]
}
pulse_cmd=$(cat <<'EOF'
echo "$$" >"$FAKE_ROOT/pulse-pid"
echo "$$" >"$FAKE_ROOT/cgroup-pulse/cgroup.procs"
cat "$FAKE_ROOT/pulse-release" >/dev/null
EOF
)

# A run that waits for the work tree's lock writes a waiting sample before its command starts: the lock is held here by the
# test until the test releases it, so the command cannot have started while the sample is there.
rm -f "$root/lock-held" "$root/cmd-started" "$root/pulse"
flock "$root/run/orrery-gate-$sub.lock" sh -c ': >"$FAKE_ROOT/lock-held" && exec cat "$FAKE_ROOT/lock-release" >/dev/null' &
lock_holder=$!
appears "$root/lock-held" || fail "the work tree's lock was never held"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" scripts/gate-remote.sh bash -c 'touch "$FAKE_ROOT/cmd-started"'
pulse_run=$spawned
appears "$root/pulse" '^waiting=' || fail "the run never wrote a waiting sample"
expect "a waiting sample is written before the command starts" test ! -e "$root/cmd-started"
echo go >"$root/lock-release"
wait "$lock_holder" || true
ends "$pulse_run"
expect_status 0 "a run that waited for the work tree's lock"

# The command's samples come from the destination while it runs: a sample of its scope has the memory the test gives it,
# and a proc line for the command's own pid, read while the command is still held.
pulse_shows() {
    holds "$root/pulse" '^memory=4096$' && holds "$root/pulse" "^proc=$1 "
}
rm -f "$root/pulse" "$root/pulse-pid" "$cgroup_pulse/cgroup.procs"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_pulse" \
    scripts/gate-remote.sh bash -c "$pulse_cmd"
pulse_run=$spawned
appears "$root/pulse-pid" || fail "the command never started on the box"
expect "samples reach ORRERY_RUN_PULSE while the command runs on the destination" \
    await "$root" -- pulse_shows "$(cat "$root/pulse-pid")"
echo go >"$root/pulse-release"
ends "$pulse_run"
expect_status 0 "a run whose samples reach ORRERY_RUN_PULSE"

# The script's own samplers, the pulse watch and gpu_watch, are started by the command's shell beside it. The command
# lists its siblings, which are those two, and writes them with its own pid to the scope's cgroup.procs: a sample shows the
# command and none of its siblings.
samplers_absent() {
    local p
    [ -s "$root/siblings" ] || return 1
    while read -r p; do
        if holds "$root/pulse" "^proc=$p "; then return 1; fi
    done <"$root/siblings"
    return 0
}
samplers_cmd=$(cat <<'EOF'
pgrep -P "$PPID" | grep -vx "$$" >"$FAKE_ROOT/siblings"
{ echo "$$"; cat "$FAKE_ROOT/siblings"; } >"$FAKE_ROOT/cgroup-pulse/cgroup.procs"
echo "$$" >"$FAKE_ROOT/pulse-pid"
cat "$FAKE_ROOT/pulse-release" >/dev/null
EOF
)
rm -f "$root/pulse" "$root/pulse-pid" "$root/siblings" "$cgroup_pulse/cgroup.procs"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_pulse" \
    ORRERY_GATE_NVIDIA_SMI="$root/nvidia-smi-invented" scripts/gate-remote.sh bash -c "$samplers_cmd"
pulse_run=$spawned
appears "$root/pulse-pid" || fail "the command never started on the box with its samplers"
appears "$root/pulse" "^proc=$(cat "$root/pulse-pid") " || fail "the command's samples never showed its own process"
expect "the script's own samplers are absent from the samples" samplers_absent
echo go >"$root/pulse-release"
ends "$pulse_run"
expect_status 0 "a run whose samplers were listed"

# The pulse connection drops while the command runs on: the run reconnects, and the samples go on past the count the test
# saw at the drop.
echo "pulse 10" >"$root/cut-stream"
rm -f "$root/pulse" "$root/pulse-pid" "$cgroup_pulse/cgroup.procs"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_pulse" \
    ORRERY_GATE_COLLECT_SECS="$recover_secs" scripts/gate-remote.sh bash -c "$pulse_cmd"
pulse_run=$spawned
appears "$root/pulse-pid" || fail "the command never started on the box before the drop"
appears "$root/err" "$dropped_line\$" || fail "the run never said its connection dropped"
drop_n="$(pulse_n)"
expect "samples go on after a dropped connection" await "$root" -- pulse_past "$drop_n"
echo go >"$root/pulse-release"
ends "$pulse_run"
expect_status 0 "a run whose pulse connection dropped"

# The byte totals in the samples. io_total is the total on the pulse file's io line, empty when the sample has none.
io_total() {
    sed -n 's/^io=\([0-9]*\) [0-9]*$/\1/p' "$root/pulse" 2>/dev/null | head -n 1 || true
}
# io_shows: the sample has an io line that counts no unreadable process, and a total of at least the megabyte the command
# wrote to /dev/null before it was listed.
io_shows() {
    local total
    total="$(io_total)"
    holds "$root/pulse" '^io=[0-9]+ 0$' && [ -n "$total" ] && [ "$total" -ge 1048576 ]
}
io_cmd=$(cat <<'EOF'
printf '%1048576s' '' >/dev/null
echo "$$" >"$FAKE_ROOT/pulse-pid"
echo "$$" >"$FAKE_ROOT/cgroup-pulse/cgroup.procs"
cat "$FAKE_ROOT/pulse-release" >/dev/null
EOF
)
rm -f "$root/pulse" "$root/pulse-pid" "$cgroup_pulse/cgroup.procs"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_pulse" \
    scripts/gate-remote.sh bash -c "$io_cmd"
io_run=$spawned
appears "$root/pulse-pid" || fail "the command never started on the box for its byte totals"
expect "the destination's byte totals are in its samples" await "$root" -- io_shows
echo go >"$root/pulse-release"
ends "$io_run"
expect_status 0 "a run whose samples carry byte totals"

# A reaped child's bytes. The command lists itself and a child that writes 2 MiB to /dev/null and holds. Once the sample
# counts the child, the command reaps it, which the kernel answers by adding the child's bytes to the command's io, and
# lists the command alone. From then on the total holds the 2 MiB once: not twice, and not dropped.
fold_base_ready() {
    holds "$root/pulse" "^proc=$(cat "$root/pulse-pid") " && [ -n "$(io_total)" ]
}
fold_counted() {
    local total
    total="$(io_total)"
    holds "$root/pulse" "^proc=$1 " && [ -n "$total" ] && [ "$total" -ge $(($2 + 2097152)) ]
}
fold_reaped() {
    holds "$root/pulse" "^proc=$1 " && ! holds "$root/pulse" "^proc=$2 "
}
fold_once() {
    local total delta
    total="$(io_total)"
    delta=$((total - $1))
    [ "$delta" -ge 2097152 ] && [ "$delta" -lt 4194304 ]
}
cgroup_fold="$root/cgroup-fold"
mkdir -p "$cgroup_fold"
echo 4096 >"$cgroup_fold/memory.current"
fold_cmd=$(cat <<'EOF'
echo "$$" >"$FAKE_ROOT/pulse-pid"
echo "$$" >"$FAKE_ROOT/cgroup-fold/cgroup.procs"
cat "$FAKE_ROOT/child-go" >/dev/null
bash -c 'printf "%2097152s" "" >/dev/null; cat "$FAKE_ROOT/child-release" >/dev/null' &
child=$!
echo "$child" >"$FAKE_ROOT/child-pid"
printf '%s\n%s\n' "$$" "$child" >"$FAKE_ROOT/cgroup-fold/cgroup.procs"
wait "$child"
echo "$$" >"$FAKE_ROOT/cgroup-fold/cgroup.procs"
cat "$FAKE_ROOT/pulse-release" >/dev/null
EOF
)
rm -f "$root/pulse" "$root/pulse-pid" "$root/child-pid" "$root/child-go" "$root/child-release" "$cgroup_fold/cgroup.procs"
mkfifo "$root/child-go" "$root/child-release"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_fold" \
    scripts/gate-remote.sh bash -c "$fold_cmd"
fold_run=$spawned
appears "$root/pulse-pid" || fail "the command never started on the box for a reaped child"
await "$root" -- fold_base_ready
base="$(io_total)"
echo go >"$root/child-go"
appears "$root/child-pid" || fail "the command never started its child"
child="$(cat "$root/child-pid")"
await "$root" -- fold_counted "$child" "$base"
echo go >"$root/child-release"
await "$root" -- fold_reaped "$(cat "$root/pulse-pid")" "$child"
expect "a reaped child's 2 MiB is added to the reported total once" fold_once "$base"
echo go >"$root/pulse-release"
ends "$fold_run"
expect_status 0 "a run whose reaped child was counted"

# A child whose parent is outside the scope: the command reaps the child but does not list itself, so the child's 2 MiB is
# not taken up by any process of the sample. Once the child has departed, the total keeps its bytes.
kept_cmd=$(cat <<'EOF'
bash -c 'printf "%2097152s" "" >/dev/null; cat "$FAKE_ROOT/child-release" >/dev/null' &
child=$!
echo "$child" >"$FAKE_ROOT/child-pid"
echo "$child" >"$FAKE_ROOT/cgroup-kept/cgroup.procs"
wait "$child"
: >"$FAKE_ROOT/cgroup-kept/cgroup.procs"
cat "$FAKE_ROOT/pulse-release" >/dev/null
EOF
)
kept_counted() {
    local total
    total="$(io_total)"
    holds "$root/pulse" "^proc=$1 " && [ -n "$total" ] && [ "$total" -ge 2097152 ]
}
kept_departed() {
    [ -n "$(io_total)" ] && ! holds "$root/pulse" "^proc=$1 "
}
kept_once() {
    local total
    total="$(io_total)"
    [ -n "$total" ] && [ "$total" -ge 2097152 ] && [ "$total" -lt 4194304 ]
}
cgroup_kept="$root/cgroup-kept"
mkdir -p "$cgroup_kept"
echo 4096 >"$cgroup_kept/memory.current"
rm -f "$root/pulse" "$root/pulse-pid" "$root/child-pid" "$root/child-release" "$cgroup_kept/cgroup.procs"
mkfifo "$root/child-release"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_kept" \
    scripts/gate-remote.sh bash -c "$kept_cmd"
kept_run=$spawned
appears "$root/child-pid" || fail "the command never started its child outside the scope"
kept_child="$(cat "$root/child-pid")"
await "$root" -- kept_counted "$kept_child"
echo go >"$root/child-release"
await "$root" -- kept_departed "$kept_child"
expect "a child whose parent is outside the scope keeps its 2 MiB in the reported total" kept_once
echo go >"$root/pulse-release"
ends "$kept_run"
expect_status 0 "a run whose departed child was kept"

# A process whose io file cannot be read counts no bytes, and is counted in the unreadable count. ORRERY_GATE_PROC names a
# fake proc root: one listed process reads 1000 bytes and writes 2000, the other has no io file.
proc_fake="$root/proc-fake"
mkdir -p "$proc_fake/4101" "$proc_fake/4102"
echo "1000.00 0.00" >"$proc_fake/uptime"
echo "4101 (worker) S 1 4101 4101 0 -1 0 0 0 0 0 0 10 20 0 0 20 0 1 0 100 0 0" >"$proc_fake/4101/stat"
echo "4102 (idle) S 1 4102 4102 0 -1 0 0 0 0 0 0 10 20 0 0 20 0 1 0 100 0 0" >"$proc_fake/4102/stat"
echo worker >"$proc_fake/4101/comm"
echo idle >"$proc_fake/4102/comm"
printf 'rchar: 1000\nwchar: 2000\n' >"$proc_fake/4101/io"
cgroup_unread="$root/cgroup-unread"
mkdir -p "$cgroup_unread"
echo 4096 >"$cgroup_unread/memory.current"
printf '4101\n4102\n' >"$cgroup_unread/cgroup.procs"
rm -f "$root/pulse"
spawn "$root/out" "$root/err" "$work" env ORRERY_RUN_PULSE="$root/pulse" ORRERY_GATE_CGROUP="$cgroup_unread" \
    ORRERY_GATE_PROC="$proc_fake" scripts/gate-remote.sh bash -c "cat '$root/pulse-release' >/dev/null"
unread_run=$spawned
expect "a process whose io file cannot be read counts no bytes and is counted unreadable" \
    await "$root" -- holds "$root/pulse" '^io=3000 1$'
echo go >"$root/pulse-release"
ends "$unread_run"
expect_status 0 "a run with a process whose io file cannot be read"

if [ "$failures" -ne 0 ]; then
    echo "gate-remote-test: $failures failed" >&2
    exit 1
fi
echo "gate-remote-test: all passed"
