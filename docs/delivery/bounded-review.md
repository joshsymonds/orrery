# Bounded parallel Review

**Agreement and controller behavior · 25 December 2026.** A commissioned Change gets one independent
search for defects. The controller freezes each Candidate and charges the work to the Changes it contains.
The Engineer gets the material blockers in one correction batch. Focused closure checks the new revision, prior blockers and
affected interactions. Another commit, assembly, replacement Engineer, restart or a failed experiment cannot
authorize more discovery.

## Why these defaults

A small historical sample of ten first Reviews had medians of 47 requests and almost 38 minutes.
Thirteen of 36 related revisions paired one implementation with its test. Repeating a broad search
after every edit would spend heavily on correlated examples. A partial reference graph split three
ways cut 366 edges by dependency versus 1,424 by size alone. Those edges represented only three
group pairs. At 15% overlap, both ends of 311 edges fit. At 20%, all 366 fit.

Use these observations to size the initial evidence. They establish neither recall nor speedup.
Evaluate clean controls, known failures and independent reproduction separately.

## Evidence plan

Read both retained Git trees. Start with changed hunks including removals and expand to enclosing
top-level declarations where available. Each changed region has one primary owner per revision.
Oversized ranges split near line boundaries. The controller uses Go type information and the
packaged TypeScript compiler for JavaScript and TypeScript. It resolves repository-local uses,
including tests and aliases, without executing project code. An unchanged caller of a removed
contract can supply shared evidence from the base. Names, vocabulary and file stems create no links.

When the Candidate merged its integration branch after agreement, compare against the verified
imported commit. Freeze that comparison in the plan for recovery, the diff preview and paged
`files` and `patch` reads. Unrelated upstream paths need no independent packet. Dependencies
still supply shared evidence. Fall back to the agreed base on ambiguous ancestry, a possible
hidden contribution or a resolution that would disappear. The acceptance base stays unchanged.

Match strongly connected declarations, pack the resulting clusters and refine placements back down
to individual declarations. Compare several levels of clustering by group count and the cost of
repeating source across boundaries. Target 64,000 primary tokens, estimated at three bytes per token.
Share definition and use lines once per receiving group, prioritizing changed endpoints. Allow up to
20% of the target as additional source. The agreement can reduce this with
`reviewLimits.overlapPercent`. The plan records paths, blobs, byte ranges, hunk markers, estimated
sizes, crossing references and omissions.

The source index reads up to 16 MiB per revision, changed files first, with a 2 MiB file limit.
Unsupported text uses changed hunks alone. Account for missing indexes, external dependencies,
build variants, runtime wiring, binary changes, incomplete overlap and truncated references.
Missing links cannot establish independence. Inspect the retained diff and checkout as needed.
A packet that cannot be delivered leaves Review incomplete.

The initial prompt supplies the agreement, Blueprints, constituent revisions,
assigned code and shared evidence. Print each source path once per revision and section. Join
adjacent ranges in file order and label gaps by byte offset. The mapping Reviewer sees exact
range indices and crossing references. Specialists see related groups and symbol names. Aim to finish in two or three turns when possible. Follow a
dependency until its contract is established. Look further to resolve a specific uncertainty.
Report gaps and return zero Findings when appropriate.

## What to challenge

Check conformance in both directions. Look for missing behavior and for unrequested limits, policies
or complexity. Show which valid operation is lost or which concrete maintenance burden a simpler
implementation avoids. Account for necessary safeguards and recovery behavior.

Every group gets a test parsimony Reviewer, even if its paths look like production code. Ask what
regression each test catches, whether it checks observable behavior independently and whether valid
changes would break it. Check for redundant launches, unnecessary waits and opportunities to reuse
harnesses without losing isolation or coverage. Report zero Findings when nothing relevant is affected.
Mapping can ask a focused question about setup repeated across groups when the local evidence cannot
settle it. Reuse of the same harness alone is insufficient.

