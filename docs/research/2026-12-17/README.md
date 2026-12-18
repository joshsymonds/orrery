# Who should write the code?

17 December 2026 · Orrery at `904add7d0` · Design discussion

[Static delivery audit](delivery-path-audit.md) · [Shared brief](brief.md) · [Fable 5.2](fable.md) · [Fresh Astra 6.3](astra.md)

The later [Phase 1 deletion audit](deletion-audit.md) examines revision `65d142833` and recommends what to prune before building Journeys.

For the conclusions and their status see the [decision index](../../decisions/README.md) and [delivery proposal](../../plans/delivery.md). These notes describe the investigation at the revision above.

The two reviews preserve each model’s returned advice and source notes. Both models used public research. Their proposals are independent opinions. No workflow changes or evaluation runs have been made.

## The disagreement worth testing

Both reviewers would give an engineer a behavior to deliver and a way to check it. Fable wants a frontier writer by default and cheap writers when a shared executable reference unlocks parallel work. Astra thinks an individual, independently checkable slice can pay for itself even without siblings.

I would test the single slice first. If Haiku can deliver it unaided, Orrery saves both a premium implementation and a premium handoff. If Haiku needs a new bespoke reference for every task, I would expect a frontier engineer to finish many of those tasks directly for less total spend.

## A proposed Magnum case

Use the [Dispatch scenario](../../decisions/0001-blueprints.md) from the Magnum Fleet walkthrough. Agree which simulated behaviors are binding. Keep the expected values and interaction sequence independent of production code.

1. Start with the request in C1. At C2 add machine load, retaining the request. Leave C3 placement visibly pending. Show a missing reading as unknown and a measured zero as zero.
2. Before changing production code, demonstrate a failing assertion for the missing behavior. A failure to launch does not count. Have the writer add local tests, implement and refactor. Check against the original examples.
3. Have a fresh reviewer derive a combination from the agreement before reading the patch. For example, switch machines while scrubbing from a zero reading to an absent one. Look for a stale reading, a lost request or a premature decision. A held-out case can expose a defect only to the extent that the agreement establishes the expected result.
4. Review the integrated Change for conformance, security and maintainability. Use the same observations for several claims where applicable. Keep independent decisions and mandatory checks intact.

Red on the base and green on the candidate show that a test distinguishes them. Establishing test-first order also requires evidence that the failing test existed before implementation. Orrery’s [reproduction rules](../../contract.md) even allow a passing base check for behavior-preserving work.

## A small comparison

Take new work from three settings. Include one independently checkable slice, a family sharing one reference, and a change involving interacting state. For each, compare Astra alone, Haiku alone, and Astra preparing a specific handoff for Haiku. Give everyone the same agreed examples. Charge any extra tests, direction and supervision to the strategy that needs them. Isolate branches and blind the final reviewer to authorship. Use the same held-out challenges and mandatory checks. Release only the chosen candidate.

Record delivered quality first. For equal outcomes, compare total spend and elapsed time through acceptance separately. Include failures and unfinished work. Charge shared reference work once per family. Record time waiting for machines and review, actual cache reads and writes where available, and the extra premium time spent correcting a cheap patch. A small comparison can expose a bad assumption. It cannot demonstrate equivalent safety.

Orrery’s [usage report](../../pipeline-usage.md) is a starting point. Profile filters omit Change-level costs such as planning and final review. Mixed-writer tasks can appear under multiple profiles. Use unfiltered Change totals for real deliveries and track experimental overhead separately. Step span excludes external waits. Missing ledger attribution remains unknown.

## Reading the research

- Cognition’s [June 2025 warning](https://cognition.com/blog/dont-build-multi-agents) concerned ambiguity in instructions for applying edits. Its [September 2026 Fusion report](https://cognition.com/blog/local-fusion) describes a lead and an executor with separate contexts. The reported savings and quality tradeoffs vary by benchmark. Neither review establishes results for the requested Astra and Haiku pairing.
- A [200-issue study](https://arxiv.org/html/2603.26458v1) reported 62% solved by a strong manager with a cheaper worker, 60% by a strong agent alone and 53% by a simple review loop. Section 7.4 limits the comparison to one model pair and estimated token counts. A [December study](https://arxiv.org/html/2612.02273v1) measured savings from read-only delegates. Its results concern a different division of labor.
- [SpecBench](https://arxiv.org/abs/2605.21384) found gaps between visible feature tests and withheld combinations. [TestSuiteBench](https://arxiv.org/abs/2610.13065) found that even strong agents missed many deliberately introduced errors. Both give reasons to check whether the tests catch plausible mistakes.
