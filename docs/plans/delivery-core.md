# Candidate delivery

22 December 2026 · [Owner decision](../decisions/0015-candidate-delivery.md) · [Rebuild history](delivery-rebuild.md) · [Journey agreement](journeys-agreement.md)

Work in `work/delivery-core`. The base `16bf17e4b` combines the measured rebuild at `8063af189` with provider support through `5854466f2`. Keep the live provider Change paused. Use direct, bounded tests on Vermissian and private Journey destinations. No live release or data removal in this cut.

## Path

```mermaid
flowchart LR
  B[Blueprints and agreement] --> E[Responsible Engineer]
  E -->|Delegate as needed| F[Fleet members]
  F --> E
  E --> C[Assembled candidate]
  B -->|Existing work and base| C
  C --> G[Required checks]
  G --> R[Independent acceptance]
  R -->|Specific finding| E
  R --> S[Shipper]
  S --> D[Director checks delivered behavior]
  E -.-> O[(Observations)]
  G -.-> O
  O -.-> R
  O -.-> D
```

## Implementation order

1. **Boundaries.** Retain the accepted agreement and revision, current owner, base and candidate, open assignments, immutable observations, findings and publication effects. Reuse the controller's authority and fleet admission. Delete redundant decision interfaces at their callers.
2. **Existing candidate.** Take a real revision relative to the agreement base. Gather missing before and after observations on the correct trees. Run applicable mandatory checks, independent acceptance, correction, private publication and combined conformance. Reject stale, unrelated, unreviewed or unidentified revisions. Never fabricate engineering history.
3. **Commissioning.** Give an Engineer the outcome and known constraints. Make investigation, test selection, delegation and repairs part of that assignment. Keep automated capture and attributable receipts. Avoid mandatory model turns for successful handoffs, metadata, individual evidence items or planning a simple assignment.
4. **Independent challenge.** Start from the agreement and assembled software. Cover conformance, security, performance, reliability and engineering quality in one investigation where possible. Preserve required specialists, unresolved findings, live evidence duties and protected outputs. Return concrete defects to the responsible Engineer.
5. **Fleet and correction.** Exercise interruption before and after an effect, independent contributions on eligible members, movement of the target and retained work. Check actual delivery at each destination. Keep owner decisions, pauses, budgets and the current release fences.
6. **Deletion and integration.** Trace callers before deleting duplicate prompts, interfaces and state. An accepted policy cannot silently lose its required checks. Keep one production path. Review remaining compatibility and data implications before any cutover.

## How we know

Use TDD on each boundary. In real private PostgreSQL Journeys assert the assembled Git revision, failing or preserved control, working behavior, exact role starts, physical commands, independent findings, release postconditions and owner interventions. Seed defects in the inputs only. Never seed delivery progress. Compare the mixed case with its [18 starts, 38 discoveries and 21 Go invocations](../research/2026-12-22/evidence-reuse.md). Count elapsed time and prompt size separately. Three to four starts is a hypothesis for simple work, never a runtime limit. Preserve the held-out skipped, non-discriminating, misleading and broken tests. Record measured deltas and exceptions before claiming success.

## Implementation record

The plan describes the destination. Mark a slice demonstrated only with its failing control, integrated revision, command and result. Independent review precedes a production merge. The previous [rebuild tracker](delivery-rebuild.md) retains historical measurements and outstanding migration questions.

### Integrated on 22 December 2026

The [measured run](../research/2026-12-22/candidate-delivery.md) covers implementation revision `35a02656c`. All 41 selected Journeys passed together with 683 checks. Project preflight against `16bf17e4b` reported zero issues. The build, evidence and planner package suites passed, alongside focused store, controller, interpretation, tool and Journey tests. The full repository release gate and production delivery remain untested here.

| Boundary | Failing control | Result at the integrated revision |
|---|---|---|
| Accepted assignment | Missing planner step blocked verification. Missing planner role parked an initial assignment. | The accepted Plan writes T1 without a creation trigger or planner turn. Its verification record survives interruption. An absent step on an ordinary planner turn still earns no verification. No planner starts in the greeting or Blueprint happy cases. |
| Existing work | The offered-commit Journey caught an unexpected writer. | The controller checks the execution host, ancestry, scope, clean checkout and protected tests. The reviewer judges the assembled revision. The observer checks ancestry and tree identity after private publication. |
| Baseline | A completed observation that contradicted a prediction parked the assignment. | The Engineer receives the receipt. Timeouts stay unresolved. Passing controls, missing tests, broken builds and non-discriminating evidence have distinct controls. |
| Correction | A new confirmed defect or failed capture started an extra model. Four stalled-work cases failed when this turn disappeared. | The Engineer receives the concrete defect. A second failed repair exposes why help is needed. Unchanged retry keeps the 13 Go calls and four gates. Explicit remeasurement adds two calls and one gate. |
| Evidence | Live progress lacked the before and candidate receipts. A first implementation built the index on planner reads too. | Use `plan_get` with a Change and `part=progress`. The owner and Director get a per-Requirement index, including missing observations. The planner retains aggregate reads. |
| Independent acceptance | Earlier findings disappeared and the review prompt led with the author's account. | One release investigation starts with the agreement and keeps findings from labeled prior reviews. Required specialist reviews remain. A visually wrong CLI with green tests stops before publication. |

