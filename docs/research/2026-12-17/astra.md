# Astra 6.3 · Independent Orrery review

17 December 2026 · Revision `904add7d0` · Step `8c38b7dd2831c792bb890adc382f3e53`

## Give the cheaper engineer a whole problem it can prove

Josh, I'd skip the pseudocode. **Spend scarce engineering judgment on deciding what must be true. Delegate implementation where someone else can cheaply establish whether it is true.**

The distinction I'd use is the cost of detecting a plausible mistake. A substantial adapter with a trustworthy reference can be excellent work for a cheaper engineer. A five-line change to release recovery can be terrible work for one.

I'd start with one accountable engineer per coherent slice, of whatever profile fits. Allow cheap read-only investigation immediately. Introduce delegated writing selectively. A premium engineer who must reconstruct every delegated solution to approve it is doing much of the work twice.

## How I'd run it

1. **Make the simulator pay for itself.** When agreeing the Design, preserve representative interactions, expected outcomes and forbidden outcomes. A fresh orchestrator checks these against Josh's decisions. The interface engineer turns the reusable portions into executable examples and a working interface before fan-out. Leave implementation choices open.
2. **Give the writer real TDD.** Show it the acceptance examples. Have it write its own failing unit and integration tests before implementing each behavior, then demonstrate green. It can improve its tests. It cannot silently weaken the independent acceptance criteria.
3. **Keep an independent challenge.** A separate reviewer derives additional cases from the agreement without seeing the solution first. Keep those inputs outside the writer's workspace until evaluation. Check that a plausible wrong implementation actually fails. A disputed expectation goes back for judgment against the agreement. Hidden tests confer no authority to invent requirements.
4. **Review the integrated Change.** Fresh conformance, security and quality reviewers work in parallel on the frozen result. Give each a distinct question, the agreement and a compact evidence index. Ask for concrete counterexamples or an account of what they examined and what remains uncertain. Let them form opinions before seeing each other's conclusions. A premium author gets the same scrutiny.

**Example.** Suppose the simulator shows a fleet job moving from queued to running to complete, with queue and execution time displayed separately. Establish the event interface and a reference trace. Delegate the web and terminal presentations concurrently. Each writer tests its own rendering. An independent reviewer tries a reconnect with repeated events and checks both displays against the agreed behavior. Each Change visibly replaces part of the simulation.

**Counterexample.** Deciding whether the controller may start that job again after losing contact with its executor requires reasoning across ownership, persisted state and external effects. Keep that decision and implementation together with an engineer qualified to resolve the ambiguity. Delegate mapping the relevant call sites and constructing independent scenarios.

## Make the planner spend a real budget

I'd keep writer selection with the planner and remove the incentive to buy insurance on every task. Before assigning workers, have it compare two feasible whole-Plan allocations under the same owner priorities. Show anonymous profile cards with measured cost, elapsed time, relevant demonstrated capabilities and explicit unknowns. Reveal names after selection. Ask **what delay or consequential mistake does the extra spend buy down, and what else could run with that capacity?**

With no corpus, acknowledge uncertainty and deliberately try alternatives on reversible work. Record the prediction alongside the result. A separate allocator would initially have the same ignorance and less context. Let a fresh orchestrator challenge the allocation when its economics matter. No automatic promotion sequence.

## Simplify the expensive part first

Orrery already distinguishes shared observations from individual proof decisions. Extend that idea to judgment. Give one reviewer a related group of claims and observations in one short step, returning a separate reasoned disposition for each. Preserve independent judgments where independence is itself required. Don't make a model rediscover the same diff for every observation.

Keep identity, authorization, immutable evidence, mandatory checks, Warden admission, durable recovery and release postconditions structured. Let models judge coverage, meaningful deltas, optional reruns and recovery. Carry applicable evidence forward, examine merge interactions and verify the actual shipped result. Have a fresh orchestrator challenge the combined result against the original agreement and intervening decisions before the Director records fulfillment. Bring Josh only material departures.

