# Retained work on a moving base

21 December 2026 · [B2](../../plans/delivery-rebuild.md) · [Decision 0013](../../decisions/0013-demonstrated-behavior.md)

The active writer keeps its checkout. The controller reconciles the base at handoff. A sibling landing and a push to main exercise different paths. Neither permits a stale observation to establish the behavior of a new combination.

## What failed first

* At `e3aa77beb` and `e953e8dc6`, cutting an add or move could leave a detached HEAD, a recorded base different from the checkout, or a previous failing observation attached to the new base. A move back to an ancestor could also bring work the Change had stopped using. `5a361ab10` finishes attachment, checks ancestry and invalidates old links when the base changes.
* Fable asked what happens if the candidate disappears between the Git move and the database write. At `7339fccab`, returning to the stored base silently kept the withdrawn candidate. Moving to a different sibling reintroduced it through a merge. `1cb7b520f` records a base ref for each task branch before moving the checkout. The next pass reads the newest base that HEAD holds. The refusal preserves the earlier task edits and identifies the incompatible revisions. A writer is told how to request help before running more checks.
* At `4e2a14b41`, accepting another Task between advancing the Change branch and recording the end of `take_main` changed the proof inputs. The new registration conflicted with the frozen one. The controller could neither complete nor go back. Recovery now checks the recorded identity and reads the dispositions under current authority. The input digest alone may differ. Seven negative controls at `7578468a7` show why matching only the request and merge was insufficient for the lookup. This reproduced a lookup mismatch. It did not demonstrate an unauthorized advancement.
* The drive and read counters at `1eae01d11` and `98dc7c3d6` caught a second preparation of the old proof and two reads of the agreement. `b06024b5a` and `bc949802c` use the service's inspection path and pass the already checked inputs and bindings into recovery. The test counts one assembly of the composition snapshot. The store still checks live authority.
* At `a3a47aea4`, a refused proof after Git moved could leave an open run with no planner signal. The failed drive counted as activity. It also prevented a pending signal from reaching the planner. A failed proof with unchanged inputs could even end the run claiming the branch had not moved. `ab1fc8915` preserves the open run, reports one refusal per request and attempt, and lets the planner take a turn. A later pass can settle it if the proof holds. Pending judgment, a concurrent state change and a service outage are controls.

## What the Journeys observe

* **Sibling.** The weekly writer commits while accounting is still in flight. Its checkout stays stable across accounting's integration. The next writer sees the selected base, a merge including the kept work and a failing observation there. Review must cite the new evidence. With overlapping changes the first move fails. The saved ref still names the retained work. Clearing the conflict costs a writer and two more rulings.
* **Upstream.** A private clone pushes main while the writer holds two uncommitted edits. The owner asks the Director to take main. The writer must keep its original HEAD, status and diff. The gated candidate must join the incoming commit and the writer's commit in that order. The conflict variant checks all three Git index stages before resolving the line, keeping the extracted constant and corrected value. The reviewer reads the resulting code and test. The release must publish the reviewed revision and the Director must judge the combined result.
* **Restart.** A private Git reference-transaction hook holds the Git caller after the ref changes. The clean case interrupts the take of main. In the conflict case that take finishes first and the controller stops on the advance containing the resolver's merge. The observer reads the new tip and a still-running owner API node at that revision, kills the daemon and starts it again. The same node at attempt zero must pass. Reflogs check the entire sequence on the Change branch, main and publication ref. An early restart and two late target moves, including a failed check, serve as controls.
* **Repeated work.** Taking main and integrating the writer are two different trees. Each gets its own gate and reproduction. In the conflict variant the resolver and final batch check the very same commit. The controller assigns the round its own run ID in `internal/kinds/integrate.go` (`roundChecks`, `roundRun`). The batch then calls `verifyCandidate` under its own ID. This is one additional physical package gate. The test asserts both subjects and counts. B2 changes no gate policy.

## Integrated comparison

Run `scripts/in-devenv -c 'scripts/test-journeys prove delivery-base'` from the root. The command also runs `TestTakeMainRecover`, `TestTakeMainProof` and `TestHandoff` groups alongside the Journey verdict controls. Only the Journeys use the entire private stack. The interruption with a sibling changing proof inputs uses a real repository and PostgreSQL with a controlled stage service. Its identity check compares the whole frozen activation except the input digest. The store test exercises actual registration and inspection. The planner signal test claims a trigger in PostgreSQL without running a live model. No production provider task was run.

The first combined run at `52087ef6e` rejected the two valid zero-based restarts and both sibling actors failed. A focused diagnostic found a missing path when subscribing to the directory of loose Git refs. The observer now subscribes to a stable notification from committed ref transactions and checks ancestry in Git. The cause of the directory's disappearance was not established.