### Direct assignment with supporting evidence

On 22 December at `b2b9dcf14` the [mixed Journey](../journeys.md) went through the same assignment as the greeting. The Director attaches a regression, a passing control and a measurement to one Change. The controller uses the accepted task and agreement for both identification and control checks. It authorizes the blind question without loading prior observations. A single answer names the three assertions by index. A missing or duplicate index invalidates the batch. An uncertainty stays with its item. A changed solution or reordered evidence changes the question. Explicit corrections can still address one item.

The earlier [measurements](../research/2026-12-22/candidate-delivery.md) used a separate initial planner and three blind questions. The new run used scripted peers and real PostgreSQL, controller, fleet, Git and private publication. All 23 cases passed together with 363 checks. Times below come from `timing.wall` and include fixture setup and cleanup. Host load and concurrency vary. Starts count processes and prompt bytes sum all turns.

| Journey | Starts before → after | Prompt bytes after | Discoveries | Go test commands | Seconds |
|---|---:|---:|---:|---:|---:|
| `delivery-proposal` | 3 → 3 | 24,346 | 12 | 9 | 14.90 |
| `delivery-existing` | 2 → 2 | 17,413 | 12 | 9 | 15.73 |
| `blueprint-delivery` | 3 → 3 | 28,316 | 12 | 9 | 19.75 |
| `delivery-mixed` | 18 → 15 | 113,121 | 38 | 21 | 36.70 |
| `delivery-mixed-preservation` | 18 → 15 | 113,111 | 38 | 21 | 30.32 |
| `delivery-mixed-corrected` | 20 → 17 | 149,190 | 40 | 21 | 49.25 |

The mixed case used one Director, one Engineer and 13 verifier starts. The 13 cover three baselines, two gate recipes, one identification, six receipt assessments and independent acceptance. The forged quotation adds a planner, a verifier and two inventories. It keeps every physical test result. Skipped, uncompiled, control-only and non-discriminating evidence each stopped publication. The [discovery breakdown](../research/2026-12-22/evidence-reuse.md) still applies.

An earlier four-way run under contention hit a fixture cleanup timeout and an unexpected Warden start. The controller now drains before the local node exits. The two-way run passed with unchanged timeouts and model budgets. At `5e64afbcd` the mixed, preservation, corrected and zero cases also passed together at four-way concurrency with 55 checks. No Warden started in that run. The mixed case used 113,796 prompt bytes. The earlier Warden trigger under competing load remains unexplained.

The project dropped six old binding aliases while keeping the active stages, existing pins and mandatory gates. The controller now uses one manifest reader for the accepted base and ordered candidate release. The unused fallback that picked an individual step by kind is gone. Focused checks covered two commands of the same kind, a missing or malformed file, explicit contract steps and an unreadable candidate. Project preflight against `cc034942d` passed with zero issues. This pass added ten net lines of production Go excluding generated code and Journey fixtures. The savings so far are in model invocations and redundant interfaces. The full gate, production publication and independent review are still outstanding.

Reproduce from the development environment with a fresh report directory.

```sh
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -timeout 20m -parallel=2 -count=1 -v \
  -run '^TestJourneys$/^(delivery-mixed(-control|-corrected|-zero|-skipped|-uncompiled|-preservation)?|delivery-existing|delivery-proposal|delivery-policy(-retry)?|witness-(retry|command|correction|forged|direct|ambiguous|token|pause)|blueprint-delivery|ordinary-restart|fleet-work|delivery-interruption-effect)$' \
  ./internal/journeys/suite
```

### Comparing the same work under two project policies

The original mixed project explicitly requires task assessments. The comparison project already delegated assessment to release. Its old three-start run could publish without a blind identification or an isolated reproduction of the supporting test. The new run adds one blind identification for the whole assignment. One independent reviewer judges the three comparisons alongside its existing duties. Both projects keep the mandatory package gate.

These are two inputs to the same controller at `a100e7d08`, with the same assignment, test edits, measurement, private destination and scripted peers. The strict project also requires task gate recipes. The difference measures the cost of the two policies on that input. It does not measure a speedup on Orrery's own pinned project, which still binds task evidence and gates in [its policy](../../.orrery/proof-stages.toml).

| From agreement through fulfillment | Explicit task stages | Integrated assessment |
|---|---:|---:|
| Director / Engineer / verifier starts | 1 / 1 / 13 | 1 / 1 / 2 |
| All prompt bytes | 113,121 | 32,889 |
| Recipe discoveries | 38 | 12 |
| Recipe executions | 15 | 4 |
| Go test invocations | 21 | 12 |
| Measurement collector starts | 7 | 2 |
| Package gates | 1 | 1 |
| Wall seconds in this run | 67.17 | 26.94 |

