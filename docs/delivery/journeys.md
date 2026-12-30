# Backend acceptance journeys

Proposed executable examples for the [v1 delivery specification](../delivery.md). These are scenarios to make fail
before implementation, not test results or a new runtime workflow. The [state](state.md), [handoff](interfaces.md)
and [evidence](evidence.md) rules govern them. Use ordinary Go integration tests. No journey interpreter.

## How to observe a run

Run the actual controller, PostgreSQL write guards and notifications, host and step execution, Git worktrees, project
checks and a private publication destination. Start from the same operations an owner or role can perform. No inserting
progress rows, calling internal transition functions or preloading a successful verdict. Script model decisions at the
provider boundary; make those peers use the real tools. Read the owner view independently, inspect Git and the target,
and count launches, turns, checks and external effects at their boundaries. Stop and restart processes against the same
store. Drive clocks and use explicit signals at fault points. No elapsed-time assertions, sleeps or polling.

Record role, subject, cause and result for each requested judgment. Distinguish a new context, a continuation, a provider
request and a mechanical tool call. A count below describes the **specified peer choices** in that scenario, never a
production quota. Check causal ordering, not the order in which independent workers happen to return. Fail on unexplained
model work. Evidence capture, persistence, routing, queue scans and recording a check require zero model turns.

## J1 · A direct Change, from agreement to silence

Use a private CLI project. The owner wants `list` to show an empty collection as `[]` while preserving populated output.
The repository supplies focused examples. The target is a local installation whose executable the observer can run.

| Cause | Expected judgment in this scenario | Independently observable result |
|---|---|---|
| Owner agrees and authorizes work and private publication | Director commissions one Change against two Blueprints | One agreed revision, two behavior links, one accountable Engineer, distinct publication authority |
| Commission arrives | Engineer works directly; no Implementer | Capture the wrong empty output and passing control at base, write and run the failing example, repair it, commit and demonstrate both on the Candidate |
| Exact Candidate submitted | Fresh Reviewer investigates independently | The Reviewer traces an unanticipated input through the source. Acceptance alone cannot publish. |
| Acceptance and authority present | Shipper publishes and checks the destination | One installed revision, one confirmed Release. The Design is still open. |
| Publication confirmed | Director observes the installed CLI and records fulfillment | Both behaviors visible before, expected, on the Candidate and in use. Design is Delivered. |
| Restart, replay completion, change a branch and advance the clock | None | Same fulfillment and history; zero additional launches, checks, repairs, publications or spend for the Design |

This script uses two Director decisions and one commission each for Engineer, Reviewer and Shipper. The Director may
continue in the same conversation. Repeated tool interactions inside a commission are not new commissions. Observe
what each role actually receives: a compact index with retrievable detail, no other author's private reasoning.

## J2 · Parallel contributions, combined defect

Two Changes share a Blueprint. One Engineer establishes an interface and delegates two independent Assignments. The
other works directly. Hold one Implementer on a signal and require the other contribution and the independent Change
to make progress before release. Retain actual start revisions, scoped commits and focused checks. The first Engineer
assembles both contributions. No intermediate review, planner, integration judge or full project gate per Assignment
is requested in this fixture.

Both Changes work in isolation. The combined Candidate duplicates a receipt on reconnect despite passing examples.
The independent Reviewer traces it, records the counterexample and requests changes. No publication. Route
the Finding to the responsible Engineer, who fixes it directly. The other Engineer and both Implementers receive no
new commission. Keep the original Finding, disposition, unaffected work and evidence. Record the new Candidate, check
its actual subject and have the Reviewer challenge the correction and interaction. Only the accepted combination may
ship. The Director exercises the delivered combination before closing. Assert two Changes throughout; correction does
not manufacture a third. Run a separate variation with independent Releases and a final combined assessment.

## Adverse cases and alternative entries

Each row changes a cause in the journeys above. Assert both the durable account and the absence of unjustified work.

