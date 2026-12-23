# Measuring delivery on integrated revisions

21 December 2026 · [Tracker](../../plans/delivery-rebuild.md) · [Decision](../../decisions/0013-demonstrated-behavior.md)

Base `862c6d91d` (v0.87.17). The planning commit `bf1a85a5a` has the same controller. These are real, isolated PostgreSQL Journeys with scripted participants. Private publication never updates the live repository or the paused provider trial. The examples measure the controller given these decisions. They cannot predict how often a live model makes each decision.

Run the commands below from the repository in the development shell. Set `ORRERY_JOURNEY_OUTPUT` to an absolute directory to keep the per-case JSON traces. The numbers below separate process starts, prompts and physical work. Elapsed time and prompt bytes are samples under varying concurrent load. No speedup is inferred.

## A1 · What actually worked

At `c854f7e42` the deliberately wrong integration counter failed six of seven observer tests. It credited daily after a maintenance-only merge. At `9038d2509` the observer checks out the exact commit independently, builds it offline and runs two CLI examples with fresh homes. A build or execution error invalidates the observation. Wrong output loses that example. Run `go test -race -count=1 -run '^TestObserveReports' ./internal/journeys/released`.

At `344153596` the Journey walks the private origin's first-parent history and matches each merge to the actual writer commit. The ordinary detour produced these observations.

| Integrated change | `daily` prints `morning, evening` | Default prints exactly one `hello` |
|---|---|---|
| Renderer repair | No | No |
| Daily report | Yes | No |
| Weekly report | Yes | No |
| Accounting repair | Yes | No |
| Greeting | Yes | Yes |

The weekly dependency control swaps weekly and accounting. In both cases daily needs only the renderer. The order checks use a held accounting writer and actual Git ancestry. The observer reconstructs behavior afterward and cannot itself unblock a writer. Each completed history costs five additional observer builds and ten executions of the resulting program. These are separate from the controller's verification work.

Run `scripts/test-journeys prove detours`. At `e86233931`, ordinary detour, restart, required dependency, long repair and early extraction passed 94 checks in total. Each complete case used one Director (two prompts), two Planner starts, five Engineers and one integrated verifier. Each had one weak baseline, ten focused captures, ten package gates, five integration reproductions, twenty discoveries, four recipe runs and one fresh checkout test. No owner intervention or Warden ruling. The extraction control stops at dispatch.

The original ordinary detour passed 20 checks in 17.63 s with 104,997 prompt bytes. The observed ordinary detour passed 21 checks in 42.32 s with 104,998 bytes and the same controller work. The added check rejects mislabeled, stale, missing, duplicate and regressed observations.

## A2 · What the fast path leaves out

Run `scripts/test-journeys case delivery-policy` and `scripts/test-journeys case delivery-policy-retry`. On the same greeting project, the scripted policy uses task baseline, task gate, isolated pre-fix witness, candidate judgment, the default independent roster, integrated review, private publication and combined fulfillment. It represents these stages, not all 69 project obligations.

At `ebbca259d` a greeting with missing bindings reached fulfillment but failed the new stage check. At `8fc2a00cb` the stages ran and all 30 checks passed. Mutations remove, duplicate, reorder and change the subject of judgments. An early draft of the recovery variant failed when its recovery event was excluded from the observed trace during test development. At `495f462aa` it checks the decision on the complete trace before evaluating the release roster separately.

| Same one-edit workload | Model starts | Verifiers | Specialist reviewers | Discoveries | Recipe runs | Package gates | Prompt bytes |
|---|---:|---:|---:|---:|---:|---:|---:|
| ordinary-delivery | 4 | 1 | 0 | 20 | 4 | 1 | 48,053 |
| delivery-roster | 9 | 1 | 5 | 20 | 4 | 2 | 82,495 |
| witness-command | 12 | 9 | 0 | 46 | 9 | 1 | 93,980 |
| delivery-policy | 17 | 9 | 5 | 46 | 9 | 1 | 128,422 |
| delivery-policy-retry | 19 | 10 | 5 | 46 | 9 | 1 | 159,610 |

Each row has one Director, one Engineer and one Planner except for the last row's second Planner. The repeated identification adds one verifier reading the candidate with three Git commands. The same three direct tests, six claim recipes, three greeting recipes, one Done package gate and one checkout test suffice. The policy case has one fewer package gate than the roster alone because the declared task proof supplies the floor's task gate. Discoveries are calls to the project reporter, not model starts. The five specialists are floor, conformance, integration, security and release.

## A3 · What blocks delivery

The daily-specific dependency control at `3fa0b1846` gives the daily report a duplicate evening. With the broken accounting function, the daily test fails its assertion. In this variant weekly integrates first. Neither agreed example works on the first three merges, daily works on the fourth, and both work on the fifth. This distinguishes a real wait from the needless one below.

