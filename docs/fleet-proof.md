# Private fleet proof, version 1

An exercise joins ordinary [fleet work](fleet.md) and independently observed facts. It is not a new kind of grant.
The controller must supply each service explicitly. Both RPCs default to `Unavailable`.
The driver does not activate execution, install new authority or start a provider.
`prooftest.FourSlots` requires a test handle and returns fresh invented data: four projects on one board, not a complete
scenario or an installation source. Neither a fixture nor absence proves a live run.

## Authority and adapter boundaries

`ServeConfig.FleetProofControl` and `ServeConfig.FleetReceipts` take separate Connect handlers. Only the controller
session handler mounts them. Neither service is on the relay, public API or client inbox. Socket access alone does not
make a caller an operator. The daemon must supply authenticated caller context to each handler. Never infer identity
from a request field, scenario file or untrusted header. A step or capture can be authorized to read without being
able to exercise. Verification has no control client.

* **Control:** `ExerciseFleet` takes just a versioned, installed scenario ID and an exercise ID. These are opaque
  identifiers, not paths, commands or instructions. Reject unknown versions, fields and unsafe IDs. `Operator.Resolve`
  must first establish existing local operator authority and that the caller holds no work grant. Resolve bindings
  privately under that authority. Persist the exercise key, immutable scenario fingerprint and occurrence identities
  before effects. The same key identifies the same run, including after reply loss; a changed binding is a conflict.
  A response without a receipt identifies an unpublished exercise, not success.
* **Work:** `Scenario.Bindings` holds private `fleet.Binding` values, never evidence. Use `fleet.Binder` to pin and
  revalidate each occurrence. Preflight the whole combination, including active protocol, current reach, locality,
  tools, policy, price and budget, before submitting any. If an adapter or prerequisite is missing, refuse with a safe
  reason. `Admission.Submit` enqueues through ordinary Warden admission without waiting for a grant. Submit competitors
  independently; no host choice, synthetic caller, direct execution, alternate launcher or credential forwarding.
  On ambiguity, read `Reconcile` and the journal. Never automatically repeat an effect. A later measurement-driven
  submission has its own key and links to the prior request and feedback record.
* **Observation:** `Observer.ReadFleetHistory` is the read side of `fleet.Journal`. `Observe` returns independent
  snapshots, not scenario assertions or copies of Warden's explanation. Preserve failed reads and unresolved outcomes.
  `Disposable.Interrupt` is a separate existing-operator boundary, not an RPC. In one fenced operation reauthorize and
  check exact current ownership, freshness, disposable status, isolation, no other work, no pending collection and
  certain occupancy. Otherwise do nothing. Reconcile by intervention ID and fence after any ambiguous reply. Link
  loss, pending occupancy and failed lists do not establish disappearance. An intervention observation cannot
  authorize another intervention.
* **Composition:** wire `Driver` to these adapters and `Sealer` behind control; wire only an authorized `Reader` to
  the receipt service. Do not import test builders. Keep raw state, operator credentials and the private launcher
  on the controller. Reads and reports must require no work grant, writes, migrations, remote access or credentials.

## Starting and stopping an exercise

Only **after all releases**, the Director runs on the controller (ultraviolet) in an authenticated local operator session,
**outside a work grant**. With invented opaque handles, the command is:

```sh
orrery fleet exercise quartet run-amber
```

This invokes `FleetProofControl.ExerciseFleet` once. The first handle selects an installed private scenario; the
second names this exercise and its receipt. Neither takes a path. Use a fresh key only for a genuinely new exercise.
This is a controller operation, not `orrery command run`, an evidence capture, a step tool or an instruction to launch a box. A receipt means
**published**, not proven. Verify it separately.

The daemon installs both handlers on `sessions.sock` after constructing the relay. `InstallSessionProof` checks
that the listener and `CommandRuns` use the same store and installation root. The clock, SQLite journal, managed
ingress, binder and negotiator come from ordinary cutover, not the scenario. Before cutover or without the optional
private factory, exercise refuses without submission. Ordinary commands still use their normal pool.

**Private assembly.** Supply the controller's authenticated session, deployment and safety readers through
`ProductionConnections.Authority`. The optional `Exercise` supplier provides the operator fence, provider and
billing prefix reader, validity horizon and subscription. Leave the controller-owned fields empty. The daemon
constructs the plans, collection, transaction and verifier delivery. Only after restoring the ordinary broker,
protected slot and attempts does it attach the proof factory to the same command service. Check the proof
availability diagnostic before preparing callers. Ordinary service remains available without this installation.

Prepare these inputs under private custody:

