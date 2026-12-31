# Scheduling a durable process

Use `run_command` for direct and scheduled execution. For a quick command, omit `schedule`.
The current session host or commission placement applies unless you name a `host`.
For resource-intensive or long-running work, request CPU and memory so the Scheduler can
reserve capacity. A host alongside a schedule pins the reservation to that eligible host.
Neither choice moves the session. Installed Release observations, guarded effects and
direct `share` requests keep their existing execution rules.

## Talk to the Scheduler

The project conversation also accepts a scheduling answer before a first Design.
For example, “Ship to staging, and prefer builder for this project with a $2 scheduling cap.”
The Scheduler binds that preference and ceiling to the current Git project in one edit.
Linked worktrees share the decision. Use the fleet conversation for a change that affects
other projects. In either conversation a question alone grants nothing.

“Limit Common Frame scheduled work to $2 total” adds a ceiling across that project's
Designs, worktrees and session accounts. A $0 limit allows free hosts only.
Holds count before dispatch, including unanswered starts. Charges accumulate from
the first ceiling, including work settled after it was set. Ask to lift the extra
limit separately. Lifting or revising it preserves previous charges. A ceiling
cannot fund work. Each priced run still needs its approved project account.


Open the fleet Scheduler conversation to read enrolled hosts and the number of active and
waiting commands. A host label describes scheduling policy. A fresh sample alone does
not establish that a particular request has permission or fits. Opening the conversation
does not sample machines or start a model.

Name a project and an enrolled host in the same instruction. For example, “Prefer
‘Common Frame’ on builder” favors that project when equally eligible work competes.
Other projects can use idle capacity. Ask to stop preferring Common Frame on builder
to remove just that preference. A preference grants no spending authority.

“Make builder Common Frame only” keeps other scheduled work off builder even when idle.
Common Frame can still run elsewhere. “Replace builder’s exclusive project with Atlas”
switches the rule in one edit. Other projects remain blocked throughout the switch.
“Exclude Common Frame from builder” keeps that project off the host. Remove a project's
exclusion before making it exclusive. End exclusivity before excluding the same project.
If a worker start is unconfirmed, check the reply and retry once it is resolved.

Use the familiar checkout name. Spaces, hyphens, underscores and case do not distinguish
projects. Use the exact name for a checkout made up entirely of separators, such as
`_`. If names overlap, repeat the instruction with the qualified name from the reply.
If a checkout disappears, use the project ID shown on its rule to remove it.
Quoting the project name is fine. Reporting someone else's instruction or
quoting the whole request leaves policy unchanged.

Ask for a standing preference such as “Keep the media server lightly loaded.” The planner
prefers to place less CPU there when comparable alternatives fit. It can still put work
there, including when other hosts are busy. This preference imposes no CPU quota. Sampled
load and protected capacity still constrain what fits.

“Give me the desktop for three hours” reserves an enrolled host until the time shown in
the reply. New scheduled work cannot start there, even when the Scheduler makes no
placement choice. Unlaunched admissions return to the queue. Existing runs can finish.
Ask to end the reservation early or remove a standing preference separately. Expiry is
automatic across controller restarts, including when no conversation is open. Neither
cancellation nor expiry lifts an operator drain.

“Prefer builder for Common Frame and keep private inputs there” also restricts
private bindings to that enrolled machine for the project. Existing grants are
still required. This applies to both direct and scheduled commands. Public
commands remain eligible elsewhere. Replacing the machine under the same
display name cannot redirect private inputs.

Other scheduling rules govern scheduled commands only. Existing runs continue.
The Scheduler cannot commission a capture, move a session or grant access.
A trusted message records one decision and absolute expiry before applying it to the
observed host policy. Retrying the message cannot extend it or cancel a replacement.
Ask “Why is this command waiting?” to see the current rules and the last placement
decision. Active work keeps the reason recorded at admission across edits and restarts.
Queued work shows a pending decision until the controller has planned it.

### Enroll and operate machines

