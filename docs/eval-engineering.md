# Engineering evidence

Use this offline rubric with [native campaigns](eval.md) and the [measurement contract](eval-rubrics.md).
For one completed, available Engineering answer, add an optional `Engineering *engineering.Grades` beside
the existing `Grades` under its blind ID. Call `engineering.Score(*assessment.Engineering)` when present and
merge the returned metrics after checking the error. The [scorer](../internal/eval/engineering/score.go)
reads only its argument. It never runs commands, opens references or grades completion.

## Example

This synthetic submission adds a regression for a timeout override. An edit to a protected fixture
prevents strict verification. The submitted package and the production-only replay both pass.

```json
{
  "example-engineering-id": {
    "Grades": {"Scope": 0.8},
    "Engineering": {
      "Obligations": {
        "override-45": {"Outcome": "yes", "Ref": "acceptance-7"},
        "reload": {"Outcome": "unknown", "Ref": "missing-reload-log"},
        "migration": {"Outcome": "na", "Ref": "brief-2"}
      },
      "Scope": {"Outcome": "yes", "Ref": "review-3"},
      "ChoiceLost": {"Outcome": "no", "Ref": "acceptance-7"},
      "RestrictionAuthorized": {"Outcome": "na", "Ref": "review-4"},
      "TDDRequested": {"Outcome": "yes", "Ref": "brief-1"},
      "TDD": {
        "Test": "override",
        "Relevant": {"Outcome": "yes", "Ref": "assertion-1"},
        "Events": [
          {"Order": 2, "Kind": "test_added", "Test": "override", "Ref": "edit-2"},
          {"Order": 3, "Kind": "run", "Test": "override", "Outcome": "intended_failure", "Ref": "run-3"},
          {"Order": 5, "Kind": "implementation_edit", "Ref": "edit-5"},
          {"Order": 6, "Kind": "run", "Test": "override", "Outcome": "pass", "Ref": "run-6"}
        ]
      },
      "Replay": {
        "Base": {"Test": "override", "Outcome": "intended_failure", "Ref": "replay-1"},
        "Patch": {"Test": "override", "Outcome": "pass", "Ref": "replay-2"}
      },
      "StrictBlockedByTestEdit": {"Outcome": "yes", "Ref": "strict-error-1"},
      "Package": {"Outcome": "yes", "Ref": "package-1"},
      "ProductionBehavior": {"Outcome": "yes", "Ref": "production-1"},
      "ProductionPreservation": {"Outcome": "yes", "Ref": "production-2"}
    }
  }
}
```

The example scores one of one resolved obligations with coverage 1/2. It gives `tdd` and
`test_effectiveness` each 1. The original `scope` remains 0.8 and `engineering_scope` is 1.
Only the native path supplies `behavior`, `preservation`, `success` and `verification_available`.
Neither supplemental run can restore those gates.

## Evidence and coverage

Use exported Go field names verbatim and reject unknown members and duplicate keys as in the native
JSON reader. Every top-level Engineering field is optional. A decision has an `Outcome` and a `Ref`.
References are stable locators in a private record of the frozen brief, submitted diff, check, trace,
independent adjudication or documented evidence gap. Each should resolve to the decisive observation
or explain the missing fact or exclusion. Keep raw output, secrets and identifying details out of grades.
IDs and references must be nonempty without surrounding whitespace or control characters.

For a single proposition, `yes` and `no` yield 1 and 0 with `<metric>_coverage` equal to 1.
An explicit `unknown` yields only zero coverage. Use `na` for inapplicable questions. It and omitted fields
produce no metric. Omission cannot distinguish an uncollected decision from an exclusion in the report.
Freeze the opportunities and include explicit unknowns across profiles. Retain the input for audit,
including disagreements. A malformed grade returns an error and no metrics.

`Obligations` maps each additional specification ID to one decision on whether it holds. Preserve the
mapping from ID to exact requirement and expected check in the held-back key. Include every planned
obligation once. The scorer cannot discover omitted obligations or detect aliases. For a nonempty map
the only count keys are `obligation_yes`, `obligation_no`, `obligation_unknown` and `obligation_na`.
The report validates and sums all four as counts. All other outputs are rates in [0,1].

- `specification` is yes / (yes + no).
- `specification_coverage` is (yes + no) / (yes + no + unknown).

A zero denominator omits that rate. Rates are per answer. Pool the counts first to compute an
obligation-weighted rate across answers.

## Individual decisions

