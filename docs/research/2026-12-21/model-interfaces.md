# Model interfaces after the return audit

21 December 2026 · Implementation record following [the field and reader inventory](model-returns.md)

The owner observed that a model will typically fill the fields it sees. On a normal successful task the Engineer returns `{"status":"done"}`. The planner cannot add an answer field, select the verdict or turn the Engineer into a witness to its own work. If the task is underspecified, return `needs_context` and one question. If the work cannot be completed, return `blocked` and the concrete reason. A material limitation that prevents claiming success belongs on one of those paths. A changed scope or gate still needs declarations. The quality bar, evidence obligations and independent review still apply.

Use this with the [contract](../../contract.md), [wire protocol](../../engine-protocol.md), [ingestion audit](ingestion.md) and [judgment audit](judgment.md). Paths below are relative to `internal/`. The inventory covers Orrery's built-in prompts, generated context, structured answers, downstream readers and restart behavior. An interactive Director can write arbitrary prose. Caller-supplied schemas, project-supplied instructions, local role overrides and provider-internal system prompts have no single set of fields to audit. The controller can check their envelopes and permissions. Their authors still own the contents.

## Who supplies a fact?

| Source | Input boundary | How the answer is used |
|---|---|---|
| Owner and Director | Original agreement, Blueprints, constraints, references, amendments and accepted Plan. The step instructions, `stepmcp/stage_guide.md`, tool descriptions and `plan_get` supply the route to exact details. | Authoritative decisions go through the existing tools. `plan_decide` still requires the decision's reason, except that an assessment supplies its own judgment in the answer. Pending sequence, principal, snapshot, request and citations remain bound. |
| Step host | Role text and bounded task context, workspace and revision, offered schema, done status, checks and the tools that role may use. `enginehost/step.go`, `upkeep.go`, `steploop.go`, `stepctl.go`. | Restore provider omissions, split any optional upkeep, validate the offer, check the selected branch, run the required checks and store the round. Upkeep records an already discovered failure in its own ledger. No extra search for upkeep. Check diagnostics, raw attempts and judgments remain available. |
| Controller | Git reads, grant, task and branch identity, step and round, verdict positions, offered IDs, check outputs and logged receipts. | A successful, unambiguous current-round head check includes a typed `Revision`. `store.StepRow.CheckedHead` rejects read-only, failed, absent or duplicate receipts. Do not extract the revision from the human-readable detail. Reject a moved checkout before using the receipt. |
| Gate or reviewer | Relevant owner words, claim, exact candidate, applicable constraints, independent evidence and any recorded doubts. | The model decides adequacy. The engine enforces attribution and carries out that decision. The original output is available via keyed reads. An ID or a passing command cannot answer a semantic question on its own. |

## Prompts, outputs and readers

### Design through implementation

