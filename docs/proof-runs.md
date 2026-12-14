# Proof runs

The store implements durable ownership behind the internal Go contracts.
The adapter starts no workers and grants no credit by itself. The v1 proof ledger remains the record of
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

### Store boundaries

ProofRunStore uses the same immediate SQLite transaction as AppendProofs.
The host supplies the actor's Access, isolation domain, independent-execution
flag and verified resolver output. The adapter rechecks the source and attached
scopes, including the actor, agreement, pin and task slots. It does not inspect
a checkout or infer isolation from a Change name. The reservation compares
deterministic manifest bytes, sorted members, trust policy, agreement, host and
fresh invocation. Incomplete coverage, unresolved inputs and Independent work
get a request-specific key. The execution request in the reservation append
references the actual manifest, or the requested one if actual is absent.

A replay returns current work with Created false. The first reservation
allocates WardenRequest before dispatch. Use that ID for a new evidence run
before Start so legacy restart and judge adoption can exclude it even before
the attempt is bound. Submission, grants, attempts and physical results live in
the fleet ledger. Recoverable reads that history by request ID in its snapshot.
Fleet dispatch and proof filing are separate commits. Reconcile a submitted
request with Warden before launching anything. Start validates the physical
attempt and binds its run. A local non-Warden attempt still requires the
existing graph's physical ownership checks.

RunWork.State distinguishes reserved, submitted, running, lost and completed
work. Remaining includes absent members and explicit gaps in reports. Retain accepts disjoint
reports for an attempt and at most one cost. Recover takes a filed recovery
decision with action lost, resume, cancel or replace. For replace, include a
next-generation execution request for the remaining members in the same
append. The previous generation retires before insertion. Prior observations
stay in the work history and existing verdict records are unchanged.

Complete includes the matching execution result in its append. Completed work
with attached owners stays discoverable after reopen, including the interval
before any receiver writes its own applicability result and explicit link.
Delivery must use stable receiving write IDs. Recovery can return already
delivered work and callers must check the receiving ledger. Detach remains
possible during that interval. Cancellation blocks further citations by that
consumer. It does not erase historical decisions or stop a process outside
SQLite. The coordinator reconciles the last owner's cancellation with Warden.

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
transaction adapter. Legacy adoption excludes proof-owned runs, including retired attempts.
