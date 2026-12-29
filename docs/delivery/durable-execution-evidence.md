# Durable execution verification

This is the historical rollout record. Candidate command lists and their retries have since been
retired. See [current execution](durable-execution.md) and [Review journeys](journeys.md) for the
active protocol. TestCheckBeforeAcceptance now asserts no restart of retired work.

Baseline v0.88.2, `25746853ce89463dd3d79307e23061d933a4f90f`. The
[journeys](journeys.md) use disposable repositories, PostgreSQL, real binaries and synthetic
provider peers. They drive owner operations through the Unix API or CLI and commissioned roles
through their tools. The owner independently inspects the Design and counts effects.

## First observations and regression checks

| Go integration test | First meaningful observation | Passing criterion |
|---|---|---|
| TestDeliveryDurableRetry | The second single retry was refused because the Candidate had to be idle. The batch field was unknown. | The departing Engineer submits once. Restart during the held first retry. Three identical slots, six starts total, three retry effects and one Review. Running joins, passed preserves, singles drain, and a second failure ends with one decision. |
| TestDeliveryMissingEnvironment | No durable prerequisite on an unconfigured project | One owner decision resumes the retained commission without an exploratory Engineer. |
| TestDeliveryPrivateProfile | The real CLI rejected environment control. | Engineer, Implementer, Reviewer and base comparison see named bindings and independent prepared dependencies. No unrelated export, provider injection or binding in the owner record. |
| TestDeliveryUnsafeInput | Owner configuration had no action. | Reject tracked, symlink and escaping inputs. |
| TestDeliveryCaptureReceipt | The async field was unknown. | Replay, late MCP await and exit 1 produce one effect. |
| TestDeliveryTrustChange | Reapproval failed to resume a queued Reviewer. | A changed tracked activation input blocks execution until approval at that exact revision. |
| TestDeliveryActivation | Flake and devenv fixtures missed the Engineer rendezvous under load. | Host tool doubles receive the selected locked invocation and working directory. Denied direnv receives one export and no allow. |
| TestDeliveryHostLoss | A running attempt returned no partial output or cursor. | Read bounded progress before stop. Withdrawal supersedes. A missing spool during controller loss leaves one effect and an uncertain outcome. |
| TestDeliveryAsyncExit | The returning Engineer lost its private input during the held capture, which exited 1. | Hold the checkout through the receipt across exit and restart. The retained body is redacted. |

TestDeliveryRecipe first lost the proposal's declared export, then rejected its explicit selection
as a duplicate. It now covers a reusable approved recipe, optional absence and dirty recipe rejection.
TestDeliveryDurableRetry/passed initially carried a prior pass across a changed profile silently.
It now refuses the change until the owner identifies the assessed environment, then preserves
the applicable pass and Review.

Additional controls were introduced alongside the implementation. They share the earlier failing
entry points. TestDeliveryPreparationResume observes one failed dependency preparation, no
Engineer while blocked, and successful owner repair across restart. TestDeliveryInputCollision
blocks a newly tracked private destination. TestDeliveryTwoCandidateBatch requests six distinct
retries through the CLI, rejects a stale selection atomically, replays and counts both Reviews.
TestDeliverySampleIdentity distinguishes two consumers sharing one active base investigation
from an independent sample of the same inputs. The offline variant of TestDeliveryDurableRetry
removes the source during restart and checks the version-specific prerequisite before resume.

TestDeliveryCheckSetup exercises imported Git setup and single repair. TestDeliveryJ6InterruptedCheck
counts one physical effect across graceful and killed controllers. TestDeliveryRemovedInFlight,
TestDeliveryDeviceBeforeRetention, TestDeliveryResolutionProfileOnlyAmendment,
TestDeliveryInteractionJointEvidence and TestDeliveryInteractionRecommission exercise existing
amendment, applicability and acceptance behavior. TestDeliveryJ1 covers publication through closure.

## Persistence and protocol boundaries

TestCheckBeforeAcceptance initially ran one command during pause. Its three cases now require a
paused start to wait, a missing notification to drain once, and a lost accepted execution to stay
uncertain. TestLegacyCheckUpgrade and TestRecoveryAmendInterrupted use the previous snapshot
shape at the store boundary. TestCheckWaitsForItsRecordedStart, TestCheckResultOutlivesFailedWrites,
TestInterruptedCaptureRecoversReceipt, TestStoppedCaptureKeepsItsOutput and TestCheckIsBounded
exercise failed commits, replay, cancellation and deadline evidence. TestCaptureLeavesDesignAvailable
caught a spurious Git setup read outside a project. TestDeliveryPromptStaysSmall first measured
6,360 tool bytes against the 6,000-byte budget. The closed-schema and choice tests caught a missing
selector contract. After moving guidance to instructions, the measurements were 5,976 and 769 bytes.

