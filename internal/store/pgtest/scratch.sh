# Shared by the embedded supervisor and the recorded go test launcher.
pgtest_max_connections=400

# Allow two open stores and one admin per parallel test. Each store
# allocates four writers, four general readers and four dedicated readers.
pgtest_parallelism() {
    local slots=$1 store_connections=$((4 + 4 + 4))
    local capacity=$((pgtest_max_connections / (2 * store_connections + 1)))
    if (( slots > capacity )); then slots=$capacity; fi
    printf '%s\n' "$slots"
}

# PrivatePIDs can hide another gate's postmaster. Require the directory
# lock too, even when no PID file is visible (including during initdb).
reap_pg_cluster() (
    local dir=$1 marker=$1/.pgtest pidfile=$1/data/postmaster.pid pid
    [[ -d $dir && ! -L $dir && -O $dir && -f $marker && ! -L $marker && -O $marker ]] || return
    exec 8<"$dir" || return
    flock -n 8 || return
    [[ $dir -ef /proc/self/fd/8 && $(stat -c %a -- "$dir" "$marker") == $'700\n600' ]] || return
    printf 'orrery-pgtest-v1 %s\n' "${dir##*/}" | cmp -s - "$marker" || return
    [[ ! -L $dir/data && ! -L $pidfile ]] || return
    if [[ -e $dir/data ]]; then
        [[ -d $dir/data && -x $dir/data ]] || return
    fi
    if [[ -e $pidfile ]]; then
        [[ -f $pidfile ]] && read -r pid <"$pidfile" && [[ $pid =~ ^[1-9][0-9]*$ ]] || return
        # An error other than ESRCH (e.g. permission denied) proves nothing.
        [[ $(LC_ALL=C kill -0 "$pid" 2>&1) == *"No such process" ]] || return
    fi
    [[ ! -L $dir && $dir -ef /proc/self/fd/8 ]] || return
    rm -rf --one-file-system -- "$dir"
)

reap_pg_scratch() {
    local dir
    for dir in "$1"/orrery-test.????????; do
        [[ -f $dir/.pgtest ]] || continue
        reap_pg_cluster "$dir" 2>/dev/null || :
    done
}
