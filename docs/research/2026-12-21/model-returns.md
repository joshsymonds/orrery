# Which model returns earn their place?

21 December 2026 · Orrery v0.87.10 (`540fbfae2`) · Research and recommendations

The [implementation audit](model-interfaces.md) records which proposals landed on the implementation branch, how prompts and readers changed, and what the tests establish. The measurements below describe the original build.

**Remove the extra explanation above a batch of explained verdicts first. Give engineers one way to signal each outcome. Preserve the information the next person or model actually uses.** No runtime, stored contract, role settings or policy changed in this audit.

The owner prefers smaller interfaces and observed that a model will typically fill the fields it is given. I traced what happens to each group of fields after decoding. A schema check for presence alone does not justify a field. A decision, a safety check, a specific downstream reader or a visible product feature can justify one. Merely being available through `step_result` is a weaker reason. A model can still inspect the original step, and someone may have done so outside the code paths traced here.

Scope covers built-in structured delivery, review, release, scheduling and auxiliary model responses. For open-ended Director conversations, arbitrary workflow schemas and user-authored steps the consumer varies by caller. Tool arguments, provider wire events and command outputs are separate interfaces. See the [ingestion inventory](ingestion.md), [judgment audit](judgment.md), [orchestration decision](../../decisions/0003-orchestration.md) and [delivery decision](../../decisions/0009-delivery.md). Source paths below start in `internal/`.

## What one real Change returned

[Reproduce the aggregates with a read-only PostgreSQL account](model-returns.sql). The sample is `orrery-0668c87/provider-setup-v2` through **09:40:06 PST** on 21 December. It includes 833 ended step rows whose stored result starts with an object, spanning multiple releases. It measures retained returns. It does not count every request, correction, prompt, reasoning token or second. It cannot tell us how much faster a smaller schema will be. An empty field can be vital in the exceptional case.

| Role | Stored results | Result bytes | What stood out |
|---|---:|---:|---|
| Evidence verifier | 678 | 3,634,400 | 296 batches assessed 925 claims. 88 batches returned 994 selection rows before expanding shared choices. |
| Planner | 34 | 386,068 | 31 returned no new tasks. Every turn recorded decisions. |
| Orchestrator | 48 | 149,892 | 42 reruns, 3 failures, 3 cannot-meet decisions. No blocked or ask return. |
| Engineer | 62 | 108,214 | 61 terminal answers plus one stopped step that retained output. |
| Review gate | 6 | 21,081 | All six included observations. None requested tests or reported missing evidence. |
| Triage | 4 | 2,411 | One selected an item, three supplied an identity. |
| Proof recovery | 1 | 3,256 | Too little to generalize. |

### The largest clear cut

`enginehost/proofmodel.go` builds every ordinary proof answer with a required top-level `reason`. The await path rejects blank text before dispatch. On three paths the subsequent code constructs the actual judgment from other fields. The following counts measure decoded text in just that outer field.

| Path | Returns | Outer reason bytes | Where the decision comes from |
|---|---:|---:|---|
| Batched applicability and review | 296 | 333,206 | `enginehost/proofassessment.go` assessments uses each indexed claim and its own reasons. |
| Batched evidence selection | 88 | 80,550 | `enginehost/proofmodel.go` selections expands each choice with that row's reason, basis and doubts. |
| Witness review | 47 | 60,569 | Review constructs the two verdicts, finding and recovery request. Each verdict has its own reason. |
| **Total** | **431** | **474,325** | Outer prose is available in the step history. It does not enter those decision objects. |

This is nearly ten times the 48,603 bytes of all successful engineer summaries here. Remove the outer requirement and the corresponding nonblank check together, scoped to those shapes. Keep cross-row risks on every affected row. **Do not remove all fields named reason.** A single applicability ruling, recovery instructions, failed witness identification and the integrated release summary all have specific readers.

A second clear cut is the orchestrator's **top-level** `evidence`. All 48 completed decisions filled it with 66,978 bytes. The blocked path reads it to explain a park. The normal path writes the ruling from `reason` and executes decision-specific fields. Ask for supporting facts once in the ruling, retain blocked evidence, and keep `version.evidence` for actual proof changes. The latter defines executable work.

## Engineer handoff

