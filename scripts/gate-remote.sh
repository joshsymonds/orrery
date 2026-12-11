#!/usr/bin/env bash
#
# Runs a gate command (just check, just android-test, nix flake check, ...) on an orrery-gate fleet box, so heavy gates
# leave this machine's cores alone. It runs the command here only when no box can come up at all.
#
# Usage:
#   scripts/gate-remote.sh <command> [args...]
#       From the top of this git work tree:
#       1. finds the box. The destination is $ORRERY_GATE_DEST, or else the one line of the host file that `wake`
#          writes; the probe is ssh to it running `true` within five seconds. When the host file names no box or its box
#          does not answer, it says so, runs the wake command and waits for it to end (the wake's output goes to
#          ${XDG_RUNTIME_DIR:-/tmp}/orrery-gate-wake.log), then reads the host file again and probes the box it names.
#          The wait ends when the wake ends: with a box, with a launch that failed, or with a launch in progress that
#          failed. Only when no box answers after the wake does the command run here (step 6), with the wake's last line
#          as the reason. With $ORRERY_GATE_DEST set, that destination is the only box: it is never woken, and a run that
#          cannot use it ends with exit 75 and a line naming it and the cause (see Exit codes) where it would run here;
#       2. on the box, under ~/gate: removes the checkouts least recently prepared while 30 GB are not free (only one whose
#          lock is free and whose .meta is over 10 minutes old), makes the object store ~/gate/objects.git and this work
#          tree's checkout ~/gate/<dir>-<hash>, a repository whose objects come from the store, and reports the box's
#          load and CPU count;
#       3. pushes HEAD, origin/main and every tag into the store with --no-verify, so no push hook runs. The box runs the
#          push's receive-pack holding ~/gate/objects.lock (flock -o, so nothing receive-pack leaves running holds it),
#          so pushes from runs that prepare one box at once take turns: each sees the refs the one before it wrote, and a
#          ref already at the pushed commit is no update, where two pushes at once refused each other's new refs. The
#          wait for the lock ends when the push before it ends;
#       4. syncs the work tree into the checkout with rsync --delete, leaving out .git and every git-ignored path, so the
#          box never receives .env files or build output and keeps its own;
#       5. points the checkout's HEAD, origin/main and tags at this work tree's, rebuilds its index from HEAD plus this
#          work tree's staged changes, then runs the command, each argument one word and never evaluated, from the top of
#          the checkout through scripts/in-devenv, under a shell named orrery-gate-run (the box's busyCommand looks for
#          it), as soon as the checkout is ready (box_run below). The run holds the checkout's lock through flock -o, so
#          only flock holds it and nothing the command starts inherits it. The command runs in its own
#          systemd user scope, orrery-gate-<run>.scope, which is stopped when the run ends or is stopped: whatever the
#          command left behind (a timed-out test's daemons, a Gradle daemon) ends with it, since a process stays in its
#          scope's cgroup however it detaches. A box whose user manager does not answer runs nothing.
#          On a box that mounts the fleet S3 cache at ~/.cache/fleet, the command runs under
#          `scripts/box-cache.sh run ~/.cache/fleet/box`, which restores the Go caches an earlier box saved before it and
#          saves them after a command that exited 0 (see that script); $ORRERY_BOX_CACHE_ROOT on the box names another
#          cache root, and empty runs without one.
#          The run lives apart from every connection: one short connection starts it on the box in a session of its
#          own (host_launch), with its stdout and stderr in out and err in the checkout's .meta, beside its exit record,
#          and the output comes back over two more connections, one per log, each following its log until the run ends
#          (host_stream). Each byte shown here is counted, so when a connection drops the script reconnects, with
#          backoff (1, 2, 4, 8, then 16 s), and both logs go on from the byte after the last one shown: nothing is shown
#          twice or left out. It says so on stderr when a connection drops and when it is back. It gives up once
#          $ORRERY_GATE_COLLECT_SECS (default 120) pass without a connection that brings output, stays up 5 s or sees
#          the run end. A signal to this script (TERM, INT, HUP) stops the run on the box too, and a run left going by
#          a script killed outright is stopped by the next run from the work tree before it syncs (host_prepare);
#       6. a run here goes through $ORRERY_GATE_LOCAL (default /tmp/claude-1000/heavy when it is executable, else the
#          command runs directly).
#       When steps 2-4 fail because the box stopped answering, it goes back to step 1 once; when they fail on a box that
#       still answers, or fail a second time, the command runs here (with ORRERY_GATE_DEST set, it ends with exit 75
#       instead). Before the command starts it prints one line on
#       stderr, "gate-remote: running <command> on <destination>" or "gate-remote: running <command> here (<why>)", with
#       the load average and nproc of the machine that runs it; when it ends, "gate-remote: <command> exited <status>
#       after <seconds>s on <destination>|here".
#       Runs from one work tree take turns, holding ${XDG_RUNTIME_DIR:-/tmp}/orrery-gate-<dir>-<hash>.lock; runs from
#       different work trees share the box.
#
#   scripts/gate-remote.sh wake
#       Finds or launches the box and writes its destination, <user>@<name>, to the host file. One wake works at a time,
#       holding ${XDG_RUNTIME_DIR:-/tmp}/orrery-gate-wake.lock; a wake that finds the lock held prints "waiting for the
#       orrery-gate launch in progress" and blocks until the holder ends. A wake that waited takes the result the holder
#       recorded in orrery-gate-wake.result beside the lock: a box that answers ends it with that box, and a failed
#       launch ends it with the same failure, so concurrent wakes make one launch between them. A holder that ended
#       without a result leaves the waiter to find a box itself. Finding one, in order:
#       - the box the host file names, when it answers;
#       - a running orrery-gate box from `ec2 ls` that answers. `ec2 ls` lists the pending and running boxes alike: a listed
#         orrery-gate box that does not answer yet is waited for, and nothing is launched meanwhile. The wake polls it
#         every 10 s on ORRERY_GATE_CLOCK until it answers or `ec2 ls` no longer lists an orrery-gate box;
#       - `ec2 up orrery-gate --spot-only`, once: never on-demand, never retried. ec2's output goes to the wake's output
#         as it runs. A refused launch prints "gate-remote: orrery-gate launch refused: <ec2's last line>" and exits 1.
#
#   scripts/gate-remote.sh state
#       Prints one line on stdout saying where a capture would run now, and exits 0 whatever it finds. It probes the box
#       the host file names, or $ORRERY_GATE_DEST, as step 1 of a run does, and reads the wake's last result from
#       orrery-gate-wake.result beside the wake lock; it never runs the wake and never calls ec2 or launches a box. It
#       prints "up: <destination>" when a box answers and ORRERY_GATE_REMOTE is not 0. It prints
#       "down: <why>; a capture under box runs here" when ORRERY_GATE_REMOTE=0 or when the last wake failed (its refusal is
#       named; a run would try the wake once more). When $ORRERY_GATE_DEST does not answer it prints "down: ORRERY_GATE_DEST
#       <destination> did not answer; a capture under box ends with exit 75", since such a run never runs here. Otherwise,
#       when no box answers, it prints "asleep: <why>; a capture under box wakes one first".
#
# Environment (each command variable is split into words; the destination is appended as the last word):
#   ORRERY_GATE_DEST       ssh destination of the box, in place of the host file; with it set a run uses that box only:
#                          no host file, no wake and no run here
#   ORRERY_GATE_HOST_FILE  host file (default ${XDG_CONFIG_HOME:-$HOME/.config}/orrery/gate-host)
#   ORRERY_GATE_SSH        ssh command for every connection (default: ssh in batch mode, 5 s connect timeout, accept-new
#                          host keys, keepalives that notice a lost box within a minute)
#   ORRERY_GATE_PROBE      probe command (default: $ORRERY_GATE_SSH <destination> true)
#   ORRERY_GATE_WAKE       wake command, run with no destination (default: this script's `wake`)
#   ORRERY_GATE_LOCAL      prefix for a local run (default above; empty runs the command directly)
#   ORRERY_GATE_EC2        fleet tool `wake` calls (default ec2)
#   ORRERY_GATE_USER       user `wake` puts in the destination (default orrery)
#   ORRERY_GATE_COLLECT_SECS seconds a run keeps reconnecting after its connections drop before it gives up (default 120)
#   ORRERY_GATE_CLOCK      clock the reconnects read and wait on: `<clock> now` prints Unix seconds and
#                          `<clock> wait <seconds>` returns once that many have passed (default: date and sleep)
#   ORRERY_GATE_STOP_SECS  seconds a stop of the run waits for the box to answer (default 20; 0 waits without a bound)
#   ORRERY_GATE_REMOTE=0   never use the box
#   ORRERY_GATE_BASE       when set, passed to the command on the box, which sees the same value; none when unset
#   ORRERY_RUN_INFO        file the run writes before its command starts: machine=, instance= and load_start= (a box
#                          run also cpus= and mem_bytes=, its CPU count and memory in bytes; with nvidia-smi on the box,
#                          gpus=, its GPU count, vram_bytes=, its GPUs' total memory in bytes, gpu_busy=, its GPUs'
#                          utilization in GPUs (each GPU's utilization.gpu over 100, summed, so 40% and 60% give 1.00)
#                          and vram_used=, the memory they use in bytes; none without nvidia-smi), then load_end= when
#                          the command ends; a box's machine is orrery-gate/<nproc>, a run here's is <hostname>/<nproc>;
#                          a file that cannot be written is said so, and the run goes on. A box run also gets run_usec=
#                          (the command's wall-clock time, in microseconds), cpu_usec= and peak_bytes= (its scope's CPU
#                          usage and memory peak, in microseconds and bytes, read inside the scope), cpus= (the box's
#                          nproc) and mem_bytes= (its MemTotal, in bytes) once the command ends; with nvidia-smi on the
#                          box also gpu_usec= (the GPU time of the command's own processes, in microseconds, sampled
#                          while it runs) and peak_vram_bytes= (the most memory those processes used at once, in bytes);
#                          a value that cannot be read is left out, with one line on stderr, and the command's status is
#                          unchanged
#   ORRERY_GATE_CGROUP     the cgroup directory on the box that cpu_usec=, peak_bytes=, gpu_usec= and peak_vram_bytes=
#                          are read from (default: the cgroup of the command's scope, under /sys/fs/cgroup)
#   ORRERY_GATE_NVIDIA_SMI the nvidia-smi the box reads its GPUs with and samples the command's GPU use with (default:
#                          nvidia-smi on its PATH); a box without one writes none of the GPU keys
#   ORRERY_GATE_REPORT     path, relative to the work tree, of a file the command leaves in the box's checkout: passed
#                          to the command on the box, which sees the same value; none when unset. A box run copies the
#                          file back to the same path here after the command ends; a missing file copies none
#
# Exit codes: the command's status, wherever it ran, also when its connections dropped while the box stayed up and the
# run was collected after a reconnect. 75 is an environment result, and the line before it says which: the box went
# away after the command started (a spot interruption, for one; a wake starts so the next run finds the replacement
# box, unless ORRERY_GATE_DEST is set); the connections stayed down for $ORRERY_GATE_COLLECT_SECS while the box still
# answers (the run is stopped there); the run ended on the box without recording its exit, as when it was killed there
# (what is left of it is stopped); or the box no longer knows the run. It is never a test failure; run again. A checkout
# the box cannot set up in step 5, or a box without a user manager for the scope, runs the command here, and so does a
# box that cannot be prepared. With ORRERY_GATE_DEST set none of these runs the command here or wakes a box: each ends
# with 75, and the line before it names the destination and the cause; so does a destination that does not answer at
# the start. A signal that ends the script ends it with 128 + the signal. 2 for bad usage or outside a git work tree.

