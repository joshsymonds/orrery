# Where delivery work repeats

22 December 2026 · [Open the interactive chart](index.html) · [Rebuild tracker](../../../plans/delivery-rebuild.md) · [Decision 0013](../../../decisions/0013-demonstrated-behavior.md)

**Start with the Task proof path.** In the three-item mixed Journey, 15 of 24 model starts occur in the same five-decision sequence repeated three times. Each item needs its own conclusion. Separating applicability from command review on both sides of the test accounts for six of those starts beyond one assessment per side. This is a specific experiment we can run without removing independent review.

Open the HTML locally in a browser. It works offline. The first view links to the route inventory. **Journey traces** shows every recorded prompt's process, role, size and command counts. **Source index** shows the configured stages, workflow kinds, actions and call sites. **Scenario coverage** lists every case in the suite's `all` selector and the checks it requires. A passing scenario may intentionally stop or expose a failure.

## How to follow a Change

The diagram shows the controller as of `3c2a3884e`. IDs refer to the searchable inventory. Arrows describe possible transitions. Parallel Tasks, approvals, later Changes and separate Designs can overlap. A wait suspends only the affected work within its actual scope.

```mermaid
flowchart TD
  D["Director · Blueprints, claims, sources, questions"] --> A["Accept version and Plan · A00–A12, A29–A31"]
  A -->|predecessor outstanding| H["Hold Change · A11–A12"]
  H -->|shipped and base refreshed| B
  A -->|ready| B["Base cost sample if needed · A13"]
  B --> P["Planner · A14–A25"]
  P -->|independent work| T["Build each ready Task · T01–T31"]
  T -->|accepted commit| I["Private batch or explicit group · I01–I14"]
  T -->|blocked, failed, needs context| O["Orchestrator · T27–T30"]
  O -->|retained try or new sample| T
  O -->|new approach or dependency| P
  P -->|take_main · I15–I19| M["Resolve and verify incoming base"]
  M -->|carry retained work| T
  I -->|more ready work| T
  I -->|failed combination or stranded contribution| P
  I -->|Plan body settled| R["Frozen end review · I20–I22"]
  R -->|confirmed finding| C["Correction Plan, build, integrate, closure · I23–I24"]
  C -->|still open and work planned| C
  R --> E["Conclude · I25–I27"]
  C --> E
  E -->|live gap| P
  E -->|unresolvable gap or material decision| U["Director or owner · A24–A28"]
  U -->|revised agreement or Plan| A
  E -->|clean| Q{"Publication specified?"}
  Q -->|no| N["Review and prove integrated revision · R12"]
  Q -->|yes| S["Solo selection or Shipper decision · R01–R03"]
  S -->|wait or changed queue| S
  S -->|solo tip or merge| J["Reconcile target and integration checks · R07–R11"]
  S -->|group| G["Compose and check each member · R04–R06"]
  G -->|isolate failed member| S
  G --> L["Release reviews and proof · R10–R18"]
  J --> L
  L --> F["Publish, tag, deploy and observe · R19–R22"]
  F -->|uncertain effect| V["Read actual postcondition · R20–R23"]
  V -->|already applied or authorized resume| L
  F -->|next step| L
  L -->|correction needed| P
  F -->|wake downstream Changes| H
  F -->|all shipped| Y["Measure delivered combination · R25–R31"]
  N --> Y
  Y -->|missing observation| Y
  Y -->|defect or changed scope| D
  Y -->|all hold| Z["Fulfilled at recorded snapshot"]
```

The [built-in workflow](../../../../internal/workflow/load.go) supplies the cost, plan, build, integration, review, correction, conclusion and release nodes. W01–W06 cover workflow expansion, loops and the optional gate, command, agent, evidence and ownership nodes. A custom workflow matters only if selected and pinned. The controller also runs actions outside this graph, including pauses, deployment recovery, admission, reporting and delivery judgment.

## The evidence flow inside a node

