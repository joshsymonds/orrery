# Proof runs

This stage defines internal Go contracts only. Nothing calls them from Serve, starts
a worker, changes a gate or grants credit. The v1 proof ledger remains the record of
evidence and decisions. Migration 247 starts with empty ownership tables, even when
tasks, runs and proofs already exist.

## Offering independent work

The host supplies RunAuthority from the authenticated Access and current agreement.
Check the principal against each source and receiver scope and each output before
reading or sharing. Recheck at application, including the Change sequence, delivery
snapshot, effective agreement, task version, try, phase and candidate. A Change name,
digest, model answer or earlier read alone cannot confer access.

RunConsumerKey requires repository, Change and a present slot (zero is primary).
It includes the entire v1 Consumer. Persist the authorized request record for
reconstruction. Treat the binary key as a local index, never a portable identity.

InputResolver.Resolve keeps the requested manifest separate from verified actual
argv, directory, tree, overlays, selection bases, sources, dependencies, toolchain,
configuration, environment, external identities and coverage. Carry unresolved
facts with provenance in the manifest and list every unknown in Unknowns.
Only the resolver supplies the actual digest. Key groups candidates by trusted
isolation domain, verified digest and any required fresh invocation. Compare the
full inputs and member coverage before joining. Unknowns prevent an equivalence
claim and remain visible to judgment. Use a distinct reservation for unresolved
work. Fresh work requires a host-issued invocation ID and cannot receive credit
from a prior invocation.

Coordinator.Offer takes independently schedulable MemberSets. Each names an
immutable execution request. Schedule ready sets independently and preserve
partial observations if another set fails. Execution identifies the original
batch. RunWork.Source stays fixed as Owners join or detach.

## Transactions and recovery

- ReserveOrJoin atomically creates a reservation or attaches authorized consumers
  to covered members of its live generation. Derive reservation from the verified
  key and physical work including member selection, independent of owner order.
  Only the creator launches. Persist a stable Warden request before dispatch so
  a restart can reconcile an uncertain launch.
- For each mutation compare work ID and generation inside the same transaction
  as the trusted Append. Use the Change and WriteID together as the globally
  unique event ID. Replay an identical event from its committed write and reject
  conflicting reuse. A stale generation cannot commit. The ledger write and
  ownership rows roll back together.
- Launch returns the physical Attempt. Start binds its immutable record and
  Warden and run identities. Observe streams observation records. Retain takes
  the observation record ID and payload in the append and indexes each member
  independently. Complete records Executed and retires the reservation. Count
  physical cost once on the source observation, even for many receivers.
- DetachConsumer removes only that consumer's active membership. Resume lists
  Recoverable work by isolation, rechecks authority and reconciles Warden identity
  before reattaching Observe. Present interruptions, remaining owners and retained
  observations to recovery judgment. Recover applies the chosen action against
  the expected generation. Replacement retires the old row and inserts its next
  generation atomically. Earlier observations remain addressable.

## Judgment and test seams

Responder.Decide receives an R1 request record and exact authorized citations.
Use Execution, Recovery, Applicability or Review and the matching decision and
result variants. Preserve request_id, request_record_id and decision_id across
the chain, with actor, reasons, uncertainties and exact manifest, observation,
member and expectation references. An applicability request names both manifests,
source consumer, receiver and required coverage. Review keeps execution and
assertion verdicts separate. ApplicationService.Apply verifies the cited chain
and current receiver authority before committing the receiving result and links
through the trusted append boundary. Return the result record and receipt.
Source success or membership alone never resolves a receiving obligation.

The owner's 2026-12-11 priority is “Intelligence over deterministic decision
making, with my priorities explicitly provided.” Give the responder the agreed
obligation, priorities, gaps and available actions. Leave reuse, recovery and
review judgments to it.

Start tests with enginehost.StagedProofRuns or proof.UnavailableRuns. Replace
individual interfaces with a controlled executor, resolver, ownership store or
RespondFunc. Use explicit callbacks and generations to order events. Every
uninstalled service returns ErrUnavailable. store.ProofRunStore is the staged
transaction adapter. It installs no behavior on the existing Store.

## Receiving an observation

`enginehost.ProofApplicability` can run independently of activation. Install
a Store, a trusted `proof.InspectInputs` callback and a Responder. Keep the
authenticated Access, isolation domain and freshness requirement in host
control. Hold the checkout and discovered inputs stable through the operation.
The inspector reads the specified candidate, verifies content and discovers
the transitive closure. Copying a requested digest is insufficient.

1. Resolve and append both inventories in their respective scopes. Include
   content identities for source and test files, generated sources, selection
   bases, dependencies, tools, configuration, environment and external data
   including runtime services. Use measured inventories for empty sets.
   Report incomplete discovery explicitly in coverage gaps. Each input
   carries its name, identity, SHA-256, outcome and provenance. The resolver
   retains both requested and actual overlays, checks the invocation and
   hashes deterministic protobuf bytes with the digest field cleared.
2. Supply Apply with a new R1 request and the receiving Change write fence.
   Name the exact source consumer, observation and manifest, the receiving
   consumer and manifest, and required coverage for one member with its
   assertion as basis. Each side needs an unambiguous active obligation,
   expectation and pinned declaration. The source may be historical within
   the same repository, Design and Contract. Its original plan, run ownership,
   physical measurement and authorized output bytes are checked again.
   Only this lookup can use the original run after its slot has moved.
3. The model sees both claims, policies, assertions and manifests alongside
   the attempt, observation and known gaps. A positive answer needs an
   explanation and demonstrated equivalence in the coverage basis. Differences
   identify the protobuf field and both immutable records. An uncertain or
   negative result retains the receiving obligation. A missing or ambiguous
   witness, unresolved inputs, incomplete coverage or required fresh work
   precludes positive application. A contradictory positive answer fails
   closed. The host appends the request, decision and result atomically and
   links a successful result to the original observation. Cost stays there.
4. Call Check before consumption, including after restart. It re-resolves
   live receiving inputs between store checks. Use AppendAuthorizedProofs
   for a review citing this result. Store checks cover the actor, scope and
   output permissions, current delivery, candidate, task version, try, slot,
   phase, active records and their provenance. Changes to any fence require
   reassessment. Release composition has its own receiver. Execution and
   assertion review remain separate. Legacy requests without required
   coverage retain their current-observation citation semantics and cannot
   supply historical credit through Check.

The host owns the correctness of discovery, the association of reported
members with captured artifacts and the stability of external inputs.
SQLite cannot freeze an external service. Mark such inputs unknown when
they cannot be pinned. A digest verifies the recorded inventory and cannot
establish that discovery found every dependency. This service installs no
worker, scheduler, release check or public write route.

## Replay evidence

The proofreplay-only TestProofReuse reads a sanitized Git inventory from
`internal/integration/testdata/proof-reuse/android.json`. The base and three
children shared tree `ba039e370428315d61a9940c21c56879b46d0f92` and lacked
UsageAccountsTest.kt. The later blob and six test names are historical facts.
Replay needs no historical Git objects.

Measured starts come from a separate temporary Git repository. The reduced
recipe compiles C, runs compiler lint and executes a smoke test. The later
fixture adds the named witness and checks the quota result. These counts
describe the reduced processes only. No Android or Gradle run is inferred.
The replay uses controlled discovery changes and structured model answers,
reads persisted protobuf records independently and reopens the store to
challenge stale and foreign credit. TestProofApplicability covers the
transaction and artifact checks under the race detector.
