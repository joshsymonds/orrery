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

The following measurements are private runs on Vermissian on 19 December 2026. Prompt bytes sum the submitted prompts, including repeated turns. They do not predict token charges, cache hit rates or the quality of live judgments. The peers are deterministic. Each world has a real PostgreSQL store, controller, owner client, processes, Git repositories and commands. The matching and mismatch runs used `0f1bf6c13`. The recovery run added the restart fixture on top of `4f24b2cb8`.

| Journey | What the test observed | Model starts | Prompt bytes | Elapsed |
| --- | --- | ---: | ---: | ---: |
| blueprint-delivery | The published CLI matched the original. The Director judged the retained output. Color stayed open. | 4 | 76,478 | 14.05 s |
| blueprint-mismatch | Every written test passed. The example called for an exclamation mark the program omitted. The independent finding left both destination refs untouched. | 4 | 74,649 | 11.34 s |
| blueprint-restart | The replacement reviewer read the same observations and original after interruption. Publication occurred once. | 5 | 100,436 | 17.57 s |

The normal path uses one Director process with two turns and one each for planning, implementation and independent review. It adds two reads per recipient for the scenario and its original. Review and fulfillment each inspect the named capture. No new model is required to grade each file. The normal path asserts four physical recipe executions, twenty discovery calls, one mandatory gate, two publication checks and one publication. Restart adds a verifier start and two discovery calls to check applicability, with no extra physical proof execution. These are regression assertions on specific worlds, never production limits.

The mismatched world ends at the blocked release. The matching world demonstrates the correction from the original failing greeting. The existing correction and overlapping delivery cases exercise replanning and shared integration. Store and Connect tests separately cover missing mappings, accepted revisions, withdrawal and reintroduction, owner-only observation, changed evidence and open areas. The Director guide and reviewer prompts cover illustrative styling, simulated inputs and diminishing returns. They cannot establish good taste or real device behavior. Verify those against the owner's actual examples when commissioned. No live project is commissioned by these tests.
