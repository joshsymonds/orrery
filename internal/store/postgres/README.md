# PostgreSQL controller

The controller reads a private JSON file at `<store path>.postgres`.
For example, the location for a systemd user service can be written as

```json
{"Socket":"/run/user/1000/vada-postgres","Database":"vada","Reader":"vada_reader","Writer":"vada_writer"}
```

Use the actual user runtime directory. Keep the file private. Both roles
authenticate over a local socket. A missing or incompatible store stops
session startup.

## Schema

`baseline.sql` holds the tables and `changes.sql` the write guards and change
capture. There are no migrations. A new schema takes a [cutover](#cut-over-to-a-new-schema).
The controller records a version and a digest
of both files when a database is provisioned, and `OpenController` checks them
on every new physical connection, so a database only opens with the files that
created it. sqlc reads `baseline.sql`, `../queries.sql` and `../queries/`
and writes `../sqlcgen`.

The new `session_placement_reasons` table and `placed_sessions` view require this
cutover. Sessions copied from an older schema keep their existing host. Their
reason stays empty until a successful move records a new one.

## Tests

Use the repository dev shell from the root of the worktree. The disposable
clusters require an unprivileged account, a short temporary directory and
PostgreSQL 18. They disable TCP and listen in a private socket directory.
The Python suite checks the generated Go bindings against the source SQL
with sqlc and prepares each statement on the server.

```sh
just postgres-test
go test -race -count=1 ./internal/store/postgres
```

## Provision a cluster

Run `bash internal/store/postgres/provision.sh "$NEW_DIRECTORY"` as the account
that runs the controller. Use an absolute, absent target directory. The script
creates a database with an empty controller schema, two login roles without
object ownership and peer authentication over a local socket. It exercises the
writer and shuts down. The result is a stopped `pgdata` directory with a
sibling `verified` marker.

Start PostgreSQL on that directory with the Unix socket directory named in the
location file and no TCP listener, then start the daemon.

## One-time offline import from v0.107.0

Use this checkout's [explicit importer](import_v0_107_0.sh) for the name
change. Normal cutover and startup accept Vada only. The importer stages a
stopped database and has no authority to switch services.

1. Independently record the controller's PostgreSQL system identifier and
   selected data directory. Fence writers and automatic restarts on the old
   and new systems. Preserve holder scopes, spools and session files. Stop
   the old controller and shut down its PostgreSQL server cleanly.
2. As the original service account, use PostgreSQL 18 with the provisioned
   peer mappings and data checksums. Supply absolute paths and an absent
   destination outside the source in a private directory. Allow space for
   a physical copy, a dump and a fresh cluster. External tablespaces and
   symlinks inside the data directory are unsupported.

   ```sh
   bash internal/store/postgres/import_v0_107_0.sh "$OLD_PGDATA" "$NEW_DIRECTORY" "$EXPECTED_SYSTEM_ID"
   ```

3. Require success, the expected `source-system`, an unchanged stopped
   source matching `source-control`, and a stopped target matching `verified`.
   Both control hashes cover `global/pg_control`. The import checks the
   release digest and every data table, including commit tokens and stream
   heads. `copied` records the counts and hashes. Only the schema marker is
   freshly provisioned. On failure keep the fence and inspect any private
   `.vada-import.*` workspace before removing it.
4. Activation requires a separate supervised switch. Use the new private
   Vada location above and the selected `pgdata`. Prove writer rejection
   and check the full `image` on the actual socket with
   [verify_endpoint](cutover.py) before allowing writes. Keep the original
   for handback only until writes become possible. Repair forward thereafter.
   The normal Vada supervisor expects a Vada source and cannot initiate this
   cross-release switch.

The [disposable rehearsal](import_v0_107_0_test.py) reads the provisioner
and SQL from the local Git tag `v0.107.0`. The Nix check supplies the same files
from the pinned release source via `VADA_TEST_PREVIOUS_POSTGRES`.
The importer itself needs no Git
history.

## Cut over to a new schema

A release whose `baseline.sql` or `changes.sql` differs cannot open the
controller of the release before it. `cutover.sh` copies a stopped controller
into a new cluster that has the new schema. It only reads the source.

Run it from the checkout of the new release, with PostgreSQL 18, as the account
that runs the controller. The filesystem needs room for a copy of the source,
its dump and the new cluster. `cp` shares the copy's blocks where it can.

1. Stop `vada serve` and `vadad`. Sessions and steps under a holder scope
   keep running, and the new controller adopts them again.
2. Stop PostgreSQL with a fast shutdown. The script refuses a running or
   crashed source.
3. Run `bash internal/store/postgres/cutover.sh "$OLD_PGDATA" "$NEW_DIRECTORY"`.
   Both paths are absolute, and the new directory is absent.
4. Continue only when `$NEW_DIRECTORY/verified` exists. `copied` beside it
   lists each table with its row count and a digest of its rows.
5. Start PostgreSQL on `$NEW_DIRECTORY/pgdata` with the same socket directory,
   so the location file still applies. Start the new release's `vadad`, then
   `vada serve`.

The script copies every table, the stream cursors and the commit receipts. It
compares every row with the source before it marks the new cluster verified. It
refuses schemas that differ in the columns of a table the source has, and names
those columns. A new table starts empty. A schema that changes an existing table
needs its own decision about the old rows, so extend the script for that release.

To go back, stop the new release and start the old one on the old `pgdata`,
which is unchanged. It holds nothing written after step 1, so keep it until the
new controller is accepted, and repair forward once new work matters.

The release that brings scheduling adds `scheduling_records`, so it needs this
cutover too. The table starts empty, which means no enrolled hosts.

The first cutover adds `deliveries`, `delivery_history` and `delivery_outputs` to the schema of v0.87.27, whose digest is
`785c6c6cdb29269df91ccc2e5a614e7a7320233ca4f039b61a32499ef0bc1bee`. Read a
controller's digest from `vada_internal.controller_schema` before planning one.
`TestCutoverKeepsConversationsAndSteps` rehearses it on a disposable cluster.
