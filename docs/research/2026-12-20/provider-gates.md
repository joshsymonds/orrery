# Recovery of grouped proof runs

20 December 2026 · [Readiness](../../plans/readiness.md) · [Proof runs](../../proof-runs.md)

The owner reported that the first provider Change had 189 verifier steps and 85 completed physical executions
after 3 hours 23 minutes. Those are different populations. A command, a model starting and a receiver getting
credit each have their own identity. This incident does not establish how many steps an entire repaired
provider delivery would take. The owner paused that Change. Investigation and release work ran directly.

## Observed and reproduced

* At `1b441f0fc`, the controller regression in `TestReviewedGroupReplacement` stopped on the second
  launch with `proof not found`. Reducing the launch to the registered consumers exposed a second error,
  `stale proof snapshot or generation`, when inspecting the lint judgment from the superseded attempt.
  Now the two original citations survive inspection and replay, with exactly two launches in total.
* A read-only inspection found three reserved generation-two captures with four consumers on the saved
  launch and three registered. A compatible old checkpoint can be narrowed at recovery without changing
  the grant, capture, attempt or historical request. A changed checkpoint or a started attempt cannot be
  overwritten. Startup also selected work from an owner-paused Change. The new startup regression checks
  pause, retained ownership and subsequent resume.
* The original grouped cancellation failed with `proof access denied` when a sibling cited the primary
  receiver's request. Correcting the link exposed a second failure on readback, `conflicting proof identity`.
  The cancellation test now detaches one of three receivers, preserves the existing physical attempt and
  launches generation three for the two remaining receivers only.
* The five retained Go streams were verified against their stored hashes and replayed through the project
  reader. The package timeout counts for `b235ac68c`, `bb7d9b5cb`, `a1fb472e8` and the two runs of
  `b2d771898` were 4, 4, 10, 7 and 7. Each produced a failed measurement with intact report framing.
  Named witnesses left unfinished still lack proof. The tests include a failed build, an interrupted
  package, a missing terminal, a malformed record and nested test output. Raw provider evidence stays private.

## Work counts

The production coordinator tests use isolated PostgreSQL and scripted model returns.
For two compatible obligations in a writer or integration stage, the previous run started one selection
and two assessments. The repaired path starts one selection and one assessment. Both execute once.
The interruption case adds one recovery judgment and a second observation of the same attempt.
The peer case now takes two assessments across two stages instead of three, with one physical launch.
The verifier still judges each assertion independently. A malformed row cannot earn credit, and a
misbound batch is rejected. Independent samples and specialist reviews keep their own decisions.

## Measurements

On Gnomon, the incident had two 480-second manual gate failures in `internal/enginehost`.
An isolated race run of the same package at `b2d771898` with the revised disposable cluster and launcher
passed in 170.641 seconds (205.883 CPU seconds, GOMAXPROCS 8, three test slots). This test isolated
the package. Load, cache state and concurrency differ from the incident.

The first integrated `just check-changed 1b441f0fc` at `f2e44e5db` passed in 717 seconds on Vermissian.
GOMAXPROCS 16 gave four package slots and four test slots per package. The slowest Go binary was
`cmd/orreryd` at 285.904 seconds. `internal/enginehost` took 228.611, `internal/interpret` 204.111
and `internal/store` 121.093. The 480-second timeout applies per binary. CPU budgets are advisory.
The controller, CLI and Journeys project tests exceeded twice their historical CPU baselines.
No thresholds or mandatory checks changed.

## Reproduce the incident checks

From the development shell in a disposable worktree, run the focused regressions before broader checks.

```sh
go test -count=1 -run 'Test(ReviewedGroupReplacement|GroupedReplacementDetach|ProofWorkCounts|BatchAssessment)' ./cmd/orreryd
go test -count=1 -run 'Test(StartupProofRecoveryHonorsPause|ProofReservationFences|StageRunAuthorities)' ./internal/store
go test -count=1 -run 'Test(GoTimeout|GoAborted|GoBuildFailure|GoNestedTimeout)' ./scripts/proofproject
go test -count=1 -run 'Test(Replacement|RecoveryNoUnresolvedOwner|BatchAssessment|DiscoveryFailure|CommandFailureContext)' ./internal/enginehost
```