Ask the Scheduler about available machines. It shows detected controller capacity,
verified inventory offers, enrolled machines, owner decisions and waiting work.
A free configured command node can join individually. For example,
“Enroll builder for Common Frame with 4 CPUs and 8192 MiB.” For the controller
you can omit both numbers to use detected capacity. Detection accounts for
visible cgroup v2 memory limits and current use. Use the exact configured
machine name. The controller checks the command endpoint and pins its root.
If a remote node has no inventory capacity, supply both ceilings.

An enrollment grants the named project scheduled source access, including any
approved workspace snapshot. Choose only machines you trust with those bytes.
By default even an existing project grant cannot send private bindings there.
Explicitly include “allow private bindings” at enrollment to permit them, subject
to both project consents below. Enrollment does not install dependencies, create
an isolation boundary or authorize a new private binding. Keep secrets out of chat.
Use removal and a new enrollment to replace terms.

* “Drain builder” stops admissions. “Resume builder” checks its identity first.
  A reservation or an exclusion still applies after resume.
* “Interrupt builder, its boot is lost” confirms an actual loss. A disconnect
  alone cannot release a running reservation. Retries name the original boot.
* “Disable fleet sharing” and “Enable fleet reuse” control new opted-in result
  sharing across the fleet. A fresh request still runs independently.
* “Remove builder” ends membership once no work is held. For a type member
  this excludes the provider instance from automatic return, even if it also
  has an individual enrollment. “Remove type
  spot-small” withdraws the type and its members together. Drain active members
  and let them finish first.

### Bounded provider inventory

For an existing EC2 pool, say “Enroll type spot-small for Common Frame, source
only, $0.20 per hour and $1 total.” The hourly ceiling applies to each instance.
The total covers all instances together, even after disappearance or re-enrollment.
Amounts are USD with up to six fractional digits. Omitting both permits free
capacity only. Accounting covers scheduled work at the supplied rates. It cannot
bound actual provider invoices, idle costs or charges from outside Vada.
Vada does not contact a billing API, provision instances or terminate them.

An operator or trusted provider adapter supplies **verified** bindings in the
controller's private `delivery/machine-inventory.json`. This optional file is
outside the repository. Replace it atomically, protect it like the private
profile store and use a unique provider name per account and trust domain.
The following synthetic row illustrates the fields. Replace the sample identifiers
and expiry with independently established values for an authenticated command
route. Never populate the file from host labels, chat or checkout data.

```json
[
  {
    "name": "spot-a", "provider": "ec2-test", "instance": "i-example",
    "type": "spot-small", "root": "example-root", "boot": "example-boot",
    "platform": "linux/amd64", "cpus": 2, "memoryMib": 4096,
    "capabilities": ["build"], "hourlyMicros": 200000, "expires": 1800000000000
  }
]
```

The provider binding identifies the configured host route, provider instance,
command storage root identity, boot and platform. Only the trusted inventory
asserts membership in a type. The command endpoint must match before receiving
inputs or starting work. Give every temporary or priced instance an absolute
expiry in Unix milliseconds. Permanent free machines can belong to a type
without an expiry. Extending an otherwise unchanged lease preserves active
work. An expired inventory row still reserves the route, so it cannot become
a free configured node. Temporary machines accept repeatable work only.
Use an unambiguous type name and include an eligible instance when enrolling.
A missing, expired, mismatched or more expensive instance cannot start new work.
The controller reconciles inventory during placement and while idle. Eligible
new or returning members need no new owner message. Lost contact preserves
commitments until reconciliation or confirmed loss.

## Owner controls

Use the private session socket. Each line below is a separate JSON input to `vada delivery fleet`.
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

For an individual preauthorized temporary worker on the owner socket, set `transient`
and an absolute `expires` in Unix milliseconds. Priced temporary capacity needs a host
`budgetMicros`. Supply `hourlyMicros` in millionths of a dollar. No provisioning or provider
billing API is involved. Only repeatable work fits transient membership. Drain stops admission
and lets current work finish. Use `{"operationId":"lost","interrupt":"a"}` only when that
boot has actually been lost. It retires the boot and can permit replacement. A mere connection
failure is insufficient evidence of loss. Watch the account for unresolved cleanup or budget holds.
Disabling placement or sharing keeps history and existing work.

