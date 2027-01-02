# Calibrate a binary judge offline

Use this report to check one proposition at a time, such as whether a reviewer demanded an
unsupported limit. It reads recorded probabilities and reference labels. It makes no model
calls, needs no credentials and changes no grades. See the [rubric plan](eval-rubrics.md)
and [campaign guide](eval.md) for how to collect independent evidence.

## Try the synthetic example

From the repository root, with the evaluation CLI installed, run

```sh
vada eval calibrate --input internal/eval/calibration/testdata/synthetic.jsonl
```

The [seven rows](../internal/eval/calibration/testdata/synthetic.jsonl) exercise two judges.
They share one calibration family with two counterfactuals. Both groups should report
`Validation: "manual"` and null thresholds. On holdout, both have a row for `hidden-limit`,
even though B has no probability or charge. Only A has `missing-contract`, whose reference
is unresolved. This appears in `Comparisons[0].Holdout.OnlyA`.

## Prepare a frozen evaluation

1. Define the bounded question and evidence construction. Have two readers independently
   label the proposition and cite the decisive observation. Retain their reasons separately,
   adjudicate disagreements and leave unsettled cases unresolved. Hide labels, model identities,
   prices and other verdicts from each judge.
2. Split whole Designs or synthetic families before fitting. Keep siblings, repeats and
   paraphrases together. Use development for debugging. Run separate reports for synthetic,
   historical and fresh evidence. Give all judges identical packets, IDs and repeat numbers.
3. Pin each model and version. Record every intended case, including unavailable answers.
   Keep real inputs and reports private and outside Git. Save a calibration-only report
   before inspecting holdout. Freeze the rows, split manifest, models, question, evidence
   construction, policy and resulting thresholds.
4. Run again with those exact rows plus the untouched holdout. The command recomputes
   the fit from calibration rows alone. Compare the policy and each group's thresholds
   with the saved report. Audit errors, disagreements, unknowns and a random sample of
   apparent successes. Retire cases used to revise instructions to development and use a
   fresh holdout for the next version.

```sh
umask 077
vada eval calibrate --input /private/calibration.jsonl > /private/frozen.json
vada eval calibrate --input /private/calibration-and-holdout.jsonl > /private/validation.json
```

## Input contract

Use a nonempty UTF-8 JSON Lines file, one object per line. All nine keys are required with
the exact spelling shown. Blank lines, duplicate or extra keys and trailing values fail the
whole input. Strings must be nonempty with no surrounding whitespace or control characters.

| Key | Value |
|---|---|
| `ID` | Blind case ID, including the repeat when applicable. One ID belongs to one cluster across the file. |
| `Cluster` | Independent Design or family. A cluster can occur in only one split, across all models, criteria and versions. |
| `Split` | `development`, `calibration` or `holdout`. |
| `Model` | Exact pinned judge identifier. Include any settings needed to distinguish profiles. |
| `Criterion` | One binary proposition. True is the yes answer, which may describe a defect. |
| `Version` | Pin for the question, reference definition and evidence construction. Change it when these change. |
| `Label` | Independent reference, `true`, `false` or `null` for unresolved. |
| `Probability` | Judge's probability of yes in [0, 1], or `null` for missing evidence or answer. |
| `USD` | Nonnegative measured cost for this row, or `null` if unknown. Zero means measured zero. |

There can be only one row per (ID, Criterion, Version, Model). For a given
(ID, Criterion, Version), the label must agree across judges, including null. The importer
checks declared identities. The evaluator must verify that the packets match, the model
pins are real and the clusters are independent.

## How thresholds are chosen

Each (Model, Criterion, Version) gets its own fit. Only calibration rows with a known label
and probability can influence it. The report publishes the empirical rules in `Policy`.