The collector ran once at the base and once on the solution. Each of the two tests ran on the original base, on the solution and with the assembled test files isolated on the base. The third observation distinguishes a defect from a change to the test itself. The other six Go invocations cover the mandatory package gate, four recipe checks across publication and fulfillment, and a checkout of the published tree. Discoveries count inventory calls separately from test execution. Host contention and concurrency affect elapsed time. These model processes were deterministic peers.

The integrated review receives each assertion, both receipt IDs and the actual output tails. The controller checks the reviewer's citations against the retained output and requires a separate demonstration of change alongside a preservation control. Its release snapshot now provides both the task and integration evidence. The former extra Change and check reads are gone. A replay of an identical blind question reuses the answer. A changed solution needs fresh identification. The selected overlay keeps the key of its original fleet check. The regression test added at `e9e602061` caught the controller accepting a matching check from an assignment the integrated tree does not contain. The controller now validates the selected overlays once, shows them to the reviewer and checks its answers against those same receipts. A controller test also withdraws an overlay during review without changing the candidate revision and requires a stale result.

The two-way run at `a100e7d08` overlapped heavy checks on Vermissian. Twelve of 19 cases passed. Six failed on an unexpected Warden prompt, and `delivery-mixed-zero` failed during cleanup. The original private reports record the Warden starts and omit their triggers. Host load is a hypothesis. Failed Journey logs now include recognized controller wake categories without copying the prompt. The expected work, timeouts and admission rules are unchanged.

With the competing builds finished, all 12 selected Journeys passed together at `dd610abb5` with this plan in progress. They made 188 checks, including 100 in the seven comparison cases, with zero Warden starts. The run includes all seven previous failures. Those cover the existing-candidate offer, restart, planned skip and independent refusal. The successful comparison used four starts, 32,993 prompt bytes, 12 discoveries, 12 Go test invocations and 38.01 wall seconds. Both the change and its preservation variant reached private publication and combined fulfillment. The reviewer attempted approval with a skipped test, an uncompiled overlay, a broken passing control, an unchanged zero measurement and a fabricated quotation. Each stopped before publication, leaving the agreement unfulfilled. Reproduce the selection from the development shell with a private output directory.

```sh
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -failfast -timeout 20m -parallel=2 -v -count=1 \
  -run '^TestJourneys$/^(delivery-comparison(-control|-preservation|-forged|-uncompiled|-zero|-skipped)?|delivery-mixed-zero|ordinary-skip|ordinary-refusal|ordinary-restart|delivery-existing)$' \
  ./internal/journeys/suite
```

Run `scripts/test-journeys prove delivery-evidence` in the development shell to exercise both policy fixtures, their negative cases and the existing retries. Use the individual names `delivery-comparison` and `delivery-mixed` to compare successful delivery.

### Moving a pinned claim to integrated assessment

The project can keep all ten of its bindings. The controller recognizes the optional top-level setting `integrated_comparisons = true` in `.orrery/proof-stages.toml`. A directly assigned contribution with plain command receipts, each traceable to its accepted Requirement or to the assignment's supporting evidence, can use it when all three task assessments cover only the same mandatory claim reporter. Its task gate still runs. The integrated review gets the actual before and after evidence. The same typed assertions, witnesses and separate runs feed the project recipes on the assembled and delivered revisions. Authority and current receipt checks still apply. Other duties, independent samples, named artifacts and previous pins keep their original assessments.

Deploy the reader before enabling the setting. An earlier daemon rejects the new TOML key. The controller commit therefore keeps the existing project file readable. Enable only after the operator confirms that all readers and any rollback version understand the setting. Keep each older pin with its work.

The following private Journeys ran against the working tree based on `bf1b56488`. Each used real processes, PostgreSQL and Git, with scripted models. Compare the first row to the original fifteen-start mixed project. The two correction cases use the four-start integrated project. Elapsed time includes machine load and is a measurement only.

| Journey | Starts | Prompt bytes | Discoveries | Recipes | Go tests | Collector starts | Seconds |
|---|---:|---:|---:|---:|---:|---:|---:|
| `delivery-comparison-pinned` | 6 | 44,651 | 16 | 6 | 16 | 4 | 36.77 |
| `delivery-comparison-corrected` | 6 | 81,353 | 16 | 6 | 14 | 2 | 36.86 |
| `delivery-comparison-corrected-moved` | 7 | 88,899 | 16 | 6 | 15 | 2 | 42.72 |

The pinned project retains two independent task gate assessments besides the four starts of the integrated project. It measures the contribution at the base, on the solution, on the assembled candidate and at fulfillment. A skipped requirement cannot remove a mandatory task comparison. The new tests cover exact command counts, before and after reports, the approved candidate and private delivery.

Both correction cases begin with a fabricated citation. Recovery authorizes a second review. That review has to address the indexed original finding using the actual receipt. The original Engineer and the blind question each start once. The release recipes run for each attempt and again at fulfillment. A target change additionally starts an integrator and checks the new merge. The new candidate needs its own approval.