At `b54c7ba9a` the accounting writer first retains the last occurrence, then drops repeated entries entirely, then lands the original correct solution. The two gates fail on different output, `[a b]` and `[a]`. Each gets its own triage. Compared with one repair, there are two more package gates (12 total), two more writer prompts on the same process, eight more writer Git commands, two file writes and two judge starts with one Git read each. Daily still has one writer turn and two captures. The long repair independently checks all histories of 18 entries over two IDs.

Run `scripts/test-journeys prove stalls`. The poor split makes daily depend on broken accounting after a correct renderer has integrated. The equivalent weekly consumer can start. The next Planner sees the held Tasks, the failing assertion and the receipts. Both CLI examples fail on the exact private branch revision. Nothing is published. This is a controlled stop at the next decision, not an owner intervention.

The retry control first moves the repair onto the renderer. Its new base, baseline and candidate justify new work. Then it returns that same candidate on the same baseline without an edit. At `e072dea20` on the original controller and again at `4948c90ad` with the CLI observer, the second handoff generates another gate and another capture.

| Stop at the recovery brief | Director / Planner / Engineer starts | Package gates | Accounting captures | Prompt bytes | Elapsed seconds | Working examples |
|---|---:|---:|---:|---:|---:|---:|
| delivery-stalled | 1 / 4 / 3 | 3 | 2 | 119,118 | 17.11 | 0 |
| delivery-stalled-retry | 1 / 9 / 5 | 5 | 5 | 258,813 | 20.64 | 0 |

The second row fails `unchanged-work` and `go-test-invocations`. Four gates and four accounting captures cover the genuinely distinct inputs. There are three failure receipts across only two candidate commits. The Planner role includes the task-level orchestration decisions. Neither case reaches independent review. Each adds one separate observer build and two CLI executions.

The parked Planner explicitly chooses `retry_task`, which reopens orchestration. The Orchestrator chooses `rerun`, which grants another writer attempt. The writer returns done on the same HEAD. Its return gate belongs to that new step. The ordinary capture identity includes the attempt number. The controller therefore treats this as new execution work even though the measured inputs are unchanged. This is different from the identification retry in B1, where a valid successful green receipt already exists on the current attempt.

These scripts demonstrate a mechanism for churn. They do not reproduce every cause of the provider incident. The brief does expose the blocker. An intentionally poor decision can still spend quota.

## B1 · Reconsidering the same evidence

Run `scripts/test-journeys case witness-retry`. At `a34e6e9cb` the new physical work assertion failed even though the model counts passed. An inconclusive identification parked the task. After a Planner retry the controller incremented the capture's rerun number to get a different verifier step. This ran the same command again.

At `57fd4ef52` a matching green receipt survives that decision. The new identification references the previous unresolved step. Its identity survives restart and stays separate from the execution inputs. The receipt alone never grants proof credit. A different capture or an unresolved collection error cannot take this path.

| Observation | Before | After |
|---|---:|---:|
| Direct Go test invocations | 4 | 3 |
| Recipe runs / package gates / checkout tests | 9 / 1 / 1 | 9 / 1 / 1 |
| Director / Planner / Engineer / verifier starts | 1 / 3 / 1 / 10 | 1 / 3 / 1 / 10 |
| Prompt bytes | 153,069 | 153,203 |
| Elapsed seconds | 18.63 | 24.08 |

The pause interrupts the first recovery Planner. The restarted Planner sees the same doubt and authorizes a fresh interpretation. Two identification attempts are intentional. The other verifier starts cover baseline, gate assessments, selections, command reviews and integrated review. The private release and combined judgment still run. Mixed regression, preservation and measurement on one contribution remain open.

## Independent review and remaining work

Fable reviewed the implementation of receipt reuse and separately reviewed the integrated Journey cases. It ran no tests. The production review found no defect and requested three stronger controls. Commit `af379a4a4` covers release of a park followed by a rebuilt Runner over the same store, two Requirements sharing one receipt, and version or base changes. Removing the binding, ignoring a prior witness or salting the execution inputs failed the corresponding controls. Run the focused tests with

```sh
go test -count=1 -run '^Test(ReleasedIdentificationSurvivesRestart|IdentificationRetryAsksOnlyTheUnresolvedLink|RetryIdentificationKeepsOnlyTheMatchingCapture|WitnessIdentity)$' ./cmd/orreryd ./internal/build ./internal/enginehost
```

The restart unit test uses a stand-in for step rows. The two-link test uses real identification and ledger storage with scripted replies and placement. The full `witness-retry` Journey restarts the controller while the Planner is held, before its release decision.

