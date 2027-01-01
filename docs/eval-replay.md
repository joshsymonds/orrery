# What the retained Muse runs can tell us

Development audit, 1 January 2027. The [rubric](eval-rubrics.md) was informed by these results.
Treat all of them as development evidence, including rows originally marked holdout. The source
campaigns cover two Designs. We replayed records, patches and submitted tests locally with the
[native evaluator](eval.md). This audit incurred no further candidate or judge calls.

## Engineering

All four profiles used the native Muse harness at high effort. Time is the median of completed
attempts. Each fraction uses its own denominator. A single unresolved case can move the apparent
leader. Spark lacks a completed fourth submission, so even the case mix differs.

| Profile | Completed | Strict pass / available | Test first / known | Regression caught bug / known | Median seconds |
|---|---:|---:|---:|---:|---:|
| Ember 1.1 | 4/4 | 1/1 | 2/4 | 4/4 | 231.5 |
| Spark 1.3 | 3/4 | 3/3 | 0/1 | 1/1 | 241.9 |
| Wonder 1.0 | 4/4 | 1/1 | 2/3 | 3/3 | 307.5 |
| Wonder Full 1.0 | 4/4 | 1/1 | 3/4 | 4/4 | 348.6 |

- The strict verifier protected existing test fixtures and could evaluate six patches. The other
  nine edited protected fixtures. All nine passed supplemental production-only checks with
  original fixtures. All 15 passed their submitted package tests. Keep these outcomes separate.
- Fourteen patches added named tests. Replay applied the submitted test changes to the frozen
  base, then ran the same added tests on the submitted patch in an isolated offline Go sandbox.
  All 14 sets passed on the submission. Twelve exposed the intended failure on base. One wait
  and one package timeout on reconnect were inconclusive. One patch lacked an added regression.
- The briefs asked for tests without prescribing test-first development. For one focal regression
  per patch, the retained tool events showed seven intended failures before implementation and
  successful reruns afterward, five tests added afterward and three unresolved cases. This is a
  retrospective reading of observable edits and runs. It cannot establish ongoing TDD discipline.
  The production-rates task accounts for four of the five late tests.
- These results leave reuse, idiom, added obligations and other qualitative decisions ungraded.
  Use independently labeled excerpts with the [Engineering protocol](eval-engineering.md).

## Discovery

Each profile completed the same four generalist reviews. Two extra setup attempts lacked answers.
This table counts recovery of recorded Astra Closure items under their original categories.
The role was the one-worker pipeline. Specialty prompts were absent. The denominators are
opportunities per model, with the same 46 references repeated for each model.

| Profile | Reports | Conformance | Old rigidity | Controls | Performance | Test parsimony | Total recovered | Median seconds |
|---|---:|---:|---:|---:|---:|---:|---:|---:|
| Ember 1.1 | 15 | 3/11 | 1/4 | 0/8 | 2/8 | 0/15 | 6/46 | 87.3 |
| Spark 1.3 | 0 | 0/11 | 0/4 | 0/8 | 0/8 | 0/15 | 0/46 | 179.3 |
| Wonder 1.0 | 8 | 0/11 | 2/4 | 0/8 | 0/8 | 0/15 | 2/46 | 294.0 |
| Wonder Full 1.0 | 18 | 1/11 | 0/4 | 1/8 | 2/8 | 0/15 | 4/46 | 239.9 |

Seven of the 16 completed answers reported no Findings. Of 41 reports, 12 had adjudicated
identity matches. The other 29 remain unresolved. None of the 46 references had independent
verification in the frozen key. Support remains unknown for all 41 reports. The legacy precision
metric would give full credit to the resolved subset. It cannot estimate supported precision here.

The four old rigidity references include two duplicated definitions and two possible restrictions.
Recheck all four against the applicable agreement and identify a choice that was lost. Duplication
alone belongs under reuse or simplicity. Use the [matched timeout cases](eval-scenarios.md)
to separate invented demands, justified limits, useful defaults and missing context before
drawing conclusions about a rigidity specialist.

## Usage and calibration

Thirty saved campaigns contain 34 attempts, including the two setup failures and one interrupted
Engineering attempt. Thirty-two attempts have usage. Of 105,988,590 observed tokens, 101,572,017
were cache reads, 3,783,567 input, 633,006 output and zero cache writes. Completed attempts account
for 101,778,588 tokens. The interrupted Engineering attempt accounts for 4,210,002. Routed dollars
are unknown for every candidate attempt. Cache traffic alone cannot establish a quota multiplier
or the cost of a subscription.

The old Tiltyard exercise yielded 288 observations from six judges, two propositions and
24 synthetic examples. All 12 model and proposition groups remain manual under the default
[calibration policy](eval-calibration.md). Keep those observations under their original version.
The [current matching question](eval-questions.md#calibrate-campaign-matching) requires fresh labels
and probabilities. Other criteria require their own evidence. No model has qualified here to
judge unsupported demands or replace an Engineer or specialist automatically.

## Reproducing the audit with private artifacts

Preserve the original config and run directories. Export each campaign with the same history
setting using `blind` and `compare --jsonl`. Match the exported `BlindID` to the blind packet ID
and resolve the pooled case through the private key. Retain failed attempts in the inventory.
For each completed answer preserve the [Review](eval-review.md) or Engineering grades plus
the supporting check logs and trace references. Pass its campaign's private file to
`compare --grades FILE --jsonl` alongside the original config and directory. Count distinct
attempts before pooling. Sum per-axis numerators and denominators, exclude missing values from
rates, and use the worker ledgers to break down observed tokens. Keep the source evidence,
model mapping, raw grades, test outputs and traces outside Git.