The first concurrent selection passed 13 of 14 Journeys. It included the four fleet scenarios, restarts, missing evidence, a refusal and both corrections. A controlled test held the fixture node between its first heartbeat becoming due and the controller receiving its health. The old barrier allowed a gate to observe missing readings. The new barrier waits for the report and checks the stored readings. The original six Warden prompts lacked wake reasons, so their exact triggers remain unknown. The mixed zero measurement reached its expected refusal but the daemon exceeded the cleanup deadline.

The later two-way run at the working tree for `4505e36b8` passed both corrections, the pinned case and the zero-measurement refusal. Cleanup of the latter took 0.34 seconds. The earlier missed drain deadline remains unexplained. On a forced stop the supervisor now records the last recognized drain phase and step, without copying log bodies.

Blind identification reads previous successful answers across retries of the same assignment. A failed or uncertain answer stays visible with its step and cause. Only an authorized new node attempt can replace it. Changed assignments, actors, base, solution, items, claims or policy inputs cannot silently inherit that answer. The review still binds the assembled candidate. A failing store control reproduced an unregistered retry being treated as authorized. The corrected store rejects missing and stale attempts.

### One Engineer across two fleet members

The paired Journey began with an out-of-root workspace refusal. The first corrected run on one member passed all 29 checks with a planning step. The two-member tests then exposed a host refusal, a contribution recorded on the wrong host and an early repeated handoff that stopped both contributors. A separate interruption test found the controller willing to reattach a live contributor after its Engineer's stop had committed. Each has a regression control.

The working tree committed as `d1bb6d95a` ran `delivery-paired-delegated` concurrently with `delivery-comparison-pinned`. Both passed. Reproduce with `just journeys delivery-paired-delegated` and `just journeys delivery-comparison-pinned` in the development shell.

| Journey | Checks | Starts | Prompt bytes | Discoveries | Recipes | Seconds |
|---|---:|---:|---:|---:|---:|---:|
| Two contributors | 29 | 5 | 25,695 | 12 | 4 | 15.88 |
| Integrated policy with task gates | 15 | 6 | 45,022 | 16 | 6 | 17.75 |

The Director commissioned the Engineer directly. Two real joined worker processes in private host namespaces each wrote one repair. The test checks the process host, overlapping work, base revision, owned paths, returned commit, explicit Git fetch, both parents in published history and the behavior with each part separately and together. The Engineer's repository must lack each commit before transfer. One independent reviewer accepted the assembled result. No Planner, separate contributor judge, Warden or owner intervention ran. The private filesystem supplies Git transport between independent object stores. This exercises no live provider or public remote.

Explicit Change labels keep the placement restriction. A contributor can request a member through normal placement and inherit the assignment for admission, pause and budget. Workspaces and transfer still have to be arranged by the Engineer. The controller checks open descendants before handoff and restores only those whose Engineer has not ended. The lookup follows indexed caller links without reading other steps’ prompts, results or verdicts.

### Concurrent acceptance run

At `c5c8d01ec`, all 20 selected Journeys passed all 294 checks in 122 seconds on Vermissian. Three worlds could run at once under a shared six-core quota and 11 GiB memory cap. The four Warden starts were required, two for `fleet-contention` and two for `fleet-remote-only`. No other Journey woke Warden. The original zero measurement stopped publication and drained in 0.37 seconds. The five defective comparison inputs also stopped publication. Existing work, interruption, target movement and corrections passed. The run did not establish why the original daemon failed to drain.

| Through combined fulfillment | Starts | Prompt bytes | Discoveries | Recipe runs | Go invocations |
|---|---:|---:|---:|---:|---:|
| Existing candidate | 2 | 17,413 | 12 | 4 | 9 |
| Direct with supporting comparisons | 4 | 33,058 | 12 | 4 | 12 |
| Two contributors in independent clones | 5 | 25,612 | 12 | 4 | 9 |
| Integrated comparisons with mandatory task gates | 6 | 44,820 | 16 | 6 | 16 |
| Corrected review | 6 | 81,522 | 16 | 6 | 14 |
| Corrected review after target moved | 7 | 89,068 | 16 | 6 | 15 |

The peers supply deterministic model responses. The numbers measure the work requested by the controller. They do not predict subscription latency, cache hits or model judgment quality. From the development shell, retain the reports and check the selection size as well as the exit code.

```sh
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -timeout 20m -parallel=3 -v -count=1 \
  -run '^TestJourneys$/^(delivery-comparison(-control|-preservation|-forged|-uncompiled|-zero|-skipped|-pinned|-corrected|-corrected-moved)?|delivery-mixed-zero|delivery-paired-delegated|delivery-existing|ordinary-(restart|skip|refusal)|fleet-(work|contention|remote-only|join))$' \
  ./internal/journeys/suite
jq -se 'length == 20 and all(.[]; .Passed and all(.Checks[]; .Pass))' "$ORRERY_JOURNEY_OUTPUT"/*.json
```

