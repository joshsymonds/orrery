# Simulated Nix, Attic, systemd and remote access for disposable hosts.
# delivery_fleet_test.go writes a header that sets site to the fixture directory.
# Every effect appends one line to $site/log, which the journeys count.
set -eu

command=$1
shift
if [ "$command" = reach ]; then
    # Like ssh, 255 means that the host was not reached.
    [ ! -e "$site/offline-$1" ] || exit 255
    export SIM_HOST=$1
    shift
    exec "$@"
fi
host=$site/$SIM_HOST

log() { printf '%s\n' "$*" >> "$site/log"; }
valid() { [ -e "$host/valid/${1##*/}" ]; }
evaluated() { cat "$site/flake/$(printf %s "$1" | tr '/#:' '___')"; }

nix() {
    case "$1 $2" in
    "eval --raw")
        evaluated "$3"
        ;;
    "build --out-link") # --out-link LINK --print-out-paths TARGET
        target=$5
        case $target in
        "$site"/store/*)
            if ! valid "$target"; then
                [ -e "$site/cache/${target##*/}" ] || exit 1
                cp "$site/cache/${target##*/}" "$host/valid/${target##*/}"
                log "fetch $SIM_HOST ${target##*/}"
            fi
            ;;
        *)
            target=$(evaluated "$target.outPath")
            if ! valid "$target"; then
                cp "$target/nar" "$host/valid/${target##*/}"
                log "build $SIM_HOST ${target##*/}"
            fi
            ;;
        esac
        ln -sfn "$target" "$3"
        printf '%s\n' "$target"
        ;;
    "path-info --recursive")
        cat "$3/closure"
        ;;
    "path-info --json") # --json --json-format 1 [--store URL] PATH
        from=$host/valid
        [ "$5" != --store ] || from=$site/cache
        for path; do :; done
        if [ -e "$from/${path##*/}" ]; then
            printf '{"%s":{"narHash":"%s"}}\n' "$path" "$(cat "$from/${path##*/}")"
        elif [ "$from" = "$site/cache" ]; then
            # Nix answers so for a binary cache, and with null for its own store.
            echo "error: path '$path' is not valid" >&2
            exit 1
        else
            printf '{"%s":null}\n' "$path"
        fi
        ;;
    "store diff-closures")
        cat "$4/diff"
        ;;
    *)
        echo "unexpected nix $*" >&2
        exit 2
        ;;
    esac
}

start() {
    # The service outlives its host's supervisor and holds none of its files.
    setsid bash -c 'for fd in /proc/$$/fd/*; do fd=${fd##*/}; [ "$fd" -le 2 ] || eval "exec $fd>&-"; done
        echo $$ > "$1"; exec -a sleep "$0" 600' "$1/bin/orreryd" "$host/pid" < /dev/null > /dev/null 2>&1 &
}

activate() {
    system=$1
    if [ "$2" = dry-activate ]; then
        cat "$system/units" >&2
        return
    fi
    log "switch $SIM_HOST ${system##*/}"
    # A pause is where a journey cuts the power, before or after the system changes.
    if [ -e "$host/pause-early" ]; then
        touch "$host/paused"
        while [ -e "$host/pause-early" ]; do sleep 0.02; done
    fi
    ln -sfn "$system" "$host/current"
    package=$(cat "$system/package")
    [ ! -e "$host/stale" ] || return 0
    if [ -e "$host/real" ]; then
        # The journey runs real processes here. It replaces them itself, and says when it has.
        printf '%s\n' "$package" > "$host/replace.new"
        mv "$host/replace.new" "$host/replace"
        while [ ! -e "$host/replaced" ]; do sleep 0.02; done
        rm "$host/replace" "$host/replaced"
        return
    fi
    running=$(cat "$host/pid")
    # Without a process this is 0, which would name the supervisor's own process group.
    [ "$running" -eq 0 ] || kill "$running" 2> /dev/null || true
    [ ! -e "$host/migrates" ] || cp "$host/migrates" "$host/schema"
    if [ -e "$host/broken-${package##*/}" ]; then
        echo 0 > "$host/pid"
        echo "warning: the following units failed: orreryd.service" >&2
        return 4
    fi
    start "$package"
    if [ -e "$host/pause-late" ]; then
        touch "$host/paused"
        while [ -e "$host/pause-late" ]; do sleep 0.02; done
    fi
}

case $command in
nix) nix "$@" ;;
push)
    cp "$host/valid/${1##*/}" "$site/cache/${1##*/}"
    log "push $SIM_HOST ${1##*/}"
    ;;
profile) # -p PROFILE --set SYSTEM
    ln -sfn "$4" "$2"
    ;;
