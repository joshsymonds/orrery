# A private delivery in five prompts

19 December 2026 · [Caller inventory](../2026-12-18/ordinary-delivery.md) · [Plan](../../plans/readiness.md) · [Replacement decision](../../decisions/0010-delivery-replacement.md)

The disposable PostgreSQL controller published the greeting once and the Director judged the combined result in the original conversation. The CLI in a fresh clone printed `hello`. The owner accepted the agreement and Plan through the normal client. There was no live Change, provider call, fleet update or production release.

## Reviewed comparison

At `8655710bf` all six [private runs](private-runs.csv) passed on Vermissian. These rows compare two **different agreements** on the same greeting. The private policy commissions one integrated, independent reviewer and explicit Director assessments. The control commissions five specialist reviewers and separate proof judgments. The scripted cases can establish who was asked, what they saw and what the controller did with their answers. They cannot establish that one real reviewer finds everything five would catch.

| Measured in one run | Existing agreement | Private agreement |
|---|---:|---:|
| Model starts / prompts | 51 / 61 | 4 / 5 |
| Prompt bytes | 511,308 | 86,661 |
| Participant commands / output bytes | 169 / 334,029 | 62 / 132,414 |
| Of those, Director commands / output bytes | 9 / 13,738 | 29 / 84,572 |
| Go test commands / proof executions | 17 / 11 | 9 / 4 |
| Recipe discoveries | 63 | 24 |
| Elapsed seconds | 22.67 | 11.76 |

The private prompts were 48 bytes for the opening, 57,798 for planning, 5,194 for implementation, 22,879 for review and 742 for the Director’s return. The small final prompt understates the work. The Director received two questions and one settlement page totaling 38,192 bytes inside the tool output and answered both questions. When the two questions arrive together, the same obligations require one fewer read. Each page is counted once within the Director total, itself part of participant output. Command arguments and provider context are outside these counts.

On restart, the replacement review cost another 22,879 prompt bytes. The refusal and skip cases each stopped before publication. The already-passing case spent 117,079 prompt bytes across the Director and two planner starts. Together the two planning decisions exceed the prompt volume of the whole successful delivery. No writer started. No case estimates provider pricing or caching.

### What the recovery tests found

* A committed judgment or replacement Director could leave the collector waiting forever. The controller now withdraws stale questions and stops dispatching work for that combination. A temporary failed read leaves a valid question open. The next refresh checks again.
* The [handoff test](../../../cmd/orreryd/prooffulfillment_ordinary_test.go) records one launch before replacement and two under the new Director. The earlier unanswered reservation remains attached to the former principal. The successor cannot take it over. Another collection pass asks no question and launches nothing. Interrupting a turn with the **same** principal can reuse both measurements.
* A consumed question or settlement could disappear if the session ended its turn before judgment. The [store tests](../../../internal/store/deliveryordinary_test.go) found zero wakes in both cases. The controller now restores one wake for each distinct evidence snapshot. They also cover a reopened database. The turn-end hook itself has no durable queue or boot reconciliation. An interrupted hook or a second lost wake with unchanged evidence can still leave work waiting. Pane sessions lack this turn-end signal.

The last two corrections at `587a7ff26` cover stale dispatch and transient reads after the paired run. Before rollout, exercise delayed and lost acknowledgments, check the attention query on a large store and measure whether a slow wake write under the desk lock blocks another contract. The byte measurements describe the scripted processes. They do not count provider calls or controller requests that never reach a participant.

## First paired run

On Vermissian at `2056eae4540c121092e8654bdb82de1f68568fa6`, both cases passed 25 checks. Each row below compares a single private run. Timing includes setup and teardown and excludes the parent build.

| Observed work | Existing agreement | Private agreement |
|---|---:|---:|
| Model processes | 51 | 4 |
| Prompts | 61 | 5 |
| Prompt bytes | 507,795 | 93,032 |
| Participant commands | 169 | 62 |
| Recipe discoveries | 63 | 24 |
| Proof runs | 11 | 4 |
| Actual Go test commands | 17 | 9 |
| Mandatory package gates | 1 | 1 |
| Publish commands | 1 | 1 |
| Publication checks | 2 | 2 |
| Warden rulings | 0 | 0 |
| Additional owner interventions | 0 | 0 |
| Elapsed seconds | 23.21 | 11.65 |

