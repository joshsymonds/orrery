# Private fleet proof, version 1

An exercise joins ordinary [fleet work](fleet.md) and independently observed facts. It is not a new kind of grant.
Both RPCs default to `Unavailable`. The driver does not activate execution, install new authority or start a provider.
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

On vermissian, **outside a work grant**, use the existing authenticated operator session to invoke
`FleetProofControl.ExerciseFleet` with `{scenario: {version: 1, scenarioId: "quartet"}, exerciseId: "run-amber"}`
(invented IDs). Use a fresh key only for a genuinely new exercise. This is a controller operation, not
`orrery command run`, an evidence capture, a step tool or an instruction to launch a box. A receipt means
**published**, not proven. Verify it separately.

Before enabling `enginehost.ProofControl`, supply `ProofController` with the session and current grant lookup,
private installed references, ordinary nonblocking Warden queue, journal, active negotiation and current guard,
probe and observation readers. Use `fleet.LocalBinder` and independent `Deployment.Current` with `fleetproof.Runner`.
Provide its private owner-only state directory outside repositories, injected clock, redaction projector and sealer.
The dormant reader cannot authorize execution. If any capability is missing or stale, correct the installation;
there is no command-run fallback. Queue inspection must read the pinned profile and current private policy for each
occurrence, including hard limits, game-free inputs, output and dump restrictions. Do not substitute predicted
placement, cached availability or a quote for spending authority. The existing guard must still enforce one spot
instance, current budget and SSH reach at use. No controller worker, credential transfer, remote game input,
on-demand capacity, second box or new launcher is permitted.

The installed `Program` names workload IDs, not commands. Map the game-free device oracle and source gate to one
slot, strict game-free source and full suite plus synthetic site-bound denial probe to another, both Orrery checks
to a third, and a previously unrelated existing command with one fleet declaration to the fourth. Supply distinct
occurrences for compatible load, competing exclusivity, progress under handoff, disposable stall with permitted
dump, separate disposable loss and the measured repeat of the compatible invocation. The controller must resolve
the same occurrence IDs, keys and original bindings on recovery. `InvocationDigest` hashes deterministic v1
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

## Verdicts

After validating receipt integrity and live provenance, obtain `Deployment.Current` independently for the scenario.
Compare the entire exercised and current tuple, not just a release count. Run common whole-trace checks and then the
required project checks on the **same** `Trace`. A contribution selector cannot bypass common checks; the full result
needs both contributions. Missing facts leave the result `Incomplete`. Conflicting facts are `Contradictory` even when
other facts are missing. Only positive evidence for all applicable checks yields `Proven`. Synthetic checks exercise
the verifier, never satisfy the live obligation. `Reporter` shows only safe identities, fingerprints, timeline, measured
results, cost, cleanup and findings, including the receipt ID and exact digest for comparison with authorized reads.
