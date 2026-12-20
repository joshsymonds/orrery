# Phase 3 · Earn the right to use Orrery for its own development

18 December 2026 · Owner agreed · [Canonical path](../direction.md) · [Decision 0009](../decisions/0009-delivery.md) · [Delivery plan and measured baseline](delivery.md#phase-3--evaluate-improvements)

See the [provider gate incident](../research/2026-12-20/provider-gates.md) for recovery regressions, verifier counts and disposable database measurements.

**Current implementation.** The [owner’s cutover decision](../decisions/0010-delivery-replacement.md#one-controller--19-december-2026) supersedes every reference below to selecting a separate build. New work, recovery and isolated Journeys use the same controller. The [cutover measurements](../research/2026-12-19/one-controller.md) distinguish the greeting fixture from Orrery’s own project policy.

The default roster has its own [Journey](../journeys.md). The comparison pack keeps its historical command name. Selecting that pack changes only which tests run. The full suite runs the smoke greeting and the interrupted review once each.

At commissioning, [delivery policy validation](../../internal/enginehost/ordinarypolicy.go) requires a pre-publication executable test with named tests and the independent verifier. Requirements based on supplied files, artifacts, a separately named judge or a post-release-only observation still need design work. They are refused before execution. The pinned project policy can require additional checks after release.

## Goal and operating authority

Deliver a released Orrery that can take a well-specified, ordinary software change from agreement to a reviewed, demonstrated and recoverable deployment at reasonable cost. Measure the entire path through acceptance. The owner approved this plan on 18 December 2026.

> To be clear: we will be implementing every change ourselves, in a worktree using TDD, outside Orrery -- including tests, runs, and releases -- until Orrery itself works. Don't use Changes through the engine right now.

> Agreed on all. Document this and begin it. Refer to the documentation and my existing approval to do this without Orrery wherever necessary.

Use direct worktrees on Vermissian, with standing permission to run directly on Gnomon as needed. Each machine performs its own deployment. Run workers, tests, checks, builds, reviews and releases directly. Do not use the live Orrery scheduler, agents or Changes for this work. The isolated Journeys fixture exercises Orrery as the software under test. Keep existing holds, resource budgets, mandatory checks, publication authority and the owner's decisions in force.

Establish shared expectations and interfaces first. Astra coordinates integration and evidence. Fan out independent work to Opus engineers in separate worktrees. Demonstrate a failing test before each repair, then capture the correction. Have fresh Fable review each substantial increment before merge. Resolve findings and verify the corrections. Use delta verification at release and observe the actual destinations. Keep the direct recovery path available throughout.

## Work order

The [parallel assignments](readiness-parallel.md) record the 19 December work split, shared interfaces and integration sequence.

The [replacement decision](../decisions/0010-delivery-replacement.md) updates the sequence. We began 3A, 3B and 3C together. Use `2390f451c` as the verified comparison. Now build the ordinary path across 3A, 3B, 3D and 3E together in `phase3/delivery`. Leave the initial 3C overlap experiment isolated until the replacement has a home for late failures. Build the corresponding Journey challenges alongside the changes. Keep existing Design, Contract, Plan, Change and Task identities, worktrees, fleet controls and durable recovery. Prefer improving a current interface over adding a second workflow.

| Slice | What to deliver | How to challenge it |
|---|---|---|
| 3A · Model calls | Retain the substantive proof judgment. Use the caller's validated return where it already establishes completion. Include routine metadata with substantive work, coalesce redundant Director wakes and keep context small. | A valid negative verdict completes the assignment without granting proof. Reject incomplete returns, wrong citations, contradiction and unsupported success. Exercise restart, missing evidence and actionable wakes. Count starts and prompts separately. |
| 3B · Evidence and storage | Share immutable discovery within an evaluation, join compatible work and reuse applicable observations across stages. Group judgments while preserving each recipient's verdict, producer link and withdrawal. Fetch only the relevant history. | Vary an input, toolchain, assertion, dependency, authorization or sampling requirement. Change one claim, withdraw one recipient and move the target during a wait. Keep unrelated evidence. Measure queries, actual launches and concurrent fleet responsiveness. |
| 3C · Orrery project policy | Overlap independent base cost measurement with planning. Keep reviewer, triage and ledger inputs complete. Select affected readers and preserve required coverage and all five release effects. Resolve the hosted isolation failure and distinguish other CI failures. | Compare narrow edits, shared fixtures and toolchain changes. Check base failure, late completion, cancellation and compatible sharing. Exercise the sandbox on a supported runner with isolation intact. |
| 3D · Complete engineering assignments | Give a capable engineer ownership from baseline through failing test, implementation, refactoring, checks and captures. Keep straightforward planning together. Fan out after shared interfaces where beneficial. | Verify test-first order, an already-satisfied claim, a blocked engineer and a correction. Demonstrate independent work and durable recovery without an extra session per transition. |
| 3E · Integrated review and fulfillment | Start with one capable independent reviewer for ordinary work where coverage permits. Preserve mandatory reviews until replacements demonstrate equivalent coverage. The Director separately judges each combined promise against the agreement. | Challenge omissions, security, reliability, maintainability, expensive queries and integration. Show a reviewer can obtain new evidence. Correct a finding without invalidating unrelated proof. Keep missing deployment facts open. |
| 3F · Readiness | Compare measured cost, wall time and outcomes against the baseline. Rehearse the actual repository policy on disposable targets, audit real delivery accounting and verify the released build. | Meet the evidence requirements below before recommending self-development. |

## What counts as ready

Use the [greeting Journey](../journeys.md) as the small, fixed comparison. The table preserves the initial comparison with the [longer-term experiment](delivery.md#the-greeting-experiment). The owner superseded the process threshold on 18 December. Specify the exact intended calls and account for each one. See the [call-site inventory and proposed trace](../research/2026-12-18/ordinary-delivery.md).

| Ordinary successful greeting | Baseline | Initial target | Longer-term investigation |
|---|---:|---:|---|
| Model process starts | 94 | ≤ 15 (superseded) | 3–8 |
| Prompt input | 961,773 bytes | ≤ 200,000 bytes | Measure cache use and cost |
| Proof discoveries | 92 | ≤ 20 | Only necessary distinct discoveries |
| Physical proof executions | 11 | ≤ 5 | 3–4 |
| Warden starts without contention | 0 | 0 | 0 |
| Unnecessary owner interventions | 0 | 0 | 0 |

Count interrupted starts, reused processes, commands, actual invocations and prompts independently. Retain exact reviewed expectations in deterministic tests and explain each delta. These targets apply to the fixture. Never cap production calls, recovery attempts or review. Explain any miss with evidence of necessity and affordability. Bring material acceptance changes to the owner.

* **Correctness.** Start through the normal owner entry point on empty migrated PostgreSQL. Never seed progress. Preserve before, red and delivered captures. Reject incomplete work, stale or contradictory evidence and unsupported judgments. Keep mandatory checks and independent challenges. Demonstrate recovery after interruptions during implementation and publication, bounded repeated work on a moving target, and responsive concurrent fleet activity. Verify the running build of each required member separately from a queued update.
* **Representative self-development.** Use a private repository with representative Orrery gate selection, reviewers, reports, proof stages and multi-step publication to disposable destinations. Cover a narrow CLI change, a PostgreSQL behavior change with a plausible expensive query, and two overlapping Changes sharing an interface while the target moves. Require evidence under representative load for the query challenge.
* **Delivery accounting.** On 19 December the owner [deferred comparative evaluation](../decisions/0008-engineer-selection.md). Check that actual assignments, costs, corrections and outcomes can be traced. Use [the commissioning plan](commissioning.md) for work before Magnum. No provider experiment is required.
* **Release and handoff.** Record Fable findings, corrections, checks, release identity, per-host outcomes, remaining risks and a readiness recommendation. A green greeting alone cannot trigger live work. Keep using direct worktrees until readiness is established. This plan submits no live Change.

## First measurements

On 18 December 2026 the private greeting on Vermissian failed only the stricter `delivery-work` expectation on the old behavior (`f804b4ef1` with the new budget test). At `89c569e7c` it passed all 24 checks. Run `just journeys delivery-proposal` and compare the private event reports described in [Journeys](../journeys.md). This comparison isolates typed proof completion and evidence gatherer labels.

| Greeting | Before | First 3A change |
|---|---:|---:|
| Model starts / prompts | 94 / 104 | 60 / 70 |
| Input bytes | 962,255 | 579,455 |
| Generic step judges / purpose calls | 35 / 4 | 5 / 0 |
| Verifiers / independent reviewers | 30 / 5 | 30 / 5 |
| Participant commands / discoveries / proof runs | 187 / 92 / 11 | 187 / 92 / 11 |

The [typed proof caller](../../internal/enginehost/proofmodel.go) retains substantive judgments and the engine persists the completion setting across restart. The [gatherer](../../internal/enginehost/evidencegatherer.go) already knows which Change it serves. It supplies the label directly. The comparison does not estimate provider costs or establish a speedup. The remaining work is above the initial targets.

### Observing a proof once

[Observation](../../internal/enginehost/proofphysical.go) now uses the recipe that launched the exact local attempt. A restart still resolves the recipe. Before reusing the recipe the executor checks authority, ownership, source, Warden request, placement, host and workspace. The project reporter checks host inputs. [Applicability](../../internal/enginehost/proofapplicability.go) checks the receiver's current claims before granting credit. Host drift during admission can surface as missing evidence through the reporter instead of an immediate stale result. Preserve the reason through recovery.

Fable's reviews led to a stricter claim basis, tests for both review forms, an explicit Warden request comparison and reuse of the existing placement checks. Race tests covered cancellation and rejoining, replaced checkpoints, lost ownership during the wait and changed claims after success. Follow up on structured preservation claims, missing reasons caught only after return, repeated verifier starts on recovery and abandoned local attempts after a refused observation.

The regression test first reported two recipe resolutions for one local launch and observation. It now sees one. The combined [greeting](../../internal/journeys/suite/delivery_budget_test.go) at `aeb61ba89` passed all 24 checks with 81 discoveries, 11 executions, one gate, one private publication and two postcondition calls. It used 60 starts, 70 prompts, 579,725 input bytes and 187 participant commands. Verifiers alone accounted for 30 starts, 325,508 bytes and 134 commands. No Warden started.

The first isolated greeting took 29.01 seconds before the change and 24.61 seconds after 3A. The combined greeting took 60.20 seconds alongside other packages under the race gate. Different loads and single samples preclude a speed comparison. These offline observations say nothing about provider caching or billing.

On Vermissian, `just check-changed a46c34fcb` passed at `bd074129d`. The subsequent `just check-changed bd074129d` passed at `aeb61ba89`. The latter included the three smoke Journeys. Adding `scripts/test-journeys prove repair` and `scripts/test-journeys case recovery-adoption` covered eight distinct cases and 108 passing assertions on that revision. Three packages exceeded twice their advisory CPU baselines in both gates (`cmd/orrery`, `cmd/orreryd` and `internal/journeys/project`).

### Planning while measuring the base

The [earlier rehearsal](../research/2026-12-17/delivery-rehearsal.md#base-cost-before-planning) overlooked a reader. The [planner](../../internal/planner/runner.go), [writer](../../internal/build/start.go) and [triage](../../internal/interpret/triage_prompt.go) read the failure ledger. [carryEnd](../../internal/interpret/runner.go) stores the node end first. A later failure ledger write can fail independently. Moving the planning dependency alone can lose the reason for a failure across a restart.

Five of ten initial overlap tests failed in the separate 3C worktree (`7b038c7e0`). Keep those tests there until the behavior is implemented. Start planning during measurement, persist late failures with their source and notify a running planner when there is new information. Test interruption across that handoff. In the isolated 3C experiment, test waiting at the first writer that needs the result and retaining reviewer comparisons. Do not wake a planner for a clean baseline.

## Current experiment · Replace delivery coordination and proof storage together

On 18 December the owner asked about building the intended system on a fresh branch using the existing primitives, and clarified the freedom to change storage.

> We can also alter the store. Nothing is set in stone here to do the right thing!

The owner accepted the recommendation on 18 December 2026. [Decision 0010](../decisions/0010-delivery-replacement.md) preserves the conversation. Schema details and the live migration plan remain open.

Use the measured increment as a comparison point. In a fresh worktree, build one complete path for the ordinary greeting, from agreement through combined fulfillment. Put 3A, 3B, 3D and 3E together for this path before tuning the old workflow further. Keep the actual owner interface, PostgreSQL, processes, Git, fleet admission, publication effects, independent review and recovery in the test. Delete superseded coordination in the experiment. Keep one execution path per delivery and compare branches on the same scenarios.

A [settled stage](../../internal/store/postgres/baseline.sql) currently names a request, application and verdict. [Revalidation](../../internal/store/proofstages.go) looks for a decision already recorded for the recipient. That representation can change. Store an observation once with its producer, inputs, sampling conditions and artifacts. Give each claim an independently revisable decision with its evidence, authority and reasons. A single review may produce many decisions. Keep current decisions cheap to read by claim and candidate. Preserve history for explanation and recovery. Check current authority and target again at the point of action.

Start with a black-box challenge where one measured result supports two claims. Withdraw one, change an input, restart between observation and judgment, and move the target. Check exactly what remains valid, what runs again and why. Count queries and rows read as unrelated history grows. Compare model starts, actual commands, prompt bytes, time and outcomes. Keep mandatory checks. Prove rollback, historical reads and safe handling of work in flight before any live migration. No production data conversion is part of this experiment.

### First experiment on the replacement branch

The [delivery package](../../internal/delivery/assessment.go) has a standalone [PostgreSQL ledger](../../internal/delivery/ledger/ledgertest/schema.sql). The [test helper](../../internal/delivery/ledger/ledgertest/install.go) installs the tables only in a newly created disposable database. The ordinary controller still opens its existing schema and runs its existing delivery path. This experiment establishes a storage and review interface. It gives no release authority.

The [greeting test](../../internal/delivery/ledger/assessment_test.go) runs the base Go program from the Journeys fixture. It closes the PostgreSQL pool after the capture and opens another on the same private database before reviewing. The second claim finds the capture. One scripted review of both claims refutes the greeting and confirms the zero exit status. Calling review again asks no questions. Withdrawing the first claim keeps the second verdict and both historical decisions. The capture is a test file. The reviewer reads it before returning either verdict.

| Challenge | Expected result |
|---|---|
| Target moves during a judgment | Refuse stale credit. Keep the measurement if its inputs remain valid. |
| Target moves away and back | A superseded revision still cannot commit. |
| Two clients revise the same claim | One revision wins. The other sees a conflict. |
| Delivery, recipe, sample, candidate or input changes | The previous observation cannot satisfy the new request. |
| Duplicate observation or decision arrives | Identical replay leaves one record. A conflicting replay cannot replace it. |
| A review omits a claim or supplies the wrong identity | Reject the malformed batch before writing decisions. |

Run directly on Vermissian from the development shell.

```sh
go test -race -count=1 ./internal/delivery/...
go test -v -tags measure -count=1 -run '^TestMeasureAssessment$' ./internal/delivery/ledger
just check-changed 2390f451c
```

The first query probe added 1,024 unrelated revisions. It exercised only one observation and no decisions. The follow-up below varies all of those inputs.

Fable's independent review found that the capture producer could differ from the candidate author. The code now checks the author even when a reviewer collects more evidence. It records the actor, reason and time for each revision, plus observation and decision timestamps. A replayed edit leaves the revision unchanged. Rebinding identical content cannot clear a verdict. A stale claim discovered before review identifies the blocked recipient so the caller can resubmit the rest. If one moves during judgment, decisions for compatible siblings survive. A late capture recognizes a compatible winner without replacing it.

### One verifier session per receiving claim

On 18 December 2026 the private controller on Vermissian handled the greeting through combined fulfillment. At `8fcd59b5f` the stricter test failed only the work count. The first working tree run passed all 24 checks. Reproduce with `just journeys delivery-proposal` and compare the [private reports](../journeys.md).

| Greeting | Before | Combined assessment |
|---|---:|---:|
| Model starts / prompts | 60 / 70 | 51 / 61 |
| Prompt bytes | 579,571 | 507,804 |
| Verifiers / independent reviewers | 30 / 5 | 21 / 5 |
| Participant commands / verifier CLI calls | 187 / 117 | 169 / 99 |
| Discoveries / physical executions | 81 / 11 | 72 / 11 |
| Warden starts / owner interventions | 0 / 0 | 0 / 0 |
| Elapsed seconds | 26.92 | 30.28 |

Nine ordinary judgments shared the observation and manifest reads at one pinned snapshot. Each saved one verifier start, two scripted CLI reads and one pre-review discovery. [Applicability and verdicts](../proof-runs.md) remain distinct. The [legacy recovery test](../../cmd/orreryd/fulfillment_wake_test.go) reproduces the former split write. With two committed applications and missing verdicts, recovery starts just two reviews with no new executions. Specialized task witness and candidate review stay separate. The offline run took longer in this pair. It establishes a work reduction only. Provider latency, cache use and billing are unmeasured.

Fable’s review surfaced a repeated read after an unavailable expectation, missing attribution for the joint verdict and a coverage refusal that required prose for verdicts the host would discard. The scripted verifier now reports missing evidence and reads afresh on another prompt. Each joint review names the applicability decision. A known coverage gap offers only missing outcomes. Tests check that a failed assertion and its doubts survive without changing applicability. The wider daemon tests also exposed responders inheriting the joint method through embedded stage services. Only the installed verifier now opts in.

The four greeting test invocations had different manifests. Integration changed the candidate commit on the same tree. Release changed the comparison and selection base. Fulfillment included the ordered delivery. The matching test name alone cannot establish that those differences are irrelevant. Keep all four until the controller can present the differences, authorization, sampling requirement and retained evidence for an explicit reuse judgment. The experimental ledger remains isolated.

### Evidence across claims on 18 December 2026

The replacement experiment now uses the [greeting recipe](../../internal/journeys/project/handoff_test.go), its Git repository and a disposable PostgreSQL database. Its integration and publication claims are test clients. The last full private controller run still measured **51 model starts and 11 physical executions**. These smaller experiments establish when work may be shared. They give no new end-to-end savings estimate.

- **Collection.** The interruption test first launched twice across a reconnect. The [ledger](../../internal/delivery/ledger/start.go) now records the admitted attempt before invoking the producer. Two clients racing to start one sample get one owner. A reconnect can finish that exact attempt. A different producer, input or attempt cannot complete it. If the original command is unresolved, the host must reconcile it. Starting again requires explicit authority for another sample.
- **Reporter.** In each of the three greeting cases, a single real Go test execution supported two separate scripted judgments. The original defect was refuted, the fixed candidate supported and a successful package without the named witness judged missing. The [report](../../internal/delivery/report.go) binds the attempt and discovered manifest to member outcomes, exit status and every cited output. Each reviewer receives verified bytes independently. The test stores the complete report in memory and on disk. Production artifact handling remains open.
- **Captures.** The first prototype trusted a receipt for unavailable bytes. The [capture tests](../../internal/delivery/ledger/capture_test.go) now change the bytes without changing their length, lose them during and after judgment, restore them and collect a replacement sample. Reading history still explains the original decision. Using it requires the verified bytes. A replacement inherits no finding.
- **Independence.** Fable found that omitting a coauthor on a sibling let that author review. The first binding now pins the complete roster for the candidate within its delivery. Every sibling uses that roster. The host must supply it from trusted authorship records. Two reviewers may disagree, each with their own timestamp and reason. A conflicting replay cannot rewrite either finding.
- **Movement.** Copying the old inputs after changing the target had hidden a real comparison change. The receiving client now resolves the new Git ref and repeats discovery. A second ref at the same commit keeps all findings and their origin. A changed comparison base needs a new measurement. The host must still check the actual ref and authority when acting.
- **Scope.** A valid manifest digest alone had admitted a different candidate and a missing required toolchain. The [measurement](../../internal/delivery/measurement.go) now checks the reviewed recipe and required inventory against discovery and the separately resolved commit and tree. Independent samples, fresh work, deployment, claims and ordered delivery stay outside this experiment.

The [query probe](../../internal/delivery/ledger/measure_test.go) repeats the same current-claim read after adding 1,024 other candidates, revisions, starts and observations plus 2,048 findings in the same delivery. The larger run used one index search per table, 15 shared buffer hits and returned one claim with its roster, attempt, observation and two findings. Query plans and times are diagnostics. This measures one read. Review still reads each claim and commits each finding separately. The writer uses the controller's general write locks. Measure delays to unrelated admission before adopting this path.

Reproduce from the replacement worktree in the development shell on Vermissian.

```sh
go test -race -count=1 ./internal/delivery/... ./internal/journeys/project
go test -v -tags measure -count=1 -run '^TestMeasureAssessment$' ./internal/delivery/ledger
just check-changed d72957d14
```

### Committing a joint assessment

On 18 December 2026 the private controller on Vermissian used the existing proof ledger to commit each positive applicability decision and its paired verdicts in one write. Each request still has its own result. A negative applicability decision leaves the obligation outstanding. The experimental ledger has no production writer. Reproduce the [ordinary delivery and restart](../journeys.md) with `just journeys delivery-proposal` and `just journeys delivery-proof-restart`.

| Greeting | Split write at `179f86dae` | Joint write | Joint write with restart |
|---|---:|---:|---:|
| Starts / prompts | 51 / 61 | 51 / 61 | 53 / 63 |
| Verifiers / independent reviewers | 21 / 5 | 21 / 5 | 23 / 5 |
| Participant commands | 169 | 169 | 168 |
| Discoveries / physical executions | 72 / 11 | 63 / 11 | 65 / 11 |
| Warden starts / owner interventions | 0 / 0 | 0 / 0 | 0 / 0 |
| Prompt bytes | 507,804 | 507,805 | 529,132 |
| Elapsed seconds | 22.43 | 22.51 | 22.07 |

The ordinary trace has eleven discoveries at each of inventory, reservation after selection, launch preparation, and before and after applicability judgment. The two specialized task reviews each recheck before and after judgment. Release revalidates four times. The nine joint answers save nine duplicate discoveries immediately before filing and nine separate ledger writes. Timing and prompt bytes are observations from individual runs with scripted providers.

The [restart](../../internal/journeys/suite/proofrestart_participant_test.go) waits for both integration prompts. Each unfinished judgment gets a new verifier and a fresh input check, using its original observation. Only the proposal case queries gate sizes. Stopping at the first prompt instead caught the other discovery during cleanup on an offline node. The controller hung waiting for Git. [Cleanup](../../internal/enginehost/proofrecipe.go) now shares the existing ten-second timeout across the removals. An unreachable member may retain temporary worktrees. The [cancellation test](../../internal/enginehost/proofrecipe_test.go) checks that cleanup runs with a live deadline after cancellation.

The [daemon tests](../../cmd/orreryd/fulfillment_wake_test.go) inject a write failure before commit and a lost acknowledgment after commit for two receivers. Before commit both judgments repeat. After commit neither repeats. Both keep the original two executions. Following Fable's review the coordinator now refreshes ownership for a refusal too, so a receiver detached during judgment cannot stall its siblings.

### Evidence reads within one write

The [Linux file-open test](../../internal/store/proofjointreads_linux_test.go) measured a six-record application and review with three outputs. Before the change each file opened six times. The same append now opens each file once, retaining all 18 per-output authorizations. The store resolves each reference against the run and candidate, then checks every distinct file, digest and size before persisting. A corrupt file blocks the append. A subsequent transaction checks the bytes again. The counts measure file opens only. Database queries, lock duration and provider costs were not measured by this test.

The [prior observation test](../../cmd/orreryd/proofprior_discovery_test.go) uses two measurements and two additional receiving claims in PostgreSQL. Each new joint judgment of a prior observation needs two live discoveries around the model call, down from three. After an interrupted acknowledgment each restored result still needs one live check. Neither the judgment nor the command repeats on that replay. These claims use compatible evidence in the daemon fixture. The control greeting still needs eleven recipe executions. The private agreement below commissions four.

### Private ordinary delivery · 19 December 2026

The owner asked to aim for the exact decisions and keep only the callers needed for them. Following the [inventory](../research/2026-12-18/ordinary-delivery.md), the owner directed “Good. Execute the plan.”

The [paired controller runs](../research/2026-12-19/private-delivery.md) reached real private publication and combined fulfillment. The existing policy used 51 model starts and 61 prompts. The scripted owner accepted a different private policy that used four starts and five prompts. Two post-publication assessments now reach the Director through tools. They still require individual answers before the combined judgment. The gate, typed judgments, publication checks and owner decision remain. A separate negative case stopped before publication when an agreed CLI example was absent despite passing tests.

The controller also stopped an optional check skip whose premise the diff refuted. A passing baseline reached the planner before any writer started. Interrupting the independent review required one replacement reviewer and two fresh discoveries. The resumed reviewer judged the same two observations together. None of those scenarios demonstrates a full repair after a refusal.

The comparison used the existing PostgreSQL records for progress and an explicit test build. The isolated assessment ledger remains a research fixture. The subsequent cutover removes the separate build.

### Parallel integration · 19 December 2026

The [first joint comparison](../research/2026-12-19/readiness.md) measures the private controller at four, five and six starts with different duties. An admitted result for the exact merged candidate now precedes review. The specialist case uses the actual project rule text and measured gate output. The pack also runs the offline evaluator on the same reports. Fable's review led to changes in restart handling, placement, interrupted work, the Director handoff, test selection and work attribution.

### Final integration and switch · 19 December 2026

The owner requested the switch and an earlier merge after independent review.

> No, we should switch Orrery. Let's be brave. Or rather, I don't really see a reason not to do it. I want to get a final review and merge this branch in before it becomes too distant to do so.

Four Astra leads covered planner context, Director reads, repeated discovery and specialist evidence. Fable reviewed the integration with main, including the default controller. The [six private deliveries](../research/2026-12-19/merge.md#what-changed-in-the-six-journeys) keep four starts and four measurements on the stable path. Discovery fell from 24 to 20 calls. The specialist receives the candidate and base results. Reuse requires the same reviewer, assignment, candidate and output. The [compatibility check](../research/2026-12-19/merge.md) uses the repository’s real proof declarations. The switch must carry those obligations forward. The [19 December clarification](../decisions/0010-delivery-replacement.md#cutover-update--19-december-2026) permits a reset of affected delivery data and replacement of its schema and code. Keep development and tests direct while resolving the incompatibility. Record the build and the result on each machine when switching.

### One controller · 19 December 2026

The first release, v0.87.0, still ran the previous controller. The owner chose to remove it. Use the built-in workflow for the greeting and ordinary projects alike. Capture baseline and candidate evidence during implementation. The planner selects verification, integration runs the selected checks and mandatory floors, and the independent reviewer judges the final candidate before publication. The Director assesses the delivered combination. Resolve gaps on that path and preserve the receipts.

The [comparison](../research/2026-12-19/one-controller.md) records the six deliveries after removing the selector. Continue direct development outside the engine. Verify recovery, authority and the installed build on each host before reporting deployment.

### Next integration boundary

[One competing push](../research/2026-12-19/private-delivery.md#main-moves-during-review) now costs one release integrator and one fresh reviewer. A failing merge preserves the other commit and stops before publication. The Director gets one detailed prompt. A discarded, unstarted prompt remains recoverable. The planner can still claim its recovery turn, which falls outside this measurement. The private project exercises the specialist in a real delivery. The ordinary greeting retains its smaller policy for comparison.

A second competing push during review invalidates the first merge. Both neighbors survive, and only the current merge reaches either destination. Next exercise two independent Changes sharing an interface. Show what survives a later attempt and what stops churn when work is no longer advancing. Exercise Orrery’s actual proof stages, specialist review and release effects privately before cutover. Check that every judgment requiring gate output receives it and measure any duplicate review. The [task activation](../../internal/enginehost/taskproof.go) and [prior selection](../../internal/store/proofprior.go) currently limit sharing across stages. Use the first compatible measurement to replace that coordination. No current greeting handoff is an exact match across all inputs. If selection changes, show the difference to the authorized reviewer. Preserve distinct test-first captures, mandatory checks and deployment checks. Keep existing Journey expectations until a measured end-to-end run explains each change.

Resolve the complete author roster and each reviewer from live authority. Bind one durable attempt to the admitted fleet command and its retained outputs. The restart Journey now covers controller loss during judgment after capture. Interrupt publication and reconcile an uncertain start in the controller. The isolated schema has no controller wake or live migration. Keep cross-delivery reuse out of scope until authority, input and sampling checks are demonstrated.

## After readiness

The [commissioning plan](commissioning.md) moves the shared Shipper before Magnum. Full Magnum, new delegation primitives, model selection experiments, broader Warden allocations and an evaluation corpus product can follow. Keep collecting examples now. Do not make those projects prerequisites for the first trustworthy delivery. See the [decision index](../decisions/README.md) for which aspects still need decisions.