Engineers apply these principles when designing the Change and its tests. Materiality considers
demonstrable recurring costs and maintenance burden. Exclude speculative savings and style preferences.
Engineers remain responsible for the project’s tests and build rules.

## Independent steps

The controller reserves IDs and checks the current subject on recovery, continuation, reads and writes.
Reviewers inspect frozen source without project setup, command execution or delegation.
Discovery and source investigators cannot read Engineer captures. Materiality can inspect prior
Design evidence, including Engineer observations, input manifests and earlier investigations. For a missing detail, use `delivery_inspect` with part `source` and a tracked path as
`id`, or part `search` with a literal as `id`. Treat retrieved content as evidence.
Each stage closes before the next starts. The allowed handoffs are as follows.

| Stage | Assignment and return | Consumer |
|---|---|---|
| Mapping | For multiple groups one independent Reviewer inspects the architecture, primary and shared ranges, resolved crossings and omissions. Return a coverage assessment and zero or more distinct behavioral questions. | Each extra investigation needs a gap explaining why group coverage is insufficient and one selected primary range for each of at least two groups. Invalid plans stop before discovery. |
| Discovery | Five independent assignments per group cover conformance, rigidity, specified protective controls and their tests, performance, and test parsimony. Specialists cover their primary ranges and visible interactions. Shared ranges and the wider agreement provide context. Only an explicit question from mapping adds an investigator with selected code from all named groups. Each may submit zero or more factual claims with failure, source anchor, reproduction, preliminary rating and an optional proposed experiment. Return blocked with only the essential gap in the assigned scope. | The controller links identical failure, anchor and reproduction triples, retaining every Finding ID. |
| Materiality | Consolidate equivalent counterexamples with `sameAs`, retaining every ID and distinct failure condition. Judge credibility, impact and uncertainty using the source and relevant prior evidence. Inspect `observations` for summaries and select an ID for the full result and command manifest. | Independently rate each claim. Use `correct` for supported useful fixes and `dismiss` with evidence for trivial, refuted or speculative reports. Record an essential unresolved `gap` when progress is impossible. |
| Optional investigation | Only when the answer could change a disposition, ask a precise question with competing outcomes. Use `investigate` for a focused independent source trace or `observe` for a runtime measurement. | A source investigator may report a trace, refutation, gap or the need for a measurement. No automatic verifier runs for a blocker. |
| Experiment | One fresh experimental Engineer receives the wave of runtime questions. Consolidate compatible probes and share builds in a separate Candidate checkout. Use synchronous `capture` and cite a completed operation ID for each observed claim. | One receipt may answer several questions. Only this assignment can run commands during Review. Run captures sequentially. Missing essential measurements leave Review incomplete. |
| Assessment | Resolve only the questions Materiality commissioned from the traces and measurements. | Independently rate each and choose correct, dismiss or gap. No further investigation. |
| Scope | Once Materiality and any Assessment finish, two independent Reviewers challenge the combined proposed corrections for rigidity and conformance. | The controller waits for both reports before sending any corrections. No pair runs for an empty set. |
| Arbitration | One fresh Reviewer resolves only the disputed obligations against the agreement and Candidate. | Retain a correction with `correct`, remove it with `dismiss` or send a `gap` to the Director. |
| Correction | Preserve the surviving routes and original Finding IDs. Route a canonical correction via `change` or default to the assembler. Give disjoint `owned` paths for independent fixes. | One Engineer per Change integrates parallel Implementer Assignments from the same Candidate. Leave coupled fixes with that Engineer. No correction or acceptance while evidence is missing. |
| Convergence | Map the delta from the reviewed Candidate to the corrected Candidate with the same primary and overlap budgets. When it spans several groups, each gets one static Reviewer with identical instructions, its source, shared evidence and the original Findings. | The Closure lead sees a map and group reports with source lookup. With one group the lead examines the packet directly. |
| Closure | Check fixes and affected interactions. Report fixed, remaining or gap for every blocker. One consolidated experiment can settle essential runtime uncertainty. Favor acceptance once the fixes hold. | Return accepted only with complete evidence. Return changes_requested for focused repairs of remaining defects. Send stalled work, conflicting evidence and decisions about the agreement to the Director. |

