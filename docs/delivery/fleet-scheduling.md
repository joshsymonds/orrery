# Scheduling a durable process

A Director or Worker can request placement on a capture it is already authorized to make.
This choice applies to that process alone. Omitting `schedule` keeps [ordinary execution](durable-execution.md)
and [manual placement](placement.md). No session is moved. An installed Release observation, guarded
effect, manual host selection or direct `share` request cannot also request Scheduling.

## Owner controls

Use the private session socket. Each line below is a separate JSON input to `orrery delivery fleet`.
An empty object reads current state. Give each change its own stable operation ID.

```json
{"operationId":"add-a","enroll":{"name":"a","cpus":8,"memoryMib":16384,"devices":["gpu"]}}
{"operationId":"add-b","enroll":{"name":"b","cpus":4,"memoryMib":8192}}
{"operationId":"sharing","enable":{"reuse":true}}
{"operationId":"pause","enable":{"placement":false,"reuse":false}}
{"operationId":"continue","enable":{"placement":true}}
{"operationId":"maintenance","drain":"a"}
{"operationId":"ready","resume":"a"}
{}
```

Enroll an existing local or connected command host. Supply usable ceilings, including
`storageMib` if requested. The protected CPU, memory and storage fields subtract from those
ceilings. A device name stands for one unit. Capabilities and isolation labels describe guarantees
the operator has established on that host. They do not install tools or create a sandbox.
Admission reserves declared resources and accounts for sampled use and overruns. It does
not impose per-process kernel quotas. Unmanaged activity can affect even a quiet measurement.

For a preauthorized temporary worker, including one already running on EC2, set `transient`
and an absolute `expires` in Unix milliseconds. Priced temporary capacity needs a host
`budgetMicros`. Supply `hourlyMicros` in millionths of a dollar. No provisioning or provider
billing API is involved. Only repeatable work fits transient membership. Drain stops admission
and lets current work finish. Use `{"operationId":"lost","interrupt":"a"}` only when that
boot has actually been lost. It retires the boot and can permit replacement. A mere connection
failure is insufficient evidence of loss. Watch the account for unresolved cleanup or budget holds.
Disabling placement or sharing keeps history and existing work.

Enrollment grants no access to a project. Approve the entire project recipe with
`orrery delivery control` on the owner socket. For example, given an existing locked flake
and two already enrolled hosts, an approval could be

```json
{
  "operationId": "approve-tests", "designId": "example", "generation": 1,
  "environment": {
    "activate": "flake", "shell": "ci",
    "scheduling": {
      "hosts": [{"host": "a"}, {"host": "b"}],
      "budgetMicros": 0,
      "outputs": [{"argv": ["./bench"], "paths": ["report.json"]}],
      "reusable": [{"argv": ["./lint"], "freshSeconds": 600}]
    }
  }
}
```

A zero Design budget permits only free placement. An additional `bindings:true` on a host
grant and the existing project binding permission are both necessary for private data.
Retain existing recipe approvals when changing policy. The input version stays stable on
a scheduling-only edit. Actual binding changes require a different version. Project policy
is read again during placement and sharing. Same-user access is a trust boundary. Do not
approve a command or host that cannot be trusted with the inputs.

## Request and read

Use these objects with the role's MCP tools or as stdin to `orrery tool delivery_act` and
`orrery tool delivery_inspect`. The first returns a durable attempt. Inspect without `await`
to see current placement. Await can return a prerequisite that needs attention.

```json
{"designId":"example","generation":1,"operationId":"measure","capture":{"argv":["./bench"],"schedule":{"cpus":4,"memoryMib":8192,"quiet":true}}}
{"designId":"example","part":"attempt","id":"measure","await":true}
```

A surviving authorized reader can recover by operation ID after session loss. Repeat a
submission unchanged to recover its receipt. Different content under that ID is refused.
To withdraw an active consumer or explicitly retry an ended one, use separate actions.

```json
{"designId":"example","generation":1,"operationId":"withdraw","stopAttempt":"measure"}
{"designId":"example","generation":1,"operationId":"measure-again","retryAttempt":"measure"}
```

Retry starts fresh on the pinned source, subject to current approvals and retained inputs.
Use a new capture to change placement terms or return to ordinary execution.
The full schedule takes `cpus`, `memoryMib`, optional `storageMib`, `devices`, `capabilities`,
`isolation`, `platform` (defaults to the controller OS/architecture), `quiet`, `maxMicros`,
`priority`, `deadline` (Unix milliseconds), `seconds` (default 3600), `repeatable`, `reuse`
and the input selectors below. The Shipper's compact MCP listing shows CPU, memory, quiet
and reuse. Its role CLI accepts the full request. Sessions without a role hint omit
Scheduling from the advertised table.