Project recipes execute from the candidate tree. A controller update alone does not replace a pinned
checkout's test launcher or reader. An existing Change must take the updated project code through its
normal integration path to use those changes. No old observation gains a passing verdict from the update.

Gnomon ran `just cover` on an isolated snapshot of `b122a8680` in 474 seconds including setup.
With GOMAXPROCS 12 and four slots on each axis, the coverage floor passed at 86.6% against 80%.
The controller took 248.753 seconds, enginehost 179.674 and store 75.273.
The CLI and controller exceeded twice the advisory CPU baselines. The measurements above predate
the supervisor lifetime lock, scratch cleanup and final review corrections.

## Review and release deltas

Fable’s independent reviews identified the cancellation failures, an unexecutable replacement choice,
loss of valid sibling verdicts and refused progress, premature peer reuse, repeated errors across
reservations, misleading command excerpts, aborted binaries and the lifetime of a cluster after its
supervisor dies. A follow-up review found no blocker. The final diagnostic regressions preserve
both ends of a long failed check and identify missing previews without expanding the artifact read budget.

The post-review gate at `ace671ed7` selected 82 Go packages since `f2e44e5db`. The race run passed
with four package and four test slots and automatic tmpfs selection. The controller took 314.141 seconds,
enginehost 230.476 and store 102.265. All 49 PostgreSQL checks, the launcher checks and the private
delivery unit proof passed. The last script check failed because its test checkout had an empty scratch
helper. Copying the actual helper fixed all cases, including selection on a change to that helper alone.
The final text-only diagnostic changes passed the affected race tests and package lint separately.
No single post-review invocation supplied all of this evidence.

## When the verifier cannot name the assertion

The first provider task passed its writer gate at `19ffd0d94`. The controller started nine
identification steps for the same task slot before the pause. Each prompt was 10,225 bytes.
The verifier was being asked to identify a test before measurement. It raised doubts about
unobserved output and partial coverage of R14. The controller treated a returned doubt like
an unavailable service and asked again on the next wake.

Run `just journeys witness-retry` in the development shell. Against `4e90ecfdc` the planner
missed the question and the same identification started again before a planner retry.
At `e7928b969` all 12 checks passed. The question survived a controller and node restart.
The planner requested a new attempt. The first identification blocked credit, the second
included a nonblocking note, and the same implementation reached private publication and
combined fulfillment.

The isolated run used one Director, three planner starts (including the interrupted planner),
one implementer and ten verifier starts. Only two of those ten identified the task assertion.
The other eight covered the baseline, gate assessments, evidence selection, command review and
integrated review. The run took 24.08 seconds and sent 286,098 prompt bytes across all roles.
Timing and bytes describe this run with scripted model replies. The regression checks the
order, counts and outcome independently of machine speed.

## Where the next ten minutes went

On 20 December, Pacific time, the provider Change resumed at 16:26:36 on
`4907dff2e`. The writer started at 16:37:28. The controller spent about
47 seconds getting the witness question to planning, 4m40s in the planner
and 5m22s establishing the two baselines in sequence. Four first-pass
Warden approvals took 18 seconds inside that interval. Adding them to the
interval would count the same time twice.

Haiku took 9m39s to hand off. Its ten commands spent 91 seconds awaiting
launch and 47 seconds executing. Warden took 53 seconds across those
commands. There were 58 model requests taking 416 seconds in aggregate.
Requests and commands can overlap. Through the first gate dispatch, 18
Warden decisions covered 22 requests in 94 seconds, including three
local placement requirements. None was deferred or denied.

The next gate on `c502c210e` spent about two minutes discovering work.
Verifier step `14ccabfe` ran from 16:49:15 for 333 seconds. Opus received
39,444 prompt bytes for 62 decisions. It made 33 model requests, used the
shell 24 times and queried proof records 20 times. Its final request alone
took 102 seconds. The answer used 28,491 bytes, roughly half explaining
35 exclusions. The first Go grant came at 16:55:39. Go then took 539 seconds.

