# Controller storage trial results, 2026-12-17

The controlled experiment shows that an independent PostgreSQL insert can
finish while a proof remains open. That is useful for admission. These
numbers do not establish that changing databases will fix the observed
Sending and Queued delays.

## Live timing

Read-only aggregate c4978 covered 500 delivered messages. The difference
between the recorded receipt and outcome had median 1 s, p95 49 s, p99
167 s and maximum 724 s. Of these, 169 exceeded two seconds. A separate
two-hour window (c5034) joined 56 delivered say messages to their first
engine_prompt using the prompt ID. These timestamps have one-second
resolution and precede their writes. They do not include client rendering.

| Interval | Median | p95 | Max |
| --- | ---: | ---: | ---: |
| Receipt to engine timestamp | 0 s | 20 s | 36 s |
| Engine timestamp to delivery outcome | 0 s | 4 s | 9 s |
| Receipt to delivery outcome | 1 s | 22 s | 36 s |

The intervals' percentiles describe different messages. Do not add them.
Directly instrument the request, writer wait, commit, dispatcher pickup,
engine admission and browser display before claiming an end-to-end gain.

## Production code on a disposable SQLite store

The proof-commit barrier blocked a receipt on the original implementation,
and concurrent duplicate receipt semantics passed (c4991). The existing
proof-burst measurement ran three times on Gnomon (c4990). Receipt p99
ranged from 4.52 to 5.14 ms and event p99 from 5.54 to 6.52 ms.
The observer on the cold fixture (c5020) saw the following SQL counts,
including column discovery. A statement inside a write may be a read.

| Operation | Outside the write | In the write |
| --- | ---: | ---: |
| New receipt | 2 | 5 |
| Retry | 1 | 0 |
| Prompt event | 0 | 7 |
| Proof definitions | 2 | 43 |

## SQL trial

A simple two-connection experiment with a 150 ms pause in a transaction
(c5001, 24 samples per case) measured median independent insert latency
of 179.11 ms on SQLite and 0.59 ms on PostgreSQL. A conflicting update
waited on both, with respective medians of 179.15 and 153.41 ms.

The following results come from one run of measure.py with change capture,
ordered advisory locks and synchronous commits (c5090, Gnomon, 200 samples
per row, milliseconds). Both engines use fresh disposable databases.
The SQL fixture appends six proof records but omits full proof validation.
The wait interval ends at BEGIN. PostgreSQL arm time includes the advisory
lock. Hold includes the arm, flush and commit. Stream time covers the
request for the first ID through commit. The receipt and event total starts
before the receipt reads and ends after the event commit.

| Engine | Sample | p50 | p95 | p99 | Max |
| --- | --- | ---: | ---: | ---: | ---: |
| SQLite | event.hold | 0.441 | 0.549 | 0.66 | 1.896 |
| SQLite | event.wait | 0.004 | 0.007 | 0.565 | 0.975 |
| SQLite | fleet.hold | 0.458 | 0.595 | 1.567 | 1.944 |
| SQLite | fleet.wait | 0.039 | 1.206 | 1.897 | 2.036 |
| SQLite | proof.hold | 0.579 | 0.75 | 1.953 | 2.117 |
| SQLite | proof.wait | 0.436 | 0.616 | 1.384 | 1.625 |
| SQLite | receipt.hold | 0.432 | 0.525 | 0.615 | 0.846 |
| SQLite | receipt.total | 1.536 | 2.163 | 3.361 | 3.476 |
| SQLite | receipt.wait | 1.058 | 1.567 | 2.688 | 2.822 |
| SQLite | receipt_and_event.total | 2.006 | 2.78 | 3.919 | 3.951 |
| SQLite | stream.client_messages | 0.427 | 0.518 | 0.611 | 0.841 |
| SQLite | stream.events | 0.417 | 0.521 | 0.641 | 1.875 |
| SQLite | stream.proof_writes | 0.575 | 0.746 | 1.946 | 2.117 |
| PostgreSQL | event.arm | 0.062 | 0.116 | 0.13 | 0.632 |
| PostgreSQL | event.flush | 0.115 | 0.17 | 0.191 | 0.222 |
| PostgreSQL | event.hold | 1.04 | 1.337 | 1.847 | 2.445 |
| PostgreSQL | event.wait | 0.031 | 0.059 | 0.091 | 0.095 |
| PostgreSQL | fleet.arm | 0.14 | 2.293 | 2.555 | 6.038 |
| PostgreSQL | fleet.flush | 0.049 | 0.082 | 0.096 | 0.239 |
| PostgreSQL | fleet.hold | 0.773 | 2.922 | 3.169 | 7.467 |
| PostgreSQL | fleet.wait | 0.096 | 0.187 | 0.229 | 0.25 |
| PostgreSQL | proof.arm | 0.651 | 0.872 | 1.076 | 1.221 |
| PostgreSQL | proof.flush | 0.055 | 0.1 | 0.129 | 0.219 |
| PostgreSQL | proof.hold | 1.774 | 2.24 | 3.164 | 5.308 |
| PostgreSQL | proof.wait | 0.101 | 0.179 | 0.218 | 0.259 |
| PostgreSQL | receipt.arm | 0.528 | 0.708 | 0.856 | 1.123 |
| PostgreSQL | receipt.flush | 0.048 | 0.107 | 0.131 | 0.945 |
| PostgreSQL | receipt.hold | 1.249 | 1.665 | 2.027 | 4.775 |
| PostgreSQL | receipt.total | 1.474 | 1.98 | 2.398 | 5.135 |
| PostgreSQL | receipt.wait | 0.036 | 0.08 | 0.101 | 0.127 |
| PostgreSQL | receipt_and_event.total | 2.536 | 3.18 | 4.794 | 6.239 |
| PostgreSQL | stream.client_messages | 0.745 | 1.018 | 1.659 | 4.067 |
| PostgreSQL | stream.events | 0.85 | 1.055 | 1.577 | 2.1 |
| PostgreSQL | stream.proof_writes | 1.127 | 1.411 | 2.086 | 4.349 |