```mermaid
flowchart LR
  X["Claim, receiver, stage, revision"] --> A["Resolve policy and inventory inputs"]
  A --> B{"Prior or active producer?"}
  B -->|no alternative| E["Reserve or join"]
  B -->|choice| C["Select, defer, exclude or sample"]
  C -->|wait| A
  C -->|sample| E
  C -->|eligible observation| J["Assess for this receiver"]
  E -->|new work| F["Revalidate and admit"]
  F --> G["Run once for compatible members"]
  E -->|joined| H["Observe existing work"]
  G --> H
  H -->|usable report| J
  H -->|incomplete or uncertain| K["Recovery judgment"]
  K -->|resume| H
  K -->|replace outstanding owners| E
  K -->|cannot settle here| P["Planner or Director"]
  J -->|wrong or incomplete answer| P
  P -->|same receipt, new interpretation| J
  J -->|inputs changed| A
  J -->|valid decision| R["Store individual verdicts and citations"]
```

| Boundary | What we can share | What requires a separate check |
|---|---|---|
| Cost and baseline | A compatible Plan can share the first Done gate's **cost** sample. | A sample records cost. Each behavioral claim still needs the relevant before evidence. |
| Engineer and controller | A reviewed `task-check` can join the same eligible gate drive at the committed revision. | A manual test has no such authority. Exclusive, fresh, independent and overlay work have different conditions. |
| Raw capture and proof | The raw receipt names the command and tested revision. A proof recipe can request that very command. | The reporter must establish inputs, outputs, witness identity and integrity. A passing exit code alone is insufficient. |
| Witness and candidate | Share the claim, test identity and expected effect. | The witness uses the candidate tests on the old tree. The candidate runs on the fixed tree. Preserve both results, including the failed assertion on the old tree. |
| Physical run and judgment | One attempt can cover several members. Selections and assessments already support some batching. | Each receiver keeps its own authority, expectations and verdict. Reusing an observation does not transfer a verdict. |
| Integration and release | A mapped composition check can cover a command. An earlier release step's evidence can survive inside one attempt. | Reviewer output, altered inputs, independent samples and queued launch checks can each require additional work. |
| Delivery | Applicable local evidence may survive a peer change when it never depended on that peer. | The Director must judge the current combination. A queued install cannot prove the running build. A replaced contribution cannot retain credit just because it is an ancestor. |

See [Task receipts](../../../../internal/store/ordinaryevidence.go), [early gate observers](../../../../internal/enginehost/commandcheck.go), [Task claims](../../../../cmd/orreryd/proofstages.go), [actual project command execution](../../../../scripts/proofproject/claims.go), [grouping](../../../../internal/enginehost/proofstage.go), [literal gate output](../../../../internal/kinds/unified_check.go) and [combined evidence](../../../../internal/store/proofdelivery.go).

## A measured example

`delivery-mixed` at `c1e210d8c` tests a regression, preservation and measurement in one Task. These are the actual process numbers in the chart. A later prompt to the same Director is included in the first row.

| Process | Work | Starts | Prompt bytes | Participant commands |
|---|---|---:|---:|---:|
| 1 | Director, opening and combined judgment | 1 | 790 | 40 |
| 2 | Planner | 1 | 24,352 | 0 |
| 3–5 | Three baseline assessments | 3 | 20,961 | 25 |
| 6 | Engineer | 1 | 7,048 | 8 |
| 7–8 | Task gate assessments | 2 | 11,862 | 13 |
| 9–23 | Identify each assertion, then assess applicability and judge the command on each side | 15 | 79,956 | 15 |
| 24 | Integrated release review | 1 | 17,891 | 32 |
| **Total** | **25 prompts** | **24** | **162,860** | **133** |

The 21 verifier starts used **130,670 bytes** and issued **85 commands**. The other counters show 82 discovery invocations, 15 recipe runs, one package gate and 21 Go test calls. A discovery inspects inputs. A recipe may execute multiple tests. Neither count tells us which commands were identical. The fixture collects some counters at the end, so their event timestamps cannot order the physical work.

**Why five decisions per item?** The first identifies the assertion from the proposed test. For the isolated pre-fix witness, a verifier assesses whether the observation applies, then a verifier judges execution and assertion. The same pair repeats for the candidate. [canAssessTogether](../../../../internal/enginehost/proofrun_recovery.go) explicitly excludes the witness and candidate stages. [RequireSolution](../../../../internal/enginehost/taskproof.go) walks the linked claims. Combining the two decisions *within* each side could remove six starts here. The estimate assumes no extra repairs or failed handoffs. Screenshots, named outputs and the distinction between an expected failure and a broken command still matter.

