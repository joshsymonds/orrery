# Proof runs

See the [proposed verification and scheduling design](plans/verification-work.md) for future work.

The store implements durable ownership behind the internal Go contracts.
The adapter starts no workers and grants no credit by itself. The v1 proof ledger remains the record of
evidence and decisions. Migration 247 starts with empty ownership tables, even when
tasks, runs and proofs already exist.

## Sharing reviewed checks

The daemon builds the inventory in ProofStageDriver.RunBinding. When a row has a
selection decision, the verifier can request a separate sample and explain why. A cost caveat alone need
not split a compatible run. Old decisions with unscoped doubts remain separate.
Freshness, coverage gaps, unknown inputs and independent measurements still
prevent grouping. A run waits only for compatible rows already in the inventory.
The startup sweep skips paused Changes and keeps their reservations attached.
For active Changes the daemon resumes reservations first. Unattached saved decisions
can join compatible siblings before admission.

A required, fully measured row with only one possible action is filed
immediately. Compatible rows that still have a choice can hold their own
group. Unrelated groups proceed to admission while the verifier considers
exclusions, prior observations or a live producer. For an immediate reservation
the resolver can use the inventory just measured, including for task gates and
baselines. A restored selection, a wait for judgment or a fresh measurement
requires a new resolution. Launch still checks current inputs and authority.

The verifier can name additional indexes in `also` for an identical selection
and explanation. Each index binds to its own request. Duplicate or missing
answers cannot grant credit. Reassess disputed exclusions together with the
original reasons and doubts for each reader. An unresolved exclusion remains
outstanding.

For ordinary checks in the same active invocation, the verifier can cite a
settled sibling's observation. Lookup requires a completed, retired run in the same
isolation with identical requested and measured manifests. Both stages must
still be authorized. Each receiver gets a new applicability decision and review
for its exact witness. A miss leaves the check due. Claims, independent or
fresh samples, always-run obligations and post-release evidence stay outside
this lookup. A live reservation remains scoped to its stage.

On an ordinary bound stage, when the same verifier owns both judgments, it
[reads the observation once](../internal/enginehost/proofmodel.go) to judge
applicability, execution and the receiving assertion. The host supplies the
exact expectation and citations. A coverage gap leaves work outstanding.
An applicable observation can still show a failure or contradiction.
Unresolved verdicts block credit even when the measurement applies.

For a joint assessment the [coordinator](../internal/enginehost/proofrun_recovery.go)
checks the inputs before and after the model answers, refreshes ownership
and files the application and verdicts in one authorized ledger write.
Each request still has its own result. A restart before commit repeats the
judgment over the retained observation. After commit the coordinator can
recover both results even if the acknowledgment or progress update was lost.
A refusal to apply the observation grants no verdict.

When one observation covers several compatible receivers in the same stage,
the verifier can assess them in one call. This includes proposed reuse of a
single retained observation. Each row needs its own answer, uncertainties
and citations. A batch with missing, repeated or unknown indexes grants no credit. An
invalid answer for one identified row leaves valid siblings intact. Each receiver commits
independently after rechecking authority. Release review, independent
samples, specialized judgments and Director fulfillment retain their own
boundaries.

Task witness and candidate reviews keep their specialized reviewers. These
and earlier deliveries with a saved application can resume with just the
missing review. The coordinator rechecks the application after that review.

Recovery shows the observed exit code, timeout and truncation. Older observations
without exit or timeout measurements display those fields as unreported.

## Source proof during publication

Each publication step has a live authorization tied to the complete release history.
A successful step that leaves the head unchanged can carry forward a verdict for
the same gate and obligation. The [store](../internal/store/proof_release_source.go)
keeps the original receiver and checks the latest progress, the proof records
and the completed reservation. A later failure, unfinished attempt or withdrawal
blocks fallback to an older success. Older registrations without a source digest
remain valid only at their original position.

The [daemon](../cmd/orreryd/release_evidence.go) checks the measured manifest
again when deciding what to run and at queued launch. A changed external input
reopens the affected obligation. Independent samples, fresh and always-run work
and checks of the published result still follow their own requirements. Advancing
the cursor never gives the earlier receiver authority over a later action.

## Fulfillment discovery and recovery

The [collector](../cmd/orreryd/prooffulfillment.go) checks all pending deliveries on
startup. A Change wake selects the affected Contracts, including those where
the Change contributes to another member’s Requirement. Registration uses one
delivery record and one released input vector per Contract. Each receiver retains
its own evidence snapshot, obligation, decision and verdict. The store checks
live authority again at registration and at proof writes.

