# 0004 · Review the integrated result independently

17 December 2026 · Agreed direction · [Decision index and source](README.md)

> even with Astra 6.3 doing this, I see bad queries.

## Decision

Make independent review the ordinary path even when a single capable engineer implements a small Change. The integrated candidate is the place to catch a missing promise that no individual Task was assigned. Ask distinct questions, in parallel where useful.

- **Conformance.** What did this Change promise to deliver? Demonstrate each contribution against its blueprints, exclusions and decisions. Distinguish later work from an omission.
- **Security and reliability.** What reachable failure could compromise data, authority or availability?
- **Engineering quality.** Can the next engineer maintain this? What happens under representative data volumes, concurrency and resource pressure?
- **Integration.** How do interfaces, ordering, recovery and existing consumers behave together?

A query can return correct results on a tiny fixture and still block the controller under realistic load. A reviewer can request a query plan and a representative measurement, then cite them with the relevant code and consequence.

## Independence

Let the reviewer derive challenges from the agreement before reading the writer's explanation. A held-out combination of agreed behaviors can expose special-casing. It cannot create a new acceptance criterion. Protect the originals and make disputed expectations reviewable.

Reuse applicable evidence. Report what was examined and what could still be wrong. Keep current mandatory checks while evaluating overlap between task and integrated reviews. The risk of excessive consolidation is discovering a defect only after dependent work has begun.
