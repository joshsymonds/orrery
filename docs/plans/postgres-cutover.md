# PostgreSQL cutover

Revised after Fable review 2026-12-17, starting at 1644db9bc. The owner wants a clean one-way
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

## Decisions after independent review

- Keep main moving. Do not freeze the project. Regenerate against main and
  fail the drift check on any unreviewed schema, migration or query change.
  Rebase outstanding store work before the switch. Repoint the project's
  migration gate. Keep this branch off main until supervised deployment.
- Step zero is a measurement and feasibility check. Record statement counts
  through CallObserver for receipt, event and proof. Compare these paths on
  PostgreSQL before porting all callers. Run under simultaneous proof and
  fleet load, with separate admission, queued, and transcript timestamps.
  Report regressions before proceeding to deployment. Timing comparisons
  inform the owner's deployment decision. No invented numeric cutoff.
- On 1644db9bc, three SQLite runs of TestMeasureSessionPersistence (c4990)
  saw receipt p99 4.52–5.14 ms and event p99 5.54–6.52 ms. Holding a proof
  open does block a receipt (c4991). In a separate synthetic experiment
  (c5001, 24 samples per case, 150 ms hold, durable commits) unrelated
  median writes took 179.11 ms on SQLite and 0.59 ms on PostgreSQL 18.6.
  Neither experiment quantifies the time spent in the live delivery queue.
- Characterize retries and other existing API behaviors separately from the
  new concurrency specs expected to fail on SQLite. Inventory raw fixtures,
  PRAGMAs, busy injection, and synthetic clocks with a replacement or reason
  for each retirement. Benchmark template creation, use a short private
  socket path per gate or local test process and provide PG18 in devenv and
  the Nix check sandbox. Avoid long-lived connections created in sync bubbles.
- The SQLite writer disables foreign keys. Preserve that behavior, including
  explicit pruning, with zero enforced foreign keys at baseline. Report
  counts of orphan references and verify they are unchanged by the copy.
  Preserve actual boolean columns, integer flags, double precision fields,
  bytewise C collation and BIGINT identifiers. Compare query results on
  disposable fixtures including ordering, NULLs, max-row ties, JSON, wide
  indexed values and sqlc field types. Use pgx stdlib and its statement cache.
  Require REPEATABLE READ for multi-statement read snapshots.
- Preserve SQLite rowid in an explicit BIGINT ordinal on evidence_runs,
  signal_attempts, client_messages, epic_node_runs, epic_node_checks, cron_jobs and
  delivery_changes. Verify proof snapshot bounds and paged reads. Preserve
  generated pane_sends, process_runs, command_runs and run_rulings IDs.
  Keep pending_notice_ids and its high-water mark. Audit per-parent MAX+1
  allocations under the parent lock.
- Use one transactional counter per globally unique ID stream. Lock it lazily
  on append and hold to commit. A per-device counter alone would duplicate
  globally unique inbox IDs. Cover events, prompt_states, notice_history,
  host_health, failure_items, failure_occurrences, host_inbox, device_inbox,
  field_events, proof_writes and implicit ordinals. Seed above both extant
  and deleted IDs. Test a held lower cursor and a simultaneous reader.
- Serialize unaudited writes with three transaction advisory locks acquired
  in order, proof, prompt and receipt. Reserve individual locks only for
  audited append, single prompt and admission operations. An exclusive
  waiter blocked by an open proof must not yet hold or request the prompt
  or receipt locks. A new shared waiter on a single global lock could
  queue behind it. Retain all locks for contract, design, agreement and
  draft mutations, and multi-operation calls until separately audited.
  Take multi-stream counter locks in sorted order after domain locks.
  Insert generated keys through defaults, including proof_writes.seq.
  Audit nested pool reads in deliveryagreement, proofhistory and fleet_rulings.
  Test competing decisions, pool saturation and a receipt plus event while
  a proof is held. Reserve independent interactive pool capacity.
- Collect AFTER changes for every epic column except revisionUncounted,
  epics.id, evidence_artifacts via run and the eight operation-specific feed
  tables. Cover cascaded trigger actions, deletes, skipped conflicts, no-op
  updates, highest event sequence and one revision per write. Require a
  transaction-local write marker outside privileged import and migration.
- Write a unique commit receipt in each transaction. After connection loss,
  resolve the receipt on a fresh connection before firing hooks or retrying.
  Unresolved outcomes never count as Busy. Exercise dropped replies and
  server restart, including controller recovery when the socket returns.
- Move usage_outcomes ledger join into Go. Port proofruns_replay, role-parity
  and verify/step-protocol. Share pools inside orreryd. Limit external readers,
  authenticate via peer and test exhaustion. Preserve at least the configured
  hourly off-host sync and 14-day retention using base backups and archived
  WAL. Test point-in-time restore including counter heads before deployment.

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

Skip the self-hosted release and update steps. Build the pinned closure and
prepare access from outside Orrery. Coordinate with active
releases and other schema changes. Prevent new work and drain or safely
checkpoint in-flight work. Stop all writers, readers, replication and automatic
restarts. Preserve database and other controller state in a verified backup.
Hash the stopped source before and after. Import only from the verified,
consolidated, immutable copy. Seal the target with schema fingerprint, source
version and hash, per-table digests and high-water marks. Verify the complete
content including proof, fleet and history through the read role before
startup. Refuse missing or mismatched seals and second imports. Disable
Litestream at switch and leave an ErrTooNew marker database at the old path.
Check that the previous build refuses it without changing its contents.
Starting orreryd on PostgreSQL is the irreversible owner action because startup
recovery itself writes.
Coordinate reader and controller versions, start PostgreSQL and the controller,
then readers and clients. Confirm usable messages, host reconnection, backups and latency before normal operation.
A failed preflight leaves production untouched. Keep a failed import offline.
After the first PostgreSQL write repair forward on PostgreSQL. No reverse
migration or serving both stores. Record evidence outside the transitioning
controller. The final transition is a separate supervised owner operation.