| Assignment and context | What the model decides | What happens next |
|---|---|---|
| Scout · `stage/roles.go`, `scout.md` | Answer the specific research question with locations, reproduction and limitations as applicable. | `enginehost/designreturn.go` attaches the checkout from the assignment. The research reader retains the actual source. |
| Test runner · `testrunner/contract.md`, `testrunner.go` | Reproduce the assigned command on the supplied revision. Give summary and, when actually run, exit and output. A silent program can have empty output. | The reproduction reader distinguishes inability to start from an executed failure. A blocked run cannot invent an exit. This interface still lacks a separate linked command receipt. |
| Steelman · `stage/{steelman,discovery,closure}.md` | Challenge the actual agreement in discovery. In closure account for each assigned finding, plus any change-induced concerns. Explain evidence and limits. | The assignment supplies pass, available contracts and ledger. The host attaches pass and local IDs, checks branch consistency before the independent judge, and retains rejected attempts outside the accepted ledger and Design log. |
| Planner · `planner/{role,gaps,question_calls}.md`, `plan.go`, `ingestion.go`, `runner.go` | Decide work, wait or completion. Describe only new tasks, each with ownership, affected requirements, tests, gate, dependencies, writer choice and rationale, primary and additional proofs. Supply decisions, actions or questions only for real choices. | The controller derives the outline. Verification accompanies new tasks. Existing questions and declaration gaps select the corresponding extra fields. Nested JSON strings remain provider-compatible and are checked for their precise keys and types at ingestion. Splits preserve writer responsibility. Historical turns retain their outlines. |
| Engineer · `build/{brief,ordinary_brief,start,decide,guard}.go` | Work from the deliverable, files, focused checks, previous decisions and baseline. Use exactly one outcome. Declare unusual file needs in `declared_files` and gate changes in `gate_changes`, each with path and reason. | The engine checks the status before gates. The gate remains controller-owned. The file declaration requests ownership where needed. The gate declaration grants no authority. The guard and independent reviewer still see both. The actual revision and receipts carry the handoff. |
| Orchestrator · `build/orchestrator.md`, `orchestrator_prompt.go`, `orchestrator.go` | Read question or blocker, decisions, peer work, branch, evidence and gate diagnostics. Choose one decision and reason. Continuation may choose a writer, changed version and real dependencies. Failure and escalation have their own fields. | The controller applies the chosen change or records the failure, wait or question. A blocked ruling provides evidence. A completed ruling needs no extra evidence essay. A rejected round cannot become a prior decision. The latest failed gate includes bounded output and a keyed read for the log. |

### Proof and review

| Assignment and input | Decision and reader |
|---|---|
| Selection · `enginehost/proofmodel.go`, `proof/stage.go` | Compare pinned obligations, manifests, previous observations, exclusions, unresolved doubts and prior failures. Pick fresh work, eligible reuse or an offered exclusion. An indexed group can share an explanation. An overlapping group cannot silently reassign a row. Reuse requires an eligible observation and coverage for **each** receiver. Keep distinct sample decisions and uncertainty local to each row. |
| Claim identification and witness · `enginehost/proofmodel.go`, `proof/witness.go` | Identify the assertion, basis and named tests. The receiver's stage sets the question. A discriminating pre-fix example and a passing candidate prove different facts. Use the observed quote when needed, test-only judgment for an overlay, resolution for a prior contradiction, recovery for a supported interruption. Retain the separate execution and assertion reasons. |
| Applicability and recovery · `enginehost/proofmodel.go`, `proofrun_recovery.go` | Compare source and destination manifests, evidence and citations. A known gap calls for a gap ruling. A joint review only has verdicts to explain if the observation applies. Reuse, independent sampling, interruption and replacement keep separate consequences. Recovery gets the actual failed member and eligible actions. |
| Fulfillment and release proof · `enginehost/deliveryassess.go`, `proofmodel_director.go`, `proofrelease_review.go` | The working Director answers the exact pinned assessment. Selection, assessment rows and witness verdicts each keep their own reasons without an unused outer summary. Independent integrated release duties still require their own decisions. A genuine doubt blocks credit even when other verdicts are positive. |
| Reviewer · `reviewers/roles/`, project reviewer bindings, `runcost/role.md`, `gates/verdict.go` | Use the supplied diff, agreement, assertions, revision and limit. Give one result and evidence per assertion in order. Findings cite the failing assertion. The engine binds the assertion and generates local IDs. Missing evidence explains undetermined results. Other notes belong in observations. Explicit reproduction requests retain their separate tool path. |
| Finding, closure and design judges · `build/{verifier,verifier_common,design_judge}.md`, `interpret/closure.md` | Judge the cited claim and proposed reproduction independently. Closure rereads the open finding on the integrated change. The Design judge checks the actual deliverable. Preserve substantive verdicts, reasons and unresolved paths. Reconstruct assigned identity from the request. |
| Evidence gatherer, reproduction judge and gate triage · `enginehost/{evidencegatherer,evidencejudge,evidencereprojudge}.go`, `kinds/triage.go`, `interpret/step_gate_triage.go` | Gather the requested evidence or name the gap. Keep reproduction evidence separate from the original diagnosis. Triage sees retained streams and decides disposition with reason and supporting excerpt. Its reader checks references against the original output. A missing parent output cannot be reconstructed from the triage text. |