* `Access` resolves an existing local operator session for the kernel peer's PID **and start ticks**. Account for
  steps, holders, children and detached work against the supplied process lineage and live grant rows. Return
  complete clearance only for a known operator outside work. The adapter independently checks process incarnation,
  stable ancestry and local grant clients before accepting the result. No header, same UID, or installation record
  confers permission. Unavailable process accounting prevents exercise.
* `Plans` contains immutable private `ProofPlan` records keyed by exact versioned scenario and exercise handles.
  Reserve distinct request IDs across plans. `Deployment.Current` reads raw current pins independently. `Approve`
  must return fresh authenticated input, policy, loss and price checks on each real request. The adapter also
  checks the existing guarded launcher's corroborated inventory, occupancy, authorization and budget, and checks
  protocol support on the eligible routes themselves. Neither a quote nor a manifest grants spending authority.
* `Open` supplies a fresh, exercise-scoped `ProofCursor` over independent destination, test, provider, billing,
  collector, origin and policy snapshots. Bind resources to the call context. Reads must work before the first
  enqueue, including an empty snapshot, and be non-consuming. `Next` advances their shared cut in causal collection
  order (in particular budget before launch, absence before billing). Never populate a source from the scenario.
  `Loss` is a separately installed `ProofLossOperator`: it must provide fenced interruption and exact read-only
  intervention lookup. Neither launcher retirement nor the destruction verifier can replace this authority.
* Install the owner-only `fleet-proof` directory beside the controller database, outside repositories. At each
  deployment atomically replace `deployed-SCENARIO.pb` there (regular file, mode 0400) with the protobuf `ProofTuple`
  from `ReceiptWriter.RedactTuple` of **current release and installation state** for that scenario. Invalidate the
  old projection before changing deployment. Use the writer's stable private key, never copy pins from a receipt.
  The controller compares this projection before driving and independently rechecks raw pins through
  `Deployment.Current`. The local verifier needs only the projected file and the protected publications.

Prepare the named occurrences through their ordinary services before invoking control. Only the exact registered
requests rendezvous at managed `Acquire`, before broker intake. Their normal callers retain the launch envelope,
grant stream, withdrawal, transport and completion. An absent caller fails preflight; a plan cannot start a command.
Submission releases that caller with the driver's arrival stamp and waits for the committed queue position, **not**
a grant. Broker binding must still match the preflight request. Readoption takes the stamped arrival and owner from
the journal. The synthetic relocation probe alone has no executable caller: its policy-only stream goes through the
same broker with no eligible placement, even locally. Warden still decides the response. Withdraw unsubmitted work
through the ordinary services before removing its installation. Do not use a proof registration to restrict work
that would otherwise be unauthorized: ordinary service is independent of proof availability.

`TestFleetR9_CommandProofPort` and `TestFleetR9_InstalledProofQueue` use synthetic private dependencies to test
this binding. They do not install operator authority, observation feeds, guarded loss or deployment pins, run the
live scenario, or supply the Director's later live receipt.

`TestFleetR12_InstalledProofService` checks synthetic readiness through the daemon, session socket and separate
verifier relay. Its invented worker, launcher and billing service exercise one ordinary disposable attempt.
The sealed partial evidence checks delivery and recovery. Only the Director's later live exercise after release
can supply the full proof. Never install test records or use the synthetic receipt as live evidence.

Stop on a missing prerequisite, changed pins, unreachable route, uncertain authority or unresolved occupancy;
restore the corresponding capability and revalidate before a new exercise. Queue inspection must read the pinned
profile and current private policy for each occurrence, including hard limits, game-free inputs, output and dump restrictions. Do not substitute predicted
placement, cached availability or a quote for spending authority. The existing guard must still enforce one spot
instance, current budget and SSH reach at use. No controller worker, credential transfer, remote game input,
on-demand capacity, second box or new launcher is permitted.

The installed `Program` names workload IDs, not commands. Map the game-free device oracle and source gate to one
slot, strict game-free source and full suite plus synthetic site-bound denial probe to another, both Orrery checks
to a third, and a previously unrelated existing command to the fourth. The fourth participant adds only
`.orrery/fleet.toml` naming its existing command, lock, inputs, outputs and constraints. Validate the declaration
with `orrery fleet validate --explain .orrery/fleet.toml`, then bind it like any other occurrence. Do not add a
project adapter, placement rule or transport script. Supply distinct
occurrences for compatible load, competing exclusivity, progress under handoff, disposable stall with permitted
dump, separate disposable loss and the measured repeat of the compatible invocation. The controller must resolve
the same occurrence IDs, keys and original preflight bindings on recovery. The driver stamps actual queue arrival
at the first-wave claim and separately at the durable measured repeat intent. `InvocationDigest` hashes deterministic v1
`FleetRequest` bytes with only argv populated. The probe is a **non-dispatchable** policy request; no input is sent.
Enqueue all competitors without awaiting decisions. Only after successful measured work and independent acceptance
is the distinct repeat submitted. Estimate correction belongs to the normal requester. Warden alone decides
admission, placement, next looks, relief, loss recovery and retirement.