set -euo pipefail

environment_exit=75
self="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"

usage() {
    echo "usage: gate-remote.sh <command> [args...]" >&2
    echo "       gate-remote.sh wake" >&2
    echo "       gate-remote.sh state" >&2
    exit 2
}

read -ra ssh_cmd <<<"${ORRERY_GATE_SSH:-ssh -o BatchMode=yes -o ConnectTimeout=5 -o StrictHostKeyChecking=accept-new -o ServerAliveInterval=15 -o ServerAliveCountMax=4}"
host_file="${ORRERY_GATE_HOST_FILE:-${XDG_CONFIG_HOME:-$HOME/.config}/orrery/gate-host}"
runtime="${XDG_RUNTIME_DIR:-/tmp}"
wake_log="$runtime/orrery-gate-wake.log"
result_file="$runtime/orrery-gate-wake.result"

probe() {
    local -a command
    # A QUIT to this script's group is for the run, not for the probe: the probe ignores it, so it cannot look as if the
    # box were gone.
    (
        trap '' QUIT
        if [ -n "${ORRERY_GATE_PROBE:-}" ]; then
            read -ra command <<<"$ORRERY_GATE_PROBE"
            "${command[@]}" "$1" </dev/null >/dev/null 2>&1
        else
            "${ssh_cmd[@]}" "$1" true </dev/null >/dev/null 2>&1
        fi
    )
}

# The destination the host file names, or nothing.
host_file_dest() {
    local line=""
    if [ -s "$host_file" ]; then
        read -r line <"$host_file" || true
    fi
    printf '%s' "$line"
}

# Starts the wake detached and returns at once, so a box is coming up for the next run. The wake never inherits this
# run's work-tree lock (fd 8), so it never holds up the next run from this work tree.
start_wake() {
    local -a command
    read -ra command <<<"${ORRERY_GATE_WAKE:-$self wake}"
    echo "gate-remote: waking an orrery-gate box for the next run (log: $wake_log)" >&2
    setsid "${command[@]}" </dev/null >>"$wake_log" 2>&1 8>&- &
}

# Runs the wake in its own session and waits for it to end, so a run killed while it waits leaves the launch going.
# Its output goes to the wake log as it comes; wake_last is its last line.
wake_last=""
wait_for_wake() {
    local -a command
    local out status
    read -ra command <<<"${ORRERY_GATE_WAKE:-$self wake}"
    out="$(mktemp)"
    { setsid -w "${command[@]}" </dev/null 2>&1 8>&- && echo 0 >"$out.status" || echo "$?" >"$out.status"; } \
        | tee -a "$wake_log" >"$out" &
    wait "$!" || true
    status="$(cat "$out.status" 2>/dev/null || echo 1)"
    wake_last="$(tail -n 1 "$out")"
    wake_last="${wake_last#* gate-remote: }"
    rm -f -- "$out" "$out.status"
    return "$status"
}

# Sets dest to a box that answers, waiting for the wake when the known box does not; returns 1 with the reason in why
# when no box can come up.
dest=""
why=""
find_box() {
    if [ -n "${ORRERY_GATE_DEST:-}" ]; then
        dest="$ORRERY_GATE_DEST"
        probe "$dest" && return 0
        why="ORRERY_GATE_DEST $dest did not answer"
        return 1
    fi
    dest="$(host_file_dest)"
    if [ -n "$dest" ] && probe "$dest"; then
        return 0
    fi
    if [ -n "$dest" ]; then
        echo "gate-remote: $dest did not answer; waiting for an orrery-gate box (log: $wake_log)" >&2
    else
        echo "gate-remote: no gate box is known yet; waiting for an orrery-gate box (log: $wake_log)" >&2
    fi
    if ! wait_for_wake; then
        why="no orrery-gate box could come up: ${wake_last:-the wake failed}"
        return 1
    fi
    dest="$(host_file_dest)"
    if [ -n "$dest" ] && probe "$dest"; then
        return 0
    fi
    why="no orrery-gate box could come up: ${dest:-no box} did not answer after the wake"
    return 1
}