Fable's second review prompted the stronger conflict cut, matching activation rule and focused groups. The upstream checks now require the resolver's policy, schema, commands and result, the grant kind on every capture, and a reproduction on the newly pushed main with the candidate's tests. The original writer receipts stay attached to their own base and commit. The review brief does not include the integrator's explanation.

### Shutdown while the next Planner starts

At `d54ab6011` all six new cases passed. In the existing failed-merge control a real package gate rejected the merge. The Director got the handoff, the neighbor remained published and the candidate stayed private. The daemon then needed a forced exit at the ten-second cleanup deadline. Keeping the fleet node alive longer at `28cba1e11` failed both under load and in isolation. That fixture change was reverted at `c6ba7743d`.

A diagnostic build captured the private daemon's stack locations at the deadline. Shutdown waited for the flow loop, which was waiting in the Planner's `WaitTurns`. The next Planner turn had begun preparing a read-only checkout. The interrupted fingerprint caused `refuseStart` to remove the checkout with cancellation detached. The fleet call was waiting in `awaitResult` for an unanswered request. Remote nodes can still reach the relay during shutdown. This single-node fixture uses the session socket instead. Its server begins shutting down on the signal, so keeping the node process alive alone cannot guarantee a reply. The existing step shutdown signal came after the flow wait and the refusal path did not observe it. A caller going away during normal service should still leave a chance to clean up. Stopping the service itself has to end that wait. The diagnostic instrumentation is absent from the product and the final comparison.

The correction at `e9367b397` gives failed starts an earlier shutdown signal. The refusal path keeps the original failure and permits cleanup when a caller alone leaves. For an already stored start failure, the step end is written independently of host cleanup. Already running steps keep their existing lifetime. The original failed-merge Journey passed all 24 checks and stopped serve, node and daemon gracefully in 176 ms total. Its ten-second guard is unchanged. It proves the outcome at shutdown. The focused tests below force the unanswered host call at a specific point.

Fable reviewed the production shutdown change and found no blocking defect. The review identified a limit to automatic cleanup. A registered checkout left intact after refusal can be recovered on the next sweep. If removal is itself interrupted and the directory loses its `.git` entry while a repository used by an open step still lists it, the sweep reports the ambiguous path and leaves it alone. The correction keeps those safeguards. Cancellation also still needs the store to reconcile outstanding work. This test covers an unanswered host call with a working database.

The four focused shutdown regressions in `77fe81a24` were integrated at `40b20a33e`. Opus initially modeled the wait inside the stop call itself, which could hang even with the fix. The corrected test lets that call return and holds completion until the checkout operation returns. Removing the early signal then reproduced the wait for flow completion. A second negative test blocked during cleanup after recording a failed start. With the fix the four tests passed under the race detector, including caller-only cancellation and sweep recovery. The wiring test uses a direct step start for the pending drive. The full Journey drives the Planner through the public system. The production code compared at `e9367b397` and integrated at `40b20a33e` differs only in a clarification about the sweep.

### Observed work

At `e9367b397` all nine Journeys passed with 240 assertions. The comparison ran up to three cases concurrently. Times include setup and teardown. Model starts are scripted processes. The role columns give Director, Planner including Orchestrator decisions, Engineer, Integrator and Verifier. Commands count tool starts by those peers. Go tests count observed processes including the clean checkout. Package gates are included in that count. Recipe discovery is separate. The tests enforce the work budget for each case. Time and prompt bytes are measurements.

| Journey | D/P/E/I/V | Starts | Prompts | Commands | Go tests | Gates | Discoveries | Prompt bytes | Seconds |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| `delivery-detour-restart` | 1/2/5/0/1 | 9 | 10 | 98 | 31 | 10 | 20 | 104,999 | 47.5 |
| `delivery-sibling` | 1/3/6/0/1 | 11 | 12 | 106 | 32 | 10 | 20 | 133,941 | 41.47 |
| `delivery-sibling-conflict` | 1/5/7/0/1 | 14 | 15 | 114 | 32 | 10 | 20 | 186,893 | 52.29 |
| `delivery-upstream` | 1/1/1/0/1 | 4 | 7 | 66 | 11 | 2 | 20 | 48,936 | 33.64 |
| `delivery-upstream-conflict` | 1/1/1/1/1 | 5 | 8 | 74 | 12 | 3 | 20 | 57,913 | 34.75 |
| `delivery-upstream-conflict-restart` | 1/1/1/1/1 | 5 | 8 | 74 | 12 | 3 | 20 | 57,913 | 33.81 |
| `delivery-upstream-restart` | 1/1/1/0/1 | 4 | 7 | 66 | 11 | 2 | 20 | 48,936 | 24.37 |
| `ordinary-move` | 1/1/1/1/2 | 6 | 7 | 91 | 12 | 2 | 28 | 72,059 | 33.87 |
| `ordinary-move-failure` | 1/1/1/1/1 | 5 | 6 | 43 | 7 | 2 | 8 | 54,458 | 22.44 |