Buffer exercise events before the first enqueue. `Next` waits for journal or independent source changes, not a
poll timer. Keep collection open through confirmed disappearance, fenced late return, replacement result,
collection, billing and observed idle retirement to zero. Keep durable source snapshots, including superseded and
failed observations, available by exercise ID. A failed list or disconnect is not disappearance. End collection
explicitly to seal the available evidence, including gaps. If an isolated disposable attempt never becomes safe,
leave interruption unproven. `InterruptIf` must hold the actual operator fence through the final check **and**
effect; do not implement it as a separate check then a kill.

Cancellation is **not rollback**. Stop the control call to stop driving new actions, not to cancel already queued
work. Leave ordinary holders, Warden and collection running. Do not delete the synced claim or intent files. A
duplicate control call refuses the key. After a lost reply check for the immutable publication by ID first. For an
unpublished claim, use the same authorized controller dependencies and `Runner.Recover` with the original request
after the first writer exits. Recovery compares the private binding fingerprint, reads all occurrence histories
and looks up the exact intervention; it can seal but never submit or interrupt. Changed pins, damaged state or
unresolved effects require operator reconciliation, not a new ID to retry. Never infer that a missing reply means
nothing happened.

## Private provider and billing observations

Bind `ProofServicePorts.Provider` to the authenticated collection on vermissian. Its `Read` returns the immutable
`ProviderPrefix` for the exact exercise and generation, initially empty. Preserve acquisition timestamps, order
and failed observations across restart. Keep launch tokens and raw replies private. Use `ReadProofList` for the
existing two-region class inventory and monthly USD budget, and `ReadProofOperation` for durable launcher
operations. These reads have no effect authority. Store the serialized guard decision with the pre-issue sample.
Join by launch operation to the exact machine, instance, lease, grant, holder and attempt before publishing the
bound budget and launch together. Use the original observation time even when the binding arrives later.

The launcher operation ID and digest of the operation record identify the action evidence for the lease or
release. In the installed prefix use the provider instance ID for the owner and keep the route name separately
on the target. Bind the exact machine incarnation to region and provider ID. Supply the independent stop ID and
exact fenced intervention for a controlled loss. The launcher operation key is `proof-` followed by the lowercase
SHA-256 hex digest of the intervention ID. After reply loss look up that same key and verify the operator record,
the retiring and terminated coordinates and independent absence. Leave uncertain work charged until ordinary
joined settlement and verified disposal. Never issue retirement again to recover a missing reply. The collector
separately proves idle cleanup for retirement. Preserve pending, uncertain and foreign occupants. A missing row
cannot release the slot. Confirm the owned terminated incarnation and a current complete zero list before
replacement. Recovery merges the source streams by collection time without replaying effects.

Supply an `InstanceBill` from an authenticated resource-level billing record keyed by region and EC2 instance ID
after confirmed disappearance. Keep collection open for delayed charges. At final collection, record an empty
bill for an unavailable read. Missing quantities stay unknown. The spot price query supplies a quote only.
Neither monthly spend changes nor elapsed inventory time establish a charge or billable interval.

**Outstanding live evidence** includes the actual guard, operation and ownership joins, disappearance, retirement
and resource-level bills. The existing launcher reads expose no per-instance billing record. The missing private
capability is read access to the relevant resource-ID line items of a billing export (usage duration or actual
charge and any applicable rate). This adapter adds no AWS permissions. Synthetic responses prove the collection
path only.

## Disposable intervention

Ordinary retirement still requires an idle slot. The disposable exercise uses a separate transaction and the same
private vermissian termination command. The operator service must hold exclusive control of its approval and the
destination's work and collection state throughout the callback. Supply that boundary through
`ProofServicePorts.Operator`. An authenticated session, UID, scenario, readiness check, retirement permission or
design decision alone grants no authority. No live operator service or approval is installed by this change.
If only snapshots are available, leave intervention unavailable.

The protected reader must return current explicit approval for the exact exercise, workload, intervention,
provider observation, request, lease, grant, holder, attempt, machine incarnation and instance. The controller
checks the live broker reservation and durable use, independently reads destination activity and rechecks
provider ownership, budget, shutdown and the single slot. Missing or revoked approval, competing claims,
other activity, incomplete collection, foreign arrivals, uncertain lists and changed identities stop issue.
The broker closes placement and the store fences competing writes to that request during the final check and
issue. Other requests retain their own write access.