All 62 rows had an empty list of eligible observations. The verifier could
see past work in history, but its three proposed citations could not be
applied. The two earlier selections had proposed 16 and 20 respectively.
These are proposed citations, not 39 missed physical runs. A valid comparison
still requires live authority, compatible measurements and a positive
judgment about the actual edit. The next gate reported real lint and
Android failures.

### Regression checks

The blocked-verifier test uses the same distribution of work. Before the
change, none of the 27 mandatory selections or six scheduler offers reached
the barrier. Now all six groups reach it while the verifier is blocked on
35 exclusions. When every exclusion is doubtful, one focused batch follows
the initial batch. The previous implementation needed 36 calls. A remaining
doubt earns no credit. These are counts at the scheduler and verifier
boundaries, independent of how long live admission or inference takes.

The reservation probe counted two discovery calls for one immediate task
gate or baseline. It now counts one. In a mixed gate only the immediate
offer shares the inventory. After judgment, upon a fresh request and at
launch the resolver still measures again. Authorization can still be
withdrawn between inventory and reservation.

The live gate at `1d403053d` repeated the pattern on the old controller.
Selection step `9a092379` took 393 seconds for the same prompt size and
returned 35,274 bytes. The writer reported one failed test out of 3,396.
The 466-byte Gradle stderr gave the count. The 267,900-byte stdout in
observation `1ac8eb53`, artifact `000011-stdout`, named
`HostsDroidOfflineRowsTest.aConversationRowOnAnOfflineHostDrawsOfflineAndTheLastHeardLine`
and its failed glyph colour assertion. The project reporter
now includes a failing witness and location in the member reason without
expanding the engine's read budget or changing the exit result.

### Reproduction in the development shell

Run these in a clean worktree with PostgreSQL fixtures. The model responses
are scripted. The real-reporter test edits Go source inside a selected package
and checks that the prompt identifies the edit even when the selection
remains comparable.

```sh
go test -count=1 -run 'Test(MandatoryGroup|ReaderReassessment|OrdinaryReservation|MixedGateReservation|IndependentPrior|MeasuredWriter|RevisionAssessment|WriterCommandSeries)' ./internal/enginehost
go test -count=1 -run 'Test(WriterCandidate|WriterPrior|ProductionParallelBaselines)' ./cmd/orreryd
go test -count=1 -run 'Test(MemberCommandSeries|Series)' ./internal/grants
go test -count=1 -run TestAndroidFailedWitness ./scripts/proofproject
scripts/test-journeys all
```

Five consecutive writer candidates can share one physical run when the
verifier establishes coverage each time. Reversing the order of two final
judgments, retiring a producer or intermediate citation and interrupting a
round before measurement exercise the cases where the old pass is unsafe.
A second fixture overlaps two baseline captures and judgments during a
change of approach. Both serial and parallel paths keep their receipts over
a pause and start the writer once after resume.

One Warden decision covered three exact commands with three separate grants
in the broker fixture. A fourth required review. The command service ran two
different shell commands under one ruling. Series are optional and require
the writer to propose the actual argv and common estimates.

The CLI Journey used 68 discovery calls, down from 71, with the same 11
recipe runs. The restricted reviewer Journey now requires the planner and
Director to identify the same single failed start. The second launch became
obsolete when failure to start went directly to planning.

The combined delivery Journey twice timed out after 240 seconds. The first
Change had shipped. Shipper still treated the second Change's retained
dependency list as an active hold. The controller already checks the
predecessors before leaving the held phase. Checking the phase at shipping
preserves the dependency record and let the unchanged 16 assertions pass
in 24.08 seconds in isolation.

The integrated run at `52fd4f1e7` passed all 48 Journeys and eight controls
in 148.455 seconds. The combined case took 42.48 seconds in that concurrent
run. Follow-up prompt tests cover a second judgment on pending claims,
binding a source preview to its manifest pair and identifying a single
changed Go path in the measured inventory.

