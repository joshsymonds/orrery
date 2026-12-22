# Interrupted fleet work and private publication

22 December 2026 · [Delivery rebuild C1](../../plans/delivery-rebuild.md) · base `69262c4d3`

Run these from the clean checkout in the development environment on Linux. The tests start private PostgreSQL, controllers and processes, use scripted model responses and create their own origins. Keep the reports private. `ORRERY_JOURNEY_OUTPUT` can name a parent directory for them.

```sh
scripts/test-journeys prove delivery-interruption
scripts/test-journeys prove delivery-publication
just preflight 69262c4d3
```

## Lost contact

In `delivery-interruption-launch` one Director requests a worker while its link is down. In `-effect` the worker appends a line before the cut. In `-hold` the owner holds that step during the loss, restores contact and nudges the same worker. Each worker's file must have exactly one line. The second Director dispatches, runs and reads back its worker's completed step entirely within the other member's outage. The hold has to survive a late return. Ignoring holds in a temporary mutation caused the nudge to fail, even though the status flag still showed held. Thirty altered traces test the independent observations.

The three cases use 16 starts apiece. Two Directors, two workers and two return judges do the delivery work. Four closure decisions, two purposes, two titles and two headlines account for ten starts. Each Director has another turn. The hold adds one worker prompt. Four Director commands and two worker commands run in each case, with zero Warden decisions. `50e1d4206` exposed that the first controls did not require the supporting work counts. `c9d933deb` requires them too.

Short link failures use separate homes on one sandbox filesystem. They do not cross offline expiry. The step label in the hold case does not name a stored Change. The group case below uses a real Change pause. Neither proves that a Change pause made during a partition survives a prolonged outage. The launch cut precedes host preparation. Two focused `TestLaunchReportRedelivery` cases use the real node work loop with a counting host to check a dropped launch report before reconnect and duplicate delivery during a pending report. `TestCodexFleetSingleHandshakeOnRedelivery` checks the real holder. The full Journey cannot drop just the launch reply.

## Who can publish

* **Interrupted review.** `7799999cc` stopped the publisher for missing proof when the owner paused the other member during review. The group had no complete verdict. `183594bfc` rechecks selection before stopping the publisher. Missing proof on an intact selection still stops it. A running or possibly accepted effect still needs reconciliation. In `delivery-group-hold` the controller records a stopped peer review, both individual gates and both combined gates ran, and the Shipper offers the original greeting tip alone. A fresh verifier approves that tip. Check the private checkout and observe the held Change through the first publication. This does not exercise its later resume or combined fulfillment.
* **Two refusals.** At `471c94587` both individually green contributions stopped after their combined commit failed the farewell test. There was one Shipper start. Now a current admitted refusal waits for the peer verdict. When both members refuse, retire the candidate and let the Shipper choose again with the combined evidence. A passing peer leaves the failing Change's own stop in force. A neighbor pushes while the Shipper answers. Reject the stale answer, preserve the neighbor, merge, gate, review and ship just the greeting. The farewell still fails against the new greeting. Its planner ends in an explicit wait for correction. This proves isolation through the first safe publication.
* **Lost acknowledgment.** A hook holds Git after the private origin accepts each ref and before the client gets its answer. Interrupt main and the signed tag in succession. With the holder alive, require the restarted controller to report the step running while the Git command is still open. Without it each replacement step observes the existing ref. The two replacement starts add four discoveries to reestablish authority. The fixture also interrupts the pin. Verify two effective ref updates, signature, final refs and five completed steps in one attempt. Removing the existing-tag check in a temporary mutation produced an extra tag. A no-op push leaves the refs unchanged. Fable identified this gap in the first controls. `10e36985a` adds client-side Git Trace2 to require exactly one push each for main, tag and deployment pin. Require a positive read of the release token at the hook. A stored running state alone cannot establish the instant a holder reattaches. The test uses the ordinary broker. A fleet-ruled lost publication requiring explicit reconciliation is outside the fixture.

## Review

Fable found that selection withdrawal lost the concurrent proof refusal and that the scripted offer and approvals needed independent witnesses. `6605ddb81` exposed the missing refusal. `cbb03fa96` keeps it, compares the offer to the observed tip, reads the paused Change and checks each verifier's launch identity against its own controller step. `5f734835c` reproduced stale Director evidence and repeated gate output. Only admitted failures matching the current agreement, attempt, round and combined revision can support a shared refusal. Keep the output with its original node check. Index check IDs, exit status, timeout and distinct excerpts in the journal. Quote the excerpts once for the Shipper. Read only the peer release, gate declarations and current receipts when considering a failure.

