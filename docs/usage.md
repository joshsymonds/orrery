# Usage ledger

This document specifies Vada's LLM ledger: the record of each LLM request that Vada carries, with the directory and account it ran under, the usage limit claims each answer reported, and the keys' fingerprints. It also says how the reads that answer usage come from it. The gateway writes its requests. For native Codex sessions, `vadad` writes provider usage and subscription windows directly, even with no gateway running. The limits probes write limit readings through the gateway. The accounts-pins resolver reads readings to judge headroom, and the inbox band reads them too. The session views and the Usage API read totals. The web and Android clients consume the account and directory reads of section 6.

The schema is the embedded migrations [`00001_ledger.sql`](../internal/ledger/migrations/00001_ledger.sql), [`00002_kind_costs.sql`](../internal/ledger/migrations/00002_kind_costs.sql), [`00003_accounts_pins.sql`](../internal/ledger/migrations/00003_accounts_pins.sql), [`00004_reasoning_effort.sql`](../internal/ledger/migrations/00004_reasoning_effort.sql), [`00005_codex_usage.sql`](../internal/ledger/migrations/00005_codex_usage.sql), [`00006_reading_order.sql`](../internal/ledger/migrations/00006_reading_order.sql) and the independent observation storage described in §1.1. The Go types are in [`internal/ledger`](../internal/ledger/ledger.go): the writer's `Start` and `Finish` in [`write.go`](../internal/ledger/write.go), and the reader's `Readings`, `SessionTotals`, `Spend`, `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals` in [`reader.go`](../internal/ledger/reader.go) and the files beside it.

Conventions used throughout:

- Unless marked in milliseconds, times are Unix seconds: `started_at`, `completed_at`, `observed_at`, `updated_at` and `reset_at`.
- Costs are integers in nano US dollars, where one nano-USD is 10⁻⁹ USD. No cost is a float.
- NULL means unknown, never zero. A NULL cost is a cost the ledger does not know.

## 1. The file

The ledger is `ledger.db`, its own SQLite file in the directory of the store's path. [`ledger.Path`](../internal/ledger/ledger.go) returns it from the store's path. The two databases share no tables, and no statement reads or writes both. Where a read needs what the store holds, such as which billed account names a seat, the Usage API reads it from the store and passes it to the ledger's reader. The ledger never reads the store.

- **Writer.** [`ledger.Open`](../internal/ledger/ledger.go) creates the file when it is absent and applies the embedded migrations in [`MigrationFS`](../internal/ledger/ledger.go). The ledger numbers its migrations from `00001` on its own sequence, apart from the store's.
- **Version refusal.** When the file records a migration newer than the binary embeds, `Open` returns [`ledger.ErrTooNew`](../internal/ledger/ledger.go) and migrates nothing. An older binary therefore refuses a newer ledger; it never migrates one.
- **Reader.** [`ledger.NewReader`](../internal/ledger/reader.go) opens nothing. Each read opens the file read-only, never creates it, and closes it again.
- **Absent ledger.** When the file is absent, each read returns nil with no error. An absent ledger reads as empty.

### 1.1 Observation storage (00007)

[`00007`](../internal/ledger/migrations/00007_usage_sources.sql) is independent of the reading-order migration `00006`. After the future-version check, the writer fills missing embedded versions, including 6 if 7 ran first. Neither the existence nor the maximum version of the file establishes which of these two migrations ran. Migration 7 adds tables, not columns or backfilled guesses. It changes no `requests`, `request_claims`, `codex_usage`, `limit_readings` or `limit_claim_models` rows or keys.

- `request_sources` is optional, one immutable attribution per `requests.id`, in the same transaction as the start. `Start.Source` records the actual reporting path (`native` host or `gateway` seat), a provider-qualified verified quota key if known, and separately the local stored relation (`billed` or `subscription` and local id) if known. `requestSourceIn` reads that evidence at finish. An absent row means legacy, not the current owner of that host or seat. Count requests by request id, never once per membership or claim. Section 4 still governs spend.
- `usage_sources` records membership by `(provider, scope_key, source_key)` with its observation-time path and stored relation. A host may report many scopes and a scope may have many sources. `usage_windows` holds **one** merged state per `(provider, scope_key, claim)` with its reporting source and request id (zero for asynchronous reports). A period or duration change replaces state in that slot, not a second simultaneous window. `updated_at` orders reports; nullable `observed_at` dates the observation and `utilization_observed_at` can date a retained value separately. Reset and stale boundaries are absolute Unix seconds. NULL is distinct from zero utilization, a false limit or an observed status.
- `usage_withdrawals` retains independent high-water marks by scope, optional claim and optional period. Empty claim fences the row; empty period with a claim fences that slot. Omission is not a withdrawal. Check applicable fences before accepting a replacement; a replay at or before a withdrawal cannot revive it. A late withdrawal cannot lower a fence.
- [`writeUsageIn`](../internal/ledger/usage_sources.go) takes already merged `UsageChanges` under the writer's transaction, not raw samples. It stores the changes and advances the positive singleton `usage_generation` together. `Reader.UsageInventory` reads membership, windows, fences and generation in one read transaction, including empty state. These are ledger inputs, not a published revision or a second reading to add to field 1. The publisher must account for changes in stored account metadata as well (§3.3).

**Producer boundary.** `Claim.Name` is still the legacy routing key. Supply `Claim.Provider` per claim, `Slot` independent of duration (including `primary` and `secondary`), and only a reported positive `DurationSeconds`. Standalone claims carry their own `Source`; a request can supply it on `Start`. A key verified for one provider never identifies another provider's claim. Zero-valued metadata conveys no evidence. `NativeStart` and `NativeClaim` convert the event itself for `RecordCodex` and `RecordCodexLimit`, respectively; neither consults a mutable current login. The thread cursor still spans model, turn, host and scope changes: only an advance gets a new request attributed to the scope on that event. A switch never relabels prior requests. Without verified evidence on replay use the unknown path.