Earlier runs changed both workload and machine load. With no change capture
(c5039), p99 receipt plus event was 3.62 ms on SQLite and 2.09 ms on
PostgreSQL. With the first revision implementation under higher host load
(c5057), p99 was 5.91 ms and 28.65 ms respectively. The current version
avoids the full revision query for writes with no changes or only session
changes. Do not attribute all of the differences across runs to that change.

## Checks after the second code review

With a long read snapshot, the temporary marker used to check for unfinished
writes grew from 16 to 32 to 48 KiB over three batches of 512 writes on one
connection (c5128). Truncating it at commit bounded its size while preserving
the deferred guard. The Go pool also refused a server with fsync off. The
controller and ledger usage reports passed the race tests with separate
snapshots (c5127). Verification now checks PostgreSQL schema definitions
as well as the row counts, digests and stream heads.

Run c5133 passed 34 fixture tests, the Go transaction tests under the race
detector, and lint for the CLI and PostgreSQL packages. In the same run,
200 synchronized writes per operation gave these durations in milliseconds.

| Store | Operation | Median | p95 | p99 | Max |
| --- | --- | ---: | ---: | ---: | ---: |
| SQLite | Receipt | 1.468 | 1.692 | 3.053 | 21.668 |
| PostgreSQL | Receipt | 1.724 | 2.068 | 2.708 | 4.948 |
| SQLite | Receipt and event | 1.909 | 2.248 | 3.501 | 22.248 |
| PostgreSQL | Receipt and event | 2.854 | 3.374 | 4.021 | 7.416 |

## Go admission trial

Run c5153 used a temporary Go overlay on a private server. The overlay
substituted PostgreSQL bindings and the transaction wrapper, selected the
receipt and prompt scopes from the test, and ran the existing
StoreClientMessage and ApplyEngine methods. A proof transaction stayed
open while two simultaneous submissions produced one receipt and one
replay. A different ID using the same device sequence was refused. The
session recorded the first prompt and both the first-prompt and session
listeners fired once. The race detector passed. This used a held SQL proof
write, without executing the complete proof graph. Normal dispatch and
scope selection in the controller still need integration.

The Linux Nix check included the Go database tests and 35 fixture tests
in c5156. Preflight passed in c5149. Both checks predate the next query
review. Run c5169 subsequently reproduced selection of a command with
unknown end time and failure to project JSON containing an escaped NUL.

Run c5201 restored a disposable import with pg_dump and pg_restore. The
seal verified after restore, the event cursor stayed above a deleted ID
larger than 2^53, and change notifications still worked.

Run c5211 passed 42 Python tests, including the step summary and plan
evidence cases with escaped NULs. The PostgreSQL Go package and the
admission overlay passed under the race detector. PostgreSQL prepared
133 translated handwritten SQL statements in a scratch database. This
check excluded dynamic SQL and SQLite-specific introspection. The run
did not record the exact checkout revision.

## Verification boundary

The scratch sqlc generation retained all 1,025 queries. PostgreSQL prepared
all of them, and replacing the bindings in a temporary Go overlay compiled
the store tests (c5131). The fixture runs generated statements for a receipt,
prompt, queued state, replay and answer during a held proof. Preparation
alone cannot establish behavior for the other statements. The running store
still uses SQLite. The complete controller workload, production snapshot,
production-scale restore and supervised deployment remain separate checks.
