# Phase 4 · Blueprint delivery

19 December 2026 · [Owner decision](../decisions/0011-blueprint-delivery.md) · [Delivery plan](delivery.md) · [Earlier commissioning](commissioning.md)

The goal is to accept a hand-authored experience through a Director and deliver it faithfully. Keep changes in direct worktrees with test-first development. Use private Journeys for the engine. Commission Glitter Cannon separately when its owner is ready. Keep its private media and unfinished edits out of fixtures.

## Audit at v0.87.3

The outline checker parses a drawing offline. Magnum has sheet, pin, capture and verdict records and associates pins with Plan membership. Its drafting and public Blueprint RPCs are stubs. The sheet scenario describes spatial layout. It cannot on its own express a timed interaction. Delivery already versions the agreement body and Plan, verifies authority at Begin and retains the owner's baseline. Reuse those transactions. Keep a package in the existing draft and version history so another working conversation can retrieve exactly the proposed references. A parallel lifecycle could leave the drawing and Plan out of sync.

The production admission check in [ordinarypolicy.go](../../internal/enginehost/ordinarypolicy.go) narrows evidence to pre-release tests without artifacts. The physical runner can retain named files and measurement identities. Generalize the receiving policy and artifact inspection while preserving mandatory project obligations. The [cost report](../pipeline-usage.md) starts from Changes and misses earlier design work. Account for that boundary explicitly.

## Integration order

1. Define a portable, versioned representation and demonstrate it in a private Journey. Preserve one agreement and distinguish the state of definition from progress.
2. Fan out ingestion and retrieval, Director specification, agreement authority, evidence, and engineering through fulfillment. Coordinate through shared interfaces. Develop cost attribution and independent acceptance scenarios alongside them.
3. Exercise an incomplete reference, clarification, omission, implementation discrepancy, correction, publication and combined judgment. Check illustrative variation, simulated evidence, independent observations, reference changes, restart, progressive work and sharing. Record the work, budget assertions and limits of deterministic peers.
4. Have Fable independently challenge the integrated result. Resolve findings, verify the merge and release directly. Verify actual builds and connected members. Defer the dedicated editor and timeline until the Director's evidence and progress reads have been exercised.

## Shared protocol and Journey

Use the optional `blueprints` array on the canonical [EpicContract](../../proto/orrery/engine/v1/epic.proto). A DesignBlueprint has an id, positive revision, title, references to committed files in the agreement repository, scenarios and clarifications. One scenario names a stimulus, expected result, any simulated inputs and accountable Requirement ids, or records the area left open. Open areas must not take credit. Keep the Plan projection local to the assigned Requirements. Read the agreement by its actual version when inspecting a Change. Keep bulk images out of the ledger and prompts. Never execute imported data on ingestion. Use reviewed project commands for observations.

The first fixture imports a hand-authored visual reference and behavioral example from a private Git origin. Demonstrate a working owner conversation and Plan, reject lost mapping, preserve a clarification and an open region, fetch the accepted original from a fresh context, exercise a flawed implementation and inspect physical output. Let the independent judgment challenge the combination. Keep the same real controller, owner client, admission, processes, Git, PostgreSQL, release and fulfillment used by the private worlds. Deterministic participants prove the wiring. They cannot establish the quality of a live visual review.

## Implementation and checks

Use the [Director workflow](../designs.md#working-from-blueprints) and [private Journeys](../journeys.md) to reproduce the handoff. The current package is part of the agreement. Draft review, proposal, acceptance and revision use that same body. The controller retains accepted commit objects via local Git refs. The two file readers resolve a literal regular-file entry at a full commit without replacement objects or lazy fetch. Carry these refs with the repository on migration. A lost repository still requires a backup.

We measured the private worlds on Vermissian on 19 December 2026 at `12f84ffb5`. The subsequent code change propagates errors closing the startup query. Each world runs PostgreSQL, the controller, a registered owner client, processes, Git and project commands. Deterministic peers replace live models. Prompt bytes sum submitted prompts over all turns. They cannot predict token charges or cache hits. Setup and teardown count toward elapsed time. Only outcomes and work counts govern success.

| Journey | What the test observed | Model starts | Prompt bytes | Elapsed |
| --- | --- | ---: | ---: | ---: |
| blueprint-delivery | The published CLI matched the accepted example. The Director judged retained output. Color stayed open. | 4 | 77,012 | 17.78 s |
| blueprint-image | The independently rendered PNG matched the hand-drawn reference despite a different encoding. | 4 | 77,310 | 17.22 s |
| blueprint-mismatch | Written tests passed. A missing exclamation mark blocked publication to both destinations. | 4 | 75,029 | 13.53 s |
| blueprint-correction | The reviewer caught extra startup output. The finding survived repair, release and fulfillment. | 9 | 131,641 | 24.96 s |
| blueprint-restart | A replacement reviewer read the same observations and original. Publication occurred once. | 5 | 101,242 | 16.31 s |
| blueprint-observation | The registered client tried the published CLI and answered once. The Director judged the same release. | 4 | 79,312 | 15.54 s |

The ordinary path uses one Director process with two turns and one each for planning, implementation and independent review. Each recipient reads the scenario and original. Review and fulfillment each inspect the named capture. The ordinary path asserts four physical recipe executions, twenty discovery calls, one mandatory gate, two publication checks and one publication. Restart adds a verifier start and two discovery calls to check applicability without repeating physical proof. Owner observation adds a turn in the same Director process. These are regression assertions on specific worlds, never production limits.

The correction fixture requests gate output so the reviewer can see startup behavior that occurs before the test captures stdout. The gate runs on the base, both attempts and integration. Two task reviews, a confirming verifier, a recovery planner and the second writer account for the five additional starts.

Independent review prompted changes to pin retention, image handling, verifier context, owner observation and spend attribution. Git retention runs after checking authority and outside the database writer transaction. The transaction checks authority again. Refusal at that point can leave an extra local Git ref. Keep these refs with the repository. The Director receives the owner's observation early in the event preview so the answer survives truncation.

An integrated observation run recorded fulfillment in 12 seconds and timed out waiting for the final summary. Both replies arrived in the same Unix second. The worker now refreshes the latest reply on a single Design’s turn-end event. A startup read recovers missed updates when timestamps tie. The membership check avoids loading the delivery and evidence. Regression tests exercise the collision, restart, an already current summary and a shared Director.

Store and Connect tests cover missing mappings, accepted revisions, withdrawal and reintroduction, changed evidence and open areas. The PNG comparison rejects a copied pin and changed pixels in this fixture alone. Live reviewers judge fidelity, simulated inputs and diminishing returns against the accepted representations. The suite cannot establish good taste or real device behavior. No live project was commissioned.
