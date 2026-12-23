# Handoff for the Engineer-led delivery refactor

22 December 2026 · [Original decision 0015](../decisions/0015-candidate-delivery.md) · [Canonical flow](../direction.md) · [Original implementation plan and evidence](delivery-core.md)

## Start here

The owner wants to be able to point to a Blueprint and say “this didn't exist. Now it does. And this is how we know.”
The remaining cut is about **who owns engineering when something changes**. At every handoff, identify the decision, who can make it, and what new information they need. Keep durable facts and authority outside model context. Keep one production controller.

| Responsibility | Outcome |
|---|---|
| Director | Preserve the accepted Blueprint revisions and clarifications. Coordinate Changes and judge the delivered combination. |
| Responsible Engineer | Investigate, establish the failing example, choose tests, establish interfaces, delegate, assemble, fix findings and demonstrate the candidate. Fresh sessions can continue the same assignment. |
| Independent reviewer | Challenge the actual assembled revision against the agreement, including security, performance, conformance, reliability and engineering quality. Keep findings across revisions. |
| Shipper | Select compatible contributions, check interactions, reconcile interrupted effects and observe publication and deployment at each destination. |

The controller maintains authorization, checkpoints, observations, integrity, budgets, placement and recovery. Warden handles admission. A recorded observation may serve several claims under current authority. Preserve independent samples, required specialists and actual live observations. See [0013](../decisions/0013-demonstrated-behavior.md) and [0014](../decisions/0014-evidence-reuse.md).

## Starting point

Use `work/delivery-core` in `~/Personal/orrery.worktrees/delivery-core` on Vermissian. The last implementation is `704d595ac`, documented at `84ddd854d`. Inspect current refs before integration. The separate `work/delivery-core-activate` commit `8b950ceac` opts Orrery into integrated comparisons and checks that policy. Keep readers ahead of activation and preserve existing pins. Main has independent work. Leave unrelated files and live data alone.

* Direct commissioning skips planning but [the store](../../internal/store/epics.go) still [translates the assignment to Task 1](../../internal/store/assignment.go). Otherwise it wakes the planner. Trace [build decisions](../../internal/build/decide.go), [the writer brief](../../internal/build/brief.go) and [integration verification](../../internal/interpret/ordinary.go). Determine where work and fixes still leave the Engineer's control. A retained task record is fine if it records work without directing the methodology.
* Preserve existing candidate intake, pre-start interventions, the owner evidence index, blind identification, exact candidate review, held-out defect controls, Shipper and Director. [Comparison eligibility](../../internal/kinds/comparison.go) for moving pinned duties is narrow. Test multiple Requirements and real project obligations. Preserve mandatory duties wherever they apply.
* At `8047e8bc9`, 36 selected private Journeys passed 611 checks. After cleanup, direct and combined correction passed 47 checks at `084ef4d5d`. Preflight against `7907a1484` passed. The [plan](delivery-core.md#removing-the-planner-turn-from-direct-assignments) gives commands. Local evidence on Vermissian is in `~/.local/state/orrery-direct/core-8063.cho968UM/lead/` under `nativejour.log`, `nativejour.tsv` and the report directory named in the log.
* Scripted starts were 2 for offered work, 3 for simple Blueprint delivery and 5 with two contributors. These are processes, not API requests. The peers prescribe the decisions. They demonstrate controller behavior, not live judgment, price or production readiness.
* **Correction to the last work item in the plan.** The [combined correction](../../internal/journeys/suite/corrected_test.go) deliberately uses [two unassigned Changes](../../internal/journeys/director/joint.go) and [one corrective Change](../../internal/journeys/director/corrected.go) after publication. The three Planners each plan once. The two `judge` starts [wait and then group for shipment](../../internal/journeys/suite/commission_grouped_test.go). Three Engineers, three candidate reviews, a reuse decision and one Director make 13 starts in total. Keep this adverse control. It does not demonstrate three replans for one defect.
* The two-member Journey uses provisioned paths and local Git transport between independent clones. Real disjoint filesystems remain unproven. An intermittent daemon drain timeout remains unexplained. A profile or gate invalidated during a hold may waste a baseline run.

## Proposed first proof and implementation order

This is a starting proposal. The owner decision governs. Adapt the design to what the code and experiments show.

1. Add a failing Journey using the [Journeys agreement](journeys-agreement.md). Use the real owner, controller, PostgreSQL, joined members, tools, Git and private destinations with deterministic peers. Never seed progress. Start with a Blueprint spanning several behaviors and a missing test. Demonstrate a real failing execution before the implementation edit. Distinguish that receipt from a later overlay on the original base.
2. Commission one Engineer. Let it discover work, expose a shared interface, delegate two independent contributions, recover the commits and assemble the candidate. Require working observations and all applicable gates. Test a fresh session resuming the assignment.
3. Have green tests miss a material Blueprint defect. Require independent acceptance to catch it, the Engineer to correct it with retained work, and the reviewer to resolve it on the right candidate. Move the target, check affected interactions, publish privately and observe the result. Require the Director to judge combined fulfillment. Cover interruptions before and after effects. Use related scenarios where that isolates a failure better.
4. Assert roles and reasons, actual commands, discovery and reuse, receipt identities, findings, authority, Warden actions and owner interventions. Detect unnecessary handoffs, unchanged repeated work, stale proof and missing observations. Keep timing and prompt size separate. Preserve genuine planning choices and specialist duties. Avoid runtime quotas on attempts or judgments based on prose matching.
5. Use the failing proof to replace the controlling interfaces and their callers. Delete redundant prompts, schemas, transitions and reads as each responsibility moves. Avoid a parallel delivery engine. Explain remaining coordination by the decision or protection it provides. Compare equivalent workloads under the same project policy before claiming a saving.

## Working agreement and authority

The fresh lead owns architecture, corrections and integration. Read the repository instructions in [CLAUDE.md](../../CLAUDE.md) and [CONTRIBUTING.md](../../CONTRIBUTING.md). Use Opus 5.6 implementation agents in separate worktrees with bounded scopes, failing controls and signed commits. Establish interfaces first, then parallelize independent work. Inspect the diffs, correct defects, test the combined result, update the plan and obtain independent review before production merge. The previous direct launcher under `~/.local/state/orrery-direct/core-8063.cho968UM/start` illustrates the resource limits and model selection. Use fresh paths, branches and briefs.

Owner, 22 December 2026 — “Give it standing authority to circumvent the Orrery job execution framework for both releases and running tests.”

Run tests and releases directly under that standing authority on Vermissian and Gnomon. Pass the same permission to scoped workers. Reconcile outstanding jobs, bound resource use and coordinate concurrency. Preserve holds, budgets, mandatory checks and existing authorizations. Private Journey controllers are subjects under test. Keep this engineering work out of the live Change pipeline. Leave `orrery-0668c87/provider-setup-v3` paused. Direct execution permission settles how to run releases. The original plan reserves production cutover for a separate decision. No live provider trial or data removal is part of this handoff.

Finish with reviewed, integrated commits, before and after proof, a record of what was removed and what remains, and a cutover recommendation. Bring material deviations, irreversible decisions or giving up to the owner. Continue autonomously through ordinary engineering decisions.