**Orrery actively solicits these answers.** All 61 terminal writer prompts contained “names anything you doubt”, “whatever your status”, “named in summary” and “commit set to the full id”. Seven mentioned `Finding.Observed`. In `build/ordinary_brief.go` a successful writer is told to name doubts. Both that brief and `build/brief.go` put missing context in summary and allow questions under any status. A model can follow the brief exactly and still prevent a successful handoff. Of the 61 answers, 24 supplied questions and 37 did not. The sample cannot isolate how often a model would volunteer doubts without the instruction.

| Answer | Count | With question | With file declarations | Full summary seen in a later writer or orchestrator prompt |
|---|---:|---:|---:|---:|
| done | 34 | 1 | 9 | 17 |
| needs_context | 18 | 15 | 3 | 16 |
| blocked | 9 | 8 | 3 | 9 |

These are exact substring matches against the stored summary and a later prompt for the same task. They establish transmission. They cannot establish reliance. They miss abridged or paraphrased text. All 17 successful matches reached an orchestrator. The writer and orchestrator columns of the query can overlap.

* **Status and question compete.** In `build/decide.go`, decideDone routes any nonblank question to request before considering a successful handoff. A real T1 done return asked about a coverage timeout. Its question reached a subsequent orchestrator prompt. Conversely three needs-context returns supplied no question. Both nonsuccess statuses route to orchestration, but `build/orchestrator.go` requestsContext uses the distinction for file grants and refusals. Keep that distinction. Check the selected branch at ingestion so a successful return cannot also issue a new request.
* **Summary has real readers.** `build/start.go` previousReturn feeds another attempt, `build/orchestrator.go` returnedFail records a failure, and `build/orchestrator_prompt.go` returnLines renders the question and then the entire retained JSON. History can repeat the summary too. Replace routine success prose with a controller-built account of the candidate, relevant diff, checks, outstanding work and links. Show a question once. On a stop, retain the actual question or blocker and enough context to answer it. Keep substantive limitations visible. The [delivery decision](../../decisions/0009-delivery.md) calls for a compact handoff.
* **Commit is a fact.** All 34 successful returns named it. `enginehost/steploop.go` stepLoopCommit already resolves a moved HEAD when omitted. `build/decide.go` checks gate coverage at HEAD and guards the resulting revision. Pin the exact checked tree and revision across restart and later movement. A missing new commit, changed workspace or stale receipt cannot become a success by dropping the echo. A repeated return with a checked retained candidate must not require an empty commit.
* **Scope exceptions need a channel.** `declared_files[].path/reason` reaches ownership checking, refusal, the guarded transition and review. `gate_changes[].path/reason` reaches the task and reviewer brief even though no writer used it here. Derive changed paths from Git. Provide a scoped declaration or request for the rationale when needed, preserving existing authority and review. Removing these fields without replacement would change what engineers can do.
* **Do not make the engineer relay proof.** T21's deliverable included instructions for the verifier's `Finding.Observed`. Its writer schema had no such field. Separate the brief from the witness instructions. The capture produces `verifier_parallel`, the proof engine reads the measurement and the verifier assesses its significance.

**Proposed ordinary answers** after the handoff and declaration changes. Keep the schema owned by Orrery. Expose a narrow conditional request for additional file access and declarations when needed. Do not add standing uncertainties or challenges lists to the writer.

```jsonl
{"status":"done"}
{"status":"needs_context","question":"Which fixture owns the shared state?"}
{"status":"blocked","reason":"The required generated binding is outside the assigned files."}
```

Each line is a separate example. These answers would fail today's required-summary check. A statement that the work is done still needs the controller's checks and independent review.

## Return inventory

The entries below group fields with the same consumer. The shared step loop uses status for completion and routing. Where only done is legal, status is a protocol marker. The harness could supply that marker after successful validation, provided failed and interrupted steps remain distinct. Keep model-selected statuses where they carry a decision. **Keep** a substantive decision, an explanation with a reader, or a reporting feature. **Derive** a value already known to the engine. **Scope** a field to the choice that needs it. **Remove** a redundant request only after updating its consumers. All recommendations are prospective.

### Design and planning

