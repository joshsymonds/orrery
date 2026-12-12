# Usage ledger

This document specifies orrery's LLM ledger: the record of each LLM request that orrery carries, with the directory and account it ran under, the usage limit claims each answer reported, and the keys' fingerprints. It also says how the reads that answer usage come from it. The gateway writes the ledger. The limits epic's probes write limit readings through the gateway. The accounts-pins epic's resolver reads readings to judge headroom, and the inbox band reads them too. The session views and the Usage API read totals. The round 9 web and Android epics consume the account and directory reads of section 6.

The schema is the embedded migrations [`00001_ledger.sql`](../internal/ledger/migrations/00001_ledger.sql), [`00002_kind_costs.sql`](../internal/ledger/migrations/00002_kind_costs.sql), [`00003_accounts_pins.sql`](../internal/ledger/migrations/00003_accounts_pins.sql) and [`00004_reasoning_effort.sql`](../internal/ledger/migrations/00004_reasoning_effort.sql). The Go types are in [`internal/ledger`](../internal/ledger/ledger.go): the writer's `Start` and `Finish` in [`write.go`](../internal/ledger/write.go), and the reader's `Readings`, `SessionTotals`, `EpicTotals`, `Spend`, `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals` in [`reader.go`](../internal/ledger/reader.go) and the files beside it.

Conventions used throughout:

- Times are unix seconds: `started_at`, `completed_at`, `observed_at` and `reset_at`.
- Costs are integers in nano US dollars, where one nano-USD is 10⁻⁹ USD. No cost is a float.
- NULL means unknown, never zero. A NULL cost is a cost the ledger does not know.

## 1. The file

The ledger is `ledger.db`, its own SQLite file in the directory of `orrery.db`. [`ledger.Path`](../internal/ledger/ledger.go) returns it from the store's path. The two files share no tables, and no statement reads or writes both. Where a read needs what `orrery.db` holds, such as which billed account names a seat, the Usage API reads it from `orrery.db` and passes it to the ledger's reader. The ledger never reads `orrery.db`.

- **Writer.** [`ledger.Open`](../internal/ledger/ledger.go) creates the file when it is absent and applies the embedded migrations in [`MigrationFS`](../internal/ledger/ledger.go). The ledger numbers its migrations from `00001` on its own sequence, apart from the store's.
- **Version refusal.** When the file records a migration newer than the binary embeds, `Open` returns [`ledger.ErrTooNew`](../internal/ledger/ledger.go) and migrates nothing. An older binary therefore refuses a newer ledger; it never migrates one.
- **Reader.** [`ledger.NewReader`](../internal/ledger/reader.go) opens nothing. Each read opens the file read-only, never creates it, and closes it again.
- **Absent ledger.** When the file is absent, each read returns nil with no error. An absent ledger reads as empty.

## 2. The request row

One request is one row in `requests`. [`Start`](../internal/ledger/write.go) inserts it when the request starts, and returns the row's `id`. [`Finish`](../internal/ledger/write.go) completes that row with the answer's values. A row that has not finished is in flight: its `completed_at` is NULL, its `resolved_model` is `''`, its tokens are 0 and its costs are NULL.

