# Design, agreement and delivery

This guide covers current delivery. See [direction](direction.md) for the canonical delivery design, [blueprints](decisions/0001-blueprints.md) for the design decision and [progressive delivery](plans/delivery.md) for the implementation plan.

A **Design** is what the owner wants. Its **contract** is the one versioned agreement about the result. Its **Plan** says how to deliver that agreement. A **Change** is a unit of execution with its own repository, workflow, tasks, evidence and release record. One Design can require many Changes in several repositories.

The [Shipper](decisions/0006-shipper.md) can publish compatible Changes together across Designs. Use `orrery change shipping ID` to inspect the group, reason and timing. For example, `orrery change shipping ID --instruction "Ship this interface as soon as it is ready"` asks for priority. Give `--until` a timestamp with a time zone to limit that instruction, or use `--clear` to withdraw it. These are directions for the next shipping decision. Use `orrery change pause ID` to stop work. Only a verified effect counts as delivered.

For example, the owner wants to resume an interrupted upload from either client. R1 says how much uploaded data must survive and how to prove it. The Plan puts the shared resume protocol first. Web and Android can then work in parallel. A fourth Change can own R1 and prove a handoff between the clients, with the other three contributing. The owner sees the handoff, the acceptance test and the proposed graph together. Four releases alone would leave the handoff unproven.

## Working from Blueprints

The [accepted experience](decisions/0011-blueprint-delivery.md) governs delivery. Start with something the owner can see, try or measure. Show it alongside the important choices and planned deliveries. A Director can commission research, reproduce a problem, ask what a transition means and challenge whether the proposed proof covers the demonstration. Label a simulation and its limits. A smooth simulated microphone curve says nothing about real device latency.

### Hand the Director an example

Commit the demonstrations in the agreement repository. Keep those commits reachable while drafting. At Begin and acceptance of revisions the controller retains the commits under `refs/orrery/blueprints/` in this repository. Keep these refs when moving or backing up the repository. For SVG or HTML, pin a raster capture of each binding state beside the source. Paths are relative to that repository. A package can begin with a fragment like the following. Replace the example hash with the full commit available on the agreement host.

```json
{
  "requirements": [{"id": "R1"}],
  "blueprints": [{
    "id": "terminal", "revision": 1, "title": "First launch",
    "references": [{"commit": "0123456789abcdef0123456789abcdef01234567", "path": "design/terminal.txt"}],
    "scenarios": [
      {"id": "print", "stimulus": "Run greeting without arguments.",
       "expected": "Match the demonstrated line, including punctuation.", "requirements": ["R1"]},
      {"id": "color", "open": "Choose colors after trying a dark terminal."}
    ],
    "clarifications": ["The prompt shows what to type. Only the next line is program output."]
  }]
}
```

```sh
orrery blueprint check-package example.json /path/to/repository
orrery blueprint extract example.json /path/to/repository terminal 0 ./original.txt
```

The first command checks structure, mapping and committed regular files. Omit the repository to check structure and mapping offline. The second creates a new private file. Inspect imported content as data. A package check alone neither proposes a Design nor checks that a drawing can be fulfilled.

The Director incorporates these fields in the full agreement via `contract_draft`, adds concrete Requirements and proof, and presents the pinned originals, clarifications and proposed Plan before Begin. Use `contract_propose` and `plan_decide` in the normal flow. Each defined scenario maps to one or more Requirements. Multiple Blueprints can share a Requirement. Use `simulated` to identify substitutes. An `open` scenario makes no claim and earns no credit. A later promise needs a new revision and acceptance. Changes to an accepted Blueprint, its references or its clarifications go through an owner decision. Keep the original and intervening decisions visible.

### Inspect the promise and its proof

Read the version and Plan numbers from the delivery record. From the Director's conversation or a step with delivery access, substitute the real Change id and authorized numbers.

```sh
orrery tool plan_get <<'JSON'
{"change":"change-id","version":1,"plan":1,"part":"blueprint","key":"terminal"}
JSON
orrery tool plan_get <<'JSON'
{"change":"change-id","version":1,"plan":1,"part":"reference","key":"terminal","reference":0}
JSON
```