The capacity journal records the target, attempt digest and unique launcher operation before issue. Only the
inserting transaction can invoke the command with the configured name, operation, region and provider ID.
After a lost reply or restart, even after lease release, look up that same intervention. Never resend it.
Confirmation requires the matching launcher retirement and termination events and independent covered absence.
A command exit, missing list entry or disconnect leaves loss unproved. The slot stays occupied until affirmative
absence. Ordinary capacity reconciliation then fences that boot, accounts outstanding interrupted work once
and wakes Warden. Only a fresh ruling can open a replacement.

## What the receipt joins

The private [engine schema](../proto/orrery/engine/v1/fleet_proof.proto) defines `FleetExercise`. The exercised tuple
comes from trusted release and installation state. Record each Change's delivered revision, release version and digest,
deployed revision, installation and deployment fingerprints, and the resolved scenario fingerprint. `ProofProfile`
indexes every required invocation by unique workload ID within the exercise, slot and opaque project ID. A slot may
have several workloads. Bind expected pins, platform, tools, inputs, invocation and worktree fingerprints and applicable
device, cache and locality requirements here, not in facts returned by a requester. The fourth slot needs only its
declaration and normal binding. Do not branch admission or transport on a slot.

`ProofHistory` projects one journal occurrence. Keep arrival, queue, work keys, reproduction, original code and
manifest pins, source, policy, runner, capabilities, profile, lock, floor and estimate. Keep **all** typed records in
append order, including superseded and uncertain records. `fleetproof.ValidateLinks` reuses `fleet.History` link
validation; that alone cannot establish a complete trace. Board request IDs join the common queue. Record IDs are
scoped by request; grant and holder names do not replace a lease record ID. Machine identity always includes incarnation.

Each independent observation has a unique ID, source, provenance and observation timestamp. Retain validity bounds
where freshness matters and link corrections to earlier observation IDs. Preserve collection order, not a sort by
peer clocks. Use the relevant request, record, lease, grant, holder, attempt and machine fence; join class-wide lists
and bills by instance ID even when no single attempt applies. Never treat a new incarnation as the old one.

| Evidence | Comparison |
| --- | --- |
| Destination and process | Compare actual invocation, base, worktree, lock, policy, inputs and execution interval to pins and journal. Join process identity and progress counters with named units through pressure, handoff, relief or stall. |
| Measurements | Wall and CPU are microseconds, cores are CPU divided by nonzero wall, RAM and VRAM are peak bytes. GPU count and utilization fraction are separate. Preserve missing dimensions on estimates, samples and feedback. |
| Tests and device | Join report hash, invocation, platform, tools, strict/game-free flags, pass/fail/skip counts and exit status to the accepted attempt. Join device, ICD, verified fork, authorization and exclusive lease on the same machine. Usable shared or dedicated heap bytes are distinct from transient free bytes. |
| Denial and artifacts | Correlate the synthetic relocation probe, policy, refusal and absence of fallback or escapes. Compare both ends of transfers by direction, permission, artifact ID, SHA-256 and size in bytes. A dump reference is not dump content. |
| Provider, cost and cleanup | Preserve full class lists (including pending and uncertain entries), action receipts, spot status, authority and interruption facts. Billable microseconds are supplied, not inferred from list time. Amounts are millionths of USD, rates per hour. Compare result acceptance and late rejection separately from worktree cleanup, release and confirmed idle retirement. |

Timestamps are protobuf UTC instants. Optional numeric and boolean fields distinguish observed zero and false from
unknown. Never infer a measurement from a default getter. An absent price is not free; a missing list is not empty.
A successful, certain list with no rows is an observation of zero. Provenance describes how evidence was obtained,
not its subject: a live policy denial of a synthetic input is a live observation. Never relabel fixture facts as live.

## Redaction, sealing and lookup

1. Project before publication. Never serialize `Scenario`, `fleet.Binding`, raw `FleetRequest`, argv, environment,
   repository paths, accounts, endpoints, credentials, private mappings, game content, logs, dumps or raw errors.
   Use stable opaque aliases for every private identifier across all joins, including the reused work-key repository,
   machine, device, lock-path, tool-entry and declaration-ref fields. Preserve immutable revision and content hashes.
   Retain meaningful safe reason codes instead of copying journal prose. Validate nested reused fields too: a protobuf
   type alone does not sanitize its strings. Reject unknown fields recursively, unsafe values and ambiguous aliases.
2. Version 1 seals exactly the Go protobuf `MarshalOptions{Deterministic:true}` encoding of that `FleetExercise`,
   without framing, compression, digest field, trailing newline or JSON conversion. Freeze repeated-field order before
   sealing. `FleetReceiptRef` carries the matching version, immutable receipt ID and lowercase hex SHA-256 of those
   exact bytes. Hash the stored bytes, not a decoded and reserialized object. This is a versioned encoding, not a
   claim of cross-runtime protobuf canonicalization. Check the protected origin independently of the embedded source
   labels and digest. Keep synthetic and live publications separate.
