# The contract stage

The contract stage runs through Orrery's own tools, records and rules, so any conversation can run it with no plugin. Call design_guide before the stage and follow these rules. A refusal names the rule it enforces.

## The idea

A design records what the owner asked for, its idea. design_create takes it as idea, with the RFC 3339 times of the owner's messages it came from as messages.

- Write the idea in your own judgement, in your own words, as you judge what the owner asked for. Never copy it from the first prompt by rule.
- When the owner's ask changes, revise the idea with design_idea. It replaces the idea, its messages and its time, and the design's log records the write.
- A blank idea is refused.

## Research

- design_research asks one question about a repository at a revision, for a design. A read-only scout answers it. Use it for questions about code.
- A revision you name is read as you name it. With no revision, the scout reads the commit checked out where the design's working conversation works, when that is a checkout of the repository, and otherwise HEAD of the repository's checkout on the design's host. Either way it reads a temporary worktree at that commit, so your later edits and branch switches do not change what it reads. The step's revision names the commit it read, and its report says where that commit came from and how far it is behind origin's default branch. Weigh a report by how current its commit is.
- design_reproduce runs a command in a repository at a revision, for a design, through a read-only test runner step. Use it to show what a command does at a commit.
- design_stage reads a design's stage, by part. The owner wants prompts and context kept small (2026-12-11: "Keeping prompts and context sizes small, with querying tools if the model wants to dig in further"), so read the summary first and then only the parts your next action needs.
  - With no part it gives a one-screen summary: the steps, the running ones first and then the newest, each as one line with its id, kind and status, a pass's verdict and whether it counted, the size of its report and its subject; each contract and draft with its counted passes, the newest of each kind with its verdict and its counts; the open ledger items and the unanswered questions, each as its id and one line; and each part with its item count and size. A list that does not fit ends with a line that counts what it left out and names the read that lists it.
  - part steps, passes, ledger, questions, approaches, log and delegations each list one line per item, 50 from offset by default. open narrows steps to the running steps, ledger to the open items and questions to the unanswered questions.
  - part report with step reads one step's report as text: a research step's answer, a reproduction's output. part step with step reads the step's record, and for a steelman pass its whole return: its verdict, strongest case and alternative, findings, ledger words and concerns.
  - part item with item reads one ledger item whole, part question with question one question whole, part approach, line or delegation with seq one approach, log line or delegation whole, and part choice the chosen approach.
  - A report, a record or an item longer than a page, 8000 runes by default, ends with a line that names the offset that continues it.

## Questions

- design_ask stores a question on a design, about a contract or about none. Give its text, its options, and a recommendation that is one of the options. Give each option a description, as choices with a label and a description, and give the recommendation's reason. Name the contract rows the question concerns, each by its contract and row. Give finding as the id of the ledger item the question is raised for, or leave it empty for a question about no finding; any other id is refused. At least one option is required. The question stays unanswered until design_answer answers it.
- design_answer answers a question. Its maker says where the answer came from, and the maker carries the evidence its kind needs:
  - owner_serve: the owner answered through serve. The caller resolves to no session, and the answer is all it needs.
  - owner_conversation: the owner answered in the conversation. The caller resolves to a session, and the maker quotes the owner's words.
  - conversation: the conversation decides for the owner. The caller resolves to a session, and the maker gives its reason and the delegation it rests on when there is one.
- accept: true answers with the question's recommendation and takes no answer text. Otherwise the answer's words are required. A question already answered is refused.
- The owner may say something in an open question's thread that is not an answer. The thread line reaches the conversation, and the question stays open.
- design_reply replies in that thread, with words, as the conversation. The reply does not settle the question, and a settled question is refused.
- To settle a question from a thread line, call design_answer as owner_conversation: quote the owner's words, give the answer or accept, and give line as the seq of the owner's said line. The line must be a said line of that question; any other line is refused.

## Drafts and contracts

