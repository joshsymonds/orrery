# One controller through delivery and fulfillment

The [cutover decision](../../decisions/0010-delivery-replacement.md#one-controller--19-december-2026) supersedes the two-build comparison in [the first merge](merge.md). At `7cc2ada56` on Vermissian, a clean worktree ran `scripts/test-journeys prove private-delivery` with Go parallelism set to four. Each world started with empty PostgreSQL. The owner device, controller, fleet processes, Git operations and isolated publication ran against deterministic model peers. The greeting project specified assessment at release and fulfillment. The fixture used the built-in workflow.

| Scenario | Starts | Prompts | Input bytes | Participant commands | Discoveries | Proof runs | Package gates | Changed gates | Seconds |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Ordinary | 4 | 5 | 71,903 | 63 | 20 | 4 | 1 | 0 | 19.23 |
| Test parsimony specialist | 5 | 6 | 83,302 | 68 | 20 | 4 | 2 | 2 | 20.65 |
| One competing push | 6 | 7 | 101,079 | 92 | 28 | 6 | 2 | 0 | 22.99 |
| Broken merge | 5 | 6 | 77,789 | 44 | 8 | 2 | 2 | 0 | 16.79 |
| Two competing pushes | 8 | 9 | 130,134 | 121 | 36 | 8 | 3 | 0 | 23.92 |
| Interrupted reviewer | 5 | 6 | 94,564 | 63 | 22 | 4 | 1 | 0 | 17.91 |

All six verdicts passed. The Director starts once and handles two turns. The planner, engineer and independent reviewer each start once. A new merge requires a release integrator and fresh review. A broken merge stops publication. Replacing an interrupted reviewer costs two more discoveries and preserves the physical measurements. The participants' command count includes information requests. Go test counts and proof launches describe different aspects of those same runs and overlap.

Elapsed times include setup and teardown under concurrent load. Prompt bytes are measured at the participant interface. These tests cannot measure provider cache hits, prices or the quality of an unscripted review.

Orrery's own policy has 69 obligations across 16 bindings, including task assessment. [The admission test](../../../internal/enginehost/delivery_project_test.go) reads both project declarations. The greeting numbers apply to its smaller policy. Neither this comparison nor deployment submits a live Change.

The Director made one extra read compared with the earlier run at `023e17128`. It checked that all three physical captures had separate broker grants. The unmodified target used one checkout, three direct test invocations and one package gate. The four recipe runs covered the accepted claim and the named test at release, then the same obligations against the combined delivered result. The 20 discoveries include repeated inventory and authority reads. They remain visible in the budget.

## Default reviewer roster

At `e6223196a`, `scripts/test-journeys all` passed 37 scenarios with 474 checks and eight isolation controls in 119.62 seconds. Two variants in the same run show the cost of the reviewer selection.

| Greeting | Starts | Prompts | Input bytes | Package gates | Discoveries | Proof runs |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Comparison | 4 | 5 | 72,121 | 1 | 20 | 4 |
| Default roster | 9 | 10 | 103,431 | 2 | 20 | 4 |

The five extra starts cover floor, conformance, integration, security and release review. The independent verifier also reads their findings. The default roster exercised both the task gate and the Done gate. Each had a separate resource grant. The test exposed a mismatch between the worktree and project identifiers used to record those grants. Both records now use the project, and execution stays in the worktree.

A preceding combined run reached session closure on the interrupted proof case and failed before reporting verification of the published checkout. Its focused rerun and the full run above both passed. The earlier trace did not isolate the failed read. Retain this case in concurrent testing.

## Release and recovery checks

The real-daemon release test reproduced a stop after a writing step. The controller tried to prove the step’s new commit with an integrator receipt for a merge that never ran. A second regression reproduced the same stop after a genuine merge. The [selection](../../../internal/store/release.go) now keeps the selected candidate alongside the head reached by the contiguous sequence of passed release steps. The [merge checks](../../../internal/interpret/release_ordinary_gate.go) belong to the selected merge. The [reviewer](../../../cmd/orreryd/proofrelease.go) sees the current head and the revisions the earlier observations describe. Removing the merge receipt or changing the publication history invalidates the proof.

At `14bdbd855`, all six isolated delivery scenarios passed again, including interruption, a broken merge and two competing pushes. The real-daemon tests also checked a successful writing step and a failed step. Four interruption fixtures had told the planner to skip every reproduction. Running the base reproduction restored their ability to exercise recovery without relaxing the requirement for observed output.

To repeat the targeted checks in the development shell, run

```sh
go test -race -count=1 -run '^Test(ReleaseRunsStepsThroughRealOrreryd|ReleaseStepNotDoneStopsRelease|IntegrateKill.*|IntegrateAfterInboxCutover|ReviewKillSigkillResumesReviewFromStore)$' ./internal/integration
go test -race -count=1 -run '^Test(ReleaseReviewAfterWritingStep|OrdinaryMergeRecoveryChecksAuthorityAndSelection|ProtocolSkewUpdatesRelease)$' ./cmd/orreryd ./internal/interpret
scripts/test-journeys prove private-delivery
```