| Case | Intervention | Required behavior and recipient |
|---|---|---|
| J3 · Already implemented | Supply an existing commit and actual base | Engineer reconstructs a comparison labeled retrospective. No invented test history, prior plan, new writer or empty commit. Independent Review still applies. |
| J4 · Imperfect return | Implementer says `done` with a doubt, then in another run `blocked` with a partial commit | Keep both facts and work. Engineer decides; no keyword routing, new orchestrator or forced retry. Exercise malformed JSON and process death separately: retain observations, never invent completion. |
| J5 · Misleading green | A command exits zero but selects no tests | Preserve the exit and actual selection. The scripted Engineer or Reviewer notices the gap and obtains a meaningful observation. No automatic conformance or evidence judge. |
| J6 · Incomplete Review | Request corrections or return inconclusive on the submitted Candidate | Keep publication blocked and route the concern to the responsible Engineer. |
| J7 · Moving target | Amend the agreement during Review; separately change the assembled base after acceptance | Preserve the old subject, report stale assessment and present the delta. Director assesses affected scope; Reviewer must consider the current Candidate. No silent transfer of approval or blanket evidence replay. |
| J8 · Handoff | Replace the Engineer with a fresh session while a contribution returns | Successor finds objective, work, references and outstanding responsibility without transcript replay. Late old decisions cannot overwrite it. Deliver the result once logically, even after a restart between commit and notification. |
| J9 · Wait | A device is unavailable, a usage limit holds or a host disconnects | Persist the exact dependency and recipient. Unrelated work proceeds. Recovery scans spend no model turns. A matching event, including one racing wait registration, enables progress once. A disconnect alone is not a failed result. |
| J10 · Authority | Replay a start, reuse its key with different input, exceed owned paths, self-review, pause or withdraw authorization | Recover identical starts; refuse conflicting or unauthorized effects with an explanation. Retain legitimate work. No launch under a withdrawn grant, self-acceptance or automatic rollback of a completed effect. |
| J11 · Uncertain publication | Lose the reply after the first of two destinations changes; restart the controller | Shipper inspects actual targets before acting. No repeated first effect, no premature Release or Delivered. Reconcile only the remaining authorized work. An unknowable outcome stays visible. |
| J12 · Delivery gap | Publication succeeds but a required device observation is missing; later observation contradicts the Blueprint | Director records uncertainty and waits without spending. Route a demonstrated defect to its Engineer. Verify the corrected Release before Delivered. A regression reported after Delivered creates no new mandate. |

## Environment reuse and concurrent verification

- `TestDeliveryReleaseInputs` approves the exact shipped activation inputs after Delivered,
  restarts the daemon and replays the grant. A second Design on a documentation-only descendant
  runs a capture using the new inputs. The closed Design remains idle. `TestDeliveryTrustChange`
  checks that an unapproved edit still stops execution until the owner approves it.
- `TestDeliveryReviewDuringVerification` returns blocked with a committed repair and partial
  evidence. One Director handoff survives restart without an automatic retry. After an explicit
  retry on that commit, one command exits 124 and another stays open across Discovery and Materiality.
  The Shipper receives the accepted Candidate, reads both outcomes and awaits the late receipt before
  publishing. `TestCandidateVerificationFailure` and `TestCandidateVerificationSuperseded` exercise
  failed and outdated results. `TestResumeReviewedCapture` recovers an approval parked before upgrade.

## Acceptance of the implementation

For each journey record its test name, first meaningful failure, passing result and known limits. Test lower-level
invariants separately where a black-box run cannot distinguish failure causes. A scripted judgment proves the backend
honors the decision, not that an actual model would make it. Exercise representative real role handoffs separately,
reporting model usage, corrections, critical path and quality without turning that evidence into timing assertions.

## Bounded Review acceptance · 24 December 2026

The [bounded Review](bounded-review.md) journeys run through the private daemon and scripted provider
peers in `internal/integration/delivery_bounded_test.go`. Run them with
`scripts/in-devenv -c 'go test -count=1 -run "^TestBounded" ./internal/integration'`.
The original single-Reviewer journeys explicitly select that contract. The new fixtures leave it unset.

| Journey | First observed failure or control | Passing observation |
|---|---|---|
| TestLargeDiscoveryDeclaration | A single declaration and a deleted file each exceed the group budget. | Every specialty receives all multibyte source from both revisions once, without broken code points. |
| TestMaterialityParallelCorrections | Two independent fixes within one Change could queue behind the same Engineer. | Both Implementers and their Engineer start together. The Engineer integrates the two independent commits and runs a combined example before Closure and fulfillment. |
| TestConvergencePackets | A large correction previously went to a single Reviewer. | Two packets with identical instructions cover the corrections. The lead receives both summaries. A Discovery request is refused. Two more corrections carry the same Finding ID and evidence through acceptance. |
| TestBoundedClean | Base v0.88.2 sent one Candidate decision prompt instead of discovery. | Five independent returns, zero Findings, one Materiality decision, zero Review commands and one installation. Both CLI examples work. Restart and replay after Delivered cause no work. |
| TestBoundedDefect | Same base failure. With two distinct blockers a first implementation sent two correction notices and then failed fulfillment because closure left a correction open. | Three IDs at one anchor yield two material blockers with no extra verifier and a duplicate link. One notice, one correction, one closure and both retests on the new revision. Only that revision ships. |
| TestBoundedNoDeadline | Advancing the clock used to stop discovery. | Outstanding investigations finish. Materiality resolves an early coverage question with evidence after all returns. |
| TestBoundedLegacyHandoff | The corrected Candidate returned to the Director after exhausting discovery. | Reject a third pass. Route a specific regression and verify just the correction, its delta and one assignment. |
| TestBoundedRecovery | Restart control passed on first run. | Discovery history survives restart. Materiality assesses a blocked report. An essential gap prevents acceptance and ordinary retry fails. One risk grant repeats just the missing investigation. A third pass fails. |
| TestBoundedSupersession | Amendment control passed on first run. | Replacement cannot substitute a Candidate mid-pass. Amendment retires all four investigators. No stale acceptance or Release. |
| TestBoundedAssembly | The accountable decision could not route the combined defect to the contributor. | Contributor corrects, assembler reassembles. A remaining defect contradicting acceptance blocks Release and goes to the Director. |
| TestBoundedExperiment | Materiality could only trigger a verifier for every retained claim. | One source inquiry and one direct measurement request share an experiment. Accept only after adjudication. A gap prevents acceptance. |
| TestBoundedLegacyLimits and TestReviewInterfacePlanning | A projection could prevent discovery and every pair required an investigator. | Ignore legacy limits. Two groups start ten specialists even without test files. Only a specific uncovered question adds an eleventh, with selected primary evidence from both groups. |

