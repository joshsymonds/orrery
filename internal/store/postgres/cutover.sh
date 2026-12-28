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
sockets=$(mktemp -d /tmp/orrery-cutover.XXXXXXXX)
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

export PGUSER=orrery_owner PGDATABASE=orrery
sql() { psql -XAtq -v ON_ERROR_STOP=1 -h "$sockets/$1" "${@:2}"; }

digest='SELECT digest FROM orrery_internal.controller_schema'
[[ $(sql old -c "$digest") != "$(sql new -c "$digest")" ]] ||
    refuse 'The source already has this schema. It needs no cutover.'

# controller_schema describes the cluster it is in. Every other table is data.
tables="FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relkind = 'r' AND n.nspname IN ('public','orrery_internal') AND c.relname <> 'controller_schema'"
columns="SELECT format('%s.%s.%s %s%s', n.nspname, c.relname, a.attname, format_type(a.atttypid, a.atttypmod),
        CASE WHEN a.attnotnull THEN ' not null' ELSE '' END)
    FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE a.attnum > 0 AND NOT a.attisdropped AND a.attrelid IN (SELECT c.oid $tables)"
names="SELECT n.nspname || '.' || c.relname $tables"
export LC_ALL=C
for side in old new; do
    sql "$side" -c "$columns" | sort > "$target/$side.columns"
    sql "$side" -c "$names" | sort > "$target/$side.tables"
done
comm -13 "$target/old.tables" "$target/new.tables" > "$target/added"
# Leave the added tables out of the comparison.
added=$(awk '{ print $1 "." }' "$target/added")
{ if [[ -n $added ]]; then grep -vF -- "$added" "$target/new.columns"; else cat "$target/new.columns"; fi; } |
    diff "$target/old.columns" - > "$target/changed" ||
    refuse 'These columns differ. "<" is in the source only, ">" in the new schema only:' "$(cat "$target/changed")"

# Triggers would refuse a write outside the controller and count its revisions
# twice. The replica role skips them. Constraints still apply.
# The two rows are the ones a fresh schema seeds, which the source has too.
sql new -c 'SET session_replication_role = replica' \
    -c 'DELETE FROM public.pending_notice_ids WHERE id = 1' \
    -c 'DELETE FROM public.usage_account_revision WHERE id = 1'
pg_dump -h "$sockets/old" --data-only --format=custom --file="$target/data.dump" \
    --schema=public --schema=orrery_internal --exclude-table=orrery_internal.controller_schema
PGOPTIONS='-c session_replication_role=replica' pg_restore -h "$sockets/new" -d "$PGDATABASE" \
    --data-only --single-transaction --exit-on-error "$target/data.dump"

# Compare every row, in columns named by the source and an order of its own.
selects="SELECT format('%s.%s|COPY (SELECT %s FROM %I.%I ORDER BY ROW(%s)::text COLLATE \"C\") TO STDOUT',
        n.nspname, c.relname, cols.list, n.nspname, c.relname, cols.list)
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    CROSS JOIN LATERAL (SELECT string_agg(format('%I', attname), ',' ORDER BY attname) AS list
        FROM pg_attribute WHERE attrelid = c.oid AND attnum > 0 AND NOT attisdropped) cols
    WHERE c.oid IN (SELECT c.oid $tables)"
sql old -c "$selects" | sort > "$target/selects"
for side in old new; do
    while IFS='|' read -r table select; do
        rows=$(sql "$side" -c "SELECT count(*) FROM $table" < /dev/null)
        sum=$(sql "$side" -c "$select" < /dev/null | sha256sum | cut -d' ' -f1)
        printf '%s %s %s\n' "$table" "$rows" "$sum"
    done < "$target/selects" > "$target/$side.rows"
done
cmp -s "$target/old.rows" "$target/new.rows" ||
    refuse 'The copy differs from its source:' "$(diff "$target/old.rows" "$target/new.rows")"

# Retain the exact verified image for an independent pre-write read at
# the controller socket. Include controller_schema and all added tables.
sql old -c 'SELECT system_identifier FROM pg_control_system()' > "$target/source-system"
sql new -f "$here/fingerprint.sql" | sha256sum > "$target/image"
sql new -c ANALYZE
stop
# Table names, row counts and digests. No content.
mv -- "$target/new.rows" "$target/copied"
rm -- "$target"/{old,new}.{columns,tables} "$target"/{changed,selects,old.rows,data.dump}
rm -r -- "$copy"
sha256sum < "$target/pgdata/global/pg_control" > "$target/verified"
echo "Copied $(wc -l < "$target/copied") tables into $target/pgdata. Added: $(paste -sd' ' "$target/added")"
