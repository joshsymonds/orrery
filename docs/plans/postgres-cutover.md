# PostgreSQL cutover

Proposed 2026-12-17, starting at 1644db9bc. The owner wants a clean one-way
cutover, no parallel systems, Fable review before and after direct TDD, and a
supervised deployment. Protect interactive work during concurrent proof and
fleet activity. Preserve acknowledged data even through a power loss.

## Boundary

The primary store (orrery.db) moves to a local PostgreSQL service over a private
Unix socket. Only controller services and existing local administrative readers
connect. Keep the network API, message IDs and node protocols. Do not move the
independent LLM ledger, local spools or unrelated application databases. No
election, distributed store, permanent dual backend, dual writes or automatic
fallback. Run development on disposable clusters. Keep production unchanged
until independent review, rehearsal and a coordinated stop.

## Test and implementation order

1. Capture the behavior of today's message, proof, fleet and recovery paths.
   Write failing, isolated integration cases for a slow proof transaction
   coexisting with an unrelated message, ordered event and device cursors,
   conflicting claims, duplicate retries, rollback, reattachment and one-way
   import. Use barriers for ordering. Retain the existing semantic tests.
   Test with real PostgreSQL and independent connections. Allocate isolated
   databases from a migrated template for tests, clean up on failure and keep
   test roles separate from production. Audit tests with synthetic clocks and
   file-based SQLite fixtures. Keep the build reproducible in Nix and CI.
2. Define a PostgreSQL baseline from the effective schema. Keep the old schema
   version and its fingerprint as an import contract. Preserve signed 64-bit
   keys, partial uniqueness, binary fields, timestamps, checks and trigger
   invariants. Audit source type drift, nullable composite keys, booleans,
   text containing NUL or invalid UTF-8, JSON and byte identity before import.
   Use native PostgreSQL statements and sqlc Go bindings. Convert handwritten
   statements too. Regenerate code and test query shapes, errors and plans.
   Use a bounded connection pool. Qualify migrations and refuse mismatched,
   uninitialized or newer production schemas.
3. Replace SQLite change hooks with transactional change capture. Collect
   changed epic and session IDs including indirect changes and deletes, bump
   revisions in the transaction, publish wakes only after commit. Preserve
   local readers, change feeds, disconnect recovery and the last durable
   cursor. Keep long histories and computation outside write locks with
   revision checks for stale reads. No process-wide mutex for every write.
4. Classify write invariants. Use atomic conditional writes, unique keys,
   explicit row locks or serializable transactions as appropriate. Retry
   serialization failures only by replaying pure transactional work with
   fresh in-memory results and no duplicate effects. Never replay a remote
   action or assume an ambiguous commit failed. Define lock ordering for
   multi-key updates. Existing seq > cursor readers must never skip a late
   commit. Use a transactional counter or a short ordered append boundary per
   stream, lock before allocation and keep through commit. Cover events,
   host and device inboxes and all other resumable streams. Preserve
   snapshot reads that span several queries. Exercise competing decisions
   and stale attempts as well as the independent-write case.
5. Port controller startup, serve, CLI, gateway, checks, migration gates,
   operational scripts, backup and restore. Package PostgreSQL with the Nix
   deployment, versioned data, restricted local roles, full durability, disk
   and backup monitoring. Avoid passing secrets through argv or logs. Arrange
   cold restore and version upgrade tests.
6. Provide standalone migration and verification tools independent of the
   controller. Require a stopped source and a fresh private target. Capture
   a consistent WAL-aware backup and reject incompatible source versions.
   Transfer stored values in dependency-safe order without firing effects.
   Verify row counts and canonical digests per table, trigger and constraint
   validity, references, high-water marks (including deleted sequence IDs),
   queue, proof, revision and replay invariants. Fail closed on drift and
   seal only a fully verified target. Require explicit operator action for
   cutover. Never retry import into an active target.
7. Rehearse off production against generated adversarial data and a protected
   production-sized snapshot. Compare equivalent durable builds with the
   existing proof-burst measure, end-to-end send timings and background
   throughput, reporting p50, p95, p99, max, sample counts and resource use.
   Test crash points before and after a durable commit, restore a backup,
   re-adopt surviving holders, verify no duplicate deliveries, lost work or
   stale cursor. Run repository gates, independent Fable review and fixes.

## Deployment boundary

Prepare binaries and access from outside Orrery. Coordinate with active
releases and other schema changes. Prevent new work and drain or safely
checkpoint in-flight work. Stop all writers, readers, replication and automatic
restarts. Preserve database and other controller state in a verified backup.
Use the rehearsed importer and verify before enabling the new service.
Coordinate reader and controller versions, start PostgreSQL and the controller,
then readers and clients. Confirm usable messages, host reconnection, exact
history, proof and fleet state, backups and latency before normal operation.
A failed preflight leaves production untouched. Keep a failed import offline.
After the first PostgreSQL write repair forward on PostgreSQL. No reverse
migration or serving both stores. Record evidence outside the transitioning
controller. The final transition is a separate supervised owner operation.

