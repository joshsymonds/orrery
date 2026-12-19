# 0010 · Replace delivery coordination and proof storage together

18 December 2026 · Agreed direction · [Decision index](README.md) · [Implementation and constraints](../plans/readiness.md)

## Owner decision

After the [first measurements](../plans/readiness.md#first-measurements), the owner asked in the Phase 3 discussion:

> Is this the right way to go about this? Would it be better to take a fresh branch, scoop out the offending Orrery internals, and build as much of the correct system as we can with the primitives we have now?

> We can also alter the store. Nothing is set in stone here to do the right thing!

The recommendation was to retain a verified comparison point, design delivery interfaces and storage together, build the ordinary path through acceptance, then challenge the result before replacing live machinery.

> Agreed. Begin that work.

## Why replace this part?

The [first two cuts](../plans/readiness.md#first-measurements) removed 34 model starts and 11 discoveries. The remaining 30 verifier starts accounted for 134 of 187 participant commands. The [workflow](../../internal/workflow/load.go) separates work by stage. [Prior selection](../../internal/store/proofprior.go) limits which earlier observations a new recipient can consider. [Settlement](../../internal/store/postgres/baseline.sql) binds the history of requests, applications and verdicts to stages. Tuning those steps independently would preserve much of the work we want to remove.

## Decision

Build the [canonical delivery path](../direction.md) on a fresh branch. Treat the storage schema and workflow as changeable. Start with a complete ordinary assignment and a fresh integrated review. Carry an observation forward when the measurement remains applicable. Keep the conclusion for each claim independently inspectable and revisable. Check current authority at every effect. Retain the agreement, evidence, independent review, recovery, admission, gate and release guarantees in [0009](0009-delivery.md).

Use the same black-box cases to compare branches. Replace the superseded coordination as the experiment reaches each responsibility. Keep one path per delivery. The old revision remains available in Git. The choice of tables, APIs and migration mechanism remains open.

## Cutover update · 19 December 2026

While requesting final review, merge and the switch to ordinary delivery, the owner clarified:

> I'm fine dumping all data out relevant to this by the way. Don't let existing data or existing schemas (or existing code) be a blocker to the correct state.

This supersedes a requirement to migrate every old delivery, retain all of its history or keep the old implementation operational. Retiring affected delivery state is acceptable. Choose the schema and implementation that support the intended delivery. Identify the affected records and active work before a reset. This decision covers the delivery transition. Unrelated conversations, repositories, fleet membership, credentials, holds and budgets remain outside it. The current agreement, mandatory checks, independent review and authority still govern new work.

## Reconsideration and cutover

Revisit the design if it misses held-out defects, loses attribution or recovery, couples otherwise independent work, or costs more through acceptance. The original decision required continuity of existing work, historical reads and rollback. The owner’s 19 December update allows a clean transition for affected data. Keep the direct recovery path and verify what actually runs after the switch. The [merge evidence](../research/2026-12-19/merge.md) shows the project coverage gap with no pre-existing delivery data.

## One controller · 19 December 2026

The owner clarified the intended switch after the first integration.

> "Standard controller?" Uhoh. No no. I don't want parallel lines of code here. The new way is the only way. We fix it as we encounter problems. Remember what we're replacing was basically totally unusable.

Use one delivery implementation in every build. Run that implementation in the isolated Journeys as well as on the fleet. Remove the build selector, environment switch and superseded delivery behavior. Address problems on this path. Keep earlier versions in Git for comparison.

Project declarations still govern the mandatory checks and independent specialists. A project may request assessment of its task evidence as well as review of the integrated result. If a required proof cannot run, surface that gap. Never infer a passing result from the absence of a reviewer or receipt.