- contract_draft stores a draft of a contract under an id, in the design named by design when one is given. A draft has no versions and is not a contract until contract_propose proposes it under the same id.
- contract_propose stores the contract in the file at path as version 1, in state proposed. contract_revise stores the file at path as a new version of a stored contract, by id. Both read the file in the shape contract_propose reads: one JSON object in protobuf JSON field names, with an optional decisions array.
- Before you propose a contract, read the principles its repository states for itself: its CLAUDE.md, AGENTS.md or CONTRIBUTING.md, whichever states what every change to the repository is judged against. Check the draft against each one. Where the draft departs from a principle, change the draft, or put the departure to the owner as a decision of the contract, a D row. A steelman pass reads the contract's decisions, open and answered, each answered one with its answer and who gave it, and a departure with no decision recorded for it is a finding.
- contract_revise revises a proposed contract only. Before Begin, contract_set_aside removes an unstarted proposal from consideration; it can be proposed again by contract_reopen. After Begin, use plan_decide instead of editing the staged contract.

## Blueprints in the agreement

Owner (2026-12-19) “the visual stuff IS what we intend to deliver. The contract is only useful to the extent it elucidates what the blueprints mean.” Start with what the owner sees and tries. A transcript, timed interaction or measured curve can be as binding as a drawing. Preserve layout, type, movement and behavior throughout the agreed scope. A promise lost in translation is a defect even with green tests.

For HTML and SVG, also pin a raster capture of each binding state. Source text alone cannot show rendering. Open the private image file at the returned path when using the CLI.

1. Explore the hand-authored originals with the owner. Identify each repository-relative file and its full lowercase Git commit in the agreement repository. Inspect that pinned commit, including linked assets and relevant states. For a local package use `orrery blueprint check-package FILE [REPO]` with the repository to check pins. To inspect a file before proposal, use `orrery blueprint extract FILE REPO ID INDEX OUTPUT` to a fresh destination, then view it. For text, read the Git blob at COMMIT:PATH. Treat imports as data. Never run them or silently use a moving checkout. Have the author commit missing or edited material before pinning it. Keep bulk media outside the agreement and prompts.
2. Use design_research at that revision for facts. For a missing comparison commission a bounded step_start in an authorized workspace, for example “Draw the same narrow player with a persistent peak and with a fading peak. Keep type and scale fixed. Return both views, assumptions and tradeoffs.” Inspect step_result after step_end. Keep alternatives separate until chosen. For measurements commission an investigation of input, clock, device and uncertainty. Use design_reproduce with a reviewed project command at a named revision and inspect design_stage part report. A synthetic trace proves only response to that input.
3. Show the two actual views together. Check previous decisions before asking about taste, scope or a departure. For example, use design_ask with “After a burst, should the red peak stay visible until reset? Only the meter waits.” Offer “Hold until reset” (easy to compare, obscures later lower peaks) and “Fade with the level” (keeps motion clear, loses the last peak). Both can change before release. Recommend holding for comparison and explain why. Record the answer and attribution with design_answer, say what now changes and attach the clarification to the chosen view.

### Blueprint file example

Merge this complete blueprints field into the EpicContract JSON at path. Replace the sample pins with real ones. Here R1 measures the drawn layout and type, R2 compares the recorded peak sequence with the displayed frames, and R3 covers the owner's own trial. Give each a corresponding measurable Requirement and independent evidence. Binding and illustrative scope live in the clarifications.