### Final review of selection and citation timing

On the required first measurement with two fully measured compatible
members, the production controller fixture now counts zero selection starts,
one physical launch and one assessment with two verdicts. A second binding
with an eligible prior still takes a selection turn. The sampling fixture
offers prior observations to both members and checks both decisions. An
independent request or unscoped doubt requires two new launches. A cost
caveat alone permits one. A refusal still leaves its own claim unresolved.

The first inventory write orders registrations. It cannot freeze a reuse
decision while the model is considering it. A delayed failure during
selection reproduced two physical launches where three were needed. Recheck
the committed reviews through settlement. If that failure arrives after
settlement, the same test requires the two launches and preserves the receipt.
A saved selection whose producer disappears before settlement gets a new
decision on resume. An unreadable historical registration prevents offering
a prior and is logged. Validation of a citation still requires integrity.

Reproduce these cases alongside the commands above.

```sh
go test -count=1 -run 'Test(ReleaseSourceWork|ReleaseEvidenceProtocolSkew|ReviewedGroupSamplePolicy|ProofWorkCounts|WriterPrior|BatchAssessment)' ./cmd/orreryd
go test -count=1 -run TestWriterRegistrationIntegrity ./internal/store
go test -count=1 -run TestWriterPriorFenceInDecision ./internal/enginehost
```

A subsequent selection on the old controller (step `bcb2c58f`, candidate
`9814a08`) took 691 seconds from 17:41:15 to 17:52:46 Pacific. The 42
Opus 5.5 requests accounted for 373 seconds in aggregate. A gap of exactly
300 seconds between requests coincided with a reported field-by-field
comparison of 62 pairs of manifests. The last request took 113 seconds.
All 62 prior lists were empty. The response proposed 35 exclusions, 17
reuses and 10 executions. Cache reads totaled 5,296,076 tokens across
requests, including repeated context. Caching still left the comparison
and response generation on the critical path. These are pre-release timings.

### Package verification

A Nix build on Vermissian with six build cores failed with PostgreSQL
SQLSTATE 53300. Go's package concurrency flag left tests inside each
package competing for the same 400-client disposable cluster. The package
now shares the launcher's connection calculation. Its tests cover four
slots on a small builder and sixteen on a 64-core builder. Gnomon's
eight-core build at `2fdaf2f29` passed the controller package in 91.229
seconds and all 49 Python tests. The limit estimates demand and cannot
guarantee capacity for tests opening more stores.

Concurrent runs of the race suite on Vermissian hit the 480-second
controller deadline. With packaging on Gnomon, the full race run on
Vermissian at that revision passed 151 packages with four package slots
and four test slots. The controller took 409.625 seconds, enginehost
218.286 and store 129.632. The CLI, controller and Journeys project
exceeded their advisory CPU baselines. Host load and cache state differed.

### Provider command reviews and interrupted repairs

On v0.87.7 the writer at `9814a08d3` returned an unchanged candidate. Step
`2ba5dda0` took 176 seconds to select work from 62 items with 27 eligible
prior observations. The stage carried 24 forward. The three Go decisions
carried a blocking uncertainty about an earlier timeout and shared a fresh
331-second execution. This comparison covers one selection on each version.

