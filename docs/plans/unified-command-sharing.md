# Sharing scheduled commands and reviewed checks

## Goal

A worker, Director or Orrery requests an outcome once, without identifying a producer. Orrery resolves equivalent demand. Warden admits and charges each physical execution once. Every caller has its own command ID, cancellation and result. Only proof's existing receiver checks can award evidence.

## Merge plan

1. Start at 1644db9bc and bring in work/command-sharing through e98de488b. Keep legacy watches, one producer per live action, separate notifications, withdrawal and recovery. Preserve the reviewed take_main and integration policy pins on main.
2. Keep proof.Measurement and its two trusted reporter seals in the existing proof coordinator. For immutable streams, hash the actual operator declaration and retain the limit, estimate, host and permission scope. No synthetic proof manifest.
3. Make a project check a first-class command request through the existing CLI and MCP start/wait/result path. Resolve the named check against the Change's reviewed binding and frozen candidate. Use a distinct semantic invocation for a check summary. A literal just check promises stdout, side effects and exit status that a phase with multiple recipes cannot reproduce. Leave literal shell work independent unless its complete effects and streams are established. No caller supplies a join ID.
4. Attach authorized check consumers to the existing composition execution, including a live reservation, via its exact stage activation. Use the same validated progress and gate decision as Orrery. Record the exact activation digest. End interrupted observers without confirmation and leave reconciliation to proof recovery. Never start a competing proof driver or create proof from command output. Refuse missing, ambiguous, stale, overridden or fresh-only identities. Return a bounded check summary only to authorized callers. A command leaving cannot cancel the stage owner's demand.
5. Exercise concurrent joins, mismatches, authorization, disconnect, restart, cleanup, failure and invalidation. Prove check delivery uses the real stage decision and causes no extra admission. Preserve check_changed, explicit samples, reviewer commands and per-receiver judgments. Update agent instructions. Keep this branch local until reviewed for release.

## Review decisions

Fable identified that a composition measures a provisional merge after the resolver has returned. That result cannot cover a writer's checkout. Expose the existing task-gate through a separate early request for the assigned writer's next return. Retain HEAD, ownership, assignment and stage checks. Inspect the gate again at return, even after early success. Only the interpreter can confirm composition progress. Observers receive no artifact or proof membership.

A sealed command lacks reporter seals. Keep the command outcome distinct from a verification judgment. Use the normal command lifecycle for all callers, with no joining by name, no second physical scheduler and no matching by a moving branch tip.