3. Publish one immutable object per exercise under protected controller state outside project trees. Check ownership,
   permissions and containment; use safe single-component IDs, no symlinks, atomic no-clobber publication and durable
   completion before atomically advancing the protected latest reference. Earlier IDs remain readable. A complete
   publication can contain an incomplete or contradictory exercise. Never fall back to an older passing receipt.
4. `Reader.Latest` resolves one consistent reference. `ByID` never follows latest. Return `ErrAbsent` only for genuine
   absence; a broken pointer, unsafe or malformed object, wrong identity, access error, digest mismatch or concurrent
   inconsistency is an error. `GetFleetReceipt` authorizes each call by ID and bounds every page server-side. Offsets
   and limits are in bytes. Start at zero; continue at `next_offset_bytes` until absent. Check the same reference and
   total length, contiguous advancing offsets and the digest of the concatenated pages. No caller supplies a path.

Configure `ReceiptWriter` with an existing private controller state directory (absolute, owner-only 0700, outside
checkouts) and a stable private 32-byte alias key. Keep the key on the writer; use its `RedactTuple` to project
installation facts for independent comparison. Only the public exercise, scenario and receipt handles (1–96 lowercase
ASCII letters, digits, hyphens or underscores, starting with a letter or digit) may stand for themselves as IDs.
Use fresh opaque handles, never names or credentials. Supply safe reason codes such as `pressure`, `denied` or
`uncertain` rather than prose; unrecognized text becomes an opaque keyed alias.