| Column | Set by | Meaning |
|---|---|---|
| `id` | Start | The row id that `Start` returns and `Finish` takes. |
| `started_at` | Start | When the request started. |
| `completed_at` | Finish | When the request completed. NULL while in flight. |
| `account` | Start | The account the request ran on, or the caller's account uuid when it ran on none. See section 4. |
| `seat` | Start | The seat the request went through. Section 6 groups spend by it. |
| `context` | Start | The context the request arrived under. |
| `requested_model` | Start | The model the caller asked for, including selectors such as `chatgpt/astra`. |
| `reasoning_effort` | Start | The caller's explicit Messages `output_config.effort`, before translation. `''` when unknown. |
| `resolved_model` | Finish | The model that answered. `''` while in flight. |
| `claude_session` | Start | The Claude Code session id of the caller. Section 5 joins on it. |
| `agent_id` | Start | The id of the agent that made the request. Empty when there is none. |
| `agent_type` | Start | The type of that agent. Empty when there is none. |
| `directory` | Start | The directory the request resolves to, cleaned. `''` when it resolves to none. Section 4.1. |
| `pinned_by` | Start | What chose the account: a pin's directory, `header`, or `default`. Section 4.1. |
| `resolved_account` | Start | The account the pin, the header or the default chose, before any failover or answer. `''` for the caller's own login. Section 4.1. |
| `reason` | Start | `''` when the request ran on its resolved account; otherwise why it did not. Section 4.1. |
| `input_tokens` | Finish | Input tokens. 0 while in flight. |
| `output_tokens` | Finish | Output tokens. 0 while in flight. |
| `cache_read_tokens` | Finish | Cache-read tokens. 0 while in flight. |
| `cache_write_tokens` | Finish | Cache-write tokens. 0 while in flight. |
| `billed_cost_nano_usd` | Finish | The billed cost. NULL when unknown. Section 2.2. |
| `list_cost_nano_usd` | Finish | The cost at list price. NULL when unknown. |
| `list_input_nano_usd` | Finish | The input tokens' cost at list price. NULL when the request has no list cost. |
| `list_output_nano_usd` | Finish | The output tokens' cost at list price. NULL when the request has no list cost. |
| `list_cache_read_nano_usd` | Finish | The cache-read tokens' cost at list price. NULL when the request has no list cost. |
| `list_cache_write_nano_usd` | Finish | The cache-write tokens' cost at list price. NULL when the request has no list cost. |

Migration `00003_accounts_pins.sql` adds the four columns `directory`, `pinned_by`, `resolved_account` and `reason` to `requests`, each `TEXT NOT NULL DEFAULT ''`. A row written before it has `''` in all four, which reads as unrecorded.

Migration `00004_reasoning_effort.sql` adds `reasoning_effort TEXT NOT NULL DEFAULT ''`. The gateway records only a recognized effort label (`low`, `medium`, `high`, `xhigh`, `max`), normalized to lowercase. Earlier requests, missing or invalid fields and token budgets alone read `''`. This records the caller's request. The translator may choose a default or adjust the effort; the ledger makes no claim about what the upstream executed.

**List cost by kind.** The four `list_*_nano_usd` columns split `list_cost_nano_usd` by token kind. Cache writes at different lifetimes are priced apart and count together in `list_cache_write_nano_usd`. For a request with a list cost, the four sum to `list_cost_nano_usd`. A request with no list cost has NULL in all five columns. [`ratecard`](../internal/ratecard/ratecard.go) computes the four from the [embedded prices](../internal/ratecard/prices.json), and `Finish` stores them as given.

**The list price.** The gateway sets the list cost with `gateway.setListCosts`, by these rules in order:

1. A successful Astra response with missing, all-zero, malformed or incomplete usage leaves all five list costs NULL. CLIProxyAPI starts a stream with zero placeholders. The gateway waits for actual counts in the final Messages delta, and counts an interrupted or truncated stream as unpriced.
2. Otherwise an answer without usage, such as a refusal, has 0 in all five list costs (section 2.2, rule 1).
3. Otherwise the request is priced at the rate card's price of its `resolved_model` ([`ratecard.Price`](../internal/ratecard/ratecard.go)). A model or cache-write lifetime with no applicable price leaves all five columns NULL.

A card entry gives one price for each token kind, and may give a long-prompt tier as well: a token count and a second price for each kind. A request whose prompt is over the tier's count pays the tier's price for every kind, its output too. A request's prompt is its input tokens, cache reads and cache writes together ([`ratecard.Usage.Prompt`](../internal/ratecard/ratecard.go)). Claude Haiku 5.5 has such a tier, at 100,000 tokens, as its published pricing gives. Each card entry names the page and the date its prices were read from.