Additional focused regressions passed. TestReviewStepsAreIsolated first allowed peer reads, nudges
and dispatch. TestReviewChangedContract missed an unchanged consumer and included an unrelated file.
TestViewIndexStaysCompact exceeded the existing size limit when given full Review evidence. Packet
and assembly tests use synthetic retained Git trees. These results cover controller behavior and
scripted decisions. They do not estimate real model recall, token consumption or fleet throughput.

### Correction evidence

A single independent read-only Opus pass on `e02c926d2` (base `25746853c`, step
`e730cb640eeaf321e3225690981d57a6`) reported five issues. The following regression cases
exercise them through the planner or private daemon.

| Case | First meaningful failure | Required outcome |
|---|---|---|
| F1 · TestReviewCommonNames | A single rename among 90 files sharing common helper names produced 12 groups and 66 pairs. | One group includes the unchanged caller of the removed name and excludes unrelated files. |
| F2 · TestBoundedDelayedFix | A fix arriving after 61 minutes went straight to the Director as incomplete. | A delayed correction can complete closure and publication. |
| F3 · TestBoundedClean | A read-only reproduction leaving a scratch file sent the Review to the Director. | A peer cannot see the file. The completed investigation counts and the frozen Candidate ships. |
| F4 · TestBoundedClosureRecovery | After an interrupted closure the authorized pass asked for a decision with two bare blocker IDs. | One grant leads to both retests with the original claims and delta. No duplicate correction or third discovery. |
| F5 · TestDeliveryNoCandidateCommands | Submission could dispatch commands without a new evidence question. | Reject command lists and retain independent Review. |
| TestBoundedMixedAssembly | Submission of a combined Candidate succeeded while the contributor was still correcting its input. | The assembler must wait for the retained correction. Conflicting closure evidence still blocks publication. |

A historical read-only planner replay of the one-file revision `6dd0dfce5` fell from 493 discovery starts
to three. Planning the reviewed Candidate itself against its base fell from 627 to 52 starts.
These are planned counts on retained trees. No model calls or private fixtures are needed to
compute them. That planner has since been replaced. TestReviewDeclarationAffinity checks grouping across files, TestReviewNoWordOrBasenameEdges rejects invented dependencies and TestTypeScriptReview checks an aliased import.


## Shipping acceptance · 24 December 2026

The journeys of [shipping across Designs](shipping.md) run through the private daemon, real Git, PostgreSQL and
scripted provider peers in `internal/integration/shipping_test.go` and `shipping_joint_test.go`. Destinations are disposable
directories. Clocks are driven. Run them with `scripts/in-devenv -c 'go test -count=1 -run "^TestShipping" ./internal/integration'`.

**Red first** means that the journey failed on the base before the controller existed. **Retrospective** means that it
was written after the code. For those, a control removed the named behavior from a copy of the source and the journey
failed. The control is not a test in the tree.