For a workspace, list every uncommitted change in `edits`. For a deliberately narrower
request set `selected:true` to send HEAD with just the listed edits. Omit edits in that
mode for the committed tree. Inspect `placement.excluded` for the number of excluded
changes. Ignored local files do not travel as source. `includeBase:true` includes the
agreed base for a comparison, without exporting intermediate history. For a base or
frozen Candidate use the usual `revision` field on the Engineer's capture and omit edits. Remote
workspace snapshots are taken on the role host. Committed local source can be packed
after a miss. The destination verifies the pack, commit and tree, uses its configured
builders and substituters for activation, and records store path and closure evidence.
Use `external` for ordered SHA-256 content identities in `sha256:<lowercase hex>` form.
These are caller assertions. They do not transfer files or pin a changing service.

An assembler can designate a frozen Candidate capture before Review. That check must
run fresh. A retry on a different host cannot discharge a failure. Static Review and
the synchronous experimental exception retain their existing scopes. No automatic list
of Candidate commands runs. A hit provides evidence only. Independent Review and the
Director's fulfillment decision remain necessary.

## Placement, recovery and reuse

The planner considers the whole waiting queue, including resource contention, age,
runtime and demand samples for comparable inputs, uncertainty, locality, deadlines,
cost, fairness and interruption risk. Safe backfill protects older work. Routine decisions
are mechanical. A contested choice can present bounded feasible alternatives to the
Scheduler. The ledger rejects stale or invented answers and rechecks admission before
starting. Inspect `placement.reason`, `nextWake` when known, host, boot and fence.
Quiet placement excludes competitors through setup, execution and cleanup. Evidence
includes sampled interference, queue and execution milliseconds, acknowledged starts,
attributed cost and cleanup status. Sampling can miss short processes.

The dispatch hold commits capacity and the maximum price. The worker records a launch
before setup. A cancelled transfer has no launch charge. Costs use the configured
hourly rate and the largest resource share, or the whole host for quiet work. The ledger
rounds time up to seconds and charges once through completion or last contact.
An interrupted dispatch with no acknowledgment retains a budget hold pending evidence.
A lost response is reconciled against the same node spool. A lost non-repeatable run
can leave effects unknown. For repeatable work automatic replacement is bounded to
three attempts in total. Detaching one subscriber leaves the others running.

Fresh requests use independent checkouts and launches. Realized immutable dependencies
may already exist. Output collection requires the exact approved argv and relative paths
to regular files. A fresh benchmark can produce a report without permission to share.
Look in `placement.outputs` on the controller for the consumer's private copy.
Use `reuse:true` only for project-approved deterministic commands with declared inputs,
no external effects and no need for a new health check or sample. Sharing is off by
default. The first realization can establish a closure for later matching. Host tools
with unknown identity run privately. Matching includes source and edits, activation,
closure, command, platform, bindings, external identities, isolation, outputs and limits.
A zero freshness interval permits joins only. Incomplete, failed, damaged or uncertain
results cannot supply a completed hit. Access and artifacts are checked at delivery.
Inspect the original execution and end time alongside the consumer's own receipt.

The shared store targets 24-hour retention, 10 GiB and 10,000 attempts. Receipt history
and private outputs have a 30-day retention window with periodic cleanup. Active claims
and unresolved accounts can extend retention. Design history survives eviction.
The PostgreSQL baseline adds `scheduling_records`. Follow the [schema cutover](../../internal/store/postgres/README.md)
before running on an existing cluster. Upgrade command nodes together with the controller for fleet protocol version 8.

## Port evidence

Local runs on Vermissian used the linked checkout based on
`fe64dbc095ed7771cc3b34010ac5ce408d052f9d`. The retained work supplied fleet algorithms,
the result store, source packaging, PostgreSQL version checks and parts of controller
reconciliation. This port uses the current command node and project preparation. Prior
worker protocols, automatic Candidate check lists, historical machine timings and prior
gate results do not establish results for this checkout.

### Regression runs

The following Go commands ran through `scripts/in-devenv -c`. These were incremental
runs. The combined gates also select packages outside Delivery because the wire and
store definitions changed.

