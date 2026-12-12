# Pipeline outcome costs

Run `orrery usage --local` on the controller to see what the recorded work cost and what shipped. For example:

```sh
orrery usage --local --design search
orrery usage --local --contract search-results
orrery usage --local --change search-index
orrery usage --local --change search-index --task T3 --json
orrery usage --local --change search-index --requirement R2
orrery usage --local --profile implementer
orrery usage --local --store /snapshot/orrery.db --ledger /snapshot/ledger.db --json
```

The default store is `$XDG_STATE_HOME/orrery/orrery.db`, or `$HOME/.local/state/orrery/orrery.db`. The default ledger is `ledger.db` beside the selected store. Both files must exist. The command opens them read-only, without starting a service, creating databases or running migrations. Use a consistent SQLite backup of each file if reading a snapshot. A live controller and gateway commit independently, so a running step's latest requests may not yet be visible.

Local reports cover the recorded lifetime of the selected work. `--url` and `--days` belong to the separate [remote model totals](usage.md) report. Local filters use exact identifiers and combine by intersection. Use `--design` or `--contract` for the cost of delivery across Changes. `--change` selects one execution. A task label belongs to one Change; a Requirement id is canonical within an agreement and can recur in several Changes. Use a parent filter when comparing the cost of work on that Requirement across the Plan.

## What to count

The first table shows each task once, including failed and open tasks and tasks with no matched requests. It gives the stored task status alongside the change phase and release tag. A row with no task holds change-only work, including planning, final review and release. The second table breaks down the **same** spend by step role, agent, resolved model and explicit request effort. The last table shows the evidence state of each requirement: a passing green, otherwise a passing red, otherwise pending, for the current evidence item. For combined proof on the released revisions use `orrery plan proof --contract ID`; a local green does not establish fulfillment.

- `--requirement` includes both claims and contributions. `--profile` selects tasks whose implementer steps ran with that `steps.agent`. The output keeps all the task's requirements and writer profiles. A mixed-profile task includes the earlier writer, the later writer and their reviewers. To isolate a writer's own spend, read the `implementer` role and agent in the breakdown.
- These filters and `--task` exclude change-only work. They select **whole tasks**, without allocating shared costs. For example, a $9 task covering R1 and R2 costs $9 in either filtered view and appears once in the change total. Never sum overlapping filtered reports. Use the unfiltered change total for the whole change.
- Attempts count implementer steps across generations, including failed attempts. Reviews count recorded task verdicts or, on the change-only row, change verdicts. Failed reviews count `fails`. Findings count the stored findings; correction rounds count review rounds listing the task, or all review rounds on the change row. Round counts overlap; they are context for the costs.
- `RECOVERIES` counts orchestrator steps. `SPAN` (`stepSpanSeconds`) runs from the first attributed step's start through the last end, including gaps and counting overlap once. It is unknown for rows with no steps, incomplete timestamps or an open step. It excludes waits before the first step and after the last; it is not time to release. Do not add spans across rows.
- `GATE USEC` (`gateRunUsec`) sums the recorded durations of ended gates, including concurrent runs. Gates count ended step gates and node checks in `process_runs`. CPU sums only recorded microseconds, including failed runs. `UNKNOWN` counts runs without a measurement. Retries count repeat executions of the same gate command within one step and run kind, using the stored command key or argv. They do not infer why it ran again or count a new step as a retry. No machine price is inferred from CPU time.

## Coverage and JSON

Only finalized ledger requests linked to a unique, nonempty `sessions.claude_session` on a step of a stored change count. The report uses the step's task label, recorded integration task or evidence item where available. Work without a matching task stays on the change row. Shared steering conversations, unrelated requests and ambiguous session links are excluded. `MISSING` counts steps with no attributable finalized request. Missing data can make a total incomplete even if no matched request was unpriced.

`LIST` and `BILLED` sum known ledger values, rounded to cents for display. `UNPRICED` and `UNBILLED` count missing list and billed prices separately. A known zero is distinct from a missing price. The ledger can use a rate card for billed cost; the report is not an invoice. A dash in the model or effort column means unknown. Effort comes from `requests.reasoning_effort`, never from a profile default. Earlier ledgers without this column still report costs.

`--json` returns `scope`, `rows`, `requirements`, `total` and three spend maps: `byDesign`, `byContract` and `byChange`. Each map groups the selected rows by id independently. A $9 task linked to all three appears as $9 in each grouping and $9 in the grand total. Never add the maps together. A Change with no recorded parent contributes to `byChange` and the grand total only.

Each row identifies its `design`, `contract`, `change`, `authorizedVersion` and `authorizedPlan`. The last two identify the agreement version and Plan revision that authorized the execution, even if a later Plan retains it. Zero means the authorization was not recorded.

Each row contains `total`, a `costs` breakdown and `steps` in start order (ties by id). Each step gives its id, role, agent, Unix-second `started` and `ended` (zero when absent), `end` outcome and its own `costs` by actual model and effort. An empty list means no attributable finalized requests. This lets you compare attempts even when the same profile wrote both. The row breakdown already includes those costs. The grand total sums the selected rows once. Money fields `listNanoUsd` and `billedNanoUsd` are integer nano-US dollars; `gateCpuUsec` is integer microseconds. Missing labels and effort are empty strings. `missingUsageSteps`, `unmeasuredGates`, `unpriced` and `unbilled` expose gaps alongside the known amounts.