The red run on the original route reached fulfillment and failed the named decision sequence. Removing the intermediate planner call initially exposed a request for missing Task proof. A later rehearsal reached publication and stalled when the collector waited for answers from the Director while attention waited for collection. A previous counter accepted any reviewed Go invocation as a recipe. Negative cases now exercise wrong argv, argument boundaries and the wrong command environment.

The [private agreement](../../../internal/journeys/director/ordinary.go) explicitly commissions an integrated reviewer. It disables the five separate defaults for this case. The [pinned policy](../../../internal/journeys/project/ordinary.go) commissions release and fulfillment checks and claims. The package gate is mandatory. An unbound command gate of the only Task with no dependent reviewer is owned by integration when the same gate must run there. Separate proof bindings still take precedence. The old agreement and reviewer roster remain the control. This changes the policy under evaluation. It does not establish that a single reviewer can replace every reviewer in another project.

## What the controller asked for

1. In the owner conversation the Director proposed the agreement. The client accepted it. Acceptance started work without another Director prompt.
2. A fresh planner chose the writer, Task, gates and reproduction. Successful integration closed the Plan from its persisted selection. An incomplete batch or missing receipt needs a recovery decision.
3. The controller measured the failing named test before assignment. The engineer read that receipt, verified the worktree base and committed the fix and CLI example. The controller ran the candidate check and kept its output.
4. Integration ran the mandatory package gate and replayed the new tests against the old implementation. The independent verifier inspected the actual diff, destination, receipts and scoped proof records, then returned separate judgments. Publication remained subject to release authority and postconditions.
5. The original Director read the post-publication measurements, judged each and reread the delivery before fulfillment. The owner projection had to show closure and the final reply. A later run at `720a29eca` added assertions for the transcript and for the destination revisions before this final turn.

### What still repeats

The nine Go invocations comprise three direct captures (baseline, candidate, and the candidate tests over the baseline), one package gate, four recipe executions and one independent checkout test. The recipe executions cover the named member and accepted claim at two different boundaries. The counts overlap. A proof run and the Go test it starts are two views of the same work. The 24 discoveries are still real work. Preserve freshness and authority on both sides of a judgment before changing them.

The scripted participants have no token bill or provider cache. Prompt bytes exclude tool results, including the Director's individual assessment pages. A tool may require another inference in a real harness. The figures give no estimate of cache hits, billed inference or review quality. The planner and integrated review account for most of the remaining prompt bytes.

## Main moves during review

This section records the experiment at `baa6912ba`. The [next comparison](readiness.md) moves merge checks into the controller, waits for the Director conversation to settle and adds the project specialist.

The [moving-target Journeys](../../../internal/journeys/suite/ordinary_move_test.go) push a neighboring commit to private main from another clone after the first reviewer has inspected its evidence and before its answer reaches the controller. The original approval still describes the original commit. The publication barrier detects the push. The private release reviewer used to reject the new candidate simply because its head differed from the integration commit. It now checks the selection, preparation, attempt, generation and the single successful integrator round before and after review.

| Work observed on Vermissian | Stable | Clean merge | Failed merge |
|---|---:|---:|---:|
| Model starts / prompts | 4 / 5 | 6 / 7 | 5 / 6 |
| Planner / writer | 1 / 1 | 1 / 1 | 1 / 1 |
| Integrator / independent reviewer | 0 / 1 | 1 / 2 | 1 / 1 |
| Package gates / recipe runs | 1 / 4 | 2 / 6 | 2 / 2 |
| Discoveries | 24 | 34 | 10 |
| Go test invocations including gates and recipes | 9 | 12 | 7 |
| Publications / publication checks | 1 / 2 | 1 / 2 | 0 / 0 |

A clean merge pays for the combined package check and two fresh release measurements. The second reviewer checks the neighboring file, the contribution against the new destination and two new observations. Planning, writing and the three direct test-first captures each survive the move. The release path repeats ten discovery calls. That is observed overhead. The experiment does not establish that each call is necessary. Only the reviewed merge reaches the private destination. A fresh clone runs the result.

The failure case adds a neighboring test that still expects the old greeting. The merge is clean in Git and fails in Go. The Change stops, the neighboring commit stays on main, and neither publication nor fulfillment occurs. The case ends when the Director receives the reason. Repair, repeated movement, a retry in a new release attempt and two independently orchestrated Changes remain open.