### Delivery and fleet

| Assignment and input | Decision and reader |
|---|---|
| Task integrator and taking main · `interpret/{task_integrator,take_main}.md`, `merge_return.go` | Merge the specified heads or return a clash. Git and the stored check establish the result. A clash is an incomplete merge, with its own diagnostic path. Assignment, checkout, source revisions and checks are revalidated before advancement. |
| Release integrator · `interpret/{release_integrator,release_integrator_prompt,release_rereview}.go` | Use the contract, revisions, conflicts, earlier decisions and eligible gates. Record actual conflict resolutions, what changed and the verification choices or blocker. Resume only the matching worktree and revision. Mandatory gates, review of changed contributions and interaction review remain independent. |
| Shipper · `interpret/{shipper,shipper_judgment}.go` | Use ready entries, active work, target, standing authority and owner preferences to decide timing and grouping. Give a reason and any necessary reconsideration condition. The existing single-entry route can ship under standing authority. |
| Release step and judge · `kinds/release_answer.go`, `interpret/release_steps.go` | Report status and observed evidence of the effect or its blocker. The controller finds any commits. An external effect can leave local HEAD unchanged. A moved or dirty checkout cannot replace the original receipt. The independent judge sees the required postconditions and actual evidence. Only a negative decision lists uncovered conditions. |
| Host Warden and exceptional task · `enginehost/{wardenprompt,wardenselection,fleethandoff}.go`, `build/exceptional.go` | Read wake, queue, pulse, known stalls, output, resource evidence and offered actions. Give choice, reason and only relevant route, notice or timing. The host pins waiting and exceptional grants to the offer. A sole exceptional run needs no echoed ID. A large board can use names with the board tool. The original grant must still be current. |
| Member Warden · `enginehost/memberwarden.go` | Group compatible row numbers, then give choice, reason, placement and expiry when applicable. One-based row and place numbers resolve to the original tokens. The broker revalidates each decision, including local command series eligibility. Older stored offers keep their original numeric arguments. |
| Fleet Warden, capacity and interventions · `enginehost/{fleetdecisionprompt,fleetselection,fleetwardenprompt,capacity_warden}.go` | Acknowledgements, reasons, requested details, scope, target, route, victim and timing come from one pinned board. Derive revision, incarnation, holder and snapshot tuples from those choices. Recheck grants, holds and placement before acting. Scope launch, retirement, report and notice fields to their actual actions. |
| Independent step judge, monitor, lost session and attention · `enginehost/{stepjudge,stepmonitor,lossjudge}.go`, `donejudge/judge.go` | Inspect task and answer, observed effects and checks, recent turns, intervention history or load as appropriate. Keep the actual ruling and one explanation for correction or escalation. Only offer escalation when available, and load thresholds for a conditional resume. Validate numeric bounds in the reader. |
| Titles, purpose, headline, epic summary and report · `enginehost/{sessiontitle,steppurpose,sessionheadline,epicsummary,epicreport}.go` | These compact display fields have readers. The report explains the actual outcome, gaps and decisions using controller-supplied claims. No display label becomes proof, permission or an instruction. |

## Recovery and compatibility

* Read the dispatched offer from the stored assignment. The contents of an answer cannot select a more permissive version. The tests pin previous schemas and exercise saved rows. Legacy explanations and revisions remain readable when present. No history rewrite.
* Restore completed role checks from the same persisted round. A role that passed its return check or explicitly skips generic judgment must not gain a second judge after a crash. A required independent judgment, a reviewed gate and a new checkout check retain their own responsibilities.
* If the planner completes with no further action, persist the end of a standing wait with the accepted plan. Recheck the original turn and decisions so the completion cannot consume an intervening renewal. Determining whether the condition was met belongs to the planner.
* A fresh task's declaration must name a path in the actual diff. Check this before launching a gate and recheck at the guard. A failed precondition on an interrupted command must still settle its detached grant. Post-gate checks protect the checked revision. A dirty workspace alone cannot identify the writer of a file.
* Independent green assessments can arrive in either order. The doubt Journey checks distinct receivers, exact model work and the actual handoff of the unresolved question. It fails on rejudgment of the same receiver, missing diagnosis, early review or false credit.