| Command | Observed result |
|---|---|
| `go test ./internal/delivery/scheduling/fleet -run "TestTransferIsNotALaunch\|TestReplayConsumers"` | Initially counted one launch and 5,000 micros without a worker. The replay admitted a cross-closure join, measured one wait and missed the late subscriber. Both corrected cases passed. |
| `go test ./internal/delivery/scheduling/fleet -run TestInterruptBeforeAcknowledgment` | Initially dropped a 100,000-micro commitment and refused the recovered start. Passed with one launch and 5,000 micros after replaying the acknowledgment twice. |
| `go test ./internal/integration -run TestSchedulingRecoversByOperation -count=1` | Initially rejected the fleet verb. Passed after integration, with two recorded starts across controller death, recovered output, exit status and changed-content refusal. |
| `go test -timeout=100s -v ./internal/integration -run TestSchedulingSharesOneLaunch -count=1` | Caught a read requiring an operation ID, then a retry losing its attempt on replay. Passed with CLI and MCP submissions and reads, a named shell, fresh output without sharing approval, concurrent subscribers, observed detach, hit, independent retries and a shell change. |
| `go test -v -count=1 -timeout=100s ./internal/delivery -run "TestCancelEndsASilentTransfer\|TestScheduledTerminalBeforeReply\|TestScheduledPacking"` | Passed with disposable command agents. Both packing orders held until the full queue existed. A lost terminal reply recovered selected edits and one execution. A silent transfer cancelled with zero launches, charges and reserved CPUs. |
| `go test -v -count=1 ./internal/delivery -run "TestStoreLearnsWhatItMissed\|TestSharedRunSurvivesTheLossOfAnyWrite\|TestInterruptedPreparationLeavesNoEdits"` | Passed. Faults cover the fleet and Design writes, subscription reply loss, store absence and retained versus abandoned inputs. They do not enumerate every disk write. |
| `go test -timeout=100s -v ./internal/integration -run TestSchedulingReportsAContaminatedQuietRun -count=1` | Passed with a clean control, short and sampled simulated interference, deferred competing work and separate wait and run durations. |
| `go test ./internal/fleetctl ./internal/delivery -run "TestFleetIsProtobuf\|TestFleetProtocolCoversWire\|TestScheduledTerminalBeforeReply"` | The first combined gate rejected encoded source and sample fields and the stale fleet version. Typed protobuf messages and a new fingerprint passed the protocol and lost-reply tests. |

The same public fixtures exercised a synthetic private profile, transient enrollment during
a backlog, budget and non-repeatable refusal, drain and interruption, and a fresh frozen
Candidate capture beside an ordinary check. The transient case withdrew the queued
replacement. No cloud worker was bought. The synthetic flake distinguishes shell names
and rejects default activation. These journeys make no measurement of a real remote
builder, a paid model, cloud cost, deployment or a production speedup.

### Synthetic replay

`go test -v ./internal/delivery/scheduling/fleet -run TestReplay` passed.
Every policy received the same 70 arrivals for each of 20 seeds, giving 4,200 consumer
outcomes. The replay uses synthetic durations, worker rates, closure identities, transfer
sizes and authorization. It separately checks feasible starts and accounts for joins,
hits and deadlines per consumer. The scheduler uses the production planner without
inference. A lower makespan sometimes comes with longer waits. Durations in the aggregate
table are minutes, transfers are GiB and spend is simulated USD.

Seed 101, 70 requests

| Measured in simulation | Local only | First fit | Scheduler |
|---|---|---|---|
| Makespan | 307.0 min | 212.8 min | 205.1 min |
| Median wait | 15.7 min | 8.6 min | 10.1 min |
| p95 wait | 167.6 min | 73.4 min | 65.7 min |
| Longest wait | 189.0 min | 94.8 min | 87.0 min |
| Deadline misses | 9 | 4 | 1 |
| Waited over an hour | 23 | 5 | 6 |
| Idle CPU-hours with eligible work | 0.00 | 0.00 | 0.43 |
| Peak CPU / memory | 8 / 16 GiB | 20 / 36 GiB | 20 / 38 GiB |
| Transfers | 7 GiB | 20 GiB | 19 GiB |
| Reuse hits / joins | 5 / 3 | 3 / 5 | 4 / 4 |
| Launches (interrupted) | 62 (0) | 63 (1) | 64 (2) |
| Spend | $0.000 | $0.200 | $0.205 |

Seeds 101 to 120, medians, and in how many the Scheduler was better / equal / worse

| Measured in simulation | Local only | First fit | Scheduler | Against local only | Against first fit |
|---|---|---|---|---|---|
| Makespan | 343.83 | 227.83 | 211.40 | 20 / 0 / 0 | 15 / 0 / 5 |
| Median wait | 26.17 | 14.08 | 32.23 | 12 / 0 / 8 | 5 / 0 / 15 |
| p95 wait | 230.72 | 103.20 | 109.35 | 20 / 0 / 0 | 14 / 0 / 6 |
| Longest wait | 256.97 | 129.10 | 122.60 | 20 / 0 / 0 | 15 / 0 / 5 |
| Deadline misses | 13.00 | 9.00 | 6.00 | 20 / 0 / 0 | 17 / 2 / 1 |
| Waited over an hour | 26.00 | 12.00 | 16.00 | 18 / 0 / 2 | 3 / 2 / 15 |
| Idle CPU-hours with eligible work | 0.00 | 0.00 | 0.42 | 0 / 0 / 20 | 0 / 0 / 20 |
| Transfers | 7.00 | 19.00 | 21.00 | 0 / 0 / 20 | 2 / 5 / 13 |
| Launches | 66.00 | 66.00 | 66.00 | 0 / 2 / 18 | 3 / 13 / 4 |
| Spend USD | 0.00 | 0.20 | 0.19 | 0 / 0 / 20 | 15 / 0 / 5 |

| Estimated savings (seed 101) | Local only | First fit | Scheduler |
|---|---|---|---|
| Runtime avoided by reuse, from declared estimates | 0.6 h | 0.6 h | 0.6 h |
