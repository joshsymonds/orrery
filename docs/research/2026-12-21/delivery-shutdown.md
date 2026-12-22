# Shutting down with an unreachable worktree host

These are focused daemon and engine tests. They use local Git worktrees, PostgreSQL, controlled host calls and deliberately arranged state. The daemon test starts with a completed capture awaiting cleanup. These checks isolate shutdown ordering. They do not count as an unseeded end-to-end fleet Journey.

## Why shutdown stalled

A node check or capture can outlive its caller. During normal operation it still has to remove its checkout and preserve the outcome. During shutdown, a host that can no longer answer left that removal waiting forever. A separate deadlock remained after making cleanup interruptible. A capture retiring a shared checkout held the lock needed by gatherers and proof work. The daemon waited for those users before closing captures.

## Observed outcomes

* At `3c3a8a8bd` a completed node check retains its result, output and module and clears its holder. The module read happens before launch. An interruption before launch leaves the check for a restart. A live gate keeps its original grant across an interrupted restart. Both launch once.
* At `f20c6f12e` a completed capture retains its result and leaves shared cleanup pending. A restart retires that checkout without another capture. An unlaunched capture can launch once. A failed removal of a capture's own legacy worktree retains the output and artifact and records the existing unsuccessful outcome. Ordinary caller cancellation still allows cleanup.
* At `a6478a2e0` the daemon signals shared removals to end before waiting on flow or gatherers. The later capture shutdown still records results. Pending cleanup survives the stop.
* The same hang occurred during creation of a checkout. Git created it and the host withheld the reply. At `6f76b5bb4` the gatherer was stuck in `captureTurns.hold` while another capture was in `addWorktree`. At `bd32cb2e8` the queue mutex covers only local turn state. A separate semaphore serializes Git changes and lets a cancelled caller leave without stopping another caller's operation. Proof cleanup includes its wait in the existing removal deadline. The gatherer closed, the original reply arrived and the capture ran once.

## Reproduce

Before the first fixes the blocked cleanup cases exceeded 20 seconds. Before the daemon ordering change, the gatherer and daemon cases timed out at 30 and 90 seconds respectively. On `6f76b5bb4` run the following in the development shell to reproduce the lost acknowledgment, then run the race checks at `bd32cb2e8`.

```sh
go test -timeout=15s -count=1 -p=1 -parallel=2 -run '^TestGatherersCloseBehindAnUnansweredAdd

An interrupted removal can leave an ended node check's checkout or a legacy capture checkout on disk. Some shared checkouts wait for another capture or release at the same revision. No new sweeper runs. Git checkout changes remain serialized, so a slow host can still delay an active caller. Clearing a holder can still wait up to ten seconds. Verify lost communication around real launch and completion, artifact reads, holds and unrelated work separately in C1.
 ./internal/enginehost
go test -v -race -count=1 -p=1 -parallel=2 -timeout=150s -run '^Test(ShutdownEndsTheRetirement|GatherersCloseBehind|CapturesRunOnPastEnd|CapturesCloseEnds|WorktreeAtReleaseEnds|NodeChecksCloseEnds|NodeChecksCloseLeaves|NodeChecksRemovalOutlives|EvidenceCaptureReadopt|CaptureWorktreePerCommit|ProofPhysicalConcurrentCleanup|ProofCleanup|.*RetiredProof.*)' ./internal/enginehost ./cmd/orreryd
```

At `bd32cb2e8` all 25 selected top-level tests passed under the race detector. The revised wait affects both concurrent checkouts and restart. Recheck those two interactions with `scripts/test-journeys case delivery-paired-neighbor` and `scripts/test-journeys case delivery-correction-regression`. The neighbor passed all 19 assertions with six starts and 79 participant commands. The interrupted review passed all 22 with 16 starts and 90 commands. The work counts match [the pair](delivery-paired.md) and [the correction](delivery-correction.md) before this change.

## Limits

An interrupted removal can leave an ended node check's checkout or a legacy capture checkout on disk. No new sweeper runs. Clearing a holder can still wait up to ten seconds. Verify lost communication around real launch and completion, artifact reads, holds and unrelated work separately in C1.