| Role and source | Fields, consequences and recommendation |
|---|---|
| Director, interactive agents, generic workflow steps · `stepmcp/plantools.go`, `enginehost/deliveryassess.go`, `interpret/nodes.go` | Conversation has no universal final object. Keep owner-facing decisions and tool-specific inputs. Director proof assessment uses the same joint rules below. Keep caller-defined status and schemas intact. The engine should supply provenance, authority and revision bindings. |
| Scout and reproduction · `stage/roles.go`, `stage/read.go`, `testrunner/testrunner.go` | Research returns go to the conversation. Keep answer, evidence, unanswered areas and, for a bug, reproduction and cause. Derive checkout from the actual pinned work. Reproduction renders exit_code, output and summary for the reader. Substitute a linked command receipt for copied exit/output where available. Scope commentary to interpretation. |
| Steelman discovery and closure · `stage/steelman.go`, `stage/ledger.go` | Scope strongest_case, strongest_alternative and findings to discovery. Keep finding contract, impact, evidence, proposed change and affected rows. Closure needs ledger references, word, note and new concerns with supporting detail. Bind pass and existing IDs to the packet. Keep verdict, evidence_and_coverage and material limits. Ask for asks_for or blocked_on only on the applicable decision. |
| Planner · `planner/plan.go`, `runner.go`, `check.go`, `prompt.go` in that package | Keep outcome and scoped actions (kind, args, reason). Tasks need title, deliverable, file scope, requirements, contributions, test changes, gate, evidence, dependencies and kind. Preserve writer choice and justification in the task specification. Verification selects checks and reproductions under the mandatory floor. Scope this payload to turns making selections. Replace JSON inside strings with bounded, typed action payloads as provider grammar allows. |
| Planner history and owner questions · `planner/attention.go`, `planner/prompt.go`, `store/planner.go` | Decisions re-enter later prompts. Outline is stored turn context. Ask for new rationale once and render routine summaries from the accepted actions. Against 158,501 serialized bytes of decisions and 161,082 of actions, overlap in meaning remains unmeasured. Do not erase the rationale. Keep questions, question_calls and unresolvable for relevant situations. The 34 empty sets of each are cheap. Preserve question label and replacement, text, catastrophe, recommendation, why, confidence and the executable effects of choice ID, does, closes, waits and releases. |
| Orchestrator · `build/orchestrator.go`, `orchestrator_prompt.go` | Keep status, decision and reason. Scope evidence to blocked, failure and needs_files to fail/cannot_meet, question and its options to ask. Keep writer, after_tasks and version changes on the supported continuation decisions. A version needs only the changed deliverable, added/removed files, test changes, gate or evidence definition. All 48 responses included a question object with empty text. 33 of 42 reruns changed no version fields. Preserve the writer decision, split waits, file authority and no-progress comparison. |
| Global upkeep · `enginehost/upkeep.go` | Eligible steps receive an optional side channel beyond their role schema. Item or package/test/file/kind, description and evidence feed the failure ledger independently. Separate reporting from routine completion. Offer it on demand with existing authority and attribution. Absence from the cleaned step result cannot establish that the model never reported upkeep. |

### Proof, gates and independent review

