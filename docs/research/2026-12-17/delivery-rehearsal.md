# Phase 1 delivery measurements

17 December 2026 · [Delivery plan](../../plans/delivery.md) · [Reproduction](../../proof-replay.md#delivery-rehearsal) · [Initial audit](deletion-audit.md)

These private tests stop at different boundaries. Their counts cannot be added together to estimate one delivery. Database call counts refer to the operations under test. End-to-end query volume, provider billing, actual cache hits, time to first writer and time to acceptance remain unknown. The owner moved those observations from a production trial to isolated Journeys runs ([Return to service](../../plans/delivery.md#return-to-service)).

## Work removed and work retained

| Controlled input | Earlier path | Current path | What still has to happen |
|---|---|---|---|
| [45 Warden offers, then 39](../../../internal/enginehost/member_batch_test.go) | 84 individual demand lookups | Two grouped demand reads | Two Warden steps. Recheck current demand before applying decisions. |
| [Inspect 16 proof bindings](../../../internal/store/proofstages_test.go) | 16 stage history queries | One query for latest progress | Validate the stage identity, obligation, receiver and progress. |
| [Five publication positions](../../../cmd/orreryd/proof_work_test.go) with two unchanged source checks | Five grouped launches and 25 verifier starts | One grouped launch and five verifier starts | One selection, two applicability decisions, two reviews. Each publication effect still checks current authority. A changed measurement adds a launch. |
| [Two Changes and two Requirements](../../../cmd/orreryd/prooffulfillment_test.go) | Four inventories, four launches | Two inventories per pass, two launches with reuse | Each claim still gets its own review. The same observation can support one claim and disprove another. |
| [Stale partial Warden decision](fleet-responsiveness.md) | Five-second delay before considering an unrelated command | No retry timer for the vanished offer | The interrupted answer still requires recovery. The command starts once after capacity becomes available. |

## Publication evidence

[Release source tests](../../../cmd/orreryd/proof_work_test.go) exercise the decision and queued launch separately at each of five publication positions. In the real recipe inventory case a sibling ships after the first step. The unfinished Change retains the same source inputs. Two obligations use one selection, two applicability judgments, two reviews and one launch. Removing the discovery response blocks launch. An unsuccessful reuse probe during a decision leaves the affected obligation due for fresh proof.

In the two-gate case, the second binding borrows the first binding's observation. On `03aea33e7` step two added one launch and three judgments. The [source lookup](../../../internal/store/proof_release_source.go) now follows the producer within the same registered earlier activation. Five steps take one launch and two selections, two applicability judgments and two reviews. Withdrawing the activation while queued refuses publication and requires a new launch and both gates' judgments. A changed manifest also blocks launch. Launch authority still comes from the current selection and the current review.

A successful reviewer answer with an unresolved uncertainty stops at both the pre-publication and published positions. The reviewer prompt now reserves that field for blocking uncertainties and directs caveats to the reason. The queued probe control distinguishes a missing measurement from a measured difference. Both refuse to launch. In the missing-measurement case a scripted planner resumes on a new attempt, which changes publication history. The total rises from one launch and five verifier starts to two launches and ten starts.

## Collector wake and recovery

The [wake tests](../../../cmd/orreryd/fulfillment_wake_test.go) reproduce the extra collection on the earlier wiring. Two shipments triggered one pass. After two launches the queue contained both Change IDs again, even with both reviews successful. With the step supervisor reconciling interrupted reviews the same two IDs returned. Separating step callbacks alone left four notifications from placement and capture writes.

The collector now receives committed delivery events and member readiness. Neither pass queues another collection. An external wake after interruption finishes the two missing reviews while physical launches stay at two. Registration against an obsolete evidence snapshot previously reported a gap to the Director. The same case now schedules the current snapshot and launches nothing against the obsolete one.

A second control changes R2, then moves R1 while the R2 replacement is pending. Previously the replacement itself scheduled more work. Four initial launches now become five and the queue empties. A new external signal detects R1 and causes launch six. A replacement still validates its own inputs and any observation it borrows.

When R2 produces first and R1 borrows, R1 may pass reinspection before R2 loses its credit. Before `aa766c104` the replacement pass reported a stale source to the Director and stranded R1. Now that pass retires the borrower, replaces R2 and schedules R1. The changed inputs require separate measurements. Both claims regain credit and the queue empties. A dependency hold cannot be lifted during verification. The store requires shipped members to enter verification and refuses to start either as held. The shipment wake suffices. This test concerns Plan dependencies, separate from fleet admission holds.

## PostgreSQL work at project size

The [opt-in measurement](../../../cmd/orreryd/fulfillment_measure_test.go) uses the repository declarations, one Requirement, two released Changes and the production collector. One contributor runs all 68 obligations with controlled inputs, commands and judgments. Grouping is disabled by the fixture's one-member coverage. This isolates the cost of collecting the evidence. It cannot estimate actual commands, Warden decisions or model calls on a live delivery.

| Code under test | First collection, statements | Unchanged external wake, statements | First / wake elapsed |
|---|---:|---:|---:|
| `c504489d3` | 1,328,924 | 290,439 | 160.95 s / 34.47 s |
| Share checks within one read, `94355f7fd` store | 494,498 | 76,240 | 39.70 s / 6.33 s |
| Also narrow registered applicability reads, `f2a73357c` store | 397,433 | 17,216 | 30.89 s / 2.58 s |

These are store observer statements on Vermissian. Each pass used a private PostgreSQL fixture with one CPU and GOMAXPROCS=1. Runs overlapped other work. Treat times as samples. The first pass had 6,073 read calls and 819 write transactions, the second 900 and two. All three comparisons launched 68 times in total and left the wake queue empty. An earlier fixture missed declared inputs for ten obligations and failed review. Its counts are excluded.

The [read regression](../../../cmd/orreryd/delivery_read_test.go) checks exact cancellation pairs together, validates a source pin and the live member vector once within a projection, and verifies two physical observations independently. A registered receiver needs the current combination and current authority. If a judgment exists, its evidence digest can change delivery state and requires a full read. The same receiver is stale after fulfillment.

The first pass still read cancellations for 884 projections and updated attention 204 times. The external wake read cancellations for three projections and wrote no attention. Proof writes retain the full pre-write snapshot, and evidence changes must remain visible to the Director. The counts leave substantial room to reduce write cost. The fixture does not establish interactive response time during a live release.

### Unrelated message receipts

In a separate run of the same private fixture during the full gate on Vermissian, 544 unrelated client messages were stored and acknowledged. Elapsed time from the proof insert signal to the return of `StoreClientMessage` was 16.7 ms at the median, 81.4 ms at p99 and 98.6 ms at maximum. Repeating with the checked-in measurement yielded 544 receipts, 10.9 ms median, 61.9 ms p99 and 84.2 ms maximum. In each run the collector launched 68 times and the external wake added zero. The test used one CPU and temporary PostgreSQL storage in memory. This measures contention inside the store. It excludes live disks, transport, rendering and model time. The first instrumented draft produced no samples because its observer was disconnected. The test fails on an empty sample.

## Fulfillment prompts and elapsed time

[Verifier fixture](../../../cmd/orreryd/proof_work_test.go) on Vermissian, production code at `c3f388704`. Run `TestFulfillmentVerifierWork` with verbose output in the development environment. The same candidate executes both strategies. The scripted verifier either asks for a new run or reads a matching observation ID from the prompt and chooses reuse. The test uses PostgreSQL and production prompt construction and reply processing. It substitutes discovery, command execution and model responses.

| Strategy | Physical launches | Verifier starts | Prompt bytes | Common opening bytes | First collection | Settled collection |
|---|---:|---:|---:|---:|---:|---:|
| Separate runs | 4 | 12 | 136,282 | 1,090 | 2.042 s | 0.250 s |
| Shared observation | 2 | 12 | 138,264 | 1,090 | 1.471 s | 0.256 s |

Both runs started four selections, four applicability judgments and four reviews. A settled wake added zero calls and launches. Counts are assertions. Time and sizes are one sample during a concurrent gate, excluding fixture setup. Bytes measure the step prompt alone. A common opening across all twelve prompts does not establish provider cache eligibility. Additional citation text can increase prompt size even as command work falls.

The [interruption and invalidation cases](../../../cmd/orreryd/prooffulfillment_test.go) cut off the second review after a successful application. Restart with unchanged inputs preserves both launches and all four selections. If the contributor’s original measurement has changed, both of its receivers need new evidence. If just the receiving claim’s measurement changes, only that claim needs another launch.

## Two Changes publishing together

[Private origin test](../../../internal/interpret/release_overlap_test.go), `17caf965f`. The release interpreter starts with two clean Changes on independent branches in one PostgreSQL store. Both are reviewed against the same main. The real push handler runs in a detached worktree per candidate with this private origin. In one run the following sequence occurred. Commit IDs vary between runs.

```text
main       842b97c3
push one   90f57fc5  exit 0   main now contains the first Change
push two   961cc41e  exit 1   main still at 90f57fc5
merge      9bbfe66a           both previous tips are ancestors
push merge 9bbfe66a  exit 0   both Changes released
```

The second push failed because its candidate lacked the first tip. One integrator explained why the original review still applied. The store links that review to the new candidate. Two reviewer starts, one integrator start, three push attempts and no further work on another pass. The [other review cases](../../../internal/interpret/release_rereview_test.go) require a delta or full review when the earlier judgment no longer holds. Model replies are scripted. This test covers the push phase only.

## Pre-rollout checkpoint

The expanded `just delivery-rehearsal` passed all 62 named top-level tests. The clean `just check` run on `ef609d626` passed with 86.7% Go coverage under the race detector. It covers the production changes, including the second independent review’s fixes. Three of 124 packages were above twice their advisory CPU baselines. The CLI used 71 CPU-seconds against 15, the daemon 525 against 49 and grants 8 against 3. No budgets changed. The checks used a private PostgreSQL temporary root on tmpfs and eight Go processors. The tagged receipt probe added in `f2bf075ec` passed separately, as did daemon lint and documentation citations.

The two Fable reviews so far were pre-rollout reviews. At this checkpoint the plan held the whole-phase review for a live delivery alongside unrelated fleet work. The owner later canceled that trial. The whole-phase review now works from the controlled evidence, and the end-to-end path moves to Journeys. A private overlapping push rehearsal covers only part of that path.

## Pre-rollout review follow-up

Fable reviewed the changes through `b63578f21` in step `c7e1bdd72d5f2c1eb3ae3e312ed75715`, then through `c504489d3` in step `7a7e1bb5556eefcfebaa3e98220c6599`. Both were code reviews. The second found no remaining trial blocker. The checks below describe the subsequent engineering work.

| Follow-up from the second review | Evidence on v0.86.509 |
|---|---|
| Surface a stalled Warden correction and avoid cycling through alternating errors | `6da744405` and `56a6e3310` retain the cause on waiting work. [Member tests](../../../internal/enginehost/memberwarden_test.go) cover identical and alternating answers and progress on other offers. |
| Replace a stale borrower even when checked before its producer | `aa766c104` and the [replacement test](../../../cmd/orreryd/fulfillment_wake_test.go) cover both ordering and the resulting queue. |
| Explain blocking reviewer uncertainty and distinguish unavailable input probes from changed inputs | `a45cd7b0b` and the [publication evidence](#publication-evidence) cover both review positions and count the additional work after a refused queued launch. |
| Check what lifting a dependency hold does during verification | [TestFulfillmentDependencyHold](../../../cmd/orreryd/fulfillment_wake_test.go) found neither shipped member can still be dependency-held. The shipment wakes collection. This says nothing about lifting a machine hold. |
| Include sibling Go fixture reads | `d62ac2589` expands the [literal reader audit](../../../scripts/proofproject/reader_audit_test.go) to sibling paths. Computed paths still need review. |

The first review also requested evidence from a whole gate, realistic inventory, review interruption and concurrent deliveries. The controlled cases and pre-rollout check above cover parts of that request. A private push race starts after review and uses scripted decisions. Actual proof reuse, owner interruptions, admission and release while other work proceeds remain unobserved and move to Journeys.

## Running fleet baseline

Before rollout both `orrery-node.service` processes on Gnomon and Vermissian were active. Reading `share/orrery/commit` relative to each live executable and checking the process ID again returned `904add7d0de3807e5de8dd66f000c919c29e7bf0` on each. The same executable-relative check on Ultraviolet returned that commit for both `orreryd.service` and `orrery-serve.service`. The controller’s nix-config checkout named tag `v0.86.508`. From empty working directories with an unavailable socket, the installed CLI on each worker returned exit 2, zero stdout bytes and the diagnostic `orrery: unknown subcommand "version"` followed by help. The later canceled trial proposed exposing the packaged CLI identity offline. The rollout below verified queued updates and post-update builds. Live overlap and responsiveness during delivery remain unobserved.

## Live rollout on 18 December

The owner authorized deployment on 18 December. Origin main advanced by 40 commits to `5adfdb69fa1f79cb350cc7e3418d1f8135450646`. Signed tag `v0.86.509` verified and peeled to that revision. The project pin helper pushed nix-config commit `23930a5fa02d45d62966bb470becc5bd6d4170e5`. Both the input URL and locked commit checked out.

The [package](../../../flake.nix) built on Vermissian in c78. The submission reported a dirty checkout. The derivation source matched all 7,193 Git entries at the candidate, including modes and symlink targets. The build checked the CLI, daemon, web UI, PostgreSQL tools and fleet worker in the Nix environment. That covers a packaging gap in the earlier Go gate. There was no local full gate replay for the release.

| Effect | Submission to launch | Launch to end | Observation |
|---|---:|---:|---|
| c78 · package preflight | 33.990 s | 227.511 s | Candidate commit marker and three executables present |
| c79 · activate controller | 20.674 s | 569.449 s | Both processes restarted and reported the candidate |
| c80 · request member updates | 13.409 s | 1.679 s | Both updates entered the inbox |

Each command had a single physical attempt. The intervals include all placement delays. The Warden share of the delay is unknown. The [process measurements](../../fleet.md) observed 0.117 CPU-seconds for the Nix client in c78. The builder runs under a separate daemon. Neither that client nor the SSH wrappers in c79 and c80 measure the full work. Builder costs remain unknown.

The controller activation ran in a separate user service on Ultraviolet. A timed-out command wait and a canceled watch during restart required no resubmission. During activation, the nix-config checkout already named the new pin while both active executables still had the old marker. After activation, the installed CLI retrieved the proposed Plan, its base and its Change through the restarted controller.

| Host | Process | PID before | PID after | Verified outcome |
|---|---|---:|---:|---|
| Ultraviolet | orreryd | 1829804 | 2250600 | Candidate |
| Ultraviolet | orrery-serve | 1829803 | 2250598 | Candidate |
| Gnomon | orrery-node | 3211577 | 3882241 | Inbox 50601 succeeded in 113 s |
| Vermissian | orrery-node | 2379283 | 275115 | Inbox 50602 succeeded in 105 s |

The nodes took their work in the second it was queued. Their updates overlapped. Each settled receipt reported success and the full candidate SHA. On each host, read the marker relative to the unit’s live executable and recheck the active PID as in the baseline. All four matched. Member durations are queue to settlement, at one-second resolution. Worker checkout pins would have misidentified their active builds.

The operator used the five project steps to deploy the engine. This demonstrates the rollout and both member activations. No agreement has yet traveled through normal delivery and combined fulfillment on this build. Before the rollout, a reproduction for the proposed offline CLI trial gave a reference admission sample. In c77 one Warden step with 7,606 authored prompt bytes approved one offer. Four provider requests included three cache reads. Two tool calls requested different parts of the offer. Launch took 16.846 s from submission, followed by 13.084 s of execution. The raw captures, command accounting and checksums are under `test-artifacts/build-identity-5adfdb69f/` in the main Vermissian checkout.

### Offline identity trial

On 18 December v0.86.510 shipped the focused Warden argument lookup guidance at `26e080484`. The signed tag and main matched, and nix-config advanced to `145f9d968`. Both controller services and all three nodes reported the same build through their running executables. Gnomon and Vermissian settled updates 56275 and 56276. In a directory with no reachable controller, the installed CLI on each host rejected `version` with status 2, empty stdout and 13,999 bytes of stderr.

The owner canceled `orrery-0668c87/cli-version` under Agreement 2, Plan 2. The execution closed as abandoned. The baseline capture and its judge had finished in 55 seconds. All seven marker cases failed and help omitted the command. The cost step began a full base `just check` to supply reviewer comparisons. It was interrupted before planning or implementation. No candidate proof, review, release or fulfillment followed from this execution.

During that base check on Vermissian, a separate Plan read returned the expected revision and Change in 12.8 ms. Command c85 read the checkout identity on Vermissian. Submission to launch took 5.580 s. Attempt c85/1 executed once for 85.6 ms and exited 0. This measures one concurrent request during baseline testing. Latency during candidate proof collection, Warden decision attribution, total queries, provider costs and time to first writer remain unknown. See the [revised plan](../../plans/delivery.md#return-to-service). Local records are in `test-artifacts/warden-rollout-26e080484/` and `test-artifacts/cli-version-26e080484/` in the original checkout.

### Base cost before planning

The [built-in workflow](../../../internal/workflow/load.go) runs `cost` after the red evidence and before `plan`. [withCostGate](../../../internal/interpret/nodes.go) measures the epic's first Done gate at the base whenever an enabled reviewer reads gate output. This Change named `check` first, so the cost step ran the full `just check` under its 1,800 s limit. The check started one second after the red evidence ended. It was still running 115 s later when c85 was submitted, and no planner had started. Its total duration was not captured.

Apart from the ledger entry written as it ends, its consumers all act after the planner.

* [reviewStart](../../../internal/build/start.go) gives base runs to a task-stage reviewer that sets `gate_output`. Orrery configures none.
* [EpicReviewers.Start](../../../internal/interpret/reviewers.go) gives them to epic-stage reviewers that set it. In [Orrery's project file](../../../.orrery/project.toml) only `test_parsimony` does, so it alone causes the base run. `plan_baseline` on `check` shares one base measurement among compatible Changes in a Plan.
* [The run_cost slowdowns](../../../internal/interpret/runcost.go) compare each passing candidate Done gate with the base run of the same command, when one exists.
* [Triage](../../../internal/interpret/triage_prompt.go) of a failed check states that command's base run. A base run still in progress is omitted.
* [baseCostFailures](../../../internal/interpret/failure_ledger.go) records base failures in the failure ledger when the cost run ends.

The [audit](deletion-audit.md#what-stays-what-goes) proposed letting planning proceed when consumers allow. The canceled run cannot establish what overlap would save. In Journeys, record when the gate starts and ends relative to the first planner and writer, what other work it overlaps, its admission wait and the number of physical runs per Plan. Check that each reader has the right completed run at the right base, including failures and triage. Moving the step behind planning without preserving those inputs would change what reviewers see.

## Phase 1 review · 18 December

The owner canceled the production trial. Opus 5.5 worked directly in Vermissian worktrees. Fable 5.2 reviewed the engine changes since v0.86.508, the separate CLI patch and the integrated result. Its engine review found one documentation discrepancy. A member wake during the existing drive leaves stalled offers filtered. A wake after idle can reconsider them. Commit `d13d88b93` corrects the [fleet guidance](../../fleet.md#member-admission-on-the-existing-queue). The limitation on a quiet fleet remains. No new timer or notification was added.

The CLI tests first failed with an unknown command and missing help. After implementation, the test reused the existing process fixture and all 27 cases passed. Fable approved the CLI and recommended sharing the build marker and validation rule, documenting extra arguments and correcting three comments. Commit `cdd092b4a` addressed those notes. The final Fable review at `3952a8463` confirmed all earlier findings were addressed and approved integration pending checks. Commit `12d5d936d` removes the two remaining local constant aliases as suggested.

* `just check` passed on the CLI branch at `24a8340a9` with 86.7% total coverage under the race detector and 49 PostgreSQL script tests. Six of 124 packages exceeded twice their advisory CPU baseline on Vermissian. The CLI, daemon, grants, ledger, planner and step MCP measured 72, 609, 9, 7, 22 and 61 CPU-seconds respectively. Other verification ran concurrently. Budgets are unchanged.
* Compare with `git diff 24a8340a9 3952a8463`. The branches share the same engine and CLI implementation apart from extracting the shared marker and validator. Other differences are documentation and comments. Preflight passed on this delta. The deploy package passed under the race detector, covering the shared matcher. Three CLI receipt tests refused the checkout ancestor `/tmp/.git`. Repeating those tests with the gate’s `TMPDIR=/var/tmp` passed. The storage guard remains intact.
* At `3952a8463` the offline CLI capture showed a different checkout, exact output for the five fallback and two recorded identities, empty stderr, exit 0 and a usage entry. The captured transcript was checked byte for byte. The Nix package built from that clean revision also printed exactly its own full commit offline. This observation is independent of the live trial and its closed execution.
* At `12d5d936d`, the CLI marker cases, receipt tests and deployment update and host tests passed with the race detector and the gate temporary directory. Lint passed on both commands and the shared package. This delta only replaces aliases and adjusts imports and comments.

Local logs, the before and after transcripts, independent review results and package checks are retained in `test-artifacts/cli-version-26e080484/` in the original checkout. The installed postconditions belong to the release record. Autonomous delivery, concurrent proof collection and overlap from a clean agreement remain for [Journeys](../../plans/delivery.md#phase-2--journeys).
