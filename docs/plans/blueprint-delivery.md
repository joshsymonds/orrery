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
