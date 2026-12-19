# Delivery and proof replay

## Delivery rehearsal

Run the [Phase 0 baseline](plans/delivery.md#phase-0--establish-the-baseline) from the repository root in the development environment. These focused scenarios support pruning before the [Phase 2 Journeys suite](plans/delivery.md#phase-2--journeys).

```sh
orrery command run --limit 600 -- just delivery-rehearsal
```

The recipe selects named tests and fails if any selected top-level test is missing or skipped. Its fixtures use private repositories, scripted model answers and disposable stores. The controller runs against PostgreSQL. TestProofTrace verifies restart with the same provisioned schema and the same live judge. TestProofSchemaUpgrade checks the SQLite migration separately. No paid inference, push to a project remote or deployment is needed.

| Scenario | Expected work and result |
|---|---|
| Agreement and planning | Reject a missing Plan or partial activation. Route an explicit question to the owner and the answer to the Director. Recover one task with its writer, rationale and three proofs. |
| Writer and integration | A restart during implementation leaves one writer, one brief and one passing gate. Returning the same proved commit after an early gate adds zero launches. A live integration gate survives restart with one execution. |
| [Two proof obligations](../cmd/orreryd/proof_work_test.go) | One selection and two assessments start **three verifier steps**. Each assessment judges both applicability and the result. One executor launch and one observation serve two distinct verdicts. A settled binding adds no calls. Interrupt observation once and resume. Expect one extra recovery step and one extra observation attempt on the same launch. |
| Completion judge | A validated return with its own check uses zero generic completion calls. A clean judged return uses one. One correction uses two and sends one continuation. |
| [Member Warden](../internal/enginehost/member_batch_test.go) and fleet wakes | 45 command offers, then a partial answer covering six, take two steps and two subscriber queries. The remaining 39 decisions must match the original tokens. Separately, two wakes during a running fleet ruling share a single follow-up. |
| [Admission during proof](research/2026-12-17/fleet-responsiveness.md) | Withdraw one offer during a partial ruling. The other reaches its next turn without a retry timer. Interrupt that ruling and retain recovery. Across three Warden starts, expect one command launch after the hold clears while the proof stays active. |
| [Project readers](proof-project.md#host-integration) | Exercise actual stage bindings against committed edits and a controlled dependency graph. Include daemon tests that read both proof files, generated output drift, shared fixtures, toolchain changes and uncovered paths. |
| [Process replay](../internal/integration/proof_execution_test.go) | Under withdrawal, restart, input drift, loss, hold and partial recovery, expect eight physical starts, eight distinct grants and results, seven observations and six verdicts. Count seven applicability requests, eight review requests and one recovery. One review is interrupted and one withdrawn. Two receivers can disagree about one observation. Only the missing member runs again after a partial report. |
| Review | A clean review adds zero correction planner turns. An interrupted Change reviewer has two attempts. A release review starts once before publication in the reviewed fixture. A refusal with findings goes back to planning. An interrupted or inconclusive review stops publication until a fresh approval. A queued first command checks the persisted approval again at launch. |
| [Overlapping releases](../internal/interpret/release_overlap_test.go) | Two independently reviewed Changes reach push against the same private main. First succeeds, second is refused and leaves main intact, then one merge contains both. Two reviews, one integrator and three real push attempts suffice when review still applies. Separate [review cases](../internal/interpret/release_rereview_test.go) exercise a delta review and a full review when the Change may have moved. |
| [Release source proof](../cmd/orreryd/proof_work_test.go) | Across five steps with two unchanged obligations, expect one grouped executor launch and three verifier starts. The original path took five launches and 25 starts. Changing one member’s external input at step three adds one launch and two starts. Marking one member fresh requires five samples for it and one for its peer. A queued launch rejects changed inputs or withdrawal of the earlier proof. |
| [Typed release](../internal/interpret/proofrelease_test.go) | Five stand-in effects without a reviewer start zero agent steps. The fixture without earlier evidence receives five requests for suite proof and one for the fresh published result. It inspects progress eleven times, including five launch checks. A separate PostgreSQL fixture checks one progress query across three bindings and verifies the latest revisions in policy order. A further pass repeats nothing. A separate daemon case uses one writing release step and a judge. |
| [Fulfillment](../cmd/orreryd/prooffulfillment_test.go) | Zero launches before both participants ship. Two launches on the first pair, zero extra on duplicate wake or restart, two more for the corrected delivery and two more when measured inputs change. Interrupted reviews resume in the same daemon and after a restart. Another case requires both retained and newly measured evidence. |
| [Fulfillment discovery](../internal/enginehost/proofrecipe_test.go) | Two matching Requirements use one project discovery command. A changed delivery cannot join that inventory. In the separate two-Change collector fixture, two Requirements use two initial inventories instead of four. Four independent selections and reviews use four launches when the verifier requests separate runs and two when it chooses reuse. One Requirement holds and the other fails on the same output. A settled wake adds no launch or selection. Changing one contributor’s second claim adds one of each. |
| [Fulfillment verifier](../cmd/orreryd/proof_work_test.go) | The verifier reads the offered observation ID from its prompt. Each of two Changes has two receivers. Both strategies start four selections and four assessments. Each assessment gives a separate applicability decision, execution verdict and assertion verdict. Reuse saves two physical launches. Repeated collection adds zero steps. If two verdict writes fail after applicability commits, the [next collection](../cmd/orreryd/fulfillment_wake_test.go) asks for just those two reviews. Report elapsed time and prompt bytes separately. |
| [Shared fulfillment recovery](../cmd/orreryd/prooffulfillment_test.go) | Restart during a receiving review retains two launches and four selections. Retiring the producer withdraws both credits. With diverging inputs only that contributor replaces both runs, including when retirement overlaps the interruption. When both claims hold, the Director can cite the same two runs on both. Omitting a contributor still fails. |

These are independent scenarios. The verifier test counts starts at the step interface. The process replay counts requests to a scripted responder before a reply can be lost. A release proof request may use existing evidence. It does not establish that a command ran. None of these counts measures provider requests, token charges or cache hits. Keep the command journal and per-consumer verdicts independent so one cannot conceal a duplicate in the other. See [execution replay](proof-runs.md#execution-replay) for the barriers.

The [fleet loss replay](../internal/integration/proof_execution_test.go) includes a recovery wake due before the loss and hold deadlines. The broker arms only the earliest timer. Waiting for a timer of a particular length could therefore hang after a successful ruling. The fixture listens for the committed loss acknowledgment and hold in its private PostgreSQL database before stopping the process or advancing the clock.

## Measuring fulfillment at project size

Run the [project inventory comparison](research/2026-12-17/delivery-rehearsal.md#postgresql-work-at-project-size) separately from the small rehearsal. The test uses an isolated PostgreSQL database. It checks total launches and individual credit, and reports statement counts and elapsed time.

```sh
orrery command run --limit 900 -- scripts/in-devenv -c \
  "GOMAXPROCS=1 go test -p=1 -tags sqlite_preupdate_hook,libsqlite3,measure -count=1 -v -run '^TestMeasureFulfillmentWake$' ./cmd/orreryd"
```

For unrelated client writes during collection, replace `TestMeasureFulfillmentWake` with `TestMeasureFulfillmentReceipts`. The store observer offers a timestamp to an independent writer before each proof insert. The writer records a new client message, checks the returned identity and logs elapsed time from that timestamp. A one-slot channel coalesces signals if the writer falls behind. Compare the sample count as well as the percentiles. The additional writes are included in this run's statement counts.

To compare with `c504489d3`, use a disposable worktree at that revision. Apply only the test changes from `92d24a490` to `cmd/orreryd/fulfillment_measure_test.go`, `cmd/orreryd/prooffulfillment_test.go` and `cmd/orreryd/proofstages_test.go`. Use the same environment and CPU placement. Earlier stores lack the named cancellation query, so the projections counter only applies after `94355f7fd`.

## Reproducing the reduced proof workload

From a checkout with the local Git history and the development environment, run

```sh
orrery command run --limit 1200 -- scripts/in-devenv -c \
  "go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '^(TestProofReplayOracle|TestProofReplayReductions)$' ./internal/integration"
```

The opt-in tests use temporary Git repositories and private bare origins. No historical service, Android device, real deployment or recursive project gate is involved. Run IDs below identify historical observations only. All files, failure causes for unavailable runs and Change names in the replay are synthetic. The tests measure real local check processes. They do not claim a saving for the combined release.

## What the fixtures represent

Under `internal/integration/testdata/proof-cutover`, `manifest.json` supplies the mutations. The separate `oracle.json` fixes expected members before execution. A bare member requires a pass, `!` requires an observed failure, and `?` requires an unresolved witness even if the command succeeds.

| Agreement provenance | Reduced workload |
| --- | --- |
| Broad Warden pair and S5 16976/16989 | Full and changed gates overlap on core, lint and a host scan. |
| S7 17009/17030 | Agent joins the diff from the common base. |
| S11 17134 and 17158, then 17186/17197 | Two failures before success. Synthetic agent and lease failures leave other tests green. |
| S12 17211/17220 | Sync extends the cumulative package scope. |
| Host seam and unique lint | A source reader outside the import graph detects a bypass. A separate changed package compiles but fails lint. |
| Partial and retry | The same core passes beside a broken agent, then the agent changes and passes. |
| Coordinated Changes | Two distinct delivery members share one synthetic candidate and identical required work. |

The run numbers come from the Warden Cutover agreement. No historical timings, package overlap percentages or undocumented historical diagnoses are replay inputs.

The T11 source observation in `proof_witness_test.go` records check 2e00645c3e1795320310bda3815253d0. Both 84f526701f9f and f15f5b5df lacked the expected daemon recovery test file. The latter had TestFleetR6_ControllerRecovery in the enginehost combination tests. The same Go selector runs against absent and moved controls. Only an executed passing test earns credit.

The Android base, three absent overlays, later blob identity and six names come from `testdata/proof-reuse/android.json`. A real Go source check fails on each missing file and passes on the later synthetic Kotlin declarations. This demonstrates source presence only. It gives no Android runtime credit.

## Historical merge derivation

Inspect the actual repairs with

```sh
git show --remerge-diff c023e562a -- internal/enginehost/reconcile.go
git show --remerge-diff b6107ba48 -- cmd/orrery/fleet.go
git show b6107ba48:.golangci.yml
```

* c023e562a9ad3e5d8eeecff1f3d81624cc4ece15 repairs the automatic merge in clearDetached. The reduction keeps the four-argument method and the old three-argument call. Go must diagnose too few arguments to m.clearHolder. Adding clearTimeout as the fourth argument repairs it.
* b6107ba48102fabcb6d7cc68d2084939e9437198 extracts validateFleet. The reduction retains the verify and validate branches, inspection, inventory and validation errors, loops, reporting branches and final write check. It replaces fleet dependencies with local values. Before extraction fleetCommand scores 16 against the historical gocyclo threshold of 15. The repair passes the argument tail to validateFleet and inspects that slice directly. Both functions then pass the same linter.

## Matched execution and accounting

The runner checks the three Git blob IDs in `testdata/proofcoverage/inventory.json` at bb66c901195661392f72f4c38a9ca35e6c798d2e. It extracts the diff, path predicate, package selection and scan loop from that exact changed script. The reduced full recipe runs lint and race tests with atomic coverage. The changed recipe runs lint, race tests and separate selected scans. Independent probes continue after a failure to retain mixed results. This is the Go portion of the old workload, excluding unrelated gate tasks and deployment.

For a comparison, call prepareReplay on each copy of the same input. Check that base, candidate and ordered delivery agree. Retain one canonical case for the oracle. Use a fresh ReplaySide per side for cold caches. For warm caches run Warm on the same passing seed before each measured sequence. This primes the Go and lint caches outside the journal. Keep the mutation order identical. The reductions test exercises both preparations in one smoke run.

Use Launch on each side and pass the corresponding journal slice to Observe independently of the reported observation. Keep controlled model and capacity responses labelled separately. These controls invoke neither and supply no queue measurements. The oracle test uses explicitly synthetic process costs. A process ID identifies one Bash measurement root including its descendants. Repeated identical consumer links cost once. Contradictory attribution fails. RunLinks records the attempts witnessing each member. DuplicateStarts counts repeated member executions, while Launches counts physical command trees including selection overhead.

Bash reports elapsed time externally. Linux process accounting supplies user and system CPU and peak RSS. Wall is cumulative across serial commands. Failure time overlaps the runner or overhead category. Missing metrics block savings comparisons. The oracle compares frozen receipts and coverage before accepting reduced duplication. Report time increases too. There is no elapsed-time assertion or extrapolation to historical runs.

## Combined R8 capture

Run the whole sequence from this checkout. The final filter also fails if the named test disappears.

```sh
orrery command run --limit 1200 -- scripts/in-devenv -c 'set -o pipefail; go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '\''^TestProofReplay$'\'' ./internal/integration | awk '\''{print} /^--- PASS: TestProofReplay \(/{ok=1} END{exit !ok}'\'''
```

The baseline is the pinned shell selection and reduced Go commands described above. The candidate builds orreryd and proofproject from the checkout and prints both binary hashes. Each temperature starts a separate pair of private caches. Cold means empty at sequence start. Warm primes each side once with the passing Warden seed. Cases run serially in manifest order, with independent repositories and the same reviewed declaration, base, candidate and ordered delivery on both sides.

For changed Go scope, inspect the dispatcher's selected lint and race packages. The paired requests both ask for the covering batch including the separate host reader. The daemon replay port holds the first admitted check at a FIFO until the second consumer attaches. Check the grant, start, evidence run and both stored observation links together. The daemon's synthetic Quota report acknowledges collection only. The reviewed claims dispatcher rechecks discovery and runs the real commands. Each command's external log, exit and arguments are checked against the returned member and artifact. The candidate witness reviewer receives the report and the scripted answer for each delivery member. The missing-test control deliberately proposes success to exercise the reviewer's refusal.

The partial case adds a local limit package imported by Core. Retry repairs Agent. Three further matched cases exercise integration, an unrelated advance of the private origin and a changed limit that breaks Core. The production stage driver receives the previous Core observation and new discovery. Its selection ledger, application adapter and scheduler queue are test ports. The adapter checks scripted decisions with the production applicability rules. The daemon executes fresh work using its own private SQLite store and controlled local capacity. For retained work the oracle checks the current processes separately, then joins the verified partial link and compares the complete member set. No old process is relabelled with a new revision.

Read the external cost rows in the printed column order. Positive deltas are increases. Runner starts count command trees, duplicate members count repeated results, and overhead starts include selection and the candidate daemon. The daemon envelope includes the dispatcher and runners. Subtract nested runner wall and CPU once before summing. Bash reports millisecond precision and GNU time supplies peak RSS on the candidate side. Failure time is a subset. The model column counts scripted applicability, selection and review calls. The separate scripted capacity admission appears in the grant log. Queue plus dispatch measures offer through physical start at the FIFO and overlaps daemon overhead. Baseline commands start directly. Queue time alone is unknown under driven time. Builds, fixture setup, cache priming and in-process test logic are outside the measured windows. These numbers describe this local reduction only. They give no estimate for historical runs, live capacity or model latency.

## Private release replay

Run from the worktree root on a Linux host with the project development environment.

```sh
scripts/in-devenv -c 'set -o pipefail; go test -tags sqlite_preupdate_hook,libsqlite3,proofreplay -count=1 -v -run '\''^TestProofRelease$'\'' ./internal/integration | awk '\''{print} /^--- PASS: TestProofRelease \(/{ok=1} END{exit !ok}'\'''
```

Read the source revision beside each private candidate. The historical cases
use the audited reductions for c023e562a (missing clearTimeout) and b6107ba48
(fleetCommand before extraction). Compare the command diagnostics
with the independent process journal and its per-obligation run links. A
nonzero exit alone cannot establish either defect. The origin lines come
from Git directly. The stale push control advances main to a different
ancestor of the repair so ancestry alone would permit publication.

Follow each R1 stage from the candidate and input digest to its stored run,
capture hash, inner exit and verdict. The fixture controls model decisions,
placement and stage resolution. A replay-only adapter calls the interpreter's
release and composition routines. The real daemon runs the configured
checks against private trees, and the release step pushes to private origins.

In combined, the producer fast-forwards and the reader crosses a conflict
round, integration, main sync and an edited release merge. Look for withheld
regression and solution proof, then a launch refusal with unchanged HEAD.
Both local claims pass. Comparing the delivered files from each repository
fails and the Director records needs_work. Compare the interaction runs
and snapshot after republication with those before repair. Only the current
Director can fulfill R1 on the fresh vector. Regression is due at green,
while fulfillment selects the claim phase. The separate clean merge shows
a failed after-release check retained alongside the published revision.
