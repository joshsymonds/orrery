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