load_line() {
    local one five fifteen _
    read -r one five fifteen _ </proc/loadavg
    printf 'load %s %s %s, nproc %s' "$one" "$five" "$fifteen" "$(nproc)"
}

# Run info (ORRERY_RUN_INFO): the file the run's machine, instance and loads go to. run_info_file is set once the start
# is written, and run_info_box is the destination the run ran on (empty for a run here), which read the load at the end.
run_info_file=""
run_info_box=""

# load_percent <one-minute load> <cpus>: the load as a percent, the load average over the CPUs times 100, as
# internal/hostload.Read computes it, with two decimals. It fails when a value is not a number.
load_percent() {
    LC_ALL=C awk -v avg="$1" -v cpus="$2" 'BEGIN {
        if (avg !~ /^[0-9]+(\.[0-9]+)?$/ || cpus !~ /^[1-9][0-9]*$/) exit 1
        printf "%.2f\n", avg / cpus * 100
    }'
}

# box_load: the script the box runs to read its one-minute load average and nproc, printed as "<load> <nproc>".
box_load() {
    cat <<'EOF'
read -r one _ </proc/loadavg && echo "$one $(nproc)"
EOF
}

# here_load: this machine's one-minute load average and nproc, as box_load prints them.
here_load() {
    local one _
    read -r one _ </proc/loadavg || return 1
    echo "$one $(nproc)"
}

# gpu_info_lines <gpu line>: the run info lines for a box's GPUs, from the line host_prepare prints, "gpu <gpus> <vram
# bytes> <mean busy percent> <vram used bytes>". It fails when the line does not read.
gpu_info_lines() {
    local tag gpus vram busy used
    read -r tag gpus vram busy used <<<"$1" || return 1
    [ "$tag" = gpu ] || return 1
    [[ $gpus =~ ^[0-9]+$ && $vram =~ ^[0-9]+$ && $busy =~ ^[0-9]+(\.[0-9]+)?$ && $used =~ ^[0-9]+$ ]] || return 1
    printf 'gpus=%s\nvram_bytes=%s\ngpu_busy=%s\nvram_used=%s\n' "$gpus" "$vram" "$busy" "$used"
}

# run_info_begin <machine> <instance> <one-minute load> <cpus> <box or empty> <memory in bytes or empty> <gpu line or empty>:
# writes the run info before the command starts. A box run's CPU count and memory go in with it, and its GPUs when the
# box has nvidia-smi (none otherwise). A file that cannot be written is said so, and the run goes on without one.
run_info_begin() {
    [ -n "${ORRERY_RUN_INFO:-}" ] || return 0
    local start size="" gpus_text=""
    start="$(load_percent "$3" "$4")" || {
        echo "gate-remote: no load to write to $ORRERY_RUN_INFO; the run goes on" >&2
        return 0
    }
    if [ -n "$5" ]; then
        size="cpus=$4"$'\n'
        if [[ $6 =~ ^[0-9]+$ ]]; then
            size+="mem_bytes=$6"$'\n'
        else
            echo "gate-remote: cannot read the memory of $5 for the run info; the run info gets it when the run ends" >&2
        fi
        if [ -n "${7:-}" ]; then
            if gpus_text="$(gpu_info_lines "$7")"; then
                size+="$gpus_text"$'\n'
            else
                echo "gate-remote: cannot read the GPUs of $5 for the run info; the run info gets none of gpus, vram_bytes, gpu_busy or vram_used" >&2
            fi
        fi
    fi
    if printf 'machine=%s\ninstance=%s\nload_start=%s\n%s' "$1" "$2" "$start" "$size" >"$ORRERY_RUN_INFO" 2>/dev/null; then
        run_info_file="$ORRERY_RUN_INFO"
        run_info_box="$5"
    else
        echo "gate-remote: cannot write the run info to $ORRERY_RUN_INFO; the run goes on" >&2
    fi
}

# run_info_here: the run info of a run here, with its load from /proc/loadavg.
run_info_here() {
    local pair one cpus host
    pair="$(here_load)" || return 0
    read -r one cpus <<<"$pair" || return 0
    host="$(uname -n)"
    run_info_begin "$host/$cpus" "$host" "$one" "$cpus" "" ""
}

# run_info_end: appends the box run's measures, which the scope wrote on the box (run_usec, cpu_usec, peak_bytes, cpus,
# mem_bytes and, with nvidia-smi on the box, gpu_usec and peak_vram_bytes), then load_end, once the command has ended,
# read from the box it ran on or from this machine. Nothing is appended when the box no longer answers.
run_info_end() {
    [ -n "$run_info_file" ] || return 0
    local pair="" one cpus end usage=""
    if [ -n "$run_info_box" ]; then
        usage="$("${ssh_cmd[@]}" "$run_info_box" "cat $(printf '%q' "$remote.meta/usage")" </dev/null 2>/dev/null)" || usage=""
        if [ -n "$usage" ]; then
            printf '%s\n' "$usage" >>"$run_info_file" 2>/dev/null \
                || echo "gate-remote: cannot append the run's measures to $run_info_file" >&2
        else
            echo "gate-remote: cannot read the run's measures on $run_info_box; the run info gets none of run_usec, cpu_usec, peak_bytes, cpus, mem_bytes, gpu_usec or peak_vram_bytes" >&2
        fi
        pair="$("${ssh_cmd[@]}" "$run_info_box" "$(box_load)" </dev/null 2>/dev/null)" || pair=""
    else
        pair="$(here_load)" || pair=""
    fi
    read -r one cpus <<<"$pair" || return 0
    end="$(load_percent "$one" "$cpus")" || return 0
    printf 'load_end=%s\n' "$end" >>"$run_info_file" 2>/dev/null \
        || echo "gate-remote: cannot append the load to $run_info_file" >&2
}

started=0
finished() {
    echo "gate-remote: $(printf '%q ' "${@:3}")exited $1 after $(($(date +%s) - started))s $2" >&2
}

run_here() {
    local reason="$1"
    shift
    local -a prefix=()
    if [ -n "${ORRERY_GATE_LOCAL+set}" ]; then
        read -ra prefix <<<"$ORRERY_GATE_LOCAL"
    elif [ -x /tmp/claude-1000/heavy ]; then
        prefix=(/tmp/claude-1000/heavy)
    fi
    echo "gate-remote: running $(printf '%q ' "$@")here ($reason; $(load_line))" >&2
    run_info_here
    local status=0
    started="$(date +%s)"
    "${prefix[@]}" "$@" || status=$?
    finished "$status" here "$@"
    run_info_end
    exit "$status"
}

# fall_back <cause> <command...>: what a run does when its box cannot take it. Without ORRERY_GATE_DEST the command runs
# here, with the cause as its reason. With ORRERY_GATE_DEST set that destination is the only box, so nothing runs here:
# the run ends with the environment exit and a line naming the destination and the cause.
fall_back() {
    local cause="$1"
    shift
    if [ -n "${ORRERY_GATE_DEST:-}" ]; then
        echo "gate-remote: $cause; environment result, not a test failure (exit $environment_exit)" >&2
        exit "$environment_exit"
    fi
    run_here "$cause" "$@"
}

