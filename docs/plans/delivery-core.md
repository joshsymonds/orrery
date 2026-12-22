# Candidate delivery

22 December 2026 · [Owner decision](../decisions/0015-candidate-delivery.md) · [Rebuild history](delivery-rebuild.md) · [Journey agreement](journeys-agreement.md)

Work in `work/delivery-core`. The base `16bf17e4b` combines the measured rebuild at `8063af189` with provider support through `5854466f2`. Keep the live provider Change paused. Use direct, bounded tests on Vermissian and private Journey destinations. No live release or data removal in this cut.

## Path

```mermaid
flowchart LR
  B[Blueprints and agreement] --> E[Responsible Engineer]
  E -->|Delegate as needed| F[Fleet members]
  F --> E
  E --> C[Assembled candidate]
  B -->|Existing work and base| C
  C --> G[Required checks]
  G --> R[Independent acceptance]
  R -->|Specific finding| E
  R --> S[Shipper]
  S --> D[Director checks delivered behavior]
  E -.-> O[(Observations)]
  G -.-> O
  O -.-> R
  O -.-> D
```

## Implementation order

1. **Boundaries.** Retain the accepted agreement and revision, current owner, base and candidate, open assignments, immutable observations, findings and publication effects. Reuse the controller's authority and fleet admission. Delete redundant decision interfaces at their callers.
2. **Existing candidate.** Take a real revision relative to the agreement base. Gather missing before and after observations on the correct trees. Run applicable mandatory checks, independent acceptance, correction, private publication and combined conformance. Reject stale, unrelated, unreviewed or unidentified revisions. Never fabricate engineering history.
3. **Commissioning.** Give an Engineer the outcome and known constraints. Make investigation, test selection, delegation and repairs part of that assignment. Keep automated capture and attributable receipts. Avoid mandatory model turns for successful handoffs, metadata, individual evidence items or planning a simple assignment.
4. **Independent challenge.** Start from the agreement and assembled software. Cover conformance, security, performance, reliability and engineering quality in one investigation where possible. Preserve required specialists, unresolved findings, live evidence duties and protected outputs. Return concrete defects to the responsible Engineer.
5. **Fleet and correction.** Exercise interruption before and after an effect, independent contributions on eligible members, movement of the target and retained work. Check actual delivery at each destination. Keep owner decisions, pauses, budgets and the current release fences.
6. **Deletion and integration.** Trace callers before deleting duplicate prompts, interfaces and state. An accepted policy cannot silently lose its required checks. Keep one production path. Review remaining compatibility and data implications before any cutover.

## How we know

Use TDD on each boundary. In real private PostgreSQL Journeys assert the assembled Git revision, failing or preserved control, working behavior, exact role starts, physical commands, independent findings, release postconditions and owner interventions. Seed defects in the inputs only. Never seed delivery progress. Compare the mixed case with its [18 starts, 38 discoveries and 21 Go invocations](../research/2026-12-22/evidence-reuse.md). Count elapsed time and prompt size separately. Three to four starts is a hypothesis for simple work, never a runtime limit. Preserve the held-out skipped, non-discriminating, misleading and broken tests. Record measured deltas and exceptions before claiming success.

## Implementation record

The plan describes the destination. Mark a slice demonstrated only with its failing control, integrated revision, command and result. Independent review precedes a production merge. The previous [rebuild tracker](delivery-rebuild.md) retains historical measurements and outstanding migration questions.