The next failure was at a different boundary. The wrapper completed, the
inner command exited 1 and the named pre-fix test reported the missing
`provider_check` field. Verifiers `58052a60` and `34f69a4d` each reported
two successes. Four host calls (886 through 889) returned the same
unavailable-service error for one receiver. The engine lacked a decision
to replay. The [review protocol](../../proof-records.md#staged-witness-review)
now separates the measured execution and the verifier's judgment.

Reproduce in the dev shell with these [Journeys](../../journeys.md).

* `just journeys witness-command` checks the schema offered to the verifier.
* `just journeys witness-correction` injects the two successes. The first
  response must be corrected within that verifier session. Each case uses
  one planner, one implementer, nine verifier starts and nine recipe runs.
  Both reach one private publication and combined fulfillment.
* `just journeys witness-omitted` supplies an empty Go TestMain. Before
  repair, the writer saw the missing test, but processing its stop after
  resume paused the Change again. The isolated case hit its four-minute
  guard. The public Change read in a separate reproduction showed T1
  open and paused after resume. Now the replacement writer must receive
  that diagnosis, with two verifier starts in total and no publication.

These are small fixtures. The provider Plan also combines prerequisites,
new tests and existing passing controls in single captures. If a decoder
exits first there is no named test result. If the existing controls pass
on the base they cannot serve as failing witnesses. The planner should
keep those checks and identify a discriminating measurement separately.
`TestClaimGapNamesMissingOrMixedResult` checks how the reader distinguishes
missing, passing, skipped and duplicate results. A full provider delivery
with real fleet installations lies outside these fixtures.

A repeat of the omitted-test case caught another interruption window.
The replacement could receive the previous writer's original “done”
summary without the failed check that sent it back to work.
`TestInterruptedWriterReceivesLastGateDiagnosis` reproduces both forms
of the interrupted row. `TestPreviousAttemptGateAcrossInterruptions`
covers a subsequent interruption before a new gate. The latest passing
gate supersedes a failure. After this repair three consecutive restarts
passed in 9.58, 10.04 and 10.48 seconds.

Further Journey candidates from the independent challenge are a skip
hidden in a helper, identical test names in different packages, and a
negative verdict crossing a target update. Each needs to distinguish the
exact evidence the next participant can use from what requires a new
measurement. These cases remain open.

On the next live attempt, verifier `29fcb007` got the execution and
assertion right but combined several excerpts with slashes in `observed`.
Call 1022 on v0.87.7 reported an unavailable service. The linked report
contained each excerpt separately. The verifier now receives the exact
quote requirement up front. `TestCommandReviewDisagreement` checks that
a joined quote leaves the assertion missing with an actionable reason.

### Attempts 8 and 9 on v0.87.8

Both attempts returned the same candidate, `9814a08d3`. The verifier
described the invocation with `-count=1` in the second generated assertion.
The authorized conclusion required named test outcomes. There was no
declared output literal. Scanning the generated prose for additional
`name=value` tokens rejected the identification before command review.
`TestClaimSeparatesInvocationFromDeclaredOutput` reproduces the rejection.
`witness-command` and `witness-correction` now include the invocation flag
in the verifier's assertion and still require exact red and green results.
An inconsistent declaration in the evidence conclusion goes back to
planning before capture with the conflicting token. The reviewed project
expectation still binds the witness independently.

On 20 December from 21:40:49 to 21:41:59 Pacific the controller logged
11 proof-link writes taking 4.33–4.54 seconds each, each with 21
reservation reads and 21 evidence run reads. Inbox operations waited
13–17 seconds. The ten-second discovery cleanup for step `bd2bd9d4`
could not enqueue its worktree removals. The connection error came from
the writer admission queue. General writes need the proof lock too.
No database disconnection is required to explain these timeouts.

A strict application was repeatedly resolved through the request,
decision, result and linked review. Run `TestProofApplicationOncePerWrite`
in `internal/store` to count evidence reads and check revocation on a
subsequent read. The same write used 12 reads before and 2 after.
For a timing comparison, add 10,000 unique verified source inputs to
both manifests in `resolvedDefinitions` before digesting, then measure
only the authorized append in `TestProofApplicability/historical_source`
on PostgreSQL. Three runs on Vermissian gave median elapsed times of
76.8 ms and 57.8 ms, with 160 and 75 observed statements respectively.
The fixture lacks the full live history and concurrent load. Confirm the
remaining lock duration and inbox waits during the next large gate.

The independent `witness-gate-doubt` Journey recorded a release review
after a task verifier attached an explicit uncertainty to a success.
The repaired path must deliver the doubt to the same writer, with no
new verifier prompt after the doubt, no task credit and no publication.
A later live split created T7 and T8. A T7 reviewer expected the isolated
test on the bare base. The assessment prompt now puts the stage distinction
before the evidence request. The verifier still decides applicability.