# The script the box runs as `bash -s -- <checkout> <free-kib>`: step 2. It touches the checkout's .meta before the
# prune, so the prune never takes the checkout being prepared, and removes a checkout only while holding its lock
# exclusively, which a running gate holds. When the box still has less than <free-kib> free after that prune, it
# deletes the Go build cache entries (~/.cache/orrery/build) no run has used in the last hour: Go refreshes an entry's
# time when it uses one, and a missing entry is only rebuilt, so a running gate loses nothing it needs. Its last line
# is "load <1> <5> <15> nproc <n>".
#
# A run of this checkout that is still going was left by a run here that is gone (one killed with SIGKILL, or one that
# gave up collecting it): runs from one work tree take turns, so nothing will collect it. It is stopped before the sync
# changes its files, and the prepare waits up to 30 s for it to end.
host_prepare() {
    cat <<'EOF'
set -eu
sub="$1"
keep="$2"
mkdir -p gate
cd gate
mkdir -p "$sub.meta"
touch "$sub.meta"
if [ -s "$sub.meta/runner" ] && ! flock -n -s "$sub.meta/runner.lock" true 2>/dev/null; then
    read -r old pid _ <"$sub.meta/runner" || true
    if [ -n "${pid:-}" ] && tr '\0' '\n' <"/proc/$pid/cmdline" 2>/dev/null | grep -qx orrery-gate-runner; then
        echo "gate-remote: stopping run $old on $(uname -n), left running by a run that is gone" >&2
        kill -QUIT -- "-$pid" 2>/dev/null || true
        flock -w 5 -s "$sub.meta/runner.lock" true || kill -TERM -- "-$pid" 2>/dev/null || true
        flock -w 30 -s "$sub.meta/runner.lock" true || kill -KILL -- "-$pid" 2>/dev/null || true
        systemctl --user stop "orrery-gate-$old.scope" 2>/dev/null || true
    fi
fi
find . -maxdepth 1 -name '*.meta' -mmin +10 -printf '%T@ %f\n' | sort -n | while read -r _ meta; do
    if [ "$(df --output=avail -k . | tail -n 1)" -ge "$keep" ]; then
        break
    fi
    stale="${meta%.meta}"
    flock -n -x "$stale.lock" rm -rf "./$stale" "./$meta" "./$stale.lock" || true
done
gocache="$HOME/.cache/orrery/build"
if [ -d "$gocache" ] && [ "$(df --output=avail -k . | tail -n 1)" -lt "$keep" ]; then
    echo "gate-remote: trimming the Go build cache on $(uname -n): under $((keep / 1024 / 1024)) GiB free" >&2
    find "$gocache" -mindepth 2 -type f -mmin +60 -delete 2>/dev/null || true
fi
[ -d objects.git ] || git init -q --bare objects.git
mkdir -p "$sub"
cd "$sub"
[ -d .git ] || git init -q
printf '%s\n' "$HOME/gate/objects.git/objects" >.git/objects/info/alternates
nvidia="${ORRERY_GATE_NVIDIA_SMI:-nvidia-smi}"
if command -v "$nvidia" >/dev/null 2>&1; then
    gpu="$("$nvidia" --query-gpu=memory.total,memory.used,utilization.gpu --format=csv,noheader,nounits 2>/dev/null \
        | awk -F', *' '
            $1 !~ /^[0-9]+$/ || $2 !~ /^[0-9]+$/ || $3 !~ /^[0-9]+$/ { bad = 1 }
            { n++; total += $1; used += $2; busy += $3 }
            END {
                if (bad || n == 0) exit 1
                printf "gpu %d %.0f %.2f %.0f\n", n, total * 1048576, busy / 100, used * 1048576
            }')" || gpu=""
    if [ -n "$gpu" ]; then
        echo "$gpu"
    else
        echo "gate-remote: cannot read the GPUs of $(uname -n) with nvidia-smi; the run info gets none of gpus, vram_bytes, gpu_busy or vram_used" >&2
    fi
fi
read -r one five fifteen _ </proc/loadavg
mem="$(sed -n 's/^MemTotal: *\([0-9]*\) kB/\1/p' /proc/meminfo)"
if [[ $mem =~ ^[0-9]+$ ]]; then mem=$((mem * 1024)); else mem=""; fi
echo "load $one $five $fifteen nproc $(nproc) mem $mem"
EOF
}

