# Where Orrery is going

17 December 2026 · [Decisions and open questions](decisions/README.md) · [Delivery proposal](plans/delivery.md) · [How it works today](architecture.md)

The owner should be able to see the software before commissioning it, watch the agreed result take shape and inspect the evidence for what shipped. Orrery should find the fastest affordable way to get there across engineers and machines, including the time and cost of checking and correcting their work.

## What the owner sees

**One Design, one versioned Contract, several blueprints.** A working simulation, a terminal session and a graph can all describe the same behavior. Agree on the expected result, the scenarios that would demonstrate it and the proposed Plan together. Keep the original and the owner's subsequent decisions available.

**A timeline from Start to Goal.** Select a Change to see what it contributes across the affected blueprints, what already works and what remains simulated. Build shared interfaces first. Start independent work as soon as the behavior it needs exists.

**Evidence beside the promise.** For each Requirement, show Before, Expected, Delivered and the verdict. Open the actual screenshots, CLI captures or measurements. A reviewer can explain what they challenged and what remains uncertain. A release can succeed while a promise still needs work.

## Who makes which decision

These are responsibilities. A small change may need only a brief agreement, one engineer using TDD, independent review and publication.

| Role | Judgment |
|---|---|
| Director | What did the owner agree to? Does the combined delivery fulfill it? |
| Planner | Which Changes can ship independently? What allocation best serves the whole Plan? |
| Orchestrator | How should this Change be built, checked and recovered? |
| Engineer | How can I implement this assignment and demonstrate its behavior? |
| Reviewer | What is missing, unsafe, brittle or operationally expensive? |
| Shipper (proposed) | Which ready Changes should ship together, when and why? |
| Warden | Where and when can physical work run within authorized resources? |

Give fresh agents a short account of the decision at hand, the owner's relevant words and links to the durable record. Bring material changes of scope or acceptance, irreversible choices and decisions to give up to the owner. Resolve ordinary engineering problems within the team.

## What should get cheaper over time

Reuse observations while their inputs and assertions hold. Preserve independent judgment. Learn from delivered results, including failed attempts, reviewer effort, command costs and elapsed time. The choice between direct work and delegation remains an [empirical question](decisions/0008-engineer-selection.md).

The [decision index](decisions/README.md) distinguishes agreed direction, proposals, deferrals and open questions. An accepted Design and its recorded amendments govern its delivery. The [behavior reference](contract.md) describes the current engine.