A pending review resumes from the recorded attempt. A settled receiver still
has its inputs checked. A changed measurement retires that receiver and queues
fresh work. Rechecking and new collection use separate discovery passes so
work that waits on recovery cannot inherit an old probe. During each pass,
identical requests within the same Change, gate and snapshot share one
[recipe measurement](../internal/enginehost/proofrecipe.go). The measurement
includes the request’s claims and released sources.

At selection the collector supplies [settled observations](../internal/store/proofprior.go)
from earlier receivers of that Change. An ordinary `check` or `check-changed`
can use the same physical run for another Requirement when only the claim
differs. The store checks the original producer, gate, activation, requested and
actual manifests, isolation and live ownership. Fresh, independent and private
runs stay separate. The verifier chooses whether to reuse a matching observation.

Each receiving Requirement still needs its own applicability decision and
execution and assertion verdicts. The [delivery view](../internal/store/proofdelivery_shared.go)
can show opposite verdicts beside the same run ID. A definite failed assertion
remains a failure. An interrupted review resumes from the selection. If its
source disappears, the verifier chooses again from current evidence. Retiring
a producer also withdraws credit from its dependent reviews.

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

ProofRunStore and AppendProofs use the controller’s PostgreSQL store.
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
the database. The coordinator reconciles the last owner's cancellation with Warden.
If a receiver withdraws during review, its application can become invalid.
Before filing, recheck membership under the Change lock. Discard the reply
for a withdrawn membership. A still-attached receiver must pass the application
check. A failed ownership refresh also blocks filing.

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

Start tests with proof.UnavailableRuns. Replace individual interfaces with a controlled executor, resolver, ownership store or
RespondFunc. Use explicit callbacks and generations to order events. Every
uninstalled service returns ErrUnavailable. store.ProofRunStore is the staged
transaction adapter. Legacy adoption excludes proof-owned runs, including retired attempts.

## Physical checks

Install enginehost.ProofPhysical in the Executor slot with the existing Captures
host and a trusted ProofCheckStore. The adapter extends OwnershipStore with
the approved invocation, placement checkpoint and capture write. Recoverable
must expose the reserved source before Launch. The executor compares the
generation and source again before retention. The coordinator starts
each independent Launch with a context that lives through Observe. The host
supplies the authorized recipe for the selected Execution.members, including
the resolved argv for that selection, runner, reporter prefix, environment,
limit, after-release flag and report declaration. A subsequent subset needs
its own resolved invocation. The executor never constructs shell filters from
member names.

Each reservation and generation has a distinct capture ID, holder and detached
checkout. The only shared worktree lock covers Git registration. Ordinary
gatherer captures continue taking turns by commit. Paths for outputs and
ORRERY_GATE_REPORT are relative to the actual working directory. The executor
requires empty output paths before dispatch and compares the overlay provider's
materialized identities with the resolved actual overlays. Requested and actual
manifests remain separate in the private checkpoint.

The capture host resolves the project runner at the Change base and selects
the controller for after-release work. Ordinary admission uses the daemon’s
grants broker and existing Wardens. The checkpoint records the held grant,
pool members, placement and holder. The capture ID identifies the physical
attempt in coverage. A host-local dispatcher refuses a forwarded placement
without the reviewed reporter there. Recovery compares the checkpoint with
the capture, run and holder before reattachment. A grant ID alone cannot
authorize a launch.

Physical checks omit the controller's inherited systemd process metadata
(`INVOCATION_ID`, `SYSTEMD_EXEC_PID` and `JOURNAL_STREAM`) before applying the
check's explicit environment. A restart can then recover the original holder
even when systemd assigned new identifiers. The broker still compares the
entire resulting launch environment, including explicit values for those names.

When ruled admission is selected, FleetIngress binds the project argv
and files. The ruled Warden admits, places, holds, stops and authorizes
reoffers. An unavailable ruled service leaves the proof unresolved.
Before the holder starts, BindProofCheck must atomically compare the live
generation and preceding placement and save the grant, holder, full Warden
fence, origin, destination, runner and private launch and environment digests.
A reoffer preserves the first attempt reference and records the replacement
fence. Executed keeps the immutable attempt that Launch returned. The
observation coverage basis names the Warden attempt that supplied the bytes.
Observe of an attempt launched by the same executor waits on that launch and
resolves no recipe. It first rechecks authorization, live ownership and source,
the exact attempt Launch returned, the saved checkpoint and the Change's current
host. The project reporter rechecks host-measured inputs in the execution
environment. A mismatch there can surface as failed evidence with missing
members. The reporter receives the claims fixed at launch. Before granting
credit, the applicability service resolves the receiver's current inputs
again, including the relevant claims.
Resume loads that checkpoint before any reset. Observe reclaims the
same grant and holder. A lost holder returns an interruption for recovery
judgment, without an executor retry.

