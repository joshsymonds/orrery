# Delivery rebuild tracker

21 December 2026 · [Decision 0013](../decisions/0013-demonstrated-behavior.md) · [Delivery history](delivery.md) · [Journeys](../journeys.md) · [Current guarantees](../designs.md)

**Historical checkpoint.** Continue in [candidate delivery](delivery-core.md) under [decision 0015](../decisions/0015-candidate-delivery.md).

**Earlier next action · Review the remaining duplicate measurements before D1.** Start from the [comparison](../research/2026-12-22/evidence-reuse.md) and [interactive inventory](../research/2026-12-22/delivery-map/index.html). Trace the raw Task receipt beside the reviewed execution. Prototype a single measured baseline that can issue both records when the outputs, inputs and sampling duties coincide. Keep the provider trial paused. Independent review and cutover remain pending.

## How to hand off work

This file tracks the rebuild. The integration lead owns the table and the next action. Use separate Git worktrees for parallel work and commit the failing test, correction and verification in reviewable increments. Test and release directly outside the live Change workflow. Keep `orrery-0668c87/provider-setup-v3` paused and preserve its work. Use private destinations throughout the experiments.

Replace each status with active, blocked or demonstrated as work proceeds. Include the responsible branch while active. For a blocker, name the unresolved input and the decision that would unlock it. For a demonstrated result, link the integrated commit and a reproducible report under `docs/research/` with the failing control, successful trace, exact command, counts, exceptions and limits. Record review findings and verification there. Update the next action at each handoff. A merged patch alone leaves its row open.

### Evidence reuse at `55dd4e201`

[Decision 0014](../decisions/0014-evidence-reuse.md) separates the original observation, the finding and each authorized use. The [integrated evidence](../research/2026-12-22/evidence-reuse.md) records 18 starts instead of 24 and 38 discoveries instead of 82 for the mixed task. A pre-fix and a candidate judgment each cover applicability, execution and the assertion. Blind identification and independent review remain. The controller can join a surviving verifier or read its answer again. A later contradiction invalidates a borrowed check.

The same workload still runs 15 recipes, 21 Go test commands and 85 verifier commands. Measure the effect of shared linked baselines in a full Journey, preserve independent named artifacts and compare literal gate output before proposing further sharing. Controller and reporter tests cover sharing today. Review any in-flight multi-Requirement baseline pinned to the previous reporter before cutover.

### Efficiency audit at `3c2a3884e`