| Journey | First observed failure or control | Passing observation |
|---|---|---|
| 1 · TestShippingSingleton | Red first: the base has no shipping view. | One accepted Candidate freezes at once. No build, no repeated check or Review, one installation, fresh health. |
| 2 · TestShippingPair | Red first, for the same reason. Control: freezing the batch again lets a later arrival in. | Two Designs ship as one reviewed combination. The third arrival waits for the next batch. |
| 3 · TestShippingStalledCompanion and TestShippingUndefinedPublisher | Retrospective. Control: without the policy's wait the queue never waits. | The deadline survives a restart and a longer instruction. The next opening is shown. A hold, a revoked grant and a missing publisher each block. |
| 3 · TestShippingMissingPolicy | Red first: `ctl-red-missing-policy-01` shows a relation alone admitting a batch with an assumed publisher. Control: without the queue's memory a Shipper starts. | With no policy, a relation, an instruction, its withdrawal and the end of its Design each leave the work blocked for a publisher. No Shipper, Release or write follows. |
| 4 · TestShippingMovedBase | Retrospective. Control: without the target's base a stale revision is installed. | A stale revision is refused. One Engineer gets the conflict, unrelated work ships, and the corrected assembly needs its own verdict. |
| 5 · TestShippingCanaryRollback and TestShippingCanaryUnverified | Retrospective. Control: when every look counts as healthy, no canary stops. | After a lost reply and a restart the canary is read back, not reinstalled. A failed smoke check, a stale process and missing telemetry stop expansion. An approved rollback has its own receipt and health. |
| 6 · TestShippingUnhealthyRelease | Retrospective. Control: a late failure on a closed Design sends a notice. | Released with failed health, and the Design stays open. A second look installs nothing. After Delivered a late failure is recorded and starts nothing. |
| 7 · TestShippingTrustedPackage and TestShippingSharedBuild | Retrospective. Control: without trusted storage no Shipper starts. | Three empty destinations get one retrieval and no build, or one build. All hold the same digest. |
| 8 · TestShippingHostedFailure and TestShippingLocalFailure | Retrospective. Control: without routing no Engineer hears of it. The local case has no control. | A pending hosted check holds nothing. Its late failure reaches the Engineer with the tested revision. A failed local release check blocks publication. |
| 9 · TestShippingAbsentField | Retrospective. Control: without interface checks the broken combination reaches a Shipper. | Nothing ships. Source acceptances stay, one Engineer corrects, a new verdict follows, and a duplicate request starts nothing. |
| 10 · TestShippingSharedReceipt | Red first, for the same reason. Control: without links the second Director is never started. | After a crash both Designs hold one effect ID and there is one write. The Directors decide apart. A later target change reopens nothing. |
| TestShippingJointDelivery | Two mutually required Candidates waited in different queues with a limit of one despite the owner's two. | One checked and reviewed assembly under separate mandates. A hold stops dispatch. A single fleet write survives restart. Only the second Design owes and receives the private artifact. Both Directors fulfill separately. |
| TestShippingSeparateHolds | Red first: a second Design's hold with the same operation ID was lost. | Each hold stands until it is withdrawn, and a withdrawal lasts after its Design closes. |

Component tests in `internal/delivery/shipping_test.go` seed accepted records and drive the same controller in one
process. They cover refusals and faults that the journeys do not reach. They found three defects after the journeys
passed: every wake retrieved a missing package again, a blocked Release rewrote its artifact record on each pass, and
a finished combination lost its check and Review counts in the view.

A first controller sent every release through the queue. Existing delivery journeys then failed or hung, because a
project that had stated no timing now waited for it. Only a policy, an instruction or a relation starts the queue now.

### Magnum replay · 30 December 2026

