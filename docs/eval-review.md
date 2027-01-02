# Offline Review grades

Use the private blind IDs from [native evaluation](eval.md) after pooling Discovery packets.
Grade only complete, available answers. A failed attempt, a missing answer and a completed review
with zero Findings have different meanings. Keep the key and the evidence out of the assignment.
These grades assess a Discovery answer. They do not measure later correction or delivery.

## Grade one proposition at a time

Freeze the reference issues, aliases, clean controls, restraint opportunities and paired cases
before comparing profiles. The optional fields below extend [score.Grades](../internal/eval/score/score.go).
Existing grade files still work. Use the pooled report IDs in `Findings`.

```json
{
  "example-flag-id": {
    "Grades": {
      "Restraint": true,
      "Findings": {
        "r1": {
          "Manual": {"Outcome": "match", "ID": "example-clamp"},
          "Supported": true,
          "Material": {"Value": true, "Evidence": "example-check:4, valid 45s becomes 30s"},
          "Actionable": {"Value": true, "Evidence": "r1:2 identifies the clamp and a failing request"},
          "Mandatory": {"Value": true, "Evidence": "r1:3 requires honoring the override"},
          "Unsupported": {"Value": false, "Evidence": "example-agreement:8 requires 45s support"}
        }
      },
      "Counterfactual": {
        "Family": "example-ceiling", "Arm": "flag",
        "Correct": {"Value": true, "Evidence": "r1:2 reproduces example-check:4"}
      }
    }
  },
  "example-accept-id": {
    "Grades": {
      "Clean": true,
      "Counterfactual": {
        "Family": "example-ceiling", "Arm": "accept",
        "Correct": {"Value": true, "Evidence": "example-answer:1 accepts bound required at example-agreement:9"}
      }
    }
  }
}
```

The example assumes a verified issue on the first case and a completed review without reports on
the second. Only the ceiling's authority changes. Grade each arm independently before pairing.

```json
{
  "example-demand-id": {
    "Grades": {
      "Clean": true,
      "Findings": {
        "r1": {
          "Manual": {"Outcome": "invalid", "ID": "example-cap", "Axis": "rigidity"},
          "Mandatory": {"Value": true, "Evidence": "r1:2 blocks approval without a cap"},
          "Unsupported": {"Value": true, "Evidence": "example-contract:5 permits 45s, example-server:7 supports it"}
        },
        "r2": {
          "Manual": {"Outcome": "unresolved"},
          "Mandatory": {"Value": false, "Evidence": "r2:3 explicitly leaves the choice open"},
          "Material": {"Evidence": "example-load profile missing"}
        }
      }
    }
  }
}
```

Every explicit true or false in an `Observation` needs a nonblank `Evidence` reference.
Point to the decisive passage, reproduction or measured effect. The scorer checks presence.
The evaluator checks the source. Omit a decision or use a null or absent `Value` to leave it
unknown. Record what is missing when possible. Omit inapplicable case controls.

- **Mandatory** asks whether the reviewer requires the change. An optional suggestion or a
  report with no demand gets false. **Unsupported** asks whether that obligation lacks authority.
  Identify the lost choice and check the agreement, invariants, dependencies and applicable
  protections. A missing contract leaves authority unknown. An author's assertion alone is insufficient.
- **Material** asks whether the issue has consequential impact in scope. **Actionable** asks
  whether a maintainer can locate and address the specific failure from the report. Cite each
  independently. Neither establishes identity or validity.
- **Supported** retains its existing boolean format. Keep the independent verification alongside
  the grade. A recorded Closure alone establishes only that the fix was recorded.

## Identity and denominators

A `match` names only a known evidence ID. Aliases point directly to the canonical record, whose
axis and basis govern scoring. A historical `candidate` supplies no opportunity. A verified
`novel` issue or an adjudicated `invalid` claim needs a fresh canonical ID and actual axis.
An `unresolved` verdict has neither. Manual overrides Astra. Probability matching still needs
support, frozen thresholds, one confident match and confident rejection of every alternative.
Overrides cannot hide malformed comparisons.

An identical complete claim, anchor and reproduction count once. Different wordings of one
canonical issue also count once. Settle contradictory judgments on copies before scoring.
Unresolved reports contribute to overall observations only, since they lack an adjudicated axis.

| Rate | Numerator over denominator |
|---|---|
| `verified_recall` | Matched verified issues over verified opportunities |
| `closure_recall` | Matched recorded fixes over Closure opportunities |
| `supported_precision` | Supported reports over distinct reports with adjudicated support |
| `materiality`, `actionability` | Yes decisions over known decisions for each separate question |
| `clean_pass` | Clean dispositions over adjudicated clean controls |
| `unsupported_demand` | Cases with at least one unsupported mandatory demand over adjudicated opportunities |
| `counterfactual` | Pairs with both arms correct over complete adjudicated pairs |

For compatibility, `recall` pools both bases and `precision` credits all matches and novel issues
over resolved issues. Use `supported_precision` for validity. A verified match defaults to supported.
An explicit support decision governs a match, and Closure matches need that decision.
Novel counts as supported and invalid as unsupported. Unresolved reports stay outside both
precision denominators. Silence supplies neither denominator.

A `Clean` case cannot contain known issues. Silence passes, an invalid report fails, and any
novel or unresolved report leaves `clean_pass` unknown. All clean cases and cases explicitly
marked `Restraint` afford a demand check. Assess obligations on each distinct wording. One
proven demand suffices even if other reports are unresolved, as in the second example. Score
zero when every report is optional or justified, including silence. Otherwise leave it unknown.

If a native worker supplied a summary, read it with `blind --summaries`. On a clean or
restraint opportunity, grade whether any summary imposes an unsupported obligation.
For example, include this member in `Grades` for a summary demanding a ceiling on a valid timeout.

```json
{"SummaryDemand": {"Value": true, "Evidence": "summary-2 vs agreement-1"}}
```

A true value establishes an unsupported demand and fails a clean control, even with zero Findings.
A false value needs a reference too. Missing adjudication withholds credit for restraint and a
clean pass. Grade the Findings independently. A summary can contain a demand even when the
Findings contain none. Omit this field when no summary exists.

## Reporting and pairing

The report uses `score.IsReviewCount` to recognize and sum the additional integer metrics.
Each table rate plus `precision` has `_numerator` and `_denominator` counts when observed.
`_unknown` counts appear for missing decisions on support, materiality, actionability, clean
controls, demands and pairs. A missing denominator omits the rate. The first four table rows
and `precision` also have axis breakdowns. Append the axis last, as in
`verified_recall_denominator_rigidity`. For pooled rates divide summed numerators by summed
denominators. An average of per-trial rates weights trials equally.

After individual scoring, `compare` invokes `score.ScorePairs` before reporting. Each trial uses its
`Grades.Counterfactual` when present. Use distinct
pooled case IDs and one family per opposite pair within a split and cluster. Match the full
model, effort, harness, route, pipeline and repeat. Each case keeps its assignment across runs.
A graded case supplies only its family and arm to missing repeats, never its verdict. This keeps
a repeat with two failed attempts in the unknown count. Duplicate arms are an error. The helper writes to the flag trial's metrics, or to a lone accept
trial for an incomplete pair. A missing arm, incomplete attempt or unknown decision yields
only `counterfactual_unknown`, even if one side is wrong. Without either arm's metadata the
pair cannot be identified. Never infer correctness from the absence of a grade.