| Role and source | Fields, consequences and recommendation |
|---|---|
| Claim identification · `enginehost/proofmodel.go` IdentifyClaim | Keep assertion, selected tests, basis and material uncertainties. Reason explains an unresolved identity. Prefer a bound reference to the declared literal or an explicit absence over retranscribing a known pin. Never infer output requirements from a command flag. |
| Evidence selection · Decide and DecideSelections, `proof/stage.go` | Keep action, per-choice reason, coverage basis, separateSample and per-row uncertainties. Scope observation to a selected eligible observation. Index and also designate rows sharing the choice. Validate each row against its own offered evidence. Remove the ordinary batch preamble. 72 run and 17 reuse rows carried doubts. Do not interpret an omitted legacy field as permission to share. |
| Applicability and joint assessment · `enginehost/proofassessment.go`, `proofmodel_director.go` | Keep action, basis and reason per receiver. A gap requires a missing decision. For applicable evidence retain execution, assertion, executionReason, assertionReason and reviewUncertainties. Preserve the conservative effect of legacy doubts. Remove duplicated batch prose. Joint assessment currently requires placeholder review outcomes on a coverage gap. Let the engine express the absence of a review. |
| Witness review · `enginehost/proofmodel.go` Review, `proof/witness.go` | Preserve separate execution and assertion outcomes, reasons, relevance, absence of weakening and blocking doubts. The exit constrains execution, but a reviewer can dispute attribution. Scope testOnly to relevant pre-fix isolation, resolved to prior contradiction and recovery to an interruption. For a pinned literal the report already provides the value. For free text keep an attributable quote or a checked span. Remove the third explanation above the two verdicts. |
| Recovery and evidence gatherer · `enginehost/proofmodel.go` decision, `enginehost/evidencegatherer.go` | Keep authorized recovery action, reason and unresolved risks. The reason becomes recovery instructions. Gatherer status and note inform follow-up on unserved briefs. Derive joined, started or attached work from the records and ask for a note when something remains unexplained. |
| Agent gates, specialists, reproduction and cost review · `gates/verdict.json`, `enginehost/stepverdict.go`, `steptestruns.go`, `kinds/review.go` | Keep each result and evidence. Derive assertion and kind from the pinned position. Use a bound position for a failure citation. Keep finding claim, location, evidence, verify_by and relevant precondition/consequence. Let the ledger issue new IDs. Scope missing_evidence and test_runner_requests (command and revision) to actual gaps. Keep optional observations with location and rationale separate from required work. |
| Design, finding and closure judges · `build/design_judge.go`, `build/verifier.go`, `build/decidereview.go`, `interpret/reviewprompt.go`, `kinds/closure.go` | Design verdict and reasons are recorded. Require actionable nonblank detail on failure. Finding verification and closure both require a one-element results array. The assignment fixes the finding and consumers take the first result and evidence. Remove the echoed id and wrapper together. Preserve confirmed/dropped/undetermined versus closed/open/undetermined. |
| Integrated release reviewer · `enginehost/proofrelease_review.go` | Keep the overall reason. It enters the release report and decisions. Keep claim-level assessment rows and independent challenges with assigned duty, source, challenge, finding, blocking flag and affected claim indexes. The engine checks coverage and rejects a supposedly clean result contradicted by a blocking challenge. |
| Gate and step triage · `kinds/triage.go`, `interpret/step_gate_triage.go` | Verdict and reason determine classification and recovery. Scope evidence to environment/flake and citation to change. Bind excerpts to the original output. Preserve item selection versus new failure identity (package, test, file, kind, description). The ledger owns stored IDs. |

**Uncertainty has different meanings.** Nine of 44 identification returns had doubts. Five of 155 single joint assessments carried review doubts. Eight of ten missing batch rows carried doubts, against zero of 915 successful applicability rows. A material doubt can block credit, prevent an exclusion or require a separate measurement. Keep the affected decision and supporting evidence together. Do not generalize that contract to every engineer or let a missing field silently clear an unresolved risk.

### Integration, publishing and fleet

