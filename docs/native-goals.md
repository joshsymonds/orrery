# Native Goals implementation record

The agreed base is `752b90e15ae23fe3b5751cd5650847c46a126a14` (v0.89.0). This independent Change is outside
Delivery. The branch incorporates the v0.89.1 observation ledger at `13107fb4ec3590181184498f6dd42fd640856c19`.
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
* Treat pre-existing provider work conservatively. A newly established Goal requires a fresh managed process.
  If the holder was reattached with unknown launch settings, inspect and retire any provider Goal in its original
  interface, then explicitly commission a new session with the remaining absolute deadline and unused tokens.
  Already admitted Orrery Goals retain the original window on reattachment. No native record is deleted.
  Managed Codex sets features.goals=false. Claude receives a narrow Skill(goal) deny rule and Orrery handles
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

The evidence does not establish live provider exclusivity, an actual Director reaching Delivered during a child
dispatch, a physical host failure mid-write, or migration of an existing third-party Goal. Those remain distinct
from the scripted restart and cancellation evidence.

## Upgrade

A disposable PostgreSQL 18 controller provisioned from v0.89.1 passed the repository cutover comparison of all
41 existing tables. Only public.goals was added. This was a newly provisioned test source. No live data was copied.
The schema digest changes. During a separate maintenance window, follow the
[stopped-controller cutover](../internal/store/postgres/README.md#cut-over-to-a-new-schema), verify the copy,
keep the source intact for rollback, and activate the new configuration and matching binaries together.
Upgrade participating hosts before enabling Goals there. Publication alone does not perform activation.