The first failure measurement could end too soon. A 206-byte phase notice woke the Director before the 599-byte explanation. Reading command metrics exposed the extra turn during teardown. The private controller now skips the bare phase prompt when it finds the detailed notice written for this release stop. It uses the tell sequence, timestamp, park class, audience and reason already read by the attention pass. The owner’s notifications are independent. The default controller still delivers both prompts.

A [PostgreSQL regression](../../../internal/planner/deliveryevents_test.go) reproduces a second failure. A discarded prompt lost its session mark after the tell was recorded as delivered. The private controller now checks the current steerer’s mark for that exact notice while the release remains stopped. The test queues a real prompt, discards it before it starts and observes exactly one replacement across two passes. A separate assertion claims the pending planner turn after the handoff. The five model starts in the failure case are **through handoff only**. Subsequent recovery work would add to that count.

**What the earlier check proved.** The scripted reviewer requires an observed successful command between the merge and the claimed result. The observer checks the assigned worktree, process, arguments, time limit, exit, environment and admission separately from the integrator’s account. The negative tests remove the command, move it before the merge, change the worktree, attempt, head or arguments, or report failure under a passing claim. That revision lacked a durable, independently authenticated receipt binding an integrator’s declared checks to this commit. The private brief says who made the claim. The original integration’s gate cannot certify the merge.

**Orrery policy.** A [separate test](../../../cmd/orreryd/proofrelease_policy_test.go) loads the project and its actual test parsimony role. The specialist still receives a separate assignment with fixture gate output and the required prohibitions. The same duty appears in integrated review without that output. This exposes a potential duplicate review. The greeting cases have no such specialist and do not exercise Orrery’s multi-stage proof policy or deployment. Reconcile the duties and their evidence before using this path for self-development.

At `baa6912ba`, the [three paired reports](target-runs.csv) recorded 86,443, 130,905 and 107,516 prompt bytes respectively. The extra prompts for a clean merge split into 21,212 bytes for integration and 23,250 for the fresh review. Elapsed times were 12.37, 13.70 and 10.03 seconds on this run. Times and byte counts are observations. The work counts and outcomes above are assertions. After adding discarded-prompt recovery and matching the assigned worktree, the two moving cases at `fd079a314` passed 25 and 24 checks. They retained the same work counts. The measured prompt volumes varied to 131,311 and 107,734 bytes.

## Reproduce

Run these cases from the development environment on a host that supports the isolated Journeys world. They build the real programs and use private Git and PostgreSQL. The commands print a fresh report directory. Reports retain timing, event identities, byte counts and verdicts. Raw prompts and command outputs stay in the world.

```sh
scripts/test-journeys case delivery-proposal
scripts/test-journeys case ordinary-delivery
scripts/test-journeys case ordinary-refusal
scripts/test-journeys case ordinary-skip
scripts/test-journeys case ordinary-satisfied
scripts/test-journeys case ordinary-restart
scripts/test-journeys prove private-delivery
```

The [counterexample](../../../internal/journeys/suite/ordinary_refusal_test.go) turns the CLI example into an unused function. The package and named test pass. The reviewer must find the missing executable example. The owner must see the Change stop without publication or fulfillment. The case ends at that handoff. It does not establish automatic repair.

The skip case challenges a planner's reason for omitting a selectable check. The reviewer sees the same diff used for the agreement and must stop publication. The already-satisfied case starts with a passing named test. The planner must see the unexpected result before an engineer starts. Both cases end at the handoff.

The restart case interrupts an in-flight review after capture. The new controller has to recover both claims together. It needs a fresh verifier decision and two discovery calls to reestablish the bindings. The four recipe executions, nine Go commands, package gate and publication counts must stay the same. This covers one interruption point. An uncertain start or a lost verdict after review still needs its own exercise.

The final command runs the tagged private checks and both moving-target cases. For a single run, use `scripts/test-journeys case ordinary-move` or `scripts/test-journeys case ordinary-move-failure`. Use `scripts/test-journeys prove private-delivery-units` for only the tagged checks. The ordinary cases require both a specially built controller and the private environment setting. The comparison uses the existing controller. Keep the private world isolated from live work.

The [process and tool expectations](../../../internal/journeys/suite/ordinary_budget_test.go) are specific to a scripted change with a stable target. A real recovery may require new decisions. Before any cutover, challenge repeated movement of the destination, changed permissions and concurrent deliveries. Test held-out defects and the actual repository's mandatory policy. Preserve the old revision, active work, history and rollback.
