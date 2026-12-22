# Measuring delivery on integrated revisions

21 December 2026 · [Tracker](../../plans/delivery-rebuild.md) · [Decision](../../decisions/0013-demonstrated-behavior.md)

Base `862c6d91d` (v0.87.17). The planning commit `bf1a85a5a` has the same controller. These are real, isolated PostgreSQL Journeys with scripted participants. Private publication never updates the live repository or the paused provider trial. The examples measure the controller given these decisions. They cannot predict how often a live model makes each decision.

Run the commands below from the repository in the development shell. Set `ORRERY_JOURNEY_OUTPUT` to an absolute directory to keep the per-case JSON traces. The numbers below separate process starts, prompts and physical work. Elapsed time and prompt bytes are samples under varying concurrent load. No speedup is inferred.

## A1 · What actually worked

At `c854f7e42` the deliberately wrong integration counter failed six of seven observer tests. It credited daily after a maintenance-only merge. At `9038d2509` the observer checks out the exact commit independently, builds it offline and runs two CLI examples with fresh homes. A build or execution error invalidates the observation. Wrong output loses that example. Run `go test -race -count=1 -run '^TestObserveReports' ./internal/journeys/released`.

At `344153596` the Journey walks the private origin's first-parent history and matches each merge to the actual writer commit. The expected observations are:

| Integrated change | `daily` prints `morning, evening` | Default prints exactly one `hello` |
|---|---|---|
| Renderer repair | No | No |
| Daily report | Yes | No |
| Weekly report | Yes | No |
| Accounting repair | Yes | No |
| Greeting | Yes | Yes |

The real dependency control swaps weekly and accounting. In both cases daily needs only the renderer. The order checks use a held accounting writer and actual Git ancestry. The observer reconstructs behavior afterward and cannot itself unblock a writer. Each completed history costs five additional observer builds and ten executions of the resulting program. These are separate from the controller's verification work.

Run `scripts/test-journeys prove detours`. At `e86233931`, ordinary detour, restart, required dependency, long repair and early extraction passed 94 checks in total. Each complete case used one Director (two prompts), two Planner starts, five Engineers and one integrated verifier. Each had one weak baseline, ten focused captures, ten package gates, five integration reproductions, twenty discoveries, four recipe runs and one fresh checkout test. No owner intervention or Warden ruling. The extraction control stops at dispatch.

The original ordinary detour passed 20 checks in 17.63 s with 104,997 prompt bytes. The observed ordinary detour passed 21 checks in 42.32 s with 104,998 bytes and the same controller work. The added check rejects mislabeled, stale, missing, duplicate and regressed observations.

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