`ReceiptReader` needs only the state directory. The owner-only `fleet-receipts` directory, its read-only per-ID
seals and publication sequence are the origin boundary, not a self-asserted field or a signature portable outside
that store. An interrupted publication needs inspection, not automatic cleanup or a search for an older receipt.
Configure `ServeConfig.FleetReceipts` with `FleetReceiptService{Reader: reader, Authorize: authorize}` where the
callback checks trusted session context and the requested ID. No callback means denial. Use
[`fleet_receipt_get`](engine-protocol.md#fleet_receipt_get) with `{"receiptId":"sample"}` to compare a capture:
decode each base64 page, append in order and compare the exact byte digest to the reference **and** capture.

## Delivery to vermissian

Ultraviolet owns the database, control socket, stable private alias key and authoritative receipt catalog.
The controller installation selects the existing fixed worker by name in the owner-only JSON string
`fleet-authority/verification-host.json` beside the database. In this deployment its value is `"vermissian"`.
The node on vermissian initiates its ordinary authenticated service connection. Only that connection carries
the controller's outward publication. No new listener, host access or forwarded credential is required.

Under the node's local Orrery state directory, the private `fleet-worker/receipt-view.json` grant names
`Worker` and `Controller` (the existing owner and journal principals), `Project` (exact authorized repository),
`TrustDomain` and `Commands` (arrays of exact argument vectors). Only matching capture work keys receive
the read-only files. Keep both grant directories at 0700 and records at 0600. Recheck the bindings on rotation.
The sandbox sets `XDG_STATE_HOME=/verification` and binds individual validated files under
`/verification/orrery/fleet-proof`. The host CLI resolves the same suffix under its own state home.
Neither view needs database access, another state directory, a socket, the alias key or a remote read.

Before changing deployment, retire the current projection through the controller's `ReceiptWriter.Retire`
and require the receiver's acknowledgement. Stop if invalidation is uncertain. A service disconnect also
withdraws that session's pins. On connection or recovery the controller advances its durable generation,
replays protected `fleet-receipts/ID.pb` and `ID.ref` in sequence and reopens independent deployment facts.
Only after exact prefix checks and durable `latest` publication does the receiver commit
`deployed-SCENARIO.pb` and the `verification-view` record binding generation and digests. Directories are
0700 and published files are 0400. The local CLI compares the current projection with the exercised tuple.

If delivery stops, compare the controller ID and full SHA-256 via authorized `fleet_receipt_get` pages.
Restore the existing service connection for a fresh transfer. A matching immutable prefix is reusable.
For a torn object, damaged reference, unsafe mode or conflicting prefix, stop verification and preserve
the damaged store for inspection. Reconcile against the protected controller catalog before restoring the
mirror in sequence. Never move `latest` backwards, substitute an older pass or repeat an exercise to repair delivery.
A missing projection with an existing receipt is a failure even with `--allow-absent`.

## Verdicts

After validating receipt integrity and live provenance, obtain `Deployment.Current` independently for the scenario.
Compare the entire exercised and current tuple, not just a release count. Run common whole-trace checks and then the
required project checks on the **same** `Trace`. A contribution selector cannot bypass common checks; the full result
needs both contributions. `Verifier` reads only the supplied trace. It does not choose a placement, retry, estimate
or deadline. A reason explains a ruling; it cannot prove that work ran, made progress or left a machine idle.

Read the report from the receipt ID and exact digest. Compare the exercised and deployed fingerprints, then follow
these joins in the journal and observation timelines:

* Find all four projects on a shared board, including the unrelated command with one declaration. Follow the grant,
  holder, attempt and machine incarnation to the destination. For CPU packing compare execution intervals, not just
  leases. For exclusive work follow the hold through its next look and wake to service without overlapping grants.
* Follow the same advancing process through pressure, handoff and relief. A separate disposable stall needs unchanged
  progress over time and a permitted dump. Compare each final reading with destination measurements, including failed
  and interrupted work. Follow feedback from the earlier result and readings to the later estimate. Unknown is not zero.
* Check both ends of each transfer against journal hashes, then the exit status, accepted effect and cleanup. A late
  result from the lost attempt must be rejected. A refusal must show no fallback or escape.
* A launch occupies the spot slot. Neither a stop receipt, link failure nor a failed or uncertain list frees it.
  Look for confirmed absence before replacement and observed zero after idle retirement. Compare budget authority
  and billing per instance. Billable time with an unknown rate is evidence of usage, not a zero charge.

Missing facts leave the result `Incomplete`. Conflicting facts are `Contradictory` even when other facts are missing.
Neither passes. Use each finding's code and identifiers to locate the evidence in an authorized read, not raw journal
prose or private paths. Only positive evidence for all applicable checks yields `Proven`. A synthetic `Proven` tests
these comparisons only; it never satisfies the live obligation.

## Contribution evidence

Use `fleetproof.Contributions{Checks: checks}` with the whole-trace verifier. `Contribution` runs `Compare` and
`Common` for every selector. Empty and `R12` require both projects. These are receipt predicates, not routes or
project settings. The following workload IDs are roles in the protected scenario. The current installation, not a
requester, binds each role to a private slot, project alias, released pins and exact invocation digest.

* `R10`: `oracle` and a separate `oracle-check` source check.
* `R11`: `strict` game-free source tests, `strict-suite` for the full normal suite, and `relocation` for a synthetic
  site-bound gate request. Each companion uses the same slot, project, code and declaration as its primary gate.

For each executed gate, join the journal gate key and pins to one certain, non-late origin acceptance. Destination and
report observations name that result and its request, attempt, lease, grant, holder and machine incarnation. Match the
base, worktree, inputs, lock, invocation, process interval and actual readings. The test report's artifact ID, digest
and positive size must appear on that result. Require matching platform and tool list, observed game-free execution,
positive passes, zero failures and skips, and successful exit throughout. `strict` additionally requires observed
strict mode; a successful normal suite cannot substitute for it.

For `oracle`, the destination device observation names the attempt during execution. `amd` and `vulkan` are the
family and ICD aliases; the installed fork digest identifies the required RADV build. Require authorization and fork
verification, the same device ID in tests, actual readings, exclusive resources and lease, and no overlapping device
or host conflict. Expiry alone does not resolve a hold. Match an isolated, unshared cache ID and declared scope.
Record heap ID, shared or dedicated kind, usable bytes meeting the declared minimum, and transient free bytes
separately. Free bytes need not meet the minimum and there is no additional dedicated-memory floor.

For `relocation`, bind the policy observation to the decline ruling, with `relocation_id` equal to the request ID and
`policy_sha256` equal to the pinned policy. Require observed site binding, synthetic input, relocation requested and
denied, and explicit false for fallback, transfer, local output escape and dump escape. A grant, execution, linked
fallback or contradictory transfer defeats the refusal. Never send real content to probe a denial.

This proves consistency of the supplied observations, not their independent collection. The installed scenario must
identify the complete suites and fork; the predicate cannot infer them from counts or inspect raw commands, binaries
or private data. Origin protection, live applicability, full queue and transfer coverage, cost and cleanup remain
whole-exercise obligations. The invented contribution tests supply a separate common verdict, not a live receipt.

## Local verification and combined acceptance

Run these reads on vermissian with the local verification user's state home (`$XDG_STATE_HOME/orrery/fleet-proof`,
otherwise `$HOME/.local/state/orrery/fleet-proof`). They do not open the database or socket, consult credentials,
write state, submit work or contact a launcher. In particular do not run the exercise from a capture.

```sh
orrery fleet verify --latest-receipt --allow-absent
orrery fleet verify --latest-receipt --allow-absent --requirement R10
orrery fleet verify --latest-receipt --allow-absent --requirement R11
```