The first read returns the scenarios and mapped Requirement evidence and verdicts. The second reads the zero-based reference at that version from the controller. Text is paged. PNG, JPEG, GIF and WebP are image blocks over MCP. The CLI prints a JSON receipt with the media type, byte count, SHA-256 digest and path of a private temporary file. Open the file to see the image. Remove it when finished. Use package extraction for other binary formats or files above the inline evidence limit. Use `ownerBlueprint` for the owner's baseline and the corresponding agreement version to retrieve its files. The Blueprint revision and agreement version can differ.

Require actual before and after evidence. A reviewed project can request files with `"artifacts":["terminal.txt"]` on a Requirement item. In this project's claim reporter, write them under `$ORRERY_ARTIFACTS` when set. Use `proof_get` with the observation, run and retained output name from the manifest, such as `claims/0/terminal.txt`. Other projects need a reporter that measures the claim and returns those files. Inspect the real product, including combined behavior. Passing executions alone cannot excuse a material difference. Explain immaterial differences and why more work would add little. If progress stalls, show the constraint and real alternatives.

For a scenario with `ownerJudgment: true`, show the owner the delivered result. While verifying, the Director uses `plan_decide` with `action=ask`, the current snapshot, a reason and no edits. The owner answers the pending sequence for the designated scenarios together. Check `ownerObserved` in the scenario's progress. A new delivered combination needs a fresh observation. An unrelated proof refresh preserves that observation. The Director still judges current applicable proof. Read [pipeline costs](pipeline-usage.md) by Design to include attributable pre-Change steps.

## 1. Designs