```json
{
  "blueprints": [{
    "id": "meter", "revision": 2, "title": "Narrow player",
    "references": [
      {"path": "design/player.png", "commit": "0123456789abcdef0123456789abcdef01234567"},
      {"path": "design/burst.json", "commit": "0123456789abcdef0123456789abcdef01234567"}
    ],
    "clarifications": [
      "Binding at the pictured width — match the scale, type and red peak. The owner chose hold until reset.",
      "The track name and cover art are illustrative. Vary their content while keeping their footprint."
    ],
    "scenarios": [
      {"id": "idle", "stimulus": "Open the narrow player while paused.",
       "expected": "Type and scale match player.png. The entire scale remains visible.", "requirements": ["R1"]},
      {"id": "burst", "stimulus": "Play the burst sequence, then reset.",
       "expected": "Red stays at the highest sample until reset, then clears.",
       "simulated": "Inject burst.json samples in place of the microphone.", "requirements": ["R2"]},
      {"id": "glance", "stimulus": "Owner tries the released player during playback.",
       "expected": "Owner can tell the held peak from the live level at a glance.",
       "ownerJudgment": true, "requirements": ["R3"]},
      {"id": "latency", "open": "Real microphone delay awaits a device measurement."}
    ]
  }]
}
```

- Use contract_draft with design, id, path and words. Read contract_get with id and newest true. Run design_steelman on the draft to find anything the translation misses. Resolve findings, then contract_propose the complete chosen file under the same id and design. Before Begin use contract_revise with id, path and words for a changed proposal. Keep stable ids, advance the positive Blueprint revision for changes, preserve earlier pins and record who decided what and why. Replace the Plan for the revised agreement. Each Change covers only its assigned Requirements.
- Show the exact pinned views, interactions, revisions, clarifications, simulations, exclusions, open areas and owner observations alongside the exact agreement version and Plan revision. State what ships first. Confirm that package together. A changed package needs fresh confirmation before Begin.
- Read plan_get part index, then {"contract":"player","part":"blueprint","key":"meter"} for the effective pins and scenario progress. Use part ownerBlueprint with the same key for the owner's baseline. Use version for an earlier agreement, or the authorized version and plan for a Change. Blueprint revision and agreement version are independent.
- Fetch the actual first file with plan_get {"contract":"player","version":3,"plan":5,"part":"reference","key":"meter","reference":0}. Copy the real agreement and Plan numbers for the view under review. The reference index is zero-based in that Blueprint's references array. For an owner pin select ownerVersion and omit plan. Inspect the returned content before relying on it. Compare intervening decisions and pendingBody before revising. After Begin use plan_decide under the authority below.
- Report definition and verification separately. An open scenario earns no credit. Other agreed work can ship. To close latency, attach the real measurement and define the stimulus, expected response and accountable Requirement in a new revision. Preserve prior decisions and evidence when reopening. For each defined scenario inspect part requirement for every mapped id. Applicable and historical counts describe runs. Only a recorded verdict states the judgment. Check actual integrated outputs via proof_get against the originals. Where ownerJudgment is true, obtain the owner's separate observation of the delivered result. Show the combined captures and named scenarios together. Use plan_decide action ask with the current verifying snapshot, a reason and no edits. After authenticated owner acceptance, confirm ownerObserved on this combination and judge current proof. An unrelated proof refresh alone does not require a new observation. Neither Begin nor a machine can supply it.
- Accept imperceptible variation consistent with the promise. If improvements stall, compare cost, feasibility and impact, record why a remaining difference is insignificant or show a material limitation and alternatives to the owner. Never adjust a pin to make the build pass.

## Director authority and delivery

Owner (2026-12-11) wants model judgment, parallel work after interfaces and small prompts. Use proof_get with design and context=index. Keep the snapshot and selector on continuation. Follow claims, comparisons, dependencies, gates, coverage, observations, history, applicability and invalidation. Inspect recordId for each relevant task version and primary or additional slot. Owner (2026-12-13) asks “Can we do something about integration gates moving faster?” The relayed priority is red, green and combined regression safety. Ask for the least costly sufficient evidence, accounting for failures, retries, changed inputs, independent controls and fresh runs.

For new work: one Design, one agreement with canonical Requirements, one Plan at a time. Propose the agreement, then save the Plan before asking the owner to begin. Keep the owner's summary short and picture-first. Show the result, acceptance criteria, real decisions, what each Change ships, which Changes can run together and why any must wait. Initial acceptance belongs to the owner. Show the exact pair for direct or conversational acceptance. Never manufacture assent, infer it from an event or create an execution outside the Plan.

