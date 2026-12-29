# Native Goals implementation record

The agreed base is `752b90e15ae23fe3b5751cd5650847c46a126a14` (v0.89.0). This independent Change is outside
Delivery. The branch incorporates the v0.89.1 observation ledger at `13107fb4ec3590181184498f6dd42fd640856c19`.
The branch also incorporates v0.90.0 durable execution at `93ec9b2f9b4c2c0ea97a0d992bb00daf9e0ce676`.
See [owner commands](reference.md#native-goals) and [controller boundaries](architecture.md#goal-reconciliation).

## Decisions

* Keep the objective distinct from the initial prompt. Only explicit establishment grants continuation. The owner
  can leave a window open. A delegate stays within the caller's limits. A Director's investigation requires a
  deadline or duration and a read-only step in the commissioned workspace.
* Keep identity, mandate, operations, evidence and the observed cursor in the controller. A stale write fails.
  The next worker reads the same history. A dependency is the ID of a directly commissioned step. Its end is the
  durable fact, including when it arrived before the wait. Reconcile from the existing cron timer and turn wakes.
* Use one explicit evidence-backed worker decision. Preserve ordinary step checks and an independent structured
  result. Time includes waits, pause and controller downtime. Read attributed token increments from the usage trace.
  Primary requests take precedence over assistant reports and summaries for a turn. A summary cannot establish
  how many distinct requests occurred.
* Treat pre-existing provider work conservatively. Admission requires the managed launch marker stored at creation.
  If the holder was reattached with unknown launch settings, inspect and retire any provider Goal in its original
  interface, then explicitly commission a new session with the remaining absolute deadline and unused tokens.
  Already admitted Vada Goals retain the original window on reattachment. No native record is deleted.
  Managed Codex sets features.goals=false. Claude receives a narrow Skill(goal) deny rule and Vada handles
  the explicit owner slash command. This rule alone cannot prove disablement of a built-in evaluator. There is
  no global configuration change. Antigravity and Muse use the existing bridge and report completions through it.

## Evidence

All Goal runs below use isolated stores and scripted peers. Calls count top-level provider user requests.
The scripted peer issues no evaluator request. The local reference trace of standalone harnesses was used for
comparison only. Unknown usage, elapsed time or price is shown as unknown, never inferred from test runtime.

| Journey | First observed failure | Expected and observed | Disposition |
| --- | --- | --- | --- |
| Ordinary vs continued | CLI returned unknown tool goal_set | 1 vs 12 worker calls, 0 vs 11 continuations, 0 evaluator calls | Prose did not complete the Goal. Explicit evidence did. |
| Delegated step | step_start refused unknown goal | 2 calls, 1 continuation, 1 checked done handoff | A prose return left work open. The final structured status and passing check were read through step_status. |
| Owner and worker | session start rejected --goal. Slash command left empty state. | Owner controls and restart retain pause. Repeated establishment uses one identity. Forged instruction, stale revision, self-cancel, self-extension and foreign reads refused. | Shared CLI and MCP tool table |
| Dependency restart | No Goal API at base | 2 initial calls, 0 while waiting, 1 continuation, 3 total, 0 duplicate starts | Duplicate wait and daemon restart, then real step end. Parent cancellation retired delegated work in 2 total calls. |
| Limits | No usage projection. Undated sample did not belong to the window. | 1 worker call, 0 continuations, 100 tokens (40 input, 30 cache read, 10 cache write, 20 output) | Partial evidence retained at the limit. Replayed Codex observation counted 1 request and 48 tokens including 15 cached, billed price unknown. |
| Clock and failure | No state machine at base | Controlled 60 s working, 3540 s waiting, 100 tokens. Earlier 1 h deadline won over 2 h duration. 3 empty calls, 2 continuations. | Blocked on error or lack of progress, paused on interruption, denied expired resume. |
| Provider and clients | Codex flag and Claude deny rule absent. Web list showed only Parser. | Both launch fixtures include targeted controls. Web checks passed 2725 tests. Android debug assembly, lint and JVM tests passed. | No device deployment or live inference. |

The evidence does not establish live provider exclusivity, a physical host failure mid-write, or migration of an existing third-party Goal. Those remain distinct
from the scripted restart and cancellation evidence.

## Upgrade

A disposable PostgreSQL 18 controller provisioned from v0.89.1 passed the repository cutover comparison of all
41 existing tables. Only public.goals was added. This was a newly provisioned test source. No live data was copied.
That comparison covered the Goals schema change alone. It predates the Vada namespace change.
For a schema change, plan a separate [stopped-controller cutover](../internal/store/postgres/README.md#cut-over-to-a-new-schema),
verify the copy, preserve the source and activate the matching configuration and binaries together.
Upgrade participating hosts before enabling Goals there. Publication alone does not perform activation.

## Independent review and correction

The single read-only opus-high review of `f89679e064976456ff8c85797b1ff368be952890` ran as
`fcb6e06a2871655b56ffd70f27b53b56`. I accepted all six findings. The first three blocked release.
The reviewer reproduced the first five in a disposable copy and identified the sixth by inspection.
One correction round addressed these and the compatibility failures from the first broad check.

| Finding | Correction and observed result |
| --- | --- |
| Lost cron and child events | Hold unrelated fires and collect finished siblings. The test first omitted the sibling, then recorded both IDs in one continuation. Three initial calls, zero waiting calls, one continuation. A store fixture checks held and released cron and step events. |
| Interrupted dispatch | Recover numbering from the committed prompt and retain its write ID on detach. The immediate restart test first timed out, then completed three calls including two continuations. A separate store fixture replays the unsaved receipt twice. |
| Stranded blocker | Preserve error checks and permit checked non-success returns. The blocked return initially timed out. The caller now receives one blocked handoff in three total calls. |
| Lost resume | Explicit resume commits a marker read by quiet-session recovery. Interrupt, resume, restart and progress yield three calls. |
| One lifetime Goal | Preserve history and operation fingerprints across identities. A second set initially failed. Cancellation, new establishment and slash amendment now succeed. Child authority references the commissioning identity. |
| Reused delegated budget | Reserve child tokens in the opening transaction. With 100 tokens, a first 60-token grant succeeded, a second was refused and exactly two provider calls occurred. Allocation does not inflate measured consumption. |

The scripted Director fulfilled a Design with an outstanding investigation. Five normal Delivery calls plus one
investigation call ended with Delivered and a cancelled child. No extra turn was needed. All sixteen isolated Goal
integration tests passed three consecutive runs. The earlier broad run also exposed mismatched managed Claude
arguments and strict event decoding. Updated fixtures check the added deny rule and the event schema carries
managed launch, revision and resume changes. The v0.90.0 integration retained worker scopes and prepared worktrees.

A seventeenth integration journey exercised an exhausted delegated budget. Initially the caller could not read
the result field after Stop. At 80 input plus 20 output tokens the child now retains its schema-checked partial
result for step_result and ends without success. The shutdown test also exposed a wait for host cleanup during
the scheduler drain. Starting step shutdown before joining that drain released it. The limit, blocker, dispatch
restart and shutdown cases passed three further runs together.