`c86721c01` reproduced a lost wake after restart. A normal full pass visits both Changes and hid the problem. A fresh runner must reconstruct the waiting member's interest from the queue before returning. After startup only the peer completion and resulting wake-ups can drive the test. `72100eda5` passed that control and one that pauses the passing peer before the other gate fails. A pass still isolates the refusal. An unsettled peer no longer hides another peer's recorded pass. A group with three active contributors remains to be exercised end to end.

The Shipper sees a bounded excerpt. The original merge-gate output remains on the controller. The existing step-check tool cannot read these standalone node checks. A scoped reader for a Shipper to page larger logs remains open. No additional read authority was granted here.

Two early versions of the failed-group test timed out in daemon teardown with a planner still active. The final test waits for the decision to settle before teardown. It leaves cancellation during that turn unproven. See [shutdown controls](../2026-12-21/delivery-shutdown.md).

## Work and cost

The CLI control and two interrupted variants have a Director, Planner, Engineer, specialist and eleven verifier starts apiece. The two publication interruptions add no model starts. Both two-Change controls have a Director, two Planners, two Engineers and two verifiers. The overlap case uses a Shipper and an integrator. The grouped case makes two Shipper decisions instead. The hold adds a third decision and interrupts one verifier. The failed pair uses one Director, three Planner starts, two Engineers, two integrators, one verifier and five Shipper decisions. Those decisions wait for the second contribution, group the pair, reconsider the refusal, refresh after the competing push and then consider the remaining member.

All ten cases passed. Fleet rows come from `f0cd475c7`. The remaining seven come from `f25160bcc` with Trace2 and the group recovery budget. Report the sum of the two observed package gate types. Participant commands exclude fixture commands, physical gates and Git release steps. The last two columns are measurements only. Wall time uses `timing.wall` in each private report. These concurrent runs do not establish a speed difference.

| Case | Checks | Starts | Prompts | Commands | Discoveries | Recipe runs | Gates | Go test calls | Prompt bytes | Wall s |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| `delivery-interruption-effect` | 10 | 16 | 18 | 6 | 0 | 0 | 0 | 0 | 9110 | 1.92 |
| `delivery-interruption-hold` | 11 | 16 | 19 | 6 | 0 | 0 | 0 | 0 | 9236 | 1.96 |
| `delivery-interruption-launch` | 10 | 16 | 18 | 6 | 0 | 0 | 0 | 0 | 9110 | 1.77 |
| `commission-cli` | 21 | 15 | 16 | 122 | 68 | 11 | 3 | 17 | 120701 | 73.64 |
| `commission-grouped` | 17 | 9 | 10 | 110 | 44 | 8 | 4 | 19 | 101876 | 27.55 |
| `commission-overlap` | 16 | 9 | 10 | 111 | 44 | 8 | 3 | 19 | 104358 | 47.35 |
| `delivery-group-failure` | 16 | 14 | 16 | 49 | 12 | 2 | 6 | 15 | 132900 | 47.64 |
| `delivery-group-hold` | 15 | 10 | 11 | 40 | 18 | 4 | 4 | 15 | 102660 | 46.47 |
| `publication-cut-lost` | 24 | 15 | 16 | 122 | 72 | 11 | 3 | 17 | 120705 | 60.88 |
| `publication-cut` | 24 | 15 | 16 | 122 | 68 | 11 | 3 | 17 | 120706 | 44.79 |

For the failed pair there are two individual gates, two checks of the failed combination under distinct authority, one check after the competing push and one on the remaining contribution against the new greeting. Only the greeting reaches release proof. The hold case ends after the first checked publication. Its four gates cover the individual tips and both owners on the original combination. The CLI control includes a pin interruption in all variants. Its 68 discoveries and the ten auxiliary starts in each fleet case remain efficiency work before D1.

The fleet run used 23.3 CPU seconds across the whole command. The seven-case publication run used 447.1 CPU seconds including focused checks, builds and startup. Neither includes live scheduling queue time. Both ran directly with bounded resources. The private fleet model and Warden counts describe these fixtures only.

## Additional checks

Use the ordinary merge and Shipper controls because the merge result now distinguishes an admitted failure from interrupted or obsolete work. The first command passed at `72100eda5`. After the final lint refactor, the last two commands passed at `ec7e6b055`. The failed interaction retained all 16 checks and the same work counts.

```sh
go test -p=1 -parallel=2 -count=1 -timeout=180s -run '^Test(ShippingWake|Shipper|MergeGate|OrdinaryMerge|ReleaseSpecialistReceivesMerge|MergeReceipt)' ./internal/interpret ./internal/store
go test -count=1 -timeout=120s -p=1 -parallel=2 -run '^Test(GroupFailure|ShipperIsolatesFailedGate|ShipperPeerReviewInterrupted|OrdinaryMerge|MergeGateEvidence|MergeReceipt)' ./internal/interpret ./internal/store
scripts/test-journeys case delivery-group-failure
```