## Review decisions

Fable reviewed the integrated change at `c7e6ac85f`. Regression tests reproduced the loss of latest-gate diagnostics, completion with an outstanding wait and a declaration of a path absent from the diff. The fixes put a single bounded copy of the diagnostics in the Orchestrator prompt, make the wait transition atomic, and reject the declaration before the gate. Stored Warden offers and merge role grammars have compatibility tests. The fresh-measurement regression retains both the request and its doubts when the model echoes an old observation. It cannot credit that observation.

Two tradeoffs remain deliberate.

* Gates that leave unexplained files can stall work. A gate-created untracked file and a concurrent edit produced identical Git status. Preserve the post-gate check. Gates should write artifacts outside the worktree or in an ignored output directory, or clean up their own outputs. Isolating detached gates would need a separate workspace and recovery design.
* A new offer can require correction when the model fills an inactive field. Preserve meaningful omissions and explicit values, and accept historical placeholders only on the corresponding older offers. For example, a routing timer and a selection index can carry meaning even at zero. Record real correction rates before normalizing any more values.

## Verification and measurement

Run `scripts/test-journeys case witness-direct` in a clean checkout in the development environment. Compare reports at `4296b1b79` (the original implementation with reply measurement) and `b99d0dfee` (integrated implementation). The same real controller and isolated delivery route used scripted model responses. Each report passed all 13 checks, including publication, evidence and work counts. Each recorded 13 model starts across 14 turns because one Director session received two turns. Each observed three direct Go invocations, eleven recipe invocations, one gate invocation and one checkout invocation.

| Role | Starts per run | Prompt bytes before | Prompt bytes after | Reply bytes before | Reply bytes after |
|---|---:|---:|---:|---:|---:|
| Director | 1 | 830 | 830 | 73 | 73 |
| Planner | 2 | 102,640 | 99,057 | 1,714 | 1,408 |
| Engineer | 1 | 5,921 | 6,167 | 155 | 17 |
| Verifier | 9 | 107,354 | 106,235 | 10,820 | 10,578 |
| **Total** | **13** | **216,745** | **212,289** | **12,762** | **12,076** |

The Engineer prompt grew by 246 bytes. It now explains the handoff and the conditions for declaring a change. The Planner and Verifier together still account for about 97% of the prompt bytes. The [follow-up input audit](model-inputs.md) measures the changes to the role text and repeated evidence in those calls. Counted bytes cover the scripted peers’ actual prompt and response text. Provider envelopes, tools, caching, token usage and billing require separate measurement. The baseline took 42.84 seconds alone. The second run took 94.64 seconds during concurrent suite work. Those timings cannot support a speed comparison.

After the final check refactoring and the stricter completed-merge assertion, the two affected cases `ordinary-move` and `witness-direct` passed again at `4343fb89f`. The latter took 59.22 seconds and recorded the same starts, checks and 12,076 reply bytes. Verifier inputs totaled 105,038 bytes on that run, giving 211,092 prompt bytes overall. The fixed scripted answer is repeatable. Exact prompt size is an observation, separate from the pass criteria.

The complete `scripts/test-journeys all` run at `b99d0dfee` passed all 58 selected scenarios with 778 assertions plus eight harness controls. The harness used private PostgreSQL and scripted peers. An earlier run exposed a stale grant echo and an order-sensitive check on independent sibling verdicts. The updated assertions check the actual offer, exact receiver and surviving doubt. They still reject a duplicated judgment for that receiver.

