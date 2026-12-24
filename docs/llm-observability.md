# LLM observability agreement and acceptance evidence

Base `25746853ce89463dd3d79307e23061d933a4f90f` (v0.88.2). This standalone Change instruments existing boundaries for conversations, steps, helpers and Delivery. No workflow opt-in, Review-specific lifecycle or account routing changes. The [ledger contract](usage.md#12-execution-observations-00010) defines inspection, unknowns and recovery.

Keep spend on finalized request IDs. Tie native reports to the emitting execution before grouping. Keep Claude's potentially overlapping reports secondary. Observe controller operations at commit and external events at receipt. Allow incomplete traces when an observation fails. Only bounded vocabulary reaches Prometheus. No model judges significance for this instrumentation.

## Acceptance journeys

The tests use isolated PostgreSQL and SQLite stores, real manager, holder, driver and Usage service, with a local scripted app-server. The first and second calls each start one read-only step and one turn. No live model, customer data or Delivery records are required.

| Journey | First meaningful failure | Passing evidence |
|---|---|---|
| `TestInferenceUsageJourney` | The API omitted the reported reasoning subset. | Two identical reports from the research step produce one advance. The API returns 25 uncached, 15 read, 8 output including 3 reasoning, a known list cost and unknown billed cost. |
| `TestInferenceUsageJourney/restartReplayAndInterrupt` | The model read gave research both advances. The session read gave verify both steps. The incomplete sample disappeared. | Stop the first process, writer, manager and ledger. Reopen on the same stores. The verify step replays the first counters, sends an incomplete sample, advances input by one and ends interrupted. Only the new advance belongs to verify. Its output is 0. The partial report has NULL output, no price or request. No tool, check or retry appears. Independent reads add no launches or turns. |

The second peer deliberately reuses the thread across distinct steps. This tests restart with replay, not a physical machine crash or a provider's real behavior. The usage reads use Connect over HTTP. No timing threshold is an assertion.

## Supporting fixtures

| Tests | Red observation and green assertion |
|---|---|
| `TestInferenceGateway`, `TestInferenceConcurrentAdmission`, `TestInferenceStreamAndAttribution`, `TestInferenceMissingFields` | Initially no trace, later no binding and missing counts collapsed to zero. Now routing, capacity, errors, cancellation, stream completion and ambiguous binding have distinct evidence. |
| `TestInferenceNativeReplay`, `TestInferencePartialCounters`, `TestInferencePartialReports`, `TestInferenceClaudeSuperseded` | Missing trace, missing fields indistinguishable from explicit zero and missing supersession. Now replay adds no duplicate spend and optional fields survive. |
| `TestExecutionTraceRestart`, `TestInferenceHeldStep`, `TestHelperTrace` | Absent launch, retry, summary and helper links, then two check intervals for one stage. Now distinct concurrent step intervals and parent links survive writer restart. A real held Claude fixture accounts for both prompts. |
| `TestInferenceRecoveryAndOverlap`, `TestInferenceMetrics`, `TestInferenceMigration` | Missing elapsed view, unfinished write reported as active and unknown queue time treated as elapsed. Now rollback leaves incomplete evidence, counters stay bounded, overlapping tools contribute 30 ms and the Down to 9 and Up preserve historical spend. |

Focused Go runs passed across ledger, gateway, telemetry, enginehost, Codex, provider bridge, server and daemon. The annotated Release and local verification logs identify the published revision and final checks.

## Independent Review and single correction

Opus step `6cf5044ebd0bc10c665a5cb43c262f1d` reviewed Candidate `f85280479d9fa0d4f5f0009786c577c3e09ff86b` on vermissian. Eight findings were reproduced in isolation. All eight received changes in one round.

| Findings in return order | Reproduction and disposition |
|---|---|
| 1 and 6 | `TestInferenceQueued` showed a self-started turn completing queued work and output assigned before a take. Require a started turn for implicit attribution. |
| 2 | `TestInferenceHeldStep` saw only one of two mid-turn retries resume. Queue retries with consumed offsets and preserve ordering across coalescing. |
| 3 and 4 | `TestInferenceBilling` saw unknown billing on a free seat and unknown list cost for token counting. Keep both zeroes. A partial generation keeps measured input and leaves the total price unknown when the final output count is absent. |
| 5 | `TestInferenceQueued` closed a second wait when the first was withdrawn. Carry answer identity alongside the committed operation. A cleared display question alone closes nothing. |
| 7 | `TestInferenceHelperDeadline` recorded cancel for timeout. Classify the returned error to distinguish deadlines, cancellation and launch failure. |
| 8 | `TestInferenceIncompleteBridge` lost input with reasoning and omitted output, and classified empty usage as partial. Preserve the report with nullable fields and separate missing usage. |

The focused reproductions passed after correction. The first full race run also identified two aggregate expectations in `TestUsageSourcesLedger` that omitted the new report counts. Their original spend and token assertions remain intact. An unchanged holder process-exit assertion failed once and passed ten focused race repetitions.
