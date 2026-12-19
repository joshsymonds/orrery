# Which decisions should start a model?

18 December 2026 · Scout report on `phase3/delivery` at `df2866c04` · [Readiness plan](../../plans/readiness.md) · [Replacement decision](../../decisions/0010-delivery-replacement.md)

> This isn't horseshoes: there's substantially no reason to aim for "less than 15." We should aim for the number we want, send agents to find all call sites, and keep only those we intend.

**Recommendation for the private greeting experiment** · Inventory the existing callers, then rebuild the part of the controller that decides who works next. Keep the mechanisms that perform authorized work. This is a proposal. It changes no accepted agreement, required reviewer, deployment or default.

## Proposed trace

One ordinary Change with one assignment, a stable target, no disputed evidence, no contention and a previously authorized private publication. Count **five prompts across four model processes** in the scripted Journey.

| Request | Who | What comes back |
|---|---|---|
| 1 | Director | Proposed agreement, examples, exclusions, Plan and owner-facing summary. The owner accepts the exact pair through the existing client. |
| 2 | Fresh Orchestrator | A bounded assignment, writer choice, evidence and verification plan, and what constitutes completion. For one Change it can also do the planning. |
| 3 | Engineer | A baseline capture, failing test, implementation, passing capture, candidate, remaining doubts and a handoff. The engine records actions as they happen, including the test-first order. |
| 4 | Fresh independent reviewer | Challenges derived from the agreement, scoped evidence reads, checks chosen on the actual diff, findings and separate conclusions for every required assertion and destination risk. It can request more evidence through tools. |
| 5 | Director, same owner conversation | A fresh comparison of the accepted agreement with the actual published behavior and all contributions. Read the durable agreement again. Fulfill or name the gap. |

The controller integrates the candidate, runs required commands, checks current authority before each effect and observes publication. A clean fast-forward to the already selected private destination needs no new shipping decision. Send the Director no intermediate prompts. Reuse the process where possible without relying on its memory. Give the other participants fixed starting context. Count extra model turns, including on a reused process. A tool or provider continuation can incur inference cost even within one assignment. This experiment measures what Orrery asks for. It cannot predict billed inference calls.

The experiment assumes one integrated reviewer can do the independent verification for this fixture. That is a hypothesis to test. The current [Change](../../../internal/journeys/director/director.go) names an evidence judge. The [five defaults](../../../internal/reviewers/defaults.go) span task, Change and release. The [effective policy](../../../internal/enginehost/epicreviewers.go) also includes repository and contract instructions. A named independent actor, required timing or separate sample stays binding. Show that a proposed policy covers every obligation at the right time before using it. Never mark a missing review as passed or let a writer approve its own work.

### Why these five?

The scouts disagreed on two boundaries. The runtime scout would let the Director assign this tiny job. I would spend one fresh start for the [Orchestrator](../../decisions/0003-orchestration.md) to check the assignment against the accepted Plan, choose the engineer and specify the evidence before implementation. The control scout would retain a Director acknowledgment of acceptance and separate inbox judgments. The scripted acknowledgment only says it will wait. Keep that fact visible immediately through the owner client. Test that unread state, owner titles, closure, the release report and unanswered questions still behave correctly. If closure requires a separate judge, count it.

The proof scout proposed **five verifier starts alone** at claim identification, task assessment, integration, release and fulfillment. The review scout would combine independent review on the stable candidate. These proposals assume different control flows. The former preserves more of today's stage ordering. The latter requires a change in who can see what and when.

For the proposed experiment, the Orchestrator specifies the claim before work. The engineer records the actual failing test and passing result in order. The reviewer derives challenges before seeing the writer's explanation, identifies the witness on the diff, requests any necessary independent executions through tools and judges the results before publication. The Director inspects the fresh deployment evidence afterward. No one can approve an observation that has yet to happen. If an independent ruling is required **before** the engineer can proceed, a final reviewer cannot supply it retroactively. Keep that earlier call in the policy that requires it.

The exact expectation for this proposed fixture is zero additional planning, tagging, gathering, judging, Warden, shipping and recovery prompts. Contention, a moved target, a disputed witness or an explicit specialist requirement has its own trace. Test for a cause and a responsible actor for each extra prompt. Never enforce a production call limit.

## What ran

