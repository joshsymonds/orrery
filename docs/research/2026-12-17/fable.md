# Fable 5.2 · Independent Orrery review

17 December 2026 · Revision `904add7d0` · Step `e39cd7d325efb05d2dac9ffdaad81965`

# Delegate by oracle, not by difficulty

**Short answer.** Keep cheap composition for one shape only: wide, mechanical fan-out against a test or reference the worker did not write and cannot edit. For a coherent slice, one frontier writer owns it, tests first. Stop asking orchestrators to pick a model; have the planner pick a delivery shape.

**To Josh's question:** not pseudocode. The frontier model hands off the *oracle* (the interface as compiling code plus failing tests) and the cheap model turns it green. That is TDD with the roles split, not reversed. Pseudocode detailed enough to be safe is most of the code, plus a handoff the small model can misread.

## Where I'd challenge the framing

- **Choosing the best writer is a correct decision, not a bias.** The planner is told to weigh "capability and cost against the work and what a mistake would cost" (`internal/planner/role.md`), but it sees no measured landed cost and answers for failure, not spend. More prompting will not change that.
- **Writer price may not be the lever.** The same role text says a task costs about 16 model steps and $3.50, and each dependency link adds about 17 minutes of integrate. If the writer is a small share of that, a tier swap saves little and one failed cheap attempt costs a whole cycle. I did not measure the writer's share; get that number first.
- **Independence is a different information set and a different act, not more reviewers.** Several same-family reviewers reading one diff by "dimension" are less independent than they look.

## Recommendation

**1. When to delegate.** Only when all three hold:
- The decisions are already made, so nothing left would surprise the slice's owner.
- An executable oracle exists that the worker did not author: a conformance suite, the compiler, a golden output, or a differential comparison against a reference.
- The pieces are many and independent, so elapsed time really falls.

Magnum's simulator is such a reference: "behaves as the simulator did at this seam" is the best oracle a cheap worker could have.

**2. Tests.**
- **Acceptance tests** are written before the implementation and are red at base (Orrery already runs red and green).
  - In a delegated slice, the frontier design task writes them and the leaf gets them read-only, graded against the stored originals.
  - In an owned slice, the same writer writes test then code; red-at-base is the proof of order.
- **The writer's own extra tests** are welcome and prove nothing.
- **Held-out probes** are the anti-gaming measure. The reviewer writes a few tests from the Requirement and interface alone, combining features, and runs them. The implementer never sees them.

**3. Review.**
- Run one grouped review per Change on the combined candidate, in a fresh context, given the Requirement, interface and diff but not the writer's narrative.
- A finding is a failing probe, or a cited line plus the Requirement it violates.
- The return lists what the reviewer tried to break for each Requirement; "no findings" with no attempts is not a review.
- Spend the premium here and on the oracle. Use a different model family from the writer when one is available.
- Per-task checking stays mechanical.

**4. Selection.**
- The planner states a shape per slice: **owned** (one frontier writer), or **oracle then fan-out** (a frontier design task, then cheap leaves).
- The model follows from the shape. "Did the implementer write its own oracle?" is a fact a reviewer can check; "how much do I trust this model?" is not.
- Give the planner a small queryable index of landed cost, elapsed time and first-pass green rate per shape and profile, from Orrery's own records.
- When a leaf fails green, the planner reads why and decides: re-brief, fold it back, or fix the oracle. No ladder, no count.
- I would not add a separate allocator. It is a mechanism standing in for missing information.
- One owner call is missing: a dated sentence on what an hour of elapsed delivery is worth against spend. Without it, "weigh cost" has no answer.

**5. Structured versus discretionary.**

| Structured (engine carries out) | Discretionary (model decides) |
|---|---|
| Guarded tests read-only; graded against stored originals | Slice size and shape |
| Red at base before green at head | Which probes to write |
| Reviewer is a fresh session without the writer's narrative | Whether a finding is material |
| One proof per Requirement and tree identity, carried forward while inputs hold | Recovery after a failed leaf |
| Mandatory gates | What reaches the owner |
| Return shapes: leaf lists surprises, review lists attempts | |
| Landed-cost records | |

On the audit: the contract has every green run decided by a judge (`docs/contract.md`, "Phases and passing"). I'd let the planner declare at plan time which proofs are exit-decided and judge only the rest. That spends the model's judgement once, on "what would prove this", not per observation. I only read that section lightly, so treat this as a direction, not a finding.

## Worked example and counterexample

**Delegate.** Eight notification adapters must report delivery state through a new interface.
- The frontier design task writes the interface, a `RunConformance(t, adapter)` suite that is red for all eight stubs, and one reference adapter.
- Seven cheap leaves run in parallel, one adapter file each, with tests read-only.
- The grouped review writes probes that combine adapters, such as a retry across two.
- A leaf that cannot go green has found, cheaply, an adapter that was not mechanical.

**Don't delegate.** A lease-renewal race in a scheduler.
- Finding the cause is the work, and the test can only be written after diagnosis.
- Any brief specific enough to hand off is the fix.
- One frontier writer reproduces it red, then fixes it.
- Independence comes from the reviewer's probe (renew during restart), not from a second implementer.

## Strongest objection

"This rationalises always-premium and forfeits the price gap; a cheap model with a strong oracle and several attempts may match one frontier pass for less." That may be true. It depends on the writer's share of landed cost and on held-out pass rates, which nobody has measured here. The experiment below tests exactly that.

## What labs show

They have narrowed cheap composition, not abandoned it.
- **Still shipped:** per-subagent model choice and planner/executor modes, used for reading and context isolation, wide parallel work, and oracle-gated first attempts.
- **Faded:** "big model thinks, small model types" for coherent edits.
  - Aider's gains from architect/editor pairs disappeared for stronger reasoners.
  - Cognition reports small models misreading large-model instructions and moved to one model deciding and applying.
  - Anthropic called most coding a poor fit for multi-agent.