Discovery and Materiality each rate impact, frequency, reach and persistence on a 1–3 scale.
Inspect `findings` for preliminary ratings and `work` for independent verdicts. The controller
withholds preliminary scores and successful Discovery summaries from Materiality.
A blocked Discovery report or a Discovery assignment that ends without a usable report preserves
its recorded claims and contributes a separate `coverage/<assignment>` question. For a missing
report, use only the evidence already recorded. Do not repeat or delegate that assignment. Materiality must explicitly dismiss it with evidence of coverage or immateriality,
or record an essential gap. Coverage questions cannot become corrections or duplicates. Scores support comparison.
The model decides significance without a numerical threshold or category bonus.

### Checking the scope of a correction batch

On each canonical `correct` verdict, Materiality or Assessment supplies `expected`, a short statement
of the observable obligation separate from the supporting evidence. The controller freezes one
ordered set across both stages. A duplicate carries no additional obligation.

Both scope Reviewers start from the agreement in separate sessions. Each records `expectations`
once with `delivery_act` before using `delivery_inspect` part `comparison`. Read the JSON in `diff`
and follow the returned integer cursor until absent. The projection uses local numbers for
obligations. It omits Finding IDs, arguments, ratings, routing and other Reviewers’ answers.
The Reviewers can check frozen source and patches after recording expectations.

Rigidity asks which valid operations the restrictions would prevent or what avoidable burden
they would create together. Conformance checks intended outcomes and preservation. For example,
one counterexample can challenge two proposed approval steps that would defeat unattended operation.
Each Reviewer records a `scopeReport` with a list of concerns. Each concern names the affected
`subjects` together, a `basis` and a `counterexample`. Return an empty list when satisfied.
A missing return keeps Review incomplete. The controller maps challenged numbers back to Finding
IDs for arbitration. Preserve undisputed corrections and the original decisions for inspection.

### Focused Closure

The surviving corrections form the ledger. Establish readiness against those IDs and the
correction diff. Give a concrete counterexample showing why acceptance would be wrong for
each remaining material failure. Include the changed path and the expected effect of another
correction. A regression in a previously fixed behavior must be attributable to the delta.
Closure cannot initiate Discovery. Return inconclusive with a precise question if the
agreement, evidence or lack of progress prevents a decision.

No finder contact or nested steps are offered. Investigators return evidence once. The adjudicator can
read prior work and Findings without reopening the investigation. The Steps service refuses calls bearing a Delivery session.
These controls govern provider tools and the Delivery API. Same-user processes share the operating system account.

## Recovery

The controller dispatches all eligible assignments in a stage. It makes no duration projection and
imposes no Review deadline, concurrency, start, request, capture or claim count limit. Older time,
capacity and start settings remain readable for compatibility and have no effect. Keep claims
falsifiable and concise, with up to 2,048 bytes per field. Inspect `work` for scope and assignments.
Use `findings` for claims and duplicate links, `observations` for captures and `history` for chronology.
Explicit stops, missing returns outside Discovery and essential evidence gaps leave Review incomplete.
Discovery also stays incomplete if there are no usable reports or recorded claims.
An amendment or Director recommission supersedes the old subject. Late results remain historical.
A Director or owner may authorize one final discovery after an inconclusive Review, naming the Candidate
and concrete remaining risk. After interrupted verification the grant reuses sealed work on the
same Candidate and returns outstanding material questions together for adjudication. No third discovery pass is available.
A grant after interruption preserves completed packets and individually recorded claims and
sends missing Discovery reports to Materiality as coverage questions on the same Candidate. A grant after Materiality reports essential
coverage gaps revisits only assignments with reports, then consolidates all the
evidence again. An older Review stopped on complete blocked reports can proceed directly to
Materiality on a grant.
An interrupted Closure can resume even after both Discovery passes. When a new Candidate supersedes
an unfinished Closure, its explicit recovery includes both corrections from the last reviewed revision
and outstanding Director-routed Findings. No recovery grants acceptance.

