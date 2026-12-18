# Phase 3 · Earn the right to use Orrery for its own development

18 December 2026 · Owner agreed · [Canonical path](../direction.md) · [Decision 0009](../decisions/0009-delivery.md) · [Delivery plan and measured baseline](delivery.md#phase-3--evaluate-improvements)

## Goal and operating authority

Deliver a released Orrery that can take a well-specified, ordinary software change from agreement to a reviewed, demonstrated and recoverable deployment at reasonable cost. Measure the entire path through acceptance. The owner approved this plan on 18 December 2026.

> To be clear: we will be implementing every change ourselves, in a worktree using TDD, outside Orrery -- including tests, runs, and releases -- until Orrery itself works. Don't use Changes through the engine right now.

> Agreed on all. Document this and begin it. Refer to the documentation and my existing approval to do this without Orrery wherever necessary.

Use direct worktrees on Vermissian, with standing permission to run directly on Gnomon as needed. Each machine performs its own deployment. Run workers, tests, checks, builds, reviews and releases directly. Do not use the live Orrery scheduler, agents or Changes for this work. The isolated Journeys fixture exercises Orrery as the software under test. Keep existing holds, resource budgets, mandatory checks, publication authority and the owner's decisions in force.

Establish shared expectations and interfaces first. Astra coordinates integration and evidence. Fan out independent work to Opus engineers in separate worktrees. Demonstrate a failing test before each repair, then capture the correction. Have fresh Fable review each substantial increment before merge. Resolve findings and verify the corrections. Use delta verification at release and observe the actual destinations. Keep the direct recovery path available throughout.

## Work order

Start 3A, 3B and 3C together. Build the corresponding Journey challenges alongside the changes. Keep existing Design, Contract, Plan, Change and Task identities, worktrees, fleet controls and durable recovery. Prefer improving a current interface over adding a second workflow.

| Slice | What to deliver | How to challenge it |
|---|---|---|
| 3A · Model calls | Retain the substantive proof judgment. Use the caller's validated return where it already establishes completion. Include routine metadata with substantive work, coalesce redundant Director wakes and keep context small. | A valid negative verdict completes the assignment without granting proof. Reject incomplete returns, wrong citations, contradiction and unsupported success. Exercise restart, missing evidence and actionable wakes. Count starts and prompts separately. |
| 3B · Evidence and storage | Share immutable discovery within an evaluation, join compatible work and reuse applicable observations across stages. Group judgments while preserving each recipient's verdict, producer link and withdrawal. Fetch only the relevant history. | Vary an input, toolchain, assertion, dependency, authorization or sampling requirement. Change one claim, withdraw one recipient and move the target during a wait. Keep unrelated evidence. Measure queries, actual launches and concurrent fleet responsiveness. |
| 3C · Orrery project policy | Overlap independent base cost measurement with planning. Keep reviewer, triage and ledger inputs complete. Select affected readers and preserve required coverage and all five release effects. Resolve the hosted isolation failure and distinguish other CI failures. | Compare narrow edits, shared fixtures and toolchain changes. Check base failure, late completion, cancellation and compatible sharing. Exercise the sandbox on a supported runner with isolation intact. |
| 3D · Complete engineering assignments | Give a capable engineer ownership from baseline through failing test, implementation, refactoring, checks and captures. Keep straightforward planning together. Fan out after shared interfaces where beneficial. | Verify test-first order, an already-satisfied claim, a blocked engineer and a correction. Demonstrate independent work and durable recovery without an extra session per transition. |
| 3E · Integrated review and fulfillment | Start with one capable independent reviewer for ordinary work where coverage permits. Preserve mandatory reviews until replacements demonstrate equivalent coverage. The Director separately judges each combined promise against the agreement. | Challenge omissions, security, reliability, maintainability, expensive queries and integration. Show a reviewer can obtain new evidence. Correct a finding without invalidating unrelated proof. Keep missing deployment facts open. |
| 3F · Readiness | Compare measured cost, wall time and outcomes against the baseline. Rehearse the actual repository policy on disposable targets, evaluate real models separately and verify the released build. | Meet the evidence requirements below before recommending self-development. |

## What counts as ready

Use the [greeting Journey](../journeys.md) as the small, fixed comparison. The intermediate targets below are distinct from the [longer-term experiment](delivery.md#the-greeting-experiment).

| Ordinary successful greeting | Baseline | Initial target | Longer-term investigation |
|---|---:|---:|---|
| Model process starts | 94 | ≤ 15 | 3–8 |
| Prompt input | 961,773 bytes | ≤ 200,000 bytes | Measure cache use and cost |
| Proof discoveries | 92 | ≤ 20 | Only necessary distinct discoveries |
| Physical proof executions | 11 | ≤ 5 | 3–4 |
| Warden starts without contention | 0 | 0 | 0 |
| Unnecessary owner interventions | 0 | 0 | 0 |

Count interrupted starts, reused processes, commands, actual invocations and prompts independently. Retain exact reviewed expectations in deterministic tests and explain each delta. These targets apply to the fixture. Never cap production calls, recovery attempts or review. Explain any miss with evidence of necessity and affordability. Bring material acceptance changes to the owner.

* **Correctness.** Start through the normal owner entry point on empty migrated PostgreSQL. Never seed progress. Preserve before, red and delivered captures. Reject incomplete work, stale or contradictory evidence and unsupported judgments. Keep mandatory checks and independent challenges. Demonstrate recovery after interruptions during implementation and publication, bounded repeated work on a moving target, and responsive concurrent fleet activity. Verify the running build of each required member separately from a queued update.
* **Representative self-development.** Use a private repository with representative Orrery gate selection, reviewers, reports, proof stages and multi-step publication to disposable destinations. Cover a narrow CLI change, a PostgreSQL behavior change with a plausible expensive query, and two overlapping Changes sharing an interface while the target moves. Require evidence under representative load for the query challenge.
* **Real-model evaluation.** Keep the deterministic regression suite offline. In a separate bounded, isolated evaluation use actual models on disposable material under existing provider and spend authority. Record quality, failures, correction work, elapsed time, billed tokens, cache usage and total spend through acceptance. Keep unknowns visible. Never use production publication for the evaluation.
* **Release and handoff.** Record Fable findings, corrections, checks, release identity, per-host outcomes, remaining risks and a readiness recommendation. A green greeting alone cannot trigger live work. Keep using direct worktrees until readiness is established. This plan submits no live Change.

## First measurements

On 18 December 2026 the private greeting on Vermissian failed only the stricter `delivery-work` expectation on the old behavior (`f804b4ef1` with the new budget test). At `89c569e7c` it passed all 24 checks. Run `just journeys delivery-proposal` and compare the private event reports described in [Journeys](../journeys.md). This comparison isolates typed proof completion and evidence gatherer labels.

| Greeting | Before | After |
|---|---:|---:|
| Model starts / prompts | 94 / 104 | 60 / 70 |
| Input bytes | 962,255 | 579,455 |
| Generic step judges / purpose calls | 35 / 4 | 5 / 0 |
| Verifiers / independent reviewers | 30 / 5 | 30 / 5 |
| Participant commands / discoveries / proof runs | 187 / 92 / 11 | 187 / 92 / 11 |

The [typed proof caller](../../internal/enginehost/proofmodel.go) retains substantive judgments and the engine persists the completion setting across restart. The [gatherer](../../internal/enginehost/evidencegatherer.go) already knows which Change it serves. It supplies the label directly. The comparison does not estimate provider costs or establish a speedup. The remaining work is above the initial targets.

## After readiness

The shared Shipper, full Magnum experience, new delegation primitives, model selection experiments, broader Warden allocations and an evaluation corpus product can follow. Keep collecting examples now. Do not make those projects prerequisites for the first trustworthy delivery. See the [decision index](../decisions/README.md) for which aspects still need decisions.