The reader passed `just preflight d7af66185` and the affected tests in the controller, store, engine host, policy, tools, kinds, clock and Journey packages. The follow-up branch `work/delivery-core-activate` changes only the project opt-in and its test. The policy test first failed against the unmodified file and then passed against the opt-in along with the whole check inventory, stage and Android input tests. Run the reader first. After confirming the readers, enable the project setting for new pins. No activation edits an existing pin or clears delivery history.

### Removing the planner turn from direct assignments

At `8047e8bc9`, all 36 selected Journeys passed all 611 checks in 261 seconds on Vermissian.
The accepted Plan creates the first task in the same transaction as the Change. The ordinary Journey reads
the owner's history and fails on any planner turn or creation trigger. The old synthetic turn cost no model
start, so the improvement here is less controller work. An intervention before the build still takes priority.
The 20 scenarios from the previous run kept their counts for starts, discoveries, recipe runs and Go invocations.

| Journey | Model starts | Prompt bytes | Discoveries | Recipe runs | Go invocations |
|---|---:|---:|---:|---:|---:|
| Existing candidate | 2 | 17,413 | 12 | 4 | 9 |
| Direct assignment | 3 | 24,515 | 12 | 4 | 9 |
| Blueprint delivery | 3 | 28,485 | 12 | 4 | 9 |
| Combined correction at `7907a1484` (failed) | 12 | 152,769 | 55 | 14 | 31 |
| Combined correction with reuse | 13 | 164,749 | 54 | 13 | 30 |

The combined correction exposed an unrelated failure. The same observation had different lookup keys in
different verifier sessions. We now compare the facts independently of those keys and retain the real key
for authorized reads. If another observation lands during preparation, check again for an existing answer
before launching. The fourth verifier chose to share the greeting measurement. The Journey requires both
that decision and the physical command count. The mixed zero case passed after earlier intermittent shutdown
timeouts. Added shutdown tracing leaves the timeout intact. The cause remains open.

After the error handling and proof lookup cleanup at `084ef4d5d`, both the direct assignment and combined
correction Journeys passed again (47 checks). These runs use private destinations and scripted models.

```sh
export ORRERY_JOURNEY_OUTPUT="$(mktemp -d)"
ORRERY_JOURNEY_PROOF=all go test -timeout 20m -parallel=3 -v -count=1 \
  -run '^TestJourneys$/^(delivery-comparison(-control|-preservation|-forged|-uncompiled|-zero|-skipped|-pinned|-corrected|-corrected-moved)?|delivery-mixed-zero|delivery-paired-delegated|delivery-existing|ordinary-(restart|skip|refusal)|fleet-(work|contention|remote-only|join)|delivery-proposal|blueprint-(delivery|observation|image|mismatch|correction|restart)|delivery-(group-hold|detour|detour-restart|interruption-effect|stalled|corrected|paired-repair)|commission-grouped|ordinary-move)$' \
  ./internal/journeys/suite
jq -se 'length == 36 and all(.[]; .Passed and (.Checks | length > 0) and all(.Checks[]; .Pass))' "$ORRERY_JOURNEY_OUTPUT"/*.json
```

### What still needs work

