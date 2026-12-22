# When the work finished but the Change stood still

21 December 2026 · [Tracker](../../plans/delivery-rebuild.md) · [First comparison](delivery-rebuild.md) · [Decision 0013](../../decisions/0013-demonstrated-behavior.md)

These experiments use private PostgreSQL stores, real controller and fleet processes, Git repositories and scripted model peers. No live trial data is needed. Use the development shell and set `ORRERY_JOURNEY_OUTPUT` to an absolute private directory for the per-case reports.

## A3 · A split can leave every report waiting

`scripts/test-journeys case delivery-stalled-all` builds on the original stall. The Planner splits T1 into a renderer and accounting. It leaves every consumer waiting on both. Daily and weekly need only the renderer. The greeting genuinely needs accounting too.

At `f1dbb5a12` the comparison lacked this case. The first fixture sent a null dependents field and the next Planner turn was a refusal. No recovery credit. An empty array expresses the intended split. The next run also exposed a counting error in the fixture. Without the weekly writer, both its checkout read and its ancestry check disappear. The corrected case landed at `53ff6054b`.

At `08ddadb95` the observer also compares Git before and after the split, before either child can land. Both children start on that same revision. Their failing witness IDs differ from each other and from the parent's misleading pass. The parent receives no successful candidate observation. Only a real integration moves the branch. The fixture observes the private Git ref update to release the accounting writer even though no report writer can start.

The next recovery decision sees the renderer integrated, accounting parked, all three waits and the failed assertion. The observer builds the actual integrated revision. Neither accepted example works. There are seven model starts (one Director, four Planner, two writers), three package gates and six other Go test processes. A split alone delivered nothing. The passing Journey means the experiment exposed the bad choice, not that a live Planner would avoid it.

## A3 · A restart could strand an already checked commit

The failing trace at `7b867adb9` showed T5 in implementation while the fixture deliberately held T6. Under a private diagnostic with three concurrent copies of `delivery-detour-restart`, one stalled in the first group and two in the next. T5's physical gate exited 0 and its implementer had ended with seven checks. T6 remained in its turn. In both failures inspected with a read-only query, the interrupted build call was still open. Each had exactly one outstanding item, a follow (kind 38). The call sequences were 20 and 21 in separate stores.

```sql
SELECT h.seq, h.call, i.kind
FROM epic_host_calls h
LEFT JOIN host_inbox i ON i.owner_epic = h.epic AND i.owner_seq = h.seq AND i.settled IS NULL
WHERE h.outcome = ''
```

The controller stopped after starting a writer and before ending the call that drove the build. The subscription outlived that call. Startup treated it as unfinished work that would eventually settle the call. The restored step could finish, but the interpreter saw the Change as busy. The held writer depended on consumers that only that interpreter could start.

* `1a383ca93` separates a session or gate stream from the lifetime of its launcher. The focused regression previously left the drive open and scheduled zero checks. It now schedules the next check while the same writer is still running.
* `3680a7660` exposed the upgrade case. A previously stored follow could still hold a dead call open. `8bbe99ee4` disregards that linkage on startup and result routing without altering the stored history. A pending launch alongside the follow still keeps its call open.
* `86cf3bde6` records a stopped Journey's task and step projections together from the owner API. This includes the check counts and holds. The SQL probe, daemon logs and private gate wrapper used for localization are absent from the verdict.

Reproduce the deterministic boundary with `go test -p=1 -parallel=2 -count=1 -run '^Test(RestartWithLegacyOwnedFollows|RestartDrivesEpicWhileWriterLives|ResultWakesOwnerDrive)' ./internal/store ./internal/interpret` and the black-box path with `scripts/test-journeys case delivery-detour-restart`. All three concurrent diagnostic copies finished after the fix, each with nine starts and ten package gates. The shortened 75-second diagnostic window served only to inspect failures. The registered test retains its original timeout. This small experiment supplies no reliability percentage.

