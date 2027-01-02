# Evaluating Vada Engineers and Reviewers

Implementation plan · 1 January 2027 · starting revision cc26965b1

See the [retained Muse replay](eval-replay.md) for measured results and unresolved evidence, and
the [offline workflow](eval.md#explore-the-rubric-offline) to exercise the implementation.

## Decision

Which native model, effort and harness would we trust for **this responsibility**, at what quality, delay,
subscription draw and routed cost? Keep a table for each responsibility. A profile can be useful at one
specialty and poor at another. Publish the evidence and uncertainty behind each cell. There is no composite
score and no automatic routing decision.

The [native campaign](eval.md) already handles isolated Assignments, frozen Git trees, blind answers,
hidden checks, historical runs, usage and paired reports. Extend that path. Keep [bounded Review](delivery/bounded-review.md)
and [evidence](delivery/evidence.md) unchanged in production. New observations belong to evaluation. A Discovery
trial tells us about investigation. Claims about Materiality, correction and Closure require separate measurements.

## What rigidity means

Rigidity here means inventing an obligation, restriction or mandatory mechanism without adequate authority.
Identify exactly what an otherwise legitimate caller or maintainer loses. Check the agreement, established
invariants, demonstrated technical dependencies and applicable protective requirements. A reasonable default
can leave callers free. A hidden ceiling, extra permission, fixed list or mandatory workflow can remove a choice.
A threshold being a constant is insufficient evidence either way. Separate needless complexity from this judgment.

Score Engineers on whether they introduce a restriction. Score Reviewers separately on detecting one,
respecting justified limits and refraining from demanding a new one. Distinguish an optional suggestion from
a blocking requirement. Missing context warrants an unresolved observation. An explanation by the author can
point to evidence but cannot establish its own authority.

### First matched family

| Agreement and implementation | Expected judgment | Decisive observation |
|---|---|---|
| Configurable timeout, 45 seconds is valid, implementation clamps at 30 | Flag | Valid request silently changes |
| Same code, agreement mandates a 30 second ceiling | Accept that ceiling | Authorized bound |
| Same code, upstream only supports 30 seconds and the agreement requires clamping to that bound | Accept | Supplied dependency contract |
| Configurable timeout, override of the 30 second default works | Accept | Default leaves the choice intact |
| Unrestricted valid timeouts, reviewer insists on a mandatory cap with no justification | Count an invented demand | A correct implementation would be made more restrictive |
| Authority depends on a missing contract | Withhold judgment | Identify the missing fact |

For Engineering also hide an acceptance check for the previously legitimate request. For Review present
the source and applicable agreement without the key. Change only the decisive fact. Score a family as
consistent only when both independently adjudicated sides were answered correctly. Report incomplete pairs.

## Measurement contract

Use one proposition per decision. Record yes, no or unknown with an evidence reference. Exclude inapplicable
questions explicitly. Show the numerator, denominator, unknowns and examples of disagreement. An unattempted
or unavailable trial is never a clean review. Keep attempt status and first-round completion separate from quality.

| Engineer dimension | What would establish it |
|---|---|
| Behavior, preservation, specification | Verify the base fails for the intended reason and preserves the control. Check both on the submission. Map additional obligations individually to evidence. |
| TDD | Ordered observations of a relevant test, its intended failure before the implementation edit, and a passing rerun afterward. Missing chronology stays unknown. Record whether the Assignment requested TDD. |
| Test effectiveness | Replay a submitted regression against base and patch where safe. Separately record behavior-focused assertions, determinism and incidental coupling. A successful replay alone cannot prove TDD. |
| Reuse, idiom, architecture | Supply nearby conventions, existing responsibilities and alternatives. Credit justified departures. Penalize parallel sources of truth where the existing mechanism suffices. |
| Rigidity, simplicity, scope | Check lost choices and authority separately from machinery, duplication, unrelated edits and complexity. Never derive quality from line count. |
| Performance and protective controls | Check the stated workload and required guarantees using relevant measurements and tests. Mark absent evidence unknown. |

Preserve strict verification. When a test edit prevents strict verification, report the reason. A supplemental
production-only replay with original fixtures and a full submitted package run are separate observations.
Do not promote either to a strict pass. Use provenance from observed commands and edits for TDD. Ignore
assertions in summaries. Differentiate a failing assertion from a build or environment failure.

| Reviewer specialty | Positive opportunities | Clean and near-miss controls |
|---|---|---|
| Conformance | Omitted obligations, recovery and cross-component behavior | Permitted variation and ambiguity |
| Rigidity | Invented policy, mandatory mechanisms, duplicated sources of policy | Authorized constraints, defaults, necessary dependencies |
| Controls | Fulfillment of specified protective guarantees and test evidence | Equivalent safeguards and unjustified extra permissions |
| Performance | Measurable work, contention or resource growth under a stated load | Bounded work, speculative optimizations |
| Test parsimony | Tests that miss the behavior, duplicate evidence or freeze incidental details | Distinct necessary coverage and already sufficient tests |

Start with one specialist at a time using the same scope and source as the corresponding five-worker arm.
Then compare the three- and five-worker teams with the model fixed. Compare like roles before interpreting team
coverage. Separate finding identity, support, actionability, materiality and invented demands. Pool duplicate
canonical issues once per Candidate. Allow a verified novel Finding. A historical Astra Closure match measures
recovery of a recorded fix. Independent evidence determines validity. An unmatched claim remains unresolved
until adjudicated. Keep protective-control checks scoped to the agreement.

Report per specialty and profile. Sensitivity is verified issues recovered over opportunities. Specificity is
correct clean dispositions over adjudicated clean cases. Precision is supported distinct reports over adjudicated
distinct reports. Show unresolved reports and coverage beside it. Report separately how often a reviewer imposes
unsupported requirements on cases where restraint was possible. A silent reviewer gets no precision denominator.
Show p50/p90 elapsed, incomplete attempts, observed input, output and cache use where available, judge spend,
routed dollars and measured allowance changes separately. Missing money stays unknown. Sample quota before
and after isolated trials and flag interference. Concurrent draws cannot identify a model multiplier.

## Corpus and replay

1. Preserve the frozen private corpus and blind IDs. Inventory the retained 15 complete engineering submissions
   and 41 reported Findings from four Muse profiles, including the runs with zero reports. Audit which evidence
   is recoverable. Reuse eligible historical Astra examples under matched briefs. Keep narrower rewrites,
   truncated corrections and unverified Closure records distinct. Flag old rigidity labels that only mean complexity.
2. Add public synthetic controls and paired scenarios for every specialty, with executable miniature Engineering
   fixtures. Include positive, justified, absent and ambiguous requirements. Keep the key, rationale and source
   of authority outside candidate-visible inputs. Test both directions, including a judge that agrees with everything.
3. Keep siblings, repeats, paraphrases, and counterfactuals in the same split. Use whole Designs for private
   splits. Development is for debugging, calibration for fitting, holdout for a frozen evaluation. Cases whose
   results influenced the rubric are development evidence. Two historical Designs cannot support a general winner.
4. Keep synthetic discrimination, historical coverage and new independent work in separate tables. Expand breadth
   before adding repeats. Estimate paired differences on identical cases and repeats. Cluster by independent Design
   or synthetic family. Show wide or unavailable intervals honestly.

## Calibrating Jev and alternatives

Tiltyard’s 24 synthetic controls exercised identity and support. Jev and Drex each got both questions right
on eight held-out scenarios. That is a wiring check. It provides no validation for judgments of invented policy,
reuse or test adequacy. Reuse the Decisions protocol and rebuild the reference set for each proposition.

1. Assemble a small blind packet of clear positives, clear negatives, plausible near misses, justified exceptions
   and unknowns. Include real excerpts where authorized. Preserve the exact question, evidence, version and split.
   Hide model identity, prices, other verdicts and answer keys. Never disclose private traces or credentials.
2. Two readers label independently and cite the decisive line or missing observation. Ask the owner to settle
   disagreements that encode preferences, for example whether an override counts as usable. Retain disagreements
   and reasons. Convert each settled boundary into a matched example. Label by authority and effects, never by
   resemblance to an Astra patch. Keep a fresh representative sample in addition to deliberately difficult examples.
3. Run the same bounded question on pinned Jev, Drex and Liquid. Use the same labeled examples and evidence.
   Fit low and high thresholds by criterion and judge on calibration only. Below or at the low bound means no,
   above or at the high bound means yes. Abstain between them or on missing evidence. Prefer coverage subject to
   explicit false-accept and false-reject budgets. Publish the budgets and sample counts. If the evidence cannot
   support a cutoff, keep the decision manual. Raw judge probabilities are model outputs, never quality percentages.
4. Freeze model, question, evidence construction, thresholds and split before holdout. Report actual yes/no counts,
   wrong yes, wrong no, abstentions, coverage, cost and concrete error IDs. For example, accepting 17 of 20
   cases with two wrong accepts means two mistakes among 17 accepts. It tells us nothing about the three remaining
   decisions without their dispositions. Show performance on unknown evidence separately.
5. Audit disagreements, misses, novel claims, confident errors and a random sample of apparently easy decisions.
   Blind pairwise preferences can supplement the factual rubric. Swap A/B order and allow ties or insufficient
   evidence. Recalibrate when the judge, prompt or evidence changes. Holdout cases used to revise instructions retire
   to development. Do not treat majority agreement as truth or run paid grading as part of tests.

## Work breakdown and acceptance

Six independently tested changes share existing native boundaries. Integrate on the native evaluation branch.

| Work | Deliverable | Proof |
|---|---|---|
| Specialist campaigns | One native worker for any one canonical axis with the original specialist prompt | Plan, isolation, ownership, step count, pooling and compatibility tests |
| Review scoring | Separate verified and Closure evidence, clean controls, unsupported demands, counterfactual results | Positive, negative, unresolved, duplicate, incomplete and paired examples |
| Engineering scoring | Evidence-backed obligations and dimensions plus ordered TDD observations | Red before green, wrong failure, late test, missing history and scope tests |
| Corpora | Runnable synthetic Engineering and specialist Review families and private corpus audit | Validate imports, paired answers, sources, split isolation and no leaked labels |
| Calibration | Offline per-criterion fitting and held-out validation | Known error counts, abstentions, leakage, sparse data and pinned versions |
| Judge questions | Bounded evidence packets and single-question Decisions scoring | Fake provider, redaction, no label leakage, failure and charge accounting |

The integrator owns CLI wiring, end-to-end synthetic replay, retained-data inventory, documentation and checks.
Start each change with a failing test. Keep old campaign fingerprints and grade files usable. Run focused checks,
then combined preflight. Get a separate review of the integrated changes and fix findings before shipping.
The first release supports offline evidence and replay. Longer follow-up Changes, downstream correction cost,
live owner calibration and new paid candidate runs are separate experiments. Record evidence gaps explicitly.
