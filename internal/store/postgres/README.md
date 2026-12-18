# PostgreSQL controller

The controller reads a private JSON file at `<store path>.postgres`.
For example, the location for a systemd user service can be written as

```json
{"Socket":"/run/user/1000/orrery-postgres","Database":"orrery","Reader":"orrery_reader","Writer":"orrery_writer"}
```

Use the actual user runtime directory. Keep the file private. Both roles
authenticate over a local socket. A missing or incompatible store stops
session startup. The controller never reads the old SQLite file.

## Reproduce the evidence

Use the repository dev shell from the root of the worktree. The disposable
clusters require an unprivileged account, a short temporary directory and
PostgreSQL 18. They disable TCP and listen in a private socket directory.
The Python suite checks the generated Go bindings against the source SQL
with sqlc and prepares each statement on the server. The application still links one store only.

```sh
just postgres-test
go test -race -count=1 ./internal/store/postgres
python3 -B internal/store/postgres/measure.py -v
go test -tags measure,sqlite_preupdate_hook,libsqlite3 ./internal/store -run '^TestMeasureAdmissionStatements$' -count=1 -v
go test -tags measure,sqlite_preupdate_hook,libsqlite3 ./internal/store -run '^TestMeasureSessionPersistence$' -count=3 -v
```

The contention test holds a real proof transaction open while an unrelated
receipt and its replay complete.

```sh
go test -tags measure,sqlite_preupdate_hook,libsqlite3 ./internal/store -run '^TestAdmissionDuringProofCommit$' -count=1 -v
```

The Python timing comparison uses a barrier to start a receipt, a six-record
proof write and a fleet capacity change together. Each receipt is followed
by a prompt event. Each of the three workers has its own connection.
The SQLite side uses a process lock and FULL synchronous WAL. The PostgreSQL
side uses synchronous commits, transactional stream counters and the write
capture functions. Stream samples start just before requesting the cursor and
end after commit, so they include contention. The reported wait ends at BEGIN.
This measures SQL on small disposable databases. It omits the Go proof graph,
history loading, network, controller dispatch, model execution and rendering.

## Rehearse a snapshot

Use the standalone scripts against a protected, staged backup of the exact
source version. The source inspection sees committed WAL data. Import requires
a consolidated copy with no journal, WAL or shared memory sidecar. Do not
remove a live WAL.
The target must be a dedicated empty UTF-8 database with libc or builtin C collation, accessible
through the local socket. Give the operator permission to create schemas and
objects. Pass `--role` to select a local peer role other than your operating system user.
The CLI clears inherited PostgreSQL environment settings before connecting.

```sh
python3 -B internal/store/postgres/preflight.py "$SNAPSHOT"
python3 -B internal/store/postgres/migrate.py --socket "$PGHOST" --database "$PGDATABASE" --import-snapshot "$SNAPSHOT"
python3 -B internal/store/postgres/migrate.py --socket "$PGHOST" --database "$PGDATABASE" --verify
```

The importer recognizes the two source-only Litestream tables by their exact
definitions. It leaves SQLite replication state in the source backup. It
validates the controller schema against the version-256 reference,
loads explicit columns including seven hidden row ordinals, preserves stream
heads across deletes and installs triggers after loading. It verifies ordered
row digests and counts, then records an import seal in the same transaction.
The seal covers the definitions of columns, indexes, constraints, triggers,
views and functions. Both a fresh installation and an import record a
controller schema version and digest of the installed SQL files.
OpenController checks those on every new physical connection. A live
reservation can contain a multi-megabyte build manifest. Its unique index
stores a SHA-256 digest, and the lookup also checks the full text. The
original reservation and checkpoint remain available to recovery. A read pool
defaults to read-only, repeatable-read transactions.
The verifier compares the current target with that seal. Run it before any
controller writes. It is expected to detect subsequent data changes. Keep
the returned report and the source backup independently.

## Stage a complete cluster