The [assembly correction](shipping-acceptance.md#correcting-an-assembly-before-publication) tests in
`internal/delivery/shipping_correction_test.go` use the controller, PostgreSQL, disposable Git repositories
and scripted role decisions. Run them with
`scripts/in-devenv -c 'go test -count=1 -run "^TestMagnum" ./internal/delivery'`.

| Test | First failure or control | Result |
|---|---|---|
| TestMagnumConfiguredFailure | The failed check queued an Engineer without a Finding and allowed an unchanged submission. | One routed Finding cites the failed attempt. An unchanged submission fails. The resolution earns a new check after restart. |
| TestMagnumShipperFailure | A withheld command blocked correction. A later Director attachment missed the pending question. | The restored Director receives one question and routes the Finding. A lost receipt or live command still prevents replacement. The new Shipper compares the probe with a passing readback. |
| TestMagnumMovesDuringCorrection | Removing the primary destination marked the batch released during correction. | The Engineer finishes once. The new target includes the fix and main, passes its own check and owes only the remaining destination. |
| TestMagnumMovedRetest | Narrowing the secondary audience lost the counterexample on replanning. | The old assembly cannot dispatch. The new one retains the fix and original evidence, requires a fresh comparison and publishes only to the remaining destination. |
| TestMagnumShipperDecision | Retrospective controls with a stale Finding and recorded source publication. | Neither can discard the Release. Answering a procedural question keeps the accepted revision. |

Retrospective extensions exercise a reader that rejects the producer's new empty list, a source
hold, a late Engineer commit, duplicate requests, one push to a bare repository despite a lost
acknowledgement and a restart before the second destination. A further control first let the prior
Shipper vouch for the replacement's retest. That comparison now has to come from a Shipper of the
corrected Release. Each source keeps one Review and receives the shared revision and each owed confirmation.

### Corrections after the combined Review · 25 December 2026

Independent Review of `5adc6ea03` asked for 69 corrections. Component tests for the controller's part are in
`shipping_batches_test.go` and `shipping_writes_test.go`. The new files were copied onto `72e1ad1f9`, the revision before
the corrections, together with the new generated records and the name of the state `aside`. Of 44 tests there, 43 failed
for the behavior they name. All pass now.

| Behavior | Tests | First observed failure |
|---|---|---|
| Work that somebody has to move on does not hold up other work | TestConflictLetsOtherWorkShip, TestHeldBatchLetsOtherWorkShip, TestReviewAllowanceOfCombinations | The impeded batch kept the target and nothing else shipped. |
| The owner and the roles can undo what they said | TestOwnerDissolvesBatch, TestRelationIsWithdrawn, TestGrantNarrowsAWaitingRelease | No control existed, or the grant was refused. |
| Authority, holds and approvals apply to each destination | TestGrantCoversOneDestination, TestApprovalCoversEveryMember, TestRollbackObeysHolds | The software was installed without them. |
| The base is what each destination has | TestBaseOfLaterStage, TestBaseMovesDuringRollout, TestRemovedSoftwareIsNoBase | A newer program would have been replaced, or the batch stayed frozen for good. |
| A rollback ends as it was reported | TestRestoredBatchStaysOut, TestPartialRollbackStaysOpen, TestRollbackGoesOn | The removed software was installed again at once, or the rollback stopped half way. |
| Offline destinations | TestAwayDestinationIsReachedLater, TestOptionalDestinationReturns | No Shipper started, or the returned destination never got the software. |
| The Director judges with health known | TestDirectorWaitsForHealth, TestLostWriteOfWithdrawnDesign, TestLateHostedResult | The Director started during the health check. A late result was lost. |
| Decisions during a long health check | TestRevocationDuringHealthCheck | The owner's revocation waited for the check to end. |
| No repeated work | TestExactCheckRunsOnce, TestCombinationReusesItsSource, TestLaneReadsNoHistory, TestMovedBaseLeavesTheControllerQuiet | The same check ran twice or three times. Two records woke each other without end. |

TestLinkingResumesBetweenMembers passed at once. It closes a gap in Journey 10: the controller stops after it linked one
Design and before the other. No earlier test controlled that moment.

The canary journey now covers a stale process and missing telemetry with one daemon. The journeys follow the queue by its
version and no longer ask for it every few milliseconds.

### Corrections to setting a batch aside · 25 December 2026

Review of `f8c270940` found that a batch could lose or keep its place wrongly after it had been set aside. The tests in
`shipping_aside_test.go` ship another batch between setting one aside and resuming it. Each failed on `f8c270940` first,
except where the table names a control.

| Behavior | Tests | First observed failure |
|---|---|---|
| A resumed batch replaces what the destination holds by then | TestResumedBatchFollowsAnotherRelease | The rollout kept its old expectation and stopped. |
| A batch that can go on takes the place of one that cannot | TestAsideBatchReplacesAnImpededOne, TestStoppedRolloutLetsOtherWorkShip | It stayed aside behind a held batch. A rollout that had stopped before any write kept the target. |
| The base is what was written last | TestBaseIsTheLatestWrite, TestResumedCombinationStaysOpen | The resumed batch could not ship. Control: with batches compared in the order they froze, later work was based on the replaced release, and the live combination's record closed. |
| A decision to look again can succeed | TestRetryReplacesWhatTheDestinationHolds, TestRetryCoversAChangedDestination | Every retry stopped at the same expectation. The second test was written after the code. |
| A corrected combination keeps its place during a failed check | TestFailedCheckKeepsThePlace | Control: without the rule it is set aside again. |
| Records and view | TestReleaseLeavesNewerWorkOpen, TestViewShowsOldAsideBatch | A newer Candidate's Change counted as released. An old batch that was set aside was not shown. |

### Correction to resuming a combination · 25 December 2026

Review of `b711fbb5a` found that an accepted combination kept its target without a Release after it came back. The test
helper had offered the Release on every pass, which the controller does only once, at acceptance. The helper now does the
same.

| Behavior | Tests | First observed failure |
|---|---|---|
| An accepted combination that comes back is planned for what the destination holds by then, and written once | TestResumedCombinationIsPlannedAgain, TestResumedCombinationStaysOpen | It had its target and no Release. |
| One without an acceptance, or with a changed member, does not ship | TestResumedCombinationAwaitsItsAcceptance, TestStaleCombinationStaysWithdrawn | Both passed before the correction. They guard it. |

### Corrections to batches that cannot go on · 25 December 2026

Review of `a48293c3d` found ten ways in which a batch kept its target without being able to ship, or lost what it needed
to come back. The tests in `shipping_impeded_test.go` failed on `a48293c3d` first, except where the table says otherwise.

| Behavior | Tests | First observed failure |
|---|---|---|
| A failed build or an unreadable destination gives the target to other work, and its repair brings the batch back | TestFailedBuildLetsOtherWorkShip, TestUnreadableDestinationLetsOtherWorkShip | The batch stayed active. |
| Batches that no plan can carry out come to rest | TestUnusablePlansComeToRest | They replaced each other without end. This failed on a draft of the correction, not on `a48293c3d`. |
| A paused member or a paused combination does not hold up other work | TestPausedCorrectionLetsOtherWorkShip, TestPausedCombinationLetsOtherWorkShip | The batch stayed active. |
| A batch whose destinations hold unrelated revisions stays aside, and its owner learns why | TestUnrelatedDestinationsKeepABatchAside | It took the target back and waited there. |
| Withdrawing a combination dissolves its batch | TestWithdrawnCombinationFreesTheTarget | The batch stayed active without a record. |
| A grant or hold on a combination is refused with the names of its Designs | TestCombinationHasNoAuthorityOfItsOwn | It was accepted and had no effect. |
| Only the current Candidate of a combination has a Release | TestSupersededReleaseDoesNotHoldTheTarget | The earlier one's Release kept the current one from getting its own. |
| A combination that had no record when its batch was set aside starts when it returns | TestCombinationStartsAfterItsBatchReturns | Its record was created closed. |
| A rollout that stops while the lane decides keeps its plan | TestStopDuringALanePassIsKept | The plan was withdrawn. |
| A Shipper ends with its Release | TestWithdrawnShipperStaysEnded, TestShippingSetAside | A retry crashed the controller. The second is a public journey, written after the code. Control: without the stop, the earlier Shipper runs on. |

### Release incidents · 25 December 2026

[Release incidents](shipping.md#release-incidents) run through the private daemon in
`internal/integration/shipping_incident_test.go`, with a disposable push receiver, the owner's CLI and the Director's MCP
tool. Component tests in `internal/delivery/incident_test.go` use the real inbox and store with a fake relay. Every test
here is **retrospective** unless the table says that it failed first. The controls removed the behavior from a copy
of the source.

| Test | Failure or control | Passing observation |
|---|---|---|
| TestShippingIncidentAlert | Failed first: a recovery never reached the member Designs, because the combination closed on an outdated exposure. | A combined Release stops while its Shipper runs. The phone rings once, also after the controller is killed. Both Directors start once per stop, after the Shipper ended. An answer to the earlier stop is refused. The recovery is quiet. |
| TestShippingIncidentOutage | Control in the component test: without the quiet record the phone rings again. | The controller is killed during the health check. A separate receiver holds the incident ID. After the restart, two reports and the stop are one quiet incident. Nothing is restored and no phone rings. |
| TestSharedStopAlertsOnce | Control: without links the members show no incident. | One alert and one Director for each Design, across a restart |
| TestSharedRecoveryReachesEveryMember | Control: the same defect as the journey, with the order of the passes forced | Every member records the verified recovery |
| TestDissolvedBatchEndsItsIncident | Failed first: members kept a wait of a batch that was gone. | Host, members and inbox all end it |
| TestCrashAroundTheAlert | Controls: a new alert ID for each raise, and an alert counted before the inbox confirmed it | One alert after a crash on either side of the inbox |
| TestRecoveryBeforeTheRetry | Failed first after the inbox took the alert: it stayed open beside the next one. Control: without the inbox's answer, a recovery is told of a stop that nobody heard of. | The Release recovers before the raise is repeated, and the first settlement is lost too. The phone gets one clear and one quiet recovery. An alert the inbox never took stays unsaid. The next stop rings once. |
| TestAnswerBeforeTheRetry | Failed first: the alert stayed open after the grant. | A grant that arrives before the raise is repeated clears the alert, and nothing replaces it. |
| TestStaleAnswerIsRefused | Control: without the check of the incident only the guard on the rollout remains, which also refuses. | The owner and the Shipper are both refused. A new failure is a new occurrence. |
| TestPublishedPinKeepsItsWarning | Control: without exposures the alert ends with the canary. | The pin needs its own approval. The warning stays after the canary was restored and ends with the pin's verified reversal. |
| TestPartitionAloneRestoresNothing | No control | A report without a stop offers no restoration and changes no destination. |
| TestExposures | Failed first: a pin whose write had no known result gave no warning. | It counts as exposed until it was not applied, was restored, or the version arrived. |
| TestProgramOutputStaysInTheRecord | Control: with the whole reason the output reaches the alert. | The record has the output and the device does not. |

Seven earlier delivery journeys failed on a draft that also started the Director when a Shipper ended without a result.
They are unchanged. That condition now alerts the owner only, and not while the Shipper waits for an event it named.
TestShippingUnhealthyRelease still covers a late hosted failure after closure, which wakes nobody.

These results cover controller behavior and scripted decisions. No model, hosted runner, remote host or real
deployment took part. `scripts/hosted-ci.sh` ran only against a fake `gh`.

## Delivery assurance · 26 December 2026

The [journeys of delivery assurance](project-publishers.md#acceptance-journeys) and the tests that establish them. The
integration tests run through a private daemon with real Git, PostgreSQL and processes. Component tests drive the same
controller in one process. Destinations, remotes, signers and hosts are disposable. The peers' decisions are scripted, so
no row shows that a model would reach the same conclusion. Tests of the assembly are **retrospective** where a contribution
had the behavior already, and otherwise failed first, as listed below the table.

| Blueprint | Tests |
|---|---|
| Director setup | TestConversationGuide |
| Fresh Shipper | TestShippingGuidanceHandoff, TestRefreshHoldsOnlyAffectedWork, TestReassessmentHoldsAGuardedTrigger, TestRefreshFollowsThePublishedBranch |
| Guide selection | TestReconciledGuidanceIsKept, TestGuidanceGrantsNothing, and the `guidance` package |
| Same write, different request | TestShipperAnswersTheRequest, TestLedgerTellsInstalledFromServed, TestPublishedIsNotHealthy |
| Publication obligation | TestScopePublicationObligation, TestPublicationDecisionGoverns, TestDeliveryObligationAcceptedOnlyDesign |
| Fleet membership | TestScopeFleet, TestFleetMembership, TestDeferralStaysOwed, TestAudienceIsFrozen |
| No artifact or publisher | TestShipperReadsEveryHeldEffect, TestShipperCarriesAnAdaptivePlan, TestGuardedWorkflowNeedsEveryEffect |
| Production assurance | TestShippingAssurance, TestShorterPlanKeepsItsFailures, TestGuardedProductionAssurance |
| One ready Candidate | TestDeliveryFleetSingleton, TestSignedCandidateShipsUnchanged, TestHostedChecksFollowPublication, TestHostedChecksFollowAGuardedSource, TestRolloutReplacesItsController |
| Check reuse | TestProseOnlyMoveRepeatsOnlyWhatIsOwed, TestCombinationReadsItsSourcesEvidence, `scripts/test-budget-test.sh` |
| Two Designs, moving main | TestOperationsShipACombination, TestMovedMainKeepsTheCorrectionsEvidence, TestShippingMovedBase, TestReleaseOfSignedSource |
| Independent scope | TestScopeIndependent, TestIndependentScope, TestDeferredResourceIsLeftAlone, TestDroppedServiceCompletesACombination |
| Policy and permission | TestGuardedHelperIsNotTheCandidates, TestGuardedDispatchAsksAgain, TestGrantExpiresInTheQueue, TestHoldAfterIntent, TestHoldOfEverythingHoldsPaths, TestBindingBelongsToItsDesign, TestNobodyWaitsForAnImpossibleOperation, TestReleaseOfSignedSource |
| Interrupted publication | TestDeliverySource…, TestReleaseAdapterRefusals, TestGuardedCommandSurvivesTheController |
| Bad distribution | TestDeliveryFleetDistribution, TestRolloutAdapterRefusals |
| Canary and controller failure | TestRolloutRestoresItsCanary, TestDeliveryFleetRestartAfterEffect, TestDeliveryFleetPermittedRestoration, TestGuardedHostRecoversAlone, TestGuardedHostDiesWhileItActs, TestGuardedOwnerRestoresOnce |
| Published pin | TestReleaseOfSignedSource, TestGuardedPinKeepsItsWarning, TestDeliveryFleetPublishedPin |
| Session continuity | TestRolloutReplacesItsController, TestProbeSessionContinuity, TestProbeLostHolder |
| Health and closure | TestUnhealthyReleaseWakesItsDirectorOnce, TestLateHostedFailureFindsAnOpenDesign, TestSharedCommitRoutesItsLateHostedFailure, TestLedgerForgetsWhatIsNoLongerThere, TestShippingUnhealthyRelease |
| Promotion decision | TestProbePromotion, TestLedgerPromotesOnlyOnFreshEvidence, TestShipperPromotesOnlyHealthy, TestDeliveryFleetPromotion, TestRolloutRestoresItsCanary |
| Alert delivery | TestShippingIncidentAlert, TestCrashAroundTheAlert, TestRecoveryBeforeTheRetry, TestAnswerBeforeTheRetry, TestSharedStopAlertsOnce, TestStaleAnswerIsRefused, TestRestartKeepsAHeldPage, TestAlertOmitsWhatACommandPrinted, TestOwnerHearsOfAStopOnce |
| Controller outage | TestShippingIncidentOutage, TestDeliveryFleetOutage, TestDeliveryFleetPartition, TestOwnerHearsOfAStopOnce |

What the assembled parts showed first, before their correction:

| Test | First observed failure |
|---|---|
| TestOperationsShipACombination | Work for a service never entered the queue, so nothing combined or signed it, and a moved base went unnoticed. |
| TestPolicyNamesTheIntegrator | A project had no way to name the command that signs its commits. |
| TestReleaseOfSignedSource | The second proposal in a row was refused while the first was only read. TestProposalWaitsForTheLastOne covers the wait. |
| TestRolloutReplacesItsController | No command turned a permitted operation into a request of the fleet's supervisor. Later a lost session was retried until the deadline, because the adapter did not tell a contradiction from missing evidence. |

What the first Review of the assembly led to. Each test was written or run against the earlier code and failed there:

| Test | First observed failure |
|---|---|
| TestHostedChecksFollowAGuardedSource | No hosted check began for a source that a guarded operation had published. |
| TestSharedCommitRoutesItsLateHostedFailure | A late failure of a shared commit reached nobody once the Design that shipped it had closed. |
| TestLedgerPromotesOnlyOnFreshEvidence | The next stage began on evidence from before a wait, or of an operation that had been replaced. |
| TestLedgerKeepsTheReceiptOfAnUnjudgedHost | A write that was in place lost its receipt when its host could not judge it. |
| TestLedgerForgetsWhatIsNoLongerThere | A state that the host had taken back still counted as published. A corrected failure still decided the health. |
| TestNobodyWaitsForAnImpossibleOperation | A command that was no longer approved left its Shipper waiting, and nobody was told. |
| TestReassessmentHoldsAGuardedTrigger | A pause for changed instructions was recorded, and the old trigger ran. |
| TestDeferredResourceIsLeftAlone | A service was changed for a Design that had deferred it. |
| TestUnexaminedCommitHoldsNobodyElse | One commit that the project's tool could not read stopped all work of the project. |
| TestRestartKeepsAHeldPage | Vada lost a pending page if it stopped while waiting for an open screen. |
| TestGuardedHostDiesWhileItActs | The owner could not restore on a host whose worker had died. |
| TestEffectsStayAtTheirDestination | A permission for one service let another one change. |
| TestCompleteReleaseTakesUpWhatIsOwedNow | A service or file that was required after the Release had ended reached nobody. |
| TestOfferedGrantIsAccepted | An incident offered a grant that Vada then refused. |
| TestCorrectedReleaseCanBeTakenBack | After a correction, no Shipper could take back what was already public. |

TestAssuranceSurfacesAgree reads evidence, incidents, guidance, receipts and the queue through the daemon, both CLIs and MCP,
before and after the controller is killed.

## Standing delivery mandate · 27 December 2026

Run the focused journeys from the repository root with disposable infrastructure.

```sh
go test ./internal/delivery ./internal/integration ./scripts/delivery/fleet -count=1 \
  -run 'TestProseDelivery|TestDeliveryAuthority|TestInterruptedDelivery|TestDeliveryMandate|TestDeliveryHostedBesideRelease|TestShipperQuestionResumesRelease|TestStandingFleetSite|TestProbeFollow|TestEquivalent'
```

### What failed first

The initial runs rejected the owner mandate as an unknown field, routed a blocked
Shipper's question to the owner, lost a question during a Director wake and let a
similarly named operation answer one. The probe had no results follower. The daemon
journey subsequently exposed a missing lane on agreement and repeated admission on
reconnect. The assembly question reached the owner directly. Source publication could
only be confirmed as a final destination, delaying hosted checks. The site rejected
the standing installation. The CLI round-trip suite also detected a missing action case.
The project mandate tests first failed because the owner control refused repository scope.
A restart before lane recovery also let a queued command run when the Design recording a
withdrawal closed before the lane retained it.

### What the journeys establish

- The yard scripts role decisions against real Git checkouts, the delivery database,
  queue and command workers. Two Designs in one prose-only project use one owner instruction.
  The first closes and the controller restarts before the second begins. They deploy different
  contents by different procedures and read the target independently. A replay across
  restart appends nothing twice. A separate test removes a receipt after a real append.
  The replacement refuses a blind retry and accepts the independent readback.
- The tests refuse acceptance-only and unauthorized work, another repository, a repository's
  attempt to grant itself authority and an unauthorized host. They withhold queued commands
  after a hold, withdrawal, replacement, expiry or destination revocation. A Design-specific
  mandate gives no access to another Design.
  A disposable environment value reaches a command and stays out of the Design.
  For an assembly the source checks and the combined check run, Review accepts the
  actual combination and either source can withhold dispatch. An ordinary question
  reaches the Director. An assembly question reaches the Director of the source
  supplying the environment. The answer resumes that Release after restart.
- The hosted check writes a local marker. It starts after a source observation
  while the service is still owed. No remote CI provider participates.
- The fleet journey runs scripted sessions through a real disposable daemon, role
  tools, command workers and fleet supervisors. The store inputs exist before the
  first job. One private project instruction covers both Designs, including a restart after
  the first fulfillment. The site stays installed. One workstation goes offline.
  Each controller switch is followed by a daemon kill, independent supervision,
  restart, receipt recovery and observation of the running service. The Director
  records fulfillment for each job. The site test separately checks both watch
  choices against one installation and intercepts the user service launcher.
  The probe journey exercises result follow-up for completion, loss and stale evidence.

### Limits

No model judged these runs. The scripts choose procedures, interpret evidence and
answer correction requests. The fleet simulates Nix, SSH, systemd, the cache and the
services. It stamps the accepted Git revision into a disposable build. Neither live
activation nor real signing, credentials, pushes, payments or hosted CI were exercised.
The optional Nix comparison covers only two known reference chains and preserves
differences outside them. The engine checks the source of the mandate and the order
and provenance of observations. It cannot establish an arbitrary program's effects
from its name, enforce prose inside a process or judge the meaning of its output.
Use actual host permissions, independent readbacks and external operation identities.