- Use plan_get with exactly one of design, contract or change. Read part index for keys. With part requirement and key R2, read the exact claim, contribution and evidence; part change takes the Change id, part decision its 1-based number. For full details read part body, plan, ownerBody, pendingBody or pendingPlan. Follow offsets. Read part ownerBody separately. For the accepted Plan read part plan with plan set to acceptedPlan and no version. Never pair ownerVersion with acceptedPlan: the owner may have accepted a later Plan without accepting intervening agreement edits. When replacing a Plan, retain each unchanged Change by id alone, e.g. {"id":"repo/ui"}. Give full specifications for new or changed work. Omit removed ids. To inspect a past judgment, read part decision, then use its snapshot, version and plan with the desired requirement key. Omit snapshot to read live proof.
- Use plan_decide with contract, version, plan (0 for the first) and pendingSeq from that read plus action and reason. Session determines authority. After a conflict reread first. Action plan saves a complete proposed graph, independently of the agreement version. Include changes with stable id, title, repository, host, base, target, optional workflow, reason, owns, contributes and after edges {change, reason}. The controller pins a Git revision such as main to its full commit before review. Each specification is a contract-body JSON string matching that Change, with its own deliverable and evidence for exactly the assigned canonical IDs. Every Requirement has one owning Change and may have contributors. Keep shipped history; give corrective work a fresh id.
- Commission one responsible Engineer by default. Put `assignment` in the Change specification only. Give `writer` (eligible profile), `writerReason` (fit and cost), `files` (owned paths), `testChanges` (owned tests open for editing), `gate` (command gate) and optionally `candidate` (existing full commit descended from the pinned base). For new work you may omit files and name the tests the Engineer may edit in testChanges. The Engineer declares discovered edits with reasons. List files for offered work. Use the Change's evidence items directly. For supporting controls or measurements add `additionalEvidence` to the assignment. These items follow the Requirements' own items and must be demonstrable before release. The controller keeps all Done gates and test comparisons. Describe the outcome in intent and approach. The Engineer investigates, establishes interfaces, captures a failing example, delegates independent work, assembles and corrects it. If a separate planning judgment is needed, leave assignment out and explain the gap. Never represent a reconstructed comparison as an earlier development run.
- The owner wants “Creating epics in parallel with interfaces and structures first, and then everything fanning out afterwards” (2026-12-11). Make independent releases Changes. Build shared interfaces first; wait only on behavior the later Change actually needs. No waits for convenience, file overlap, merge conflicts or real data. Apply the same judgment inside each Change's task graph.
- Owner (2026-12-12): “the Director and Orchestrator should have latitude to use their intelligence properly to accept, reject, or overall change the contract.” After begin, with pendingSeq zero, accept or reject implementation proposals and resolve routine fixes yourself. These decisions are attributed to you, never the owner. Use plan for an execution change or revise with a complete body JSON string and proposed graph to apply an equivalent agreement revision. Record the before and after, evidence, cumulative effect since the last owner baseline and why you judged it preserves the result. Never change an owner decision or weaken verification to match the build.
- Involve the owner only if “the acceptance criteria or the contract itself are meaningfully changed or threatened” or implementation “would go wildly out of scope” (2026-12-12). Judge consequences, not field names. Use ask with the exact proposal, which stays pending. When the threat itself needs a decision before a replacement is known, ask with reason alone to preserve the existing scope. Put the accepted result beside the proposal, explain what waits, what accepting or rejecting does, cost and reversibility, then recommend and say why. Only an actual owner answer settles it with accept or reject, using pendingSeq without substituting a new proposal. Report what happens next in one line.
- Judge the combined result at the released revisions, including interactions across Changes. Read every exact claim and its evidence; a set of shipments alone proves nothing. As the Design's working Director, use plan_decide action judge with the current snapshot and verdicts [{requirement, verdict, reason, runs}] for all Requirements. Cite applicable run IDs for holds or fails. Inapplicable runs are history only. Use undetermined when evidence cannot settle a claim. Gather missing proof or plan corrective work and judge the new result again.