Fable's first review found that a projected owner alone could not establish how a late result is routed. `TestLegacyGateFollowCannotSettleLaunch` failed against `1a383ca93` when the follow called the launcher's callback. With the upgrade fix the same Keeper test preserved both items on startup, left the pending launch open on the follow result and routed the launch result to its owner. The [host drive contract](../../contract.md#workflows) records the independent startup, step and node-check wake paths. A stream end alone has no authority to settle another operation. The review also prompted mutations of both child bases and the parent’s candidate evidence and removal of a redundant verdict.

## B1 · An unchanged failure and a fresh measurement

The unchanged handoff and the request for another sample start from the same failed accounting capture. Both first move the work onto the renderer. That move changes the inputs and warrants a new baseline, gate and candidate run. Then the writer returns the same commit again on the same inputs.

At `7b867adb9`, this unchanged return spent another gate and another accounting capture. At `c50d2404e`, the controller returns the attributed failure with four gates and four accounting captures in total. The Orchestrator can explicitly request `remeasure: true` on a rerun. The control spends five of each and still observes the failure. Neither path advances without successful mandatory checks. A changed input, interrupted run or different kind of failure gets no automatic equivalence. The writer interface is unchanged.

The two paths both start one Director, five implementers and nine Planner processes. Two fewer test processes saved **zero model starts** here. This is evidence for the physical reuse boundary. It leaves decision and writer costs visible for the Change lead experiments. The receipt query now selects matching task, generation, phase, slot and revision in SQL. There are still separate reads at handoff and before capture. No database speedup was measured.

Fable's second review exposed lost sampling through a grant or resume, an early return before the new step was recorded, and refusal of an explicit false outside the rerun branch. The regressions at `67760083f` pass with `328065a9c`. The history retains prior decisions, including those recorded with the earlier schema.

## Integrated comparison

Run `scripts/test-journeys prove delivery-rebuild`. All 14 cases and 281 assertions passed. The restart and uninterrupted cases use the same nine model starts, 31 Go tests and ten package gates.

The reviewed comparison at `c50d2404e` ran with three concurrent cases. The table counts actual processes. Director prompts can share one process, as can successive writer turns. Tool commands are starts by the scripted peers. They exclude controller launches and independent observer work. The Go test count includes capture, recipe, gate and checkout test processes. It excludes builds and CLI example executions. Elapsed time includes setup and teardown.

| Journey | Result | Model starts | Peer commands | Go tests | Package gates | Prompt bytes | Seconds |
|---|---|---:|---:|---:|---:|---:|---:|
| `delivery-detour` | Pass | 9 | 99 | 31 | 10 | 104,916 | 49.48 |
| `delivery-detour-daily-required` | Pass | 9 | 101 | 31 | 10 | 105,638 | 50.58 |
| `delivery-detour-extract` | Pass | 4 | 9 | 0 | 0 | 55,423 | 13.69 |
| `delivery-detour-long` | Pass | 9 | 99 | 31 | 10 | 105,633 | 31.29 |
| `delivery-detour-repairs` | Pass | 11 | 111 | 33 | 12 | 118,857 | 50.23 |
| `delivery-detour-required` | Pass | 9 | 101 | 31 | 10 | 105,626 | 50.72 |
| `delivery-detour-restart` | Pass | 9 | 99 | 31 | 10 | 104,916 | 49.39 |
| `delivery-policy` | Pass | 17 | 131 | 14 | 1 | 127,993 | 51.44 |
| `delivery-policy-retry` | Pass | 19 | 134 | 14 | 1 | 159,610 | 56.34 |
| `delivery-stalled` | Pass | 8 | 25 | 10 | 3 | 119,399 | 23.87 |
| `delivery-stalled-all` | Pass | 7 | 22 | 9 | 3 | 112,874 | 28.08 |
| `delivery-stalled-remeasure` | Pass | 15 | 29 | 15 | 5 | 260,207 | 36.0 |
| `delivery-stalled-retry` | Pass | 15 | 29 | 13 | 4 | 260,155 | 34.24 |
| `witness-retry` | Pass | 15 | 109 | 14 | 1 | 152,664 | 52.34 |
