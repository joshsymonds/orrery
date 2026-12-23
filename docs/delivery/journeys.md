# Backend acceptance journeys

Proposed executable examples for the [v1 delivery specification](../delivery.md). These are scenarios to make fail
before implementation, not test results or a new runtime workflow. The [state](state.md), [handoff](interfaces.md)
and [evidence](evidence.md) rules govern them. Use ordinary Go integration tests. No journey interpreter.

## How to observe a run

Run the actual controller, PostgreSQL write guards and notifications, host and step execution, Git worktrees, project
checks and a private publication destination. Start from the same operations an owner or role can perform. No inserting
progress rows, calling internal transition functions or preloading a successful verdict. Script model decisions at the
provider boundary; make those peers use the real tools. Read the owner view independently, inspect Git and the target,
and count launches, turns, checks and external effects at their boundaries. Stop and restart processes against the same
store. Drive clocks and use explicit signals at fault points. No elapsed-time assertions, sleeps or polling.

Record role, subject, cause and result for each requested judgment. Distinguish a new context, a continuation, a provider
request and a mechanical tool call. A count below describes the **specified peer choices** in that scenario, never a
production quota. Check causal ordering, not the order in which independent workers happen to return. Fail on unexplained
model work. Evidence capture, persistence, routing, queue scans and recording a check require zero model turns.

## J1 · A direct Change, from agreement to silence

Use a private CLI project. The owner wants `list` to show an empty collection as `[]` while preserving populated output.
The repository supplies a mandatory check. The target is a local installation whose executable the observer can run.

| Cause | Expected judgment in this scenario | Independently observable result |
|---|---|---|
| Owner agrees and authorizes work and private publication | Director commissions one Change against two Blueprints | One agreed revision, two behavior links, one accountable Engineer, distinct publication authority |
| Commission arrives | Engineer works directly; no Implementer | Capture the wrong empty output and passing control at base, write and run the failing example, repair it, commit and demonstrate both on the Candidate |
| Exact Candidate submitted | Fresh Reviewer investigates independently | Check and Review can overlap. Reviewer tests an unanticipated input, records a supported conformance Finding and accepts this Candidate. Neither check nor verdict alone publishes. |
| Both prerequisites and authority present | Shipper publishes and checks the destination | One installed revision, one confirmed Release. The Design is still open. |
| Publication confirmed | Director observes the installed CLI and records fulfillment | Both behaviors visible before, expected, on the Candidate and in use. Design is Delivered. |
| Restart, replay completion, change a branch and advance the clock | None | Same fulfillment and history; zero additional launches, checks, repairs, publications or spend for the Design |

This script uses two Director decisions and one commission each for Engineer, Reviewer and Shipper. The Director may
continue in the same conversation. Repeated tool interactions inside a commission are not new commissions. Observe
what each role actually receives: a compact index with retrievable detail, no other author's private reasoning.

## J2 · Parallel contributions, combined defect

Two Changes share a Blueprint. One Engineer establishes an interface and delegates two independent Assignments. The
other works directly. Hold one Implementer on a signal and require the other contribution and the independent Change
to make progress before release. Retain actual start revisions, scoped commits and focused checks. The first Engineer
assembles both contributions. No intermediate review, planner, integration judge or full project gate per Assignment
is requested in this fixture.

Both Changes work in isolation. The combined Candidate duplicates a receipt on reconnect despite green mandatory
checks. The independent Reviewer reproduces it, records the counterexample and requests changes. No publication. Route
the Finding to the responsible Engineer, who fixes it directly. The other Engineer and both Implementers receive no
new commission. Keep the original Finding, disposition, unaffected work and evidence. Record the new Candidate, check
its actual subject and have the Reviewer challenge the correction and interaction. Only the accepted combination may
ship. The Director exercises the delivered combination before closing. Assert two Changes throughout; correction does
not manufacture a third. Run a separate variation with independent Releases and a final combined assessment.

## Adverse cases and alternative entries

Each row changes a cause in the journeys above. Assert both the durable account and the absence of unjustified work.

| Case | Intervention | Required behavior and recipient |
|---|---|---|
| J3 · Already implemented | Supply an existing commit and actual base | Engineer reconstructs a comparison labeled retrospective. No invented test history, prior plan, new writer or empty commit. Independent Review still applies. |
| J4 · Imperfect return | Implementer says `done` with a doubt, then in another run `blocked` with a partial commit | Keep both facts and work. Engineer decides; no keyword routing, new orchestrator or forced retry. Exercise malformed JSON and process death separately: retain observations, never invent completion. |
| J5 · Misleading green | A command exits zero but selects no tests | Preserve the exit and actual selection. The scripted Engineer or Reviewer notices the gap and obtains a meaningful observation. No automatic conformance or evidence judge. |
| J6 · Check and Review disagree | Reviewer accepts while a mandatory check fails; reverse with green checks and an inconclusive Review | In neither case publish. Preserve both records. Route the actual failure or missing information for resolution. No mechanical override of either obligation. |
| J7 · Moving target | Amend the agreement during Review; separately change the assembled base after acceptance | Preserve the old subject, report stale assessment and present the delta. Director assesses affected scope; Reviewer must consider the current Candidate. No silent transfer of approval or blanket evidence replay. |
| J8 · Handoff | Replace the Engineer with a fresh session while a contribution returns | Successor finds objective, work, references and outstanding responsibility without transcript replay. Late old decisions cannot overwrite it. Deliver the result once logically, even after a restart between commit and notification. |
| J9 · Wait | A device is unavailable, a usage limit holds or a host disconnects | Persist the exact dependency and recipient. Unrelated work proceeds. Recovery scans spend no model turns. A matching event, including one racing wait registration, enables progress once. A disconnect alone is not a failed result. |
| J10 · Authority | Replay a start, reuse its key with different input, exceed owned paths, self-review, pause or withdraw authorization | Recover identical starts; refuse conflicting or unauthorized effects with an explanation. Retain legitimate work. No launch under a withdrawn grant, self-acceptance or automatic rollback of a completed effect. |
| J11 · Uncertain publication | Lose the reply after the first of two destinations changes; restart the controller | Shipper inspects actual targets before acting. No repeated first effect, no premature Release or Delivered. Reconcile only the remaining authorized work. An unknowable outcome stays visible. |
| J12 · Delivery gap | Publication succeeds but a required device observation is missing; later observation contradicts the Blueprint | Director records uncertainty and waits without spending. Route a demonstrated defect to its Engineer. Verify the corrected Release before Delivered. A regression reported after Delivered creates no new mandate. |

## Acceptance of the implementation

For each journey record its test name, first meaningful failure, passing result and known limits. Test lower-level
invariants separately where a black-box run cannot distinguish failure causes. A scripted judgment proves the backend
honors the decision, not that an actual model would make it. Exercise representative real role handoffs separately,
reporting model usage, corrections, critical path and quality without turning that evidence into timing assertions.
