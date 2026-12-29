#!/usr/bin/env bash
# Offline, one release only. The caller fences all restarts and supplies the
# previously observed system identifier. Never install or select a service.
set -euo pipefail
umask 077
refuse() { printf '%s\n' "$@" >&2; exit 1; }
if [[ $# != 3 || $1 != /* || $2 != /* || -e $2 || -L $2 || ! $3 =~ ^[0-9]+$ ]]; then
    refuse "Usage: $0 STOPPED_ABSOLUTE_PGDATA NEW_ABSOLUTE_DIRECTORY EXPECTED_SYSTEM_ID"
fi
for name in "${!PG@}"; do unset "$name"; done
export LC_ALL=C
here=$(cd "$(dirname "$0")" && pwd)
selection=$1
original=$(realpath -e -- "$selection")
destination=$(realpath -- "$2")
system=$3
[[ $destination != "$original"/* ]] || refuse 'Choose a destination outside the source.'
[[ $(< "$original/PG_VERSION") == 18 ]] || refuse 'Expected PostgreSQL 18.'

check_stopped() {
    local data=$1 info
    [[ ! -e $data/postmaster.pid && ! -L $data/postmaster.pid ]] || refuse 'Expected a shut down source.'
    info=$(pg_controldata -D "$data")
    [[ $(sed -n 's/^Database cluster state: *//p' <<< "$info") == 'shut down' ]] ||
        refuse 'Expected a cleanly shut down source.'
    [[ $(sed -n 's/^Database system identifier: *//p' <<< "$info") == "$system" ]] ||
        refuse 'Unexpected source system identifier.'
}

check_stopped "$original"
control=$(sha256sum < "$original/global/pg_control")
check_original() {
    [[ $(realpath -e -- "$selection") == "$original" ]] || refuse 'Source selection changed.'
    check_stopped "$original"
    [[ $(sha256sum < "$original/global/pg_control") == "$control" ]] || refuse 'Source control changed.'
}

# Publish only the completed result. Even provision.sh's temporary verification
# of an empty database must never appear at the requested destination.
work=$(mktemp -d -- "$(dirname "$destination")/.vada-import.XXXXXXXX")
copy=$work/source
target=$work/result
cp -a --reflink=auto -- "$original" "$copy"
check_original
link=$(find "$copy" ! -type f ! -type d -print -quit)
[[ -z $link ]] || refuse "External storage or special file in staged source: $link"
check_stopped "$copy"
[[ $(sha256sum < "$copy/global/pg_control") == "$control" ]] || refuse 'Different staged control.'
pg_checksums --check -D "$copy"
bash "$here/provision.sh" "$target" > /dev/null
rm -- "$target/verified"

# Keep the copy's peer mappings. Discard any external data directory, log,
# archive or socket settings before even invoking pg_ctl on the copy.
cp -- "$target/pgdata/"{postgresql.conf,postgresql.auto.conf} "$copy/"
sockets=$(mktemp -d /tmp/vada-import.XXXXXXXX)
mkdir "$sockets/old" "$sockets/new"
stop() {
    for data in "$copy" "$target/pgdata"; do
        [[ ! -e $data/postmaster.pid ]] || pg_ctl -D "$data" -w -m fast stop >&2
    done
}
trap 'stop && rmdir "$sockets/old" "$sockets/new" "$sockets"' EXIT
pg_ctl -D "$copy" -w -l "$work/old.log" start -o "-k $sockets/old -c listen_addresses=''"
old_database=orrery
old_user=orrery_owner
old_sql() {
    psql -XAtqw -v ON_ERROR_STOP=1 -h "$sockets/old" -U "$old_user" -d "$old_database" -c "$1"
}
# SHA-256 of v0.107.0 baseline.sql, NUL, changes.sql, as recorded at provision.
expected=83fc1fa0cd821eeeabcb1a7f9f2faee27fb8860088e1cf1e8f45a1d86118166a
observed=$(old_sql "SELECT system_identifier, version, digest
    FROM pg_control_system(), orrery_internal.controller_schema, pg_database
    WHERE singleton AND datname=current_database() AND datcollate='C' AND pg_encoding_to_char(encoding)='UTF8'
      AND (datlocprovider='c' OR (datlocprovider='b' AND datlocale='C'))
      AND NOT EXISTS (SELECT FROM pg_database WHERE datname NOT IN ('template0','template1','postgres','orrery'))
      AND NOT EXISTS (SELECT FROM pg_namespace WHERE nspname !~ '^pg_'
                      AND nspname NOT IN ('public','information_schema','orrery_internal'))
      AND NOT EXISTS (SELECT FROM pg_class WHERE relnamespace IN ('public'::regnamespace,
                      'orrery_internal'::regnamespace) AND relkind IN ('p','m','f','S'))")
[[ $observed == "$system|1|$expected" ]] || refuse 'Expected the observed v0.107.0 controller.'

# Move only tables on the private copy. Leave functions where they are:
# schedule_ended inlines a qualified project_json call while reading indexes.
# Provision supplies the target functions. Never substitute in dump bytes.
old_sql 'BEGIN;
    CREATE SCHEMA vada_internal;
    ALTER TABLE orrery_internal.controller_schema SET SCHEMA vada_internal;
    ALTER TABLE orrery_internal.commit_tokens SET SCHEMA vada_internal;
    ALTER TABLE orrery_internal.stream_heads SET SCHEMA vada_internal;
    COMMIT'
remaining=$(old_sql "SELECT relname FROM pg_class WHERE relnamespace='orrery_internal'::regnamespace
                     AND relkind='r'")
[[ -z $remaining ]] || refuse 'Unexpected internal relations:' "$remaining"
pg_ctl -D "$target/pgdata" -w -l "$target/new.log" start -o "-k $sockets/new -c listen_addresses=''"
source "$here/copy_rows.sh"
[[ ! -s $target/added ]] || refuse 'Incomplete v0.107.0 source:' "$(cat "$target/added")"
[[ $(< "$target/source-system") == "$system" ]] || refuse 'Different copied system.'
stop
trap - EXIT
rmdir "$sockets/old" "$sockets/new" "$sockets"
rm -r -- "$copy" "$work/old.log"
check_original
printf '%s\n' "$control" > "$target/source-control"
sha256sum < "$target/pgdata/global/pg_control" > "$target/verified"
mv -T --no-clobber -- "$target" "$destination"
rmdir "$work"
echo "Verified $(wc -l < "$destination/copied") tables in $destination/pgdata. No service changed."