# What the box runs, holding the checkout's lock, as `bash -c <this> orrery-gate-run <unit> <usage> <command...>`.
#
# It runs the command in its own user scope, stopped whenever this shell ends, so nothing the command started outlives
# the run. The command runs in the background and this shell waits for it, so a hangup or TERM (a run that is stopped)
# is acted on at once. The scope's own shell writes the run's measures to <usage> once the command has ended, before
# the scope is removed (wrap below).
box_run() {
    cat <<'EOF'
unit="$1"
usage="$2"
shift 2
trap 'systemctl --user stop "$unit.scope" 2>/dev/null || true' EXIT
trap 'exit 129' HUP
trap 'exit 143' TERM
# The command runs under scripts/box-cache.sh run when the box mounts the fleet S3 cache, so a fresh box starts from the
# caches an earlier box saved. ORRERY_BOX_CACHE_ROOT names the cache root in place of the mount (empty: no cache).
if [ -n "${ORRERY_BOX_CACHE_ROOT+x}" ]; then
    cache_root="$ORRERY_BOX_CACHE_ROOT"
elif mountpoint -q "$HOME/.cache/fleet" 2>/dev/null; then
    cache_root="$HOME/.cache/fleet/box"
else
    cache_root=""
fi
if [ -n "$cache_root" ] && [ -x scripts/box-cache.sh ]; then
    set -- scripts/box-cache.sh run "$cache_root" "$@"
fi
# wrap is the scope's shell: it times the command, then reads the scope's CPU usage and memory peak (cgroup v2, of the
# cgroup this shell is in, unless ORRERY_GATE_CGROUP names it) before the scope is removed, and writes each measure it
# could read to $usage. A measure it cannot read is left out with a line on stderr. Its status is the command's.
# With nvidia-smi on the box, a sampler runs beside the command (gpu_watch in wrap) and is stopped once the command has
# ended, before the scope is removed; its totals are the GPU measures, gpu_usec and peak_vram_bytes.
wrap='usage=$1
shift
start=$(date +%s%6N)
cg=${ORRERY_GATE_CGROUP:-/sys/fs/cgroup$(sed -n "s/^0:://p" /proc/self/cgroup)}
nvidia=${ORRERY_GATE_NVIDIA_SMI:-nvidia-smi}
gpu_state="$usage.gpu"
gpu_stop=""
# gpu_read reads the GPU use of the run now. It takes the pids of the scope from its cgroup.procs and those of its child
# cgroups, reads the compute apps and pmon reports, and keeps only the rows of those pids. It sets own_sm to the sm
# percent of those rows summed and own_mib to their used memory in MiB summed. It fails, and the sample is skipped, when
# a report does not read.
gpu_read() {
    local p mib gpu type sm rest apps pmon pids
    declare -A own=()
    pids="$(find "$cg" -name cgroup.procs -exec cat {} +)" || return 1
    while read -r p; do
        [ -z "$p" ] || own[$p]=1
    done <<<"$pids"
    apps="$("$nvidia" --query-compute-apps=pid,used_memory --format=csv,noheader,nounits 2>/dev/null)" || return 1
    pmon="$("$nvidia" pmon -s um -c 1 2>/dev/null)" || return 1
    own_mib=0
    while IFS=", " read -r p mib; do
        [ -n "$p" ] && [ -n "${own[$p]:-}" ] || continue
        [[ $mib =~ ^[0-9]+$ ]] || return 1
        own_mib=$((own_mib + mib))
    done <<<"$apps"
    own_sm=0
    while read -r gpu p type sm rest; do
        [[ $gpu != \#* ]] || continue
        [ -n "$p" ] && [ -n "${own[$p]:-}" ] || continue
        [ "$sm" != - ] || sm=0
        [[ $sm =~ ^[0-9]+$ ]] || return 1
        own_sm=$((own_sm + sm))
    done <<<"$pmon"
}
# gpu_watch runs beside the command, in a shell of its own. Each sample that reads adds own_sm percent of the
# microseconds since the previous sample (so the total is in percent-microseconds) and raises the peak to own_mib in
# bytes when that is more. After each sample it writes "<percent-microseconds> <peak bytes>" to $gpu_state. A sample is
# taken about once a second; TERM ends the watch once the sample it is in has been read.
gpu_watch() {
    local prev now pct=0 peak=0 own_sm own_mib
    trap "gpu_stop=1" TERM
    prev=$(date +%s%6N)
    while [ -z "$gpu_stop" ]; do
        if gpu_read; then
            now=$(date +%s%6N)
            pct=$((pct + own_sm * (now - prev)))
            prev=$now
            if [ $((own_mib * 1048576)) -gt "$peak" ]; then peak=$((own_mib * 1048576)); fi
            echo "$pct $peak" >"$gpu_state"
        fi
        [ -n "$gpu_stop" ] || sleep 1
    done
}
# A QUIT to the group of the run reaches this shell as well as the command. The shell survives it, so it still writes the
# measures and the command status, and the command takes the QUIT for its own dump: a trap is reset to its default in
# what the shell starts.
trap : QUIT
gpu_pid=""
if command -v "$nvidia" >/dev/null 2>&1; then
    echo "0 0" >"$gpu_state"
    gpu_watch &
    gpu_pid=$!
fi
"$@"
status=$?
end=$(date +%s%6N)
if [ -n "$gpu_pid" ]; then
    kill -TERM "$gpu_pid" 2>/dev/null
    wait "$gpu_pid" 2>/dev/null
    read -r gpu_pct gpu_peak <"$gpu_state"
    rm -f "$gpu_state"
fi
: >"$usage"
measure() {
    if [[ $2 =~ ^[0-9]+$ ]]; then
        echo "$1=$2" >>"$usage"
    else
        echo "gate-remote: cannot read $1 for the run info ($3); the run info goes on without it" >&2
    fi
}
measure run_usec $((end - start)) "wall-clock time"
measure cpu_usec "$(sed -n "s/^usage_usec //p" "$cg/cpu.stat" 2>/dev/null)" "the scope CPU usage"
measure peak_bytes "$(cat "$cg/memory.peak" 2>/dev/null)" "the scope memory peak"
measure cpus "$(nproc)" "the CPU count"
mem="$(sed -n "s/^MemTotal: *\([0-9]*\) kB/\1/p" /proc/meminfo 2>/dev/null)"
[[ $mem =~ ^[0-9]+$ ]] && mem=$((mem * 1024))
measure mem_bytes "$mem" "MemTotal"
if [ -n "$gpu_pid" ]; then
    measure gpu_usec "${gpu_pct:+$((gpu_pct / 100))}" "the GPU time of the processes of the run"
    measure peak_vram_bytes "$gpu_peak" "the GPU memory peak of the processes of the run"
fi
exit $status'
# systemd-run starts under env --default-signal=QUIT: a command started with & in a shell without job control begins with
# QUIT ignored, and a non-interactive shell cannot trap a signal it was started with ignored, so the command could never
# trap the QUIT that asks it to dump. The default lets the command inherit QUIT at its default.
env --default-signal=QUIT systemd-run --user --scope --quiet --collect -p TimeoutStopSec=15 --unit="$unit" -- \
    scripts/in-devenv -c "$wrap" orrery-gate-run "$usage" "$@" &
wait "$!"
EOF
}

# The run on the box, detached from every connection, as
# `bash -c <this> orrery-gate-runner <run> <checkout> <box_run> <origin/main> <HEAD> <command...>` from the checkout, with
# its stdout and stderr in the .meta's out and err and the .meta's runner.lock held on fd 9, which it
# keeps for as long as it lives and closes for everything it starts. It points the checkout at HEAD, origin/main, the
# tags and the staged patch (step 5), checks that the user manager answers, then runs box_run holding the checkout's
# lock. It records "<run> <status>" in the .meta's exit, or "<run> setup" or "<run> noscope" when nothing ran, before
# it ends, so the record is there once the runner.lock is free. A run stopped with TERM records nothing.
host_runner() {
    cat <<'EOF'
id="$1"
sub="$2"
box_run="$3"
origin_main="$4"
head="$5"
shift 5
m="../$sub.meta"
usage="$(pwd)/$m/usage"
(
    git fetch -q --prune --no-write-fetch-head ../objects.git '+refs/tags/*:refs/tags/*' \
        && { [ -z "$origin_main" ] || git update-ref refs/remotes/origin/main "$origin_main"; } \
        && git update-ref --no-deref HEAD "$head" && git read-tree "$head" \
        && { [ ! -s "$m/staged.patch" ] || git apply --cached "$m/staged.patch"; } \
        && { git update-index -q --refresh || true; }
) 9>&- || {
    echo "$id setup" >"$m/exit"
    exit 1
}
systemctl --user show-environment >/dev/null 2>&1 9>&- || {
    echo "$id noscope" >"$m/exit"
    exit 1
}
flock -o -x "../$sub.lock" bash -c "$box_run" orrery-gate-run "orrery-gate-$id" "$usage" "$@" 9>&-
rc=$?
echo "$id $rc" >"$m/exit"
exit "$rc"
EOF
}

# What the box runs to start a run, as
# `bash -c <this> orrery-gate-launch <run> <checkout> <runner> <base set> <base value> <report set> <report value>
# <runner args...>`. The base words say whether ORRERY_GATE_BASE was set on this machine and what it held, and the report
# words do the same for ORRERY_GATE_REPORT: the runner and the command it runs see each variable exactly when it was
# set, and none of it otherwise, whatever the box's own environment holds. It starts the
# runner in a session of its own with its output in the .meta's out and err, so the run goes on whatever happens to the
# connection, and records "<run> <pid>" in the .meta's runner. A run that is already recorded there is never started
# again, so the launch can be repeated after a dropped connection. It ends at once; nothing it starts writes to the
# connection.
host_launch() {
    cat <<'EOF'
id="$1"
sub="$2"
runner="$3"
base_set="$4"
base_value="$5"
report_set="$6"
report_value="$7"
shift 7
cd "gate/$sub" || exit 1
m="../$sub.meta"
read -r current _ 2>/dev/null <"$m/runner" || current=""
[ "$current" != "$id" ] || exit 0
exec 9>"$m/runner.lock"
if ! flock -w 30 9; then
    echo "gate-remote: the run before this one still holds $m/runner.lock on $(uname -n)" >&2
    exit 1
fi
rm -f "$m/exit" "$m/out" "$m/err" "$m/usage"
: >"$m/out" && : >"$m/err" && echo "$id" >"$m/runner" || exit 1
if [ "$base_set" = 1 ]; then export ORRERY_GATE_BASE="$base_value"; else unset ORRERY_GATE_BASE; fi
if [ "$report_set" = 1 ]; then export ORRERY_GATE_REPORT="$report_value"; else unset ORRERY_GATE_REPORT; fi
setsid bash -c "$runner" orrery-gate-runner "$id" "$sub" "$@" </dev/null >>"$m/out" 2>>"$m/err" &
echo "$id $!" >"$m/runner.new" && mv "$m/runner.new" "$m/runner"
EOF
}

# What the box runs to stream one of the run's logs, as `bash -c <this> orrery-gate-stream <checkout> <run> out|err
# <bytes already shown>`. Its first line is "orrery-gate-stream <run> <state>": "running", then the log from the given
# byte until the run ends; "ended <record>", then the rest of the log, where the record is what the run recorded in the
# exit file ("<status>", "setup" or "noscope"; empty when it recorded nothing); or "unknown" when the box has no such
# run. Everything after that line is the log's bytes.
host_stream() {
    cat <<'EOF'
id="$2"
log="$3"
from="$(($4 + 1))"
if ! cd "gate/$1.meta" 2>/dev/null || ! read -r current _ 2>/dev/null <runner || [ "$current" != "$id" ]; then
    echo "orrery-gate-stream $id unknown"
    exit 0
fi
if flock -n -s runner.lock true 2>/dev/null; then
    record=""
    if read -r recorded rest <exit 2>/dev/null && [ "$recorded" = "$id" ]; then
        record="$rest"
    fi
    echo "orrery-gate-stream $id ended $record"
    exec tail -c "+$from" "$log"
fi
echo "orrery-gate-stream $id running"
# The watcher ends once the runner has, and tail reads the log once more after it ends. This shell stays tail's parent
# and reaps the watcher (were tail to replace it, as bash does with a last command, the watcher would stay a zombie
# that tail sees alive), so tail is not the last command.
flock -s runner.lock true </dev/null >/dev/null 2>&1 &
tail -q -s 0.2 --pid="$!" -c "+$from" -f "$log"
status=$?
# A watcher that ended while the runner lives (it could not wait on the lock) did not see the run end: a failed stream.
flock -n -s runner.lock true 2>/dev/null || exit 3
exit "$status"
EOF
}

# What the box runs to stop a run, as `bash -c <this> orrery-gate-stop <checkout> <run> <QUIT|TERM>`. QUIT goes to the run's
# group, so the command can write what it dumps on QUIT, and stops nothing else. TERM ends the runner's session (box_run's
# trap stops the command's scope) and stops the scope too, in case box_run is already gone.
host_stop() {
    cat <<'EOF'
cd "gate/$1.meta" 2>/dev/null || exit 0
read -r current pid _ <runner 2>/dev/null || exit 0
[ "$current" = "$2" ] && [ -n "$pid" ] || exit 0
if [ "$3" = QUIT ]; then
    kill -QUIT -- "-$pid" 2>/dev/null
    exit 0
fi
kill -TERM -- "-$pid" 2>/dev/null
systemctl --user stop --no-block "orrery-gate-$2.scope" 2>/dev/null
exit 0
EOF
}

# Steps 2-4 on dest; prepared holds the box's output.
prepared=""
prepare() {
    local ssh_line
    ssh_line="$(printf '%q ' "${ssh_cmd[@]}")"
    prepared="$("${ssh_cmd[@]}" "$dest" "bash -s -- $(printf '%q' "$sub") $((30 * 1024 * 1024))" <<<"$(host_prepare)")" \
        && GIT_SSH_COMMAND="$ssh_line" git push -q --force --no-verify \
            --receive-pack='flock -o gate/objects.lock git-receive-pack' "$dest:gate/objects.git" "${refs[@]}" \
        && rsync -a -e "$ssh_line" "$meta/" "$dest:$remote.meta/" \
        && rsync -a --delete -e "$ssh_line" --exclude=/.git --exclude=/.worktrees/ --filter=':- .gitignore' \
            ./ "$dest:$remote/"
}

# remote_command <script> <name> [args...]: the command line that runs the script on the box with `bash -c`, its $0
# the name and each argument one word.
remote_command() {
    local text="$1"
    shift
    printf 'bash -c %q' "$text"
    printf ' %q' "$@"
}

# The run's output as shown here: $collect/out and $collect/err hold every byte of the box's out and err logs shown so
# far, so a stream that reconnects starts at the byte after them, and nothing is shown twice or left out.
collect=""
run_id=""
collect_secs="${ORRERY_GATE_COLLECT_SECS:-120}"
stop_secs="${ORRERY_GATE_STOP_SECS:-20}"
# stop_grace is how long the command has to end on the QUIT of a stop the script decides itself, before its TERM: as long
# as the holder's grace, which it also gives a child on QUIT.
stop_grace=5
stream_pids=()

# The reconnects' clock: $ORRERY_GATE_CLOCK when it is set, so a test's fake clock decides when they give up, else date
# and sleep.
read -ra clock_cmd <<<"${ORRERY_GATE_CLOCK:-}"
clock_now() {
    if [ "${#clock_cmd[@]}" -eq 0 ]; then
        date +%s
    else
        "${clock_cmd[@]}" now
    fi
}
clock_wait() {
    if [ "${#clock_cmd[@]}" -eq 0 ]; then
        sleep "$1"
    else
        "${clock_cmd[@]}" wait "$1"
    fi
}

shown_bytes() {
    echo "$(($(stat -c %s "$collect/out") + $(stat -c %s "$collect/err")))"
}

# read_stream <out|err>: passes one stream connection's output on to stdout or stderr. The box's first line,
# "orrery-gate-stream <run> <state>", goes to $collect/<log>.state, and every byte after it is shown and appended to
# $collect/<log>. Output that does not start with that line did not come from the stream and is shown as it is. After a
# drop ($collect/lost), the stderr stream says the run is back as its first line arrives, before its output goes on.
read_stream() {
    local line fd=1
    [ "$1" = out ] || fd=2
    if IFS= read -r line; then
        if [[ $line == "orrery-gate-stream $run_id "* ]]; then
            printf '%s\n' "${line#"orrery-gate-stream $run_id "}" >"$collect/$1.state"
            if [ "$1" = err ] && [ -e "$collect/lost" ]; then
                rm -f -- "$collect/lost"
                echo "gate-remote: reconnected to $dest; the run's output goes on from where it stopped" >&2
            fi
            exec tee -a "$collect/$1" >&"$fd"
        fi
        printf '%s\n' "$line" >&"$fd"
    fi
    exec cat >&"$fd"
}

# One attempt to stream both logs from the bytes already shown. Each log has a connection of its own, so the box's
# stderr never mixes with ssh's own messages. When one connection fails the other is ended too, so both reconnect
# together. streamed is 1 when both connections ended as the box ended them.
streamed=0
stream_logs() {
    local log first other status failed=0 hold_out hold_err
    local -a readers=()
    local -A ssh_pid=()
    stream_pids=()
    for log in out err; do
        rm -f -- "$collect/$log.fifo" "$collect/$log.state"
        mkfifo "$collect/$log.fifo"
    done
    # This shell holds each FIFO open for reading and writing while its connection runs, so neither the reader's open nor
    # the connection's waits for the other, whichever of them the machine schedules first; each child closes both held
    # descriptors, so they keep no FIFO open. Closing them once the connections have ended ends each reader's input.
    exec {hold_out}<>"$collect/out.fifo" {hold_err}<>"$collect/err.fifo"
    for log in out err; do
        read_stream "$log" <"$collect/$log.fifo" {hold_out}>&- {hold_err}>&- &
        readers+=("$!")
        stream_pids+=("$!")
        "${ssh_cmd[@]}" "$dest" "$(remote_command "$(host_stream)" orrery-gate-stream "$sub" "$run_id" "$log" \
            "$(stat -c %s "$collect/$log")")" </dev/null >"$collect/$log.fifo" {hold_out}>&- {hold_err}>&- &
        ssh_pid[$log]=$!
        stream_pids+=("$!")
    done
    # A QUIT's trap interrupts a wait, which then sets no first (it stays unset) and returns above 128 while both connections
    # run, so the wait is repeated until one of them ends.
    while :; do
        status=0
        wait -n -p first "${ssh_pid[out]}" "${ssh_pid[err]}" || status=$?
        if [ -n "${first:-}" ] || [ "$status" -le 128 ]; then break; fi
    done
    other="${ssh_pid[out]}"
    [ "${first:-}" != "$other" ] || other="${ssh_pid[err]}"
    if [ "$status" -ne 0 ]; then
        failed=1
        kill -TERM "$other" 2>/dev/null || true
    fi
    wait_ended "$other"
    [ "$waited" -eq 0 ] || failed=1
    exec {hold_out}>&- {hold_err}>&-
    wait_ended "${readers[@]}"
    stream_pids=()
    streamed=$((1 - failed))
}

# wait_ended <pid>...: waits until each pid has ended, and leaves the status of the last one in waited. A trapped signal
# interrupts a wait at once, with a status above 128 while the pid still runs, so the wait is then repeated.
wait_ended() {
    local pid
    waited=0
    for pid in "$@"; do
        while :; do
            waited=0
            wait "$pid" 2>/dev/null || waited=$?
            if [ "$waited" -le 128 ] || ! kill -0 "$pid" 2>/dev/null; then break; fi
        done
    done
}

# Stops this run on the box, as far as the box answers within $stop_secs (timeout reads 0 as no bound). $1 is the signal:
# QUIT reaches the run's group there and the run goes on to its end, TERM stops the run.
stop_remote() {
    timeout --foreground "$stop_secs" "${ssh_cmd[@]}" "$dest" "$(remote_command "$(host_stop)" orrery-gate-stop "$sub" "$run_id" "$1")" \
        </dev/null >/dev/null 2>&1 || true
}

# Stops this run on the box as the script decides itself (a limit or a failure of its own): QUIT first, so the command can
# write what it dumps on QUIT, then TERM once stop_grace has passed.
stop_own() {
    stop_remote QUIT
    clock_wait "$stop_grace" || true
    stop_remote TERM
}

# Collecting is over: a signal no longer stops the run on the box.
stop_collecting() {
    trap - TERM INT HUP
}

# bring_report: copies ORRERY_GATE_REPORT, a path relative to the work tree, from the box's checkout to the same path
# here. A file the box does not have copies nothing; a copy that fails is said so, and the exit stays the command's.
bring_report() {
    [ -n "${ORRERY_GATE_REPORT:-}" ] || return 0
    local ssh_line
    ssh_line="$(printf '%q ' "${ssh_cmd[@]}")"
    rsync -aR --ignore-missing-args -e "$ssh_line" "$dest:$remote/./$ORRERY_GATE_REPORT" ./ </dev/null \
        || echo "gate-remote: could not bring $ORRERY_GATE_REPORT back from $dest" >&2
}

run_remote() {
    local top head origin_main launch round
    if ! top="$(git rev-parse --show-toplevel 2>/dev/null)"; then
        echo "gate-remote: not inside a git work tree" >&2
        exit 2
    fi
    cd "$top"

    if [ "${ORRERY_GATE_REMOTE:-1}" = 0 ]; then
        run_here "ORRERY_GATE_REMOTE=0" "$@"
    fi

    sub="$(basename "$top")-$(printf '%s' "$top" | sha256sum | cut -c1-8)"
    remote="gate/$sub"
    head="$(git rev-parse HEAD)"
    origin_main="$(git rev-parse -q --verify refs/remotes/origin/main || true)"
    refs=("$head:refs/gate/$sub" "+refs/tags/*:refs/tags/*")
    if [ -n "$origin_main" ]; then
        refs+=("$origin_main:refs/heads/origin-main")
    fi

    # The staged changes travel beside the checkout, never inside it, so they are not files of the tree.
    meta="$(mktemp -d)"
    trap 'rm -rf -- "$meta"' EXIT
    git diff --cached --binary >"$meta/staged.patch"

    exec 8>"$runtime/orrery-gate-$sub.lock"
    if ! flock -n 8; then
        echo "gate-remote: another run from this work tree holds the box's checkout; waiting" >&2
        flock 8
    fi

    for round in 1 2; do
        if ! find_box; then
            exec 8>&-
            fall_back "$why" "$@"
        fi
        if prepare; then
            break
        fi
        if [ "$round" -eq 2 ] || probe "$dest"; then
            exec 8>&-
            fall_back "$dest could not be prepared" "$@"
        fi
        echo "gate-remote: $dest stopped answering while it was prepared" >&2
    done
    local one five fifteen cpus mem gpu_line
    read -r _ one five fifteen _ cpus _ mem <<<"$(tail -n 1 <<<"$prepared")"
    gpu_line="$(grep -m 1 '^gpu ' <<<"$prepared" || true)"

    run_id="$(date +%s)-$$-$RANDOM"
    collect="$meta/collect"
    mkdir "$collect"
    : >"$collect/out"
    : >"$collect/err"
    # ORRERY_GATE_BASE reaches the command on the box as whether it is set and its value, each one word.
    local base_set=0
    if [ -n "${ORRERY_GATE_BASE+set}" ]; then base_set=1; fi
    # ORRERY_GATE_REPORT reaches the command on the box the same way.
    local report_set=0
    if [ -n "${ORRERY_GATE_REPORT+set}" ]; then report_set=1; fi
    launch="$(remote_command "$(host_launch)" orrery-gate-launch "$run_id" "$sub" "$(host_runner)" \
        "$base_set" "${ORRERY_GATE_BASE-}" "$report_set" "${ORRERY_GATE_REPORT-}" \
        "$(box_run)" "$origin_main" "$head" "$@")"

    echo "gate-remote: running $(printf '%q ' "$@")on $dest (load $one $five $fifteen, nproc $cpus)" >&2
    run_info_begin "orrery-gate/$cpus" "${dest##*@}" "$one" "$cpus" "$dest" "$mem" "$gpu_line"
    started="$(date +%s)"
    # A signal while the run is collected ends its connections and stops the run on the box, as the connection's end
    # stopped it when the run lived and died with its connection.
    trap 'stop_collecting; kill -TERM "${stream_pids[@]}" 2>/dev/null || true; stop_remote TERM; run_info_end; exit 143' TERM
    trap 'stop_collecting; kill -TERM "${stream_pids[@]}" 2>/dev/null || true; stop_remote TERM; run_info_end; exit 130' INT
    trap 'stop_collecting; kill -TERM "${stream_pids[@]}" 2>/dev/null || true; stop_remote TERM; run_info_end; exit 129' HUP
    # A QUIT is the holder's first word on a stop: it is passed on to the run's group on the box, and collection goes on, so
    # the command's dump comes back and the run's status with it. The TERM that follows stops the run.
    trap 'stop_remote QUIT' QUIT
    local launched=0 deadline=0 delay=1 now begun shown connected out_state err_state record="" state
    while :; do
        begun="$(clock_now)"
        shown="$(shown_bytes)"
        if [ "$launched" -eq 0 ] && "${ssh_cmd[@]}" "$dest" "$launch" </dev/null; then
            launched=1
        fi
        connected=0
        streamed=0
        out_state=""
        err_state=""
        if [ "$launched" -eq 1 ]; then
            stream_logs
            out_state="$(cat "$collect/out.state" 2>/dev/null || true)"
            err_state="$(cat "$collect/err.state" 2>/dev/null || true)"
            if [ -n "$out_state" ] && [ -n "$err_state" ]; then
                connected=1
            fi
        fi
        now="$(clock_now)"
        # The run is being collected again once a connection brings output, stays up for 5 s or ends as the box ends
        # it; a connection that fails at once each time counts towards the bound.
        if [ "$connected" -eq 1 ] && { [ "$streamed" -eq 1 ] || [ "$(shown_bytes)" -gt "$shown" ] || [ $((now - begun)) -ge 5 ]; }; then
            deadline=0
            delay=1
        fi
        if [ "$streamed" -eq 1 ] && [ "$connected" -eq 1 ]; then
            if [ "$out_state" = unknown ] || [ "$err_state" = unknown ]; then
                stop_collecting
                echo "gate-remote: $dest no longer knows the run (its checkout was removed or replaced); environment result, not a test failure (exit $environment_exit)" >&2
                run_info_end
                exit "$environment_exit"
            fi
            # Both logs were followed until the run ended; the next connection reads its record.
            for state in "$out_state" "$err_state"; do
                if [ "${state%% *}" = ended ]; then
                    read -r _ record _ <<<"$state"
                    break 2
                fi
            done
            continue
        fi
        # Each drop after the run was reached again is said once, and the stderr stream says when it is back.
        if [ ! -e "$collect/lost" ]; then
            : >"$collect/lost"
            echo "gate-remote: the connection to $dest dropped; reconnecting for up to ${collect_secs}s to collect the run" >&2
        fi
        if [ "$deadline" -eq 0 ]; then
            deadline=$((now + collect_secs))
        fi
        if [ "$now" -ge "$deadline" ]; then
            stop_collecting
            if probe "$dest"; then
                stop_own
                if [ "$launched" -eq 1 ]; then
                    echo "gate-remote: lost the connection to $dest after the command started and could not collect the run within ${collect_secs}s; environment result, not a test failure (exit $environment_exit)" >&2
                else
                    echo "gate-remote: lost the connection to $dest as the command started and could not start or collect the run within ${collect_secs}s; environment result, not a test failure (exit $environment_exit)" >&2
                fi
            else
                echo "gate-remote: $dest went away after the command started (a spot interruption or the box ended); environment result, not a test failure (exit $environment_exit)" >&2
                # With ORRERY_GATE_DEST set the destination is the only box, so no wake starts for it.
                if [ -z "${ORRERY_GATE_DEST:-}" ]; then
                    start_wake
                fi
            fi
            run_info_end
            exit "$environment_exit"
        fi
        # A QUIT ends this wait, which is then only a shorter one: the loop goes on collecting.
        clock_wait "$((delay < deadline - now ? delay : deadline - now))" || true
        delay=$((delay * 2 > 16 ? 16 : delay * 2))
    done
    stop_collecting

    # The box recorded this run's exit; a run that ended without one was killed there.
    case "$record" in
        "")
            stop_own
            echo "gate-remote: the run on $dest ended without recording its exit (it was killed there); environment result, not a test failure (exit $environment_exit)" >&2
            run_info_end
            exit "$environment_exit"
            ;;
        setup)
            exec 8>&-
            fall_back "$dest could not set up its checkout" "$@"
            ;;
        noscope)
            exec 8>&-
            fall_back "$dest has no user manager for the run's scope" "$@"
            ;;
    esac
    finished "$record" "on $dest" "$@"
    bring_report
    run_info_end
    exit "$record"
}