- **Self-routing is weak:** Anthropic's self-report, relayed by a secondary article, is that cheap executors almost never asked an available advisor for help. The same source says running at low effort and rerunning failures at high effort slightly beat all-high for about half the cost. That is the oracle doing the routing, not the chooser.
- **Research:**
  - Visible tests saturate while held-out tests fail, more so for smaller models and larger tasks (SpecBench).
  - Read-only tests stop test editing but not special-casing (ImpossibleBench).
  - A mixed reviewer pair covered 56.7% of planted errors against 42.7% for two same-model passes, and a weak second reviewer added nothing (cross-model review study).

## A fair, cheap experiment

Use ten already-landed tasks, replayed from their base commits. The planner labels five "oracle-bound" and five "coherent" before anything runs. The landed behaviour-level tests are the held-out set.

Three arms, two runs each (60 runs):
- **A:** frontier owns the slice.
- **B:** frontier writes the interface and red tests, cheap implements.
- **C:** cheap alone.

Each arm runs to green or blocked, with cycles recorded and no cap. Score held-out pass, blind grouped-review findings, total landed cost (including brief-writing, rework and review) and elapsed time.

**I am wrong if:**
- B or C matches A's held-out pass on coherent slices at materially lower cost. Then delegate far more broadly.
- A matches B's cost and elapsed time on mechanical slices. Then drop cheap composition entirely.

Ten tasks only detect large effects, and only a large effect justifies the structure.

Separately, replay the planning turns with and without the landed-cost index. That needs no builds and tests whether information alone changes the choices.

## Sources returned by the reviewer

Web research was available and used (generic queries only, no project details). Pages were read through a summarising fetch tool, so figures are as that tool reported them; I read abstracts and posts, not full papers. I did not rely on any model's price or relative quality from its name.

RESEARCH EVIDENCE (papers; abstract or summary read)
- SpecBench: Measuring Reward Hacking in Long-Horizon Coding Agents — https://arxiv.org/abs/2605.21384 (abstract read: visible suite saturates, held-out gap larger for smaller models, grows 28 points per tenfold code size).
- ImpossibleBench (ICLR 2026) — https://arxiv.org/abs/2510.20270 (search summary only, not fetched: hidden tests nearly remove cheating but lower legitimate scores; read-only tests stop test editing, special-casing persists). Per-model numbers not verified by me.
- When Does a Second Model Help? Cross-Model Review in LLM Verification — https://arxiv.org/abs/2610.01471 (abstract read: 900 sessions, 150 planted errors; 41.2% overlap; mixed pair 56.7% vs 42.7%; lightweight cross-model reviewer no better than same-model). The abstract gives no code-specific breakdown; applying it to code review is my inference.
- Second Opinions or Echoes? — https://arxiv.org/abs/2612.05742 (search summary only; paper peer review, not code; cross-family error correlation stays high). Used only as background for the independence point.

COMPANY SELF-REPORTS (not independently replicated)
- Anthropic, How we built our multi-agent research system — https://www.anthropic.com/engineering/multi-agent-research-system (fetched: roughly 4x and 15x chat tokens; coding has fewer parallelizable tasks; delegation brief contents).
- Cognition, Don't Build Multi-Agents — https://cognition.com/blog/dont-build-multi-agents (fetched: two principles; small model misreading large model's edit instructions; single model now decides and applies). Dated June 2025.
- Aider, R1+Sonnet polyglot post — https://aider.chat/2025/01/24/r1-sonnet.html (fetched: pairing did not improve o1 or R1 over solo with other editors); earlier architect post https://aider.chat/2024/09/26/architect.html (search summary only). Both 2024–25, older model generations.
- OpenRouter, Subagents: how they work and when they save money — https://openrouter.ai/blog/tutorials/subagents/ (fetched: n=3 per setup on one reading task, not coding; delegation cut cost 77% but doubled latency; cheap model alone was cheapest at equal accuracy). Background only.

SECONDARY, RELAYING VENDOR CLAIMS (primary posts not read by me)
- VibeCoding.Builders, Planner Executor Handoff — https://www.vibecoding.builders/learning/planner-executor-model-handoff (fetched). Source for the Anthropic advisor figures (executors rarely consulted; low-effort-then-rerun-failures result) and the Google Antigravity Orchestrator claim (24% less quota, 19% faster, no absolute success rate, no independent replication). Treat as unverified at the primary level.
- Search-result roundups seen but not relied on for claims: https://www.datallmlab.com/blog/orchestrator-executor-llm-pattern.html , https://dev.to/kristianprimdal/subagents-when-an-ai-agent-should-split-the-work-and-when-it-shouldnt-5gim , https://specstory.com/learning/verification/reward-hacking

REPOSITORY (light read-only inspection at 904add7d0; no builds, tests, live data or failure history)
- internal/planner/role.md: writer choice wording ("Weigh its guidance, capability and cost…"), the measured per-task figures (about 16 model steps, $3.50, integrate about 17 minutes, dated 2026-12-11), design-kind tasks and guarded test_changes.
- docs/contract.md: writer_guide field (profile table), Writer profiles prompt section, "Phases and passing" (every green run decided by its judge), red at base and green at head, carried release-review verdicts.
- internal/planner/slice.go: writer profile validation.
- I did not see the deployed writer guides (they live outside this tree) and did not measure the writer's share of task cost.

INFERENCE (mine, unverified)
- That choosing the premium writer is rational under the information the planner has; that fixed per-task overhead may dominate writer price; that delivery shape is a better choice than model; that the Magnum simulator can serve as a differential oracle; that exit-decided proofs could skip a judge; the experiment design and its predictions.
