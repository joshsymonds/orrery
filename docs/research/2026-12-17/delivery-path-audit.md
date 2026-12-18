# Orrery delivery audit

**17 December 2026 · [904add7d0](https://github.com/joshsymonds/orrery/tree/904add7d0de3807e5de8dd66f000c919c29e7bf0) · v0.86.508**

[Research and independent reviews](README.md) · [Proposed delivery design](../../plans/delivery.md)

I would address repeated proof work before resuming parallel releases. Even a clean, conflict-free Change can enter broad proof selection before every shipping action. This can leave main published while tagging or deployment waits for another proof of the same code.

This is a static trace of the production code with Orrery's own project configuration, the built-in epic workflow, a newly pinned agreement, no overrides and the default reviewers plus the project's reviewer. Other projects and previously pinned workflows can differ. The numbers below are derived from code and configuration. No historical runs, live performance measurements or assumed provider cache rates enter the analysis.

## A worked example

Suppose the owner wants a filter in the Inbox. R1 covers the displayed results and R2 covers clearing the filter. One Change, one ordinary task with one primary proof, one accepted batch, no conflicts, no failures, stable main, both Requirements assigned to that Change. Assume the writer has the reviewed `check_changed` gate and the project supplies all five release steps.

| Boundary | Visits | Project obligations considered per visit |
|---|---:|---:|
| Writer returns a clean commit | 1 | 67 |
| Integrated batch before branch advance | 1 | 67 |
| Push main, tag, pin, update, queue hosts | 5 | 67 |
| Combined fulfillment for R1 and R2 | 2 | 67 |
| **Total across these boundaries** | **9** | **603 obligation visits** |

These are opportunities for selection and proof. Physical commands, model steps and provider requests have different counts. This table excludes base measurement, red and green evidence, separate Done gates, review, retries, launch revalidation and postconditions.

### Why even a narrow change gets a wide inventory

I parsed [the 13 recipes and 67 obligations](../../../.orrery/proofs.toml) against [the stage bindings](../../../.orrery/proof-stages.toml). [RunBinding](../../../internal/enginehost/proofstage.go) picks the **first matching phase in each obligation**. Both writer gate names, `integrate`, `release` and `fulfillment` admit the same four phases.

| First matching phase | Rows | Consequence |
|---|---:|---|
| `check` | 39 | Includes 32 also tagged `check-changed`. Includes all six `go-whole` members, total coverage, web, generated code and other checks. |
| `check-changed` | 27 | Discovery can exclude unaffected readers when its inputs establish that exclusion. |
| `claim` | 1 | The specific claim needs its own witness. |

[Project discovery](../../../scripts/proofproject/discover.go) assigns `go-whole` all packages. Its impact exclusion requires the phase to differ from `check`. [The proof driver](../../../internal/enginehost/proofstage.go) accepts an inapplicable choice only for a measured exclusion without unresolved doubt. An unsupported skip or an unusable selection generally leaves a run due. A measured exclusion that cannot be settled gets focused reassessment and can leave a gap. The smaller task-baseline, task-witness and task-candidate bindings each match just one row.

**The verifier's decision to skip a literal Done gate does not narrow this inventory.** A narrow gate name alone cannot deliver delta-only verification here.

### How many model calls that can mean

For a cold inventory with one successful selection batch and N newly applicable, successfully reviewed receiver-observation pairs, the ordinary path starts **1 + 2N proof model steps**. Selection is batched. Each pair goes through a model for applicability, even for its own execution, then a model for the execution and assertion verdict together. A failed application can stop before review. A restored decision, a prior recorded review, a focused reassessment or recovery changes the count.

For example, count only the 39 full-phase rows and the shared selection batch. If those rows need new verdicts on each visit, that component alone accounts for **79 proof steps per visit, 711 across nine**. Even one physical race run serving five receivers can need ten receiver judgments after selection. The example assumes each visit succeeds and delivery reaches the last step.

There is another layer. [Production proof steps](../../../cmd/orreryd/proofstages.go) use the verifier profile and `evidence-judge` role. [ProofModel.ask](../../../internal/enginehost/proofmodel.go) supplies a schema, with no return callback or `Unjudged` flag. A valid `done` return on this path goes through [endDoneReturn](../../../internal/enginehost/steploop.go) and [judgeCall](../../../internal/enginehost/stepjudgeloop.go). With the normal Haiku caller and a first-pass success, that adds **one short completion check per proof step**, another 711 in the example. Tool turns, monitoring and failed returns are extra. The generic judge checks completion. It does not decide the underlying claim.

Sources for the count include [selection and grouping](../../../internal/enginehost/proofstage.go), [receipt and prior verdict lookup](../../../internal/enginehost/proofrun_recovery.go), [applicability](../../../internal/enginehost/proofapplicability.go) and [the bounded completion prompt](../../../internal/enginehost/stepjudge.go).

## From the owner’s request to an integrated branch

1. **Design.** The Director works in the conversation. Research starts a scout per requested investigation. Reproduction uses a test runner. Steelman discovery and closure are separate requested steps, with the draft, challenges and dispositions carried forward. The number depends on what is requested and what remains open. [Research](../../../internal/stage/research.go) · [steelman](../../../internal/stage/steelman.go) · [open items](../../../internal/stage/accept.go)
2. **Agreement and Plan.** One versioned contract records Requirements. The Plan assigns a single owner and any contributors per Requirement. A Change is an independent unit of shipment. The Director chooses boundaries and explains dependencies. The service pins repository bases, checks authority and prepares the accepted Plan. The store activates the validated graph together. A real `after` edge holds the dependent until the predecessor ships. Put shared interfaces first and leave independent work free to start. A convenience edge costs an entire predecessor release. [Delivery service](../../../internal/enginehost/deliveryservice.go) · [start](../../../internal/store/deliverystart.go) · [execution](../../../internal/store/deliveryexecution.go)
3. **Before the planner.** The [built-in workflow](../../../internal/workflow/load.go) runs pre-release Requirement evidence at base, then measures the first Done gate at base. The cost node waits for completion even though a nonzero result does not fail it. The project permits compatible Plan baseline sharing for `check`. A measurement is separate from candidate evidence. This is a real source of delay before any writer can start. [Check decisions](../../../internal/kinds/checks.go) · [project gates](../../../.orrery/project.toml)
4. **Plan and build.** Pending triggers feed planner turns. The planner chooses tasks, writer profiles and rationale, proof slots, dependencies and the gate. Ready tasks can fan out. Within a Change a task can wait for another task's integration. Each writer works in a linked worktree from the selected base or candidate. Ordinary tasks go through red evidence, implementation, return checks, green evidence and review. Closure tasks skip red and green. Design tasks get a design judge. The return checks include the commit, checkout and file ownership. A reviewed gate can replace the raw gate at return. [Planner](../../../internal/planner/runner.go) · [fan-out](../../../internal/interpret/decide.go) · [task decisions](../../../internal/build/decide.go) · [writer start](../../../internal/build/start.go) · [proof binding](../../../internal/build/proofstage.go)
5. **Integrate.** The interpreter composes accepted tasks in a batch. A conflict can add a task integrator and verification for its round. A verification model chooses gates and evidence for each composed batch. Always-run and unresolved gates, claimed Requirements and fallback behavior constrain those choices. A failed gate can trigger triage. Selected checks and captures precede the separate composition proof. Only a passing composition advances the Change branch. [Batch](../../../internal/kinds/integrate.go) · [choice floors](../../../internal/kinds/verify.go) · [advance](../../../internal/interpret/integrate.go)
6. **Review and correction.** The default task reviewer is floor. The Change gets conformance, integration, security and this project's test parsimony reviewer, with pending reviews launched together. A measured slowdown can add cost review. Verification of findings, correction planning, rebuild, reintegration and closure add work as needed. Conclusion gives live gaps back to planning. An unresolved ending can require an owner decision. [Defaults](../../../internal/reviewers/defaults.go) · [task review](../../../internal/build/decidereview.go) · [Change review](../../../internal/kinds/review.go) · [conclusion](../../../internal/kinds/conclude.go)

In the example, one planner turn, one implementer, one task reviewer, one batch verifier, four Change reviewers and one release reviewer give **nine identifiable role starts** before adding any further planner turns, Design work, evidence gathering, proof, Warden or monitoring. This is a subtotal. The interpreter itself advances stored state without a model call on every pass. [Agent-gate reviews](../../../internal/enginehost/stepverdict.go) end directly on their structured assertions. The planner and writer also skip the generic completion judge through a return callback and an explicit flag respectively.

## Warden, prompt caching and model overruns

**Warden is on the normal path for remote work.** Distinguish three sources of model calls.

| Decision | What starts a step | What limits repeats |
|---|---|---|
| Member admission | The [daemon](../../../cmd/orreryd/main.go) enables member admission. A request from a registered host other than the controller needs a ruling in the [broker](../../../internal/grants/member.go). The origin determines this, even when execution can stay there. | One [admission loop](../../../internal/enginehost/memberwarden.go) handles a bounded batch. Multiple rows can share one answer. A sequential chain of ten new remote requests, each arriving after its predecessor exits, needs ten separate admission decisions on this path. A simultaneous group may fit in one. |
| Host queue | [Wait facts](../../../internal/grants/wardenwake.go) include nothing running, behind forecast, unused room, missing or unread measurements, changed guidance, named checks and exceptional runs. | Per-host [Warden](../../../internal/enginehost/warden.go) merges pending wakes, suppresses empty work and remembers fired facts. Requests still awaiting member admission are excluded from the normal host wait view. Task exceptions can go to the build orchestrator. |
| Fleet capacity | [Fleet events](../../../internal/grants/fleetwake.go) include lack of room, instance idleness, launch completion and lost work. The model can schedule a later look. | The [fleet loop](../../../internal/enginehost/fleetwarden.go) coalesces pending events separately from member admission. Capacity operations need not hold the admission loop. |

An approval is tied to the estimate and routes. Changed facts can invalidate it. A deferral can return on a relevant event or its timer. Omitted offers come back, and a failed admission step schedules another wake after five seconds. That retry is independent of the failing writer or test. I found no progress comparison across those successive failed admission steps. While demand persists this can create another model loop. One slow admission model can also hold up unrelated requests behind it. Warden steps use structured return checks and skip the generic completion judge.

### Prompt sizes and cacheability

These are bytes of UTF-8 source text or assembled fixed sections. The generated step includes task data, and the harness can add instructions, tools, schema, history and results before a provider sees it.

| Prompt | Fixed portion | Where it changes |
|---|---:|---|
| [Planner](../../../internal/planner/prompt.go) | 49,337-byte role file | Role first, then Change, contract, task summaries, triggers, parks and costs. Long common prefix but a large cold start on every new turn. |
| [Orchestrator](../../../internal/build/orchestrator_prompt.go) | 21,975-byte role file | Role first, then recovery facts. |
| [Scout and steelman](../../../internal/stage/roles.go) | 3,845 and 12,674-byte files | Checkout and question, or the draft and challenge packet. |
| [Member admission](../../../internal/enginehost/memberwarden.go) | 4,658 bytes before the offered count | Queue, timestamps, route details and board change on every batch. Repeated profiles within a batch are compressed. |
| [Host Warden](../../../internal/enginehost/wardenprompt.go) | 6,669-byte opening template including the host placeholder | Host varies after 27 bytes. Same-host calls have a longer shared opening. The 3,178-byte choice block comes after changing board data. |
| [Fleet Warden](../../../internal/enginehost/fleetwardenprompt.go) | 3,098 bytes before the preview in the ordinary path | The separate capacity builder has 1,829 bytes before the preview and adds capacity facts and choices. |
| [Proof judge](../../../internal/enginehost/proofmodel.go) | Operation-dependent | Rendered snapshot, history, inventory, citations and evidence vary. Selection sends all pending rows together. A compact tool index does not bound the entire prompt. |

The [judge view](../../../internal/enginehost/judgeview.go) budgets five preview rows, 4 KiB preview, 5 KiB board and 26 KiB body in the ordinary host, fleet and member paths. [Guidance](../../../internal/enginehost/guidance.go) can append separately, with a 6 KiB source budget. The capacity builder returns redacted text without the same final body cut. The [generic completion judge](../../../internal/enginehost/stepjudge.go) can take 8 KiB from each end of both the task and return, plus other sections.

**Static prefix size is the cache opportunity. Cache hits require runtime usage.** Each new step has a separate session. A continuation can reuse its session. The [gateway](../../../internal/gateway/rewrite.go) can strip cache markers or adjust existing TTLs according to the seat. Identical role bytes do not establish reuse across processes, models, accounts or harnesses. The strongest changes would be moving the host and other variable text below shared instructions, putting the choice schema before the board and shortening repeated role text while retaining the owner's priorities. Reducing unnecessary invocations saves work even on cache hits.

For a future current-version run, split counts by role, task label, harness and actual model, and separate the first request from later turns. Measure total steps, provider requests, requests reporting cache reads, and the fraction of prompt tokens read from cache. Use reads divided by uncached input plus cache writes plus reads on normalized counts. Report missing usage separately. [Gateway accounting](../../../internal/gateway/summary.go) and [Codex deltas](../../../internal/ledger/codex.go) differ. [Stored prompt bytes](../../../internal/enginehost/step.go) measure what Orrery built. Warden has no intrinsic one-Change attribution and one batch can serve several Changes. Count distinct batches and link the requests they served.

### Overrun behavior

The [step watch](../../../internal/enginehost/stepwatch.go) calls a [monitor](../../../internal/enginehost/stepwatchloop.go) after five minutes of turn time, five wall minutes in a stuck tool, ten model minutes of silence, or by default each hour of model time. These are competing triggers with a pending-call guard. A tool can consume wall time while the model clock is paused. The one-hour setting is a review point, not a deadline. Progress can extend execution. Looping or wedged work is nudged and can end if the nudge remains open. Eligible implementers can be held for orchestrator judgment. Monitor errors back off from 30 seconds to ten minutes. A command's own deadline is separate.

The [step retry key](../../../internal/enginehost/steprepeat.go) compares normalized failed checks and the writer's tree. Empty commits cannot fake progress. A changed tree or a new step can escape this local comparison. [Task history](../../../internal/build/repeats.go) also compares repeated missing verdicts. Neither mechanism establishes that the whole Design is getting closer to delivery.

## When the next step repeats a command

| Path | Actual sharing boundary |
|---|---|
| Writer runs a focused test, reviewer or gatherer asks for it again | Ordinary mutable-worktree commands can run twice. [Command sharing](../../../internal/enginehost/commandaction.go) is narrowly available for operator-declared immutable, empty-environment pure streams with matching context. It is disabled for certain placement modes. A recorded command or a matching argv supplies no general proof credit. |
| Writer asks early for its assigned gate | [task-check](../../../internal/enginehost/commandcheck.go) binds the calling writer, worktree, ownership, clean commit, Change, gate and next return round. [The stage service](../../../cmd/orreryd/proofstages.go) coalesces a compatible writer drive and inspects the proof again at return. This is the preferred way to avoid paying twice for the return gate. |
| Someone wants to observe a provisional merge | The exact live activation must expose the named check. Observation gives no ownership or authority to confirm the merge. [Composition matching](../../../internal/kinds/unified_check.go) requires an explicit reviewed mapping. Here only `take_main` maps `check`. Ordinary `integrate` maps neither gate, so a selected literal Done gate can overlap the subsequent proof work. |
| Several briefs need the same observation | One active [gatherer per Change](../../../internal/enginehost/evidencegatherer.go) can receive additional briefs. It can [find captures across Changes](../../../internal/enginehost/evidenceshare.go) and [attach one to several briefs](../../../internal/enginehost/evidenceattach.go) with repository, host, revision and authority checks. Same-checkout captures can queue behind one another. Separate gatherers can decide to collect independently. |
| Same evidence has already been judged | [Verdict reuse](../../../internal/enginehost/evidenceunjudged.go) compares Change, item, phase, spec, tree, command, runner, exit, timeout, output hashes and artifacts. A retry can require fresh judgment. This comparison happens after output exists, so it can save the judge while saving no execution time. |
| Several reviewed obligations share execution | Compatible measurements can be grouped. [ReserveOrJoin](../../../internal/store/proofrun_ownership.go) gives launch authority to one producer. Unknown inputs, fresh work, independent samples and coverage gaps can split it. [The Go reporter](../../../scripts/proofproject/gobatch.go) can run a race prerequisite for sockets, budget or coverage when requested separately. Distinct member names can therefore hide repeated suites. |

A settled result can be offered to a sibling in the same activation, and explicitly bound checks have a narrower [peer path](../../../internal/store/proof_peers.go). [StagePriors](../../../internal/store/proofprior.go) does not supply a general cache across writer, integration, release and fulfillment. A new receiver still needs an applicability decision and review. The key distinction is between sharing execution, reusing observations and accepting a particular assertion.

For example, a writer who wants the assigned return gate early can submit `["orrery","task-check",CHANGE,GATE,FULL_SHA]` through command_start from the clean worktree. A reviewer cannot turn a repeat of the writer's literal `go test` into that same request. Even if both parties agree the test is relevant, the engine needs evidence that its inputs, required outputs and authority match. The useful interface for adjacent steps would expose the previous observation and its limits before asking the next model to run anything.

## Database and evidence delays

The strongest risks are repeated high-level operations. Counting SQL duration alone misses serial waits, checkout creation and in-process allocations.

* **Discovery does substantial work.** [ProjectRecipes.measure](../../../internal/enginehost/proofrecipe.go) can create a detached candidate worktree, apply overlays, run the project's discovery command and clean up. Go discovery includes `go list -test` across the module. The initial inventory shares measurements, and [RecipeDiscovery](../../../internal/enginehost/proof_discovery.go) coalesces matching concurrent probes. It discards a completed probe. [Apply](../../../internal/enginehost/proofapplicability.go) resolves inputs before and after the applicability decision. [Review and filing](../../../internal/enginehost/proofrun_recovery.go) each call Check, which resolves them again. That makes four resolver calls per successful new application and review, even when receivers share the physical test. The number of discovery subprocesses depends on the recipe and overlap.
* **Repeated proof graph construction.** ApplicationEvidence, AppliedInputs and CheckProofApplication each enter [withApplication](../../../internal/store/proofapplicability.go), read delivery and authority, and load the graph. They use a separate read pool and release the transaction before model work. The [history cache](../../../internal/store/proofhistory.go) reuses immutable prefixes, but graph load still clones and indexes every record in the contract snapshot. With H history entries and N new receivers, even a warm cache can leave work proportional to N × H. Concurrent receiver delivery can amplify memory pressure.
* **Interpreter reads.** [walkFlow and decide](../../../internal/interpret/runner.go) can rebuild [EpicFlow](../../../internal/store/epicflow.go) after each structural action. Each read spans tasks, reviews, nodes, checks, evidence, steps, triggers and release history. A release node with five steps generates six step ID lookups including its judge, even when typed steps use node checks. The separate [Design attention pass](../../../internal/designnotice/designnotice.go) reads Designs and then questions per Design on a default five-second tick.
* **Release revalidation.** For one successful proof-enabled call to [proveRelease](../../../internal/interpret/proofrelease.go), count one EpicFlow at entry, two from [ResolveRelease](../../../cmd/orreryd/proofstages.go) before and after proof, and one in liveRelease. A [holder launch](../../../internal/enginehost/releasesteps.go) that reaches the [release fence](../../../internal/enginehost/gate.go) adds one owner read and a second, inspection-only proveRelease. With five starts, five such launches and one final barrier, that path alone accounts for **49 EpicFlow reads** (5 × 4 + 5 × 5 + 4). This counts calls, not SQL statements. Other reads and recovery are extra.

Keep live validation across model waits and external effects. Minimize what each validation fetches. Measure database execution, pool wait, graph construction, discovery, Warden wait, physical execution and verdict latency separately. A faster query cannot remove the other waits.

## Which problems reach the owner

| Situation | Recovery or routing |
|---|---|
| Design question, unresolved steelman decision, proposed agreement, blocked dependent | [Design notices](../../../internal/designnotice/designnotice.go) track open causes and retire resolved ones. The Design's shipped notice is quiet. |
| Task failure, uncertainty or bad check | Return feedback, repeat comparison, triage, orchestrator intervention and planner revision can resolve it. They are conditional routes. An explicit question can go straight to the steering conversation. |
| No progress | The [stall pass](../../../internal/interpret/stall.go) can reclaim unserved evidence and wake planning. An unchanged stall can park. The same parked structure can halt and tell the steerer what would move it. |
| Open Change question, park or limit | [Planner attention](../../../internal/planner/attention.go) suppresses ordinary questions heard by the steerer. Explicit escalation goes to the owner even then. A park with no open question can go directly to the owner. A scheduled usage-limit resume normally suppresses the notice. Stuck resumes and owner-directed tells have their own routes. Stored identifiers suppress repeat delivery. |
| Scope or acceptance at risk | The Director compares against the owner's baseline. An explicit ask records the pending proposal. [Delivery notifications](../../../internal/store/deliverywake.go) send the decision request and combined result. Delegated agreement edits remain in the Design log. |
| Infrastructure problem | Warden can defer, move or retry eligible work, seek clarification or report a fault in the ledger. A [Warden tell](../../../cmd/orreryd/warden.go) can alert the owner directly. Repeating the same standing cause edits its body silently. A new cause can alert again. |

There is no universal final model that screens every notice. A missing steerer or a direct owner route matters as much as the quality of the planner. A routed notice also differs from a phone push.

## Release under rapid changes to main

1. A clean Change with release steps begins automatically. Without steps it can end done. [Preparation](../../../internal/interpret/release_merge.go) fetches the target and checks ancestry and migration collisions. A tip already containing origin without collisions is the candidate. Otherwise a release integrator handles a merge, even a clean merge, or renumbers migrations. This is a merge path, not a repeated git rebase.
2. [Release reviewers](../../../internal/kinds/release.go) run in order before the first step. A qualifying refusal with findings replans. **A recorded pass does not always mean the reviewer approved.** [releaseReviewVerdict](../../../internal/interpret/release.go) refuses qualifying findings or a stopped reviewer. Other non-done endings can be recorded as passed with a reason. These cases deserve a separate audit counter. The [carry-forward code](../../../internal/interpret/release_rereview.go) is stricter about evidence for reuse.
3. [Orrery's release](../../../.orrery/project.toml) fast-forwards origin main without waiting for CI, pushes a signed version tag, pins nix-config, updates controller services and queues eligible hosts. A queued host satisfies that last step. It need not yet be running the new build. [Command steps](../../../internal/releasestep/commandkind.go) check first, act if needed, then check again. All five are typed, so there is no extra final release agent judge.
4. A candidate made stale by target movement before publication can be prepared again. On an eligible clean replacement with the same Change tip, the integrator can retain individual previous verdicts if the Change's own contribution did not move. Conflicts and additional edits can require fresh review. Already passed shipping steps can survive retries since the last replan. A newer main or tag containing the candidate can satisfy publication. After-release Requirements have their own checks. Landing can precede their resolution.
5. Once all Plan members finish, [delivery state](../../../internal/store/deliverywake.go) moves to verifying if shipped, or needs work for a non-shipped ending. The [fulfillment collector](../../../cmd/orreryd/prooffulfillment.go) walks members and owned or contributed Requirements serially. It includes the Requirement in the activation, then drives the full matching binding. A seen key and stored progress protect that receiver. R1 and R2 are different keys. The Director's [combined judgment](../../../internal/store/deliveryproof_judgment.go) must address every Requirement and cite applicable evidence for the delivered snapshot.

### Why proof can repeat even with stationary main

[Each typed step](../../../internal/interpret/release_steps.go) enters the release barrier with driving enabled. The launch fence inspects with driving disabled. [ReleaseProofSelection](../../../internal/store/release.go) hashes **all release run rows**, including completed steps. [ResolveRelease](../../../cmd/orreryd/proofstages.go) copies that digest into InputDigest and [FreezeActivation](../../../internal/proof/stage.go) hashes the whole spec. Passing step 1 therefore changes the proof identity before step 2 even with identical source and parents. The same applies to the next three transitions. Progress requires the same key and ordinary sibling lookup requires the same activation. Release has no explicit peer check binding. This explains the five inventory visits. The final post-release barrier has no matching after-release binding in this file.

Under moving main, the race is worse. A fresh generation can be necessary while proof and review are running. [StartRelease](../../../internal/store/release.go) is per Change. I found no target-wide publication queue in this path and no guarantee that a Change eventually wins against continuous arrivals. Local no-progress checks do not address a target that really keeps changing.

## What I would address first

| Priority | Change to evaluate | Smallest discriminating check |
|---|---|---|
| 1 | Separate stable candidate evidence from mutable publication progress. Preserve the live target, authority and postcondition checks at every action. | Run the five-step path against a stationary candidate with instrumented fakes. Count launches, selections, judgments and owner reads. Advance only the release cursor, then separately change a parent, toolchain or policy. Only relevant changes should reopen proof. |
| 2 | Make the two gate scopes express the intended coverage. Unify overlapping Done gates and reviewed proof only where reporter equivalence is established. Share compatible physical observations across Requirements. | Compare a narrow edit, a shared-input edit and a coverage obligation. Count actual race subprocesses. Require independent claim verdicts, retained coverage, fresh samples and after-release checks. |
| 3 | Batch related applicability and review requests while retaining separate verdicts. Evaluate whether the extra generic completion call catches anything the typed validator misses. | Give one race report five receivers, with one bad assertion and one stale input. Preserve the valid siblings. Count physical work, model starts, completion calls and discovery probes separately. |
| 4 | Reduce repeated graph reconstruction and checkout discovery. Reuse immutable data and revalidate mutable facts at the point of use. | Vary history size at fixed receiver count, then receiver count at fixed history. Measure allocations, query counts and interactive latency. Mutate an input across the model wait and require refusal. |
| 5 | Give the planner visibility into repeated Warden failures and repeated stale candidates. Let it coordinate publication for a busy target while independent development continues. | Overlap two ready Changes, advance main during review and inject an admission failure. Check eventual shipment, preserved review where justified, no duplicate action and one actionable escalation if progress stops. |

Before changing prompts or model profiles, I would start with priorities 1 and 2. They remove demand upstream of the proof models, Warden, checkout discovery and database reads together.