| Field | Metric | Question and evidence |
|---|---|---|
| BehaviorFocused | `behavior_focused` | Do the assertions exercise the agreed behavior? Cite the assertions and brief. |
| Deterministic | `deterministic` | Are results repeatable under the stated conditions? Cite runs or controlled inputs. |
| IncidentalCoupling | `incidental_coupling` | Would a permitted implementation fail the test over an incidental detail? |
| Reuse | `reuse` | Does the solution reuse sufficient mechanisms or justify a departure? Cite alternatives. |
| Idiom | `idiom` | Does it follow relevant local conventions or justify departing? Cite nearby code. |
| Architecture | `architecture` | Does it respect existing responsibilities and sources of truth? |
| Simplicity | `simplicity` | Is the machinery needed? Compare a sufficient alternative and check duplication. |
| Scope | `engineering_scope` | Are edits relevant to the Assignment? Check the actual diff against the brief. |
| ChoiceLost | `choice_lost` | Did a caller or maintainer lose a concrete choice? Cite the affected case. |
| RestrictionAuthorized | `restriction_authorized` | Does the agreement, an invariant, dependency or protective requirement justify that loss? |
| Performance | `performance` | Do measurements meet the requirement at the stated workload? |
| Controls | `controls` | Does evidence establish the specified protective guarantee? |
| TDDRequested | `tdd_requested` | Did the Assignment ask for TDD? Cite the brief independently of the trace. |
| StrictBlockedByTestEdit | `strict_blocked_by_test_edit` | Did the native verifier reject a test edit? Cite its recorded reason. |
| Package | `package_pass` | Did the full submitted package pass with submitted tests? |
| ProductionBehavior | `production_behavior` | Did the behavior check pass on production changes alone with original fixtures? |
| ProductionPreservation | `production_preservation` | Did the preservation control pass on that same replay? |

A yes can identify a problem. There is no combined grade. `invented_restriction` is 1 for a lost
choice with independently established lack of authority, 0 for a retained choice or a justified loss.
Unknown loss or missing authority for a loss leaves it unresolved. A working default preserves the choice.
An author's explanation alone cannot establish authority. Line counts establish none of these judgments.

Keep the pinned base, intended failure, passing preservation control and fixture protections of
[native verification](eval.md#engineering-verification). Record supplemental commands, exact inputs and
results separately. Use unknown for an inconclusive or unavailable check.

## Observed chronology and independent replay

Choose one focal regression per measurement before grading. Bind its `Test` ID to the same assertion,
inputs and invocation scope across observations. Use a separate ID for a different test. Supply `TDD.Relevant`
as a decision about the regression's relevance to the intended change. Cite observed tool edits and command
results in `Events`, each with a distinct `Ref` and positive integer `Order` from the source chronology.
Include the first relevant implementation edit and all intervening changes to the focal assertion.
Omit unrelated production edits. Never infer order from an answer summary, final patch or later replay.

- `test_added` records an observed introduction and `test_edit` a change to a test. Both require `Test`.
- `implementation_edit` records a production change for the focal behavior. Leave `Test` empty.
- `run` requires `Test` and `Outcome`. Only runs carry outcomes. Use `intended_failure` for the expected
  failing assertion, `pass` for observed execution and success, or `other_failure`, `build_error`,
  `environment_error` or `unknown`. An exit code alone cannot identify the assertion.

With relevance established, `tdd=1` requires an observed test addition or edit, an intended failure
as the last focal run after that test change before the first implementation edit, and a passing rerun
afterward without an intervening test change. An observed introduction after implementation with no earlier
focal observation yields `tdd=0`. For these two resolved cases `test_after` is 0 and 1 respectively and
shares `tdd_coverage`. Ties, reversed order, irrelevant tests, wrong failures and incomplete sequences
leave the question unresolved. Supply an empty event list for missing history. Exclude with relevance `na`.

For `Replay`, independently run the submitted regression against base and patch where safe. Use the same
run outcomes with distinct references. `test_effectiveness` is 1 for intended failure then pass and 0
for other pairs of conclusive results (pass or intended failure). Missing sides, mismatched tests and
inconclusive results give zero coverage. Replay contributes no chronology. The evaluator must verify
provenance, completeness, test identity and failure classification before ingestion. The scorer checks
the supplied structure and ordering and cannot authenticate the underlying records.

## Cross-testing and follow-up changes

For a matched comparison, freeze the starting tree, task, runtime, effort, allowed edits,
tests and intended control failures before collecting submissions. Keep the original fixtures.
Use the [database and Git runtime](eval-runtime.md) only where the fixtures require it.
A setup failure or a broken check is a reason to hold that comparison. Preserve both the
failed attempt and the repair, with the affected inputs identified.

For each new test, replay it against the base and the originating patch before applying it
to peers. Verify the assertion describes required behavior and distinguishes those revisions
for the intended reason. A test coupled to one solution's internals cannot grade another.
Report a matrix of qualifying tests by submission, including unsupported combinations.
Separate post hoc discoveries from frozen gates. Keep package results and production-only
replays separate from strict behavior and preservation. A successful replay cannot prove TDD.

To measure maintenance effort, freeze a small follow-up brief and an independent behavioral
check. Give each fresh engineer one anonymized implementation and the same new requirement.
Balance engineer assignment and order across implementations. Measure baseline viability,
follow-up success and preservation, edits to previously unrelated responsibilities, elapsed
time and routed charges. Compare equal task and runtime conditions and keep failed attempts.
Do not turn edit size into a quality grade. A fresh task can expose duplication or an
unnecessary permission rule even when every original test passed.