[All 61 prompt starts](ordinary-prompts.csv) in one passing `delivery-proposal` report. The process numbers are local to the table, assigned in first-prompt order. The roles and prompt bytes come from the trace. Purposes and verifier stages are reconstructed from the [scripted participant](../../../internal/journeys/suite/delivery_test.go), command events, stage bindings and production callers. Independent operations can interleave differently on another run.

| Work | Starts | Prompts | Input bytes | Where the work belongs |
|---|---:|---:|---:|---|
| Director | 1 | 11 | 6,129 | Proposal and combined fulfillment. Retain the owner transcript, publish status directly and coalesce obsolete wakes. |
| Initial plan | 1 | 1 | 55,799 | Orchestrator with a compact assignment and access to detail |
| Plan completion | 1 | 1 | 56,740 | Close from the agreed completion conditions and actual receipts. Escalate unresolved choices to the Orchestrator. |
| Implementation | 1 | 1 | 7,378 | Engineer |
| Gather or attach evidence | 4 | 4 | 24,406 | Capture at the producer, link an existing observation where valid |
| Check gatherer return | 4 | 4 | 27,855 | Validate receipts, leave semantic doubts to the responsible judge |
| Evidence verdict | 4 | 4 | 23,091 | Independent interpretation with citations |
| Proof selection and judgment | 21 | 21 | 256,951 | Distribute decisions by authority as below |
| Integration gate selection and its return check | 2 | 2 | 18,748 | Reviewer chooses on the candidate, engine enforces the mandatory set and validates results |
| Independent reviewers | 5 | 5 | 26,820 | Challenge the integrated candidate, retain all mandatory independence boundaries |
| Session and Change metadata | 7 | 7 | 7,251 | Return descriptive fields with work, retain explicit conversation and attention decisions |
| **Total** | **51** | **61** | **511,168** | **169 participant commands, 63 discoveries, 11 proof recipe runs** |

Four of the six processes called planner were gatherers. Three captured and one attached. Even the attachment had a return check and an evidence verdict. The four groups together cost 12 starts and 75,352 bytes. The last planner turn returned no tasks. The Director received six stale fulfillment wakes plus acceptance, publication and fulfillment notices beyond the two substantive prompts. The seven metadata starts include three conversation closure judgments, separate from the planner and review closure.

The 21 verifiers and the 12 evidence-related starts account for 33 starts and 332,303 bytes. Consolidating the five reviewers alone would save four starts at most. The larger opportunity lies in changing who commissions evidence and who interprets it.

**Execution counting caveat.** The [project counter](../../../internal/journeys/released/released.go) increments Run for `scripts/proof run`. The [gatherer](../../../internal/journeys/workflow/capture.go) also requests a direct uncached Go test on each new capture. The [claims reporter](../../../internal/journeys/project/testdata/proofreport/main.go) can execute a capture command again inside a recipe. Eleven measures recipe invocations. It cannot establish the total number of test executions. Trace actual child invocations under captures, recipes, gates and publication separately, with a parent ID to avoid counting a wrapper as a second test. An attachment should have no test child.

## Where to cut

| Approach | What it buys | What can go wrong on this case |
|---|---|---|
| Remove starts one caller at a time | Small diffs for self-contained labels and redundant return checks | A downstream reader still waits for the old record. Replacing the removed call with a synthetic success would weaken the proof. |
| Delete the whole execution stack and rebuild | Freedom to choose the trace | The new path must relearn owner authorization, crash recovery, fleet admission, scoped reads, pinned Git inputs and publication safety. Model count can look perfect while real execution is absent. |
| **Inventory, then reconstruct the coordinator** | Name the owner of every decision before replacing the code that expects the old answers. Carry over execution and authority machinery. | A new coordinator beside the old one can double-dispatch. Pin one owner for each delivery and test restart at the handoff. |

Four concrete dependencies make local deletion unattractive.

