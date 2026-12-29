#!/usr/bin/env bash
# Copy a stopped controller into a *new* cluster with this checkout's schema.
# The source is only read, so it stays the way back. Does not stop or start a
# controller, or change which cluster one opens.
#
# The two schemas may differ by whole tables that the new one adds. A source
# table must keep its exact columns, so nothing is dropped or invented.
set -euo pipefail
umask 077
if [[ $# != 2 || $1 != /* || $2 != /* || ! -f $1/PG_VERSION || -e $2 ]]; then
    echo "Usage: $0 STOPPED_ABSOLUTE_PGDATA NEW_ABSOLUTE_DIRECTORY" >&2
    exit 2
fi
here=$(cd "$(dirname "$0")" && pwd)
source=$1
target=$2
refuse() { printf '%s\n' "$@" >&2; exit 1; }
for name in "${!PG@}"; do unset "$name"; done
state=$(LC_ALL=C pg_controldata -D "$source" | sed -n 's/^Database cluster state: *//p')
if [[ -e $source/postmaster.pid || $state != 'shut down' ]]; then
    refuse "The source cluster is '$state'. Close its controller, then stop it with: pg_ctl -m fast stop"
fi

bash "$here/provision.sh" "$target" > /dev/null
# Only a finished copy earns the marker provision.sh gives an empty cluster.
rm -- "$target/verified"

# Starting a server writes to its directory. Start a copy.
copy=$target/source
cp -a --reflink=auto -- "$source" "$copy"
sockets=$(mktemp -d /tmp/vada-cutover.XXXXXXXX)
mkdir "$sockets/old" "$sockets/new"
stop() {
    for data in "$copy" "$target/pgdata"; do
        [[ ! -e $data/postmaster.pid ]] || pg_ctl -D "$data" -w -m fast stop >&2
    done
}
trap 'stop && rmdir "$sockets/old" "$sockets/new" "$sockets"' EXIT
start() {
    pg_ctl -D "$1" -w -l "$target/$2.log" start -o "-k $sockets/$2 -c listen_addresses='' \
        -c hba_file='$target/pgdata/pg_hba.conf' -c ident_file='$target/pgdata/pg_ident.conf'"
}
start "$copy" old
start "$target/pgdata" new

old_user=vada_owner
old_database=vada
source "$here/copy_rows.sh"
stop
rm -r -- "$copy"
sha256sum < "$target/pgdata/global/pg_control" > "$target/verified"
echo "Copied $(wc -l < "$target/copied") tables into $target/pgdata. Added: $(paste -sd' ' "$target/added")"