### Migrating existing projects

Legacy owner-socket enrollment makes a compatible host eligible for public scheduled work from every project.
Scheduler conversation enrollments add an independent named-project restriction.
A saved `scheduling.hosts` list naming only A leaves newly enrolled B eligible. Removing A
from that list withdraws its scheduling consent for private bindings. To restrict public
work, ask the Scheduler to exclude a project or dedicate a host to one project. Pause
placement during migration if you need to establish restrictions before new starts.
Direct placement and its separate `commandHosts` rules are unchanged.

Use `vada delivery control` on the owner socket to approve a complete project recipe
when you need activation, output collection, private bindings or spending authority.
For example, a locked flake with a report output can use

```json
{
  "operationId": "approve-tests", "designId": "example", "generation": 1,
  "environment": {
    "activate": "flake", "shell": "ci",
    "scheduling": {
      "budgetMicros": 0,
      "outputs": [{"argv": ["./bench"], "paths": ["report.json"]}]
    }
  }
}
```

A missing or zero budget permits only free placement. Each Design has its own account.
Ordinary operations on an approved source share one account across sessions and operation IDs.
A preference supplies no spending authority. To schedule private files or values on a remote
worker, authorize it in both `bindingHosts` and `scheduling.hosts` with `bindings:true`.
The source host still needs the scheduling consent for private inputs.
Retain existing recipe approvals when changing policy. The input version stays stable on
a scheduling-only edit. Actual binding changes require a different version. Project policy
is read again during placement and sharing. Same-user access is a trust boundary. Do not
approve a command or host that cannot be trusted with the inputs.

## Request and read

