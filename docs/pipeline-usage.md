# Pipeline outcome costs

Run `orrery usage --local` on the controller to inspect recorded costs and release status.

```sh
orrery usage --local --design search
orrery usage --local --contract search-results
orrery usage --local --change search-index
orrery usage --local --change search-index --task T3 --json
orrery usage --local --change search-index --requirement R2
orrery usage --local --profile implementer
orrery usage --local --store /example/orrery.db --ledger /example/ledger.db --json
```

`--store` defaults to `$XDG_STATE_HOME/orrery/orrery.db`, or `$HOME/.local/state/orrery/orrery.db`. The reader appends `.postgres` to this path to find the PostgreSQL controller's connection settings. The example reads `/example/orrery.db.postgres` and needs access to the database it names. The SQLite ledger defaults to `ledger.db` beside the selected store path. The command reads both databases without starting services, creating databases or running migrations. The snapshots are independent, so a running step's latest requests may be missing.

Local reports cover the recorded lifetime of the selected work. `--url` and `--days` belong to the separate [remote model totals](usage.md) report. Local filters use exact identifiers and combine by intersection. Use `--design` or `--contract` for the cost of delivery across Changes. `--change` selects one execution. Task labels are local to each Change. A Requirement id is canonical within an agreement and can recur in several Changes. Use a parent filter when comparing the cost of work on that Requirement across the Plan.

## What to count

A Design can cost money before it has a Plan. The unfiltered report and `--design` include a separate `design` row. Its spend counts in the Design and overall totals only. Each step counts at most once.

1. A step linked to a Change counts there, even if it also has a Design link.
2. An explicit Design link takes precedence over the caller. The role shows the recorded activity, such as research, reproduction, discovery or closure.
3. For a step without either link, such as a comparison commissioned with `step_start`, the caller must have been the working conversation of exactly one Design when the step started. The role is `commissioned` when the step has no recorded role.

The report checks all Designs before applying filters. It starts with each Design's initial conversation (the opening writer for a standalone Contract) and applies each handoff from its recorded second. The step's own session supplies its costs. The report excludes the Director's conversation itself.

The unfiltered report shows **Unattributed steps** (`unattributedSteps` in JSON). This counts steps without a Change or explicit Design whose caller was absent, matched no Design or worked on several. Their costs are excluded from all totals. Filtered reports omit this controller-wide count. Use the remote model totals to check overall spend.

The first table shows each task once, including failed and open tasks and tasks with no matched requests. It gives the stored task status alongside the change phase and release tag. A Change row with no task holds change-only work, including planning, final review and release. The second table breaks down the **same** spend by step role, agent, recorded model and effort. The last table shows the evidence state of each requirement for the current evidence item. A passing green takes precedence over a passing red. With neither, the state is pending. For combined proof on the released revisions use `orrery plan proof --contract ID`. A local green does not establish fulfillment.

- `--requirement` includes both claims and contributions. `--profile` selects tasks whose implementer steps ran with that `steps.agent`. The output keeps all the task's requirements and writer profiles. A mixed-profile task includes the earlier writer, the later writer and their reviewers. To isolate a writer's own spend, read the `implementer` role and agent in the breakdown.
- These filters and `--task` exclude change-only work. They select **whole tasks**, without allocating shared costs. For example, a $9 task covering R1 and R2 costs $9 in either filtered view and appears once in the change total. Never sum overlapping filtered reports. Use the unfiltered change total for the whole change.
- Attempts count implementer steps across generations, including failed attempts. Reviews count recorded task verdicts or, on the change-only row, change verdicts. Failed reviews count `fails`. Findings count the stored findings. Correction rounds count review rounds listing the task, or all review rounds on the change row. Round counts overlap.
- `RECOVERIES` counts orchestrator steps. `SPAN` (`stepSpanSeconds`) runs from the first attributed step's start through the last end, including gaps and counting overlap once. It is unknown for rows with no steps, incomplete timestamps or an open step. It excludes waits before the first step and after the last, so it cannot measure time to release. Do not add spans across rows.
- `GATE USEC` (`gateRunUsec`) sums the recorded durations of ended gates, including concurrent runs. Gates count ended step gates and node checks in `process_runs`. CPU sums only recorded microseconds, including failed runs. `UNKNOWN` counts runs without a measurement. Retries count repeat executions of the same gate command within one step and run kind, using the stored command key or argv. They do not infer why it ran again or count a new step as a retry. No machine price is inferred from CPU time.