activate) activate "$@" ;;
start) start "$1" ;;
service) # HOST's supervisor service. The owner provisions it before any controller runs, and it takes its work from a pipe.
    echo $$ > "$host/service"
    exec 3<> "$host/requests"
    while IFS=$'\t' read -r -a request <&3; do
        setsid "${request[@]}" < /dev/null >> "$host/launched" 2>&1 3<&- &
    done
    ;;
launch) # Hands the work to that service.
    (IFS=$'\t'; printf '%s\n' "$*") > "$host/requests"
    ;;
launch-here) # A wrong binding: the work stays below whoever asked.
    setsid "$@" < /dev/null >> "$host/launched" 2>&1 &
    ;;
controller) # Requests a switch as a process of the controller would, and stays until it is killed.
    echo $$ > "$host/controller"
    "$@" < "$host/request" > "$host/answer.new" || true
    mv "$host/answer.new" "$host/answer"
    exec sleep 600
    ;;
pid) cat "$host/pid" ;;
storage) cat "$host/schema" ;;
authority)
    # allow holds how many more questions get a yes.
    left=$(cat "$host/allow")
    if [ "$left" -le 0 ]; then
        echo "the grant has ended"
        exit 1
    fi
    echo $((left - 1)) > "$host/allow"
    [ ! -e "$host/hold-after-ask" ] || touch "$host/state/holds/owner"
    ;;
probe)
    # Only the owner's service may exercise the owner's surface. The chain of parents shows where this runs.
    question=$(cat)
    phase=$(printf %s "$question" | sed 's/.*"phase":"\([^"]*\)".*/\1/')
    log "probe $SIM_HOST $phase"
    printf '%s\n' "$question" >> "$host/questions"
    chain= pid=$$
    while [ "$pid" -gt 1 ]; do
        chain="$chain $pid"
        pid=$(sed -n 's/^PPid:[[:space:]]*//p' "/proc/$pid/status")
    done
    echo "$chain" >> "$host/chains"
    case "$chain " in
    *" $(cat "$host/service") "*) ;;
    *)
        echo "the owner's access is not available here" >&2
        exit 1
        ;;
    esac
    # Like the real probe, this one binds a window of a phase to the first question for it, and refuses another one.
    # What it once decided for a window it repeats, so only a new window gets a new look.
    window=$(printf %s "$question" | sed -n 's/.*"window":\([0-9]*\).*/\1/p')
    operation=$(printf %s "$question" | sed 's/.*"operation":"\([^"]*\)","host".*/\1/')
    ledger=$host/ledger-$operation-$phase-${window:-0}
    [ -e "$ledger" ] || printf '%s\n' "$question" > "$ledger"
    if [ "$question" != "$(cat "$ledger")" ]; then
        echo "window ${window:-0} of $phase already stands for another question" >&2
        exit 2
    fi
    # Each line is the outcome of one run. The last one stays.
    outcomes=$host/probe-$phase
    outcome=passed
    if [ -e "$outcomes" ]; then
        outcome=$(head -n 1 "$outcomes")
        if [ "$(wc -l < "$outcomes")" -gt 1 ]; then
            tail -n +2 "$outcomes" > "$outcomes.next"
            mv "$outcomes.next" "$outcomes"
        fi
    fi
    [ "$outcome" != broken ] || exit 2
    verdict=$(printf '%s,"outcome":"%s","detail":"remote operation %s","observed":%s}' \
        "${question%\}}" "$outcome" "$outcome" "$(date +%s%3N)")
    if [ -e "$ledger-decided" ]; then
        verdict=$(cat "$ledger-decided")
    elif [ "$outcome" != unknown ]; then
        printf '%s\n' "$verdict" > "$ledger-decided"
    fi
    # A pause is where a journey loses the answer.
    if [ -e "$host/pause-reply-$phase" ]; then
        touch "$host/paused"
        while [ -e "$host/pause-reply-$phase" ]; do sleep 0.02; done
    fi
    # A faulty reader repeats the first verdict, or changes what the verdict is for.
    [ -e "$host/verdict" ] || printf '%s\n' "$verdict" > "$host/verdict"
    [ ! -e "$host/replays" ] || verdict=$(cat "$host/verdict")
    [ ! -e "$host/rewrites-$phase" ] || verdict=$(printf %s "$verdict" | sed -f "$host/rewrites-$phase")
    printf '%s\n' "$verdict"
    ;;
receive)
    [ ! -e "$site/receiver-down" ] || exit 1
    message=$(cat)
    printf '%s\n' "$message" >> "$site/received"
    id=$(printf %s "$message" | sed -n 's/^{"id":"\([^"]*\)".*/\1/p')
    printf '{"id":"%s","receipt":"delivered-%s"}\n' "$id" "$id"
    ;;
inbox) grep -qxF "$1" "$site/inbox" 2> /dev/null ;;
*)
    echo "unknown $command" >&2
    exit 2
    ;;
esac
