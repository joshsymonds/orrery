#!/usr/bin/env bash
# Create and verify a *new* private PostgreSQL cluster. Does not stop the
# controller, activate a location or alter the source database.
set -euo pipefail
umask 077
options=()
if [[ ${1:-} == --clear-proofs-and-inbox ]]; then
    options+=("$1")
    shift
fi
if [[ $# != 2 || ( ! -f $1 && $1 != --fresh ) || $2 != /* || -e $2 ]]; then
    echo "Usage: $0 [--clear-proofs-and-inbox] CONSOLIDATED_SNAPSHOT NEW_ABSOLUTE_DIRECTORY" >&2
    echo "       $0 --fresh NEW_ABSOLUTE_DIRECTORY" >&2
    exit 2
fi
here=$(cd "$(dirname "$0")" && pwd)
target=$2
[[ $(postgres --version) == 'postgres (PostgreSQL) 18.'* ]] || { echo "PostgreSQL 18 required" >&2; exit 2; }
# No credentials or startup parameters from other clusters.
for name in "${!PG@}"; do unset "$name"; done
mkdir -m 0700 -- "$target"
if [[ $1 == --fresh ]]; then
    [[ ${#options[@]} == 0 ]]
    snapshot="$target/empty.db"
    python3 -B - "$here/../schema.sql" "$snapshot" <<'PYTHON'
from contextlib import closing
from pathlib import Path
import sqlite3
import sys

with closing(sqlite3.connect(sys.argv[2])) as db:
    db.executescript("BEGIN;\n" + Path(sys.argv[1]).read_text() + "\nCOMMIT;")
PYTHON
else
    snapshot=$(realpath "$1")
fi
export PGDATA="$target/pgdata" PGUSER=orrery_owner PGDATABASE=orrery
user=$(id -un)
[[ $user =~ ^[a-zA-Z_][a-zA-Z0-9_-]*$ ]]
initdb --no-locale -E UTF8 --auth-host=reject --auth-local=peer -U "$PGUSER" -D "$PGDATA"
cat > "$PGDATA/pg_hba.conf" <<'HBA'
local replication orrery_owner peer map=controller
local all orrery_owner peer map=controller
local orrery orrery_writer,orrery_reader peer map=controller
HBA
for role in orrery_owner orrery_writer orrery_reader; do
    printf 'controller %s %s\n' "$user" "$role"
done > "$PGDATA/pg_ident.conf"
printf "listen_addresses = ''\n" >> "$PGDATA/postgresql.conf"
PGHOST=$(mktemp -d /tmp/orrery-stage.XXXXXXXX)
export PGHOST
pg_ctl -D "$PGDATA" -w -o "-k $PGHOST" -l "$target/postgres.log" start
trap 'pg_ctl -D "$PGDATA" -w -m fast stop && rmdir "$PGHOST"' EXIT
createdb -T template0 orrery
sql() { psql -X -v ON_ERROR_STOP=1 "$@"; }
sql -c 'CREATE ROLE orrery_writer LOGIN; CREATE ROLE orrery_reader LOGIN;'
python3 -B "$here/migrate.py" --socket "$PGHOST" --role "$PGUSER" --database "$PGDATABASE" \
    --import-snapshot "$snapshot" "${options[@]}" > "$target/import.json"
sql -v writer=orrery_writer -v reader=orrery_reader -f "$here/roles.sql"
sql -c 'ANALYZE'
sql -c 'GRANT SELECT ON orrery_internal.import_seal, orrery_internal.stream_heads TO orrery_reader'
python3 -B "$here/migrate.py" --socket "$PGHOST" --role orrery_reader --database "$PGDATABASE" \
    --verify > "$target/verified.json"
sql -c 'REVOKE SELECT ON orrery_internal.import_seal, orrery_internal.stream_heads FROM orrery_reader'
sql -U orrery_writer -c 'BEGIN; SELECT orrery_internal.begin_write(); SELECT orrery_internal.finish_write(); ROLLBACK;'
cmp "$target/import.json" "$target/verified.json"
pg_ctl -D "$PGDATA" -w -m fast stop
trap - EXIT
rmdir "$PGHOST"
sha256sum < "$PGDATA/global/pg_control" > "$target/verified"