## Coverage

The report matches each step to its task label, recorded integration task or evidence item where available. Work without a matching task stays on the Change row.

The controller's `session_usage_keys` view chooses `native_thread` when present and otherwise `claude_session`. Before applying filters, the report requires a nonempty key unique across all current sessions. It matches that key to the ledger's `requests.claude_session`. If a session has both keys, requests under a different Claude key are omitted. If a former sharer was deleted, the whole conversation can now count against the surviving step.

Only finalized requests contribute to costs, token counts and request totals. `MISSING` (`missingUsageSteps`) counts steps with no attributable finalized request. In JSON, each step's `unfinishedRequests` counts open ledger rows under the same unique key, even alongside finalized requests. A step with only open requests also counts toward `MISSING`. A zero count cannot establish complete coverage when the key is absent or ambiguous.

`LIST` and `BILLED` sum recorded prices independently, rounded to cents for display. `UNPRICED` and `UNBILLED` count null prices. The gateway can store zero for both prices when usage is absent. Such zeros leave both missing-price counts unchanged and cannot establish that the request was free. Billed amounts can include rate-card estimates.

## Reading the JSON

`--json` returns `scope`, `rows`, `requirements`, `total` and three spend maps named `byDesign`, `byContract` and `byChange`. Each map groups the selected rows by id independently. A $9 task linked to all three appears as $9 in each grouping and $9 in the grand total. Never add the maps together. A Change with no recorded parent contributes to `byChange` and the grand total only.

Each row identifies its `design`, `contract`, `change`, `authorizedVersion` and `authorizedPlan`. The last two identify the agreement version and Plan revision that authorized the execution, even if a later Plan retains it. Zero means the authorization was unrecorded.

- `writerSelections` lists the initial writer and later applied assignments with a writer, in task version order. Each entry gives `version`, `source`, `step`, `writer` and `reason`. A reopened design task inherits its initial writer and reason from the task it revises. Its source is `inherited` and its selecting step is empty. The list has no effective timestamps. Routing can change the actual profile.
- `steps` lists all recorded steps for the row in start order, breaking ties by `id`. Read `role`, `agent` (the actual profile), `revision`, Unix-second `started` and `ended` (zero when absent), and the `end` outcome. `promptBytes` measures only the opening prompt. It excludes continuations and can be zero on older records.
- Each step's `costs` groups finalized requests by `model` and `effort`. An empty list means none matched. Gateway effort comes from the request. A native Codex row represents one advance in cumulative thread usage. Its effort comes from the role at launch and its model can fall back to the thread's last started model. Missing model and effort values appear as empty strings in JSON and dashes in the table. Older ledgers can lack effort.
- Row `costs` groups the same spend by role, agent, model and effort. Each `total` counts that spend once. `listNanoUsd` and `billedNanoUsd` are integer nano-US dollars. `unpriced` and `unbilled` count missing prices. `gateCpuUsec` measures microseconds and `unmeasuredGates` counts missing CPU measurements.
- `inputTokens`, `outputTokens`, `cacheReadTokens` and `cacheWriteTokens` sum recorded counters. `requestsWithoutTokens` counts finalized requests with all four counters zero, or all matched requests if the ledger lacks any counter column. Prompt size cannot establish cache hits or billing.

See the [accounting audit](research/2026-12-19/accounting.md) to trace a task through corrections, review, evidence and fulfillment, and to identify gaps in historical attribution.
