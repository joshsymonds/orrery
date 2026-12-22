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