## Limits

The activation tests exercise shell protocol and trust decisions with disposable tools. They do
not provision an external builder or authorize real direnv files. TestDeliveryUpgrade additionally ran a real
v0.88.2 daemon built from the baseline against a disposable fixture. The new daemon recovered
a held old check as uncertain, preserved Review, and executed exactly one authorized retry.
That run used the `delivery_upgrade` Go build tag and `DELIVERY_PREVIOUS_DAEMON` pointing to
the v0.88.2 controller. It predates the Vada namespace change and provides no evidence of
session continuity across that change.

The fault tests cover process loss and missing records on a local filesystem. They cannot establish
power-loss behavior on other storage or isolation from malicious programs running as the same user.
No live Design, account, publication destination or credential is a fixture.

TestDeliveryLostBinding originally launched an Engineer after an export-only profile disappeared.
The repaired path holds the commission for the missing version and resumes on owner rebind.
TestDeliverySampleIdentity also exposed a crash before worker exec in the full coverage run.
Acceptance now belongs to the worker. TestCheckBeforeAcceptance/before-exec checks safe
reconnection when the worker never accepted, distinct from uncertainty after acceptance.

TestDeliveryInterleavingSpecialist timed out awaiting the original Candidate's outcome during
a full race run. TestDeliverySupersededCheck reproduced the missing link with a held command.
Both passed together with the withdrawal, sample identity and six retry variants after retaining
the superseded result on its original Candidate. No Release was offered from that result.

Preflight on the starting base, Android assembly, lint and JVM tests passed. Earlier broad runs
exposed the startup and specialist races above. Release requires fresh full checks on the
integrated revision. The review and final gate results belong with the release record.

## Independent review and one correction round

Opus high on vermissian reviewed 75262e9abd93130d5f65127b4b4e4f467fa3190f against
25746853ce89463dd3d79307e23061d933a4f90f in step 254ba86a0da0bd34dc8a76e97cfaba3c.
The pass completed with seven supported findings. All were accepted. The following tests
passed together with all six TestDeliveryDurableRetry variants after correction.

| Finding | Fixture and first failure | Verified correction |
|---|---|---|
| 1 | TestDeliveryIndependentPreparation saw only the owner notice and the reviewer reproduced a blocked healthy Candidate | A waiting revision informs its Engineer. A different revision passes and is accepted without publication. |
| 2 | TestDeliveryStopPreparation lost the stopped first slot | One stopped outcome, one authorized retry, retained Review and acceptance. |
| 3 | TestDeliveryPreparationResume could not reuse a dirty checkout | The fixed recipe prepares a fresh tree and launches the held commission. |
| 4 | The reviewer reproduced a denied base comparison after approval in TestDeliveryTrustChange's scenario | The extended test reads the previous input on the base after inspecting the changed Candidate. |
| 5 and 6 | TestBindingRedaction retained a private suffix and damaged test names | Overlapping values are masked and short token handling preserves identifiers. |
| 7 | TestDeliveryLostBinding timed out after restoring the private file | A restarted controller resumes on the identical version with no owner rebind. |

The first independent run passed preflight, check-changed on Gnomon and the full local
check with 82.6% coverage. The review used disposable controllers and capture tests.
It did not exercise live activation or power loss.

## Integration with v0.89.1

TestDeliveryBoundedBatch initially let one discovery peer inspect another's capture by attempt
ID. With the bounded Review read grant applied, the peer was refused and the author read the
same result. The assignment deadline reached the worker. Three failing slots required one
Engineer handoff and one batch. Three retries produced acceptance with the same independent
Review, no further discovery and no publication. Both TestBoundedCheckRecovery variants
initially waited after a local setup edit. Explicit owner approval restored the pinned setup
and both passed. TestDeliveryUpgrade passed again using a baseline agreement on v0.88.2.

TestDeliveryPromptStaysSmall measured 6214 bytes on the first combined tool table.
TestPromptIdentifiesTheCommission measured 4033 bytes in the Director brief. Reusing
the Subject definition and shortening the action examples passed the original limits.
TestDeliveryTablesOfferEachRoleItsInputs checks the expanded local references.
The signed release tag records the integrated gates and exact publication revision.

The first integrated check-changed failed TestDeliveryObligationAmendmentScope on removal
of its command directory. A worker was still writing a receipt after controller shutdown.
Fixture teardown now waits for the disposable workers' leases before removing their root.
The assertions and production lifetime are unchanged. A read-only Go test overlay on
TestDeliveryBoundedBatch also checked the merged usage ledger. All four independent Review
steps retained separate missing-usage reports, with zero spend rows across six check attempts.