## A cheap experiment that could change my mind

Take six **new**, small representative slices before assigning anyone. Include both straightforward interfaces and work with interacting state. Freeze common acceptance examples and independent challenges. In isolated branches compare three approaches on each slice.

- One Astra engineer owns the slice.
- One Haiku engineer owns it.
- Astra prepares a brief and delegates implementation to Haiku, then reviews the return.

Use the same tools, mandatory checks and blinded independent final review. Rotate execution order and equivalent fleet placement. Charge every brief, investigation, correction, review, queued minute and physical check to the appropriate arm. Report total spend per accepted result, time to acceptance, unresolved work and independently discovered defects side by side. Never discard unsuccessful attempts from the economics. Ship only the selected candidate through normal release.

My prediction is that direct inexpensive ownership wins on well-specified slices and direct expert ownership wins on ambiguous ones. **If the mixed pair consistently beats both on accepted cost and elapsed time without additional escapes, adopt it more broadly.** If direct inexpensive ownership wins even on interacting state, loosen my delegation advice. Six slices can expose a bad assumption and seed a corpus. They can't establish safety equivalence.

The strongest objection is that a capable lead may communicate a solution much faster than it can implement one. That's entirely plausible. The experiment includes that exact alternative. I'd especially look for it where one lead's interface work unlocks many independent writers.

## What the evidence says

Public evidence contradicts the idea that labs have abandoned composition. It also leaves considerable room for doubt about its economics here.

- **Independent research.** A December controlled preprint found roughly 13% lower median spend on issue resolution and 45–83% lower on review using cheap **read-only** delegates. It did not establish equivalent quality or measure end-to-end latency. A separate test-generation benchmark found agents caught fewer than 60% of targeted mutations, a good reason to challenge the tests themselves.
- **Company reports.** OpenAI and Anthropic publicly recommend narrower subagent work. Cognition actually ships the lead-and-writer arrangement. Its reported Astra pairing cut DeepSWE spend 40% with scores of 67.6 versus 67.3, but on code migration the score fell from 67.7 to 61.3 for a 20% saving. Different tasks yielded different bargains.

**My inference** is that cheap composition deserves a place in Orrery. Its strongest initial use is eliminating expensive reading and repeated judgment, followed by ownership of independently verifiable work. Neither model's name establishes its fitness or current economics.

## Sources returned by the reviewer

Public web research verified against the following pages.

Independent research preprints
- Saad, Rahman and Sharma, December 2026. [Does Training-Free Delegation Improve Cost Efficiency in Multi-Agent Software Engineering Systems?](https://arxiv.org/html/2612.02273v1) Tables III–V and limitations. 100 instances per benchmark, two orchestrators, read-only delegates.
- Egashira et al., October 2026. [TestSuiteBench](https://arxiv.org/abs/2610.13065). 165 applications with requirement-targeted mutations. This measures test generation, not Orrery's workflow.

Company self-reports
- [Cognition, Introducing Fusion in Devin Desktop & CLI](https://cognition.com/blog/local-fusion) — architecture, benchmark comparisons and pairing-specific tuning.
- [OpenAI, Introducing GPT-5.4 mini and nano](https://openai.com/index/introducing-gpt-5-4-mini-and-nano/) — Codex delegation examples.
- [Anthropic, Introducing Claude Haiku 5.5](https://www.anthropic.com/claude-haiku-5-5) — intended subagent applications.
- [Anthropic, Evidence from scaling agents](https://www.anthropic.com/institute/scaling-agents) — parallelism and diminishing returns as work becomes harder to divide.

Repository inspection covered internal/planner/role.md, internal/build/orchestrator.md, docs/proof-runs.md, docs/designs.md and docs/contract.md. The recommendations are design judgments. No implementation, builds, tests, live data or historical failure analysis were used. No current price or relative model capability was assumed.