An initial combined package run hit its timeout and surfaced outdated fixtures. Focused reruns used isolated temporary PostgreSQL data and covered the reported failures. Twenty real-daemon integration tests passed across the two selections, including the writer, approval of requested tests, review and judgment recovery, release, gate interruption, limits, routing and shutdown. These are targeted results. The entire integration package has no passing result from this exercise.

## Limits of the evidence

A schema constrains the wire. Independent checks still have to establish whether the justification is true. The planner still has nested JSON fields because of provider grammar size. Native Codex restores omitted optional fields from the strict wire representation. The Claude route checks whether the tool qualifies for strict output. Both routes need the receiving checks. A local projection cannot establish that a remote provider will compile a particular grammar or how often a given model will fill an inactive field.

In particular, the historical provider experiments in `planner/action_args_test.go` found that Claude sometimes omitted optional properties that were not last. Earlier live answers also contain counterexamples. The isolated tests cannot establish the frequency on the new schemas. The remote grammar and the frequency of corrections for populated inactive fields remain deployment risks.

### Local transport audit

A temporary Go test overlay used the production schema builders and both transport adapters. All 48 examples qualified for strict output on the Claude path. Each native Codex projection resolved, with closed objects and every declared property required on the wire. The adapter restores optional fields after decoding. For response objects with status, the probe used the step offer with upkeep enabled. Other examples used their original schema. This is a sample of generated variants. Variants such as one run and multiple runs exercise different inputs to the same builder.

<details>
<summary>Schema sizes in bytes by example</summary>

| Example | Role schema | Offered schema | Native Codex projection |
|---|---:|---:|---:|
| applicability | 322 | 997 | 1147 |
| choices | 636 | 1311 | 1616 |
| claims | 807 | 1482 | 1632 |
| closure | 331 | 952 | 1102 |
| design | 346 | 965 | 1115 |
| exceptional | 590 | 1265 | 1575 |
| fleet-index | 1137 | 1802 | 3105 |
| fleet-pin | 1102 | 1767 | 2994 |
| fleet-warden | 1063 | 1738 | 2267 |
| gate | 2595 | 2624 | 2937 |
| gatherer | 215 | 890 | 1114 |
| headline | 152 | 152 | 152 |
| host-warden | 1913 | 2588 | 3576 |
| identify | 491 | 1166 | 1316 |
| implementer | 1013 | 1280 | 1750 |
| judge-release | 222 | 897 | 1126 |
| loss | 272 | 272 | 442 |
| member | 480 | 1151 | 1453 |
| monitor | 234 | 234 | 203 |
| monitor-escalate | 246 | 246 | 214 |
| no-run | 1797 | 2472 | 3387 |
| one-run | 1829 | 2504 | 3419 |
| orchestrator | 3221 | 3188 | 4903 |
| planner | 2470 | 2609 | 2915 |
| planner-both | 2576 | 2709 | 3015 |
| planner-calls | 2525 | 2661 | 2967 |
| planner-gaps | 2521 | 2657 | 2963 |
| proof | 541 | 1216 | 1366 |
| purpose | 112 | 112 | 112 |
| release | 176 | 851 | 1001 |
| release-integrator | 3118 | 3000 | 3624 |
| release-review | 1298 | 1973 | 2123 |
| report | 104 | 104 | 104 |
| scout | 648 | 1144 | 1543 |
| shipper | 259 | 932 | 1162 |
| steelman | 1719 | 1562 | 2282 |
| steelman-closure | 832 | 1507 | 2130 |
| steelman-ledger | 1112 | 1787 | 2486 |
| steelman-scoped | 902 | 1577 | 2297 |
| step-judge | 200 | 200 | 171 |
| summary | 112 | 112 | 112 |
| take-main | 598 | 1153 | 1386 |
| task-integrator | 604 | 1159 | 1392 |
| test-runner | 319 | 937 | 1242 |
| title | 108 | 108 | 108 |
| triage | 2351 | 2622 | 3080 |
| verify | 338 | 959 | 1109 |
| witness | 701 | 1376 | 1604 |

</details>
