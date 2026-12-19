# 0008 · Which engineer should own the work?

17 December 2026 · Open · [Decision index and source](README.md)

> when I let Orchestrators choose Worker size (what we are calling Engineer, I think) they almost always went for the best model available.

## What remains uncertain

[Fable](../research/2026-12-17/fable.md) favors a frontier engineer except for wide parallel work with a shared, independent way to check it. [Fresh Astra](../research/2026-12-17/astra.md) would also try an inexpensive engineer on a single slice when plausible mistakes are cheap to detect. We lack a representative Orrery evaluation corpus to settle this.

## Proposed comparison

Compare direct Astra ownership, direct Haiku ownership and Astra directing Haiku. Use new work that includes a single checkable slice, shared interfaces with parallel implementations and a change involving interacting state. Freeze the same acceptance examples and independent challenges first. Isolate candidates, blind review to authorship, keep mandatory checks identical and ship only the selected candidate.

For comparable quality, report total cost per accepted result and elapsed time separately. Include preparation, cache use, machine waits, investigation, corrections, review, failures and unfinished work. Charge a reusable reference once across the family. [Usage reporting](../pipeline-usage.md) explains attribution gaps. Avoid summing overlapping profile totals.

If direct inexpensive work wins on coherent slices, broaden its use. If directing a worker costs as much as implementing the change, keep ownership together. If supervision pays across many workers, investigate [lighter delegation](0005-assignments.md). A small comparison cannot establish safety equivalence.

Retain scenarios, counterexamples and measured outcomes for future planning. Show the opportunity cost of using scarce capacity on this work instead of another ready Change. Keep selection a reasoned decision under the owner's priorities. No fixed model ladder follows from this experiment.

## Owner decision · 19 December 2026

> I think this is simply premature at this point, our corpus is too small. (Nonexistent under the new pipeline in fact.)

Defer the comparative evaluator and autonomous experiments. The owner agreed to [audit attribution](../plans/commissioning.md) and retain outcomes from ordinary deliveries first. Use Magnum development after readiness to collect real examples of successes, corrections, missed defects and supervision cost. This requires no extra model invocations. Keep deterministic Journeys separate. Revisit the comparison when representative cases exist and the original inputs and later challenges can be reconstructed. Neither a staffing rule nor provider spending is authorized by this decision.