| Role and source | Fields, consequences and recommendation |
|---|---|
| Task integrator and main conflict resolver · `interpret/task_integrator.go`, `takemain.go` | Keep merged/clash verdict, explanation of disputed choices and other_changes rationale. Derive path inventory, commit and parent facts from the actual checkout. Validate current base, assignment and scope before using them. |
| Release integrator · `interpret/release_integrator.go`, `release_rereview.go` | Keep conflict decisions (path, took, kept), other_changes, per-gate run choice and reason, reviewer carry-forward judgment and reason, and unresolved paths with sides and decisions. Scope the latter to a stop. Derive commit and check results from linked executions. The current requirement for a nonempty checks list cannot prove execution. Keep the independent gate and review paths. Scope evidence to explaining the merge and remaining risks. |
| Shipper · `interpret/shipper.go`, `shipper_judgment.go` | A sole ready entry can already use standing authority. On a model call keep selected members and reason. Scope reconsider to a wait with a valid future time. Bind the destination and eligible queue entries at handoff. |
| Model release step and postcondition judge · `interpret/release_steps.go` | Preserve evidence for effects. Derive local HEAD and recorded commits from Git, retaining explicit external references where necessary. The judge reads stored evidence and commit lists. Keep released and uncovered conditions with consistency checks. A code-run release step needs no model return. |
| Host Warden and run intervention · `enginehost/warden.go`, `fleethandoff.go`, `build/exceptional.go` | Keep choice and reason. Scope request order/admission, capture, epic/briefs/ask, run, host, nextCheckSeconds and notice cause/words/cleared to their actions. Keep cancellation, intervention and owner-notice checks. Bind the grant and host to current offers. For a uniquely bound target, derive its ID and keep the choice and rationale. |
| Member Warden · `enginehost/memberwarden.go`, `grants/member.go` | Keep grouped rows, choice, reason, selected place and expiry where applicable. Replace meaningless zero placeholders with action-specific fields. Keep each row's original admission token and validate compatibility, including local sequence eligibility. |
| Fleet and capacity Warden · `enginehost/fleetwardenprompt.go`, `fleetwarden.go`, `capacity_warden.go` | Keep choice, reason and nextLook. Scope class/instance to launch/retire and cause/tell/cleared to notices and reports. The capacity offer already binds the target. Preserve fresh board checks. |
| Fleet decision batch · `enginehost/fleetdecisionprompt.go`, `fleetdecision.go` | Keep ack selection, the capacity ruling when offered, requested detail section/index/offset, action kind, reason, scope, remedy, selected target, placement, victim, hold and next look as applicable. Replace copied snapshot ID/generation/factsVersion, request revision/sequence, machine/incarnation, route, holder, device/member and victim tuples with per-offer handles. Resolve each handle on its pinned snapshot. Revalidate all current grants, leases, identities and holds before acting. Never let an old selection address a new occupant. |

### Auxiliary calls

| Role and source | Fields, consequences and recommendation |
|---|---|
| Step judge and monitor · `enginehost/stepjudgeloop.go`, `stepwatchloop.go` | Keep verdict and reason for correction and recorded judgment. Monitor verdict drives intervention. Doing explains progress or escalation. Expose escalation only when supported. |
| Session loss · `enginehost/lossjudge.go` | Choice and reason select and explain resume, wait or notice. Scope maxLoadPercent and maxMemoryPercent to resume_when_room. |
| Notification and conversation closure · `donejudge/judge.go`, `route/route.go`, `closurejudge/judge.go`, `enginehost/sessionclosure.go` | Keep needed/closed and why. They route notices with a reason or persist a closure judgment. These are independent of finding closure. |
| Titles, headlines, summaries, reports and step purpose · `enginehost/sessiontitle.go`, `sessionheadline.go`, `epicsummary.go`, `epicreport.go`, `steppurpose.go` | Title, headline plus conversation summary, Change summary, report why and purpose have display or historical readers. Keep only the requested shape for each. Prefer stored intent or a known assignment when adequate. Avoid moving these requests into the engineer's success response. |

## Suggested order and acceptance tests

1. **Remove the redundant outer proof reasons and completed orchestrator evidence.** Keep independent release reasoning. Feed real shapes with deliberately different row outcomes, a missing row, an invalid reference, conflicting counts and blocking doubts. Verify the same per-receiver records, recovery, and human notices. A generic validator must not demand an unused field.
2. **Align the engineer's prompt, schema, checks and stored handoff in one change.** Test simple done, done with question, missing question, blocked, a grant request, a legitimate extra file, an unauthorized edit, a changed gate and a resumed unchanged candidate. Include a checked HEAD that moves before acceptance. Assert one question reaches one decision maker. Test the old stored successful return with a question under its original interpretation.
3. **Narrow action-dependent and single-finding responses.** Start with orchestrator version/ask payloads and the two finding ID echoes. Keep the planner capable of spontaneous work and owner escalation. Empty arrays alone are weak justification for another model turn. Use existing offered references for Warden and proof work before adding any new authority-bearing mechanism.
4. **Prove compatibility and savings.** Exercise native Codex projection, Claude structured output, invalid combinations, optional upkeep, already-started steps, restart, readoption and historical readers. Preserve schema identity for in-flight work or explicitly version it. Run matched deterministic Journeys with the same outcomes, mandatory gates and independent judgments. Count starts, corrections, reruns, physical captures, commands and owner interventions. Measure return bytes and downstream prompt bytes separately. Claims about token savings or elapsed time need observed usage and timings.

No history reset is needed for this audit. A design decision remains open on the exact channel for material limitations and scope declarations. Until that handoff is covered, a bare success return would lose information.
