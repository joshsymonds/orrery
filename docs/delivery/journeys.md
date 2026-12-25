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
| TestConvergencePackets | A large correction previously went to a single Reviewer. | Two packets with identical instructions cover the corrections. The lead receives both summaries and reopens one group. A third Discovery is refused. |
| TestBoundedClean | Base v0.88.2 sent one Candidate decision prompt instead of discovery. | Five independent returns, zero Findings, one Materiality decision, zero Review commands and one installation. Both CLI examples work. Restart and replay after Delivered cause no work. |
| TestBoundedDefect | Same base failure. With two distinct blockers a first implementation sent two correction notices and then failed fulfillment because closure left a correction open. | Three IDs at one anchor yield two material blockers with no extra verifier and a duplicate link. One notice, one correction, one closure and both retests on the new revision. Only that revision ships. |
| TestBoundedNoDeadline | Advancing the clock used to stop discovery. | Outstanding investigations finish and acceptance still requires all returns. |
| TestBoundedLegacyHandoff | The corrected Candidate returned to the Director after exhausting discovery. | Reject a third pass. Route a specific regression and verify just the correction, its delta and one assignment. |
| TestBoundedRecovery | Restart control passed on first run. | Discovery history survives restart, a blocked investigation prevents acceptance and ordinary retry fails. One risk grant authorizes a final pass. A third pass fails. |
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
