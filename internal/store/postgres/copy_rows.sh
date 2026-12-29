# shellcheck shell=bash
# Shared only by offline copies. Both servers must already be private to this
# operation. Callers supply here, target, sockets, old_user and old_database.
# Never select a server or publish a verified marker here.
[[ ${BASH_SOURCE[0]} != "$0" ]] || exit 2
: "${here:?}" "${sockets:?}" "${target:?}" "${old_user:?}" "${old_database:?}"
export PGUSER=vada_owner PGDATABASE=vada
sql() {
    local PGUSER=$PGUSER PGDATABASE=$PGDATABASE
    if [[ $1 == old ]]; then
        PGUSER=$old_user
        PGDATABASE=$old_database
    fi
    psql -XAtqw -v ON_ERROR_STOP=1 -h "$sockets/$1" "${@:2}"
}

digest='SELECT digest FROM vada_internal.controller_schema'
old_digest=$(sql old -c "$digest")
new_digest=$(sql new -c "$digest")
[[ -n $old_digest && -n $new_digest ]] || refuse 'Missing controller schema digest.'
[[ $old_digest != "$new_digest" ]] ||
    refuse 'The source already has this schema. It needs no cutover.'

# controller_schema describes the cluster it is in. Every other table is data.
tables="FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
    WHERE c.relkind = 'r' AND n.nspname IN ('public','vada_internal') AND c.oid <> 'vada_internal.controller_schema'::regclass"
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
pg_dump -h "$sockets/old" -U "$old_user" -d "$old_database" --data-only --format=custom --file="$target/data.dump" \
    --schema=public --schema=vada_internal --exclude-table=vada_internal.controller_schema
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
# Table names, row counts and digests. No content.
mv -- "$target/new.rows" "$target/copied"
rm -- "$target"/{old,new}.{columns,tables} "$target"/{changed,selects,old.rows,data.dump}