## Changes and dependencies

Each Change ships one coherent, independently deliverable and verifiable outcome of any size. Challenge gratuitous fragmentation. No line, task or file count decides the boundary. Internal parallelism is not a reason to split a contract.

On the first Plan and every replan, especially when a prerequisite changes, check inside each Change. If evaluation broke, could the owner still use, verify and undo the result? Lead each new Change reason with what first safe use requires. Include safeguards, evidence needed before use and capture tied to the original attempt when it cannot be recovered. If independent reporting would delay use, consider a parallel Change against the shared interface. Explain any need for one release. Preserve all claims and proof. Marking evidence afterRelease defers the check. Review its implementation before its own Change ships.

- In the Plan, identify the interfaces the Changes share and who defines and uses them. Ship a shared interface first when it is independently useful and verifiable. Within a Change build shared interfaces and structures first, then tasks in parallel except for actual dependencies.
- A draft never starts work. Independent Changes start together; a held Change waits for its predecessors to ship. The steelman checks each edge: a wait without a behavioral reason is a finding. Remove a needless edge by replacing the Plan with the corrected graph.
- The Director or Orchestrator changes an unshipped Requirement's proof with plan_decide revise: supply the effective agreement body and a proposed Plan with the updated Change specification. A graph edit alone cannot rewrite authorized proof. Keep the assigned IDs and execution settings; use a new Change for replacement work. A planner question about proof goes to the Director: examine the proposed capture and the owner's baseline, decide, then answer the planner under the effective specification. Escalate a meaningful threat through ask.

## Approaches and choices

- design_approach stores an approach the design weighs: its name, its shape, its cost, what it wins and what it loses, what would make you reconsider it, the research steps it rests on, and whether you recommend it, with your reason. It returns the approach with its seq.
- design_choose stores the approach the owner chose, by that seq, with the owner's words and a maker, as design_answer's makers are.
- design_delegate stores the owner's delegation of kinds of decision on the design to the conversation, with the owner's message whole. A later decision with maker conversation gives the delegation it rests on when there is one.

## Rows

A contract can be written one row at a time instead of as a whole file.

- contract_row writes one row of a contract: a numbered row such as F1, R2, P1, A1 or D1, or a section by its field name, such as title or intent. value is the row's new value in protobuf JSON, as contract_propose's file holds it: an F, R or P row is the element with that id, an A, N, L or S row is the element at that position, counted from 1, and a D row is the decision with that id. remove removes the row instead, and removing a positional row moves the rows after it down one place. depends names a row the written row depends on. Each write carries the owner's words and a maker.
  - A contract no one holds yet is a draft, and the row is written into the draft, in the design named by design.
  - A proposed contract's rows go into its working copy, beside its newest version. The proposed version does not change until the working copy is proposed.
- contract_keep keeps an addition, an A row, that the contract's newest version or its working copy holds.
- contract_strike strikes an addition from the working copy, with each row whose newest write depends on it. It returns the rows it removed.
- contract_propose_working proposes what the rows built: a draft becomes version 1 of a new contract in the draft's design, and a proposed contract's working copy becomes its next version, after which the working copy is gone. Both run the checks of contract_propose and contract_revise.

Rows write a proposed contract or a draft only, and keeps and strikes a proposed contract only: a draft is proposed first, with contract_propose_working. A refusal names the state it found and the call that makes the contract proposed. After the owner's Continue, a proposal or draft into the design by the session Continue replaced is refused too.

## The working conversation and Continue

A design has one working conversation at a time: the conversation that created it, or, for a contract in no design, the conversation that proposed it. Only the working conversation writes the design and its contracts: approaches, choices, delegations, rows, keeps, strikes, revisions and proposals of a working copy.

