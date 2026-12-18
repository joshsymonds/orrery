# Journeys · Accepted agreement

[Delivery plan](delivery.md#phase-2--journeys) · 15 December 2026 · `orrery-0668c87/journeys-agreement` · Version 2

The owner answered “Agreed.” to Agreement 2 and Plan 2 (delivery decision 3). The Director moved the R3 cost disclosure into the client Change alone in Plan 3 (decision 4). Decision 5 requested replacement executions and remained unanswered in the archived record. The archived base `797d93f1e75cd57d188d4725aaeed1f10ec77de6` identifies the agreement's original context. The current goal calls for PostgreSQL and preserves the nine Requirements. This record grants no new authority to publish, replace or start executions.

## Freeze fast, offline journeys through real Orrery delivery

On 2026-12-15 the owner asked for “testing and freezing happy path tests, and running them as fast as reasonably possible here” and a deterministic way to verify “what models run where” and that “the system works during happy and sad path functioning”. Make the actual engine deliver local work, time it and fail on regressions across component boundaries. The audit of v0.86.395–444 found useful integration cases in 19 of 24 selected corrective releases. That is a prioritization sample, not a coverage promise. Preserve the owner's 2026-12-11 priorities of model judgment, parallelism after interfaces, compact context and tools for detail.

Build shared Go test interfaces first. Reuse binary integration, provider isolation, driven clocks, local fleet and proof fixtures where suitable. Exercise real external contracts with synthetic independent actors and private Git. Coordinate concurrency with barriers. Capture measurements at the time of each event and avoid assumptions about time across processes. Keep deterministic scripts at the model boundary. Use no live calls for executing the suite. Add cases to the shared registry as they ship. Keep temporary artifacts private. Publish only sanitized evidence.

**P1** · Production interfaces and local substitutes can exercise the behaviors on a Linux development or gate host. Use the narrowest test-only adapter at the external boundary. Report any remaining gap. Preserve production authorization, scheduling, provider protocols and release checks.

No live LLM evaluation, historical corpus product, new model selection or routing policy, production timing service, VM cluster, or graphical client tests in this delivery. Use current production assignment paths, including Models when available. No change to production judgment, owner authority or public defaults.

No promises about exact total timings, fixed prompt text, internal event order among independent operations or model quality.

**R3 cost disclosure** · Routine smoke checks and CI coverage of all registered journeys. Catch broken production wiring before it propagates and keep heavier variations out of unrelated task gates. Added full-check, selected changed-check and CI work. Report measured cost and keep warm iteration fast.

## Requirements and evidence

The claim and conclusion for each Requirement below reproduce the accepted text. Each capture uses judge `judge` with a limit of 1,800 seconds. The command blocks describe the required interface. See the [implementation plan](delivery.md) for what runs today.

### R1 · Private runtime

Run real Orrery binaries locally against a private Git origin, migrated empty store, controller, node, HTTP server and holders. Start from clean private state per case. Reuse existing process, clock, cleanup and provider safeguards. Keep everything inside disposable fixtures with synthetic identities and localhost or private sockets. No personal configuration, production endpoints, credential reads, external pushes, paid turns or actual deployment. Isolation covers spawned shells, Git helpers, hooks and cleanup after abrupt runner death. Build the real orrery and orreryd side by side and launch the public server and daemon as peers from the same fixture supervisor. Deny unapproved external destinations and credential access in the child world even when a tool is missing. Assemble only controlled synthetic projects and scripts. Ship the minimal Go runner, per-case registration including smoke selection, result schema and raw timing events, registered client with retry and reconnect controls, Claude stream-json and Codex app-server executable peers, scoped tool invocation, node control, barriers and driven time needed by the parallel cases. Keep fixture setup, actor execution and independent verdicts distinct. Support focused evidence invocation through scripts/test-journeys prove runtime and an extensible registration interface. Provide a usable command for the first private session.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove runtime'
```

Show a session and a real local Git edit through the shipped runner. Run two isolated worlds concurrently with conflicting identities and benign decoys for inherited credentials, config, hooks, provider paths and destinations. Prove traps untouched, guard unexpected provider access even on ignored exit, no cross-talk and no surviving owned daemon, holder, agent, tmux server or temporary workspace after success, failure or killed runner. Prepare tool dependencies before offline execution. Exercise the minimal runner with both protocols and the real registered client, demonstrating a tool exchange, raw start and end events, reconnection and injected failure reporting. Verify selection of registered smoke tests through the ordinary Go test entrypoint. No dependency on later reporting or journey packs.

### R2 · Conversation

Freeze a conversation through the shared runner and registered device, real public Connect inbox send, receipt stream, conversation watch, acknowledgment and reconnect. Register happy, dropped-stream recovery and misdelivery cases, including a successful conversation in the smoke set. Demonstrate independent verdicts by varying replies against the same fixture and actors.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove conversation'
```

Observe a real user message, matching assistant output, settled receipt and acknowledged cursor. Replay the same message ID across disconnection, show one effect and resume from the client cursor. Fail for missing, duplicated or incorrect output. Run selected and grouped cases with an exact executed list. An empty or unknown selection, skipped assertion, lost child or hung wait fails with the last meaningful observation. Include under the full check and affected changed checks through Go test registration. Verify the selected audience and report test CPU cost.

### R3 · Timing and entry points

Make fast local iteration the default. Provide just happy, just sad, just journeys and a single-case selector. Share builds and immutable fixture preparation, isolate mutable state, parallelize independent cases and synchronize on events. Emit a compact per-run timeline and versioned machine-readable data on success and failure. Capture per-attempt role, model, harness, host, causal identity, outcome, work, queue, script, proof, recovery, setup and teardown times where present. Distinguish measured wall time, controlled time, overlap, unavailable values and unknown waits. Never expose secrets, raw prompts or personal data. Always include registered smoke cases in just check. Run them under just check-changed only when their exercised Go packages, built binaries, fixtures, scripts or other actual inputs are selected, preserving existing whole-tree triggers. Explain cross-package placement in code. CI runs the combined suite on the reviewed source, using the smoke results already run by the full check for that same revision and selecting remaining cases once. Register current cases dynamically against the shared interface.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove timing'
```

Check totals against a known overlapping trace with a retry, an incomplete span and logical clock advance. Measure cold and repeated warm invocation and each phase on the same worker against comparable existing session tests. State build cache and load, report spread and bottlenecks, demonstrate avoided rebuild work and eliminate avoidable fixed sleeps and serialization. Compare labels and timing to observations outside the runner. Preserve a sanitized failure report even on a stalled scenario. Document invocation, costs, debugging and how to add cases. Inspect actual candidate workflow and gate wiring and execute the exact CI journey selection locally on the candidate with the same inputs, listing every expected and executed case. Use nonrecursive checks for full and changed gate selection including unrelated changes. Exercise failure propagation with an intentionally broken smoke assertion. Show CPU seconds in the repository test-budget record. Repeat the combined CI command on the final integrated tree with the complete registry for fulfillment. Report actual post-push CI separately as available, outside the pre-release gate. Record setup and run separately. No fixed wall-clock pass criteria.

### R4 · Delivery

Freeze a complete successful delivery on a tiny project. Starting with the owner request, drive a new Design, proposal, Plan, authorized acceptance and work through production interfaces. Run real planning, writer, gate, review, integration and local release with scripted participants including a Director that judges combined fulfillment. No direct state seeding or stage shortcuts on this path. The writer edits and commits, the reviewer inspects the actual diff and the released code fulfills the original request. Register this case in the mandatory smoke set. Confirm that a failing delivery assertion blocks the full check and applicable changed checks by the shared Go smoke registration. Check without recursively invoking a repository gate. A rerun executes the tested code. Use a real working Director session to author the proposal. Have a registered synthetic owner device begin the precise pair over the trusted public service. Supply an explicit harmless local publication action and postcondition targeting a private bare origin. Never inherit Orrery's deployment configuration inside a fixture.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove delivery'
```

Independently exercise the resulting behavior in a fresh checkout of the privately released revision. Trace accepted Requirement through execution, verifiable proof, released commit and final fulfilled state. Reject stale acceptance and an incorrect output even if a participant claims success. Confirm one publication and correct owner conversation with no stray internal judgment notice. Show each real stage ran on the identified build. Show that an untrusted caller cannot substitute for the owner, stale or refused requests leave no partially started work and the actual release postcondition holds. Show test-budget CPU seconds and that unrelated edits do not newly select delivery. Measure the incremental cost when released.

### R5 · Proof

In that delivery use actual proof discovery, selection, execution, inspection and judgment. Require a named Go test, an ordinary sized broker grant, a named gate with a distinctive limit and the pinned project command environment. Have a scripted verifier fetch its scoped snapshot through the tools it receives and base its return on the evidence. Keep the fixture small, local and free of recursive Orrery gates.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove proof'
```

Observe the named test through the actual verdict, effective limit and environment at launch, correct ordinary admission without a Warden reservation and live authorized reads by the intended verifier. Check discovery and execution even if candidate config differs. Demonstrate failed controls for absent named witness with green package, wrong snapshot identity and missing environment. Map assertions to v0.86.407 required Go names lost in discovery, v0.86.420 sizing mistaken for a reservation, v0.86.424 live stage context unreadable, v0.86.429 snapshot bound to wrong session, v0.86.431 gate limit missing from pinned project, v0.86.434 internal verdict sent to Director and v0.86.435 reviewed command environment missing. Demonstrate sensitivity with a reverted defect or equivalent isolated fault in the real path.

### R6 · Routing

Check deterministic model execution across both supported harnesses through production resolution, including a stored pre-native reviewer, writer and read-only verifier. Compare effective launch with isolated role configuration, explicit restrictions, effort when configured, tools, schema, tool use, structured return, recipient and reported usage. Exercise resumed Codex history spanning pages. Keep compatibility with the independently evolving Models service through its shipped interfaces.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove routing'
```

Capture actual child requests, permitted tool calls and effects through real adapters and compare with configured expectations and recorded results. Cover a native route and Claude, a legacy read-only default and custom restriction, a disconnected resume without duplicating a prompt, and a refused or malformed result. Reject an intentionally mismatched route. Show the old reviewer fault or an equivalent mutation is detected. Do not require unreleased Models code.

### R7 · Recovery

Exercise controller restart and concurrency deterministically. Send through the public inbox while startup adoption is pending after holder spool rotation. Separately hold concurrent real proof inspections at the Git boundary and verify unrelated device reads and work dispatch can progress. Exercise replacement of a stale attempt alongside a live one. Keep these checks narrowly targeted where a complete delivery adds no signal.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove recovery'
```

Prove the same surviving process receives the repeated prompt exactly once from the saved position. Establish the contested reads are actually in flight before allowing the independent work. Show dispatch and device read complete while Git is held, then release and verify current data and stale handling. Force the bad ordering, demonstrate sensitivity to a broken control and distinguish an unmet barrier from a product failure. Preserve existing focused regression tests.

### R8 · Fleet

Run two worker identities through real node and controller processes with controlled capacity and connectivity. Demonstrate parallel eligible work, respect a true prerequisite, and exercise remote-only work when capacity disappears. Distinguish a partition with a surviving holder from a stopped node and from loss of the holder. Drive the real broker and a scripted Warden under contention and a stalled run.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove fleet'
```

Prove overlap using a start barrier and completion ordering for dependent work. Withhold the remote route and show no local fallback. Restore connectivity, reconcile results and account for effects and grants without duplicate commits or lost work. Observe Warden wake, inspect its board via the actual tool and carry out the scripted choice with a check of its effect. Distinguish quiet progress from stall. Report wait and recovery intervals. No real infrastructure provisioning.

### R9 · Repair and parallel work

Freeze the variations that depend on completed delivery behavior. Run a review finding and correction, and a blocked proof handed back to planning. Cover independent task fan-out after a shared interface and combined fulfillment across Changes under their retained proof policies. Check integration against a previously recorded Git conflict resolution. Use the same real delivery entrypoints and disposable release checks as the successful delivery.

```sh
scripts/in-devenv -c 'scripts/test-journeys prove repair'
```

Show the seeded behavioral defect before correction, real review evidence, corrected released behavior and a valid new proof. On a blocked proof replay the recovery event and observe exactly one actionable planner handoff and a successful scripted recovery. Verify independent writers overlap after the prerequisite. Show fresh combined verification rejects partial or stale delivery, respects earlier obligations and leaves the original conflict visible to the integrator.

## Checks

> Keep repository check and check_changed, current proof declarations, architecture and lint checks, normal review and existing regressions. Each named capture runs from the candidate, verifies its case and all mandatory assertions really ran, prints compact sanitized evidence of inputs, outcomes, durations and tested revision, and fails closed on unavailable evidence. Use scripts/test-journeys prove NAME as the focused evidence entrypoint. Include red and green evidence and compare the combined released suite from the final tree. Use project gates on suitable workers. Cases that use active proof policies must pin the private project's own tiny recipes. Preserve production authority checks. A verified product defect that prevents these agreed journeys from passing is in scope for correction through the Plan. Preserve the failing control. The Director adds a focused corrective Change with that proof and holds only the work needing the fix. No assertion weakening, skips or production shortcuts. Return to the owner if the remedy materially changes scope, judgment, public defaults, authority or the accepted criteria. Report test cost when each smoke case ships. Each capture covers registered cases available at its revision, then verify the whole suite together at fulfillment.
>
> Quality Bar: Failing, low-quality, or bad code is unacceptable, but failure to meet a mythic platonic ideal of code or cover literally every imaginable edge case is NOT itself a defect. This bar is FIXED for every epic; write it verbatim — never elicit it, strengthen it, or make it a per-project preference. A defect is exactly one of: a Requirement's named evidence not met; a Must Not Ship entry present; a change outside the task's owned files; a change the contract did not ask for; a violation of the implementer contract's mechanical floor (a suppressed check, a weakened or tautological test, dead code, an unhandled error); an assertion its declared gate finds does not hold; or a security or data-loss failure with a reachable precondition that the change itself introduces. Everything else the orchestrator or a reviewer notices is an observation — it may be recorded in the Decision Log and the report; it never becomes work during the run. The craftsmanship asked of the implementer is one line: simple, foundational, secure; match the surrounding code.

## Release

Publish each Change by the repository's existing five release steps, pushing main and a signed tag, pinning nix-config, updating controller services and rolling out nodes as configured.

**Target** · Orrery repository, release tags, nix-config and configured installations

**Undo** · Revert through a follow-up release. Already published tags and past CI runs remain. The test journeys themselves publish only to disposable local origins.

A usable private session runner ships first. Conversation, delivery, model, recovery and fleet cases become available independently. Conversation and successful delivery add smoke checks as they ship to just check and relevant changed gates. CI wiring and local reports ship with conversation. Report measured CPU and elapsed costs as these land. The suite never updates live services.

## Alternatives recorded at agreement

* Dedicated NixOS virtual machines for all journeys. Additional startup work for everyday process and protocol coverage. Reconsider when kernel isolation, reboot or real service-manager behavior is necessary.
* Begin with live model comparisons. Provider variation obscures deterministic wiring regressions and adds cost. Reconsider when the delivery suite is stable and a separate live evaluation is authorized.

## Provenance

Read from the 17 December cutover backup, `contract_versions` at the contract and version above, and `delivery_decisions` rows 3 through 5. The [delivery plan](delivery.md#phase-2--journeys) links these to the original presentation and answer. The working directory and contact identifiers are omitted.
