# 0002 · Keep the comparison and reuse the observation

17 December 2026 · Agreed direction · [Decision index and source](README.md)

> We must establish both that the thing wasn't done, then that the thing was done, and that must be documented for us somewhere. I want screenshots or CLI captures.

## Decision

Preserve the evidence behind each Requirement so the owner and an independent reviewer can inspect it later.

| View | What belongs there |
|---|---|
| Before | A capture on the actual base demonstrating the gap, including absence of a new capability. |
| Expected | The agreed reference, scenario, assertion and relevant owner decisions. |
| Delivered | A comparable capture on the candidate and, when required, the running release. Label the revision and environment. |
| Verdict | What the difference establishes, who judged it, what remains uncertain and links to the originals. |

Use screenshots, terminal transcripts, traces or comparable measurements. For a behavior-preserving change, document what stayed the same. If the base already satisfies the claim, record that fact and reassess the work. A broken test environment cannot demonstrate a missing feature.

## Why

Repeating a command in every stage wastes resources. Keeping only its exit status loses the comparison. Preserve the observation, including the inputs, toolchain, environment, outputs and authority needed to judge reuse. Several claims can cite it and receive different verdicts. Match live work before scheduling more.

Reopen affected claims when inputs, assertions, interactions, freshness or independence requirements change. An identical command line alone cannot establish equivalence. Preserve mandatory gates, independent samples and actual release postconditions. See the [audit](../research/2026-12-17/delivery-path-audit.md) and [verification proposal](../plans/verification-work.md).