**Key spaces.** Scope keys are compared within a provider. `quota:` plus a lowercase SHA-256 digest is reserved for verified provider scopes. `session.CodexQuotaKey` hashes a versioned domain and separately quoted verified login and workspace, returning empty if either is missing. `stored:` is reserved for a separately substantiated local identity, not a login guessed from a shared seat. `source:` hashes a separate versioned domain and framed provider, path and local relation; `Attribution.Membership` uses that source key as the unresolved scope when no matching verified key is available. A changed stored relation therefore cannot reassign a source's history. Never include raw provider identifiers, personal attributes, credentials or their fingerprints in event metadata, source keys, labels or ledger evidence. No key here grants routing authority.

### 1.2 Execution observations (00010)

[Migration 10](../internal/ledger/migrations/00010_observability.sql) extends the existing file. It leaves historical requests and cursors intact. There is no backfill. A reader can still read model and session totals before upgrade. Stop writers and back up the ledger with SQLite's backup facility before a rollback. The migration's Down removes all new evidence and counters, leaving the previous accounting tables. A binary that predates the migration refuses the newer file.

Use `vada usage --url URL --json` for totals. `requests` remains the only source of spend. The request count is a count of **accounting rows**. It can include a refusal after resolution, a Codex cumulative advance, a provider turn summary or a model completion. Neither that count nor tokens divided by elapsed time establishes the number or latency of upstream model calls.

For individual observations open the controller's ledger read-only, for example with `sqlite3 -readonly /path/to/ledger.db`. Set `:step` to an ordinary step ID using a bound text parameter. These queries also work from any SQLite client.

```sql
SELECT id, parent_id, role, step_outcome, stage, turn_id, provider_turn, retry_of,
       kind, request_id, provider, harness, requested_model, routed_model, resolved_model,
       effort, seat, pinned_by, reason, billing, observed_ms, started_ms, dispatch_ms,
       first_ms, ended_ms, outcome, failure, http_status, usage_state,
       input_tokens, cache_read_tokens, cache_write_tokens, output_tokens,
       reasoning_tokens, list_cost_nano_usd, billed_cost_nano_usd
FROM llm_trace WHERE step_id = :step OR parent_id = :step ORDER BY observed_ms, id;

SELECT kind, elapsed_ms FROM llm_elapsed WHERE session_id = :step;
SELECT kind, outcome, failure, count(*) FROM llm_trace
WHERE outcome IN ('open','incomplete','abandoned') GROUP BY kind, outcome, failure;
SELECT operation, failures, last_ms FROM llm_failures;
```

- **Attribution.** The controller projects committed session, prompt, step, stage, tool and answer operations. The native execution ID takes precedence over a thread. A gateway thread maps through `llm_bindings` only if exactly one execution claims it. A binding can arrive after the HTTP request. A reported write ID takes precedence over a unique turn observed to have started at that time. For turn rows, `dispatch_ms` marks the prompt being taken. Queued writes cannot gain first output or a successful end from an unrelated turn. Overlapping windows without explicit identity leave the turn unknown. `ref` and `parent_ref` retain local tool or write relationships. A step's parent and agent come from its ordinary caller and role. Follow existing step IDs in Design, Change, Assignment and Review evidence to attribute their work. There is no Delivery-specific producer or new model turn. A later `step_outcome` applies to all the step's observations. `superseded_by` retains explicit Claude replacements without erasing prior work.
- **Routing.** The context interval captures the selection before model routing. The launch shows the chosen harness and model. The request's selector, returned model, explicit effort, chosen seat, pin source and failover reason come from the existing request. `last_session_model` is mutable context only. A helper invocation can bind its Claude result's thread and carry a parent. Some calls have neither. Prompt text, replies, source, arguments, command lines, error details and account credentials have no observation columns. The ledger still contains sensitive local identifiers and existing account evidence. Keep it private.
- **Gateway.** `admission` and `preflight` never crossed the HTTP client boundary. A resolved refusal retains its historical accounting row. A dispatched `count_tokens` request records a separate operation, with no generation time to first output and zero price when no usage is returned. `gateway` records client dispatch, first observed successful body write or streamed content block, and handler end, including local processing, transport and client backpressure. Failures distinguish authentication, rate limiting, transport, HTTP, provider, stream and cancellation evidence. No visibility into upstream internal retries. The 16 MiB capture limit or an interrupted stream can leave partial counts. Missing counters read NULL in the trace, explicit zeros read 0. An input/output pair constitutes complete usage on a complete reply. Cache and reasoning fields can independently be unknown.
- **Native and secondary reports.** `codex_advance` records only the difference from the thread cursor, separating cached input. `codex_partial` retains incomplete cumulative fields separately and leaves the cursor untouched. The next complete sample can cover a gap. `turn_summary` (Antigravity) and `model_completion` (Muse) use existing completion keys. Native inserts and deduplication commit together. `claude_summary` and `claude_completion` are secondary reports, never additional spend. The SDK's duration and API duration remain `reported_ms` and `reported_api_ms`. All these events are instants with no inferred start or end. Reasoning is included in output. Subscription usage, list price estimates and billed amounts answer different questions.
- **Intervals.** Times ending in `_ms` are Unix milliseconds for instants and milliseconds for durations. The controller observes context preparation, launch, prompt queue to take, turn (write through answer), tool or command call to result, checks, held and limited stages, outstanding questions, retries to resumed output or turn end, and the containing step. A stage is attributed by the observed interval, with ordinary step work outside checks and holds classified as turn work. Only the answered or withdrawn request ends its own wait. An explicit bulk decline or a terminal turn can retire multiple waits. A helper deadline records a timeout. A retry can name the preceding turn via `retry_of`. More than one write can be answered together. Controller timing includes transport, scheduling and replay delays. `llm_elapsed` unions completed intervals per session and kind. Never add across kinds or sessions to get wall time. For example a command can run inside a turn while another tool is active.
- **Recovery.** Open rows survive restarts. A lost execution or terminal step closes outstanding work as abandoned. A failed finish can leave an incomplete row with no end. A gateway crash can leave an open row indefinitely. Inspect the last observed boundary before assuming work is live. Neither open nor unfinalized requests enter totals. Controller projection follows the store commit in a separate database, so failure or process death between writes can leave gaps. A best-effort failure counter is written outside failed transactions. A broken ledger can also lose that counter. Check daemon and gateway logs and the scrape's readability gauge. Correlation cannot recover unreported work, operations before upgrade, or activity wholly outside the instrumented controller and gateway.

