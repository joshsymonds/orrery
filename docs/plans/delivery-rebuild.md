# Delivery rebuild tracker

21 December 2026 · [Decision 0013](../decisions/0013-demonstrated-behavior.md) · [Delivery history](delivery.md) · [Journeys](../journeys.md) · [Current guarantees](../designs.md)

**Next action · B2** — Reuse the moving-base and restart fixtures. Hold a real writer across a sibling integration, then across an upstream push. Compare the actual checkout, branch and retained edit at the next handoff. Add a conflicting version and an interruption immediately after the ref moves. Preserve both commits, recheck affected proofs and require exactly one effective advance. Keep the provider trial paused. [Recovery and evidence results](../research/2026-12-21/delivery-recovery.md).

## How to hand off work

This file tracks the rebuild. The integration lead owns the table and the next action. Use separate Git worktrees for parallel work and commit the failing test, correction and verification in reviewable increments. Test and release directly outside the live Change workflow. Keep `orrery-0668c87/provider-setup-v3` paused and preserve its work. Use private destinations throughout the experiments.

Replace each status with active, blocked or demonstrated as work proceeds. Include the responsible branch while active. For a blocker, name the unresolved input and the decision that would unlock it. For a demonstrated result, link the integrated commit and a reproducible report under `docs/research/` with the failing control, successful trace, exact command, counts, exceptions and limits. Record review findings and verification there. Update the next action at each handoff. A merged patch alone leaves its row open.

### B2 work in progress

Start at `3623a7922`. Opus owns sibling and upstream Journeys on `work/rebuild-sibling` and `work/rebuild-upstream`, retained edits and conflict recovery on `work/rebuild-checkout` and controller reconciliation on `work/rebuild-advance`. The integration lead owns the private Git interruption, comparison and verification on `work/delivery-rebuild`. Test the real branch update with the controller still owing durable completion. Require one resulting advance and evidence tied to the chosen revision.

The individual sibling and upstream cases now pass. Fable identified a move interrupted before a candidate's withdrawal and insufficient explanations when recovery cannot finish. Opus owns the follow-ups on `work/rebuild-withdraw` and `work/rebuild-notify`. The integrated acceptance run is `scripts/test-journeys prove delivery-base`. The B3 one-assignment control has started independently on `work/rebuild-paired`. No gate policy changes are authorized by the experiment.

## Milestones

| ID | Outcome and decisive check | Depends on | Status and evidence |
|---|---|---|---|
| A1 | An outside observer runs the agreed examples from actual integrated Git revisions. Maintenance-only progress earns zero behaviors. | — | Demonstrated at `344153596` and `4948c90ad` · [report](../research/2026-12-21/delivery-rebuild.md) |
| A2 | The private fixture exercises representative task proof, gates, reviewers and recovery. Prove those paths ran. | — | Demonstrated at `8fc2a00cb` and `495f462aa` · [report](../research/2026-12-21/delivery-rebuild.md) |
| A3 | A deliberately poor Planner exposes the delivery stall. Compare independent and genuinely dependent consumers and record the starting costs. | A1, A2 | Demonstrated at `c50d2404e`. [Original failures](../research/2026-12-21/delivery-rebuild.md) · [14-case comparison](../research/2026-12-21/delivery-recovery.md) |
| B1 | Regression, preservation and measurement can coexist. A new interpretation can reuse a receipt. | A3 | Demonstrated at `c1e210d8c`. [Mixed evidence, reassessment and sampling](../research/2026-12-21/delivery-recovery.md) |
| B2 | Retained work survives a base change, conflict and restart without silently continuing on a stale checkout. | A3 | Active on `work/delivery-rebuild` |
| B3 | One Change lead can resolve a shared failure across Tasks. Two mutually necessary patches can be evaluated together. | A3, B1, B2 | Planned |
| B4 | Independent review detects an interaction and a new defect introduced by its correction. Both findings remain attributable. | A3, B3 | Planned |
| C1 | Fleet interruption, holds, target movement and grouped publication preserve authority and avoid duplicate effects. | B3, B4 | Planned |
| C2 | Combined fulfillment distinguishes a missing observation from a product defect and recovers both. | C1 | Planned |
| D1 | Independent review, cutover and actual deployment are verified on the selected revision. | C2 | Planned |
| D2 | A separately authorized provider trial demonstrates the first useful behavior and accounts for repeated work through shipment. | D1, explicit disposition of paused work | Held |

Dependencies describe when a result can be demonstrated. Start fixtures, negative controls and independent implementation in parallel once their interfaces are agreed.

## A · Show the existing failure

The paused trial snapshot recorded 21 Task IDs, 299 model step starts including 236 evidence judgments, and zero integrations. These are incident observations. They do not count physical runs or establish the cause of every judgment.

The [detour script](../../internal/journeys/suite/detour_test.go) chooses the successful split. The [base fixture](../../internal/journeys/project/project.go) declares two proof stages and two obligations. Orrery declares [16 bindings](../../.orrery/proof-stages.toml) and [69 obligations](../../.orrery/proofs.toml) at the starting revision. Declared obligations and executed work are different quantities. Keep the fast case and add one representative private workload.

Start three worktrees for the observer, policy fixture and adversarial decisions. Agree first on two accepted examples, the identities of a revision and observation, and the external events each worktree produces. Use real PostgreSQL, controller, owner API, fleet, processes, Git and private publication with scripted model responses. Never seed progress. Coordinate faults with observed events.