Read regular files through the capture host's rooted reader under the existing
10 MiB cap. Parse the retained, hash-checked report as Go test JSON or JUnit.
Match terminal entries by package/name (name alone without a package) against
the declared member selector. Only the host's agreed witness mapping can
supply a witness ID. Keep reported outcomes, unexpected tests,
duplicates, skips, missing members, malformed data and truncated tails visible.
KeepProofCapture must idempotently associate the retained logs and artifacts
with the reserved evidence run and capture under the current fence before
the observation is emitted. A missing file has a gap and no blob reference.
The observation links outputs to their run and members and records measured
cost once. The process exit describes physical completion. It grants no
assertion verdict or consumer credit. Retain the observation before cleanup.

Cleanup clears the holder, then removes the checkout and exchange. Each step
is idempotent and bounded by a 10 second timeout. `Observe` does not clean.
`Clean` reads the checkpoint under the current fence and resolves the capture
host from it, so it reruns no recipe or discovery after a restart. It never
launches or observes the command, and it refuses an attempt whose launch or
observation is still running. A finished cleanup is recorded in the checkpoint,
and a later `Clean` returns at once.

A run with retained reports runs `Clean`, then delivers the reports, whatever
`Clean` returned. A failed cleanup is returned as an error and never goes to
recovery. The run stays open, so the next resume or restart cleans again and
completes only after that succeeds. Any recovery action other than resume, and
the last receiver's detach, runs `Clean` before committing. A replacement or
retirement therefore cannot leave a checkout that is still present.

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
4. Every ApplicationService must implement Check alongside Apply. Before
   consumption, including after restart, call Check with the consuming actor,
   applied result ID and exact receiving consumer. Only success permits use.
   The staged UnavailableRuns.Check returns ErrUnavailable and grants no credit.
   In production, Check re-resolves live receiving inputs between
   store checks. Use AppendAuthorizedProofs
   for a review citing this result. Store checks cover the actor, scope and
   output permissions, current delivery, candidate, task version, try, slot,
   phase, active records and their provenance. Changes to any fence require
   reassessment. Release composition has its own receiver. Execution and
   assertion review remain separate. Legacy requests without required
   coverage retain their current-observation citation semantics and cannot
   supply historical credit through Check.

The host owns the correctness of discovery, the association of reported
members with captured artifacts and the stability of external inputs.
The database cannot freeze an external service. Mark such inputs unknown when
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

## Daemon coordination and recovery

An authenticated session host can start a ProofCoordinator with a trusted
recipe, resolver, responder and run authority. The host needs a ruled pool.
Ordinary and pinned evidence keep their existing entry points. The coordinator
offers independent selections concurrently and gives each live generation one
driver. Joining adds a receiver to the reservation. Detaching the last receiver
cleans any retained attempt, then retires the reservation and cancels its driver.

Migration 248 adds proof_placements. The first placement commits the capture,
run, brief and private checkpoint together. Later placements compare the
generation and previous checkpoint before updating the grant. A Warden reoffer
preserves the initial proof identity and records the new physical attempt.
Legacy capture resume leaves these rows for the coordinator. Resume reads the
authorized source, live receivers, earlier attempt and retained observations.
A running holder can be reclaimed. An already retained report is cleaned, then
delivered, and a failed cleanup keeps the run open for the next resume. A filed
review completes that receiver's delivery. For a pending
review, the coordinator checks the successful application against live receiving
inputs before judgment and again after judgment, just before filing. A failed
check leaves the application intact and the claim unresolved, reports the error
and lets other receivers finish. It does not trigger another execution.

Each receiver gets its own applicability judgment and separate execution and
assertion verdicts. These cite the original observation, which owns the cost.
Incomplete reports remain available for recovery without granting credit.
The responder sees the retained evidence and remaining members. A replacement
requires an explicit recovery decision and advances the generation with only
the outstanding selection. A stop or a loss notification alone cannot grant
credit or choose a retry.

The replacement keeps only the original consumers responsible for outstanding
members still needed by attached receivers. Cancellation leaves the original
launch intact. The recovery question omits replacement when it cannot run.
A settled sibling retains its cited result in the original stage
when still attached and excluded from the successor. An older unstarted
placement with the superseded consumer list can resume under the same
grant and capture. The controller compares the saved checkpoint before
narrowing it. A mismatch leaves the placement untouched.

Writers run focused tests first and hand the mandatory gate to the controller.
A failed gate can include redacted excerpts from the authorized member's
retained output even when progress is missing. A shared discovery or offer
failure names its affected obligations once. Missing progress still blocks
the gate.

## Execution replay