## 2. The request row

One request is one row in `requests`. For gateway traffic, [`Start`](../internal/ledger/write.go) inserts it when the request starts, and returns the row's `id`. [`Finish`](../internal/ledger/write.go) completes that row with the answer's values. A row that has not finished is in flight: its `completed_at` is NULL, its `resolved_model` is `''`, its tokens are 0 and its costs are NULL.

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
| `claude_session` | Start | The session join key: Claude Code session id or native Codex thread id. See section 5. |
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

1. A successful response with missing, malformed or incomplete usage, including an Astra stream with only its opening placeholder, leaves all five list costs NULL. CLIProxyAPI starts a stream with zero placeholders. The gateway waits for actual counts in the final Messages delta, and counts an interrupted or truncated stream as unpriced.
2. Otherwise an answer without usage, such as a refusal, has 0 in all five list costs (section 2.2, rule 1).
3. Otherwise the request is priced at the rate card's price of its `resolved_model` ([`ratecard.Price`](../internal/ratecard/ratecard.go)). A model or cache-write lifetime with no applicable price leaves all five columns NULL.

A card entry gives one price for each token kind, and may give a long-prompt tier as well: a token count and a second price for each kind. A request whose prompt is over the tier's count pays the tier's price for every kind, its output too. A request's prompt is its input tokens, cache reads and cache writes together ([`ratecard.Usage.Prompt`](../internal/ratecard/ratecard.go)). Claude Haiku 5.5 has such a tier, at 100,000 tokens, as its published pricing gives. Each card entry names the page and the date its prices were read from.