The Journey review led to four changes.

* At `f7a8f2020` the retry case requires exact role and command counts. The trace has nine Planner-role starts, including orchestration. It also independently verifies both returned commits, bases and baseline receipts before comparing the number of executions.
* At `7f58f7ca0` the stalled repair retains the last occurrence. Its witness now prints `[a b]`, distinct from the baseline's `[b a b]`. The earlier compact-adjacent implementation produced the same output as the baseline.
* Six additional read-only command metrics queries in each stalled case compare grants with actual gates, reproduction, baseline and three capture commands. Each command needs a grant without a Warden ruling. A missing, extra or ruled grant fails the admission check at `d64d8f971`. The queries are test instrumentation.
* The offline observer builds in a cleared environment with a fresh home and explicit path, cache and Go settings. An invalid inherited target platform reproduces the earlier dependence on the caller.

The bad split leaves one equivalent consumer open as a control. Blocking all consumers and replacing work with a cosmetic split are additional experiments. The brief's longest chain includes integrated tasks. It is not the current set of waits. The passing renderer's brief shows its exit status without a receipt ID. The CLI observer operates outside the delivery engine.

## Integration runs

Use `scripts/test-journeys prove delivery-rebuild` for all twelve cases with one build. A failing case fails the group and the default suites that include it. No expected failure is suppressed.

At `f611c1a1c` ten cases passed. Besides the reproducible unchanged retry, the restart case timed out once. The fixture killed the controller with two writers active. The new controller became ready, the T5 renderer writer committed and returned successfully, and a gate started. No T5 green capture was observed. The T6 writer was still waiting for the dependent reports at teardown. An isolated run at `f76150863` passed 22 checks in 19.93 s. The interruption remains unexplained. At `7b867adb9` a failure before fulfillment requests one bounded snapshot of public task states before teardown. A later passing run cannot establish that the intermittent stall is resolved.

The reviewed comparison at `7b867adb9` ran with three concurrent cases. The table counts actual processes. Director prompts can share one process, as can successive writer turns. Tool commands are starts by the scripted peers. They exclude controller launches and independent observer work. The Go test count includes capture, recipe, gate and checkout test processes. It excludes builds and CLI example executions. Elapsed time includes setup and teardown.

| Journey | Result | Model starts | Peer commands | Go tests | Package gates | Prompt bytes | Seconds |
|---|---|---:|---:|---:|---:|---:|---:|
| `delivery-detour` | Pass | 9 | 99 | 31 | 10 | 104,999 | 37.72 |
| `delivery-detour-daily-required` | Pass | 9 | 101 | 31 | 10 | 105,719 | 27.89 |
| `delivery-detour-extract` | Pass | 4 | 9 | 0 | 0 | 55,423 | 15.68 |
| `delivery-detour-long` | Pass | 9 | 99 | 31 | 10 | 105,760 | 29.52 |
| `delivery-detour-repairs` | Pass | 11 | 111 | 33 | 12 | 118,938 | 32.32 |
| `delivery-detour-required` | Pass | 9 | 101 | 31 | 10 | 105,709 | 47.03 |
| `delivery-detour-restart` | Fail | 5 | 12 | 4 | 1 | 63,665 | 240.1 |
| `delivery-policy` | Pass | 17 | 131 | 14 | 1 | 128,422 | 47.72 |
| `delivery-policy-retry` | Pass | 19 | 134 | 14 | 1 | 160,057 | 39.04 |
| `delivery-stalled` | Pass | 8 | 25 | 10 | 3 | 119,066 | 14.93 |
| `delivery-stalled-retry` | Fail | 15 | 29 | 15 | 5 | 258,599 | 20.53 |
| `witness-retry` | Pass | 15 | 109 | 14 | 1 | 153,203 | 43.55 |

Ten cases passed. The retry case passed the separate input identity, gate admission and brief checks. It failed exactly the two expected assertions. This failure also affects the all, sad and remaining selections. The restart case did not reach its verdict. Its counts describe partial work.

The second concurrent restart failure again followed a successful T5 writer turn after the restart. The final owner view still showed T5 and T6 open at the implementation stage with the running indicator. T2, T3 and T4 remained planned. The physical test counter recorded one package gate and only the initial three baseline commands. It does not establish the gate exit or whether its result reached the controller. The next experiment should correlate the restored step, gate grant, gate completion and builder wake on one event trace. Keep both writers alive through the interruption. Do not serialize the suite or raise the timeout to turn it green.

The focused Runner, store and identification checks passed after integration. `just preflight bf1a85a5a` passed on `dc5c855da`, which adds formatting and documentation to the comparison revision. No live Change, project release or deployment was used. These are development checks, with the full merge and release checks still due at cutover.