* **False progress.** Integrate a maintenance repair first. Verify that an intentionally naive observer counting integrations fails the control. Check delivery of the daily report and deduplicated greeting independently.
* **Bad planning.** The first experiment gives daily an unnecessary wait and keeps weekly independent as a control. Also test the original extreme of every consumer waiting unnecessarily. The next recovery brief must expose the stalled behavior and its cause. An unchanged retry or cosmetic split supplies no new evidence. Separately exercise a valid long repair.
* **Independent progress and real dependency.** Hold accounting while the daily report needs only the renderer. Require the working daily example before accounting finishes. Then change the actual code dependency so daily must wait. Verify ancestry and behavior in both cases. Compare one repair with three. Extra repairs must add zero work on unchanged, independent daily observations.

Exit A with a reproducible failing case on the starting controller, passing controls and an explained work trace. If the trial mechanism cannot be reproduced, document the missing condition before claiming an improvement.

At the first integration checkpoint the unnecessary wait and repeated execution are reproducible. The recovery brief does identify the blocked Task, its cause and the failing receipt. The all-consumers variant, cosmetic split and investigation of an intermittent restart stall remain open. The combined run at `7b867adb9` passed ten of twelve cases. Treat both failures as blockers to cutover. The isolated B1 identification fix started in parallel and is verified for its specific receipt path. It does not establish the wider B1 result.

The second checkpoint closes A3. At `c50d2404e` all 14 cases passed. A cosmetic split moved no ref and received no credit. Holding every consumer stranded both examples. The restarted controller advanced without waiting for an unrelated writer. The unchanged return avoided one gate and one capture, while explicit remeasurement took both. Both paths still used 15 model starts. These controls show what a bad choice costs. The shared recovery experiment in B3 must show the lead can act on the information.

## B · Replace the delivery loop

After A, split work across evidence, composition, recovery and independent assessment. Establish the contribution, candidate, observation, blocker and finding identities before parallel edits. Land one complete example through the loop before widening the change.

* **Mixed evidence.** Extend `ordinary-controls` and `witness-command`. Require the named regression to fail then pass, the preservation control to pass twice, and a successful collector to measure 0 then 1. Skip the regression, fail compilation, forge the quote, break the control and leave the value at 0 separately. None earns false credit. Correct a mistaken judgment with zero new executions or writers.
* **Moving base.** Exercise both a sibling landing and a real upstream push with `take_main`. Keep an active writer's checkout stable. At handoff, inspect the next checkout for the selected base and retained edit. Repeat with a conflict and interruption between ref movement and durable completion. Preserve both commits, recheck changed inputs and reconcile one effective advance.
* **Mutual repairs.** First use one assignment for two repairs under existing policy. Separately test two offered patches on a private combined revision. Expect two writers, one physical combined gate for identical eligible inputs and one publication. A bad second patch blocks advancement and produces one recovery decision without a repeat of the first writer. A combined gate cannot discharge an individual gate without a policy decision.
* **Correction regression.** Two green contributions interact badly. The correction fixes finding one and creates finding two. Restart during independent review. Require one settled assessment per candidate and duty, both finding histories, no duplicate captures from the interruption and only the corrected revision published. An old answer cannot close the new finding.

Change one policy dimension at a time. Compare typed evidence and safe resume first, then judgment placement and gate placement separately. Remove superseded coordination only after proving its replacement. Use one production controller.

### B2 starting points

The [detour restart](../../internal/journeys/suite/detour_test.go) interrupts before either writer edits its tree. The [competing push](../../internal/journeys/suite/ordinary_move_test.go) happens during review, after the writer returned. Its failing variant merges cleanly and breaks a test. None of those controls establishes what happens to an active writer with a retained edit or a Git conflict.

Reuse the real checkout and neighbor clone. Observe the writer's initial revision, retained commit, branch movement and first checkout after handoff independently. For the crash case, interrupt the [controller advance](../../internal/interpret/takemain.go) after the real Git effect and before [durable completion](../../internal/store/takemain.go). Check the ref history as well as the recovered owner view. A second effective move, an unaccounted edit or credit borrowed from the obsolete base must fail the Journey.

## C · Exercise the whole delivery

* **Interrupted execution.** Lose communication before launch and after a real effect. Require one effective operation, no blind replay, an honored hold and an unaffected neighbor completing authorized work.
* **Grouped release.** Extend `commission-grouped` and `commission-overlap`. Two good Changes fail together. Isolate the safe contribution, preserve a concurrent push, recheck changed interactions and prevent cross-Change authority reuse. Interrupt after the remote accepts publication. Prove one effective push and tag.
* **Fulfillment correction.** Take a required destination offline, then reconnect it. A queued update cannot prove a running build. Recover a missing observation without another publication. Separately break one behavior after release, ship a correction and judge the combination again. Refuse stale citations when the other behavior's inputs changed.

## Measurement and cutover

Compare the same fixtures before and after. Count model starts by role, prompts, judgments, discoveries, captures, physical gates and commands, Warden decisions, owner interventions and release effects. Explain each repeat. Assert exact counts for deterministic paths and fail unexpected work. Keep clock time, queue time, CPU and prompt bytes separate from correctness. No production retry quotas. Scripted participants prove execution. Use held-out defects and matched [decision probes](../research/2026-12-21/detour/README.md) to evaluate model choices separately.

Give Fable the integrated diff, baseline and negative controls before merging. Resolve and verify findings. Record remaining risks and material policy decisions. Run applicable mandatory checks, inventory affected active work, preserve holds and useful commits, then release the reviewed revision directly. Verify the remote revision, tag, deployment pin, running controller and serving builds, individual fleet states and observed behavior. Update the shipped behavior reference. Keep queued and running states distinct.

For D2, first reconcile the paused Change's policy, stored base, retained patches and current agreement. Record the chosen disposition before resuming or replacing it. Report the first demonstrated provider setup behavior, remaining blockers, repeated work and eventual shipment separately from fulfillment of the full provider agreement.