**Codex through CLIProxyAPI.** Its Messages answers already separate uncached input from cache hits and writes. The gateway adds those three counts once for the prompt length. Output includes reasoning tokens; a thinking-token breakdown adds nothing. The [GPT-6.3 Astra standard list rates](https://developers.openai.com/api/docs/models/gpt-6.3-astra) for `gpt-6.3-astra` are $8 input, $0.40 cache read and $40 output per million tokens. Above 272,000 total input tokens the entire request costs $16, $0.80 and $60 per million respectively. The translator sends no retention override and reports aggregate writes, priced at the [default 30-minute rate](https://developers.openai.com/api/docs/guides/prompt-caching) of $10 or $20 per million. These are equivalent API list costs. A subscription seat with no reported charge still bills zero.

`Start` also carries `CallerAccount`, which is not a column. It feeds the account when the request ran on none (section 4).

**Limit claims.** `request_claims` holds one row for each claim that the answer reported, keyed by `(request_id, claim)`. Its columns are `claim`, the claim's name; `utilization`, which is NULL when the claim gives none; `reset_at`, which is NULL when the claim names no reset; and `status`. A request whose answer reported no claims has no rows here.

[`finishRecord`](../internal/gateway/record.go) passes the response headers through [`UnifiedClaims`](../internal/gateway/claims.go), even on a failed response. The parser skips repeated or unreadable fields. If no field for a claim survives, that request has no row for it. An empty set, a subset and a failed answer are all possible; none is a withdrawal of the missing claims. A probe pinned to an account on loopback follows the same recording path.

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

**The unknown rule for totals.** A session total (section 5) carries the four kinds. For each kind, the total's value is the sum of that kind's column over the total's finalized requests, when every one of them has a non-NULL value for the kind. When any finalized request of the total is NULL for the kind, the total's value for that kind is NULL: the total is unknown for that kind, and no partial sum is given. An in-flight request is not counted, so it does not make its total unknown.

This rule differs from the billed and list cost sums, which skip NULL rows and read 0 when no cost is known. A per-kind sum never skips a row.

### 2.2 Billed cost by seat

For gateway requests, `Finish` takes the billed cost from [`BilledCost`](../internal/gateway/billed.go), which reads these rules in order.

1. A non-success response without usage retains a zero charge. On a successful response with incomplete usage, a missing reported price stays unknown outside subscription and self-hosted billing. A token-count query without usage costs zero.
2. An answer whose upstream reported a cost costs that reported cost.
3. A forward seat costs nothing. So does a seat billed as a subscription or self-hosted.
4. A sigv4 request's billed cost is the rate card's price of the Claude model the answer names, as `resolved_model` holds it. It is the rate card's price, not AWS's charge. A model the card does not name stays unknown, and the billed cost is NULL.
5. Anything else, such as a metered inject seat whose answer reported no cost, is unknown.

Before rule 4, a sigv4 request’s billed cost was unknown. Its list cost is set the same way from the same rate card, so a sigv4 request whose model the card names has equal billed and list costs.

### 2.3 Seat keys

Migration `00003_accounts_pins.sql` also creates `seat_keys`, one row for each inject seat the gateway has read a key for. Its columns are `seat`, the seat's id, which is the key; and `fingerprint`, which is `''` until the gateway reads the seat's key.

A seat's key fingerprint is the first 12 lowercase hex characters of the SHA-256 of the key the gateway last read for an inject seat, empty until read. The gateway reads the key the seat's environment file names, as it does for each request, and writes the fingerprint to `seat_keys` each time it reads it. The key itself is never stored in the ledger or in the store, and no process other than the gateway reads it.

Accounts show a billed account's seat fingerprint, which is the fingerprint of the seat it names. Serve reads it from `seat_keys` through the ledger's reader. A sigv4 seat has no key read, so its fingerprint stays empty.

### 2.4 Native Codex

A native Codex app-server sends cumulative `thread/tokenUsage/updated` readings. [`RecordCodex`](../internal/ledger/codex.go) keeps the thread id, turn id and original input, cached input, output and reasoning totals in `codex_usage`. Each advance writes one finalized `requests` row and its sample in the same transaction, before the session pump advances the holder cursor. Repeated or older readings add no requests, even after a restart. A new turn or model on the same thread continues from the previous totals. The request count measures distinct advances, not turns. Both timestamps are the controller's observation time; Codex gives no request start in this notification.

The ledger subtracts the preceding reading on that thread. Cached input is part of input, so only the remainder counts as uncached input. Reasoning is part of output and adds no extra charge. No cache writes are reported. The rate card prices each delta at its reported model, using the thread's started model if that reading omits it. The prompt tier depends on the delta's whole input, including cached input, not the lifetime total. An unrecognized model leaves list costs NULL. The native protocol gives no billed amount, so the billed cost stays NULL.

`context` names the Vada session. For a step, `agent_id` and `agent_type` hold its id and role. `directory` is the working directory; `requested_model` and `reasoning_effort` carry the launch settings. The direct process uses no gateway pin or failover. [`recordNativeUsage`](../internal/enginehost/nativeusage.go) handles only the attached Codex harness: a Claude session routed through a gateway to the same model remains gateway traffic. The controller logs ledger open and write failures.

## 3. Limit readings

A limit reading is the latest state of one usage limit claim for one account. `limit_readings` has one row for each `(account, claim)`, and [`ledger.Reading`](../internal/ledger/read_readings.go) returns it with these fields:

| Field | Column | Meaning |
|---|---|---|
| `Account` | `account` | The account the reading belongs to. |
| `Claim` | `claim` | The claim's name, such as `5h`, `7d_oi` or `overage`. |
| `Utilization` | `utilization` | The last reported utilization in this window. NULL if unknown. |
| `Reset` | `reset_at` | The applicable reset in unix seconds. NULL if unknown. |
| `Status` | `status` | The gateway claim's status or the native driver's window status. `rejected` is a limited claim. |
| `Observed` | `observed_at` | The answer's `completed_at` or the observation time of a native update. |
| `Dropped` | `dropped` | An invalidation, excluding recoverable legacy omission marks (section 3.2). |

`observed_at` and `request_id` travel together. They identify the observation that supplied the utilization, or, if none, the status, or, with neither, the reset alone. The id is 0 for a native update with no associated request. `Readings` does not return the id. The original gateway answers remain separate in `request_claims`, not filled in from the merged row.

Migration `00006_reading_order.sql` adds `limit_readings.updated_at`, a nullable integer Unix-second watermark for ordering updates from either writer. The effective order is `COALESCE(updated_at, observed_at)`: existing rows and inserts that omit the column start with NULL, so their observation sets the initial order. A later update can advance the watermark without refreshing the observation or changing its request provenance. Migration leaves dropped evidence intact. `Readings` exposes only the observation time, not the watermark.

**Native quota updates.** [`RecordCodexLimit`](../internal/ledger/codex_limits.go) records each `account/rateLimits/updated` window under the native host identity (section 4). Utilization is a fraction and reset is a Unix timestamp. Missing fields follow the same merge as gateway answers (section 3.1). The primary and secondary slots have separate names, for example `codex-primary-300m` and `codex-secondary-10080m`, with the duration omitted when unknown. A window at 100% can still serve requests on credits. The native driver marks a full window `rejected` only when Codex also sends a nonempty `rateLimitReachedType`. If no window or spend control records the reported rejection, the driver records it separately under the reported type. A separate spend limit uses the provider's spend flag. Each push merges only its own claim in one transaction. A status-only push advances ordering independently of any retained utilization. A notification can arrive before any request. It creates no request and no carrying-model entry. A token update does not drop any window. Rejected limits also follow the session's ordinary limit and resume path.

### 3.1 Writing a reading

[`Finish`](../internal/ledger/write.go) (including probes) and `RecordCodexLimit` use [one merge](../internal/ledger/readings_write.go) per account and claim inside the writer's transaction. `Finish` uses the request's stored account. `limit_claim_models` records every `(account, claim, resolved_model)` that carried a gateway claim, including an empty model name. This is provenance, not a promise to report the claim every time.

- An omitted claim gets **no write**. Empty or unreadable fields supply no evidence. With nothing usable, neither clock moves. In the same window, keep the fields not supplied, including a still-applicable reset. A real zero replaces a percentage. `rejected` is a status, not deletion.
- Compare completion or native observation time to the durable update order, not the displayed age. For example, 21% at 10:00 followed by rejection alone at 10:05 still shows 21% observed at 10:00 from the original request. The 10:05 watermark prevents a late 10:03 allowance even after restart. A later allowance can lift the rejection. If only a status is shown, its own observation time and source apply.
- A known window ends **at** its reset. Never inherit fields across expiry or into a different reset. A later reset alone starts an empty window, not capacity. An already-ended or earlier period cannot displace the stored reading. Codex can move its reset estimate back by seconds within the same window. For a newer percentage with a reported duration and a still-future reset less than one minute earlier, keep the existing reset and period key and refresh the reading. A duration change still starts a new window. A bare reset cannot put a period on unknown-reset evidence. A new report with its own value or status and reset can replace it, without borrowing the old fields.
- On a tie in Unix seconds, accept complementary fields within the same live window. Only an explicit rejection through a later reset can move a live known boundary on a tie. It establishes a distinct limit using only the new report's fields. Keep the first utilization reported that second and its source on conflict. A compatible value can still replace one carried from an earlier second. Keep the first nonempty status except that rejection beats allowance and `withdrawn` beats both. A withdrawal removes the value; neither withdrawal nor a real drop can be undone by a tie or a bare reset. A strictly newer valid replacement starts without the invalidated fields.

**Verified reproduction.** [TestUsageRetentionOmissions](../internal/ledger/usage_retention_test.go) replays the old `dropOmittedSQL` on invented requests. Store `7d_oi = 0.21` with a future reset as an account's only reading. Finish another request for the same account without that claim. If the resolved model had carried it, even a blank model, and completion was **equal to or later than** the observation, the old statement set `dropped = 1`. The 21% still existed on disk but the account had no visible current reading. An older reply or a model outside that account's carrying set did not do this. [TestUsageRetentionGateway](../internal/gateway/usage_retention_test.go) exercises malformed headers, failures and pinned probes through the real recorder.

**Not established by this reproduction:** which replies reached a deployed gateway, whether a probe, upstream omission or proxy configuration accounted for missing headers, or which models might carry a claim in future. No rule depends on a model family.

### 3.2 When a reading is current

[`Readings`](../internal/ledger/read_readings.go) and `Usage.Readings` return history without a clock. The old omission statement was the only writer of a set drop bit. On a marked row the reader checks the exact source by key: completed request, account, observation time, carrying model, claim, utilization, reset and status, including NULLs. Both reads and merges discount the mark only for an intact gateway observation. A missing or mismatched source or an order later than the observation leaves the mark in force: the legacy omission writer never advanced ordering. This works on read-only reopen before any traffic, without replaying request history, modifying the file or refreshing the reading. The bit alone cannot encode a separate withdrawal with identical provenance.

- A dropped reading is not usable. A known reset ends the window **at equality**: `now >= reset_at` is history, not current evidence, even after recovery. [TestUsageRetentionReadings](../internal/server/usage_retention_test.go) checks the API and the outside-group choice before, at and after reset, and question withdrawal when the source limit lifts.
- With no reset, show **Reset unknown** and the last observation's age (`now - observed_at`), not fresh headroom. For example, a status-only `overage` remains a last observation, with no percentage. Only a newer same-claim replacement, documented provider withdrawal or authoritative account removal supersedes it, never an omission.

### 3.3 Account quota snapshot contract

[`Usage.Readings`](../proto/vada/v1/usage.proto) still takes an empty request. `readings` (field 1), including `dropped`, and its errors are unchanged. The handler publishes `account_snapshot` (field 2) alongside those rows. Before a writer upgrades a legacy file without a durable observation generation it returns just field 1. Old binary readers can skip the unknown field; JSON readers must ignore unknown fields as Connect does (strict standalone ProtoJSON decoders need that option). A new reader seeing no snapshot follows the **legacy** path. It cannot infer a complete empty inventory, clear a cached snapshot or combine the two representations. A failed RPC, including `unavailable`, is not a response.

**Producing the snapshot.** [UsageReadings](../internal/ledger/read_usage_sources.go) reads both representations in one ledger transaction. At generation one it projects surviving legacy readings once as unknown sources, using the same effective drop marks as `Readings` and the original clocks. The first scoped writer freezes that projection before changing any host or account readings. From then on field 1 is never an additional sample. An old gateway account string can distinguish two unresolved paths but supplies neither a label nor a link. A duration in an old Codex claim name is evidence of that duration, not part of the stable slot.

`Finish` uses the source captured by `Start`; `RecordCodex` records membership only on an advance; `RecordCodexLimit` can write a window without a request or any stored account. Each writes the scoped state and generation inside its existing operation's transaction. `readingState.merge` orders partial reports by update time, not the age of a retained percentage. Status refreshes preserve that value's clock, source and explicit `StaleAt`. A changed positive duration starts empty even when the new slot period ends sooner. The reset identifies a known period. A `withdrawn` status fences that period, or the claim if unbounded. Late or tied samples cannot restore withdrawn evidence. The API returns the clocks, not a time-dependent reclassification of the same revision.

[Serve](../internal/server/usage_sources.go) reads the transactional non-secret account listing before and after the ledger snapshot, retrying if the listing revision moved. The wire revision is the sum of the two durable generations (zero metadata contribution when no store is configured); committed changes can skip numbers. Empty inventories also have a revision. A failed read of a configured store or the ledger returns unavailable, never an empty replacement. The snapshot is complete: it repeats surviving state and expresses authoritative removals by omission.

**What a row means.** Use `(provider, key kind, opaque key)`, never label, host, seat, array index or a model name. Exactly one nonempty key is required:

- `account_key` means a verified, stable quota account. One row can list several reporting sources, including multiple hosts. Different keys can share a mutable display label and host. The same key text at another provider says nothing. Keys and labels must be safe for display or comparison, not credentials or personal identifiers.
- `source_key` means **Account unknown**. Match exactly one `sources.key` and keep different unresolved sources separate. Source keys are stable within the provider; a host-only report describes the source, not the login. Do not transfer history on a guessed match. A verified replacement needs withdrawal of the unresolved identity or a complete replacement inventory.

Sources carry kind and optional host or seat metadata. Follow section 4: billed traffic belongs to the account naming the seat, subscription traffic to the stored account that ran it, and `codex-native:<host>` identifies only a native source. None establishes a shared quota login by itself. Only verified rows can carry a known `current` provider login, `is_default` selection or `stored_account_id` link. Missing markers are unknown, not false. Show only actions already available for the linked stored account in the accounts context; no link, no actions. No source, marker or quota sample grants routing or management authority. Rows need no request, stored account, traffic, cost or gateway. Never sum quota samples across sources, windows, times or API fields. Request totals and spend remain separate (sections 5–6).

**Windows and clock.** Within a row use the stable provider `claim` (including a Codex slot, `primary` or `secondary`), not its position, reset or duration. At most one active period per claim; `period_key`, when known, distinguishes periods within it. A new period replaces the old one, never inheriting its numbers. Only show a Codex duration from reported positive `duration_seconds` (18000 = 5h, 604800 = 7d); either slot can be weekly. Absent duration leaves just the slot. Claude `7d_oi` is the distinct Fable claim.

All `*_at` fields are absolute Unix seconds. With no `observed_at`, show **No reading yet**, not zero. An observed window can be status-only. `utilization` is a fraction from 0 to 1 inclusive; present zero means 0%. `status` and `limited` are optional evidence, not derived from one another or the percentage. Missing `limited` is not clearance. Age in seconds is `now - observed_at`, or `now - utilization_observed_at` for a retained fraction alongside newer status. Carry the original value clock and freshness boundary, not the time of read, forward. Before a supplied `stale_at` the sample is Fresh; at or beyond it Stale; without that boundary freshness is Unknown. Staleness alone does not erase the last observation.

At **now >= reset_at**, show **Expired** and no active percentage, status or limit. Evaluate on clock advances even offline and immediately on resume, without waiting for a successful read. Missing reset means **Reset unknown**: preserve the observed age, never invent a reset or promise headroom. An unavailable row or read indicates refresh failure alongside surviving readings and their clocks, not a new observation.

**Reconciliation.** Keep the positive `revision` high-water mark with the cache per serving controller, including across empty results, removals and resume. Revisions order published state, not reply arrival, request completion or wall time. Producers must preserve this order across restart, reject older observations and retain withdrawal fences against late samples before publishing a newer revision. Do not reuse a revision for changed state. Discard a response at or below the accepted revision for state changes, including any late complete inventory. Fence superseded attempts' errors separately by request order. A failure shows **Unavailable** without advancing revision or erasing survivors; a successful newer read clears the read error.

- `complete = true` replaces the entire inventory, including windows. Zero rows is authoritative empty. Only publish complete when omissions are authoritative; do not turn a failed or partial collection into deletion.
- False or unset is incomplete. Upsert included rows (their metadata, sources and marker presence are supplied together), replacing only included claims with their full known window state. Omitted claims and rows survive with original timestamps. `unavailable` on a row marks a failed refresh for that row. A producer retaining utilization during a status refresh supplies the fraction and its earlier observation time explicitly.
- Apply `removals` to the identified row after upserts. No claim removes the row; claim alone withdraws that claim; `period_key` requires a claim and withdraws only a matching period. No match is a no-op. Never use a label or host as a wildcard. These are snapshots, not a reliable delta stream: repeat still-applicable withdrawals and retained state in incomplete reads so a missed reply cannot undo a deletion. Only a genuinely newer observation may restore withdrawn data.

#### Shared replay

Use the synthetic [shared replay](../testdata/usage/replay.json) unchanged. Each entry of `scenarios` starts with no cached state, no requests and just the `storedActions` map (existing eligible actions by stored id). Current and default markers come from verified row metadata. Process `steps` in order by `name`, setting the injected Unix-seconds clock to `now` before each event, even when two events have the same time:

- `response`: `response` is actual `UsageReadingsResponse` ProtoJSON (64-bit integers are strings); `binary` is the same raw protobuf message in standard base64, without a Connect envelope. Go uses `protojson.Unmarshal` and `proto.Unmarshal` and exercises both Connect codecs in `TestUsageContract`. For web, use `fromJson(UsageReadingsResponseSchema, step.response)`; Android lite uses `UsageReadingsResponse.parseFrom` on the base64-decoded bytes. Preserve optional presence, including false and zero.
- `failure`: inject an unavailable read. `advance`: move the offline clock only. `resume`: return to foreground and recompute before fetching. None has a response body. Feed results to the consumer under test, not the expectations.
- After **every** step compare `expected.mode` and `expected.rows` keyed as `provider/account/key` or `provider/source/key` (fixture notation only). Compare label, sources (`key:kind:host` for native or `key:kind:seat` for gateway), actions, optional current/default markers and row `unavailable` (absent = false). `windows` is keyed by claim. Compare display label, period, whole percent, age in seconds, reset seconds remaining or text, freshness, status and limit. Nulls or absent optional values mean no value. These are semantic checks, independent of sorting, layout or relative-time typography. Legacy mode's empty account map says nothing about field 1.

| Scenario key | What to check |
|---|---|
| `legacy` | Old response with zero, drop and status-only evidence; no snapshot. |
| `native` | Before traffic and without gateway accounts: Codex Account unknown host A Primary 18% Reset unknown. Host B stays separate. |
| `mixed` | Claude Max 5h 42%, Claude Max 7d 30%, Claude Max Fable 7d_oi 21%. Codex Work Primary 7d 36%, Codex Work Secondary 5h 12%. Two sources, another Work on A with reversed durations, then a default switch. |
| `presence` | Unavailable before first success, then 0%, rejected without utilization and No reading yet. |
| `refresh` | Omission keeps Fable 21% from 1799999980. Failure, late reply, offline seconds before/at/after reset 1800000100, resume and recovery into another period. A newer status keeps the older 5h fraction's age. |
| `withdrawal` | Empty incomplete, nonmatching and matching period withdrawals, unresolved row removal, delayed seed, complete empty and another delayed seed. |

#### Web inbox and account detail

When a snapshot is supplied, the inbox band, collapsed desktop rail and open account detail use the same page inventory. Collapsing the inbox does not request another inventory. The rail names the providers and keeps Claude’s rings; open it or the band for each window’s reset, age, freshness and limit evidence. Below 760px the band stacks and detail opens in a sheet. A native source needs no stored account: for example, **Codex · Account unknown · host A** can show **Primary 18% · Reset unknown**. Multiple accounts named Work keep their own keys and reported slot durations. The short **Fable** label expands to **Fable 7d_oi**.

While visible, the page recomputes ages and expiration on Unix second boundaries without polling for labels. Returning to the foreground redraws before requesting a refresh. Failed reads show **Unavailable** alongside surviving values; an expired value stays expired until replaced. The gear and confirmed **Use** still operate on stored accounts, not quota sources. A routing default reread does not verify a provider login. Seven-day spend and conversation totals remain separate reads. Without an accepted snapshot, old-server readings still feed the legacy Claude meters.

[`UsageAccounts`](../web/src/usageaccounts.test.tsx) in `just web-check` drives the shared ProtoJSON through the page reader with a fake clock and in-memory RPCs. It checks the projected rows and the actual band, rail and open detail, including offline reset equality, a held foreground read, recovery and withdrawals. Additional native-only observations exercise both providers with no stored accounts while a read is pending. These check the consumer only.

#### Android workspace usage

The number beside a provider counts stored accounts whose latest check passed. Zero means every recorded check failed or returned an unknown result. The number is absent until the provider has a recorded check.

The strip prefers the current account, then the routing default. For native Codex with neither marked, it shows the most recently observed usable percentage and the other windows from that same reading. Tap the provider to manage each stored account once. **Other readings** includes additional observations and reports whose account could not be verified.

#### Desktop account controls and pings

Each provider opens its own accounts in the desktop usage bar. A row can show both a provider's current login and Vada's routing default. **Use** sets the default for unpinned directories after confirmation. Stored accounts without a reading remain manageable. **Add account** opens the Claude subscription form. Removing a default requires switching or explicitly clearing the default first. Directory pins still protect the accounts they name.

The gateway records each completed, honored subscription pin in the same transaction as the request. Migration `00009_account_pings.sql` retains the latest check per stored account, ordered by completion second and request ID. The ledger stores only the classification alongside those identifiers and time. A successful response means active. A 401 authentication error explicitly reporting an expired token means expired. Other 401s mean rejected. Other results leave access unknown. Checks without quota headers count, including failures. Normal unpinned traffic, elapsed quota windows and failed attempts that never reach the gateway do not advance the ping.

`Accounts.List` supplies `last_ping_at` and `access_status` on the corresponding stored subscription. An absent or older ledger, a failed lookup or no completed check leaves the time absent and access unknown. The panel shows the age and offers the local time on hover. These fields do not alter routing, quota observations or the probe schedule.

## 4. The account

`requests.account` is the account the request ran on. The gateway decides that account as accounts.md, "How a request picks its account," does: the subscription account whose token the request sent, or the billed account whose seat it went through, or none. When the request ran on none, `Start.Account` is empty, and the row takes `Start.CallerAccount`, the caller's account uuid. The caller's uuid names no stored account. Readings and `limit_claim_models` key on the same value, so a request that ran on none belongs to its caller's account.

**Gateway observation evidence.** Each request, including a limit probe, records the gateway seat and local relation once in `Start.Source`, from the snapshot used to serve it. The billed account naming that seat takes precedence; otherwise only a stored token actually selected for forwarding establishes a subscription (including an honored probe pin or a failover target). The caller fallback is for spend only. Neither a requested pin, the directory resolution nor a later default or seat assignment can establish or revise that relation.

A shared Codex translator seat identifies a reporting source, not its upstream login. The gateway has no verified provider quota scope: it leaves the quota key unset. Caller UUIDs, forwarded or response identity headers, tokens and key fingerprints cannot join sources. Only verified matching scope at the same provider could do that. `Finish` records the provider per claim, even in mixed answers: Claude slots retain their names (`5h`, `7d`, `7d_oi`); Codex slots stay `primary` or `secondary` across duration changes. Positive minutes remain in the legacy name even if conversion to seconds would overflow, in which case duration is unknown. Section 2's reset and status rules apply to probes too.

**Quota identity and links.** Equal verified provider scopes merge across reporting paths. For Claude, the actual forwarded subscription can identify a local `stored:` scope even without a provider key; removing the subscription removes that local row. A billed relation remains provenance, not proof of a login behind a shared seat. A provider-verified row may link to a local account only when its recorded relations agree and the listing still substantiates the provider, kind, id and billed seat where applicable. Removing or reassigning a seat cannot transfer observations to its new owner. Losing a link does not delete an independently verified provider scope. Display labels and the default marker follow the validated link. There is no authoritative current-login input here; `current` stays absent, including on the default.

**Native accounts.** For native Codex, both `seat` and `account` are `codex-native:<host>`, keyed by the host running the process. Reads retain this pair without looking up a gateway account. The name identifies the source of the usage and quota reports; it makes no claim about which login is active, or whether two hosts share one login.

**Gateway accounts, for reads.** The reads of section 6 name a gateway request's account by this rule, which is applied to each row in turn: the billed account naming the row's `seat`; else the stored account the row's `account` names; else none. A stored account is a row of `llm_accounts` in the store, named by its id. A billed account names its seat in `llm_accounts.seat`. The Usage API reads those rows and passes the mapping to the ledger's reader, as section 1 says. Under the rule, a row whose `account` is a caller's uuid, or whose `seat` names no billed account and whose `account` names no stored account, belongs to none.

### 4.1 Directory, pin and reason

The four columns section 2 lists record how the gateway chose the account. They are set once, by `Start`.

- **`directory`** is the directory the request resolves to, as accounts.md, "The directory a request resolves to," defines it. It is cleaned, and `''` when the request resolves to none.
- **`pinned_by`** is what chose the account. It is the directory of the pin that held the request's directory, the longest one when more than one holds it. It is `header` when the request's `X-Vada-Account` header chose the account. It is `default` when the default account chose it, because no pin holds the directory or there is no directory.
- **`resolved_account`** is the account the pin, the header or the default chose, before any failover or standing answer moved the request. It is `''` when the caller's own login was chosen.
- **`reason`** is `''` when the request ran on its resolved account. Otherwise it is one of two forms, and `<claim>` is the limited claim's name:
  - `failover <claim> until <reset>` when a failover target took the request;
  - `answer <claim> until <reset>` when the owner's answer took the request to another account.

  `<reset>` is the limited reading's reset in unix seconds, or `none` when the reading names no reset. A request that ran on its resolved account, having waited on an answer or having had no target, has `''`.

A request whose `reason` is not `''` ran on an account other than its `resolved_account`, so `account` and `resolved_account` differ.

## 5. The session join

A ledger request joins to a Vada session by the provider's id. The store's `usage_key` is `sessions.native_thread` when nonempty, otherwise `sessions.claude_session`. Codex stores its thread separately so it never becomes a Claude routing id. The ledger's `requests.claude_session` column holds the matching key for either harness.

- **Vada sessions only.** A request with no matching session has no session view. Empty keys join nothing.
- **No SQL across files.** A session view reads the key from the store, then calls [`ExecutionTotals`](../internal/ledger/read_session.go) on `ledger.db` with that key.
- **The serving controller only.** The controller records native usage from sessions it manages, including holders on remote hosts. It reads its own ledger, not another controller's file.

`SessionTotals` returns one [`SessionTotal`](../internal/ledger/read_session.go) for each `(account, resolved_model, agent_type)` of the session's finalized requests. A total holds the number of requests, the four token sums, and the billed and list cost sums. The cost sums skip rows whose cost is NULL. It also holds the four per-kind list costs of section 2.1, each NULL when the total is unknown for that kind. An in-flight request is not counted, as section 6.4 states for every read here.

The Usage API's `SessionTotals` resolves its session with `SessionClaude`, which reads any kind of session. The kinds are pane, headless and step sessions, so each has totals by ID. Native rows with direct execution evidence are restricted to the requested session even when another step uses the same provider thread.

## 6. Spend and use

Quota reconciliation does not join the spend queries. Count a finalized gateway request once by id, not once per claim or reporting path. Count each native thread advance once, not each replay. Two independent requests may report the same quota; only the latest applicable window is displayed. Conversely, where gateway and native measurements might describe the same operation, neither matching totals, model, session text, time nor quota identity supplies a common operation id. Keep the source measurements and their costs separately in the ledger. Their sum is measured ledger spend, **not** a confirmed unique upstream total. `Usage.Readings` publishes neither a spend sum nor a guessed deduplication.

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

Both reads take the window as `Spend` does. The reader groups the rows by `seat` and `account` in the ledger, and maps each group to its account with the rule of section 4. The Usage API passes that mapping in, read from the store.

### 6.2 Usage by directory

**`DirectoryTotals(from, to)`** returns, for each directory a finalized request in the window carries, one entry with the number of requests, the four token sums, `BilledCostNanoUSD` and `UnknownCostRequests`, with the same rules as `SeatSpend`. It carries no list cost. Requests whose `directory` is `''` are one entry with the directory `''`. The window is as in section 6.0.

### 6.3 Totals by model and use

**`ModelSessionTotals(from, to)`** returns, for each resolved model, session key and known native execution of the finalized requests in the window, one [`ModelSessionTotal`](../internal/ledger/read_model_totals.go). The window is as in section 6.0, and the query reads through `requests_started_at` ([`ModelSessionTotalsQuery`](../internal/ledger/read_model_totals.go)). A total holds:

- `Requests` and the four token sums.
- `BilledCostNanoUSD` and `ListCostNanoUSD`, each the sum over the rows whose cost is known, skipping NULL.
- The four list costs by kind, `ListInputNanoUSD`, `ListOutputNanoUSD`, `ListCacheReadNanoUSD` and `ListCacheWriteNanoUSD`, each the sum of its column, skipping NULL. They sum the same rows as `ListCostNanoUSD`, because section 2 sets the five together. A row written before migration `00002_kind_costs.sql` has a list cost but no kinds, so over such rows the kinds sum to less than the list cost.
- `UnpricedRequests`, the number of rows whose list cost is NULL, and `UnbilledRequests`, the number whose billed cost is NULL. A cost is complete only when its count is 0.

Unlike the per-kind totals of section 2.1, these sums skip NULL rather than going unknown, and the two counts say how many rows they skipped. A span over many sessions is a sum over many models' requests, and one unpriced model would otherwise leave the whole total unknown.

The Usage API's `ModelTotals(from, to)` groups these totals by use. Native reports with execution evidence retain their original role. For other rows, for each provider key it reads from the store the Vada session that carries it, through [`store.Reader.SessionUses`](../internal/store/sessionusage.go): the session's kind and, for a step session, the agent the step ran as. When several sessions carry one provider key, the one with the least id answers. The read binds at most 500 session keys in one `IN` list and runs as many queries as it needs in one read transaction. It then sums the totals by model, session kind and role (`server.mergeModelTotals`):

- **Session kind** is `step`, `engine` or `pane`, the last for a session whose `sessions.kind` is `''`. It is `''` when no Vada session carries the provider key, or when the requests carry none.
- **Role** is the step's agent for a step session, and `''` for every other kind.

The API exposes `reasoning_tokens` as a subset of output and `reasoning_reports` as the number of contributing rows, including reported zeroes. `complete_usage`, `partial_usage` and `missing_usage` count classified rows. The difference from `requests` is unclassified history. Token totals sum known counts, so consult completeness before interpreting zero as measured.

Each answer is one `UsageModelTotal`, in model, session kind then role order. A window that ends before it starts is invalid argument, and a missing ledger or store reader is unavailable. `vada usage` prints this read (reference.md, the CLI).

### 6.4 In-flight requests

Every read in this document counts a request only when it is finalized, that is, when its `completed_at` is set, and it counts the request in the window its `started_at` falls in. `Spend` does so by its `completed_at IS NOT NULL` filter ([`SpendQuery`](../internal/ledger/read_spend.go)), and `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals` use the same filter. `SessionTotals` filters the same way.

So an in-flight request is in no sum and is not an unknown-cost request either: it is simply not yet counted. A read taken while requests are in flight is short by them. Once `Finish` completes a request, the next read counts it in the window its `started_at` names.

## 7. Who writes and reads each part

| Part | Written by | Read by |
|---|---|---|
| The request row (section 2) | gateway through `Start` and `Finish`; `vadad` through `RecordCodex` | session views, through `SessionTotals`; the Usage API, through `Spend`, `AccountSpend`, `AccountUse`, `DirectoryTotals` and `ModelSessionTotals`; the web and Android clients, through those reads; `vada usage`, through `ModelSessionTotals` |
| `codex_usage` (section 2.4) | `vadad` through `RecordCodex` | the next native reading for the thread |
| `request_claims` (section 2) | gateway, in `Finish`, only what the answer reported | `Readings`, with the source request, to verify a legacy marked observation |
| `limit_readings` (section 3) | `vadad` in `RecordCodexLimit`; gateway including pinned probes in `Finish`, never for an omitted claim | `Usage.Readings` for the inbox band; the accounts-pins resolver for limits, headroom and questions, through the same ledger reader |
| `limit_claim_models` (section 3) | gateway, in `Finish` | `Readings`, to check the carrier of a legacy marked observation |
| `request_sources`, `usage_sources`, `usage_windows`, `usage_withdrawals`, `usage_generation` (§1.1) | gateway and native ledger transactions | `Usage.Readings` field 2, not routing or spend |
| `seat_keys` (section 2.3) | gateway, each time it reads an inject seat's key | serve, through the ledger's reader, for a billed account's fingerprint |

The Usage API is the one the `Reader` comment names for spend. The accounts-pins reads are its account and directory views, and the web and Android clients consume them.

## 8. Out of scope

This document does not build the gateway's directory resolution or its routing, the probes, the inbox band, the session views or the usage view. It says what each writes and reads. `Finish` takes each list-price figure as given, and a NULL means it is unknown; section 2 says how the gateway computes the figure from the rate card.
