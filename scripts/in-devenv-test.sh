#!/usr/bin/env bash
set -euo pipefail

wrapper=$PWD/scripts/in-devenv
root=$(mktemp -d)
trap 'rm -rf "$root"' EXIT
mkdir "$root/bin"
cat > "$root/bin/devenv" <<'SH'
#!/bin/sh
set -eu
[ "$1" = print-dev-env ]
echo "$writer" >> writers
case $writer in
    reuse) exit 99 ;;
    fast) ;;
    *)
        # Hold stdout open across the other writer's entire publication.
        printf '# started %s\n' "$writer"
        echo ready > ready
        read -r release < release
        ;;
esac
if [ "$writer" = missing ]; then
    echo 'published=missing'
    exit 0
fi
printf "PATH='%s'\n" "$tools"
case $writer in
    failed) exit 42 ;;
    malformed) echo "unfinished='" ;;
    *) printf 'published=%s\n' "$writer" ;;
esac
SH
chmod +x "$root/bin/devenv"

snapshot=.devenv-shell-env.sh
invoke() {
    writer=$1 tools=$PATH PATH=$root/bin "$wrapper" "${@:2}" -c \
        '[[ $published == "$1" && $2 == "two words" ]]' fixture "$1" 'two words'
}

check_pair() (
    mode=$1 slow=$2 expected=$3
    mkdir -p "$root/$mode/web"
    cd "$root/$mode"
    mkfifo ready release
    printf "PATH='%s'\npublished=fast\n" "$PATH" > fast.expected
    args=()
    if [[ $mode != first ]]; then
        printf "PATH='%s'\npublished=old\n" "$PATH" > old.expected
        cp old.expected "$snapshot"
        args=(--refresh)
    fi

    invoke "$slow" "${args[@]}" &
    pid=$!
    read -r signal < ready
    [[ $signal == ready ]]
    unchanged=0
    if [[ $mode == first ]]; then
        [[ ! -e $snapshot ]] || unchanged=1
    else
        cmp old.expected "$snapshot" || unchanged=1
    fi
    fast_status=0
    invoke fast "${args[@]}" || fast_status=$?
    cp "$snapshot" intermediate || unchanged=1
    echo go > release
    status=0
    wait "$pid" || status=$?
    [[ $unchanged == 0 && $fast_status == 0 && $status == "$expected" ]]
    cmp fast.expected intermediate
    winner=fast
    successes=1
    if (( status == 0 )); then
        winner=$slow
        successes=2
        printf "# started %s\nPATH='%s'\npublished=%s\n" "$slow" "$PATH" "$slow" > "$winner.expected"
    fi
    cmp "$winner.expected" "$snapshot"
    writer=reuse tools=$PATH PATH=$root/bin "$wrapper" -c '[[ $published == "$1" ]]' fixture "$winner"
    cmp "$winner.expected" "$snapshot"
    printf '%s\n' "$slow" fast | cmp - writers
    shopt -s nullglob
    residue=("$snapshot".tmp*)
    (( ${#residue[@]} == 0 ))
    printf 'snapshot-isolation %s writers=2 successes=%d slow-status=%d complete=yes reused=%s residue=%d\n' \
        "$mode" "$successes" "$status" "$winner" "${#residue[@]}"
)

check_pair first slow 0
check_pair forced slow 0
check_pair failed-writer-preservation failed 42
check_pair malformed-writer-preservation malformed 2
check_pair missing-PATH-preservation missing 1