The [fixture budget](../../../../internal/journeys/suite/mixed_verdict_test.go) asserts totals. Its intermediate arithmetic allocates six discoveries per baseline and one per witness. A separate source walk suggests four for a normal path and seven for a separately judged path. Both can fit the happy total. Instrument the call reason and stage before claiming per-stage savings, especially on partial failures.

## Where to intervene

These are **experiments**, in priority order. Each needs the same before and after workload, including unsuccessful branches. Keep the acceptance policy and mandatory duties fixed unless the owner changes them.

| Priority | Routes and proposal | Decisive comparison |
|---|---|---|
| 1 | T19–T22, P20–P22. Let one verifier answer applicability, execution and assertion together for one side at a time. Keep separately typed conclusions and independent final review. | Mixed goes from 24 starts to a hypothetical 18. Count actual bytes, reads, faults and retries. Recover a malformed answer on the existing receipt. Preserve rejection of skipped, non-compiling and non-discriminating tests. |
| 2 | T05–T07, T18, P01–P05. Have one appropriately instrumented execution supply the raw receipt and proof inputs when they coincide. Share measurement across linked Requirements where safe. | Count physical invocations by command, base, tree, overlay, environment, artifact and sampling intent. Force new work for altered inputs. Keep the before, isolated witness and after observations distinguishable. |
| 3 | I05–I12, I18, P28, R05–R09. Inspect the last conflict round followed by a batch at the same revision, and overlap between a literal Done gate and composition proof. | Compare normalized commands and reader needs. Deliver the full output to every entitled reviewer. A composed check lacking that output cannot replace the literal gate. Repeat with a changed merge tree and a held-out defect. |
| 4 | P09–P12, P20–P21. Reuse an immediate inventory at reservation. Check whether the closing input check on a fresh application can cover the immediately following review entry. | Inject drift, revoked grants, restart, deferred selection and separate samples. Preserve independent launch materialization and the post-review input check. Count discovery causes before and after. |
| 5 | R13–R23, R26. Separate recording a new release attempt from needing a new substantive judgment. Compare reconnect, lost acknowledgement and target movement. | A missing observation added one verifier and one recipe without publication. A stopped deployment resumed with two extra recipes and eight discoveries, including fresh review. Preserve the check after admission and reconcile external effects before any repeat. |
| 6 | F03, F12, F17–F22, F32. Supply a stable purpose where the caller knows it. Trace admissions and repeated database reads separately from all proof costs. | Compare Warden wakes, model and helper starts, waits, query calls and rows per durable transition during contention. Keep grants, holds and exceptional-run decisions intact. |

There is a separate high-cost recovery case. At `c50d2404e` the stalled retry and deliberate resample both used nine Planner starts and five Engineer starts. The resample added a gate. Reducing the cost of reading evidence cannot fix a plan that keeps the wrong consumers blocked. Compare what each decision unlocked using the [stall cases](../../2026-12-21/delivery-recovery.md). A changed candidate, independent review or genuine wait can justify work even if the last visible status did not move.

## Side paths and accounting

* **Human attention.** A24–A28 separate a Planner question, a Plan review, an owner decision and the actual notice. A trigger can cause a new turn without sending a human a question. An existing answer can resolve a choice. An owner observation on an accepted Blueprint is a separate action at R29.
* **Scheduling.** F12 and F17–F22 separate a controller pass, host queue, fleet capacity, remote member approval, grant, exceptional ruling, command and recovery. A grant does not imply a Warden started. F03 is a second, conditional call just to name a step. Compare [host starts](../../../../internal/enginehost/warden.go), [fleet preparation](../../../../internal/enginehost/fleetwarden.go) and the [ruling with a supplied purpose](../../../../internal/enginehost/fleetdecisionprompt.go). The fleet-cut control shows 16 starts comprising four Director and worker sessions, ten metadata starts and two step judges. It does **not** measure live Warden frequency.
* **Reads.** F32 reads the Change workflow, T02 refreshes the assignment after work, P01 and P08 resolve and resume proof, R13 and R18 read release authority, R26–R28 read the combination. Snapshot changes and intervening waits matter. Collect statement counts, rows, bytes and elapsed time by wake and stage before identifying a database bottleneck.
* **Provider requests.** A model process can receive multiple prompts. A prompt can produce several provider requests and nested steps. Metadata, watch, title, closure, limit probes and account reads have distinct triggers. For cache analysis join real gateway usage to harness, account, model, session and role, retain unattributed helper work, and compare stable input prefixes with actual cache reads and writes. Scripted bytes alone cannot measure that. See [model interfaces](../../2026-12-21/model-interfaces.md) and [prompt analysis](../../2026-12-21/model-inputs.md).