- Search `Reject` from 0.01 through 0.49 and `Accept` from 1.00 down to 0.51 in steps of
  0.01. At or below Reject means no. At or above Accept means yes. Abstain in between
  or on a missing probability. This grid keeps 0.5 undecided and satisfies the
  [scorer's positive lower bound](../internal/eval/score/match.go).
- By default require **at least 20 distinct clusters for each decision direction**. Allow at most
  **5% wrong yes among yes decisions** and **5% wrong no among no decisions**. Also
  apply the 5% limit to distinct clusters on each side. A cluster counts as wrong for
  that side if any of its decisions on that side is wrong. This prevents correct repeats
  from hiding errors across families. At the minimum, one wrong cluster uses the budget.
- Maximize decided labeled rows subject to those limits. The sides are disjoint, so each
  can be optimized independently. Equal probabilities stay together. For equal coverage
  prefer the lower Reject and higher Accept. If either side has no feasible cutoff, return
  null `Thresholds` and abstain on both sides.

The defaults are proposed starting values. Set `--min-clusters` to a positive integer and
`--max-wrong-yes` and `--max-wrong-no` to fractions between 0 and 1. Each direction uses
its limit for both individual decisions and clusters, during fitting and holdout. Rerun the
same options on both files. Choose a stricter yes budget when acting on a false positive
would be particularly costly. Set the budgets before inspecting results. For example,

```sh
vada eval calibrate --input /private/calibration.jsonl --min-clusters 40 --max-wrong-yes 0.025 --max-wrong-no 0.05
```

## Read the JSON report

`Groups` are ordered by criterion, version and model. `DevelopmentRows` counts excluded
rows. `Calibration` and `Holdout` each summarize decisions under the same thresholds.

| Field | Interpretation |
|---|---|
| `Rows`, `Clusters` | All supplied rows and distinct clusters in this split and group, including unknowns. |
| `ActualYes`, `ActualNo` | Known reference counts including abstentions. |
| `Yes`, `No` | Each gives labeled `Decisions`, `Wrong`, `WrongIDs`, `ErrorRate` (Wrong / Decisions), `Clusters` and `WrongClusters`. Correct decisions equal Decisions minus Wrong. |
| `AbstainedYes`, `AbstainedNo` | Abstentions by reference label, including missing probabilities and manual decisions. |
| `Coverage` | (Yes.Decisions + No.Decisions) / (ActualYes + ActualNo). Rates with zero denominators are null. |
| `Unknown` | `YesIDs`, `NoIDs` and `Abstained` for unresolved references. Review confident answers here separately. They earn no correctness credit or penalty. |
| `MissingProbabilityIDs` | Absent predictions across all labels. These already count as abstentions. |
| `KnownUSD`, `MissingUSD` | Sum of recorded charges (null if none) and count of unpriced rows. Includes unknowns and abstentions. A partial sum cannot establish total spend. |

For example, two wrong yes decisions out of 17 yes decisions give an error rate of 2/17.
Inspect the no and abstention counts separately. A judge probability describes its prediction for a single case. Estimate accuracy from
adjudicated decisions.

`Validation` is `manual` when calibration could not fit both sides. Otherwise the frozen
holdout result is `over_budget` if any observed error limit was exceeded, `insufficient`
if either side lacks the chosen minimum of independent clusters, or `within_budget` if both checks pass. `Diagnostics`
lists failures including sparse evidence even when a budget was exceeded. A fitted threshold
remains visible when validation fails. Keep unsupported decisions manual. These sample
checks provide no confidence guarantee, especially after threshold selection.

`Comparisons` pairs models only within one criterion and version. For calibration and holdout,
check the `Shared` count and the `OnlyA` and `OnlyB` ID lists. `MatchedA` and `MatchedB`
recompute the summaries on identical holdout IDs using each model's own frozen thresholds.
`DisagreementIDs` includes different dispositions on those IDs, including abstentions and
unresolved references. An omitted row creates a gap. A null probability retains the pair.
An input cannot reveal cases omitted by every model. Compare against the split manifest
and inspect cluster counts before interpreting differences. The report selects no winner.

## First specialist pilot

On January 1, 2027 we evaluated three pinned judges on two propositions. For each proposition
we used 24 synthetic families for calibration and a disjoint 24 for validation. Each family
supplied opposite examples in the same split. A second, blinded Astra High reader labeled
the shuffled examples. Two ambiguous identity examples were left unresolved, one per split.
We fitted each judge on calibration only, retained the thresholds and checked they were
unchanged after including holdout. We used the default budgets above.

| Proposition | Judge | Reject / accept | Decided / known on holdout | Wrong yes / yes | Wrong no / no | Outcome |
|---|---|---|---|---|---|---|
| Same issue v2 | Liquid D1.3 Ultra | .35 / .82 | 42/47 | 0/20 | 0/22 | Within budget |
| Same issue v2 | Drex Max v2 | .38 / .68 | 45/47 | 1/22 | 0/23 | Within budget |
| Same issue v2 | Jev 1.16 | .38 / .53 | 46/47 | 1/23 | 0/23 | Within budget |
| Invented demand v1 | Liquid D1.3 Ultra | None | 0/48 | — | — | Insufficient evidence for yes |
| Invented demand v1 | Drex Max v2 | .35 / .69 | 44/48 | 0/20 | 1/24 | Within budget |
| Invented demand v1 | Jev 1.16 | .48 / .52 | 47/48 | 2/22 | 3/25 | Over budget |

The pins were `liquid/d1.3-ultra-20261130`, `nace-ai/drex-max-v2-20261214` and
`typesafe/jev-1.16-20261216`. The 576 requests together cost about $0.0053.
Liquid abstained on more known identity examples. All three gave a confident yes on the
unresolved identity holdout example. Drex missed an unsupported mandatory line width.
Use Liquid as a conservative second opinion on identity and Drex for initial demand
triage. Audit their decisions on real, blind specialist reports before relying on either.

This pilot used short synthetic claims with empty anchor and reproduction fields and
balanced examples of explicit reviewer language. Both the authoring and independent
reading were model-assisted. These results cannot establish owner preferences, real-world
precision at a different class balance, or competence at other criteria. The CLI never
installs thresholds automatically. Keep raw judgments and the separate keys private.

## Specialist judgment protocol

Freeze the case manifest, evidence aliases, judge pins and thresholds before opening
candidate results. Run Astra 6.3 High as a live peer on the same snapshots, prompts,
specialties and repeats. Its answer can miss an issue or introduce an unsupported
requirement. Grade it blind under the same rules as every other answer.

| Question | Reader | Reject at or below | Accept at or above |
|---|---|---:|---:|
| Same issue v2, first pass | `typesafe/jev-1.16-20261216` | .38 | .53 |
| Same issue v2, independent check | `liquid/d1.3-ultra-20261130` | .35 | .82 |
| Invented demand v1 | `nace-ai/drex-max-v2-20261214` | .35 | .69 |

Jev surfaced all 15 previously adjudicated matches in a replay of 33 archived
reports. Liquid surfaced 12 and abstained on three. Earlier screening used Jev,
and the other pairs lack confirmed negative labels. This supports trying Jev first.
It gives no independent estimate of recall. Liquid made fewer decisions with zero
observed errors on known synthetic holdout examples. Drex was the only demand
reader within budget. Treat these as triage roles pending a blind audit.

1. Export `eval blind --summaries`. Keep the crosswalk, reference key and raw
   transcripts private. Inspect excerpts for identity leaks. Give both identity
   readers the same [v2 claim pairs](eval-questions.md#calibrate-campaign-matching)
   without the other reader's prediction. Retain each reader's probabilities,
   version and charges separately. Use separate `eval questions` batches for
   independent evidence. A campaign `judge` record represents one reader.
2. A missing or intermediate probability is an abstention. Inspect abstentions,
   disagreements, multiple possible matches, unmatched and novel claims blind.
   Audit a blind sample of agreements and rejections too. Check the underlying
   evidence for support and scope independently of identity. A match proposal
   needs one accepted reference with all alternatives rejected. Preserve unknowns
   when evidence is insufficient. Record adjudicated grades by blind ID.
3. Check Findings **and summaries** for invented demands. Give Drex the relevant
   specification, applicable constraints and proposed restriction. Identify the
   choice a mandatory rule would remove. An optional suggestion alone is harmless.
   For example, requiring a new permissions framework needs an authority or a
   demonstrated technical necessity. Missing context leaves the judgment open.
4. Assess other qualities independently. Report assigned-axis recall, precision,
   unsupported claims, clean-control restraint and paired outcomes by specialty.
   Keep verified references separate from historical Closure evidence. For
   engineering, check behavior and preservation, then inspect reuse, idiom,
   quality and unnecessary restrictions. Credit TDD only with observed chronology.
   Keep supplemental checks distinct from the original behavior gate.

Show matched case counts, missing attempts, unresolved grades, wall time, tokens,
routed charges and judge spend alongside each comparison. Keep unknown cost unknown.
Do not combine specialties into a winner or use development cases as fresh holdout
evidence. Recalibrate changed questions or model pins on disjoint families.