Run `bash internal/store/postgres/provision.sh "$SNAPSHOT" "$NEW_DIRECTORY"`
as the account that runs the controller. Use an absolute, absent target
directory. The script uses PostgreSQL 18 and requires a consolidated
standalone SQLite backup. It creates a new database, imports the snapshot,
checks the entire seal through the reader role, exercises the writer and
shuts down. The result is a stopped `pgdata` directory with a sibling
`verified` marker and two matching reports. The script leaves the live
location unchanged. A rehearsal snapshot becomes stale as writes continue.
Use a fresh snapshot after stopping writers for the final switchover.

### Empty proof history and the host inbox

For the agreed cutover use
`bash internal/store/postgres/provision.sh --clear-proofs-and-inbox "$SNAPSHOT" "$NEW_DIRECTORY"`.
This starts the proof graph, its run and stage history, and the entire host
inbox empty, including any in-flight rows. Drain the hosts first. It keeps
project pins and activation definitions, evidence, sessions, steps, and
transcript events. The read-only snapshot remains intact. The seal lists
source row counts under `discarded`, verifies each cleared table is empty,
and retains the previous inbox and proof sequence high-water marks.
Omitting the flag imports all tables.

## Install the stopped cluster

Disable automatic restarts and stop controller clients, writers and Litestream.
Keep an independent protected backup. After a clean SQLite shutdown confirm
there are no sidecars. Make a byte-for-byte copy of the stopped file on the
controller filesystem and use that copy for final provisioning. A SQLite
online backup may have a different file header even if its rows match.

Keep services stopped. With the same PostgreSQL 18 tools and the same checkout
that produced the verified stage, run the following as the controller user.

```sh
python3 -B internal/store/postgres/activate.py "$STORE" "$NEW_DIRECTORY" "$XDG_RUNTIME_DIR/orrery-postgres"
```

The installer checks the stopped source hash, both reports and the staged
control file. It archives the original as `source.db` in the private stage,
installs `pgdata` beside the old store, replaces the old name with a Goose
version marker that older writers refuse, then publishes the private location.
It starts no processes. If interrupted, keep services stopped, inspect those
paths and complete the install from the verified stage. Never start a new
import into a populated target.

Start PostgreSQL with the specified Unix socket directory and no TCP listener.
Use the matching release for all controller services. Check a read under the
reader role and a rolled-back write under the writer role before starting the
daemon. After the first controller write, repair forward on PostgreSQL.

## Access on a disposable target

Use a dedicated database and two distinct, unprivileged login roles with
no inherited privileges or object ownership. The provisioning owner stays
separate. The following command removes the default public access to the
database, grants the writer temporary table access for change capture and
lets both roles read controller tables. Test it on the offline rehearsal
after import. Restrict the socket and configure peer authentication on
the server separately.

```sh
psql -X -v writer=orrery_writer -v reader=orrery_reader -f internal/store/postgres/roles.sql
```

A successful fixture run does not establish production readiness. A production
rehearsal still needs the actual snapshot, blob and ledger checks, measured
downtime and disk use, operational backup restore, access control checks,
controller recovery, and the final independent review described in
[the cutover plan](../../../docs/plans/postgres-cutover.md).

## Starting with empty history

With explicit approval to start over, prepare a fresh cluster while the old
controller is live. Use the same PostgreSQL 18 environment as for an import.

```sh
bash internal/store/postgres/provision.sh --fresh "$STAGE"
```

Stop all clients, writers and replication. Checkpoint the stopped SQLite file
and verify there are no sidecars. Keep the ledger and evidence. Make a second,
private copy of the consolidated file on a separate inode and sync it to disk.

```sh
python3 -B internal/store/postgres/activate.py --fresh-backup "$BACKUP" \
    "$STORE" "$STAGE" "$XDG_RUNTIME_DIR/orrery-postgres"
```

The installer verifies both copies match and checks the fresh database seal
and initial row counts. It archives the original as described above. No
sessions, account settings or work records are imported by this command.
Restore required configuration before admitting traffic. Use the same role
checks, service startup order and forward recovery procedure as for an import.
