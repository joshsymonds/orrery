# Engineering plans

Start with [direction](../direction.md) and the [decisions](../decisions/README.md) a proposal depends on. Plans describe intended work at a particular point in time. Check the linked Design for its accepted scope and the [behavior reference](../contract.md) for current guarantees.

| Area | Plan and supporting material |
|---|---|
| Candidate delivery | [Active plan](delivery-core.md) · [Engineer handoff](delivery-core-handoff.md) · [Decision 0015](../decisions/0015-candidate-delivery.md) |
| Delivery rebuild | [Milestones and evidence](delivery-rebuild.md) · [Decision 0013](../decisions/0013-demonstrated-behavior.md) |
| Delivery from Design to fulfillment | [Canonical path](../direction.md) · [Progressive delivery](delivery.md) · [Phase 1 deletion audit](../research/2026-12-17/deletion-audit.md) · [Phase 2 · Journeys](delivery.md#phase-2--journeys) · [Phase 3 · Readiness](readiness.md) · [Commissioning before Magnum](commissioning.md) · [Phase 4 · Blueprint delivery](blueprint-delivery.md) · [Audit and independent reviews](../research/2026-12-17/README.md) |
| Verification | [Compatible work and independent claims](verification-work.md) · [Replay data](verification-replay.csv) · [Sharing scheduled commands and reviewed checks](unified-command-sharing.md) |
| Fleet | [Command accounting](command-accounting.md) · [Remote execution](remote-execution.md) |
| Controller storage | [PostgreSQL cutover](postgres-cutover.md) · [Trial results](postgres-trial-results.md) |

When work lands, update the current reference with the behavior that shipped. Keep the reasoning in the decision record and retire obsolete rollout instructions. A proposal alone cannot start work or change an accepted agreement.