`design_create` records a nonempty id, title and the calling conversation. `design_get` reads one Design and `design_list` lists them. Consult `design_guide` for the stage, then [design_stage](engine-protocol.md#design_stage) for the work already done, outstanding decisions and keyed reads of the research, approaches, challenges, dispositions and answers. Keep this context with the Design. Do not restart discovery for each repository.

Draft and propose one agreement for the Design. Once a new Design has a draft or proposal, edit that agreement under its existing id. A second agreement is refused at draft and proposal. Give each Requirement a stable id, the exact claim and evidence capable of settling it. Keep all measurable detail in the agreement. At acceptance show the result first, the criteria that matter to the owner, the consequential decisions and the Plan, including dependencies and independent releases. A summary cannot silently exclude part of the result. Acceptance covers the full agreement.

Publish any working edits with `contract_propose_working`, settle open decisions and save the proposed Plan against the exact agreement version. Even a direct, single-repository job needs a Plan: give it one Change owning all the Requirements if that is the right division. A task is a planner's unit of work *inside* a Change. Neither a new task nor a new release boundary requires a new agreement.

## 2. Membership

The agreement id identifies its version history. `version` selects the effective text; `owner_version` and `owner_body` identify the owner's baseline, and `accepted_plan` identifies the Plan seen at acceptance. A Plan has its own `revision` and names the agreement `version` it delivers. Their numbers need not match. A Plan-only decision leaves the agreement version alone. Editing a proposal before begin requires a Plan for the new version.

- Give each Change a distinct id, title, repository, base, target, reason and execution `specification`. The specification is a JSON string in the engine's `EpicContract` format. It supplies local execution detail, including gates and evidence. Give a full commit or a Git revision such as `main` for the base. Before saving a proposal the controller resolves each repository and revision once in its checkout and pins the full commit in the Plan and matching specification. An unresolved base refuses the whole proposal and names the Change. Moving the branch later leaves the reviewed pin intact. The specification must match the Change id, repository, title and any stated base. Include each assigned Requirement exactly once and no others. Its ids refer to the agreement, even when a Change works on R7 alone. Never renumber by array position or infer a parent from an id prefix.
- Assign each canonical Requirement to one accountable Change (`owns`). Other Changes may `contribute` through the `contributes` list. A contributor's local proof can help establish a claim without establishing the whole result. Account for every Requirement. A split must preserve responsibility, including proof across boundaries.
- Keep the Change's identity and execution history distinct from membership in a particular Plan. Read `authorized_version` and `authorized_plan` to see which decision authorized execution. The controller assigns a stable number and colour. A retained Change can appear in a later Plan without restarting or duplicating the cost of its previous work.

### What needs to ship together?

On the initial Plan and when revising it, identify the first thing the owner can safely do. For each part of the proposed release, ask what would break if that part shipped later. Lead each new Change reason with the answer. Reassess retained Changes without rewriting them. The `plan_get` index previews that reason and names local Requirements with after-release proof. Read the Change for its full specification.

For example, suppose an attended voice trial becomes an opt-in home experiment. Keep consent, isolation, reliable cancellation, recovery, rollback and the ability to verify a turn in the first release. Capture any timing observations that would otherwise be lost, and test that each belongs to the right turn. A broken percentile report should allow the trial to proceed if it only informs wider rollout. Give that report and its proof to a parallel Change using the same event format. If the report is the only way to detect an unsafe condition before use, require it to pass before activation. If proof requires a single released snapshot, explain why and parallelize preparation within that Change.

Marking a check `afterRelease` changes when it runs. Code for the check in the same Change still goes through review before release. Retain all agreed measurements and thresholds for the combined result.

### Commission an Engineer

Prefer one responsible Engineer for each Change. Include this object inside the Change specification in the Plan. The agreement already describes the outcome and each comparison. Pick an eligible profile and a project command gate.

```json
{
  "assignment": {
    "writer": "implementer",
    "writerReason": "One output change with an existing focused test.",
    "files": ["greeting.go", "greeting_test.go"],
    "testChanges": ["greeting_test.go"],
    "gate": "check"
  }
}
```

The controller takes each Requirement’s evidence in order. Put any supporting controls or measurements in the optional `assignment.additionalEvidence` array using the same evidence format. These run after the Requirement items in the proof list and must be demonstrable before release. A control can show that existing behavior still works. It never replaces the requested before and after comparison.

To let the Engineer find the files, omit `files` and list in `testChanges` the protected tests it may change. The task starts out owning only those tests. The Engineer declares every other edit in `declared_files` with a reason. At least one test is needed, given as an exact path. When `files` is present, each test change must also appear there.

For work that already exists, list its `files` and add `candidate` with the full commit ID on the selected host. Preserve its original base and the work on a side ref. The controller observes the baseline, checks the revision and file ownership and compares the assembled result. It can omit a writer when the integrated mandatory gate covers the entire assignment and no separate task policy needs the writer. The Engineer handles any needed correction. A comparison reconstructed today establishes what differs between revisions. Only a contemporaneous receipt establishes when a test first ran.

Omit the assignment when the Change needs separate planning, for example to select independent contributions and their proofs. Existing accepted Plans retain their decisions.

## 3. Starts-after edges

`after` is a list on the dependent Change. Each entry names the predecessor `change` and a `reason`: the behaviour the dependent needs before it can start. Both ends belong to the Plan; the graph must be acyclic. Build shared interfaces and structures first and run independent Changes in parallel. A shared file, a convenient ordering or a preference to see real data first does not create a dependency. Within a Change the planner makes the same judgement for tasks.

Change the graph by submitting a new Plan with the reason for the difference. Old Design-level starts-after records explain historical work. They do not describe the new Plan.

## 4. Begin and recovery

The owner begins the agreement and the Plan they reviewed together. `Designs.Begin` takes `id`, `version` and `plan`; `Delivery.Decide` addresses the agreement by `contract`. The latter compares the expected agreement version, Plan revision and outstanding proposal sequence. The first Plan is submitted against revision zero. A stale request must read again before acting. Never replace the expected numbers blindly after a refusal.

`begin` is the acceptance action. A separate `contract_accept` cannot bypass Plan review. Resolve open stage items with `design_dispose` and `design_answer` first unless the owner explicitly accepts named items open. In that case the owner lists only those items in `accepting` on `begin` through the authenticated public API. The private CLI and MCP carry session authority only. The model-facing `plan_decide` tool accepts neither `quote` nor `accepting`. The list can name ledger numbers, question ids and `discovery`; it grants no general waiver. Unanswered agreement decisions still need answers.

The working Director can also record an explicit owner instruction to begin the exact pair with `plan_decide`, action `begin`, and `ownerWords` containing the full message. The store checks the current conversation, registered device, delivered message, proposal time, subject if present, and exact words while accepting. The Director must judge whether the words explicitly authorize starting this pair. A discussion, a recommendation or ambiguous assent is insufficient. The decision records the conversation, message reference, exact words and both versions. Only the public owner action can waive stage items or answer escalations.

Begin records the owner baseline and a durable preparation request in one transaction. It returns `preparing` before any repository access. The controller prepares repositories, bases, gates, reviewers and workflows in the background, resuming outstanding work after restart. Only then does it install all executions, dependencies and holds in one transaction. A stale completion cannot activate a replaced Plan. Independent Changes become runnable together.

A dependent Change is held while its prerequisites are outstanding. A held Change runs no build. A stopped predecessor sends a Design event to the current Director once per recipient for that stopped set, including across restart. Read `plan_get` by Change, repair the predecessor or submit a revised Plan. A delivery hold has no forced-start answer. Once its prerequisites have shipped and the Change is unpaused, the controller fetches the current default branch head in the dependent Change’s repository. It checks the hold again before starting. A fetch failure leaves the hold in place, schedules a retry and informs the Director. A concurrent replan or pause invalidates the fetched base. Restart rechecks the stored dependencies without rebuilding a shipped predecessor.

After an interrupted request, read the Plan and the individual Change phases before retrying. If acceptance committed, never repeat Begin. A preparation failure preserves acceptance and wakes the Director. Read the cause in the delivery record, correct it and submit `retry_start` with the current versions and reason, or replace the Plan. A refused acceptance leaves the proposal intact. For a local failure use [Change controls](contract.md#changes) and the planner's recovery tools. When the delivery needs different work, keep valid progress, explain replacements and put corrections in a new Plan. Preserve the revisions, evidence and decisions of superseded and shipped Changes.

Submit the whole replacement graph. Keep an unchanged member with an id-only entry such as `{"id":"repo/ui"}`. The controller expands that reference from the current Plan; new members need full specifications. When replacing a Change, give new execution material a new id. Keep the title, repository, host, base, target and specification of a retained execution intact. A held Change can acquire a different set of dependencies; a Change already under way cannot retroactively wait for another predecessor. Keep a paused execution or explicitly close it before replacement. Stop in-flight work before removing it. A replacement Plan supersedes removed unfinished work and leaves shipped or closed history intact.

For example, two Changes shipped at one commit. The Director discovers a defect in a file that the project reporter measures for both Changes. If a correction would overwrite that contribution, a new Plan can replace the pair with one successor based on the exact released commit. Assign it both Requirements and verify both on the corrected tree. The first Plan, releases and judgment remain available by revision and snapshot. See the [correction Journey](research/2026-12-22/delivery-fulfillment.md#the-published-behavior-fails).

## 5. Authority and progress

The owner's direction, 2026-12-12:

> the Director and Orchestrator should have latitude to use their intelligence properly to accept, reject, or overall change the contract. The human should be brought back into the loop only in cases where the acceptance criteria or the contract itself are meaningfully changed or threatened or an implementation would go wildly out of scope (like, we have to actually recode the project in Rust to do this properly). Obviously that is an intelligence/prompting decision though.

After initial owner acceptance, the Director and Orchestrator judge each proposed change against the owner's words, baseline and **cumulative** effect of intervening decisions. With no question pending (`pendingSeq: 0`), they can accept, reject, revise or replan within that authority. State the reason and what still proves the promise. A model makes the judgement; field names, diff size, retry counts and the number of revisions cannot settle it. A delegated revision changes the effective agreement without rewriting the owner's baseline or attributing the model's decision to the owner.

For example, replacing a flaky proof with a stronger reproducible handoff check can preserve R1. Silently changing the test to resume on the same device would lose the cross-client promise. For a material threat, present the original result beside the proposed result, what waits, the actionable alternatives, costs, reversibility and recommendation. Record the exact proposal with `ask`. The proposal does not become effective while waiting. Only the owner can settle that proposal through the authenticated public API, by its exact nonzero `pendingSeq`; rejection leaves the old agreement in force. An owner decision updates only the baselines it changes. Accepting a revised Plan alone leaves the owner’s agreement baseline intact. Keep the owner's actual words separate from model reasons.

| Delivery state | What to read or do |
|---|---|
| `proposed` | Review the agreement and Plan together before beginning. |
| `preparing` | Acceptance committed. The controller is preparing the Plan. |
| `preparation_failed` | Review the cause and retry or replan. |
| `active` | Inspect individual Changes, including dependencies, stops and releases. |
| `awaiting_owner` | Compare the pending body and Plan with the baseline and effective versions. |
| `verifying` | Examine the combined delivered revisions and proof. |
| `needs_work` | Read the findings; recover missing proof or plan corrective work. |
| `fulfilled` | Read the judgement and its supporting runs for this snapshot. |

An agreement state such as `accepted`, a Change phase such as `released` and a delivery state such as `fulfilled` answer different questions.

The working Director judges the actual combination. Cite each owner and contributor under the policy in effect when its Change was prepared. A newer Change cannot retroactively require older Changes to run a fulfillment stage. The new receiver must still establish its reviewed interaction with the retained releases. See [proof records](proof-records.md) for the evidence and recovery procedure.

## 6. Where each piece is reached

The [Delivery protocol](../proto/orrery/v1/delivery.proto) serves the daemon socket and public Connect API. `orrery.v1.Delivery.Get` and `Decide` return a `record`. For the MCP forms see [plan_get](engine-protocol.md#plan_get) and [plan_decide](engine-protocol.md#plan_decide).

```sh
orrery plan get --design resume-upload
orrery plan history --contract uploads-1234567/resume
orrery plan get --contract uploads-1234567/resume --version 2 --plan 4
orrery plan proof --change web-7654321/resume --requirement R1
orrery change get web-7654321/resume
orrery plan decide decision.json
```

`orrery plan decide decision.json` uses the current session. For owner decisions, use `orrery plan decide --url URL --device ID FILE|-` outside a session. Supply the id of an existing web or Android device registered to the owner’s login. This form calls the authenticated public API and refuses `--socket` and any nonempty `ORRERY_SESSION`, `TMUX` or `TMUX_PANE`. The session form refuses `quote` and `accepting`.

For reads use exactly one root: `design`, `contract` or `change`. A Change resolves to its real parent even after removal. Omit version, Plan and snapshot selectors for current work. A version alone selects its latest Plan; a Plan alone selects its agreement version. Supplying both requires a matching pair. Fetch a single Requirement to inspect accountability, contributions, proof and verdict. Use `contract_get` for agreement versions and `change_get` for local tasks, questions and execution evidence. Give models an index and retrieve detail by id before judging a claim.

Read the owner's two baselines separately. Request `plan_get` with `part: "ownerBody"` for the accepted text. For the accepted graph request `part: "plan"` with `plan` set to the summary’s `acceptedPlan`, omitting `version`. The graph can refer to a different agreement version from `ownerVersion`.

For the exact evidence a judge used, find the `judge` decision in `orrery plan history --contract ID`. Copy its `version`, `plan` and `snapshot` into `orrery plan proof --contract ID --version N --plan N --snapshot ID`. The snapshot selects the immutable judgement and citations as filed, even if fresh evidence has since arrived for the same releases. The same selector is available to `plan get`, `plan history`, `Delivery.Get` and `plan_get` (`snapshot`).

### Trace a claim to a run

`plan proof` shows Delivery’s evidence. `plan trace` and [proof_get](engine-protocol.md#proof_get) inspect the underlying proof records. An obligation states the **claim**, even if nothing ran. An attempt identifies the **run**; its observation says what actually happened. Follow links to see which decision used it for which consumer. A successful exit alone does not establish the claim.

Start with one index page. Substitute its snapshot and cursor to continue, or use its snapshot and a record id to inspect detail. Repeat the original scope, including any Requirement filter. Use `--link-id` for an exact edge and follow `supersedesIds` with `--record-id` for history. Use output keys from an observation only when you need the bytes.

```sh
orrery plan trace --contract archive --version 3 --plan 4 --requirement R1 --page-size 10
orrery plan trace --contract archive --version 3 --plan 4 --requirement R1 --page-size 10 --snapshot s1 --continuation c1
orrery plan trace --contract archive --version 3 --plan 4 --requirement R1 --snapshot s1 --record-id obs
orrery plan trace --contract archive --version 3 --plan 4 --requirement R1 --snapshot s1 --links obs --reverse
orrery plan trace --contract archive --version 3 --plan 4 --requirement R1 --snapshot s1 --observation-id obs --run run1 --kind artifact --name results.json
```

## 7. Combined verification

A Change release is evidence about one part. Verify the agreement against the **delivered combination**. If a claim requires a running build, check its revision and behavior at each required destination. Use `change_get` with the Change id and `part: "releases"` to read the paged step history. Match the attempt and revision, then inspect the check evidence and any failure reason. A queued update establishes only that an update was requested. When a destination returns, collect the missing observation before judging the claim. For each canonical Requirement inspect its claim, conclusion, accountable Change, contributors and runs. Each proof identifies the Change, task where applicable, Requirement, agreement version, Plan, revision, target, specification, phase, verdict and reason. Read `applicable` and `inapplicable_reason`: a historical green result can describe different code, a different check or the wrong target. Retain it for audit without counting it as current proof.

When the last Change ships, the controller sends a Design event requesting combined verification. **Only the current Design Director can judge the combined result.** Steering an individual Change gives no authority to judge the Design. The Director reads the delivery `snapshot` and records `judge` against that fingerprint and the expected versions. For each Requirement give `holds`, `fails` or `undetermined`, a reason and the supporting run ids. Cite at least one applicable run for `holds` or `fails`. Missing evidence can justify `undetermined` without a run. Never repeat a citation within one verdict. Check interactions between Changes, including after-release evidence. No count of releases or green tasks can substitute for that judgement. Only a judgement establishing the whole agreement on the current snapshot supports `fulfilled`. If the snapshot moves, reread the evidence and judge again.

Fresh applicable proof changes the snapshot and wakes verification again, even after a `needs_work` or `fulfilled` judgement. The earlier judgement remains available by snapshot. Red runs, obsolete revisions and unrelated captures do not request a new judgement.

For a failure, identify the unmet claim and route the correction back to planning. For uncertainty, obtain the missing observation. Preserve the shipped record and judge the corrected result on its own snapshot. Ask the owner only when the recovery itself needs their decision under section 5.

## 8. Stored rows and history

`designs` and `design_contracts` locate the agreement. `contract_versions` and `contract_states` keep its bodies and state transitions. `delivery_agreements` binds a Design to its agreement. `delivery_plans` keeps the graph per revision, `delivery_changes` its membership and `delivery_decisions` the actions with their actor, session, time, version, Plan, reason and any quote. `delivery_holds` stores current dependencies and the last notification. `delivery_attention` records the Design’s current outstanding work. Hold and composition events resolve the current Director when read. Delivery marks are per recipient and generation: continuing the Design delivers outstanding work to the new conversation even if its predecessor saw the event. A restart does not repeat a marked event to the same recipient or replay obsolete Plans. `delivery_proofs` records provenance and `delivery_judgments` keeps the cited runs, revisions and verdicts by snapshot. Follow the history back to the accepted baseline before assessing drift. A pending proposal has its own body, Plan and sequence; an answer cannot authorize a different proposal.

Older records may contain several contracts, draft edges, an implicit Design of one or an execution sharing its contract's id. Preserve those facts. When the Design read reports several historical agreements, select one with `--contract`. A missing owner version or accepted Plan means the corresponding authority was not recorded. A historical execution is no evidence of owner approval of a newly constructed agreement. Do not manufacture a baseline, merge old agreements or infer a combined judgement. The wire still calls the execution service `Epics`, the specification `EpicContract` and the ids returned by `Designs.Begin` `epics`. Those names and the `epics` store table identify Changes.