# Records this wake's result for the wakes waiting on the lock: "<id> ok <destination>" or "<id> failed <reason>".
wake_result() {
    local tmp
    tmp="$(mktemp "$result_file.XXXXXX")"
    printf '%s %s\n' "$wake_id" "$1" >"$tmp"
    mv "$tmp" "$result_file"
}

# Writes the host file and the result, then ends the wake with the box.
wake_found() {
    local tmp
    mkdir -p "$(dirname "$host_file")"
    tmp="$(mktemp "$host_file.XXXXXX")"
    printf '%s\n' "$1" >"$tmp"
    mv "$tmp" "$host_file"
    wake_result "ok $1"
    echo "$(date -Is) gate-remote: the gate box is $1"
    exit 0
}

# Records a failed launch and ends the wake with it.
wake_failed() {
    wake_result "failed $1"
    echo "$(date -Is) gate-remote: $1" >&2
    exit 1
}

# The seconds between two listings while a listed orrery-gate box that does not answer is waited for (ORRERY_GATE_CLOCK).
wait_box_secs=10

wake() {
    local -a ec2
    read -ra ec2 <<<"${ORRERY_GATE_EC2:-ec2}"
    local user="${ORRERY_GATE_USER:-orrery}" listing name known before="" after="" kind rest out status pending="" waiting=""
    wake_id="$(date +%s)-$$-$RANDOM"

    export EC2_FLEET_AWS_ENV_FILE="${EC2_FLEET_AWS_ENV_FILE:-/run/user/$UID/agenix/ec2-fleet-aws}"
    export EC2_FLEET_TS_ENV_FILE="${EC2_FLEET_TS_ENV_FILE:-/run/user/$UID/agenix/tailscale-fleet-oauth}"
    export EC2_FLEET_TOFU_PASSPHRASE_FILE="${EC2_FLEET_TOFU_PASSPHRASE_FILE:-/run/user/$UID/agenix/ec2-fleet-tofu-passphrase}"

    exec 9>"$runtime/orrery-gate-wake.lock"
    if ! flock -n 9; then
        before="$(cat "$result_file" 2>/dev/null || true)"
        echo "$(date -Is) gate-remote: waiting for the orrery-gate launch in progress"
        flock 9
        after="$(cat "$result_file" 2>/dev/null || true)"
    fi
    # A wake that waited takes the result of the one it waited for.
    if [ -n "$after" ] && [ "$after" != "$before" ]; then
        read -r _ kind rest <<<"$after"
        if [ "$kind" = failed ]; then
            wake_failed "the launch in progress failed: $rest"
        fi
        if [ "$kind" = ok ] && probe "$rest"; then
            wake_found "$rest"
        fi
    fi

    known="$(host_file_dest)"
    if [ -n "$known" ] && probe "$known"; then
        wake_found "$known"
    fi

    # ec2 ls lists the pending and running boxes. A listed orrery-gate box that answers is adopted. One that does not is
    # pending, so nothing is launched beside it: the wake waits, polling on the clock, until it answers or ec2 ls no
    # longer lists an orrery-gate box, and only then launches.
    while :; do
        listing="$("${ec2[@]}" ls)" || wake_failed "ec2 ls failed"
        pending="$(awk '$2 == "orrery-gate" { print $1 }' <<<"$listing")"
        [ -n "$pending" ] || break
        while IFS= read -r name; do
            if [ -n "$name" ] && probe "$user@$name"; then
                echo "$(date -Is) gate-remote: adopting $name"
                wake_found "$user@$name"
            fi
        done <<<"$pending"
        if [ -z "$waiting" ]; then
            echo "$(date -Is) gate-remote: waiting for the orrery-gate box ${pending//$'\n'/, } to answer; nothing is launched meanwhile"
            waiting=1
        fi
        clock_wait "$wait_box_secs"
    done

    echo "$(date -Is) gate-remote: launching an orrery-gate box"
    out="$(mktemp)"
    status=0
    "${ec2[@]}" up orrery-gate --spot-only 2>&1 | tee "$out" || status=$?
    name="$(sed -n 's/^\(orrery-gate-[a-z0-9]*\) ready$/\1/p' "$out" | tail -n 1)"
    rest="$(tail -n 1 "$out")"
    rm -f -- "$out"
    if [ "$status" -ne 0 ]; then
        wake_failed "orrery-gate launch refused: $rest"
    fi
    if [ -z "$name" ]; then
        wake_failed "ec2 up printed no ready line: $rest"
    fi
    wake_found "$user@$name"
}