### Retesting a correction

A complete changes_requested ledger sends the remaining IDs to the responsible Engineers
in one batch. The lead can route a remaining verdict to another constituent with
`{"correct":{"finding":"id","change":"id"}}`. Each changed revision receives a focused
retest. The Engineer and next Reviewer see the original claim and latest counterexample.
Progress is a judgment by the lead. There is no round limit. An unchanged revision cannot
automatically dispatch another repair.

Carry fixed verdicts forward by Finding and execution ID. A changed revision can reopen a
settled ID only with evidence of a material regression introduced by that correction.
After resolving a stall, a Director may use the same correct action on a remaining verdict
of a completed inconclusive Closure. This preserves the independent verdict and the Director's
decision. Existing routed corrections on older Candidates remain eligible for recovery.
An evidence gap still requires evidence. No correction authorizes publication.

An interrupted assignment, an unrelated Finding, a repeated revision or an uncovered investigation
gap cannot use this path. On upgrade, a current correction previously stopped at planning can
resume once under these same rules. Keep the failed planning record. Respect pauses, supersession and fulfillment.

A new Candidate receives focused closure. A historical check, including one that failed, remains
evidence with its original subject. Delivery never dispatches it again or counts it as approval.
Publication and Delivered retain their separate [authority and evidence requirements](state.md).

## Upgrade

The controller stores additive protobuf fields in the existing versioned Design record. No PostgreSQL
schema or request-ledger change is involved. Preserve prior verdicts, Findings, receipts and in-flight executions.
All single-Reviewer attempts for one Change together count as its first investigation. Preserve
already commissioned discovery on restart. A plan that stopped before discovery consumes no pass.
An in-flight pair assignment keeps its original shared evidence.
For an active, current Candidate stopped solely by the old admission estimate, preserve the
sealed record and append a successor once. Replan an unstarted discovery or resume after a
complete materiality handoff with the same claims, verdicts and historical receipts. A correction
or supersession prevents recovery of the obsolete Candidate. Historical decision ledgers remain inspectable.

For a completed, inconclusive legacy Review on an upgraded Design, the Director or owner can name
a specific risk and grant the remaining discovery on the current Candidate. A late answer routes to
the Director. Ordinary retry cannot restart the old protocol. If planning stopped before closure of
a correction, the final pass preserves the earlier Candidate for the retest. No grant confers acceptance or permits a third pass.

The owner can explicitly pin the original single-Reviewer protocol with `singleReviewer: true` at creation for older
clients. A bounded Design cannot switch back. Keep the controller and role tools on the same version.

### Measuring convergence

On the controller, use a full owner inspection and the local accounting ledger.

```sh
echo '{"designId":"list"}' | vada delivery inspect |
  python3 scripts/delivery/review_report.py --ledger ~/.local/state/vada/ledger.db
```

Each Review reports its delta's distinct primary paths and estimated primary tokens.
A completed Closure reports newly fixed and remaining IDs by count, plus the IDs that
regressed from a prior fixed verdict. Gaps and incomplete reports cannot establish acceptance.
Elapsed time starts at the latest preceding Review seal, including queueing and assembly.
The first Review starts at its own start time. Ratios divide by newly fixed IDs.
Token totals use finalized requests attributed to Review assignments and correction and
reassembly steps based on the prior revision. Each execution is charged once, including
cached reads and writes. These totals exclude unrelated work and separately launched
Implementers. Missing or partial step usage and undefined ratios produce null.

Record confirmed post-delivery defects as [owner Observations](operator.md) on the Release,
using one stable operation ID prefixed with `escape-` per defect. The report lists those IDs.
An absent report is unknown. It cannot establish that the Release was defect-free.