The mixed case used 21 verifier starts, including 15 for three repeated sequences of identification, applicability and command review. The [audit](../research/2026-12-22/delivery-map/README.md#where-to-intervene) proposes testing a joint judgment per side first, then measuring duplicate captures, literal gates and adjacent discoveries. These are experiments. Keep independent review, the isolated witness and every mandatory duty. Instrument physical work by input, wait and reason before crediting savings. Trace recovery separately from throughput.

### C2 handoff at `24f6aec09`

* [Eight Journeys and 157 assertions](../research/2026-12-22/delivery-fulfillment.md) distinguish lost evidence, a shipped defect and an offline worker. A missing observation costs one new verifier and one recipe. A successor Plan remeasures both claims when the fix replaces shared files. The earlier judgment remains available.
* The Director can inspect the evidence of a successful release with `change_get` part `releases`. A queued update can satisfy a release step and still leave the agreement open. The reconnect case uses an explicit owner wake. No live provider work or fleet deployment occurred.
* Test two opportunities identified by the Opus review. Measure immediate reservations after inventory for candidate and integration, then the repeated input check between fresh applicability and separate command review. Require controls for changed inputs, revoked access, resumed work, delayed selection and drift during review. Keep independent input materialization at launch. Savings are unmeasured.
* Account for four additional discoveries on reconnect during observation recovery and the independent review after resuming a stopped release. Compare the complete correction cost, including failed attempts. Keep measured savings separate from proposals about decision placement.

### C1 handoff at `ec7e6b055`

* [Private interruption and publication](../research/2026-12-22/delivery-interruption.md) covers ten cases with 164 assertions. Both tested interruptions of main and tag publication issued exactly one push per ref. The failed pair ships the safe contribution and ends with the remaining member awaiting correction.
* Start C2 from the grouped and overlapping Changes. Observe each destination's running revision and behavior independently of the owner record. Preserve the private origin and count its updates through final judgment. Include one unchanged-input control for reuse and one changed-input control against stale credit.
* Keep the ten auxiliary starts in each fleet case and the 68 CLI discoveries visible for the efficiency comparison. A scoped reader for standalone merge checks remains open. The Shipper receives bounded extracts.

### Integration checkpoint from `ff84af152`

* [Paired work](../research/2026-12-21/delivery-paired.md) avoids one premature combined gate and two model starts in each two-author comparison. The unrelated contribution still lands while the pair waits. [Review across corrections](../research/2026-12-21/delivery-correction.md) catches the second defect, preserves both findings through interruption and publishes only the corrected revision. Both include independent review findings and controls.
* The [C1 shutdown tests](../research/2026-12-21/delivery-shutdown.md) close the known waits in capture and node-check cleanup. Keep the wider efficiency comparison open. The paired repair still repeats one baseline and all five latest cases use 20 recipe discoveries apiece.
* Before D1 inspect active failed integrations for missing parent records and account for older builds that cannot read the new grouped dependency representation. These changes remain on `work/delivery-rebuild`.

## Milestones

| ID | Outcome and decisive check | Depends on | Status and evidence |
|---|---|---|---|
| A1 | An outside observer runs the agreed examples from actual integrated Git revisions. Maintenance-only progress earns zero behaviors. | — | Demonstrated at `344153596` and `4948c90ad` · [report](../research/2026-12-21/delivery-rebuild.md) |
| A2 | The private fixture exercises representative task proof, gates, reviewers and recovery. Prove those paths ran. | — | Demonstrated at `8fc2a00cb` and `495f462aa` · [report](../research/2026-12-21/delivery-rebuild.md) |
| A3 | A deliberately poor Planner exposes the delivery stall. Compare independent and genuinely dependent consumers and record the starting costs. | A1, A2 | Demonstrated at `c50d2404e`. [Original failures](../research/2026-12-21/delivery-rebuild.md) · [14-case comparison](../research/2026-12-21/delivery-recovery.md) |
| B1 | Regression, preservation and measurement can coexist. A new interpretation can reuse a receipt. | A3 | Demonstrated at `c1e210d8c`. [Mixed evidence, reassessment and sampling](../research/2026-12-21/delivery-recovery.md) |
| B2 | Retained work survives a base change, conflict and restart without silently continuing on a stale checkout. | A3 | Demonstrated at `e9367b397`. [Nine-case comparison and shutdown recovery](../research/2026-12-21/delivery-moving-base.md) |
| B3 | One Change lead can resolve a shared failure across Tasks. Two mutually necessary patches can be evaluated together. | A3, B1, B2 | Demonstrated at `f70a03899`. [Four cases, 87 assertions and moving-base controls](../research/2026-12-21/delivery-paired.md) |
| B4 | Independent review detects an interaction and a new defect introduced by its correction. Both findings remain attributable. | A3, B3 | Demonstrated at `f70a03899`. [22 assertions and late-answer controls](../research/2026-12-21/delivery-correction.md) |
| C1 | Fleet interruption, holds, target movement and grouped publication preserve authority and avoid duplicate effects. | B3, B4 | Demonstrated through `ec7e6b055`. [Shutdown](../research/2026-12-21/delivery-shutdown.md) · [Fleet, publication and Fable findings](../research/2026-12-22/delivery-interruption.md) |
| C2 | Combined fulfillment distinguishes a missing observation from a product defect and recovers both. | C1 | Demonstrated at `0af299e17` and `24f6aec09`. [Fulfillment and correction](../research/2026-12-22/delivery-fulfillment.md) |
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

**Shutdown.** The [failed start](../research/2026-12-21/delivery-moving-base.md#shutdown-while-the-next-planner-starts) exposed cleanup waiting on an unreachable host. [Follow-up controls](../research/2026-12-21/delivery-shutdown.md) reproduced the related node check, capture and shared lock failures. Use the [fleet workers](../../internal/journeys/suite/fleet_work_test.go) for the next cases. Observe launch, work and recovery independently of the controller's report.

* **Interrupted execution.** Lose communication before launch and after a real effect. Require one effective operation, no blind replay, an honored hold and an unaffected neighbor completing authorized work.
* **Grouped release.** Extend `commission-grouped` and `commission-overlap`. Two good Changes fail together. Isolate the safe contribution, preserve a concurrent push, recheck changed interactions and prevent cross-Change authority reuse. Interrupt after the remote accepts publication. Prove one effective push and tag.
* **Fulfillment correction.** Take a required destination offline, then reconnect it. A queued update cannot prove a running build. Recover a missing observation without another publication. Separately break one behavior after release, ship a correction and judge the combination again. Refuse stale citations when the other behavior's inputs changed.

## Measurement and cutover

Compare the same fixtures before and after. Count model starts by role, prompts, judgments, discoveries, captures, physical gates and commands, Warden decisions, owner interventions and release effects. Explain each repeat. Assert exact counts for deterministic paths and fail unexpected work. Keep clock time, queue time, CPU and prompt bytes separate from correctness. No production retry quotas. Scripted participants prove execution. Use held-out defects and matched [decision probes](../research/2026-12-21/detour/README.md) to evaluate model choices separately.

**Efficiency before D1.** The owner agreed on 21 December to require demonstrated reductions in unnecessary judgments, discoveries and gates. Compare against the [mixed evidence](../research/2026-12-21/delivery-recovery.md) and [moving base](../research/2026-12-21/delivery-moving-base.md) traces on identical workloads. Name each eliminated operation, its inputs and the receipt or decision covering it. Show retained independent review, held-out defects, every applicable gate and total work through correction. A drop in test executions alone cannot establish lower model cost. Do not turn measured counts into runtime caps.

Give Fable the integrated diff, baseline and negative controls before merging. Resolve and verify findings. Record remaining risks and material policy decisions. Run applicable mandatory checks, inventory affected active work, preserve holds and useful commits, then release the reviewed revision directly. Verify the remote revision, tag, deployment pin, running controller and serving builds, individual fleet states and observed behavior. Update the shipped behavior reference. Keep queued and running states distinct.

For D2, first reconcile the paused Change's policy, stored base, retained patches and current agreement. Record the chosen disposition before resuming or replacing it. Report the first demonstrated provider setup behavior, remaining blockers, repeated work and eventual shipment separately from fulfillment of the full provider agreement.
