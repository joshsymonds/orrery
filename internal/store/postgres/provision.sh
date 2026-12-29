#!/usr/bin/env bash
# Create and verify a *new* private PostgreSQL cluster with an empty
# controller database. Does not stop the controller or activate a location.
set -euo pipefail
umask 077
if [[ $# != 1 || $1 != /* || -e $1 ]]; then
    echo "Usage: $0 NEW_ABSOLUTE_DIRECTORY" >&2
    exit 2
fi
here=$(cd "$(dirname "$0")" && pwd)
target=$1
[[ $(postgres --version) == 'postgres (PostgreSQL) 18.'* ]] || { echo "PostgreSQL 18 required" >&2; exit 2; }
# No credentials or startup parameters from other clusters.
for name in "${!PG@}"; do unset "$name"; done
mkdir -m 0700 -- "$target"
export PGDATA="$target/pgdata" PGUSER=vada_owner PGDATABASE=vada
user=$(id -un)
[[ $user =~ ^[a-zA-Z_][a-zA-Z0-9_-]*$ ]]
initdb --no-locale -E UTF8 --auth-host=reject --auth-local=peer -U "$PGUSER" -D "$PGDATA"
cat > "$PGDATA/pg_hba.conf" <<'HBA'
local replication vada_owner peer map=controller
local all vada_owner peer map=controller
local vada vada_writer,vada_reader peer map=controller
HBA
for role in vada_owner vada_writer vada_reader; do
    printf 'controller %s %s\n' "$user" "$role"
done > "$PGDATA/pg_ident.conf"
printf "listen_addresses = ''\n" >> "$PGDATA/postgresql.conf"
PGHOST=$(mktemp -d /tmp/vada-stage.XXXXXXXX)
export PGHOST
pg_ctl -D "$PGDATA" -w -o "-k $PGHOST" -l "$target/postgres.log" start
trap 'pg_ctl -D "$PGDATA" -w -m fast stop && rmdir "$PGHOST"' EXIT
createdb -T template0 vada
sql() { psql -X -v ON_ERROR_STOP=1 "$@"; }
sql -c 'CREATE ROLE vada_writer LOGIN; CREATE ROLE vada_reader LOGIN;'
# controller.go checks this version and digest on every connection.
digest=$({ cat "$here/baseline.sql"; printf '\0'; cat "$here/changes.sql"; } | sha256sum | cut -d' ' -f1)
sql -1 -f "$here/baseline.sql" -f "$here/changes.sql" \
    -c "INSERT INTO vada_internal.controller_schema(version,digest) VALUES (1,'$digest')"
sql -v writer=vada_writer -v reader=vada_reader -f "$here/roles.sql"
sql -c 'ANALYZE'
sql -U vada_writer -c 'BEGIN; SELECT vada_internal.begin_write(); SELECT vada_internal.finish_write(); ROLLBACK;'
pg_ctl -D "$PGDATA" -w -m fast stop
trap - EXIT
rmdir "$PGHOST"
sha256sum < "$PGDATA/global/pg_control" > "$target/verified"