**Codex through CLIProxyAPI.** Its Messages answers already separate uncached input from cache hits and writes. The gateway adds those three counts once for the prompt length. Output includes reasoning tokens; a thinking-token breakdown adds nothing. The [GPT-6.3 Astra standard list rates](https://developers.openai.com/api/docs/models/gpt-6.3-astra) for `gpt-6.3-astra` are $8 input, $0.40 cache read and $40 output per million tokens. Above 272,000 total input tokens the entire request costs $16, $0.80 and $60 per million respectively. The translator sends no retention override and reports aggregate writes, priced at the [default 30-minute rate](https://developers.openai.com/api/docs/guides/prompt-caching) of $10 or $20 per million. These are equivalent API list costs. A subscription seat with no reported charge still bills zero.

`Start` also carries `CallerAccount`, which is not a column. It feeds the account when the request ran on none (section 4).

**Limit claims.** `request_claims` holds one row for each claim that the answer reported, keyed by `(request_id, claim)`. Its columns are `claim`, the claim's name; `utilization`, which is NULL when the claim gives none; `reset_at`, which is NULL when the claim names no reset; and `status`. A request whose answer reported no claims has no rows here.

**Codex windows.** `X-Codex-Primary-*` and `X-Codex-Secondary-*` yield separate names, for example `codex-primary-300m` and `codex-secondary-10080m`. The suffix is the reported `Window-Minutes`; either slot can be weekly. Without a valid duration the name is just `codex-primary` or `codex-secondary`. `Used-Percent` from 0 to 100 becomes a fraction from 0 to 1. `Reset-At` is a Unix timestamp; failing that, `Reset-After-Seconds` counts from when the gateway received the headers. A missing or invalid field stays NULL. A window with neither utilization nor reset creates no claim. No status is inferred, even at 100%. Anthropic unified claims keep their own names and statuses. Join by `request_id` for the actual seat and model that carried the reading.

CLIProxyAPI 8.0.36 defaults `requests.passthrough-headers` to false. Its downstream responses need header forwarding enabled for these readings to reach the gateway. Missing readings give no evidence of unused quota. The gateway never derives subscription utilization from token counts or list prices.

**One transaction.** `Finish` writes the request's completion fields, its `request_claims` rows, and the changes to `limit_claim_models` and `limit_readings` that section 3 gives, in one transaction. A request and what it implies for the readings are never seen apart.

### 2.1 Per-kind list costs

Migration [`00002_kind_costs.sql`](../internal/ledger/migrations/00002_kind_costs.sql) adds four nullable columns to `requests`. Each holds one token kind's cost at list price, in nano US dollars:

- `list_input_nano_usd`: the input tokens.
- `list_output_nano_usd`: the output tokens.
- `list_cache_read_nano_usd`: the tokens read from the prompt cache.
- `list_cache_write_nano_usd`: the tokens written to the prompt cache. Claude's 5-minute and 1-hour writes and Astra's 30-minute writes all count here.

The migration specifies that the four sum to `list_cost_nano_usd`, and that each is NULL where the request has no list cost. `Finish` stores the four as it is given them (section 2). A NULL kind is a cost the ledger does not know.

**The unknown rule for totals.** A session total (section 5) and an epic total each carry the four kinds. For each kind, the total's value is the sum of that kind's column over the total's finalized requests, when every one of them has a non-NULL value for the kind. When any finalized request of the total is NULL for the kind, the total's value for that kind is NULL: the total is unknown for that kind, and no partial sum is given. An in-flight request is not counted, so it does not make its total unknown.

This rule differs from the billed and list cost sums, which skip NULL rows and read 0 when no cost is known. A per-kind sum never skips a row.

### 2.2 Billed cost by seat

`Finish` takes the billed cost from [`BilledCost`](../internal/gateway/billed.go), which reads these rules in order.

1. An answer that returned no usage costs nothing.
2. An answer whose upstream reported a cost costs that reported cost.
3. A forward seat costs nothing. So does a seat billed as a subscription or self-hosted.
4. A sigv4 request's billed cost is the rate card's price of the Claude model the answer names, as `resolved_model` holds it. It is the rate card's price, not AWS's charge. A model the card does not name stays unknown, and the billed cost is NULL.
5. Anything else, such as a metered inject seat whose answer reported no cost, is unknown.

Rule 4 is the change this epic makes. Before it, a sigv4 request's billed cost was unknown. Its list cost is set the same way from the same rate card, so a sigv4 request whose model the card names has equal billed and list costs.

### 2.3 Seat keys

Migration `00003_accounts_pins.sql` also creates `seat_keys`, one row for each inject seat the gateway has read a key for. Its columns are `seat`, the seat's id, which is the key; and `fingerprint`, which is `''` until the gateway reads the seat's key.

A seat's key fingerprint is the first 12 lowercase hex characters of the SHA-256 of the key the gateway last read for an inject seat, empty until read. The gateway reads the key the seat's environment file names, as it does for each request, and writes the fingerprint to `seat_keys` each time it reads it. The key itself is never stored in the ledger or in `orrery.db`, and no process other than the gateway reads it.

Accounts show a billed account's seat fingerprint, which is the fingerprint of the seat it names. Serve reads it from `seat_keys` through the ledger's reader. A sigv4 seat has no key read, so its fingerprint stays empty.

## 3. Limit readings

A limit reading is the latest state of one usage limit claim for one account. `limit_readings` has one row for each `(account, claim)`, and [`ledger.Reading`](../internal/ledger/read_readings.go) returns it with these fields:

| Field | Column | Meaning |
|---|---|---|
| `Account` | `account` | The account the reading belongs to. |
| `Claim` | `claim` | The claim's name, such as `5h`, `7d_oi` or `overage`. |
| `Utilization` | `utilization` | The utilization the answer reported. NULL when the claim gives none. |
| `Reset` | `reset_at` | The reset, in unix seconds. NULL when the claim names none. |
| `Status` | `status` | The status the answer reported, as the answer gave it. `rejected` is a limited claim. |
| `Observed` | `observed_at` | The `completed_at` of the answer that wrote the reading. |
| `Dropped` | `dropped` | The drop mark: 1 when a later answer omitted the claim. |

The row also keeps `request_id`, the request whose answer wrote it. `Readings` does not return that column.

### 3.1 Writing a reading

`Finish` applies these three steps for each answer, in the same transaction as the request row. Let *A* be the answer's account, *M* its resolved model, and *C* each claim it reports.

1. **Record the carrying model.** For each claim *C* the answer reports, `limit_claim_models` gains the row `(A, C, M)`. A model that has carried a claim stays in its set. The set is what makes a model's later omission count (step 3).
2. **Replace the reading.** For each claim *C* the answer reports, the row `(A, C)` is replaced with the answer's values, `observed_at` set to its `completed_at`, `request_id` set to this request, and `dropped` set to 0. The replacement happens only when the answer's `completed_at` is at or after the row's `observed_at`. An older answer leaves a newer row alone.
3. **Drop the readings it omits.** For each row `(A, C)` whose claim *C* the answer does not report, when *M* is in the carrying set for `(A, C)` and the answer's `completed_at` is after the row's `observed_at`, the row's `dropped` is set to 1. An answer from a model outside the carrying set never drops a reading.

The drop mark is cleared only by step 2, when a later answer reports the claim again.

### 3.2 When a reading is current

A reading is current when both of these hold:

- Its `dropped` mark is 0. No later answer from a model that has carried the claim omitted it.
- Its reset has not passed. A reading whose reset is NULL has no reset to pass, so it has not passed. A reading whose reset is later than the time of the read has not passed either.

[`Readings`](../internal/ledger/read_readings.go) takes no clock and filters nothing. It returns every row, with `Dropped` and `Reset` set as stored. The inbox band evaluates the two conditions at each read, with its own clock. The accounts-pins resolver evaluates them the same way, when it judges an account limited and when it judges headroom (accounts.md, "Failover and headroom").

Three claims show how the rules apply:

- **`7d_oi` rides only Fable answers.** Only Fable models ever carry it, so its carrying set holds Fable models alone. Only a later Fable answer that omits `7d_oi` drops it. An answer from any other model neither carries the claim nor drops it, so its absence there says nothing.
- **`overage` is status-only.** Its reading has a status and no utilization and no reset. Its reset never passes, so it is current until a later carrying-model answer drops it.
- **`5h` comes and goes.** An answer from a carrying model can omit `5h`. That omission drops the `5h` reading, which then is not current until a later answer reports `5h` again.

## 4. The account

`requests.account` is the account the request ran on. The gateway decides that account as accounts.md, "How a request picks its account," does: the subscription account whose token the request sent, or the billed account whose seat it went through, or none. When the request ran on none, `Start.Account` is empty, and the row takes `Start.CallerAccount`, the caller's account uuid. The caller's uuid names no stored account. Readings and `limit_claim_models` key on the same value, so a request that ran on none belongs to its caller's account.

**The account a request ran on, for reads.** The reads of section 6 name a request's account by this rule, which is applied to each row in turn: the billed account naming the row's `seat`; else the stored account the row's `account` names; else none. A stored account is a row of `llm_accounts` in `orrery.db`, named by its id. A billed account names its seat in `llm_accounts.seat`. The Usage API reads those rows and passes the mapping to the ledger's reader, as section 1 says. Under the rule, a row whose `account` is a caller's uuid, or whose `seat` names no billed account and whose `account` names no stored account, belongs to none.

### 4.1 Directory, pin and reason

The four columns section 2 lists record how the gateway chose the account. They are set once, by `Start`.

- **`directory`** is the directory the request resolves to, as accounts.md, "The directory a request resolves to," defines it. It is cleaned, and `''` when the request resolves to none.
- **`pinned_by`** is what chose the account. It is the directory of the pin that held the request's directory, the longest one when more than one holds it. It is `header` when the request's `X-Orrery-Account` header chose the account. It is `default` when the default account chose it, because no pin holds the directory or there is no directory.
- **`resolved_account`** is the account the pin, the header or the default chose, before any failover or standing answer moved the request. It is `''` when the caller's own login was chosen.
- **`reason`** is `''` when the request ran on its resolved account. Otherwise it is one of two forms, and `<claim>` is the limited claim's name:
  - `failover <claim> until <reset>` when a failover target took the request;
  - `answer <claim> until <reset>` when the owner's answer took the request to another account.

  `<reset>` is the limited reading's reset in unix seconds, or `none` when the reading names no reset. A request that ran on its resolved account, having waited on an answer or having had no target, has `''`.

A request whose `reason` is not `''` ran on an account other than its `resolved_account`, so `account` and `resolved_account` differ.

## 5. The session join

Orrery sessions are the only sessions that the ledger joins. Each pane, headless and step session that orrery runs has a row in the `sessions` table of `orrery.db`, and that row's `claude_session` holds its Claude Code session id. A request joins to an orrery session when `requests.claude_session` equals a `sessions.claude_session`.

- **Orrery sessions only.** A Claude session that no `sessions` row carries has no session. No session view is built for it, and no read gives its requests per session. The ledger holds no per-session view of traffic that orrery did not start.
- **Empty ids join nothing.** A `sessions` row whose `claude_session` is empty joins no request. A session view must skip that row.
- **No SQL across files.** A session view reads the `sessions` row from `orrery.db`. It then calls [`SessionTotals`](../internal/ledger/read_session.go) on `ledger.db` with that `claude_session`. The join is the equality of the two strings.
- **The serving host only.** The ledger is the serving host's own file, so its rows are that host's sessions. A conversation counts toward any count only as a session of the serving host. A session of another host has no rows here, and is not counted.

`SessionTotals` returns one [`SessionTotal`](../internal/ledger/read_session.go) for each `(resolved_model, agent_type)` of the session's finalized requests. A total holds the number of requests, the four token sums, and the billed and list cost sums. The cost sums skip rows whose cost is NULL. It also holds the four per-kind list costs of section 2.1, each NULL when the total is unknown for that kind. An in-flight request is not counted, as section 6.4 states for every read here.

**Epic totals.** `EpicTotals` answers the same totals for many sessions in one read. Its input is a list of Claude sessions, and its result is a map keyed by Claude session, holding for each one the totals `SessionTotals` gives. A Claude session with no finalized request has no entry. Empty ids are skipped and a duplicate id is read once. An empty list, or an absent ledger, reads nothing and returns nil. The read is one query, [`EpicTotalsQuery`](../internal/ledger/read_epic.go), with one `?` for each id in its `IN` list. It finds the rows through the same `requests_claude_session` index as `SessionTotals`. Its rows are grouped by Claude session, resolved model and agent type. Each total carries the per-kind list costs of section 2.1, under the same unknown rule.

The Usage API's `EpicTotals` answers an epic's sessions with it. [`EpicUsageSessions`](../internal/store/epicusage.go) in `orrery.db` lists the epic's sessions: its step sessions, and its steerer marked shared. A record epic has no steerer row, so its shared sessions are the distinct callers of its steps. Each listed session's Claude session then gets one `EpicTotals` read. Each session with at least one total is answered once, ordered by session id, with its `Shared` flag. A session with no Claude session, and a session no request names, is left out. The listing never reads `epic_sessions`, so a session linked to the epic only by an `epic_sessions` row, such as one whose only link is an `epic_get` read, is left out too.

The Usage API's `SessionTotals` resolves its session with `SessionClaude`, which reads any kind of session. The kinds are pane, headless and step sessions, so a step session has its totals by id, the same as the others.

## 6. Spend and use

### 6.0 Spend per seat

`Spend(from, to)` answers what each seat spent over the half-open window `[from, to)`. A request is in the window when its `started_at` is at least `from` and less than `to`. Adjacent windows therefore share no request. Only finalized requests are read: section 6.4 says why.

For each seat that has at least one finalized request in the window, [`SeatSpend`](../internal/ledger/read_spend.go) holds:

- `BilledCostNanoUSD`: the sum of `billed_cost_nano_usd` over the seat's rows in the window, skipping NULL.
- `ListCostNanoUSD`: the sum of `list_cost_nano_usd` over the same rows, skipping NULL.
- `UnknownCostRequests`: the number of those rows whose billed cost or list cost is NULL.

A seat's totals are complete only when `UnknownCostRequests` is 0. Otherwise they are a lower bound.

### 6.1 Spend and use by account

Two reads group the window's finalized requests by the account each ran on, by the rule of section 4.

- **`AccountSpend(from, to)`** returns, for each account a request ran on in the window, the same three sums as `SeatSpend`: `BilledCostNanoUSD`, `ListCostNanoUSD` and `UnknownCostRequests`, with the same rules. Requests that ran on none are one entry with the account `''`. Billed spend is the figure for a paid account, and the list-price sum stays in the read for the protos and the ledger, though no screen shows it.
- **`AccountUse(from, to)`** returns, for each account in the window, the number of requests and the four token sums: input, output, cache read and cache write. It carries no cost, and it is the figure for a subscription account's traffic. Requests that ran on none are one entry with the account `''`.

Both reads take the window as `Spend` does. The reader groups the rows by `seat` and `account` in the ledger, and maps each group to its account with the rule of section 4. The Usage API passes that mapping in, read from `orrery.db`.

### 6.2 Usage by directory

**`DirectoryTotals(from, to)`** returns, for each directory a finalized request in the window carries, one entry with the number of requests, the four token sums, `BilledCostNanoUSD` and `UnknownCostRequests`, with the same rules as `SeatSpend`. It carries no list cost. Requests whose `directory` is `''` are one entry with the directory `''`. The window is as in section 6.0.

### 6.3 Totals by model and use

**`ModelSessionTotals(from, to)`** returns, for each resolved model and Claude session of the finalized requests in the window, one [`ModelSessionTotal`](../internal/ledger/read_model_totals.go). The window is as in section 6.0, and the query reads through `requests_started_at` ([`ModelSessionTotalsQuery`](../internal/ledger/read_model_totals.go)). A total holds:

- `Requests` and the four token sums.
- `BilledCostNanoUSD` and `ListCostNanoUSD`, each the sum over the rows whose cost is known, skipping NULL.
- The four list costs by kind, `ListInputNanoUSD`, `ListOutputNanoUSD`, `ListCacheReadNanoUSD` and `ListCacheWriteNanoUSD`, each the sum of its column, skipping NULL. They sum the same rows as `ListCostNanoUSD`, because section 2 sets the five together. A row written before migration `00002_kind_costs.sql` has a list cost but no kinds, so over such rows the kinds sum to less than the list cost.
- `UnpricedRequests`, the number of rows whose list cost is NULL, and `UnbilledRequests`, the number whose billed cost is NULL. A cost is complete only when its count is 0.

Unlike the per-kind totals of section 2.1, these sums skip NULL rather than going unknown, and the two counts say how many rows they skipped. A span over many sessions is a sum over many models' requests, and one unpriced model would otherwise leave the whole total unknown.

The Usage API's `ModelTotals(from, to)` groups these totals by use. For each Claude session it reads from `orrery.db` the orrery session that carries it, through [`store.Reader.SessionUses`](../internal/store/epicusage.go): the session's kind and, for a step session, the agent the step ran as. When several sessions carry one Claude session, the one with the least id answers. The read binds at most 500 Claude sessions in one `IN` list and runs as many queries as it needs in one read transaction. `store.Reader.StepEpics` reads the same way. It then sums the totals by model, session kind and role (`server.mergeModelTotals`):

- **Session kind** is `step`, `engine` or `pane`, the last for a session whose `sessions.kind` is `''`. It is `''` when no orrery session carries the Claude session, or when the requests carry none.
- **Role** is the step's agent for a step session, and `''` for every other kind.

Each answer is one `UsageModelTotal`, in model, session kind then role order. A window that ends before it starts is invalid argument, and a missing ledger or store reader is unavailable. `orrery usage` prints this read (contract.md, the CLI).

### 6.4 In-flight requests

Every read in this document counts a request only when it is finalized, that is, when its `completed_at` is set, and it counts the request in the window its `started_at` falls in. `Spend` does so by its `completed_at IS NOT NULL` filter ([`SpendQuery`](../internal/ledger/read_spend.go)), and `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals` use the same filter. `SessionTotals` and `EpicTotals` filter the same way.

So an in-flight request is in no sum and is not an unknown-cost request either: it is simply not yet counted. A read taken while requests are in flight is short by them. Once `Finish` completes a request, the next read counts it in the window its `started_at` names.

## 7. Who writes and reads each part

| Part | Written by | Read by |
|---|---|---|
| The request row, from `Start` and `Finish` (section 2), with its directory, pin and reason (section 4.1) | gateway | session views, through `SessionTotals` and `EpicTotals`; the Usage API, through `Spend`, `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals`; the round 9 web and Android epics, through those reads; `orrery usage`, through `ModelSessionTotals` |
| `request_claims` (section 2) | gateway, in `Finish` | none outside the ledger, which reads it to write readings |
| `limit_readings` (section 3) | gateway, in `Finish`. The limits epic's probes write their readings through the same path, so section 3 applies to a probe's answer too. | the inbox band, through `Readings`; the accounts-pins resolver, for headroom and limited claims |
| `limit_claim_models` (section 3) | gateway, in `Finish` | gateway, for the drop in step 3 |
| `seat_keys` (section 2.3) | gateway, each time it reads an inject seat's key | serve, through the ledger's reader, for a billed account's fingerprint |

The Usage API is the one the `Reader` comment names for spend. The accounts-pins epic's reads are its account and directory views, and the round 9 web and Android epics consume them.

## 8. Out of scope

This document does not build the gateway's directory resolution or its routing, the probes, the inbox band, the session views or the usage view. It says what each writes and reads. `Finish` takes each list-price figure as given, and a NULL means it is unknown; section 2 says how the gateway computes the figure from the rate card.
