# Durable state and reconciliation

[Delivery specification](../delivery.md) · Target behavior. See the [store reference](../reference.md#store) for the
current schema. This document specifies what must be recoverable; it does not prescribe SQL tables or a new runtime.

**If every model stops, the controller must still know what it owes, what happened, who is responsible and what can
make progress.** A history of activity alone cannot answer those questions. A desired state alone cannot tell the
owner why anyone believes the work is complete.

## Three views of one record

| View | Answers | Write authority |
|---|---|---|
| Specification | What result was agreed? Which revision, constraints, scope, destinations and actions are authorized? Is execution active, paused or withdrawn? | Owner and authorized commissioning decisions |
| Status | Who is responsible? What is running, ready, blocked or concluded? What changed since assessment? What decision or event is owed? | Controller facts and attributed decisions by the responsible role |
| Knowledge | What was observed, what did it establish, what was challenged and what remains uncertain? | Captures and attributed observations, findings and decisions |

Keep durable identities, relationships, authorized intent, work references, decisions and outstanding obligations in
controller PostgreSQL. Retain larger artifacts by durable reference with provenance and access controls. Branches,
worktrees and process IDs alone are insufficient identities for retained work. Keep the exact revisions and reachable
content needed to inspect or resume it. The current session transcript can supply detail; no transcript is the queue.

Use ordinary domain records and typed operations. Do not keep a second editable copy of progress in a Markdown file,
a prompt, a plan graph or a scheduler. Derive counts and summaries from their subjects. Make material changes visible
in chronological history with actor, time, subject, revision and cause. Keep prior decisions readable when superseded.
The same facts must serve the owner interface, a replacement Engineer and a future scheduler.

## What survives a handoff

| Subject | Intent and identity | Retained state and knowledge |
|---|---|---|
| Design | Stable identity, owner, agreed revision, constraints and bounded result | Director, amendments, decisions, outstanding questions, fulfillment assessment and relevant Releases |
| Blueprint | Expected behavior and representations at a Design revision | Links to contributing Changes; before, Candidate and delivered assessments with observations and gaps |
| Change | Design and Blueprint references, objective, base, authorization and target | One current Engineer, prior assignments of responsibility, decisions, retained work, Candidate, unresolved findings and next cause for progress |
| Assignment | Change, brief, interface or reference, scope and allowed work | Implementer, step and workspace references, base, partial work, commits, return, checks, observations and disposition by the Engineer |
| Candidate | Immutable assembled identity, base, exact inputs and constituent revisions | Demonstrations, targeted Observations, Reviews, differences from previous Candidates and what used this one |
| Review | [Pass allowance, scope and evidence](bounded-review.md), requested investigation, agreement revision, exact Candidate and independent reviewer | Challenges, findings, corrections, prior dispositions, remaining uncertainty and attributed conclusion |
| Release | Authorized Candidate, publication request, intended effects and destinations | Per-destination attempts, observed effects, outstanding uncertainty, resulting versions and post-publication observations |
| Observation and Finding | Subject, origin and attribution | [Evidence, limitations, references and later assessments](evidence.md#what-to-keep) |

A Blueprint expresses expectations. A Candidate identifies software. An Observation records history. None needs its own
controller trying to make it true. A Change commissioned through acceptance can be complete while the Design still
awaits publication. A contribution returned by an Implementer can be useful even when unfinished.

## Progress without a giant lifecycle

Keep the **target** separate from **permission to act**, the **current phase** and **conditions**. A target of Delivered
never grants publication authority by itself. Phase is a human summary, not the program counter of a workflow. A paused
Change can retain its implementation and Review. A blocked Assignment does not freeze unrelated Changes.

Illustrative read of a Change, assembled by Vada, never requested as a model return:

```text
Change C7 · Preserve conversations on reconnect
Agreement: Design D2 revision 7 · Blueprints B3 and B6
Target: Accepted                    Execution: active
Generation: 4                       Last assessed: 3
Engineer: E2                        Phase: reviewing
Candidate: K9                       Review: R5 (generation 3)

Condition                    Value     Subject       Source
Implementation available     True      K9            retained commit
Accepted                     False     K9, gen 3     R5: duplicate receipt on replay
Physical device exercised    Unknown   K9, gen 4     no device observation yet

Owed: E2 to assess the revised reconnect requirement and R5's finding.
```

Each condition names the fact or judgment, its subject and applicable generation, value (True, False or Unknown),
source, time, reason and supporting references where available. Unknown means unestablished, distinct from observed
failure. Show stale assessments as such. Never project an earlier True **or** False as a current decision. Conditions
are useful when they answer an actual question. No universal checklist of conditions or calculation of conformance
from passing checks.

### When intent or software changes

- Advance the specification generation for a substantive revision of that subject's intent. Record the exact upstream
  agreement it used. Status writes, progress messages and new observations do not themselves amend intent.
- An assessment names the generation it actually considered. An edit can leave the last assessment behind. Show the
  difference and the prior decision; only an assessment of the new subject can bring it current. A changed Design
  exposes the delta to the Director, who determines which Changes are affected.
- A different assembled revision creates a different Candidate even when intent is unchanged. Present the actual diff,
  changed inputs, previous findings and observations. Reassess affected behavior and interactions. Reuse justified
  observations, never transfer acceptance silently. Enforce the project's actual freshness and check requirements.
- An authorized decision must apply to the current subject, generation and responsibility. A late reply for a replaced
  Engineer or older Candidate can add valuable historical information. It cannot overwrite the successor, accept a new
  Candidate or release it. Return a useful explanation and a reference to the current state.

## Responsibility and wakes

Keep responsibility separate from process lifetime. A fresh Engineer needs a compact index: objective and agreement
revision, current base and Candidate, important decisions, outstanding Assignments and findings, retained work, last
attempt and why progress is possible now. Retrieve detail on demand. Reassignment transfers responsibility and
outstanding notifications without giving two Engineers authority over the same Change. Preserve the origin of each
contribution. The current [step tools](../engine-protocol.md#14-step-tools) list work by caller; an authorized successor
needs a durable Change index beyond that list.

A future scheduler should be able to distinguish these cases from the database alone:

| Situation | Controller action | Judgment |
|---|---|---|
| Commission authorized, no launch confirmed | Recover the request; check for an existing execution before dispatch | Commissioner decides the assignment and scope |
| Process disconnected | Reattach or recover retained work; absence alone does not prove failure | Responsible role chooses a new approach if needed |
| Contribution returned | Preserve result and work, deliver the outstanding notice | Engineer integrates, corrects, delegates or investigates |
| Waiting on a device | Record the resource needed and the party to notify; let independent work continue | Engineer chooses what the device must establish |
| Proposed commitments change during Review | Preserve both independent scope reports with their frozen subject. Reuse sealed work on recovery | Director resolves draft concerns. Adjudicate disputed corrections before dispatch |
| Review disputes conformance | Retain the finding on the exact Candidate and route it to the responsible party | Engineer addresses the defect; Director resolves agreement questions |
| Publication reply lost | Record the uncertainty and inspect destination state before repeating any effect | Shipper resolves remaining publication work under current authority |

A wait names a concrete reason, the event that can change it and the responsible recipient. Persist the wait and
account for events that arrived while it was being recorded. Examples include a returned Assignment, a response to a
question, a usage reset or a newly available host. Deliver actionable changes, not periodic reminders that the target
is still unmet. Multiple available results can be inspected together without waiting for an unrelated slow worker.
Recovery scans repair missed work; they do not repeatedly invoke an intelligence to rediscover an unchanged wait.

Commit each consequential decision with the work or notification it makes due. Use stable operation identities across
retries and recheck authority on execution. A retry must not create another Assignment, publish twice or lose a
completion. Acknowledge delivery separately from acting on the result. Recovery must distinguish **never started**,
**still running**, **effect confirmed** and **outcome unknown**. A local transaction cannot guarantee exactly-once
external effects. Preserve uncertainty rather than retrying a possibly completed publication blindly.

A pause prevents new discretionary execution. Withdrawal ends the mandate. Respect explicit stop requests; account
for in-flight work and observed side effects without silently undoing them. Do not turn a pause, cancellation, model
exit or resource limit into an acceptance decision.

## Released and Delivered

1. The Reviewer accepts an exact Candidate. That conclusion establishes neither authority to publish nor publication.
2. The Shipper verifies the applicable authorization and Review before acting. Record actual effects
   per destination. Partial rollout or uncertain publication remains visible. **Released** requires confirmation of
   the intended publication; a model saying `released` cannot supply a missing receipt. If the agreement requires
   publication, each Design is Released when [its own audience](shipping.md#what-a-design-owes) has the work.
3. The Director examines actual behavior across Releases against the current agreed Design. A missing observation is
   visible as such. A material gap keeps responsibility open. Ask the owner for a genuinely necessary decision or
   observation; never silently relax the agreement.
4. **Delivered** records the Director's fulfillment decision, agreement revision, delivered software, supporting
   evidence and known limitations. No unresolved obligation may be silently discarded. Close the commission and
   retire its pending execution and wakes together. Replayed events, restarts and later changes to a branch cannot
   authorize new work. Late facts can still be recorded against the historical subject.

For example, if a desktop rollout succeeds but the phone has not reconnected, record the publication and show phone
behavior as unknown. If physical reconnection is required, the Director waits for an observation. Once confirmed and
judged sufficient, record Delivered. A regression next month requires a new commission. There is no background
conformance loop, implicit renewal or automatic reopening of a Delivered Design.
