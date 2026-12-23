# PostgreSQL controller

The controller reads a private JSON file at `<store path>.postgres`.
For example, the location for a systemd user service can be written as

```json
{"Socket":"/run/user/1000/orrery-postgres","Database":"orrery","Reader":"orrery_reader","Writer":"orrery_writer"}
```

Use the actual user runtime directory. Keep the file private. Both roles
authenticate over a local socket. A missing or incompatible store stops
session startup.

## Schema

`baseline.sql` holds the tables and `changes.sql` the write guards and change
capture. There are no migrations. The controller records a version and a digest
of both files when a database is provisioned, and `OpenController` checks them
on every new physical connection, so a database only opens with the files that
created it. sqlc reads `baseline.sql`, `../queries.sql` and `../queries/`
and writes `../sqlcgen`.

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
