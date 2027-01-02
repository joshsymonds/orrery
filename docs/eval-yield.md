# Pooled yield by Discovery specialty

Call `yield.Score` in `internal/eval/yield` with one `yield.Study` per frozen scenario and split.
It returns one `yield.Row` per answer, sorted by review ID, or an error with no rows.
Scoring runs offline. The caller supplies the assignments, canonical issues and independent
adjudications. The scorer checks consistency and provenance presence. It cannot verify the
evidence, infer issue identity from prose or detect a mixture of scenarios.

## Preparing a study

- Use one opaque `Profile` per distinct model, effort, route and harness tuple. Reuse it
  across specialties. Each profile may have at most one review per assigned axis. Use
  [specialist](eval-specialists.md) assignments from `bench.Axes` for reviews and the
  same vocabulary for the axis responsible for each issue. Generalists are ineligible.
- Review IDs and issue IDs each have their own study-wide namespace. Finding IDs are unique
  within a review. IDs and profiles must be nonempty UTF-8 without control characters
  or surrounding whitespace. Matching is exact and case-sensitive.
- Every decision is exactly `yes`, `no` or `unknown`. Adjudicate `Clean` independently for the
  whole case. A clean case cannot have validated issues. An empty pool alone says nothing
  about cleanliness. Grade `SummaryDemand` even for an answer with no findings. Use `no`
  for a known absence of demands and `unknown` when the evidence is missing. Supply nonblank
  `SummaryEvidence` for `yes` and `no`. Evidence is optional for `unknown`. Check the original
  summary before scoring. An empty summary cannot support `yes`.
- Supply only validated issues. Mark a previously established reference `Historical`.
  Every other issue needs at least one supported finding from any specialty. Every issue
  and every finding needs nonblank `Evidence`, including a description of the gap when
  a decision is unknown. The format is unrestricted.
- A finding with `Supported` equal to `yes` must name an existing `Issue` and agree with its
  `Material` decision, including `unknown`. Otherwise leave the link empty. Judge
  `Actionable` and `Demand` independently for each wording. A demand means an unsupported
  mandatory requirement, including one imposed in the summary.
- Reconcile copies of the same claim, anchor and reproduction before scoring. Use one
  `Issue` for supported copies. For repeated unsupported claims within a review, choose
  one original and set each copy's `DuplicateOf` to that original's opaque finding ID.
  Both ends must have `Supported` equal to `no` and an empty `Issue`. The original may
  follow the copy. Self-links, chains, cycles and references outside the review are invalid.
  Leave `DuplicateOf` empty for every other finding.
- Supply measured `WallMS` as a nonnegative integer and finite nonnegative `RoutedUSD`.
  Use nil for missing price. Zero is a measurement. In JSON, supply `"Findings": []` for
  a review with zero findings. Empty lists of references or reviews are also valid.

## Reading a row

`ID`, `Profile`, `Axis`, `Clean`, `SummaryDemand`, `WallMS` and `RoutedUSD` carry through.
All ratios with zero denominators are nil (JSON `null`). Rates are fractions from 0 to 1.

| Submission measure | Counting rule |
|---|---|
| `Submitted` | All findings, including repeats. Equals `Supported + Unsupported + Unresolved` for support decisions yes, no and unknown respectively. |
| `OtherAxis` | Supported findings linked to a different axis, including repeats. |
| `Duplicates` | Each extra supported finding for the same issue within this review, plus each unsupported copy with a `DuplicateOf` link. |
| `Precision` | Count distinct supported issue IDs across all axes and divide by `Supported + Unsupported - Duplicates`. Unresolved findings stay outside both counts. One supported issue and an unsupported claim reported twice give 1/2. |
| `Actionable`, `UnknownActionable` | Yes and unknown counts over all submitted findings. `Actionability` divides yes by `Submitted - UnknownActionable`. |
| `Material`, `UnknownMaterial` | Yes and unknown counts over all submitted findings. These describe the raw decisions. Only supported links can earn issue credit. |
| `Demands`, `UnknownDemand` | Yes and unknown counts over every finding plus one summary decision. |
| `CleanRestraint` | Only for `Clean` equal to `yes`. An unsupported finding or a proven demand in any finding or summary fails. Otherwise any unresolved finding or unknown demand leaves restraint null. Silence with a known demand-free summary passes. |

## Assigned-axis recovery

Count each issue on the review's assigned axis once in `Issues`. A supported link from
that review earns one `Hits` credit per distinct issue. A report from another specialty
can establish the issue for the pool but earns no recovery credit on this axis.

| Measure | Counting rule |
|---|---|
| `PooledRecall` | `Hits / Issues`. A silent review scores zero when there are opportunities. |
| `UniqueHits` | Hits no other profile reviewing this same axis recovered, including historical hits. |
| `MaterialRecall` | `MaterialHits / MaterialIssues`, restricted to issues with known yes materiality. `UnknownMaterialHits` and `UnknownMaterialIssues` report the unknown subset separately. |
| `WallMSPerMaterialHit`, `RoutedUSDPerMaterialHit` | Divide each review total by `MaterialHits`. Missing price also leaves the dollar ratio null. |
| `LeaveOneOutRecall` | `LeaveOneOutHits / LeaveOneOutIssues` after removing nonhistorical issues supported solely by this profile from both counts. Check contributors across **all** specialties. Keep historical issues and issues another profile supports. |

For example, a profile's controls review recovers one historical issue and one new issue.
Its rigidity review alone finds a third controls issue. With no other contributors, pooled
controls recall is 2/3. Withdrawing the profile's contributions removes both new issues,
including the miss, so leave-one-out recall is 1/1. If another profile's rigidity review
also finds the third issue, leave-one-out recall becomes 1/2. Neither rigidity review
earns a controls hit. This comparison measures sensitivity to pool membership. Issues
that every profile missed and history omitted remain unobserved.

## Run the comparison

Keep scenarios and repeats separate. The [queue bridge](eval-queue.md#blind-and-adjudicate-one-completed-discovery-queue)
checks native trial seals and reconstructs the blind packet before joining adjudications.
Use `vada eval pooled --input study.json` on its private output. The CLI writes one JSON array,
does no model work and accepts no live flag. Keep the input and the review-to-profile mapping
private until the decisions are frozen.

Collect every submitted finding and retain historical items as proposals. Have independent
readers group claims by trigger and observable consequence. Review the underlying evidence
without model names, prices or votes. Record the narrowest substantiated claim and resolve
multiple descriptions of the same issue to one ID. A finding contributes at most one issue.
Document compound claims and partial matches. Do not count mere similarity or agreement
as validity. Hold disputed evidence apart from a negative decision. Check summaries for
unnecessary mandatory rules even on reviews with no findings.

The denominator covers known opportunities only. Compare the full and leave-one-out results
to detect contributions that change the comparison. An unusually valuable unique discovery
also changes that denominator. Show unique discoveries separately and use independent
[defective and clean arms](eval-scenarios.md#opt-in-paired-controls) to measure sensitivity
and restraint without relying on the pool. Keep raw counts and unknowns with every rate.
Report separate rows for each specialty. Use multiple independent Designs before inferring
a routing preference. Repeated runs on one source tree share blind spots.

This approach adapts [TREC pooling](https://trec.nist.gov/about.html) and the
[NIST group withdrawal analysis](https://trec.nist.gov/pubs/trec14/papers/TERABYTE.OVERVIEW.pdf).