These notes describe the handoff at `ccacd8671`. See [Engineer ownership](#engineer-ownership-on-22-december-2026) for the follow-up and remaining rollout limits.

* Trace the three planner turns in the combined correction. Test whether an Engineer can take the actionable finding directly while preserving independent judgments and the authority to change the Plan. This Journey used 13 starts including two judges and four verifiers.
* A profile or gate invalidated during a hold may still waste a baseline run before the writer discovers the problem. Exercise the moved base before changing eligibility checks. Keep the attention query aligned with new notification types. Listing every completed assignment would bring back repeated reads.
* The synthetic turn existed only on development branches. No migration of pending work from those scratch databases has been exercised.
* The Director guide and smoke path commission an Engineer directly. Work without an assignment still invokes planning. Existing task records, split and dependency operations, exceptional rulings and required project policies have active consumers. The controller can still orchestrate split work. Delegation now covers concurrent members with provisioned paths. Work across physical machines with separate filesystems requires a reachable Git transport and its own observation.
* Activate the reviewed policy in a separate rollout after the reader is available. The pinned Journey tests a private project with the same claim and gate structure. A production rollout would require its own observation of the real project.
* Receipt links describe work at their own revisions. Use the assembled review and delivered evidence for acceptance. Older unlabeled reviews do not automatically contribute findings. The reviewer must now supply an explicit indexed disposition for every prior finding in the brief.
* This branch grew overall. Much of the added code exercises the new paths and their refusal cases. The removed work includes routine planner starts on direct assignments, unnecessary writer starts for eligible offers, predicted-output routing, routine recovery handoffs for clear defects, and duplicate repository path checks. Independent review and a cutover decision remain before production use.

### Engineer ownership on 22 December 2026

This continues the [handoff](delivery-core-handoff.md) from `ccacd8671`. The owner decision is [0015](../decisions/0015-candidate-delivery.md). The prior 36 private worlds established a useful baseline. They did not settle who would act when the candidate was wrong.

**Which decision belonged to whom?** The three planner starts in `delivery-corrected` came from two unassigned Changes and a correction round. Removing them would have tested a different agreement. We kept that control and added a commissioned case in which the independent reviewer explicitly returns a concrete defect. The Engineer decides how to fix it. The reviewer must still decide whether the new revision resolves the finding. Shipper owns publication and disposition of a group. The Director judges the whole delivered result.

| Control | What went wrong | What now has to hold |
|---|---|---|
| `blueprint-engineer` and interpreter controls | The starting tree refused discovery without an implementation file list. It used the first plan's mark and a build child to schedule the assignment. | The terminal Blueprint permits investigation with explicit test grants. The writer declares discovered edits. One Engineer run owns work and submission. A pending decision, question or evidence amendment holds it. An offered revision still needs its scope. |
| `delivery-paired-delegated` | Earlier proof could show a failing overlay without establishing when someone ran the example. | The Engineer commits and runs a failing CLI example under admission before delegating. Two joined members return distinct contributions. The Engineer recovers and assembles the commits. The observer checks their ancestry and the command order. |
| `blueprint-return` | A green CLI printed a leading space. The tests missed it and the independent refusal could not reach the writer. | The reviewer compares the retained CLI capture with the Blueprint and refuses that commit. A fresh session gets the original baseline, retained work and the precise finding. The next reviewer must resolve it. Only the corrected revision may publish. |
| `delivery-comparison-multiple` and ledger controls | Two Requirements fell back to intermediate assessments. A proof could appear under its sibling in the ledger. | A pinned integrated comparison binds each accepted item to its own before and after receipts. Support stays visible. An unrelated control cannot establish the change. The Director checks both Requirements at the destination. |
| `delivery-mixed-zero` | The old child inventoried a cancelled claim again after the verifier handed it to planning. | The private daemon and project traces showed 25 probes followed by a redundant inventory on the starting tree. The new check requires exactly 25, with the same 11 recipe executions, 12 verifier starts, planner decision and refusal to ship. |

**What was deleted.** The commission no longer enters through a negative plan mark, creates and settles a child build or borrows a successful planner outcome. The default defect path no longer stores an orchestration stage, rediscovers the failed receipt or reconstructs a decision from an ended try. The failed try and its successor share a transaction. A repeated gate can expose a new defect on changed work. Unchanged failures still surface for judgment. Explicit decisions, unassigned Changes, splits and policies that require intermediate judges retain their existing consumers.

The accepted work row T1 holds rights, evidence and checkpoints. It remains visible on the Engineer node. This reuses the existing work executor, store and Warden. Each reopened submission gets fresh workflow checks. Earlier receipts and findings remain inspectable. Correction of a selected merge resumes on the Change's own retained tip, keeping upstream changes out of the Engineer's diff. The selected merge itself remains named in the finding.

**Independent review.** The first read at `70e2de977` exposed stale checks on reopen, a missing return path at a zero-step ending, and refusal of the reviewed merge when the target moved. Regression tests failed before the fixes. The review also identified a crash window after the reviewer finished. A stored decision can now recover only a blocking return to the Engineer on the same question. A changed question, independent sample or approval requires fresh judgment. Live authority and evidence are checked again. The original restart test also failed on `ccacd8671`. Its stale-read fixture now reaches a real retained observation and proves both the initial joint review and the lone current claim on resume, with exactly one launch.

The second read at `f4d15e5b5` found that a completed planner turn between refusal and checkout could strand the retained work. It also found that returning the refused commit untouched could start another review. Both failures reproduced in real Git worktrees. At `aeedd4f83` the checkout and brief retain the submission through the intervention, checks still compare against the original agreement, and handing back the refused commit unchanged pauses for judgment. A completed intervention alone no longer takes away the reviewer's return option. The restart fixture now obtains that option from the production brief.

The third review traced what happens after the first corrective checkout. A ruling or a retry used to replace the evidence base with that checkout's Git base. A later failure could displace the original reviewer finding from the prompt. The new control failed on the missing red receipt, the changed base, and the lost finding after a rerun, a retry and a failed capture. Commit `1783f7312` keeps the comparison and red links across those transitions. The fresh brief includes the outstanding review cause from the current generation in addition to the latest failure. The branch ref still describes Git history accurately.

| Revision | Selection | Result |
|---|---|---|
| `15194c6b5` | Original 36 expanded to 59, including commissioned discovery, rejection, attribution, effects and fleet cases | 59 passed, 1,063 checks |
| `aeedd4f83` | Intervention fix and shared recovery cases | 29 passed, 574 checks, 18 additional scenarios |
| `b2401590f` | Corrective work after rulings and retries | 10 passed, 205 checks |
| `2b85f6128` | Reopens, refusal, restart, moved targets and fleet | 15 passed, 320 checks |
| `222caabc6` | Stopped-release recovery, upstream pairing, dependency moves and private publication | 16 passed, 346 checks |

The 77 distinct scenarios include refusals. For example, `blueprint-return` required two Engineer sessions, two independent reviews and the Director, one rejected commit and one private publication. `delivery-existing` used no writer. `delivery-paired-delegated` checked the example and two contributions. `delivery-mixed-zero` kept all twelve verifier starts required by the earlier policy.

The fourth review found two ways to lose an unresolved finding. Reopening the assignment could leave the review on the previous generation, and a reviewer who still saw the same defect had to invent a second challenge to return it. Controls at `2be269a98` and `832db4f05` exercise repeated reopens, a refusal based entirely on prior findings and recovery of that decision after a restart. An unresolved prior finding blocks the entire candidate.

The fifth review traced a different refusal. A reviewer can stop publication without requesting direct correction, or an intervening decision can prevent the return. A planner's subsequent `send_back` measured “before” on the refused submission. The new database test showed the wrong base. The worktree tests also lost the baseline receipt after a ruling and attributed the planner's words to the reviewer. At `996735042` the checkout retains the integrated work, a reopened commission measures from the original base and the brief distinguishes earlier independent findings from the current cause. The release replan control first produced a plan child boundary and a mark of −1 for a new assignment. At `618330bcd` it keeps the release trigger, honors the pending decision and dispatches the reopened work to its Engineer.

The sixth independent review at `618330bcd` confirmed the stopped-release recovery and found no blocker for private integration. It identified an attribution risk following an explicit `take_main`. Two more controls reproduced the stale comparison and a brief claiming that a contribution left out of a batch was already integrated. The next generation now compares with the upstream commit that the Change explicitly took. Its checkout starts on the integrated tip. These are distinct when the branch also holds the Engineer's work. A normal move of the remote target during release does not rewrite the original baseline.

The seventh read at `b63dfb3f2` cleared that fix and identified the reverse order. Taking upstream **after** a reopen could leave the old measurement paired with the new branch. Both first checkout and unchanged-work detection failed in `TestReopenedCommissionAcrossTakeMain`. The merge now records the previous origin alongside the previous tip. The Engineer recovers the pair even after restart. Failed merges cannot supply it. The PostgreSQL merge test verifies both revisions in the persisted result.

**Test maintenance.** The starting commit failed both step tool description comparisons and the fleet fingerprint check in isolation. The served description already covered contributor placement (`d1bb6d95a`). The only fleet schema change since the prior pin added the optional quota report (`197d8c8b4`). Both tool fixtures and the test fingerprint now reflect those inputs. The protocol stays at version 6. The build tests now check the direct correction and the later ruling on repeated work. None of these changes remove a mandatory check or raise its budget.

**Rollout boundary.** These are private publications on Vermissian. Joined members used separate Git clones and provisioned paths on this machine. Separate physical hosts, a live provider trial, comparative quality and cost, and migration of earlier scratch assignments remain unproved. Older unlabelled review steps cannot establish a finding automatically. A restart can require another investigation, including when an earlier reviewer was still running. No prior approval supplies fresh authority. Keep the provider Change paused. Policy activation and live cutover need a separate decision.

#### Work observed at `15194c6b5`

A start here uses the Journey runner's attempt count, as in the earlier comparison. Prompt events include continuations. For example the Director receives the opening request and later sees the delivered result. A Go invocation comes from the `go-tests` observer. Elapsed time includes setup and teardown under concurrent load.

| Journey | Starts | Prompt events | Prompt bytes | Discoveries | Recipe runs | Go invocations | Elapsed seconds |
|---|---:|---:|---:|---:|---:|---:|---:|
| `blueprint-engineer` | 3 | 4 | 29,312 | 12 | 4 | 9 | 22.07 |
| `delivery-paired-delegated` | 5 | 8 | 26,453 | 12 | 4 | 10 | 24.04 |
| `blueprint-return` | 5 | 6 | 59,088 | 14 | 6 | 14 | 21.52 |
| `delivery-comparison-multiple` | 7 | 8 | 61,963 | 26 | 7 | 22 | 31.97 |
| `delivery-mixed` | 15 | 16 | 114,723 | 38 | 15 | 21 | 33.04 |

The mixed policy still requires its thirteen verifier starts. The earlier branch had already reduced 18 starts to 15. This work kept 15, all 38 discoveries and 21 Go invocations. Delegation paid for one more Go invocation than its earlier nine, the actual failing example before distribution. The comparison policy and the mixed policy authorize different assessment points. Their difference cannot establish a saving for equivalent work.

The eighth review confirmed the fix in `e572d1766` and asked what happens when sibling work lands. In `TestCommissionResumingOnSibling` the checkout moved to a dependency but the comparison stayed on the old revision. In `TestReopenedCommissionKeepsMeasurement` an unrelated candidate disrupted a retry. At `222caabc6` the explicit dependency move takes the task comparison with it and requires new receipts. A retry keeps the original checkout and comparison. The final independent review read the assembled tree at `5657aec9f` and cleared it for private use.

**Remaining limits.** These sibling cases concern a Change with additional tasks introduced by planning. Delegating contributions under one Engineer does not create those tasks. A dependency's integrated tip can contain the Engineer's own earlier work. A fresh task measurement there cannot prove when that behavior first appeared. The earlier observations remain in the ledger, and a reviewer can require a new comparison on the Change base. If a sibling lands without an explicit wait, ownership checks can encounter its files or a redundant handoff can reach review. A context request and an explicit wait can reestablish the task boundary. Neither case waives independent acceptance. The dependency transition has a focused test. A combined real Git rehearsal of a reopened commission, a sibling and concurrent `take_main` remains open. A scratch assignment reopened across a merge recorded without the previous origin may need a fresh `send_back` to establish a pair.

**Recommendation.** Use the reviewed branch privately. Before a live activation, exercise the planned sibling cases above and verify transport between physical members. Keep the existing project policy, holds and release authority. Decide policy activation and live cutover separately.

#### Assembled verification

The final 16 Journeys ran against `222caabc6`. Merge `5657aec9f` has the identical Git tree. All 346 assertions passed, including private publication, retained rejection, a moved target, conflict recovery, measurement attribution, delegated test-first work and interruption after a publication effect. Across the five runs the 77 distinct scenarios produced 129 reports and 2,508 passing assertions. The last selection exercises the changes since the preceding run. The new `take_main` orderings also have focused database and Git controls. They were not individual end-to-end Journeys.

Preflight passed against `ccacd8671`. The merged gate passed on Vermissian with `TMPDIR=/var/tmp just check-changed ccacd8671` in the development shell. It took 702 seconds, including 70 race-tested packages, 49 PostgreSQL checks and the required private delivery unit families. The first gate attempt to reach that last group ran into a hard link across the separate `/var/tmp` and `/tmp` mounts. Selecting one temporary filesystem fixed setup. No time limit, budget or check changed.

Five packages used more than twice their advisory CPU baseline. `cmd/orreryd` used 1,014 CPU seconds against 49, `cmd/orrery` used 82 against 15, and the Journey packages `project`, `released` and `suite` each used 21 against 8, 9 and 7 respectively. Those comparisons include child processes. They do not isolate the cost of this change.

#### Reproduce the private proof

Run in the development environment on Vermissian. Each run uses its own output directory. The first selection crossed the new ownership, attribution and release boundaries. The second exercised the later intervention fix, including the shared work executor, refusal and recovery under older policy, a moved target, delivery and member loss. The final three selections repeat the relevant private flows after review corrections. Every selected world must appear exactly once with a passing verdict and nonempty checks. The scripted peers demonstrate controller behavior. They do not measure live model quality, API calls or comparative cost.

```sh
prove_delivery() {
    local output
    output=$(mktemp -d) || return 1
    ORRERY_JOURNEY_OUTPUT="$output" ORRERY_JOURNEY_PROOF=all \
      go test -p=2 -parallel="$1" -timeout=24m -count=1 -v \
      -run "^TestJourneys$/^($2)$" ./internal/journeys/suite || return 1
    jq -se --argjson expected "$3" '
      length == $expected and (map(.Name) | unique | length) == $expected and
      all(.[]; .Passed and (.Checks | length > 0) and all(.Checks[]; .Pass))
    ' "$output"/*.json
}
prove_delivery 3 'delivery-comparison.*|delivery-mixed.*|delivery-paired-delegated|delivery-existing|ordinary-(restart|skip|refusal)|fleet-(work|contention|remote-only|join)|delivery-proposal|blueprint-.*|delivery-(group-hold|group-failure|detour|detour-restart|interruption-.*|stalled.*|corrected|paired-repair|policy|policy-retry|roster|correction-regression)|commission-grouped|ordinary-move.*|publication-cut.*' 59
prove_delivery 2 'repair-(blocked|review|combined|fanout)|delivery-(upstream.*|destination|queued|citations|sibling-conflict)|witness-(split|pause|correction)|fleet-(holder-loss|partition|stopped-node)|blueprint-return|delivery-comparison-multiple|delivery-(proposal|existing|corrected|paired-delegated|comparison-corrected-moved|comparison-pinned|mixed-zero)|blueprint-correction|ordinary-move' 29
prove_delivery 2 'blueprint-(engineer|return|correction)|delivery-(comparison-corrected-moved|paired-delegated|mixed-zero|comparison-multiple|corrected)|repair-(blocked|review)' 10
prove_delivery 2 'blueprint-(engineer|return|correction)|delivery-(comparison-corrected-moved|paired-delegated|mixed-zero|comparison-multiple|corrected)|repair-(blocked|review)|ordinary-restart|delivery-upstream-conflict-restart|fleet-join|delivery-policy-retry|delivery-stalled-retry' 15
prove_delivery 2 'blueprint-(engineer|return)|delivery-(comparison-corrected-moved|paired-delegated|comparison-multiple|upstream-conflict-restart|corrected|correction-regression|mixed|existing|interruption-effect|stalled-retry|paired-repair)|repair-(blocked|review)|ordinary-move' 16
```