The first checks R12 including both contributions; each other read checks the common timeline and its named
contribution. Only genuine absence prints `no receipt` with success, a build observation **never** live proof.
Present but inaccessible, stale, synthetic, incomplete or inconsistent evidence fails. Inspect findings by ID.
Do not delete evidence or select an older success. Compare the publication ID and SHA-256 with every capture and
with the complete `fleet_receipt_get` pages as described above. Base64-decode `sealed_base64` and compare the
exact bytes; confirm the exercised and deployed release tuple, measurements, effects, billing and cleanup.

After the releases and the single real mixed exercise, the Director obtains **three separate fresh applicable
green evidence runs** on the proof Change at its recorded delivered revision: R12, R10 and R11, each with its own
brief. Require the **same live receipt, digest and release tuple** throughout. Pair each contribution with the
applicable run from its owning declaration Change; retain both declaration runs. Refresh the Plan snapshot and
read exact claims, targets, owners, contributors, versions and applicability with `plan_get` before judging the
combination on that one snapshot. R1–R9 retain their own proofs. A changed combination requires a new exercise
and fresh evidence. Fixtures, absence, release counts and publication alone never fulfill the live obligation.

### Controller authority inputs

The production exercise composition uses `ProductionConnections.Authority` alongside the
collection, intervention and delivery services. These reads belong to the controller on
vermissian. They have no remote endpoint or project configuration. An installation must
supply the following independent inputs before an exercise can run.

* The local session service must attest a live operator login for the exact kernel peer
  on `sessions.sock`. Its authenticated snapshot names the controller, login, PID and
  start ticks, complete ancestry and current local work scopes, including detached
  descendants. It must cover every open local step, even during adoption. The daemon
  compares snapshots around its database and holder reads. It checks live grants,
  open steps and the holder and child records in the controller's `holders` directory.
  Missing records, uncertain placement, changed ancestry, a reused work PID or
  incomplete ownership accounting prevent clearance. A UID or HTTP header grants nothing.
* Installation custody supplies the current authenticated `ProofGeneration`, including
  the running commit and descriptor digest, ordered delivery journal pins, immutable
  program and key digests, and measured occurrences. Each measurement names the scenario,
  exercise, workload, slot, project, ordinary request, checkout and input fingerprints,
  disposable status and SHA-256 of the ordinary `fleetinstall.Occurrence` JSON encoding.
  The installation service must advance the generation when any of these inputs changes.
  Keep the alias key stable across restarts. Never send its bytes to a verifier.
* Under the controller state directory, `fleet-authority` must be owner-only (0700).
  Install `proof-alias.key` as 32 private random bytes and `proof-plans.json` as a
  canonical Go JSON array of `privateProgram` records, both regular single-link
  files owned by the daemon user with mode 0400. Each record contains `scenarioId`,
  `exerciseId`, the camel-case workload choices in `program` and a `requests` map from workload
  to distinct ordinary request ID. Repeated scenario handles must resolve to the same
  deployment tuple. Prepare and replace files atomically under installation custody.
  The independently pinned digests cover exact bytes, including whitespace.
* The ordinary protected release, runtime measurement, policy, authenticated origin,
  Git checkout, shipment evidence and approved work record must all be readable.
  The controller reconstructs each binding from that record before intake. It resolves
  the declaration and invocation again, allowing only the driver's arrival stamp to
  change. The live safety service must independently confirm game-free inputs, loss
  permission and a positive current hourly price for that exact stamped request digest,
  occurrence and generation. The existing guarded provider still checks occupancy and budget.

A changed generation or substituted file makes the existing binding unavailable. Reopen
the installation against a fresh generation. On recovery the controller rechecks current
pins and ordinary approvals, retaining the journaled arrival for reoffers. Receipt data
cannot establish deployment. Missing or expired authority denies proof access without
disabling ordinary commands. This code provisions no login, safety service, installation
record, price feed or credential and performs no exercise during setup.

## Work observations and recovery

The daemon calls `BindProofCollection` with the controller state, stable alias key, approved occurrence IDs,
installation validity reader and independent provider and billing prefix. The private operation store subscribes
through `Subscribe`. Send its committed cut to the notification callback whenever the prefix advances. Open the
exercise before enqueue. The adapter checks source, occurrence and cut and freezes the returned bytes in the
controller log. Call the end callback after the last source notification, including any unresolved gaps.
Cancellation alone leaves collection open.

For passive inspection prepare the private work approval and independently protected build receipt against the
complete original binding, including its arrival time. The controller checks the stamped occurrence against the
current safety authority and uses the template only for passive inventory. Execution and readoption still need
ordinary durable intake, approval and exact grant ownership. Keep the session socket private. Configure
`fleet-authority/verification-host.json` with the existing fixed peer's name as a JSON string. Compare the protected
verifier's receipt by ID with the digest of all receipt pages from the session service. Only the redacted projection
and sealed publication travel to that peer.