# Prints the one line `state` says: where a capture would run now. It probes the box as step 1 does and reads the
# wake's last result, never running the wake, so an answering box is up, and a failed last wake is down whatever else.
state() {
    local dest="" last="" kind="" rest="" why=""
    if [ "${ORRERY_GATE_REMOTE:-1}" = 0 ]; then
        echo "down: ORRERY_GATE_REMOTE=0; a capture under box runs here"
        exit 0
    fi
    if [ -n "${ORRERY_GATE_DEST:-}" ]; then
        dest="$ORRERY_GATE_DEST"
    else
        dest="$(host_file_dest)"
    fi
    if [ -n "$dest" ] && probe "$dest"; then
        echo "up: $dest"
        exit 0
    fi
    if [ -n "${ORRERY_GATE_DEST:-}" ]; then
        echo "down: ORRERY_GATE_DEST $dest did not answer; a capture under box ends with exit 75"
        exit 0
    fi
    last="$(cat "$result_file" 2>/dev/null || true)"
    read -r _ kind rest <<<"$last" || true
    if [ "$kind" = failed ]; then
        echo "down: the last wake failed: $rest; a capture under box runs here"
        exit 0
    fi
    if [ -n "$dest" ]; then
        why="$dest did not answer"
    else
        why="no gate box is known yet"
    fi
    echo "asleep: $why; a capture under box wakes one first"
    exit 0
}

case "${1:-}" in
    "") usage ;;
    wake)
        [ "$#" -eq 1 ] || usage
        wake
        ;;
    state)
        [ "$#" -eq 1 ] || usage
        state
        ;;
    *) run_remote "$@" ;;
esac