TestProofExecution builds a separate proofreplay daemon. Its private control
stream supplies fixture decisions, while ordinary TestMain binaries stay
unchanged. The test reads isolated PostgreSQL histories and the reduced commands' start
journal independently. FIFO barriers hold two worktrees at the same revision
open together. The driven clock advances a Warden hold and the test checks
the new admission against the stopped attempt. A missing report entry
exercises selective recovery. SIGKILL boundaries exercise the holder,
observation and receiver delivery paths. TestProofRunRecovery covers the
driver and legacy resume fences under the race detector.

### What a stage judge can inspect

`ProofStagePlan.DriveProofStage` checks the reviewed policy digest and stage
binding against the activation. Preparation supplies the authorized receiver
slots, including controls and captures. Each selection names the due inventory,
the receiving obligation, its measured manifest and discovery gaps. A phase
outside the binding or a check due after release has a separate explained
not-applicable disposition for this invocation. Missing choices and unsupported
skips leave execution due.

`ProofModel` starts a read-only step under the authenticated caller. Use
`proof_get` with the Change and `context=index`. Keep the snapshot and selector
with each continuation. Follow related keys with `recordId` for literal records.
Inspect claims, comparisons against both bases, edits and resolutions, gates,
dependencies, coverage and unique witnesses. History gives prior observations,
failures and measured cost. Count a shared attempt once and leave absent costs
unknown. Inspect applicability and invalidation for input differences,
uncertainty and supersession. Explain the least costly sufficient evidence and
flag risks outside configured checks.

A reuse proposal names one observation and its coverage basis. Each receiver
needs a verified application and its own execution and assertion review.
A stale or disputed result stays visible and fresh work remains due. A selection
or reservation alone gives no credit. Recovery can retain completed members and
replace only outstanding members. For isolated witnesses the collector supplies
the linked report, overlay inventory and authorized basis to
`WitnessRun.ReviewCommand`. Inspect the actual named failure before candidate
success. A preservation control needs independent evidence of the delta.

## Identifying a task witness

The verifier gets the task base and solution revision separately. It identifies
the assertion and exact tests for the contribution in this slot before measuring
the isolated witness. For example, a wire test can specify the provider field
round trip even though a later task still owes a live CLI observation.
Put that distinction in the reason. If the evidence leaves two incompatible
interpretations of the wire assertion, explain the ambiguity in uncertainties.

The verifier starts with the authorized items and solution source. The controller
checks scope permission without loading the observation index for this question.
For sibling items linked to a Requirement, one blind identification returns a row
per item. Missing, repeated or foreign indexes invalidate the answer. A doubt
belongs to its own row. Each item still needs its own overlay, reports and verdicts.

The replay key pins the Director, agreement, Plan, task version, generation,
try, base and solution, verifier, workspace and question. A group also pins the
Requirement and all items in order. Single items and explicit reassessments
retain their slot, overlay and receipt inputs. Repeated wakes observe the same step. A stop
or controller interruption that yielded no answer allows a replacement.
An unresolved answer, failed verifier launch, terminal failure or unusable
stored result parks just this task with its diagnosis. The planner can clarify
the proof or use `retry_task` for a fresh capture and identification.
A completed identification still needs the isolated and candidate judgments.

## Daemon activation and restart

The session host installs the verifier and coordinator after restoring its
configured broker and starting the Warden. Each new execution retains its
reviewed policy. A missing service on a bound stage leaves an outstanding
obligation. Inspect the activation, receiver, generation and placement before
retrying. Keep the original checks for older pins and bootstrap the daemon
with the checks pinned by the execution that builds it.

Startup reads live stage reservations and reauthorizes their original actors
individually. Completed observations retain their physical attempt identity.
A review already filed can restore its progress pointer without another
execution. Task observations are private to the version, try, slot, evidence
item and candidate. Project captures have a separate ledger identity to avoid
creating delivery links through a task's gatherer.

## A writer's next revision

An ordinary task gate may offer a physical observation from an earlier
candidate of the same task. The [store](../internal/store/proof_writer_prior.go)
checks the recorded writer, gate declaration, base, host, agreement, actor and
policy. A writer handoff or a new task version can preserve the measurement.
The original registration remains historical. Only the currently authorized
writer gate may receive credit. A newer failure, an unresolved obligation or
withdrawal interrupts the chain for that check.

[Comparable checks](../internal/proof/writercheck.go) must agree on the
measured selection, coverage, command, configuration, dependencies, toolchain
and environment. The judge still has to compare the source edits and apply the
original observation to this particular candidate. Only observations listed
for that row can be cited. Finding a past success in history is insufficient.
Always-run, independent, fresh and unresolved inputs keep their own work.

## Multiple baselines

On the initial ordinary red pass, including a proposed task version, dispatch
the due commands together. After capture, assess their receipts concurrently.
Recheck the live task and receipts before advancing in proof order. A delayed
sibling cannot overwrite a superseding receipt. The checking version retains
its primary receipt. A partial cursor or retry keeps its own recovery position.