Run these calls through MCP or as JSON on stdin to `vada tool run_command`.
Run from a committed Git workspace root. An ordinary local or remote session needs no Design,
project registration, mapping or host list. The source node reports its Git checkout identity
with the snapshot. An unconfigured checkout uses host tools. For optional resource defaults
and activation see [checkout configuration](../command-placement.md#schedule-from-a-new-project).
A configured checkout or mapped
workspace uses its approved public inputs. Restore a damaged approval before scheduling.
Ordinary sessions receive no private Delivery bindings. Linked worktrees share project
placement rules while their environments and spending accounts remain distinct. A clone
is a separate project. A remote role workspace must match the checkout recorded at
placement to use the controller's public approval. If the workspace was replaced or
predates identity tracking, use a fresh checkout or place the role again. When an
unstarted host-tools request predates a new approval, cancel it and resubmit with a
new operation ID to use the approved environment. If a worker start is still unconfirmed,
retry the first approval once the worker confirms a start or cancellation. An unresolved
pre-upgrade project with an outstanding start also holds up new hard restrictions on
that worker. Restore the source approval so the Scheduler can identify the project again.
Use `quiet` to isolate measurements and request a fresh run for timing or external effects.

```json
{"operationId":"measure","argv":["./bench"],"schedule":{"cpus":4,"memoryMib":8192,"quiet":true}}
{"operationId":"measure","await":true}
```

The first call submits the work. Continue independently, inspect with the operation ID alone,
or add `await` to wait for a result or a prerequisite that needs attention. Add `cancel`
to withdraw your request. The same submission recovers the original operation, even if
the session has moved. Use another ID to request another run.

Vada identifies an Engineer's commission from the session and records an Observation
against it. A conversation directing a Design includes both `designId` and `generation`
on every evidence call and can set `revision` to an accepted Candidate ID.
Here an Engineer allows reuse and then waits for the result.

```json
{"operationId":"unit","argv":["./test"],"schedule":{"cpus":2,"memoryMib":4096},"reuse":true}
{"operationId":"unit","await":true}
```

Delivery's `retryAttempt` action can still request a fresh run of retained pinned inputs.
The full schedule takes `cpus`, `memoryMib`, optional `storageMib`, `devices`, `capabilities`,
`isolation`, `platform` (defaults to the controller OS/architecture), `quiet`, `maxMicros`,
`priority`, `deadline` (Unix milliseconds), `seconds` (default 3600), `repeatable`
and the input selectors below. The Shipper's MCP tool and role CLI both accept
the full request. For delegated delivery, commands and readbacks use the accepted
commit and run fresh. Omit edits and reuse. The controller rechecks the delivery
mandate before dispatch. Static Review cannot execute commands.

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

Remote scheduled transfers, staging and launch probes stay on the connection that
identified the worker. Reconnecting requires a new check of the spool and permission
to start. An amendment withdraws superseded scheduled consumers even after a grant.
If the host reboots before the final quiet observation, the controller records the
gap and reconciles the old run before admitting work on the new boot. Incomplete
workspace measurements leave no storage headroom until a complete sample succeeds.

On Linux, a helper in the scheduled command's session allows cleanup to identify
surviving session members after the worker and command leader disappear. This also
covers children that close inherited descriptors and clear their environment.
The helper uses a separate process group. A descendant that also starts a separate
session can escape this tracking. Use the worker scope for stronger containment.

Fresh requests use independent checkouts and launches. Realized immutable dependencies
may already exist. Output collection requires the exact approved argv and relative paths
to regular files. A fresh benchmark can produce a report without permission to share.
Look in `placement.outputs` on the controller for the consumer's private copy.
Each new request is fresh by default. Set `reuse:true` when an equivalent result suffices,
such as for deterministic tests, builds and analysis with known inputs. The Scheduler can
join live work, serve a verified successful result, or start a new execution. Commands
need no registration. Leave reuse off for external effects, live probes, independent
reproduction and measurements. New fleets support opted-in reuse by default. A saved
fleet switch still applies. The first realization can establish a closure for later matching. Host tools
with unknown identity run privately. Matching includes source and edits, activation,
closure, command, platform, bindings, external identities, isolation, outputs and limits.
Host pins must also match. Incomplete, failed, damaged or uncertain
results cannot supply a completed hit. Access and artifacts are checked at delivery.
Inspect the original execution and end time alongside the consumer's own receipt.

The shared store targets 24-hour retention, 10 GiB and 10,000 attempts. Receipt history
and private outputs have a 30-day retention window with periodic cleanup. Active claims
and unresolved accounts can extend retention. Design history survives eviction.
The PostgreSQL baseline adds `scheduling_records`. Follow the [schema cutover](../../internal/store/postgres/README.md)
before running on an existing cluster. Upgrade command nodes together with the controller for fleet protocol version 8.
The controller moves inline fleet accounts into a separate `fleet.settled` record
on the first ledger change. The two records share a transaction. Earlier controllers
cannot read the split format. Coordinate any rollback with database recovery.

## Port evidence

Local runs on Vermissian used the linked checkout based on
`fe64dbc095ed7771cc3b34010ac5ce408d052f9d`. The retained work supplied fleet algorithms,
the result store, source packaging, PostgreSQL version checks and parts of controller
reconciliation. This port uses the current command node and project preparation. Prior
worker protocols, automatic Candidate check lists, historical machine timings and prior
gate results do not establish results for this checkout.

### Regression runs at the retained port (fce422c4)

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

### Generation 2 corrections

The corrected port rechecks demand, host permission and binding versions before an
unacknowledged start. A queued subscriber must agree on repeatability and maximum
price to take responsibility for a launch. Source transfer size comes from the pinned
pack. Setup reserves room for both incoming and indexed copies even without an explicit
storage request. An explicit zero project budget overrides a tracked budget.

The quiet placement fixture uses both submission orders. A quiet test on B leaves room
for an ordinary third job on A alongside the GPU job. A quiet third job waits for a
host to empty. The public journeys check live subscriptions before releasing the
producer, remote private bindings on a separate disposable worker, and output from
the frozen Candidate. These tests exercise local agents on Vermissian.

A retrospective comparison in `TestSchedulingLedgerTransfer` seeded 1,000 settled
accounts and repeated a queued lookup, budget refresh, enqueue and active read three
times. Record payloads read across the SQL boundary fell from 2,296,440 bytes to
zero on a warm, unchanged ledger. Changing the budget wrote 586 bytes and the peer
read 586 bytes. These counts exclude query and protocol overhead. A cold load or
change to settled accounts still processes retained history.

### Retrospective synthetic replay

The integrated fleet suite at `901f36e896` ran `TestReplayConstraints` for 20 seeds.
Every policy received the same 70 arrivals per seed, giving 4,200 consumer outcomes.
The simulation uses synthetic durations, rates, closures, transfers and authorization.
It includes cleanup time, timeouts, cache freshness and interrupted transfers. It uses
the production planner without inference. Against first fit the Scheduler improved
makespan in 13 seeds and missed fewer deadlines in 17, while median wait was longer
in 18. Aggregate durations are minutes, transfers are GiB and spend is simulated USD.

Seed 101, 70 requests

| Measured in simulation | Local only | First fit | Scheduler |
|---|---|---|---|
| Makespan | 310.9 min | 218.4 min | 219.4 min |
| Median wait | 17.7 min | 7.1 min | 13.9 min |
| p95 wait | 171.5 min | 79.0 min | 80.0 min |
| Longest wait | 192.9 min | 100.3 min | 101.3 min |
| Timed out launches | 0 | 0 | 0 |
| Failed consumers | 0 | 0 | 0 |
| Deadline misses | 10 | 4 | 3 |
| Waited over an hour | 24 | 5 | 7 |
| Idle CPU-hours with eligible work | 0.00 | 0.00 | 1.41 |
| Peak CPU / memory | 8 / 16 GiB | 20 / 36 GiB | 20 / 36 GiB |
| Transfers | 7.00 GiB | 17.00 GiB | 20.00 GiB |
| Reuse hits / joins | 2 / 3 | 1 / 3 | 1 / 3 |
| Launches (interrupted) | 65 (0) | 67 (1) | 67 (1) |
| Spend | $0.000 | $0.193 | $0.192 |

Seeds 101 to 120, medians, and how often the Scheduler was better / equal / worse

| Measured in simulation | Local only | First fit | Scheduler | Against local only | Against first fit |
|---|---|---|---|---|---|
| Makespan | 349.51 | 240.72 | 218.36 | 20 / 0 / 0 | 13 / 0 / 7 |
| Median wait | 26.16 | 15.17 | 32.72 | 13 / 0 / 7 | 2 / 0 / 18 |
| p95 wait | 239.97 | 118.49 | 109.46 | 20 / 0 / 0 | 13 / 0 / 7 |
| Longest wait | 261.89 | 139.87 | 122.60 | 20 / 0 / 0 | 14 / 0 / 6 |
| Timed out launches | 0.00 | 0.00 | 0.00 | 1 / 19 / 0 | 1 / 19 / 0 |
| Failed consumers | 0.00 | 0.00 | 0.00 | 1 / 19 / 0 | 1 / 19 / 0 |
| Deadline misses | 13.00 | 9.00 | 5.00 | 20 / 0 / 0 | 17 / 2 / 1 |
| Waited over an hour | 26.00 | 12.00 | 19.00 | 17 / 1 / 2 | 1 / 1 / 18 |
| Idle CPU-hours with eligible work | 0.00 | 0.00 | 0.55 | 0 / 0 / 20 | 0 / 0 / 20 |
| Transfers | 7.00 | 19.00 | 22.00 | 0 / 0 / 20 | 1 / 4 / 15 |
| Launches (interrupted) | 68.00 | 70.00 | 70.00 | 0 / 2 / 18 | 5 / 10 / 5 |
| Spend USD | 0.00 | 0.19 | 0.19 | 0 / 0 / 20 | 15 / 0 / 5 |

| Estimate, not measured (seed 101) | Local only | First fit | Scheduler |
|---|---|---|---|
| Runtime avoided by reuse, from declared estimates | 0.4 h | 0.3 h | 0.3 h |
