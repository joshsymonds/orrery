# Where the engine decides • 2026-12-21

I traced production Go from model returns through checks, persistence and the next
scheduled action at `9ae8317d6`. Except for the daemon, paths are under `internal/`. The standard is
[decision 0009](../../decisions/0009-delivery.md). The controller establishes
authority, identity and measurements. The receiving reviewer judges what the
evidence establishes. The Director judges the combined delivery.

The reported 676 verifier steps, 34 planner turns and five commits with one tree
motivate this audit. These local reproductions do not identify which paths ran in
that incident or explain the missing shipment.

## Confirmed and fixed

* **Lost failure and repeated review** (`027131fef`). `enginehost/epicservice.go`
  selects the task reviewers. After green, `build/decidereview.go` treated a
  completed review containing both a failure
  and a separate undetermined assertion as no verdict. The runner scheduled the
  same reviewer again and stored zero reviews. Repetition could advance past the
  finding. `failedWithFindings` now preserves the explicit failure, as
  `kinds/review.go` already does. `AddTaskReview` retains the step and findings.
  The configured verifier decides each finding. Verify-off still records
  unverified confirmations. See `TestPassMixedReviewVerifiesFailureWithoutRepeatingReviewer`.
* **Lost explanation** (`2000b210e`). `enginehost/stepverdict.go` accepted
  `#1`, but `enginehost/evidencejudge.go` matched only literal assertion text and stored
  generic result evidence. `judgeFailsReason` now uses the gate's citation
  matcher. `enginehost/evidencerun.go` consumes this through `judgeNext`.
  `build/reprojudge.go` and `interpret/reprojudge.go` consume it through
  `ReproJudgeVerdict`. The verdict stays intact.
  See `TestJudgeCarryVerdictReasonStored`.
* **Needless measurement** (`508a475e1`). Outside fulfillment,
  `enginehost/proofstage.go` replaced reuse with run even after a successful
  execution and a decisive negative receiving assertion. `tryReuse` now retains
  the receiver's failure. `commitSelection` files its review and queues no run.
  Doubts still trigger measurement. `store/proofprior.go` checks producer
  success and compatibility. `store/proofstages.go` checks the receiving links.
  Settlement can be negative. `interpret/proofintegration.go` still requires two
  successes, as do ordinary task gates in `enginehost/taskproof.go` and release
  credit in `interpret/proofrelease.go`. See `TestPriorCheckReceivingFailure` and
  `TestCompositionRejectsPriorWithFailedAssertion`.

## Controls to keep

| Class | Production decision and consumer |
| --- | --- |
| Authority | `store/deliverydecide.go` routes the Director's judgment to `store/deliveryproof_judgment.go` for current snapshot, distinct Requirement rulings, citations and positive coverage. `store/deliveryblueprint_judgment.go` protects reserved owner observations. Every Requirement must hold. `enginehost/ordinarymetadata.go` consumes fulfillment for session closure. Shipping alone cannot grant it. |
| Authority | `interpret/reviewers.go` limits scope decisions to owner rulings for conformance and release prompts. `kinds/closure.go` requires the selected owner's exact structured finding ID for decision closure. Otherwise a verifier judges closure. |
| Authority and safety | `interpret/shipper_judgment.go` checks offered members and reconsideration against the queue. `enginehost/fleetdecision.go` rechecks allowed actions and current capacity. `fleet/inventory.go` enforces provider and budget bounds independently. |
| Required work | `interpret/ordinary.go` uses `kinds/verify.go` and `kinds/ordinary.go` to force always, unresolved, omitted and incoming-main gates. Planner validation preserves reproduction coverage and defers Requirement capture. `interpret/decide.go` consults `ClosesPlan` to save a planner turn after declared completion, landed work and coverage checks. |
| Mechanical | `enginehost/ordinaryselection.go` can force the first required measurement with known inputs and no eligible alternative. It grants no credit. `enginehost/proofstage.go` still checks freshness, independence, integrity, scope and applicability before reuse. |
| Review safety | `interpret/release_rereview.go` requires full review when the change may have moved. Otherwise the integrator can carry individual verdicts. The daemon in `cmd/orreryd/proofrelease.go` calls `enginehost/proofrelease_review.go` for integrated review. It checks duties, challenge sources, claim indexes and contradictions between blocking challenges and clean success. It leaves reasons open. |
| Mechanical | `enginehost/stepverdict.go` checks assertion positions and failure citations. Agent gates judge requested runs before finishing. `kinds/triage.go` checks quoted lines against output before allowing an environment or flake retry. A matching quote establishes provenance only. |

## Remaining risks and ownership

* **Review policy.** With only uncertainty, task review still follows
  `build/repeats.go` and may discard candidate findings. Change review
  (`kinds/review.go`) records uncertainty and verifies accompanying findings.
  `kinds/gaps.go` distinguishes reviewer uncertainty from verifier gaps and
  exempts cost rulings. Resolve the task policy explicitly before treating
  uncertainty as terminal. Refused or absent triage becomes `change` with an
  explanation in `JudgeTriage`, used by `interpret/triage.go` and
  `interpret/step_gate_triage.go`. Preserve denial of automatic retry while
  distinguishing missing judgment from blame.
* **Ingestion.** `store/questions.go` checks disclosure by substring. Listing
  `security-10` can satisfy disclosure of `security-1` despite exact closure
  authority. Render structured IDs. `fillAssertions` can replace a model's
  assertion alias while leaving a citation to that alias. Bind citations to
  positions before rewriting, especially for repeated labels.
* **Witness and selection.** `proof/witness.go` checks exact report quotes,
  named tests and before/after evidence. `pinnedLiteralGap` can also read an
  incidental `name=value` in a conclusion as an output requirement.
  `enginehost/proofmodel.go` constrains execution by command exit and missing
  coverage, and reconstructs exclusion hints from reason text. Actual exclusion
  depends on measured discovery. `enginehost/proofstage.go` can ask again on the same
  manifest after an unresolved exclusion. `enginehost/proofassessment.go` splits batches
  on differing host request reasons and isolates fresh or independent work.
  Measure those calls separately before changing review boundaries.
* **Progress and recovery.** `enginehost/stepjudgeloop.go` compares writer
  trees, gatherer reasons and a constant for other readers. Rewording can
  prolong gathering and a changed read-only answer can still stop on its
  second unmet verdict. `enginehost/steploop.go` bypasses this for agent gates, return
  checks and unjudged steps. `enginehost/steptestruns.go` and `planner/runner.go`
  normalize output or failure text, risking collisions. `build/tries.go`
  classifies failures using rendered reasons. `build/exceptional.go` deduplicates
  handoffs by text prefix. Prefer recorded identities and measured changes.
  `planner/runner.go` accepts a wait or question for every woken task.
  `store/waits.go` checks wait conditions and `store/tasksplit.go` checks claim
  partitioning separately. Check dependency
  continuity across both. `holdStopped` uses an engine pause reason, so preserve
  hold authority when separating control signals from prose.

Focused tests used isolated fixtures and scripted decisions. Stage filing and
composition rejection were exercised separately. No live replay or integrated
delivery run was performed.
