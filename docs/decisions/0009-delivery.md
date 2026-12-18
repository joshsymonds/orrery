# 0009 · Organize delivery around decisions and reusable evidence

18 December 2026 · Agreed direction · [Canonical path](../direction.md) · [Decision index](README.md)

## Owner decision

After reviewing the Phase 2 greeting Journey and the proposed end-to-end diagram, the owner said on 18 December 2026:

> I agree with all this. Please update the design documents with this as the canonical path forward for Orrery.

This adopts the path from interactive agreement through combined fulfillment. It carries forward [blueprints](0001-blueprints.md), [evidence](0002-evidence.md), [fresh orchestration](0003-orchestration.md) and [independent review](0004-review.md). It adopts [cross-Design shipping](0006-shipper.md) as the direction for publication. The queue, recovery policy and changes to current gates still need implementation and demonstration.

## Why change the unit of work?

The [ordinary Journey](../journeys.md) used one implementer, 30 verifiers and 35 step judges among 94 model process starts. Every verifier was followed by a step judge. Verifiers and step judges consumed about three quarters of prompt bytes. Five independent reviewers together consumed under 3%. The project recorded 92 discoveries and eleven proof executions. The peers were deterministic. These measurements establish work and prompt volume, leaving provider cache hits, actual spend and model quality unknown.

Changing the writer alone leaves most of that work intact. Letting a single long-lived agent decide everything risks losing the original agreement and overlooking errors shared with its own implementation. Keep durable state and independent challenge. Combine work where the context and the decision belong together.

## Decision

Commission a complete engineering assignment. One engineer can take it through a test-first cycle and return the candidate, evidence, limitations and ordinary descriptive metadata together. A fresh Orchestrator can coordinate multiple engineers, inspect surprises and choose recovery. Avoid a new session for each transition, title, summary or successful handoff. Preserve independent review of the integrated candidate even for an excellent writer.

Give the next decision maker a compact account of what changed and access to the underlying evidence. Group related judgments. A structured return can establish that required fields and references are present. A model resolves uncertainty, incomplete work and disputed coverage. A syntactically valid response or successful command cannot grant substantive approval. Retain required independence and an explicit verdict for each obligation. Test removal of redundant judgments against both missed defects and avoided work.

## Three questions for every observation

| Question | Responsibility and boundary |
|---|---|
| Can we share the measurement? | The engine records the producer, revision, inputs, toolchain, environment, effects, outputs and sampling requirements. Reuse a compatible observation or join live work before requesting another admission. Missing input identity prevents credit. Unknown cost remains unknown. |
| What does it establish? | The responsible engineer, reviewer or Director interprets the evidence within their authority. Several claims can cite one observation and reach different conclusions. Keep each claim's applicability, citations, verdict and ability to withdraw it. A writer cannot self-approve independent review. |
| May we advance now? | The engine refreshes mutable facts after waits and checks current authority, ownership, candidate, target and progress before committing a decision or effect. Past evidence conveys no permission. |

A change to an input, assertion, interaction, freshness or independence requirement reopens the affected work. Preserve mandatory checks, independent samples and actual deployment observations. An unchanged stage transition alone supplies no reason to rerun a command or repeat a judgment.

## Boundaries and reconsideration

Measure the [greeting experiment](../plans/delivery.md#the-greeting-experiment) through acceptance. The proposed counts are hypotheses for one scenario. They impose no production caps or retry limits. Reconsider consolidation if held-out challenges reveal missed defects, evidence loses attribution, independent review suffers or correction costs outweigh the savings.

[Delegation within a Task](0005-assignments.md) remains a proposed mechanism. [Engineer selection](0008-engineer-selection.md) remains open. [Broader Warden allocations](0007-warden.md) remain deferred. This direction changes no accepted Design, live authority, required gate or production default by itself.
