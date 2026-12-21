# Where provider setup waited

21 December 2026, Pacific time. These are observations of `orrery-0668c87/provider-setup-v3`, Plan 5. The Planner removed T4’s three precautionary prerequisites in turn 5, before the controller switched to `f256d4af9`. The Change kept its original base `9beed8f20`. This records the event sequence without attaching personal data, sessions or production storage to a test.

## Why an interface waited

| Local time | Observation | Consequence |
| --- | --- | --- |
| 13:43:09 | Change created | Shared interface T4 originally waited for three maintenance Tasks. |
| 14:33:54 | Turn 5 removed those edges | Both T4 captures started together. |
| 14:34:21 | Primary check `a0a893c5` finished | New selector found no tests. Go exited 0. |
| 14:34:53 | Additional check `a6054758` finished | Four controls passed. Session selector found no tests. Go exited 0. |
| 14:40:00 | Controller stopped during build call 200 | The rollout interrupted the pass. Its entire duration cannot be attributed to any single proof. |
| 14:42:38 | T4 parked over the first exit status | T4 waited through work on other Tasks. |
| 14:47:46–14:51:51 | Planner turn 8 identified both observations | It asked to continue and retained the planned failing example. |
| 14:51:51–14:52:24 | Check `118bc2a0` ran the additional command again | Same revision, argv, task generation, phase and proof position as `a6054758`. |
| 14:52:24–15:02:22 | Build call 256 occupied the Change for 598 seconds | T4 parked at 14:54:58. T11, T12 and T13 parked at 14:57:17, 14:59:48 and 15:02:22. |
| 15:02:22–15:04:20 | Turn 10 claimed those four wakes together | T4’s wake had waited 444 seconds. |
| 15:04:23 | First T4 writer started | 30m 29s after the dependency change. |

The first pair ran in parallel. The initial reduction stopped at the first park after advancing the proof position. Releasing that hold incremented the rerun index at the **next** position. The rerun therefore produced a different check identity for an already measured control. The writer later ran the new test and exposed the missing protocol fields in command c1671. Only that later result demonstrated the intended defect.

The old build loop visited tasks in order and awaited proof work inside each visit. A single durable host call owned the batch. While it ran, the interpreter skipped the entire Change, including pending Planner wakes. The timing above includes review and discovery work. It does not measure database query latency in isolation.

## Why generation waited

Command c1672 used an absolute path inside Vermissian’s checkout. The runner on Gnomon had its own checkout. It could start the project environment, but the nested command named a file that did not exist there. The corrected c1673 used a repository-relative executable.

| Local time | Fleet admission |
| --- | --- |
| 15:07:59–15:14:24 | Fleet Warden step `b820bb75` had one older offer and reported an API reconnect. It completed on the first return. Its immutable input did not contain c1673. |
| 15:08:25.927 | c1673 arrived. |
| 15:09:47 and 15:11:53 | Host Warden observed work waiting for fleet decisions. Local headroom could not authorize a placement. |
| 15:14:26–15:14:38 | Fleet Warden step `e1357f10` saw c1673 and approved Gnomon. |
| 15:14:39.686–15:14:41.595 | The command launched after 373.759 seconds and finished successfully in 1.909 seconds. |

The 385 seconds measure the entire earlier step. The reconnect report alone cannot apportion that time among provider, transport and controller. The actionable defect is that unrelated offers had to wait for it. A host admission cannot substitute for the fleet ruling.

## Regression boundaries

* Count actual test invocations at the process boundary. Deliver the two baseline receipts together. No exit status by itself proves the new behavior or permits publication.
* Hold a proof assessment open. Observe another Task moving and the Planner receiving a wake without releasing the held assessment. Check restart, stale authority and duplicate work separately.
* Hold one fleet ruling open and submit another request. Require distinct claim ownership, normal admission, fresh capacity accounting and no duplicate grant.
* Use separate origin and destination checkouts. Verify the exact executable used and the refusal or routing of a path that exists only on the origin.

Compare causal order, command counts and model starts. Elapsed time on a local fixture cannot predict production latency.

## Private reproduction

Run `just journeys ordinary-controls`, `just journeys ordinary-satisfied` and `just journeys witness-split` separately. These use PostgreSQL, real processes and a private repository. The model replies are scripted. The first case stops at the writer assignment. It counts physical test starts beneath the capture commands. It makes no assertion about publication time or Warden throughput.

| Observation | Original controller (7dc8c91ae) | Revised controller (34b904af6) |
| --- | --- | --- |
| Planner starts before assignment or stop | 3 | 1 |
| New selector invocations | 1 | 1 |
| Preservation control invocations | 2 | 1 |
| Writers receiving both receipts at the base | 0 | 1 |

The first case lets the original Planner continue once, then rejects further unexpected work. The revised Planner predicts specific stable output for each successful measurement. The second case omits that prediction and observes reassessment with zero writer starts. The third retains splitting at an unexpected success. These counts measure routing and reuse. The new test must still demonstrate the missing behavior before the implementation.
