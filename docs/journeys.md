# Running and extending Journeys

Journeys test the [accepted agreement](plans/journeys-agreement.md) against the checkout you run them from. A real controller, PostgreSQL, owner device, holders and Git repositories run inside a private Linux environment. Scripted processes speak the Claude and Codex protocols. A passing journey shows what Orrery does with those replies. It cannot establish model quality, provider cache hits or inference cost.

## Run a case

Use the [development shell](../CONTRIBUTING.md#dev-shell) on Linux. Prepare dependencies before going offline. The shell supplies Bubblewrap and the Nix closure for the isolated processes. The host must allow unprivileged user namespaces and nested namespaces for the fleet cases. The sandbox clears the environment, uses private storage and networking, and exposes the selected tools read-only. A host that cannot provide isolation fails the run.

| Command inside the shell | Coverage |
| --- | --- |
| `just journeys blueprint-engineer` | Commission against a terminal Blueprint with only test grants, discover the implementation files and submit for review |
| `just journeys blueprint-return` | Catch a visible defect missed by passing tests, return the refused head and baseline to a fresh Engineer, settle the prior finding and publish only the correction |
| `just journeys blueprint-delivery` | Follow an accepted CLI example and open color choice through real capture, independent review, private publication and combined judgment |
| `just journeys blueprint-image` | Compare a committed PNG with an independently rendered capture during release review and combined judgment |
| `just journeys blueprint-observation` | Request the owner's own observation, check the published program and require an authenticated answer in the Director's next turn |
| `just journeys blueprint-correction` | Detect an extra line despite green tests, confirm the finding, correct the implementation and retrieve the original finding after fulfillment |
| `just journeys blueprint-restart` | Interrupt a release review, restart the controller and node and require the replacement reviewer to compare the same retained observations |
| `just journeys blueprint-mismatch` | Keep the written tests green but omit the demonstrated punctuation. Observe the independent finding and untouched private origin |
| `scripts/test-journeys prove commissioning` | All four representative cases below with independent work budgets |
| `just journeys commission-cli` | Signed tag, durable pin, interrupted controller, private controller and worker activation, and fulfillment |
| `just journeys commission-query` | Slow and incorrect query, indexed correction, independent plan measurement and concurrent fleet work |
| `just journeys commission-overlap` | Two concurrent writers on a shared interface, a moving target and combined verification |
| `just journeys commission-grouped` | Two concurrent Changes, one combined commit and publication, independent receipts and combined fulfillment |
| `just journeys conversation-happy` | One send, delivery, receipt and acknowledgment |
| `just journeys delivery-proposal` | A new agreement, real Git work, checks, private publication and combined fulfillment |
| `just journeys delivery-mixed` | One direct assignment with a regression, a passing control and a measurement. Checks exact model starts, discovery calls and test executions through fulfillment. |
| `just journeys delivery-comparison` | The same three observations under integrated assessment. Require one blind identification, one independent review, the mandatory package gate, private publication and combined fulfillment. |
| `just journeys delivery-comparison-multiple` | Follow two accepted Requirements and a supporting control from one submission through independent review and separate Director judgments |
| `just journeys delivery-comparison-pinned` | Opt the original mixed project into integrated comparisons. Keep both task gate reports, test and measurement claims on the assembled and delivered revisions, and the package gate. |
| `just journeys delivery-comparison-corrected` | Reject a fabricated quotation. A new reviewer must resolve that specific finding against the same receipts before private publication and fulfillment. |
| `just journeys delivery-comparison-corrected-moved` | Move the target after refusal. Require a checked merge and independent acceptance of that merge, with the original finding retained. |
| `just journeys ordinary-delivery` | The smoke delivery under its private report name. One Director, Engineer and independent reviewer, with no separate Planner start |
| `just journeys delivery-existing` | Start with a real side commit. Require the before comparison, owned files, mandatory gate and independent review. Check that the published commit includes the offer with the same tree. Only the Director and reviewer start |
| `just journeys ordinary-parsimony` | Exercise the project's test parsimony reviewer and compare the stored baseline, task and two integration reports |
| `just journeys ordinary-refusal` | Green package with the promised CLI example missing |
| `just journeys ordinary-skip` | Discretionary check omitted on a false premise |
| `just journeys ordinary-controls` | One planning turn predicts a missing test and a passing control. Count one physical run of each and require both receipts at the first writer, before any edit or publication. |
| `just journeys ordinary-satisfied` | Baseline already passes. The engineer receives that receipt and returns blocked before editing, and the Orchestrator and planner each receive the same receipt. Require one physical test run, no green credit and no publication |
| `just journeys witness-direct` | Quote consecutive lines from the passing serial and parallel captures. Require one writer, one integrated task, independent review, private publication and fulfillment |
| `just journeys witness-token` | Same delivery with just the measured token quoted, to isolate the effect of quote length |
| `just journeys witness-forged` | Change a test name in a real quote while preserving the measured count. Require a blocked handoff before candidate assessment |
| `just journeys witness-ambiguous` | Print two conflicting counts and quote only the real one. Require the same hold without another capture or writer |
| `just journeys witness-pause` | Pause while a verifier holds a real command report. Observe the same step stopped, with no credit or publication |
| `just journeys witness-split` | An engineer returns blocked because its planned capture exits 0 with both functions missing. Split that prerequisite into parts whose captures fail first, while a dependent waits. At its first writer check both integrated commits and both functions in the dependent's actual Git base. Require one physical check per child and one per distinct successful integration batch reported by the owner API |
| `just journeys delivery-detour` | Split a weak accounting proof. Integrate the shared renderer, overlap both reports while the repair is held, and require accounting before the final consumer. |
| `just journeys delivery-detour-required` | The weekly report now deduplicates entries and the greeting uses its helper. Only daily may advance during the repair. Check the revised edge in the actual writer checkout. |
| `just journeys delivery-detour-restart` | Kill and restart the controller after both children have red receipts. Require those exact receipts at integrated review. |
| `just journeys delivery-detour-long` | Explore every 18-entry history over two IDs in one accounting test. No new recovery turn or timeout heuristic. |
| `just journeys delivery-detour-extract` | Request Director review, read live progress, add an independent contributor under the same agreement and observe both real handoffs before publication. |
| `just journeys witness-command` | Describe go test `-count=1` in the generated assertion. Check the verifier schema for a failed inner test with a successful collector, then require a passing candidate and one publication |
| `just journeys witness-correction` | Inject the mistaken double success and require the same verifier to correct execution from the same report before publication |
| `just journeys witness-retry` | Hold an ambiguous task assertion through pause and restart, require fresh identification on the original capture, count physical test launches, then publish and fulfill once |
| `just journeys witness-gate-doubt` | Give a required task gate a successful review with an explicit unresolved concern. The same writer must receive the concern, with no green credit, release review or publication and exactly three verifier starts |
| `just journeys witness-omitted` | A writer's TestMain never runs the tests, so every capture exits 0 without TestGreeting. Require no credit or publication, the diagnosis to a planner or writer, and the same verdict after restart with no new verifier work |
| `just journeys ordinary-restart` | Interrupt the reviewer and recover the same two observations in one replacement review |
| `just journeys ordinary-move` | Advance private main during review, check the two-parent merge, review fresh evidence and publish once |
| `just journeys ordinary-move-again` | Advance private main during the review of a merge, review the next merge and verify both neighbors survive |
| `just journeys ordinary-move-failure` | Advance private main with a conflicting test and require a stop before publication with the neighboring commit intact |
| `scripts/test-journeys prove private-delivery` | Run the controller tests and compare ordinary delivery, parsimony, all three moving-target cases and review recovery in a single build |
| `scripts/test-journeys prove delivery-base` | Hold a writer across sibling integration or a real push to private main. Compare clean and conflicting edits, kill the controller after Git advances, check the recovered attempt and publish the reviewed combination. Include late target movement, a failed merge gate and an early restart as controls. |
| `just journeys delivery-paired-delegated` | Commission one Engineer. Prove a clean test-only commit failed under a Warden grant before two overlapping contributions on separate joined workers. Verify ownership, common base, both commits in the published candidate and combined behavior. Require one independent review and zero intermediate judges or planning starts. |
| `scripts/test-journeys case delivery-paired` | Give one Engineer two mutually necessary repairs. Check each repair alone and both together in the release clone. See the [comparison](research/2026-12-21/delivery-moving-base.md). |
| `scripts/test-journeys prove delivery-paired` | Compare one writer with two separately tested contributions. Reject a premature gate. Break the combination, recover just one contribution and check the [work counts](research/2026-12-21/delivery-paired.md). |
| `scripts/test-journeys prove delivery-interruption` | Break fleet communication before launch and after a write. Require one write, an honored hold and an unaffected neighbor. Exercise lost launch replies separately. |
| `scripts/test-journeys prove delivery-publication` | Reject a bad combination, move the target, pause a reviewer and interrupt private pushes. Check [release authority, Git effects and work](research/2026-12-22/delivery-interruption.md). |
| `scripts/test-journeys prove delivery-fulfillment` | Distinguish a stopped deployment, a successful queue entry, a lost measurement and a shipped defect. Check [current citations, historical judgments and recovery costs](research/2026-12-22/delivery-fulfillment.md). |
| `scripts/test-journeys prove delivery-correction-regression` | Move a defect from stdout to stderr, interrupt the release reviewer, reject late approval and require [both findings and one publication](research/2026-12-21/delivery-correction.md). |
| `scripts/test-journeys prove delivery-evidence` | Compare regression, preservation and measurement in one contribution under both task-stage and integrated policies. Check false credit, reinterpretation of a receipt and an explicit request for a new sample. |
| `scripts/test-journeys prove delivery-rebuild` | Compare integrated behavior, private proof and review, recovery and unchanged retries. See the [original failures](research/2026-12-21/delivery-rebuild.md) and [recovery controls](research/2026-12-21/delivery-recovery.md). |
| `just journeys delivery-policy` | Require task proof, mandatory gate, five independent reviewers, integrated review and combined fulfillment on one edit |
| `just journeys delivery-policy-retry` | Revisit witness identification with no additional physical checks under that same policy |
| `scripts/test-journeys prove stalls` | Compare a partial and an all-consumers stall. Distinguish unchanged handoffs from a requested new sample using [the recovery controls](research/2026-12-21/delivery-recovery.md) |
| `just journeys delivery-roster` | Exercise the project’s default independent reviewers and verify both task and candidate gate grants |
| `just journeys delivery-proof-restart` | Interrupt integrated review, recover the retained observations and complete fulfillment |
| `just happy` or `just sad` | Successful paths or failure and recovery cases |
| `just journeys` | All registered cases and isolation controls |
| `scripts/test-journeys prove routing` | Focused controls and cases for one Requirement |

The other proof names are `runtime`, `conversation`, `timing`, `delivery`, `proof`, `recovery`, `fleet` and `repair`. From outside the shell, use e.g. `scripts/in-devenv -c 'scripts/test-journeys prove proof'`. Choose a group when several cases need the same build. Each invocation builds the two product binaries once, runs independent cases in parallel and gives each its own writable state. Only the disposable project's private bare origin receives the rehearsal release.

### Delivery while a repair is in progress

`scripts/test-journeys prove detours` runs seven cases and their focused checks. Six deliver through private publication and combined judgment. A barrier holds accounting open. Order is proved by actual process starts, task status and Git ancestry. The separate extraction case ends at dispatch so it can check authorization before either Change ships.

The ordinary, restart, long and two real dependency cases each expect one Director process with two prompts, two Planner starts, five writers and one integrated verifier. They check one initial weak baseline, ten child and consumer captures, ten package gates, five integration reproductions, twenty discoveries, four recipe runs and a fresh checkout check. The three-repair case adds two failed package gates, two triage starts and two more turns of the same accounting writer. It requires unchanged daily work. An unexpected retry, owner intervention, Warden ruling or model start fails the case.

An outside observer checks each integrated revision in a fresh checkout, builds the CLI offline and runs both agreed examples. The reports count those builds and program executions separately from project gates. Passing a maintenance check earns no credit for a missing example. The checks count observed commands independently of elapsed time and byte counts. The [five historical decisions](research/2026-12-21/detour/README.md) exercise model judgment separately.

## Inspect a failure

The command prints the private report directory. Compare its `selected` file with the cases that actually finished. Read the failing check, the last observed event and the preceding commands. For example, from that directory run

```sh
jq '{Revision, Name, Failure, Checks, work: .timing.attempts,
     bytes: .timing.promptBytes, stages: .timing.stages}' delivery-proposal.json
jq '.Events[-12:]' delivery-proposal.json
```

An unmet barrier means the scenario did not establish the ordering under test. A failed verdict means the actors completed and an independent assertion disagreed. A missing report, interrupted child or failed cleanup is a failure even if the observed assertions passed. Reproduce with `just journeys NAME`. Preserve the failing control and compare the same case after the fix. A dirty revision identifies a development run and cannot authorize CI reuse.

When the launcher loses a child before its first event, look for the launcher stage. A sandbox with `no-child` never announced a child. Check namespace permissions and the launcher arguments. `start-failed` means the sandbox did announce a child but the handshake never completed. A world with `setup-failed` completed the handshake and failed before recording its first event. These labels and the exit classification omit stderr, case arguments and paths.

Times in the versioned JSON are nanoseconds. Compare setup, work and teardown with measured wall time. Parallel spans overlap. Logical clock advances are separate from elapsed time. Unknown intervals cannot be attributed to a particular service. The shell invocation also pays for build and startup. The [test CPU record](../CONTRIBUTING.md#cpu-budget-per-package) measures the test binary and the children it waited for. Do not add those CPU seconds to elapsed time. See the [delivery measurements](plans/delivery.md#first-delivery-work-counts) for the small project's current work counts.

### What the clocks and process scan can tell you

The scripted Director waits for combined evidence through [Delivery.Get](../proto/orrery/v1/delivery.proto). The service has no proof stream. The script starts at 20 ms between reads and backs off to 500 ms. That delay contributes to measured time. Only the returned evidence can satisfy the wait. The [stall case](../internal/journeys/suite/stall_test.go) also uses real time. Each of two three-second calibration commands gives the running holder a reference for the next attempt.

The live [isolation control](../internal/journeys/suite/lifecycle_test.go) must read the environments of the runner, daemon and CLI. A process that exits before the scan reads it contributes to the gone count. The scan cannot establish what a transient child inherited. The sandbox clears the environment at launch and the parent checks that the PID namespace has been reaped at exit.

## Read the work counts

Run the private comparison on a clean checkout. The pack saves `comparison.jsonl` in the private directory it prints. An unattributed turn fails the pack even if the Journey passed. To recheck those reports separately with the [offline evaluator](../cmd/journey-eval/main.go), use the revision recorded at launch and set `reports` to that directory.

```sh
revision=$(git rev-parse HEAD)
scripts/test-journeys prove private-delivery
# After setting reports to the directory printed above
go run ./cmd/journey-eval "$revision" "$reports"/ordinary-*.json >comparison.jsonl
jq -c '[.scenario,.verdict,.ambiguity,.total,.goTests,.proof]' comparison.jsonl
```

Each line preserves the runner's verdict and counts peer starts, prompts, command replies and bytes by role and attempt. A failed case, a mismatched revision or an ambiguous record makes the command exit unsuccessfully. Read `ambiguity` even on a passing verdict. The suite owns the required check list. The evaluator cannot reconstruct omitted checks from a sanitized file. Assessment page bytes are already part of the command replies.

The gate observer names each launch it actually saw as `package-gate`, `changed-package-gate`, `recipe-discovery` or `recipe-run`. The `proof` field counts launches only after a complete observation. Check `gateObservation` when the counts are null. The `proofFacts` field counts other proof events. Inspect `rulings`, `unknownKinds` and `dirty` before comparing reports. See the [four-case comparison](research/2026-12-19/readiness.md). A traced launch and the Go invocation within it are two views of the same work. Missing observations in older reports or interrupted worlds leave those counts unknown. Elapsed time and bytes are measurements. These deterministic peers supply no provider billing, cache or cost data.

**First 3A and 3B changes.** On Vermissian the greeting at `89c569e7c` used 60 model starts, 70 prompts and 579,455 input bytes. The verifier still made all 30 judgments, with no generic completion judge after them. The four gatherers supplied their own purposes. At `aeb61ba89` the same greeting also avoided rediscovering the recipe on each of 11 local observations. That brings discovery calls to 81, with all 11 executions intact. The [readiness record](plans/readiness.md#first-measurements) gives the paired comparison and its limitations.

**Current delivery.** The [single controller](research/2026-12-19/one-controller.md) takes four starts and five prompts for the ordinary greeting. The [budget](../internal/journeys/suite/ordinary_budget_test.go) also checks proof commands. The [restart case](../internal/journeys/suite/proofrestart_test.go) interrupts independent review. Recovery needs one replacement reviewer and must retain the existing observations.

**Phase 2 baseline.** On Vermissian at `2fcdfe57f`, `prove proof` ran the delivery in 25.37 seconds. The private peers received 104 prompts across 94 model process starts. These are input bytes at the protocol boundary. Provider tokenization, cache hits and billing are unknown because the peers run offline.

| Role | Starts | Prompts | Prompt bytes |
| --- | ---: | ---: | ---: |
| Step judges | 35 | 35 | 394,432 |
| Verifiers | 30 | 30 | 325,238 |
| Planning and evidence gathering | 6 | 6 | 136,945 |
| Metadata | 11 | 11 | 32,845 |
| Judges | 5 | 5 | 31,986 |
| Independent reviewers | 5 | 5 | 26,820 |
| Implementer | 1 | 1 | 7,378 |
| Director | 1 | 11 | 6,129 |
| Warden | 0 | 0 | 0 |

In the baseline the verifier judged what the evidence established. A [step judge](../internal/enginehost/stepjudge.go) then checked whether the participant completed its assignment. The two roles received 75% of the bytes. Six Director prompts were redundant wakes for the same combined result. One accepted judgment sufficed.

The 187 baseline commands issued by scripted participants include 117 verifier calls to the Orrery CLI. Count the disposable project's script invocations separately. Its 92 discoveries inventory proof inputs, while its eleven proof executions actually test claims or named behavior. The [work counts](plans/delivery.md#first-delivery-work-counts) explain the stages. [The budget test](../internal/journeys/suite/delivery_budget_test.go) rejects missing or extra work, including an unexpected Warden start.

The [fleet checks](../internal/journeys/suite/fleet_budget_test.go) count Warden processes, prompts and commands independently of successful grants. In the eight-case run at `4a1865892`, contention started two Wardens, each reading a board. A stall started one Warden that read the board and both commands. The remote-only case started two Wardens, one reading a board and one waiting. The other five cases started none. Match queue and recovery intervals to the events in each case. For example, in contention the second request waited from queue to grant. Recovery measured only the portion from the first release to that grant. Adding the intervals would count the overlap twice.

To compare another run, group prompt events by role in its report directory.

```sh
jq -r '[.Events[] | select(.Kind == "prompt" and .Phase == "start")]
  | group_by(.Role)[] | [.[0].Role, length, (map(.Bytes) | add)] | @tsv' delivery-proposal.json
```

### Direct measurement and negative controls

The [measurement project](../internal/journeys/suite/measurement_project_test.go) counts Go's `=== PAUSE` lines for two independent subtests. Both commands exit 0. The task measures the serial baseline and the writer's candidate directly on their respective trees. The starting count is zero and the delivered count must be two. The accepted Requirement also retains a named transcript and exercises the reviewed test overlay at integration.

The [sanitized answers](../internal/journeys/suite/testdata/direct.jsonl) supply the short and full quote boundaries. The verifier copies consecutive lines from the current report, including the actual durations. The token control changes only the quote. The forged case changes a name while keeping the count. The ambiguous case adds a second, conflicting count to stdout so even an authentic token cannot establish a unique result.

The [work checks](../internal/journeys/suite/measurement_verdict_test.go) use the following expectations for deterministic participants. Model starts are listed in Director, planner, writer and verifier order. Each case requires two persisted planner decisions and one controller action in the public history.

| Case | Model starts | Prompts | Peer commands | Discoveries | Proof recipe runs | Package gates |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| Direct or token | 1 / 2 / 1 / 9 | 14 | 90 or 89 | 46 | 9 | 1 |
| Forged or ambiguous | 1 / 3 / 1 / 6 | 11 | 31 | 19 | 4 | 0 |
| Pause | 1 / 2 / 1 / 6 | 11 | 31 | 18 | 4 | 0 |
| Split | 1 / 2 / 3 / 0 | 6 | 18 | 0 | 0 | 4 |

The second planner reassesses the passing baseline and keeps its receipt. A successful comparison requires an independent release review and one final Director judgment. Reading both assessment requests together saves one command. The 16 Go test invocations comprise 11 within recipes, three direct commands (baseline, candidate and integration reproduction), the gate and a fresh checkout.

The rejected quotes stop at the next planner request, before it can authorize more work. The pause case requires the active verifier step to end with status `stopped`. Each requires two direct and four recipe tests without release review. The split case takes a different path at reassessment. It ends at the dependent's first writer after both replacement tasks integrate.

## Timing on Vermissian

Measured on 18 December at `fc989e199`, Go 1.27.3, Linux amd64, `GOMAXPROCS=6`. Each command ran alone in the local test queue. The cold invocation of each package had a separate empty Go build cache. The next two runs reused it. Three more warm runs used the shared development cache. Tool and Nix dependencies were already present. One-minute load averages at invocation ranged from 1.56 to 6.68.

| Case | Cold invocation | Five warm invocations | Warm test-budget CPU |
| --- | ---: | ---: | ---: |
| `conversation-happy` | 55.20 s | 6.39–6.59 s | 5.69–6.10 s |
| `TestEngineAPIStartUnderHomeReplies` | 54.02 s | 5.98–6.42 s | 6.26–6.73 s |

Reproduce each trial with the shell clock around `go test -exec "$PWD/scripts/test-deadline.sh" -race -count=1 -v -run '^TestJourneys$' ./internal/journeys/suite` and `ORRERY_JOURNEY_PROOF=case-conversation-happy`. Set `ORRERY_TEST_CPU_FILE` to a writable absolute path. For the comparison unset the selector, change the test name to `TestEngineAPIStartUnderHomeReplies` and the package to `./internal/integration`. Keep the tmux socket directory short. For cold builds export `GOCACHE=$(mktemp -d)` before the first invocation.

Inside the private world the conversation took 624–678 ms to set up, 74–84 ms for the exchange and 34–39 ms for cleanup. The measured sandbox lifetime was 1.80–1.88 s. The parent saw about a second more than the event timeline because the race-enabled child slept at exit. Removing that sleep in `b66258432` preserved race detection and reduced the sandbox lifetime to 823–865 ms in three trials. The inner timeline still took 755–795 ms. Whole invocations ranged from 5.53 to 9.99 s while sources changed, so these three runs establish the child improvement only. The main opportunity for a group remains sharing build work.

## Gate selection

The ordinary Go [test entrypoint](../internal/journeys/suite/suite_test.go) selects `runtime-claude`, `conversation-happy` and `delivery-proposal`. The full check always includes these smoke cases. The [changed check](../scripts/check-changed.sh) follows Go inputs, test fixtures, both product binaries, shell and script dependencies and existing whole-tree triggers. Both checks clear the explicit case selector. A report generated by a focused run cannot replace the full check.

[CI](../.github/workflows/ci.yml) records the full check's Go JSON stream. It checks for checkout changes before running `scripts/test-journeys remaining` with `ORRERY_JOURNEY_SMOKE_REPORT` pointing to that stream. The [reader](../internal/journeys/reuse) checks the revision, smoke names and outcomes. A case in several proof groups runs once in the combined suite.

## Add a case

1. Start with a failing test of the verdict. Vary an observed effect, a missing or duplicated call and an incorrect order when order matters. Use real authority checks and independent observations for the successful path.
2. Define a [scenario](../internal/journeys) with a unique name, groups, mandatory checks, setup, actor, verdict and cleanup. Reuse the runner and scripted peers. Keep delivery progress entirely behind production APIs. Synchronize on events and verify the preconditions of each interruption.
3. Register the case in [selectCases](../internal/journeys/suite/parent_test.go) and select its audience. Add focused controls to [the proof entrypoint](../scripts/test-journeys). Check the exact selected list. Keep extra work visible without imposing test counts as runtime limits.
4. Record safe event names, causal IDs and outcomes. Private event data stays inside the world. Never copy prompts, credentials, environment values or raw errors into report fields. Run the case alone and with its group, then check the affected gate selection.

## Which proof regression did a delivery catch?

Run `scripts/test-journeys prove proof` for the delivery and the negative controls. The version numbers below identify the behavior being protected. The cases run on the current checkout.

| Version | Observable failure and check |
| --- | --- |
| v0.86.407 | A green package can omit the required test. [The absent-name control](../internal/journeys/project/project_test.go) removes TestGreeting and requires a failing verdict. |
| v0.86.420 | A sized grant can be mistaken for a Warden reservation. [Gate facts](../internal/journeys/suite/gatefacts_test.go) compare requested resources, actual admission, holder arguments and Warden starts. |
| v0.86.424 | The [live verifier](../internal/journeys/suite/inspection_test.go) needs its own scoped proof reads while other work can proceed. |
| v0.86.429 | [Witness controls](../internal/journeys/witness/verify_test.go) refuse the wrong session, stage or snapshot and missing proof. |
| v0.86.431 | The named check and project proof must launch with the pinned project's 437-second limit. The [proposal](../internal/journeys/director) names the gate without supplying a second definition. |
| v0.86.434 | The [owner transcript](../internal/journeys/suite/delivery_conversation_test.go) and [participant checks](../internal/journeys/suite/actorpolicy_test.go) catch a verdict delivered to the Director or a misrouted step. |
| v0.86.435 | [The reporter](../internal/journeys/project/project_test.go) refuses discovery and execution without the reviewed command environment. The delivery measures both at launch. [TestProofRecipeBridge](../internal/enginehost/proofrecipe_test.go) gives the candidate a different environment and requires the reviewed one for both commands. |

To reproduce the limit fault in a disposable worktree, change only `limit = 437` to `limit = 436` in [the fixture](../internal/journeys/project/project.go). Run `go test -count=1 -v -run '^TestJourneys$' ./internal/journeys/suite` with the default smoke selection. The delivery must fail even though both conversation and runtime can still pass. Restore the fixture before running again.