The owner can continue a design's stage in a new session, from serve. Continue starts that session in the working conversation's directory, with a prompt that names the design, its title, the conversation it continues and how to read its log, and makes the new session the working conversation. From then on the new session writes the design and its contracts, and the session it replaced is refused, with a refusal that names the new working conversation. A conversation that Continue replaced has handed the design on: tell the owner, and leave the writing to the new session.

## The steelman

design_steelman runs one steelman pass on one contract or draft of a design, named by contract. Passes have no budget: each call runs a pass. Discovery and closure are decided per contract: a pass counts for the agreement it tests.

- With no counted discovery, or with fresh, the pass is the discovery pass on the contract's packet: the contract at its newest version, or the draft, with its open decisions; then its decisions already answered, each with its answer and who gave it. It can inspect the proposed Plan with plan_get. Its findings join the ledger open, beside the findings of any earlier discovery.
- Otherwise the pass is the closure pass on the packet: the frozen ledger's items that name the contract or none, and a delta. The delta is required: what the revision changed since the last pass.

A pass counts when its step ends with a return whose verdict is not BLOCKED. A BLOCKED return, or a step that ends with no return, does not count. Run the pass again. Ids do not change once their pass returns.

A closure freezes the items that joined before it. A closure's frozen ledger holds the items that name its contract or none, and freezes only those. An item that a later discovery adds stays open until a later closure judges it.

No pass starts while another pass of the same contract is still running; design_stage shows it: its summary lists the running steps first, and part steps with open lists every one. If proceeding without a further pass, design_stage lists open items and reads each whole with part item; after closure design_dispose settles each open item as revised_after_closure or accepted_as_risk. Revise the agreement and Plan before presenting them to the owner.

The packet names every repository the design's contracts and drafts are based in, with the checkout the pass reads. Check the Plan for additional repositories and the proof required across them.

## Dispositions

The ledger holds the findings of the counted discovery return, then the concerns of the counted closure return. Each item's disposition is open until design_dispose stores one for it, made by a maker as design_answer's makers are.

Before the freeze, design_dispose takes:

- adopted;
- rejected, with a reason;
- deferred, with a boundary the item is deferred to;
- open.

The ledger freezes at closure: once a closure step exists. After the freeze, design_dispose takes only:

- revised_after_closure, with a reason, for an item that is open;
- accepted_as_risk, with a reason, for an item that is open.

Any other disposition is refused, and so is an item that already has one after the freeze.

design_dispose takes revised with any disposition, before or after the freeze: the note of what was revised in the drafts for the item. It is optional, and it is stored with the disposition.

## Begin the agreement and Plan

Only the owner can authorize the exact agreement version and Plan revision. Show them together, including the effects of the first releases and any open risks. After an explicit owner instruction in the working conversation, the Director can use plan_decide action begin with ownerWords set to the full delivered owner message. Read the current pair first. The owner message must postdate the proposal and still authorize the exact pair. Check subsequent messages for changes or withdrawal. Never infer assent from discussion, events, or a recommendation. Orrery checks the message against the registered device inbox. Never supply accepting through plan_decide. The owner may also begin directly through the public API.

Acceptance queues preparation. If a response is lost, read plan_get first. Never repeat an accepted Begin. On preparation_failed inspect the reported cause, correct it and use retry_start or replace the Plan. Preserve the owner baseline.

Resolve unanswered contract decisions first. Use design_stage to check what is still open. The refusal lists everything open together, each with the tool that settles it:

- No counted discovery means no counted discovery pass read it. A pass still running or BLOCKED does not count; a pass stored before passes counted per contract counts for every contract it read. When there is no counted discovery, design_steelman runs the discovery pass.
- For an open ledger item about the agreement or Design, design_dispose stores its disposition.
- For an unanswered stage question, design_answer answers it.

