# Progressive delivery from Design to fulfillment

17 December 2026 · Engineering proposal · [Direction](../direction.md) · [Decisions](../decisions/README.md) · [Current behavior](../designs.md)

This proposal brings together the [audit](../research/2026-12-17/delivery-path-audit.md) and the [independent reviews](../research/2026-12-17/README.md). Its sequence is a recommendation. No implementation, release or change to existing gates is authorized here.

## A walk through Dispatch

The owner and Director simulate a request moving through the fleet. They agree on three visible contributions. The Planner shows the dependency graph above the blueprint tracks and explains what can ship independently.

| Blueprint | C1 · Request | C2 · Machine load | C3 · Placement |
|---|---|---|---|
| Dispatch | Inspect the request | Keep it visible beside load | See the placement decision |
| CLI | Inspect requested resources | Distinguish missing load from zero | Explain the selected host or wait |
| Time series | Locate the request | Scrub through readings | Relate the decision to contemporaneous load |

This is an illustrative scenario. The owner would decide which details bind the Contract. During C2, the placement decision is still simulated. A reviewer can see that C2 owes real readings while C3 remains future work.

1. **Agree.** Pin the approved blueprint revisions and scenarios. Link Requirements, exclusions, owners and contributing Changes. Preserve the original and subsequent decisions.
2. **Establish the gap.** Capture the C1 screen and terminal output. Show that C2's new assertion fails for the intended reason. Preserve the failing run before implementation. Replaying a test on the old tree later can establish a difference but cannot establish test-first order.
3. **Build.** Establish the shared reading interface and examples. Fan out independent work. Engineers write local tests, implement and refactor. Give the Orchestrator surprises and actual attempts when recovery needs judgment.
4. **Challenge.** A fresh reviewer can prepare a scenario that switches machines while scrubbing between zero and an absent reading. Inspect the combined candidate for stale readings and lost requests. Check the database work per interaction under representative load. Keep acceptance references independent of the implementation.
5. **Publish.** Preserve applicable candidate evidence. Check actual interactions with the destination. Record what was published, deployed and observed. A prospective Shipper could combine compatible Changes here.
6. **Fulfill.** Put before and delivered captures beside the original expectation. At completion the Director judges the combined result against every Requirement, citing evidence and returning gaps to planning. A material departure goes back to the owner with its consequence.

For a narrow CLI fix, a pair of transcripts, a focused TDD cycle, an independent review and the normal publication checks may suffice. Scale the work to the uncertainty.

## Proposed engineering sequence

### 1. Reuse evidence across stages

Separate three questions in the existing proof machinery.

| Question | Reuse boundary |
|---|---|
| Can we share a measurement? | Compatible inputs, environment, toolchain, declared effects, outputs and sampling constraints. Join eligible work before asking Warden for another run. |
| What does it establish? | Each assertion keeps a traceable disposition. Group related decisions over the same evidence. Reopen only affected claims. |
| May this actor advance now? | Check current authority, ownership, candidate, target and progress before committing a decision or external action. |

[Release selection](../../internal/store/release.go) currently includes publication progress in the digest used by [proof resolution](../../cmd/orreryd/proofstages.go). Keep that progress for live safety checks. Give stable evidence an identity independent of the publication cursor. Let [fulfillment collection](../../cmd/orreryd/prooffulfillment.go) gather compatible evidence across Requirements while preserving individual verdicts.

Within a coherent evaluation, share immutable discovery results and indexed history. Refresh mutable facts after waits. Offer a compact index of existing observations and gaps to each step. Keep model judgment for uncertainty and disputed coverage. Evaluate whether typed completion checks duplicate model judgments.

Separately, correct the project's [phase selections](../../.orrery/proof-stages.toml) and [check declarations](../../.orrery/project.toml). A narrow edit and a shared-input edit should exercise different relevant readers. Preserve required coverage, including readers outside import graphs. Keep repository-specific recipes out of the engine.

**Demonstration.** On an unchanged candidate, advance through all five Orrery publication steps and two claims. Count physical subprocesses, model starts, discovery probes, graph reads and Warden admissions separately. Change a relevant input, introduce a merge interaction and invalidate one claim. Show which checks reopen and why. Preserve every mandatory check and postcondition.

### 2. Make publication progress predictable

Exercise the [Shipper proposal](../decisions/0006-shipper.md) with competing Changes before adopting a shared queue. Check that an incomplete reviewer response cannot masquerade as affirmative approval. Demonstrate recovery after a partial publication, including a destination already ahead.

### 3. Connect Magnum and independent review

Design the comparison and scenario interfaces alongside the proof work. Demonstrate one [blueprint](../decisions/0001-blueprints.md) from accepted simulation through actual captures. Show that an omitted contribution and a plausible but expensive query can be discovered during [integrated review](../decisions/0004-review.md).

### 4. Evaluate how to staff a Change

Record costs and outcomes from the first deliveries. Compare the [three engineering strategies](../decisions/0008-engineer-selection.md) before adding [lighter assignments](../decisions/0005-assignments.md). Keep [broader Warden allocations](../decisions/0007-warden.md) deferred. The owner can assess quality, time and spend separately.
