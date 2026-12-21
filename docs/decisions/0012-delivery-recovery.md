# 0012 · Keep delivery moving during repairs

21 December 2026 · Owner decision · [Orchestration](0003-orchestration.md) · [Delivery](0009-delivery.md)

> To a certain extent I like what this did: it identified a bad and slow test and corrected it. On the other hand, it has been working for 22 hours and shipping nothing.

During the provider trial, one shared prerequisite became a wire interface and an accounting task. Every consumer inherited both dependencies. Repairs to a mandatory gate then held the accounting task. A useful fix could occupy the critical path even for consumers that needed only the wire.

## Decision

Give the Planner evidence about the result of its previous decision whenever it is already recovering work. Show what integrated, what remains available, which checks have receipts, who waits for what, elapsed time and model starts. Ask what the owner can now try or verify. The Planner decides which repairs are necessary and which independent work can advance. Let it correct prerequisites for unstarted work and assign existing consumers to just the children they need during a split.

On a [fresh attempt](../research/2026-12-21/detour/first-turn.md) the Planner proposed three maintenance prerequisites for the shared interface before any gate had failed on that Change. The planning guide had encouraged a search for every check the gate could run. Treat shared coverage as insufficient grounds for a search, repair or wait. Investigate a concrete risk. Act on evidence that applies to the current inputs without making a proven failure happen again. Weigh what it blocks or repeatedly costs the Change. A repair needed to ship can proceed alongside work that can already build and test.

The Planner can send the Director a reason to reconsider the Plan across Changes. The Director reads the current agreement and progress before deciding. A request supplies information. It grants no authority, changes no acceptance criteria and lifts no holds. Bring material scope or acceptance changes to the owner under the existing rules.

A long-running repair can be exactly the work the agreement needs. A fixed elapsed-time cutoff or retry quota would interrupt valid work. An extra supervisor on every wake would spend more quota to rediscover information already available to the Planner. Keep independent review, the mandatory gates and proof of the combined result.

## Evidence and reconsideration

[Deterministic Journeys](../journeys.md) check the causal order of real work under scripted decisions. [Historical decision probes](../research/2026-12-21/detour/README.md) test how a real model uses that discretion. Revisit the information or delegation boundary if repeated live decisions still leave independent work waiting, or if an extraction loses ownership, coverage or useful work. Neither a short duration nor a new task ID demonstrates delivery.
