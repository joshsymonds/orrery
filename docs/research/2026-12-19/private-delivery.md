# A private delivery in five prompts

19 December 2026 · [Caller inventory](../2026-12-18/ordinary-delivery.md) · [Plan](../../plans/readiness.md) · [Replacement decision](../../decisions/0010-delivery-replacement.md)

The disposable PostgreSQL controller published the greeting once and the Director judged the combined result in the original conversation. The CLI in a fresh clone printed `hello`. The owner accepted the agreement and Plan through the normal client. There was no live Change, provider call, fleet update or production release.

## First paired run

On Vermissian at `2056eae4540c121092e8654bdb82de1f68568fa6`, both cases passed 25 checks. Each row below compares a single private run. Timing includes setup and teardown and excludes the parent build.

| Observed work | Existing agreement | Private agreement |
|---|---:|---:|
| Model processes | 51 | 4 |
| Prompts | 61 | 5 |
| Prompt bytes | 507,795 | 93,032 |
| Participant commands | 169 | 62 |
| Recipe discoveries | 63 | 24 |
| Proof runs | 11 | 4 |
| Actual Go test commands | 17 | 9 |
| Mandatory package gates | 1 | 1 |
| Publish commands | 1 | 1 |
| Publication checks | 2 | 2 |
| Warden rulings | 0 | 0 |
| Additional owner interventions | 0 | 0 |
| Elapsed seconds | 23.21 | 11.65 |

The red run on the original route reached fulfillment and failed the named decision sequence. Removing the intermediate planner call initially exposed a request for missing Task proof. A later rehearsal reached publication and stalled when the collector waited for answers from the Director while attention waited for collection. A previous counter accepted any reviewed Go invocation as a recipe. Negative cases now exercise wrong argv, argument boundaries and the wrong command environment.

The [private agreement](../../../internal/journeys/director/ordinary.go) explicitly commissions an integrated reviewer. It disables the five separate defaults for this case. The [pinned policy](../../../internal/journeys/project/ordinary.go) commissions release and fulfillment checks and claims. The package gate is mandatory. An unbound command gate of the only Task with no dependent reviewer is owned by integration when the same gate must run there. Separate proof bindings still take precedence. The old agreement and reviewer roster remain the control. This changes the policy under evaluation. It does not establish that a single reviewer can replace every reviewer in another project.

## What the controller asked for

1. In the owner conversation the Director proposed the agreement. The client accepted it. Acceptance started work without another Director prompt.
2. A fresh planner chose the writer, Task, gates and reproduction. Successful integration closed the Plan from its persisted selection. An incomplete batch or missing receipt needs a recovery decision.
3. The controller measured the failing named test before assignment. The engineer read that receipt, verified the worktree base and committed the fix and CLI example. The controller ran the candidate check and kept its output.
4. Integration ran the mandatory package gate and replayed the new tests against the old implementation. The independent verifier inspected the actual diff, destination, receipts and scoped proof records, then returned separate judgments. Publication remained subject to release authority and postconditions.
5. The original Director read the post-publication measurements, judged each and reread the delivery before fulfillment. The owner projection had to show closure and the final reply. A later run at `720a29eca` added assertions for the transcript and for the destination revisions before this final turn.

### What still repeats

The nine Go invocations comprise three direct captures (baseline, candidate, and the candidate tests over the baseline), one package gate, four recipe executions and one independent checkout test. The recipe executions cover the named member and accepted claim at two different boundaries. The counts overlap. A proof run and the Go test it starts are two views of the same work. The 24 discoveries are still real work. Preserve freshness and authority on both sides of a judgment before changing them.

The scripted participants have no token bill or provider cache. Prompt bytes exclude tool results, including the Director's individual assessment pages. A tool may require another inference in a real harness. The figures give no estimate of cache hits, billed inference or review quality. The planner and integrated review account for most of the remaining prompt bytes.

## Reproduce

Run these cases from the development environment on a host that supports the isolated Journeys world. They build the real programs and use private Git and PostgreSQL. The commands print a fresh report directory. Reports retain timing, event identities, byte counts and verdicts. Raw prompts and command outputs stay in the world.

```sh
scripts/test-journeys case delivery-proposal
scripts/test-journeys case ordinary-delivery
scripts/test-journeys case ordinary-refusal
scripts/test-journeys case ordinary-skip
scripts/test-journeys case ordinary-satisfied
scripts/test-journeys case ordinary-restart
scripts/test-journeys prove private-delivery
```

The [counterexample](../../../internal/journeys/suite/ordinary_refusal_test.go) turns the CLI example into an unused function. The package and named test pass. The reviewer must find the missing executable example. The owner must see the Change stop without publication or fulfillment. The case ends at that handoff. It does not establish automatic repair.

The skip case challenges a planner's reason for omitting a selectable check. The reviewer sees the same diff used for the agreement and must stop publication. The already-satisfied case starts with a passing named test. The planner must see the unexpected result before an engineer starts. Both cases end at the handoff.

The restart case interrupts an in-flight review after capture. The new controller has to recover both claims together. It needs a fresh verifier decision and two discovery calls to reestablish the bindings. The four recipe executions, nine Go commands, package gate and publication counts must stay the same. This covers one interruption point. An uncertain start or a lost verdict after review still needs its own exercise.

The final command checks the tagged private implementation separately. The ordinary cases require both a specially built controller and the private environment setting. The comparison uses the existing controller. Keep the private world isolated from live work.

The [process and tool expectations](../../../internal/journeys/suite/ordinary_budget_test.go) are specific to a scripted change with a stable target. A real recovery may require new decisions. Before any cutover, challenge movement of the destination, changed permissions and concurrent work. Test held-out defects and the actual repository's mandatory policy. Preserve the old revision, active work, history and rollback.