* The [built-in workflow](../../../internal/workflow/load.go) asks for a plan, build, integration, review, correction, conclusion and release. The [plan completion predicate](../../../internal/kinds/kinds.go) waits for a successful complete planner turn above the mark and no pending work. Cutting the last planner call alone strands the plan. Replace both the request and that expectation. A plan may specify completion on receipt of all required results. Surprise, contradiction or missing work returns to the Orchestrator.
* [Task proof](../../../internal/build/proofstage.go) waits for an ended evidence run. [Build progression](../../../internal/build/decide.go) consumes its verdict. The [report](../../../internal/enginehost/epicreport.go) reads evidence again to explain what shipped. Removing just the old judge can leave proof waiting or make a shipped Requirement disappear from the report. Have all three read the same observations and separate decisions. Keep a path for supplied evidence that has no runnable capture.
* The [proof stage driver](../../../internal/enginehost/proofstage.go) decides selection for one inventory. [Prior selection](../../../internal/store/proofprior.go) restricts eligible sources by activation. The [store](../../../internal/store/proofstages.go) checks progress for each receiver. Halving the price of each selection leaves the same number of inventories. Index the actual measurements first, then evaluate all currently due claims under the right authority. Keep the ability to revise one conclusion independently.
* [Workflow loading](../../../internal/interpret/runner.go) honors pinned text but falls back to the built-in definition for an empty pin. Editing the built-in alone can change how older work resumes while leaving explicitly pinned work untouched. Resolve the new [workflow pin](../../../internal/enginehost/epicworkflow.go) at creation. Cover both historical forms, rollback and readback before a live cutover.

At the comparison point `2390f451c` the greeting already had 60 starts. Across 35 commits to `df2866c04`, neither the workflow nor the node kinds changed. The only imports of the [replacement experiment](../../../internal/delivery/) from outside its package tree were in Journey project tests. A database experiment can establish that one capture supports independent judgments. Only the controller can demonstrate that it stops commissioning the old work.

### Replacement boundary