For both upstream comparisons the restart adds zero model starts, prompts, peer commands, test processes, gates or recipe discoveries. Each scenario has one accepted start. The upstream cases also include the scripted request to take main. No Warden model starts were observed. The admission checks still inspect the grants.

One Director read can vary when two assessment requests arrive on the same page. The early restart case used 98 commands here and 99 in the previous comparison. Its verdict counts the actual responses and subtracts one read only for a paired page. This is independent of whether a model process had to start.

The sibling cases use a five-Task project. Each Task has a package gate and the fixture observes five more gates during integration. Both sibling variants count eleven overlay captures, including a fresh weekly observation after the move. The earlier detour restart needs ten. In the late-move success case a fresh review on the merged revision adds two recipe runs. The failure case stops before those runs or publication.

### Limits and focused checks

* Earlier checkouts without the new base ref rely on their recorded base. The tested Git cuts establish recovery at the named boundaries. They do not simulate a process dying halfway through writing an index or updating files.
* A refused proof after Git advanced remains open. The Planner gets one signal for the request and attempt, even if the reason later changes. After proof restoration a subsequent pass is needed. This work adds no retry timer. An inspection service error is logged and gives no credit.
* These are scripted decisions with real effects inside disposable worlds. The tests say nothing about a live model's choice of recovery or the latency of a production fleet. The provider trial remains paused. The repository-wide release checks and deployment are tracked under D1.

The following focused commands complement the nine cases. Use the development shell from the repository root. These groups were exercised during implementation. The first command in the comparison above selects the integrated regression checks.

```sh
go test -race -timeout=2m -p=1 -parallel=2 -count=1 -run '^Test(RefusedStart|FailedStartStopsHostWorkWhenStartsEnd|ShutdownEndsTheCleanupOfARefusedStart)' ./internal/enginehost ./cmd/orreryd
go test -timeout=2m -p=1 -parallel=2 -count=1 -run '^Test(StepWorktree|StepsCloseWithGate|StepEndStops|StepRefusedAfterClose|StepsStartCanceled|ShutdownKeepsLiveClientsGrant|StepDoneGateClose|PassMakesNoHostCallShutdownEndsDrives)' ./internal/enginehost ./cmd/orreryd
go test -p=1 -parallel=2 -count=1 -run '^Test(Handoff|TaskLadderCarry|TaskBranch|MoveTaskWorktree|AddTaskWorktree|CrashPoint|TaskWhoseAction|StuckBook)' ./internal/build
go test -p=1 -parallel=2 -count=1 -run '^Test(TakeMain|EndTakeMain|Composition|WalkStructural|Stall)' ./internal/interpret
go test -p=1 -parallel=2 -count=1 -run '^Test(TakeMain|EndTakeMain|Composition)' ./internal/store
go test -p=1 -parallel=2 -count=1 -run '^Test(TakeMain|Role.*Release|PlannerPromptCountsOriginPastTheBase)' ./internal/planner
go test -p=1 -parallel=2 -count=1 -run '^Test(Propose|PolicyChecks|ObserveParticipant|Gate|Upstream|DeliveryPaired)' ./internal/journeys/director ./internal/journeys/suite
```

## B3 one-assignment control

Run `scripts/in-devenv -c 'scripts/test-journeys case delivery-paired'`. A single Engineer owns both helpers. The observer tests the released clone with each repair removed in turn, both removed and both present. These are four extra observer runs of `go test -count=1 ./...`. They establish why the pair matters.

| Opening repair | Closing repair | Output | Observer test |
|---|---|---|---|
| absent | absent | `before` | fail |
| absent | present | `beflo` | fail |
| present | absent | `helore` | fail |
| present | present | `hello` | pass |

At `aa889d4ad` the verdict confused the package gate with one of those four observations. The correction at `b72010313` separates their sources and includes a negative control. At `60555d073` the ordinary proposal named only the original file. The paired Director now builds the two-file agreement and proposed Change directly from the typed inputs.

At `6d4f69194` all 28 checks passed. The Director, Planner, Engineer and Verifier each started once. Five prompts, 62 peer commands, 20 discoveries and nine Go test processes (three direct, four recipe, one gate and one checkout) preceded or checked one private publication and combined fulfillment. The four counterfactual observer runs are separate. The run measured 48,145 prompt bytes and 15.22 seconds.

The two-writer experiment still needs to show whether one contribution can wait for the other without blocking unrelated work, and whether a failed combination can be repaired without sending both writers back. This control keeps every existing obligation.
