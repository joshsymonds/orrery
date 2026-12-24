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