Keep the real owner entry point, versioned agreement and Plan, Change and Task identities, model and tool permissions, Git worktrees, scheduler, Warden, mandatory checks, target checks and release effects. Retain the [interpreter's](../../../internal/interpret/runner.go) ability to wake, resume and hand work to a host. Replace the ordinary path that turns every transition into a new assignment. Change its storage and completion conditions in the same slice.

1. Before implementation, freeze the old report and write a failing expectation for the **named decisions**, their dependencies and their permitted tools. One altered role, extra wake or unaccounted launch must fail even if the total is right. Keep the current policy as a control. Never seed a verdict.
2. Pin a single execution path for new private work. Define the assignment, command receipt, measured observation, claim judgment and publication receipt interfaces first. Make one controller write authoritative progress in PostgreSQL. Reuse compatible records or replace them. Do not mirror progress into two competing ledgers.
3. Fan out the assignment and admission work, the independent review and scoped evidence tools, and the publication and fulfillment work against those interfaces. Retire each superseded producer **and** its consumer on the replacement path. The milestone is a real private publication and combined fulfillment, through the normal owner client.
4. Challenge the change. Omit a named witness in a green package, substitute a snapshot, detach a receiver, kill the controller on either side of commit, move the target, hold a fleet member and introduce a defect missed by the writer. Preserve independent inspection and owner access under load. Reopen only the affected work and record the reason for each extra start. Keep actual deployment observations and every required gate.

The [Journeys agreement](../../plans/journeys-agreement.md) requires a scoped verifier to read the actual snapshot, including a named test, and an independent reviewer to inspect the actual diff. Keep those live operations in the proposed integrated review and separately test designated roles under both harnesses. If the policy requires a separate decision before a later reviewer can act, it must happen at that point. Test consolidated review against held-out defects and explicit reviewer requirements before proposing a change to defaults. Scripted success alone cannot establish review quality.

## Caller inventory

Four Opus 5.5 scouts examined production callers, proof, control and review independently. Follow the commissioning functions below and the launch mechanisms together. A low-level process count alone cannot distinguish the planner from a gatherer using its profile.

| Origin | How it commissions work | Proposed disposition on the ordinary path |
|---|---|---|
| [Design conversation](../../../internal/stage/conversation.go), [delivery attention](../../../internal/store/deliverywake.go) and [caller events](../../../internal/enginehost/callerevents.go) | The Director creates the agreement. Shipment and proof updates can each wake it. | Keep durable updates and delivery to the owner. Issue one actionable combined request once the delivery snapshot is available. A later invalidation or explicit gap remains actionable. |
| [Change planner](../../../internal/planner/runner.go) and [task launcher](../../../internal/build/start.go) | The planner's startStep commissions planning. The builder's implementerStart commissions the writer. | One assignment decision and one bounded writer. Return uncertainty and surprises to the Orchestrator. |
| [Gatherers](../../../internal/enginehost/evidencegatherer.go), [evidence runs](../../../internal/enginehost/evidencerun.go) and [judge gate](../../../internal/enginehost/evidencejudge.go) | Gatherers.start selects a worker. Evidence.startJudge launches the item's named judge. | Capture or attach through scoped tools where the work happens. Preserve the brief, evidence, assertion and identity of the authorized judge. |
| [Step return](../../../internal/enginehost/stepjudgeloop.go) and [gate choice](../../../internal/interpret/verify.go) | judgeReturn checks four gatherers and the integration verification choice. The latter uses verifyStart. | A typed receipt can prove the operation happened. It cannot prove the conclusion. Give the substantive choice and uncertainty to the responsible model. Keep fallback and mandatory gates. |
| [Task and Change review](../../../internal/interpret/reviewwork.go), [task steps](../../../internal/build/start.go) and [release review](../../../internal/interpret/release.go) | reviewStart, startReviewUnits and startReleaseReview consume the pinned reviewer roster. | Retain the full duty list, including tests and performance. Group only when timing, independence, permissions, model requirements and candidate allow it. |
| [Title](../../../internal/enginehost/sessiontitle.go), [headline](../../../internal/enginehost/sessionheadline.go), [summary](../../../internal/enginehost/epicsummary.go), [report](../../../internal/enginehost/epicreport.go) and [closure](../../../internal/enginehost/sessionclosure.go) | Background workers can call a model even when no workflow step asks for one. | Supply descriptions and explicit attention status with substantive answers. Keep unrelated sessions and genuine unresolved closure questions separate. |

### The 21 verifier starts

The [daemon](../../../cmd/orreryd/proofstages.go) binds an authorized actor, step role, read-only workspace and candidate. The [proof model](../../../internal/enginehost/proofmodel.go) sends several different kinds of requests through one ask function.

| Requests | Current purpose | Decision to preserve |
|---:|---|---|
| 7 | Select what to run, reuse or exclude at baseline, task gate, witness, candidate, integration, release and fulfillment | Plan evidence once, inspect the real candidate and give changed inputs or uncertain applicability to the authorized decision maker. Four of these selections already cover two claims each. |
| 1 | Identify the assertion and its basis for the task witness | Bind the named claim to the agreed behavior and actual test. Keep the original basis when comparing red with green. |
| 9 | Judge applicability, execution and assertion together for one receiver | Group compatible evidence in one scoped review with a verdict per claim. Distinguish valid measurement from a passing assertion. |
| 2 + 2 | Separate applicability and [command review](../../../internal/enginehost/proofrun_recovery.go) for the witness and candidate | Preserve the specific failing reason, test attribution, genuine passing result and the independent check. A green package with a missing named test fails. |

The [fixture](../../../internal/journeys/project/project.go) binds the same two recipes to several distinct stages. The four runs of the greeting test differ in candidate, comparison base or ordered delivery. A repeated name or identical Git tree does not establish equivalence. The engine must show what changed and who can judge reuse. Preserve mandatory fresh executions and postconditions. No reduction in physical executions follows automatically from grouping judgments.

Two constraints matter when combining these decisions. [Task proof](../../../internal/enginehost/taskproof.go) currently commits the witness before the candidate and [the writer's step](../../../internal/enginehost/steploop.go) waits for gate credit. Moving independent interpretation later requires changing those dependencies and retaining the actual observations. Also, [selection](../../../internal/enginehost/proofstage.go) can involve a real choice about a prior, a running command or a proposed exclusion. Skip a model only when every legal answer gives the same required operation. The trace alone cannot prove all seven selections met that condition.

### What would disappear with a naive reviewer rename?

The [task builder](../../../internal/build/start.go) supplies guard facts to the reviewer named floor. The [review prompt builder](../../../internal/interpret/reviewers.go) recognizes conformance and release by name for scope. [Defaults](../../../internal/reviewers/defaults.go) also give conformance specific exclusions. Preserve each input and assertion explicitly, including repository overrides, required specialists and any independent sample. The [scripted reviewer](../../../internal/journeys/suite/delivery_test.go) can answer all five successfully without proving equivalent defect detection. A new name alone could pass the Journey and lose the owner's constraints.

Keep the integration choice explicit. [Fallback verification](../../../internal/kinds/verify.go) runs gates but does not select the reproduction the greeting asks for. Carry forward release review only while the agreement, candidate, operations, targets and applicable risks remain covered. Keep the [point-of-action recheck](../../../internal/kinds/release.go).

### Other routes to a model

The following routes can add starts or prompts outside the ordinary trace. Retain them for their actual triggers. These are commissioning sites and launch mechanisms, so a request passing through several rows still counts once.

| Trigger | Follow these callers |
|---|---|
| Owner, steering, scheduled messages and research | [Service](../../../internal/enginehost/service.go), [steering](../../../internal/enginehost/epicsteering.go), [caller events](../../../internal/planner/callerevents.go), [research](../../../internal/stage/research.go), [scout and steelman](../../../internal/stage/roles.go), [test runner](../../../internal/testrunner/testrunner.go) |
| Dynamic delegation or a workflow agent | [Step tool](../../../internal/stepmcp/tools.go) through [service](../../../internal/enginehost/stepservice.go), [agent nodes](../../../internal/interpret/nodes.go), [purpose when absent](../../../internal/enginehost/steppurpose.go) |
| Task surprise, correction or an unresolved finding | [Orchestrator and design judge](../../../internal/build/start.go), [exceptional ruling](../../../internal/build/exceptional.go), [task verifier](../../../internal/build/verifier.go), [task reproduction](../../../internal/build/reprojudge.go), [Change reproduction](../../../internal/interpret/reprojudge.go), [closure](../../../internal/interpret/reviewprompt.go), [cost review](../../../internal/interpret/runcost_reviewer.go) |
| Conflict, gate failure or configured publication work | [Task integration](../../../internal/interpret/task_integrator.go), [release integration](../../../internal/interpret/release_integrator.go), [main resolver](../../../internal/interpret/takemain.go), [triage](../../../internal/interpret/triage.go), [step gate](../../../internal/interpret/step_gate_triage.go), [release agents and judges](../../../internal/interpret/release_steps.go) |
| Resource decisions, interruption and recovery | [Warden](../../../internal/enginehost/warden.go), [fleet Warden](../../../internal/enginehost/fleetwarden.go), [monitor](../../../internal/enginehost/stepwatchloop.go), [loss](../../../internal/enginehost/lossjudge.go), [proof recovery](../../../cmd/orreryd/proofstages.go), [reconciliation](../../../internal/enginehost/reconcile.go) |
| Outside the fixture | [Limit probes](../../../internal/enginehost/limitprobe.go), [pane summaries](../../../internal/summary/summary.go), [done](../../../internal/donejudge/judge.go), [closure](../../../internal/closurejudge/judge.go), [client intent](../../../internal/open/intent.go), [developer protocol capture](../../../internal/engine/capture/cli.go) |

### How to catch an unlisted call

* Trace [session launch, resume, respawn and writes](../../../internal/enginehost/manager.go), [step openings](../../../internal/enginehost/stepsession.go), [local](../../../internal/holderhost/local.go) and [remote](../../../internal/fleethost/holders.go) holders, and [one-shot calls](../../../internal/enginehost/haiku.go). Include retries, child results, nudges and other continuations. Readopting a live holder differs from launching a resumed process. A [Codex steer](../../../internal/engine/codex/turn.go) can add a prompt within a turn.
* Give each request a producer, decision, parent, role and attempt. The [two](../../../cmd/orreryd/proofstages.go) [judges](../../../internal/enginehost/evidencejudge.go) can both store the role `evidence-judge`. The [peer recorder](../../../internal/journeys/suite/work_test.go) begins with a Director default and [short calls](../../../internal/journeys/peer/short.go) use schema recognition. None of those labels alone uniquely identifies the reason for a start.
* Reconcile controller requests with peer processes, prompt write IDs and turn completions. Require an explicit match in both directions including interrupted starts. Drain pending metadata and notification producers before asserting totals. A late closure, unknown launcher or extra prompt on an existing process must fail the fixture. Compare causal dependencies so independent work can interleave. Record prompt bytes and elapsed time separately. Measure provider requests, cache hits and spend where provider traffic can actually be observed.

This is a static inventory checked against one passing Journey at the revision above. The four scouts read code independently. Their scopes overlap. Counts in this report come from one trace, with each process counted once. No live fleet operation, real-model quality evaluation or replacement run is implied.