The restricted owner read checks the deployed endpoint and the existing fixed or agentless custody binding. The
supervisor measures a process scope identified by a digest of its ID and incarnation. Pulses and the final fenced
receipt carry this identity. Missing counters stay absent. The controller observes upload completion, destination
receipts, independently sealed downloads, publication readback, displaced returns and acknowledged removal.
The report reader checks the exact length and digest before counting test outcomes. Only references and counts enter
the log. The policy stream can only request a synthetic site-bound relocation. Its refusal joins the committed decline
without inventing a worker or attempt.

Generation one is empty. Each notification commits a new prefix under the controller's private state directory before
waking readers. Source reads never consume a prefix. Asking for the next cut acknowledges the current cut. Reopening
returns the last acknowledged prefix so an interrupted read can repeat safely. Identical observations preserve their
first IDs and times. Changed facts, failures and pending collection remain visible. A source gap returns the retained
facts with an incomplete read. An invalid authenticator or a damaged image fails closed. Restore the protected state
and original key before resuming. Recovery does not resubmit work, launch capacity or repeat an intervention.

## Private exercise inputs

The controller keeps the exercise installation inputs private to `cmd/orreryd`. They never enter request headers, the
publication directory, `proof-plans.json`, fleet settings or the public wire. The inputs come from three sources, and
three checks consume them independently. Any missing source, stale fact or mismatch refuses before an effect.

- `ExerciseSelection` is the independently approved selection. It holds the program and alias-key digests, ordered
  release selections, exact workloads with their producers, explicit exercise scope, disposable limits, the typed
  launcher class, permitted instance types and regions or zones, and deployment provenance. Approval seals it. Any later
  change, or a selection never approved, is refused.
- `ExerciseQuote` is a measured passive quote or preparation, and `Reopened` marks a passive reopening. It carries
  freshness, the exact occurrence, the original binding and request, the approved occurrence, worktree and input digests,
  disclosure and build provenance. The driver's scenario choice may only name a workload already in the selection.
- `ArrivalHandoff` is the narrow authenticated handoff of a driver-authorized stamped request. It carries the original
  and stamped request identities and the occurrence. It must name the exact original ordinary producer and the approved
  deployment. It has no timestamp override.

`performExercise` runs the selection, quote and arrival checks in that order, then one effect. The ordinary producer and
broker interfaces are unchanged. Without exercise support, `ProofInstallation` construction and ordinary scheduling are
unchanged.

## Spot offering quote before launch

`spotAuthority.Quote` reads the price of one exact offering before an instance exists. It is read-only: its launcher
calls are the occupancy read and one offering read, and it never launches, retires or buys.

- **Selection provenance.** The caller names one offering: instance type, region and zone. The approved
  `ExerciseSelection` must be sealed and must list that instance type and its region and zone, or refuse. The quote
  carries the selection's deployment provenance and seal so the later occurrence and generation binding can check them.
  The planner chooses the offering; a fallback type is accepted when the approved selection lists it.
- **Authorized launcher class.** The class must be the operation launcher named by the private installation. The
  reply must name that class, the requested region and zone, and the requested instance type.
- **Vacancy and budget.** The quote is taken only while the class has no unterminated instance, and the monthly
  `ec2-fleet` budget must match the configured budget and have a positive remaining balance. Both come from the same
  authenticated occupancy read as the rest of the spot authority.
- **Freshness.** Both reads share one window of `MaxAge` from the occupancy read's start. A reply after the window's
  `ValidUntil`, or a failed or canceled read, refuses. The price's market timestamp is recorded as `PriceAt` for
  evidence, not as a freshness bound, because the price history only emits rows when the price changes.
- **Price.** The quote is the Linux/UNIX spot market rate, `HourlyUSD`. It is not billing. A launch that wants actual
  cost reads the billing observation, which stays separate. The price must be exactly one value at the latest market
  timestamp for the zone, positive and finite, and not above the approved hourly limit.
- **Missing and ambiguous evidence.** Refused, each with its reason: no offering in the zone, more than one offering, no
  price, more than one price at the latest timestamp, a price that is not a positive finite number, a missing or invalid
  timestamp, and an occupied class.
- **Restricted output.** The launcher script reduces the AWS replies to the class, requested offering, offering count,
  price timestamp and distinct prices at the latest timestamp. No credentials, command diagnostics or other tags leave
  the launcher.
- **Permissions.** The script calls `ec2:DescribeInstanceTypeOfferings` and `ec2:DescribeSpotPriceHistory` through the
  launcher's existing read credentials. The launcher's IAM must allow `ec2:DescribeInstanceTypeOfferings` for the
  offering check. This quote does not widen authority; if that permission is absent the offering read fails and the
  quote refuses.
