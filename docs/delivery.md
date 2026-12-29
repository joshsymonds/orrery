# Software delivery in Orrery

**Agreed design · 23 December 2026 · Target for the first version.** This specifies what to build. See the
[operator guide](delivery/operator.md) for the private backend and its limits, the [architecture](architecture.md)
for the controller and the [reference](reference.md) for commands. The screens described here remain design targets.

An owner should be able to open a Design and answer: **What did I ask for? What changed? How do we know? What reached
me? What does Orrery still owe me?** The answers must survive losing every model context.

A commission has an end. **Released** means the Shipper established what was published and where. **Delivered** means
the Director has assessed the actual result against the whole agreed Design and recorded fulfillment. At Delivered,
Orrery's job on that Design is over. The record stays readable. No more checks, wakes, repairs or spending for it.

| Read next | Decision it specifies |
|---|---|
| [Durable state and reconciliation](delivery/state.md) | What the database remembers, who acts next, when to wake and when to stop |
| [Project environments and durable execution](delivery/durable-execution.md) | Source approval, private bindings, targeted captures, command receipts and recovery |
| [Communication contracts](delivery/interfaces.md) | What crosses each boundary, what the model returns and what the framework enforces |
| [Bounded parallel Review](delivery/bounded-review.md) | Discovery scope, independent stages, correction, closure and limits |
| [Shipping across Designs](delivery/shipping.md) | The release queue of a repository, its policy, combinations, rollout and the owner's controls |
| [Orrery's own source and pin](delivery/orrery-source.md) | The project helper that signs a release and moves or reverses its pin, and what a caller must do |
| [Switching Orrery's own hosts](delivery/orrery-fleet.md) | The project helper that distributes one package and switches each host under an independent supervisor, its watch, recovery and gaps |
| [Probes for an Orrery rollout](delivery/orrery-probes.md) | What the project probe establishes before each promotion, what counts as a lost session, and how a policy reads its verdict |
| [Evidence and evaluation](delivery/evidence.md) | What the owner sees, how to challenge a Candidate and how to tell whether Orrery helps |

## The nouns

A **Design** describes what the owner wants. **Blueprints** make it concrete. The Director commissions **Changes** to
realize it. Each Change has one accountable Engineer, who can implement directly or delegate **Assignments** to
Implementers. A Reviewer independently challenges the assembled **Candidate**. The Shipper publishes accepted software
as a **Release**. The Director judges whether the delivered combination fulfills the Design.

| Subject | Meaning |
|---|---|
| Design | The versioned agreement: intent, constraints, Blueprints, owner decisions and clarifications. Agreement is a property of a revision. |
| Blueprint | A concrete representation of expected behavior: an interactive simulator, wireframe, CLI exchange, protocol example, performance profile or recovery scenario. |
| Change | One coherent software outcome with independent engineering accountability. It can ship alone or with others. |
| Assignment | A bounded contribution within one Change. Its author need not know the rest of the Design. |
| Candidate | The exact assembled software under consideration, including its base, constituent work and relevant build inputs. |
| Review | An independent investigation of a particular Candidate against the agreement, with findings and a conclusion. |
| Release | A publication of identified software. Track intended destinations separately from actual effects at each destination. |
| Observation | An attributable record of something that happened. |
| Finding | An interpretation of the software, supported by observations, with its scope and limitations. |

A Design has two views: **intention** through Blueprints and **realization** through Changes. The relationship is
many-to-many. A conversation projection can serve both the inbox and the conversation view. The inbox can also need
navigation and presentation Changes. Show the links in both directions; never duplicate the projection to fit a tree.

Use these nouns consistently. A Change is the engineering effort. An Assignment is the delegated unit. A session is
an execution context; a step is a harness operation. Neither defines another level of product work. There is no
separate Contract, Epic, Task, Lead Engineer, Planner or Orchestrator in this model.

## The five responsibilities

| Role | Owns | Initial model preference |
|---|---|---|
| Director | The owner's intent, Design revisions and clarifications, commissioning Changes, resolving interactions between them and judging fulfillment. | Astra High |
| Engineer | One Change: investigation, architecture, test strategy, implementation, delegation, integration, demonstration and correction. | Astra High |
| Implementer | One Assignment: local decisions, focused tests, implementation and an honest account of the result or obstacle. | Astra Medium |
| Reviewer | Independent acceptance of the exact assembled Candidate, including interactions, omissions and previously reported defects. | Astra High |
| Shipper | Combining compatible work for publication, respecting release authority, reconciling partial effects and establishing the actual Release. | Undecided |

The owner controls scope, priorities, agreement and delegated authority. Initially the Director is the conversational
interface to the Design. A future visual editor must change the same agreement and history. It does not replace the
Director's responsibility for understanding the result.

Configure model profiles independently of the domain and of each other. The preferences above are starting choices,
not measured winners or a fallback ladder. In v1 there is **one delegated writing role**. The Engineer commissions an
Implementer, rather than shopping for a premium model for every patch. If a problem needs engineering judgment the
Engineer solves it, reshapes the Assignment, or proposes another independently accountable Change to the Director.
An Implementer does not staff a team. This limit is on the delivery role, not on the general-purpose step tools.

## How work moves

1. **Agree on behavior.** Record the owner's words and decisions. Make success, preservation requirements and important
   failure cases concrete in Blueprints. Agree on the result without prescribing commands or files. An agreed Design
   alone does not authorize implementation or publication.
2. **Commission independent outcomes.** The Director looks across the Design. Start independent Changes concurrently.
   A Change can start from an existing implementation and its real base; never invent a planning or test history.
3. **Investigate and demonstrate the starting point.** The Engineer reads the code and establishes what exists or is
   missing. Use test-first engineering where applicable. Retain the failing example, control or measurement as work
   proceeds. Investigations that do not need a shared decision can start immediately.
4. **Establish interfaces and implement.** The Engineer makes the shared decisions and supplies a usable interface,
   reference or acceptance examples early. Start each independent Assignment as soon as its inputs exist. Work on
   cross-cutting implementation while contributions run. For a small or tightly coupled Change, write it directly.
5. **Assemble and demonstrate.** Inspect and integrate usable contributions as they arrive, retaining partial work.
   Demonstrate the combined behavior with focused tests. The Engineer follows project rules and chooses commands
   according to the remaining evidence gaps. An agreement specifies behaviors. It cannot require a command on submission.
6. **Challenge the Candidate.** Independently inspect the frozen source. Batch essential runtime questions for
   one experimental Engineer. The Reviewer judges the results.
   Address conformance, security, performance, and reliability and engineering quality. Return concrete defects to the
   responsible Engineer. Preserve unaffected work, findings and observations through corrections.
7. **Publish under authority.** The Shipper integrates accepted Candidates with the current target.
   Preserve each source Review. Run mandatory checks and test the affected interactions on the revision to publish.
   Resolve integration defects, seek independent judgment on concrete risks and take conflicting requirements to
   the Directors. Ask the owner only for a decision that changes intent or authority.
   A [standing delivery mandate](delivery/operator.md#delegate-delivery) covers the means of delivering the
   agreed outcome within the owner's constraints. The Shipper selects commands, observes results independently
   and reconciles interruptions. Record what happened, including incomplete or uncertain effects.
8. **Observe delivery.** The Director compares what reached the owner with the agreed revision across all relevant
   Releases. A material gap goes back to the responsible Engineer or to the owner for a real scope decision. Record
   Delivered only when fulfillment is established. There is no continuing mandate to maintain that condition.

This is the ordinary path, not a list of mandatory model starts. The same Engineer can carry a Change through
investigation, implementation and correction. There is no standing requirement to wait for unrelated contributions,
review every intermediate diff, or commission a model to describe a command result.

## How to divide the work

Decide separately what can run independently, what judgment it needs and who owns the outcome. A small contract means
a short, comprehensible brief. It can cover a substantial patch. Split where contributors can make progress without
repeatedly reconstructing the same understanding. Keep a tightly coupled causal path together.

Ask **how expensive would it be to detect a plausible mistake?** A large adapter against an established conformance
suite can be excellent Implementer work. A small decision about whether to repeat a publication after a disconnect
may require the Engineer's full attention. The Engineer establishes shared acceptance examples independently of the
workers. Implementers write their own focused tests and cannot weaken the shared expectations to obtain a pass.

For example, a Design for two new providers includes selection, streaming, interruption and usage Blueprints. One
Engineer can commit the common event interface and cancellation examples, delegate the two independent decoders in
separate worktrees and implement shared process termination concurrently. A second Engineer can own usage accounting
if it is an independent outcome. Neither decoder needs to wait for accounting. The Reviewer tries interrupting a
stream during a tool call and checks how the resulting usage is counted. That interaction belongs to the assembled
software even if every contribution passes in isolation.

Use eligible fleet members for independent work. Keep resource availability separate from engineering decisions.
Neither cross-host execution nor a particular team size is a condition of success. Optimize elapsed time **and**
scarce model use through acceptance, including supervision and correction. [Measure both](delivery/evidence.md#evaluate-real-deliveries).

## Principles for implementation

- Orrery manages commitments, resources, observations and delivery. Engineers manage engineering.
- Orrery preserves what happened. Its intelligences determine what that establishes.
- Responsibility is durable. Model contexts are replaceable. Preserve intent and work without requiring a transcript replay.
- Keep prompts small. Give a compact index and tools to retrieve relevant detail. Every offered operation must work.
- Collect knowledge during the work. Never ask a model to reproduce a fact the framework already possesses.
- Every structured output field needs a consumer and a purpose. Accept imperfect communication without mistaking it for successful engineering.
- Enforce identity, integrity, authority and mandatory project rules mechanically. Give substantive judgments to models and carry out their authorized decisions.
- Preserve independent challenge. No per-Assignment proof bureaucracy, automatic escalation ladder or engine-directed repair plan.
- Keep project policy outside the engine. Escalate only genuine owner decisions; explain what remains possible on refusal.

## First version and destination

Start with durable, manually commissioned work, a queryable ledger, scoped execution, reliable handoffs, independent
Review and bounded publication. An ordinary conversation with one Engineer and no Assignments is a first-class case.
Use the existing harness for sessions, steps, worktrees, notifications and recovery where its guarantees fit.

[Scheduling](delivery/fleet-scheduling.md) places explicitly commissioned processes using these records.
It grants no authority to commission new work. Do not build a generic controller framework, a persistent
task graph or a second source of truth in anticipation of them. Continuous compliance monitoring and automatic
remediation after Delivered are outside this model.