## Coverage and reproducibility

Six independent Opus 5.6 source walks covered agreement and planning, Tasks, integration and review, proof, shipping and fulfillment, and fleet execution. The combined inventory has **184 boundaries** with 446 distinct source references. Search by ID, role or symbol in the chart. Multiple rows can describe different layers of one operation. Repeated runs, arbitrarily many Tasks and configured workflows make the number of possible full execution histories unbounded.

The **source index** cross-checks the 13 [registered node kinds](../../../../internal/workflow/workflow.go), 73 action constants in the Planner, builder, interpreter and kinds, and 116 additional entries. These include 30 step specifications, 24 step dispatch sites, five session calls, 13 auxiliary call sites, 29 proof operations and 15 check or command sites. The index identifies selected Go call expressions and declarations by enclosing symbol. Dispatch includes wrappers such as [command review](../../../../internal/enginehost/commandreview.go). The list covers the controller's delivery work and adjacent spend, excluding arbitrary program internals, generated transports, individual SQL statements and opaque provider internals.

Orrery's [project file](../../../../.orrery/project.toml) declares its own checks and release steps. The [proof declarations](../../../../.orrery/proofs.toml) and [bindings](../../../../.orrery/proof-stages.toml) are separate. Six of the 16 bindings use older names validated for equivalence by [ordinaryBindings](../../../../internal/enginehost/ordinarypolicy.go). Count the ten live stage and gate pairs. A phase match indicates eligibility only. Reader selection, scope, overlays, freshness and grouping determine the work. Compatibility and optional branches in the inventory are not a list of extra calls every new Design makes.

The [registry](../../../../internal/journeys/suite/parent_test.go) includes 102 scenarios under `all`. An isolated Go test overlay read the selector without running the scenarios. The chart contains **56 previously passing private reports across 49 distinct scenarios**, 667 scripted process starts and 743 prompt events. Seven cases occur at two revisions. The 53 other registry entries have no trace in this comparison. A case name matching a past report does not establish that current assertions were run. Use the comparisons within each row below.

| Revision | Suite selector after `scripts/test-journeys prove` | Cases |
|---|---|---:|
| `c50d2404e` | [delivery-rebuild](../../2026-12-21/delivery-recovery.md) | 14 |
| `c1e210d8c` | [delivery-evidence](../../2026-12-21/delivery-recovery.md) | 10 |
| `e9367b397` | [delivery-base](../../2026-12-21/delivery-moving-base.md) | 9 |
| `f70a03899` | [delivery-paired](../../2026-12-21/delivery-paired.md) and [delivery-correction-regression](../../2026-12-21/delivery-correction.md) | 4 + 1 |
| `f0cd475c7` | [delivery-interruption](../delivery-interruption.md) | 3 |
| `f25160bcc` | [delivery-publication](../delivery-interruption.md) | 7 |
| `0af299e17` | [delivery-fulfillment](../delivery-fulfillment.md) | 8 |

Use the Linux development shell at the listed revision with a private `ORRERY_JOURNEY_OUTPUT`. Count starts, prompts and commands separately from `peer` start events. Match process IDs through `Attempt` within a report. Attribute each command to the latest prompt on its own attempt. Cross-check starts with `timing.attempts` and byte sums with `timing.promptBytes`. Count `recipe-discovery` and `recipe-run` on `gate-observer`. Sum `package-gate` and `changed-package-gate` only for the gate column. Count `go-tests` events separately. Wall time comes from `timing.wall`. The reports do not expose a complete chronology of shell, SQL or provider requests.

For further analysis the HTML contains one inert JSON block with ID `inventory`. Its `paths` rows hold ID, route, trigger, calls, evidence, continuation and references. Each `cases[].calls` entry contains the process ordinal, role, elapsed seconds at prompt start, prompt bytes, command counts and reviewer markers. Raw prompts, output and model replies are excluded.
