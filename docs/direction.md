# Where Orrery is going

22 December 2026 · **Canonical delivery path** · [Candidate delivery](decisions/0015-candidate-delivery.md) · [Owner decision and rationale](decisions/0009-delivery.md) · [Delivery replacement](decisions/0010-delivery-replacement.md) · [Implementation plan](plans/delivery-core.md) · [How it works today](designs.md)

The owner should be able to try the software before commissioning it, watch the agreed result take shape and inspect the evidence for what shipped. Optimize cost and elapsed time through acceptance, including waiting, checking and correcting the work. Spend intelligence where someone has a decision to make.

The owner chose [one controller](decisions/0010-delivery-replacement.md#one-controller--19-december-2026) for delivery. Run the same code in production and in isolated Journeys. Fix gaps on that path and keep mandatory project checks in force.

The responsible Engineer owns implementation and correction within a Change. The Director settles coordination across Changes and checks the delivered combination. Preserve the evidence and the reasons behind [recovery decisions](decisions/0012-delivery-recovery.md).

[Decision 0013](decisions/0013-demonstrated-behavior.md) measures progress by agreed behaviors demonstrated on an integrated candidate. One lead coordinates recovery within each Change. The [rebuild tracker](plans/delivery-rebuild.md) records the experiments and cutover criteria.

[Gather evidence once](decisions/0014-evidence-reuse.md) for compatible consumers. Retain the observation, what it demonstrates and where it applies. Show the model what changed and remeasure only the gaps, preserving independent checks and live observations.

## From design to fulfillment

```mermaid
flowchart TD
    Owner([Owner]) <--> Design[Director and owner try the blueprints]
    Design --> Agreement[Accept Blueprint revisions, clarifications and delivery Plan]
    Agreement --> Work[Responsible Engineer]
    Work --> Gap[Observe baseline and demonstrate missing behavior]
    Gap --> Interface[Establish shared interfaces where needed]
    Interface --> Engineer[Engineer works test first]
    Interface -->|Delegate independent contributions| Parallel[Eligible fleet members]
    Engineer --> Candidate[Assemble candidate]
    Parallel --> Candidate
    Agreement -->|Existing commit and base| Compare[Reconstruct missing comparisons]
    Compare --> Candidate
    Candidate --> Checks[Collect working evidence and required checks]
    Checks --> Review[One independent acceptance investigation]
    Review -->|Finding| Work
    Review -->|Approved| Ready[Ready to ship]
    Others[Other Designs] --> Ready
    Ready --> Shipper[Shipper chooses a release group]
    Shipper --> Publish[Check interactions and publish to the target]
    Publish -->|Interaction needs repair| Work
    Publish -->|Published| Live[Observe deployment and actual behavior]
    Live --> Director[Director judges each combined Design]
    Director -->|Gap| Work
    Director -->|Material departure| Owner
    Director -->|All Requirements satisfied| Done([Fulfilled])
```

These are responsibilities. Several can share a session. A small CLI fix can go from two agreed transcripts to one engineer working test first, a fresh reviewer, ordinary publication checks and a Director comparing the running result with the promise. A larger Design can span repositories, machines and releases.

### What the owner sees

**[The Blueprints are the acceptance criteria](decisions/0011-blueprint-delivery.md).** The versioned Contract explains their meaning. Preserve visual intent even when the translation misses something. An agreed area can ship while other areas stay hazy. In Magnum, try a simulation, a terminal exchange, a graph or several views of the same behavior. Agree on the binding scenarios, illustrative details, exclusions, measurable Requirements and proposed Plan together. Pin the accepted references. Keep the original and every intervening decision available.

**A timeline from Start to Goal.** Select a Change to see its contribution across the affected blueprints. Distinguish running behavior from simulation. In [Dispatch](plans/delivery.md#a-walk-through-dispatch), the request can already work, the machine readings can be under review and placement can still be simulated.

**Evidence beside the promise.** For every Requirement show Before, Expected, Delivered and Verdict. Open the original screenshots, terminal captures, traces or measurements. See the revision, environment, what was challenged, who judged it and what remains uncertain. A successful release can leave a promise open.

### Who makes which decision

| Responsibility | Decision |
|---|---|
| Director | What did the owner agree to? What can ship independently? Does the delivered combination fulfill the agreement? |
| Responsible Engineer | How do we implement, delegate, integrate, demonstrate and correct this Change? |
| Reviewer | What is missing, unsafe, brittle or operationally expensive in the integrated result? |
| Shipper | Which ready Changes should ship together, when and why? |
| Warden | Where and when can physical work run within authorized resources? |

The Engineer identifies the interfaces that unlock independent contributions and commissions them as needed. Start independent work as soon as the behavior it needs exists. Choose staffing for the problem, including the costs of supervision, review and correction. [Which engineer to use](decisions/0008-engineer-selection.md) remains an empirical question.

Give each fresh agent a bounded assignment, the owner's relevant words, effective Contract and Plan revisions, recent attempts and links to detail. Keep an engineer with a coherent assignment. Capture the baseline, show the new test failing for the intended reason, implement, refactor, run the checks and capture the working result. Preserve test-first order. A broken environment cannot demonstrate the gap. If the base already satisfies the claim, record it and reassess.

A [fresh reviewer](decisions/0004-review.md) derives challenges from the agreement before reading the writer's explanation. Check conformance, security, reliability, maintainability, performance under realistic load and integration. These questions can share one review or warrant independent specialists. Return concrete findings to the responsible team and recheck the affected interactions.

### What persists across the work

* **Agreement.** Keep accepted references, dependencies, authority and amendments outside agent context. Compare cumulative effects with the original promise.
* **Work.** Keep assignments, attempts, open questions, progress and costs. The engine advances ordinary successful work from recorded facts. Wake a model for a decision and explain why. Keep fleet admission, holds, budgets, placement and accounting in force.
* **Evidence.** Capture observations as work happens. Match compatible prior or running work before scheduling more. Judge related claims together with a separate verdict and citations for each. [Recheck applicability and authority](decisions/0009-delivery.md#three-questions-for-every-observation) when conditions change.
* **Delivery.** Keep the selected group, publication history, version, deployment and observed result per destination. A queued update leaves the running build unverified.

### How work ends or reopens

The [Shipper](decisions/0006-shipper.md) coordinates across Designs. Serialize publication to the same target. Preserve applicable reviews and evidence when the target moves. Check new interactions, keep mandatory gates and verify actual postconditions. Reconcile interrupted effects with the destination before repeating them.

The Director judges the combined result for each Design against its Contract. Send gaps to the responsible Engineer with the evidence. Let the team recover ordinary failures using what changed and what it already tried. Bring the owner material changes to scope or acceptance, irreversible choices and decisions to give up. Show what waits, the difference and the consequences of each action. Record the choice and what it reopens.

The [decision index](decisions/README.md) distinguishes agreed direction from proposals, deferrals and open questions. Each Design's accepted agreement and amendments govern its delivery. The [behavior reference](contract.md) describes the current engine.
