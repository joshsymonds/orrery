# Sharing scheduled commands and reviewed checks

## Goal

A worker, Director or Orrery requests an outcome once, without identifying a producer. Orrery resolves equivalent demand. Warden admits and charges each physical execution once. Every caller has its own command ID, cancellation and result. Only proof's existing receiver checks can award evidence.

## Merge plan

1. Start at 1644db9bc and bring in work/command-sharing through e98de488b. Keep legacy watches, one producer per live action, separate notifications, withdrawal and recovery. Preserve the reviewed take_main and integration policy pins on main.
2. Use proof.Measurement for canonical physical equality. Share the construction and validation of the physical seal and receiver seal. Keep permission, host, deadlines, estimates and freshness outside the physical match. An audited immutable streams command has no proof authority. Never manufacture a reporter credential from argv.
3. Make a project check a first-class command request through the existing CLI and MCP start/wait/result path. Resolve the named check against the Change's reviewed binding and frozen candidate. Use a distinct semantic invocation for a check summary. A literal just check promises stdout, side effects and exit status that a phase with multiple recipes cannot reproduce. Leave literal shell work independent unless its complete effects and streams are established. No caller supplies a join ID.
4. Attach authorized check consumers to the existing composition execution, including a live reservation, via its exact stage activation. Use the same validated progress and gate decision as Orrery. Recover by durable identity and reread on progress or restart. Never start a competing proof driver or create proof from command output. Refuse missing, ambiguous, stale, overridden or fresh-only identities. Return a bounded check summary only to authorized callers. A command leaving cannot cancel the stage owner's demand.
5. Exercise concurrent joins, mismatches, authorization, disconnect, restart, cleanup, failure and invalidation. Prove check delivery uses the real stage decision and causes no extra admission. Preserve check_changed, explicit samples, reviewer commands and per-receiver judgments. Update agent instructions. Keep this branch local until reviewed for release.