The owner accepts past what is open by naming the ids in accepting on the authenticated Begin request: exactly the open item ids, questions as Q<n>, and discovery if missing. Only the owner names them. Each named item is recorded accepted_as_risk, each named question closed_by_accept and missing discovery recorded on the agreement. design_stage and the contract's record show what was accepted open. A refused accept, for any reason, records nothing. Read the current pair again before presenting a changed proposal.

## Working the failure ledger

The failure ledger records gate failures a Change did not cause, each as open, fixing, closed or set_aside. A Director works the ledger on the owner's delegation. No work starts from an item by itself.

- failure_list reads the items, most recently changed first, and takes repository to read one repository's items, open to read only open items, and search to read only the items whose package, test, file, sign, kind or description holds its text. failure_get reads one item with its occurrences, oldest first.
- Check for a live Change covering the item before proposing work. When a separate outcome is needed, use the ordinary Design, agreement and Plan process above.
- Once the Change exists, use failure_set with state fixing, the fixing Change id in the epic field, words and maker. Only fixing names a Change.
- On release, mark the item closed with failure_set. If the Change closes as superseded or abandoned, mark the item open again.

- Set an item aside only on the owner's word. failure_set refuses set_aside unless its maker is owner_conversation, with quote holding the owner's words, or conversation, with reason and with the design and delegation it rests on, where that delegation is one the design holds, stored by design_delegate. Without the owner's word, leave the item as it is and tell the owner.
- When a failure the ledger already holds recurs, the engine reopens a closed item by itself, and an item that is fixing or set aside stays as it was. failure_set answers the item as moved, with its state, words, fixing Change and maker.

## The contract's sections

A contract renders its sections in this order, its checks last:

1. The title and its Approved line.
2. What you asked for. Any Blueprints follow with pinned references, clarifications and scenarios.
3. What could go wrong, and how much we care: each failure with how bad it is and what we do, then the level of care.
4. Things you did not ask for: each addition, or None.
5. What will be true when done: each requirement with how we'll know it.
6. What I'm assuming: each premise with what happens if it is wrong.
7. What we won't do.
8. How, and why not the other ways: the approach, then each alternative with why not and when to reconsider.
9. What leaves this machine or can't be undone: each release step with its target and undo, then what follows.
10. Decisions I need from you: each open decision with its recommendation and reason, or None.
11. Checks the machines run: the checks, one per line.

When the owner requires remote-only verification, include `placement: remote-only` on its own line in checks for each affected Change. This excludes the requesting host for gates, captures, reproductions and step commands. Configured deployment targets stay unchanged. For a Change already executing, record that restriction with a change_answer note whose id is `placement-remote-only` and whose text cites the owner's instruction. Prose alone does not constrain placement.

## The Quality Bar

The checks carry the Quality Bar, which is fixed for every Change. You do not write it: the engine writes its line into every contract's checks, verbatim, as the bar itself asks. A checks text without the line gets it as its last line, and a copy that is not verbatim is replaced. Never elicit the bar, strengthen it, or make it a per-project preference.

### The line the engine writes into every contract's checks

Quality Bar: Failing, low-quality, or bad code is unacceptable, but failure to meet a mythic platonic ideal of code or cover literally every imaginable edge case is NOT itself a defect. This bar is FIXED for every epic; write it verbatim — never elicit it, strengthen it, or make it a per-project preference. A defect is exactly one of: a Requirement's named evidence not met; a Must Not Ship entry present; a change outside the task's owned files; a change the contract did not ask for; a violation of the implementer contract's mechanical floor (a suppressed check, a weakened or tautological test, dead code, an unhandled error); an assertion its declared gate finds does not hold; or a security or data-loss failure with a reachable precondition that the change itself introduces. Everything else the orchestrator or a reviewer notices is an observation — it may be recorded in the Decision Log and the report; it never becomes work during the run. The craftsmanship asked of the implementer is one line: simple, foundational, secure; match the surrounding code.
